package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

var fakeFlyDir string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "fakefly")
	if err == nil {
		err = buildFakes(dir)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fakeFlyDir = dir
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// buildFakes puts the fake fly in dir and the fake pg_dump, pg_restore and psql in dir/pg.
func buildFakes(dir string) error {
	pgDump := filepath.Join(dir, "pg", exeName("pg_dump"))
	for pkg, bin := range map[string]string{"./internal/fakefly": filepath.Join(dir, exeName("fly")), "./internal/fakepg": pgDump} {
		if out, err := exec.Command("go", "build", "-o", bin, pkg).CombinedOutput(); err != nil {
			return fmt.Errorf("building %s: %v\n%s", pkg, err, out)
		}
	}
	data, err := os.ReadFile(pgDump)
	if err != nil {
		return err
	}
	for _, name := range []string{"pg_restore", "psql"} {
		if err := os.WriteFile(filepath.Join(dir, "pg", exeName(name)), data, 0o755); err != nil {
			return err
		}
	}
	return nil
}

func exeName(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

func fakeFly() string { return filepath.Join(fakeFlyDir, exeName("fly")) }

func echoServer(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
		}
	}()
	return l.Addr().String()
}

func roundTrip(t *testing.T, port int) {
	t.Helper()
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "ping" {
		t.Fatalf("read %q, %v", buf, err)
	}
}

func waitPortFree(t *testing.T, port int) {
	t.Helper()
	for i := 0; i < 50; i++ {
		if _, err := probePort(port); err == nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("port %d still in use after the tunnel stopped", port)
}

func TestTunnelArgs(t *testing.T) {
	got := tunnelArgs(options{app: "my-db"}, 15432)
	want := []string{"proxy", "15432:5432", "--app", "my-db", "--quiet", "--watch-stdin"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("fly proxy args = %q", got)
	}
	got = tunnelArgs(options{app: "abc123", mpg: true}, 16400)
	want = []string{"mpg", "proxy", "abc123", "--local-port", "16400"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("fly mpg proxy args = %q", got)
	}
}

func TestTunnelForwardsAndStops(t *testing.T) {
	for _, mpg := range []bool{false, true} {
		t.Run(fmt.Sprintf("mpg=%v", mpg), func(t *testing.T) {
			t.Setenv("FAKE_FLY_TARGET", echoServer(t))
			port, err := probePort(0)
			if err != nil {
				t.Fatal(err)
			}
			tun, err := startTunnel(context.Background(), fakeFly(), tunnelArgs(options{app: "my-db", mpg: mpg}, port), port, 10*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			roundTrip(t, port)
			start := time.Now()
			tun.stop()
			// fly mpg proxy ignores stdin, so only the interrupt stops it before the kill after 3s.
			if d := time.Since(start); d > 2*time.Second {
				t.Fatalf("stop took %s: fly was not interrupted", d)
			}
			if tun.running() {
				t.Fatal("fly still running after stop")
			}
			tun.stop()
			waitPortFree(t, port)
		})
	}
}

func TestTunnelFlyFails(t *testing.T) {
	t.Setenv("FAKE_FLY_FAIL", "Could not find App \"my-db\"")
	port, _ := probePort(0)
	_, err := startTunnel(context.Background(), fakeFly(), tunnelArgs(options{app: "my-db"}, port), port, 10*time.Second)
	if err == nil || !strings.Contains(err.Error(), "Could not find App") {
		t.Fatalf("expected fly's own message in the error, got %v", err)
	}
}

func TestTunnelMissingBinary(t *testing.T) {
	port, _ := probePort(0)
	_, err := startTunnel(context.Background(), filepath.Join(t.TempDir(), "nope"), []string{"proxy"}, port, time.Second)
	if err == nil {
		t.Fatal("expected an error for a missing fly binary")
	}
}

func TestTunnelPortInUse(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	port := l.Addr().(*net.TCPAddr).Port
	t.Setenv("FAKE_FLY_TARGET", echoServer(t))
	_, err = startTunnel(context.Background(), fakeFly(), tunnelArgs(options{app: "my-db"}, port), port, 5*time.Second)
	if err == nil || !strings.Contains(err.Error(), "already in use") {
		t.Fatalf("a busy port must be refused before fly starts, got %v", err)
	}
}

func TestTunnelTimeoutStopsFly(t *testing.T) {
	t.Setenv("FAKE_FLY_HANG", "1")
	port, _ := probePort(0)
	start := time.Now()
	_, err := startTunnel(context.Background(), fakeFly(), tunnelArgs(options{app: "my-db"}, port), port, time.Second)
	if err == nil || !strings.Contains(err.Error(), "did not open") {
		t.Fatalf("expected a timeout, got %v", err)
	}
	if time.Since(start) > 8*time.Second {
		t.Fatalf("timeout took %s", time.Since(start))
	}
}

func TestTunnelCancel(t *testing.T) {
	t.Setenv("FAKE_FLY_HANG", "1")
	port, _ := probePort(0)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(300*time.Millisecond, cancel)
	_, err := startTunnel(ctx, fakeFly(), tunnelArgs(options{app: "my-db"}, port), port, 30*time.Second)
	if err != context.Canceled {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestTailBuffer(t *testing.T) {
	b := &tailBuffer{max: 5}
	_, _ = b.Write([]byte("abc"))
	_, _ = b.Write([]byte("defg"))
	if b.String() != "cdefg" {
		t.Fatalf("got %q", b.String())
	}
}
