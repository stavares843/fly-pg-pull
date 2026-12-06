package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const (
	fakeRemotePassword = "remote-pw"
	fakeRemoteURL      = "postgres://postgres:" + fakeRemotePassword + "@my-db.flycast:5432/app"
)

// fakeEnv runs the CLI against the fake fly, pg_dump, pg_restore and psql.
type fakeEnv struct {
	t    *testing.T
	dir  string
	log  string
	port int
}

type pgCall struct{ tool, target, detail, env string }

func newFakeEnv(t *testing.T) *fakeEnv {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "local"), 0o700); err != nil {
		t.Fatal(err)
	}
	port, err := probePort(0)
	if err != nil {
		t.Fatal(err)
	}
	e := &fakeEnv{t: t, dir: dir, log: filepath.Join(dir, "calls.log"), port: port}
	t.Setenv("FAKEPG_DIR", dir)
	t.Setenv("FAKEPG_LOG", e.log)
	t.Setenv("FAKE_FLY_TARGET", echoServer(t))
	t.Setenv("DATABASE_URL", "")
	t.Setenv("FLY_PG_PUSH_URL", "")
	t.Setenv("PGHOST", "local.invalid")
	t.Setenv("PGUSER", "local-user")
	t.Setenv("PGPASSWORD", "local-pw")
	e.setRemote("remote rows")
	return e
}

func (e *fakeEnv) setRemote(data string) {
	e.t.Helper()
	if err := os.WriteFile(filepath.Join(e.dir, "remote"), []byte(data), 0o600); err != nil {
		e.t.Fatal(err)
	}
}

func (e *fakeEnv) remote() string {
	e.t.Helper()
	data, err := os.ReadFile(filepath.Join(e.dir, "remote"))
	if err != nil {
		e.t.Fatal(err)
	}
	return string(data)
}

func (e *fakeEnv) setLocal(db, data string) {
	e.t.Helper()
	if err := os.WriteFile(filepath.Join(e.dir, "local", db), []byte(data), 0o600); err != nil {
		e.t.Fatal(err)
	}
}

// locals maps each local database to its contents.
func (e *fakeEnv) locals() map[string]string {
	e.t.Helper()
	entries, err := os.ReadDir(filepath.Join(e.dir, "local"))
	if err != nil {
		e.t.Fatal(err)
	}
	m := map[string]string{}
	for _, d := range entries {
		data, err := os.ReadFile(filepath.Join(e.dir, "local", d.Name()))
		if err != nil {
			e.t.Fatal(err)
		}
		m[d.Name()] = string(data)
	}
	return m
}

func (e *fakeEnv) run(stdin string, args ...string) (int, string) {
	e.t.Helper()
	args = append(args, "--fly-bin", fakeFly(), "--pg-bin", filepath.Join(fakeFlyDir, "pg"), "--local-port", strconv.Itoa(e.port))
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), args, strings.NewReader(stdin), &stdout, &stderr)
	out := stdout.String() + stderr.String()
	if strings.Contains(out, fakeRemotePassword) {
		e.t.Fatalf("the remote password appears in the output:\n%s", out)
	}
	return code, out
}

func (e *fakeEnv) calls() []pgCall {
	e.t.Helper()
	data, err := os.ReadFile(e.log)
	if err != nil && !os.IsNotExist(err) {
		e.t.Fatal(err)
	}
	var calls []pgCall
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if f := strings.SplitN(line, "|", 4); len(f) == 4 {
			calls = append(calls, pgCall{f[0], f[1], f[2], f[3]})
		}
	}
	return calls
}

func (e *fakeEnv) called(tool string) []pgCall {
	var out []pgCall
	for _, c := range e.calls() {
		if c.tool == tool {
			out = append(out, c)
		}
	}
	return out
}

// checkEnv requires remote commands to see only the remote password, and local ones the local PG* variables.
func (e *fakeEnv) checkEnv() {
	e.t.Helper()
	remote := 0
	for _, c := range e.calls() {
		if c.target == "remote" {
			remote++
			if c.env != "PGPASSWORD="+fakeRemotePassword {
				e.t.Errorf("%s on the remote saw %q, want only the remote password", c.tool, c.env)
			}
		} else if !strings.Contains(c.env, "PGHOST=local.invalid") || !strings.Contains(c.env, "PGPASSWORD=local-pw") {
			e.t.Errorf("%s on %s lost the local PG* variables: %q", c.tool, c.target, c.env)
		}
	}
	if remote == 0 {
		e.t.Error("no command reached the remote")
	}
}

