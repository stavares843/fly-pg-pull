// Command fakefly stands in for the fly CLI in tests: `proxy` and `mpg proxy` forward a local port to FAKE_FLY_TARGET.
package main

import (
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"strings"
	"time"
)

func main() {
	args := os.Args[1:]
	if log := os.Getenv("FAKE_FLY_LOG"); log != "" {
		if f, err := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			fmt.Fprintln(f, strings.Join(args, " "))
			_ = f.Close()
		}
	}
	if msg := os.Getenv("FAKE_FLY_FAIL"); msg != "" {
		fmt.Fprintln(os.Stderr, "Error:", msg)
		os.Exit(1)
	}
	if os.Getenv("FAKE_FLY_HANG") != "" {
		time.Sleep(time.Hour)
	}
	var port string
	watchStdin := false
	switch {
	case len(args) >= 2 && args[0] == "proxy":
		local, _, _ := strings.Cut(args[1], ":")
		port = local
		for _, a := range args {
			watchStdin = watchStdin || a == "--watch-stdin"
		}
	case len(args) >= 3 && args[0] == "mpg" && args[1] == "proxy":
		port = "16380"
		for i, a := range args {
			if (a == "--local-port" || a == "-p") && i+1 < len(args) {
				port = args[i+1]
			}
		}
	default:
		fmt.Fprintln(os.Stderr, "fakefly: unsupported command:", strings.Join(args, " "))
		os.Exit(2)
	}
	target := os.Getenv("FAKE_FLY_TARGET")
	if target == "" {
		fmt.Fprintln(os.Stderr, "fakefly: FAKE_FLY_TARGET is not set")
		os.Exit(2)
	}
	l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", port))
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
	if pidFile := os.Getenv("FAKE_FLY_PIDFILE"); pidFile != "" {
		_ = os.WriteFile(pidFile, []byte(fmt.Sprint(os.Getpid())), 0o600)
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	go func() { <-sig; os.Exit(0) }()
	if watchStdin {
		go func() { _, _ = io.Copy(io.Discard, os.Stdin); os.Exit(0) }()
	}
	for {
		c, err := l.Accept()
		if err != nil {
			os.Exit(1)
		}
		go forward(c, target)
	}
}

func forward(c net.Conn, target string) {
	defer c.Close()
	up, err := net.Dial("tcp", target)
	if err != nil {
		return
	}
	defer up.Close()
	go func() { _, _ = io.Copy(up, c) }()
	_, _ = io.Copy(c, up)
}
