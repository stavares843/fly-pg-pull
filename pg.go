package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

type tools struct {
	pgDump, pgRestore, psql, fly string
}

func findPgTool(dir, name string) (string, error) {
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if dir != "" {
		p := filepath.Join(dir, name)
		if _, err := os.Stat(p); err != nil {
			return "", fmt.Errorf("%s not found in --pg-bin %s", name, dir)
		}
		return p, nil
	}
	p, err := exec.LookPath(name)
	if err != nil {
		return "", fmt.Errorf("%s not found on PATH: install the PostgreSQL client tools, or pass their directory with --pg-bin", name)
	}
	return p, nil
}

func findFly(given string) (string, error) {
	if given != "" {
		return exec.LookPath(given)
	}
	for _, name := range []string{"fly", "flyctl"} {
		if p, err := exec.LookPath(name); err == nil {
			return p, nil
		}
	}
	return "", errors.New("the Fly CLI (fly or flyctl) is not on PATH: install it from https://fly.io/docs/flyctl/install/, pass --fly-bin, or use --direct with a reachable --url")
}

// remoteEnv drops the PG* variables, which describe the local server, and supplies the remote password.
func remoteEnv(password string) []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(kv), "PG") {
			env = append(env, kv)
		}
	}
	if password != "" {
		env = append(env, "PGPASSWORD="+password)
	}
	return env
}

// localConn is a libpq conninfo naming one database; host, port and user come from PG* variables.
func localConn(db string) string {
	r := strings.NewReplacer(`\`, `\\`, `'`, `\'`)
	return "dbname='" + r.Replace(db) + "'"
}

func quoteLiteral(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func quoteIdent(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

func toolMajor(ctx context.Context, bin string) (int, error) {
	out, err := exec.CommandContext(ctx, bin, "--version").Output()
	if err != nil {
		return 0, fmt.Errorf("%s --version: %w", bin, err)
	}
	return parseToolMajor(string(out))
}

// psql runs one statement and returns the unaligned, tuples-only output. env nil means the local environment.
func psql(ctx context.Context, bin, conn string, env []string, sql string) (string, error) {
	cmd := exec.CommandContext(ctx, bin, "-X", "-A", "-t", "-q", "-v", "ON_ERROR_STOP=1", "--dbname="+conn, "-c", sql)
	cmd.Env = env
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return "", errors.New(msg)
		}
		return "", err
	}
	return strings.TrimSpace(out.String()), nil
}

const countRelationsSQL = `SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind IN ('r','p','v','m','S','f')
AND n.nspname NOT IN ('pg_catalog', 'information_schema')
AND n.nspname NOT LIKE 'pg\_toast%' AND n.nspname NOT LIKE 'pg\_temp%'`

// pipe copies the dump into the restore itself, to tell which side stopped first when both fail.
func pipe(dump, restore *exec.Cmd) error {
	in, err := restore.StdinPipe()
	if err != nil {
		return err
	}
	out, err := dump.StdoutPipe()
	if err != nil {
		return err
	}
	if err := restore.Start(); err != nil {
		return fmt.Errorf("starting pg_restore: %w", err)
	}
	if err := dump.Start(); err != nil {
		_ = in.Close()
		_ = restore.Wait()
		return fmt.Errorf("starting pg_dump: %w", err)
	}
	// Reading a pipe ends in EOF, so an error here means pg_restore stopped reading.
	_, werr := io.Copy(in, out)
	_ = in.Close()
	_ = out.Close()
	derr := dump.Wait()
	rerr := restore.Wait()
	switch {
	case rerr != nil && (werr != nil || derr == nil):
		return fmt.Errorf("pg_restore reported errors (%v); see its messages above. Most of the data is usually restored, so check what is missing", rerr)
	case derr != nil:
		return fmt.Errorf("pg_dump failed (%v); see its messages above", derr)
	case werr != nil:
		return fmt.Errorf("pg_restore stopped reading the dump: %w", werr)
	}
	return nil
}

func dumpArgs(conn string, o options) []string {
	args := []string{"--format=custom", "--no-owner", "--no-acl", "--dbname=" + conn}
	for _, t := range o.excludeData {
		args = append(args, "--exclude-table-data="+t)
	}
	if o.verbose {
		args = append(args, "--verbose")
	}
	return args
}

func restoreArgs(conn string, o options, clean bool) []string {
	args := []string{"--no-owner", "--no-acl", "--dbname=" + conn}
	if clean {
		args = append(args, "--clean", "--if-exists")
	}
	if o.verbose {
		args = append(args, "--verbose")
	}
	return args
}

func command(ctx context.Context, bin string, args []string, env []string, stderr io.Writer) *exec.Cmd {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = env
	cmd.Stderr = stderr
	return cmd
}