func (e *fakeEnv) checkTunnelClosed(out string) {
	e.t.Helper()
	if !strings.Contains(out, "tunnel closed") {
		e.t.Errorf("the tunnel was not closed:\n%s", out)
	}
	waitPortFree(e.t, e.port)
}

func TestPullIntoNewDatabase(t *testing.T) {
	e := newFakeEnv(t)
	code, out := e.run("", "pull", "my-db", "copy", "--url", fakeRemoteURL)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if got := e.locals(); len(got) != 1 || got["copy"] != "remote rows" {
		t.Fatalf("local databases = %q", got)
	}
	e.checkEnv()
	e.checkTunnelClosed(out)
}

func TestPullRefusesExistingDatabase(t *testing.T) {
	e := newFakeEnv(t)
	e.setLocal("copy", "old rows")
	code, out := e.run("", "pull", "my-db", "copy", "--url", fakeRemoteURL)
	if code != 1 || !strings.Contains(out, "already exists") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if got := e.locals()["copy"]; got != "old rows" {
		t.Fatalf("the existing database was changed to %q", got)
	}
	if len(e.called("pg_dump")) != 0 {
		t.Fatal("pg_dump ran although the pull was refused")
	}
}

func TestPullForceReplaces(t *testing.T) {
	e := newFakeEnv(t)
	e.setLocal("copy", "old rows")
	code, out := e.run("", "pull", "my-db", "copy", "--url", fakeRemoteURL, "--force")
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if got := e.locals(); len(got) != 1 || got["copy"] != "remote rows" {
		t.Fatalf("local databases = %q", got)
	}
	e.checkTunnelClosed(out)
}

func TestPullRestoreFailure(t *testing.T) {
	e := newFakeEnv(t)
	t.Setenv("FAKEPG_RESTORE_FAIL", "could not execute query")
	code, out := e.run("", "pull", "my-db", "copy", "--url", fakeRemoteURL)
	if code != 1 || !strings.Contains(out, "pg_restore reported errors") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if got := e.locals(); len(got) != 0 {
		t.Fatalf("a failed pull left local databases %q", got)
	}
	e.checkTunnelClosed(out)
}

func TestPushIntoEmptyRemote(t *testing.T) {
	e := newFakeEnv(t)
	e.setLocal("copy", "local rows")
	code, out := e.run("", "push", "copy", "my-db", "--url", fakeRemoteURL, "--confirm", "my-db")
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if got := e.remote(); got != "local rows" {
		t.Fatalf("remote = %q", got)
	}
	if r := e.called("pg_restore"); len(r) != 1 || strings.Contains(r[0].detail, "--clean") {
		t.Fatalf("pg_restore calls = %+v", r)
	}
	e.checkEnv()
	e.checkTunnelClosed(out)
}

func TestPushRefusesNonEmptyRemote(t *testing.T) {
	e := newFakeEnv(t)
	e.setLocal("copy", "local rows")
	t.Setenv("FAKEPG_RELATIONS", "3")
	code, out := e.run("", "push", "copy", "my-db", "--url", fakeRemoteURL, "--confirm", "my-db")
	if code != 1 || !strings.Contains(out, "is not empty (3 tables") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if got := e.remote(); got != "remote rows" {
		t.Fatalf("remote changed to %q", got)
	}
	if len(e.called("pg_restore")) != 0 {
		t.Fatal("pg_restore ran although the push was refused")
	}
	e.checkTunnelClosed(out)
}

func TestPushForceCleans(t *testing.T) {
	e := newFakeEnv(t)
	e.setLocal("copy", "local rows")
	t.Setenv("FAKEPG_RELATIONS", "3")
	code, out := e.run("", "push", "copy", "my-db", "--url", fakeRemoteURL, "--confirm", "my-db", "--force")
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if r := e.called("pg_restore"); len(r) != 1 || !strings.Contains(r[0].detail, "--clean --if-exists") {
		t.Fatalf("pg_restore calls = %+v", r)
	}
	if got := e.remote(); got != "local rows" {
		t.Fatalf("remote = %q", got)
	}
}

func TestPushRestoreFailure(t *testing.T) {
	e := newFakeEnv(t)
	e.setLocal("copy", "local rows")
	t.Setenv("FAKEPG_RESTORE_FAIL", "could not execute query")
	code, out := e.run("", "push", "copy", "my-db", "--url", fakeRemoteURL, "--confirm", "my-db")
	if code != 1 || !strings.Contains(out, "pg_restore reported errors") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	e.checkTunnelClosed(out)
}

