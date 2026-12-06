package main

import (
	"bytes"
	"context"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The integration test needs two Postgres servers. CI starts them as service containers; see .github/workflows/ci.yml.
//
//	FLY_PG_PULL_IT_REMOTE  admin URL of the "remote" server, e.g. postgres://postgres:pw@127.0.0.1:5433/postgres
//	PGHOST, PGPORT, PGUSER, PGPASSWORD  the "local" server, as for the CLI itself
//	FLY_PG_PULL_IT_PG_BIN  optional directory of pg_dump, pg_restore and psql
const itSkip = "integration test skipped: set FLY_PG_PULL_IT_REMOTE to a second Postgres server's admin URL. " +
	"CI runs it against two service containers; locally it needs no Docker, only two reachable servers (or two databases on one)."

type itEnv struct {
	t        *testing.T
	psqlBin  string
	pgBin    string
	admin    *url.URL
	password string
	flyLog   string
}

func (e *itEnv) remoteURL(db string) string {
	u := *e.admin
	u.Host = "my-db.flycast:5432"
	u.Path = "/" + db
	q := u.Query()
	q.Set("sslmode", "disable")
	u.RawQuery = q.Encode()
	return u.String()
}

func (e *itEnv) remoteSQL(db, sql string) string {
	e.t.Helper()
	u := *e.admin
	u.Path = "/" + db
	return e.sql(u.String(), sql)
}

func (e *itEnv) localSQL(db, sql string) string {
	e.t.Helper()
	return e.sql(localConn(db), sql)
}

func (e *itEnv) sql(conn, sql string) string {
	e.t.Helper()
	cmd := exec.Command(e.psqlBin, "-X", "-A", "-t", "-q", "-v", "ON_ERROR_STOP=1", "--dbname="+conn, "-c", sql)
	out, err := cmd.CombinedOutput()
	if err != nil {
		e.t.Fatalf("psql %q: %v\n%s", sql, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (e *itEnv) run(stdin string, args ...string) (int, string) {
	e.t.Helper()
	args = append(args, "--fly-bin", fakeFly())
	if e.pgBin != "" {
		args = append(args, "--pg-bin", e.pgBin)
	}
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), args, strings.NewReader(stdin), &stdout, &stderr)
	out := stdout.String() + stderr.String()
	if e.password != "" && strings.Contains(out, e.password) {
		e.t.Fatalf("the remote password appears in the output of %q:\n%s", args, out)
	}
	return code, out
}

func TestIntegration(t *testing.T) {
	raw := os.Getenv("FLY_PG_PULL_IT_REMOTE")
	if raw == "" {
		t.Skip(itSkip)
	}
	admin, err := url.Parse(raw)
	if err != nil {
		t.Fatal("FLY_PG_PULL_IT_REMOTE is not a URL")
	}
	e := &itEnv{t: t, admin: admin, pgBin: os.Getenv("FLY_PG_PULL_IT_PG_BIN"), flyLog: filepath.Join(t.TempDir(), "fly.log")}
	if e.psqlBin, err = findPgTool(e.pgBin, "psql"); err != nil {
		t.Fatal(err)
	}
	if admin.User != nil {
		e.password, _ = admin.User.Password()
	}
	t.Setenv("FAKE_FLY_TARGET", admin.Host)
	t.Setenv("FAKE_FLY_LOG", e.flyLog)
	t.Setenv("DATABASE_URL", "")

	const src, pushed, local = "fpp_it_remote", "fpp_it_pushed", "fpp_it_local"
	cleanup := func() {
		e.remoteSQL("postgres", "DROP DATABASE IF EXISTS "+src)
		e.remoteSQL("postgres", "DROP DATABASE IF EXISTS "+pushed)
		e.localSQL("postgres", "DROP DATABASE IF EXISTS "+local)
		e.localSQL("postgres", "DROP DATABASE IF EXISTS fly_pg_pull_tmp_"+local)
	}
	cleanup()
	t.Cleanup(cleanup)
	e.remoteSQL("postgres", "CREATE DATABASE "+src)
	e.remoteSQL("postgres", "CREATE DATABASE "+pushed)
	e.remoteSQL(src, `CREATE TABLE users (id int PRIMARY KEY, email text NOT NULL);
INSERT INTO users VALUES (1, 'a@example.com'), (2, 'b@example.com'), (3, 'c@example.com');
CREATE TABLE events (id serial PRIMARY KEY, payload text);
INSERT INTO events (payload) SELECT 'event ' || g FROM generate_series(1, 1000) g;`)

	t.Run("pull with --exclude-table-data", func(t *testing.T) {
		code, out := e.run("", "pull", "my-db", local, "--url", e.remoteURL(src), "--exclude-table-data", "events")
		if code != 0 {
			t.Fatalf("exit %d:\n%s", code, out)
		}
		if got := e.localSQL(local, "SELECT count(*) FROM users"); got != "3" {
			t.Fatalf("users = %s", got)
		}
		if got := e.localSQL(local, "SELECT count(*) FROM events"); got != "0" {
			t.Fatalf("events should have its schema but no rows, got %s", got)
		}
		log, _ := os.ReadFile(e.flyLog)
		if !strings.Contains(string(log), ":5432 --app my-db --quiet --watch-stdin") {
			t.Fatalf("fly was not called as fly proxy <port>:5432 --app my-db: %q", log)
		}
		if !strings.Contains(out, "tunnel closed") {
			t.Fatalf("the tunnel should be closed at the end:\n%s", out)
		}
	})

	t.Run("pull refuses an existing local database", func(t *testing.T) {
		code, out := e.run("", "pull", "my-db", local, "--url", e.remoteURL(src))
		if code == 0 || !strings.Contains(out, "already exists") {
			t.Fatalf("exit %d:\n%s", code, out)
		}
	})

	t.Run("pull --force replaces it", func(t *testing.T) {
		code, out := e.run("", "pull", "my-db", local, "--url", e.remoteURL(src), "--force")
		if code != 0 {
			t.Fatalf("exit %d:\n%s", code, out)
		}
		if got := e.localSQL(local, "SELECT count(*) FROM events"); got != "1000" {
			t.Fatalf("events = %s", got)
		}
		if got := e.localSQL("postgres", "SELECT count(*) FROM pg_database WHERE datname LIKE 'fly\\_pg\\_pull\\_tmp%'"); got != "0" {
			t.Fatalf("%s temporary databases left behind", got)
		}
	})

	t.Run("pull --to-file through fly mpg proxy", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "dump.pgc")
		code, out := e.run("", "pull", "abc123", "--mpg", "--to-file", file, "--url", e.remoteURL(src))
		if code != 0 {
			t.Fatalf("exit %d:\n%s", code, out)
		}
		data, err := os.ReadFile(file)
		if err != nil || !bytes.HasPrefix(data, []byte("PGDMP")) {
			t.Fatalf("expected a custom-format archive, err %v", err)
		}
		log, _ := os.ReadFile(e.flyLog)
		if !strings.Contains(string(log), "mpg proxy abc123 --local-port ") {
			t.Fatalf("fly mpg proxy was not called: %q", log)
		}
		if code, out = e.run("", "pull", "abc123", "--mpg", "--to-file", file, "--url", e.remoteURL(src)); code == 0 {
			t.Fatalf("an existing file must not be overwritten without --force:\n%s", out)
		}
	})

	t.Run("push refuses a wrong --confirm", func(t *testing.T) {
		code, out := e.run("", "push", local, "my-db", "--url", e.remoteURL(pushed), "--confirm", "other-db")
		if code == 0 || !strings.Contains(out, "does not match") {
			t.Fatalf("exit %d:\n%s", code, out)
		}
		if got := e.remoteSQL(pushed, countRelationsSQL); got != "0" {
			t.Fatalf("nothing should have been written, found %s relations", got)
		}
	})

	t.Run("push refuses without a terminal or --confirm", func(t *testing.T) {
		code, out := e.run("my-db\n", "push", local, "my-db", "--url", e.remoteURL(pushed))
		if code == 0 || !strings.Contains(out, "--confirm") {
			t.Fatalf("exit %d:\n%s", code, out)
		}
	})

	t.Run("push into an empty database", func(t *testing.T) {
		code, out := e.run("", "push", local, "my-db", "--url", e.remoteURL(pushed), "--confirm", "my-db")
		if code != 0 {
			t.Fatalf("exit %d:\n%s", code, out)
		}
		if got := e.remoteSQL(pushed, "SELECT count(*) FROM users"); got != "3" {
			t.Fatalf("users = %s", got)
		}
	})

	t.Run("push refuses a non-empty database", func(t *testing.T) {
		code, out := e.run("", "push", local, "my-db", "--url", e.remoteURL(pushed), "--confirm", "my-db")
		if code == 0 || !strings.Contains(out, "is not empty") {
			t.Fatalf("exit %d:\n%s", code, out)
		}
	})

	t.Run("push --force restores over it", func(t *testing.T) {
		e.localSQL(local, "INSERT INTO users VALUES (4, 'd@example.com')")
		code, out := e.run("", "push", local, "my-db", "--url", e.remoteURL(pushed), "--confirm", "my-db", "--force")
		if code != 0 {
			t.Fatalf("exit %d:\n%s", code, out)
		}
		if got := e.remoteSQL(pushed, "SELECT count(*) FROM users"); got != "4" {
			t.Fatalf("users = %s", got)
		}
	})
}
