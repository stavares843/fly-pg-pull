package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// confirmTarget asks for the app name to be typed back, or checks --confirm.
func confirmTarget(in io.Reader, out io.Writer, want, given string, interactive bool) error {
	if given != "" {
		if given != want {
			return fmt.Errorf("--confirm %q does not match the app %q; nothing was written", given, want)
		}
		return nil
	}
	if !interactive {
		return errors.New("push needs confirmation: run it in a terminal and type the app name, or pass --confirm <fly-app>")
	}
	fmt.Fprintf(out, "To proceed, type %s: ", want)
	if f, ok := out.(interface{ Flush() error }); ok {
		_ = f.Flush()
	}
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && line == "" {
		fmt.Fprintln(out)
		return errors.New("no confirmation read; nothing was written")
	}
	if strings.TrimSpace(line) != want {
		return fmt.Errorf("%q does not match %q; nothing was written", strings.TrimSpace(line), want)
	}
	return nil
}

func isTerminal(r io.Reader) bool {
	f, ok := r.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}