func TestPullRestoreAbortBlamesRestore(t *testing.T) {
	e := newFakeEnv(t)
	t.Setenv("FAKEPG_RESTORE_ABORT", "could not connect to database")
	code, out := e.run("", "pull", "my-db", "copy", "--url", fakeRemoteURL)
	if code != 1 || !strings.Contains(out, "fly-pg-pull: pg_restore reported errors") || strings.Contains(out, "pg_dump failed") {
		t.Fatalf("exit %d, the error should name pg_restore:\n%s", code, out)
	}
}

func TestPullDumpFailureBlamesDump(t *testing.T) {
	e := newFakeEnv(t)
	t.Setenv("FAKEPG_DUMP_FAIL", "connection to server lost")
	code, out := e.run("", "pull", "my-db", "copy", "--url", fakeRemoteURL)
	if code != 1 || !strings.Contains(out, "fly-pg-pull: pg_dump failed") {
		t.Fatalf("exit %d, the error should name pg_dump:\n%s", code, out)
	}
}

func TestPullForceFailureKeepsExistingDatabase(t *testing.T) {
	for _, fail := range []string{"FAKEPG_DUMP_FAIL", "FAKEPG_RESTORE_FAIL", "FAKEPG_RESTORE_ABORT"} {
		t.Run(fail, func(t *testing.T) {
			e := newFakeEnv(t)
			e.setLocal("copy", "old rows")
			t.Setenv(fail, "failed")
			code, out := e.run("", "pull", "my-db", "copy", "--url", fakeRemoteURL, "--force")
			if code != 1 || !strings.Contains(out, `local database "copy" is unchanged`) {
				t.Fatalf("exit %d:\n%s", code, out)
			}
			if got := e.locals(); len(got) != 1 || got["copy"] != "old rows" {
				t.Fatalf("local databases = %q, want only the old copy", got)
			}
		})
	}
}

func TestPullDropsLeftoverTemporaryDatabase(t *testing.T) {
	e := newFakeEnv(t)
	e.setLocal("fly_pg_pull_tmp_copy", "half a copy")
	code, out := e.run("", "pull", "my-db", "copy", "--url", fakeRemoteURL)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if got := e.locals(); len(got) != 1 || got["copy"] != "remote rows" {
		t.Fatalf("local databases = %q", got)
	}
}

func TestPushRefusesUnreadableTableCount(t *testing.T) {
	e := newFakeEnv(t)
	e.setLocal("copy", "local rows")
	t.Setenv("FAKEPG_RELATIONS", "not a number")
	code, out := e.run("", "push", "copy", "my-db", "--url", fakeRemoteURL, "--confirm", "my-db")
	if code != 1 || !strings.Contains(out, "table count") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if len(e.called("pg_restore")) != 0 {
		t.Fatal("pg_restore ran although the table count was unreadable")
	}
}

func TestPushURLWithoutArgv(t *testing.T) {
	file := filepath.Join(t.TempDir(), "url.txt")
	if err := os.WriteFile(file, []byte(fakeRemoteURL+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, env, stdin, source string
		args                     []string
	}{
		{"environment", fakeRemoteURL, "", "credentials from FLY_PG_PUSH_URL", nil},
		{"file", "", "", "credentials from " + file, []string{"--url-file", file}},
		{"stdin", "", fakeRemoteURL + "\n", "credentials from stdin", []string{"--url-file", "-"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newFakeEnv(t)
			e.setLocal("copy", "local rows")
			t.Setenv("FLY_PG_PUSH_URL", c.env)
			args := append([]string{"push", "copy", "my-db", "--confirm", "my-db"}, c.args...)
			code, out := e.run(c.stdin, args...)
			if code != 0 || !strings.Contains(out, c.source) {
				t.Fatalf("exit %d:\n%s", code, out)
			}
			if got := e.remote(); got != "local rows" {
				t.Fatalf("remote = %q", got)
			}
		})
	}
}

func TestPushNeedsURL(t *testing.T) {
	e := newFakeEnv(t)
	e.setLocal("copy", "local rows")
	t.Setenv("DATABASE_URL", fakeRemoteURL)
	code, out := e.run("", "push", "copy", "my-db", "--confirm", "my-db")
	if code != 1 || !strings.Contains(out, "FLY_PG_PUSH_URL") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
}

func TestURLFileMustHoldOneLine(t *testing.T) {
	e := newFakeEnv(t)
	code, out := e.run(fakeRemoteURL+"\npostgres://other/db\n", "pull", "my-db", "copy", "--url-file", "-")
	if code != 1 || !strings.Contains(out, "one URL on one line") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
}
