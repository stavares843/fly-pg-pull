package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

func portFree(port int) bool {
	l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return false
	}
	_ = l.Close()
	return true
}

// tunnelArgs builds the fly command line: `fly proxy` for Fly Postgres apps, `fly mpg proxy` for Managed Postgres.
func tunnelArgs(o options, port int) []string {
	p := strconv.Itoa(port)
	if o.mpg {
		return []string{"mpg", "proxy", o.app, "--local-port", p}
	}
	return []string{"proxy", p + ":5432", "--app", o.app, "--quiet", "--watch-stdin"}
}

type tunnel struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
	out   *tailBuffer
	done  chan struct{}
	err   error
	once  sync.Once
}

// startTunnel runs fly and returns once the local port accepts connections.
func startTunnel(ctx context.Context, fly string, args []string, port int, timeout time.Duration) (*tunnel, error) {
	if !portFree(port) {
		return nil, fmt.Errorf("local port %d is already in use; pick another with --local-port", port)
	}
	cmd := exec.Command(fly, args...)
	out := &tailBuffer{max: 4 << 10}
	cmd.Stdout, cmd.Stderr = out, out
	// fly may leave a background agent holding the output pipes; do not wait on it.
	cmd.WaitDelay = 2 * time.Second
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("starting %s: %w", fly, err)
	}
	t := &tunnel{cmd: cmd, stdin: stdin, out: out, done: make(chan struct{})}
	go func() { t.err = cmd.Wait(); close(t.done) }()

	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		if c, err := net.DialTimeout("tcp", addr, 500*time.Millisecond); err == nil {
			_ = c.Close()
			select {
			case <-t.done:
			case <-time.After(300 * time.Millisecond):
				return t, nil
			}
		}
		select {
		case <-t.done:
			return nil, fmt.Errorf("fly exited before the tunnel opened (%v): %s", t.err, t.output())
		case <-ctx.Done():
			t.stop()
			return nil, ctx.Err()
		case <-deadline.C:
			t.stop()
			return nil, fmt.Errorf("the tunnel did not open on %s within %s: %s", addr, timeout, t.output())
		case <-tick.C:
		}
	}
}

func (t *tunnel) output() string {
	s := strings.TrimSpace(t.out.String())
	if s == "" {
		return "no output"
	}
	return s
}

func (t *tunnel) running() bool {
	select {
	case <-t.done:
		return false
	default:
		return true
	}
}

// stop closes stdin (fly proxy --watch-stdin exits on that), then interrupts, then kills.
func (t *tunnel) stop() {
	t.once.Do(func() {
		_ = t.stdin.Close()
		if !t.running() {
			return
		}
		if err := t.cmd.Process.Signal(os.Interrupt); err != nil {
			_ = t.cmd.Process.Kill()
		}
		select {
		case <-t.done:
		case <-time.After(3 * time.Second):
			_ = t.cmd.Process.Kill()
			<-t.done
		}
	})
}

// tailBuffer keeps the last max bytes written to it.
type tailBuffer struct {
	mu  sync.Mutex
	max int
	b   []byte
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.b = append(b.b, p...)
	if len(b.b) > b.max {
		b.b = b.b[len(b.b)-b.max:]
	}
	return len(p), nil
}

func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.b)
}
