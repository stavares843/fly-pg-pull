package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

const tunnelTimeout = 60 * time.Second

type runner struct {
	opts        options
	stdin       io.Reader
	log         *redactWriter
	red         *redactor
	tools       tools
	interactive bool
}

func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	red := &redactor{}
	log := newRedactWriter(stderr, red)
	defer log.Flush()
	opts, err := parseArgs(args, os.Getenv)
	if err != nil {
		fmt.Fprintf(log, "fly-pg-pull: %v\nRun fly-pg-pull --help for usage.\n", err)
		return 2
	}
	if opts.help {
		fmt.Fprint(stdout, usage)
		return 0
	}
	if opts.showVersion {
		fmt.Fprintln(stdout, "fly-pg-pull", version)
		return 0
	}
	r := &runner{opts: opts, stdin: stdin, log: log, red: red, interactive: isTerminal(stdin)}
	if opts.cmd == "pull" {
		err = r.pull(ctx)
	} else {
		err = r.push(ctx)
	}
	if ctx.Err() != nil {
		fmt.Fprintln(log, "fly-pg-pull: interrupted; the tunnel is closed.")
		return 130
	}
	if err != nil {
		fmt.Fprintf(log, "fly-pg-pull: %v\n", err)
		return 1
	}
	return 0
}

func (r *runner) logf(format string, a ...any) { fmt.Fprintf(r.log, "==> "+format+"\n", a...) }

func (r *runner) findTools() error {
	var err error
	for _, t := range []struct {
		dst  *string
		name string
	}{{&r.tools.pgDump, "pg_dump"}, {&r.tools.pgRestore, "pg_restore"}, {&r.tools.psql, "psql"}} {
		if *t.dst, err = findPgTool(r.opts.pgBin, t.name); err != nil {
			return err
		}
	}
	if !r.opts.direct {
		r.tools.fly, err = findFly(r.opts.flyBin)
	}
	return err
}

func (r *runner) remote() (remote, error) {
	if r.opts.urlFile != "" {
		if err := r.readURLFile(); err != nil {
			return remote{}, err
		}
	}
	if r.opts.url == "" {
		if r.opts.cmd == "push" {
			return remote{}, errors.New("push needs the remote URL: set FLY_PG_PUSH_URL or pass --url-file. " +
				"It never reads DATABASE_URL, which usually names some other database")
		}
		return remote{}, errors.New("no remote connection URL: set DATABASE_URL or pass --url-file.\n" +
			"  Fly Postgres: postgres://postgres:<password>@localhost/<db>.\n" +
			"  Managed Postgres: the connection string from the cluster's page in the Fly.io dashboard.\n" +
			"  Only the user, password, database and options are used: the tunnel replaces host and port.")
	}
	rem, err := parseRemoteURL(r.opts.url)
	if err != nil {
		return remote{}, fmt.Errorf("%s: %w", r.opts.urlSource, err)
	}
	r.red.add(rem.password)
	r.logf("credentials from %s: %s", r.opts.urlSource, rem.display())
	return rem, nil
}

func (r *runner) readURLFile() error {
	path := r.opts.urlFile
	var data []byte
	var err error
	if path == "-" {
		if r.interactive {
			return errors.New("--url-file - reads the URL from a pipe, not from a terminal: pipe it in, or name a file")
		}
		data, err = io.ReadAll(io.LimitReader(r.stdin, 64<<10))
		r.opts.urlSource = "stdin"
	} else {
		data, err = os.ReadFile(path)
		r.opts.urlSource = path
	}
	if err != nil {
		return fmt.Errorf("reading --url-file: %w", err)
	}
	u := strings.TrimSpace(string(data))
	if u == "" || strings.ContainsAny(u, "\r\n") {
		return fmt.Errorf("--url-file %s must hold one URL on one line", path)
	}
	r.opts.url = u
	return nil
}

func (r *runner) connect(ctx context.Context, rem remote) (string, func(), error) {
	if r.opts.direct {
		return rem.conn(), func() {}, nil
	}
	port := r.opts.localPort
	if port == 0 {
		var err error
		if port, err = probePort(0); err != nil {
			return "", nil, err
		}
	}
	args := tunnelArgs(r.opts, port)
	r.logf("opening a tunnel: %s %s", r.tools.fly, strings.Join(args, " "))
	t, err := startTunnel(ctx, r.tools.fly, args, port, tunnelTimeout)
	if err != nil {
		return "", nil, err
	}
	return rem.via("127.0.0.1", port), func() {
		t.stop()
		r.logf("tunnel closed")
	}, nil
}

// remoteMajor retries while the tunnel's first connection is still being set up.
func (r *runner) remoteMajor(ctx context.Context, conn string, env []string) (int, error) {
	var last error
	for attempt := 0; attempt < 5; attempt++ {
		out, err := psql(ctx, r.tools.psql, conn, env, "SHOW server_version_num")
		if err == nil {
			return parseServerVersionNum(out)
		}
		last = err
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	return 0, fmt.Errorf("connecting to the remote database: %w", last)
}

func (r *runner) localMajor(ctx context.Context, db string) (int, error) {
	out, err := psql(ctx, r.tools.psql, localConn(db), nil, "SHOW server_version_num")
	if err != nil {
		return 0, fmt.Errorf("connecting to the local server: %w", err)
	}
	return parseServerVersionNum(out)
}

func (r *runner) localDBExists(ctx context.Context, db string) (bool, error) {
	out, err := r.localSQL(ctx, "SELECT 1 FROM pg_database WHERE datname = "+quoteLiteral(db))
	if err != nil {
		return false, fmt.Errorf("connecting to the local server (database postgres; set PGHOST, PGPORT, PGUSER, PGPASSWORD): %w", err)
	}
	return out == "1", nil
}

func (r *runner) checkToolVersions(ctx context.Context, source, target int) error {
	dump, err := toolMajor(ctx, r.tools.pgDump)
	if err != nil {
		return err
	}
	restore := 0
	if target != 0 {
		if restore, err = toolMajor(ctx, r.tools.pgRestore); err != nil {
			return err
		}
	}
	problems, warnings := checkVersions(versions{dump: dump, restore: restore, source: source, target: target})
	for _, w := range warnings {
		r.logf("warning: %s", w)
	}
	if len(problems) > 0 {
		return fmt.Errorf("version mismatch:\n  %s", strings.Join(problems, "\n  "))
	}
	return nil
}

func (r *runner) pull(ctx context.Context) error {
	o := r.opts
	if err := r.findTools(); err != nil {
		return err
	}
	rem, err := r.remote()
	if err != nil {
		return err
	}
	exists := false
	if o.toFile != "" {
		if _, err := os.Stat(o.toFile); err == nil && !o.force {
			return fmt.Errorf("%s already exists; pass --force to overwrite it", o.toFile)
		}
	} else {
		if exists, err = r.localDBExists(ctx, o.localDB); err != nil {
			return err
		}
		if exists && !o.force {
			return fmt.Errorf("local database %q already exists. Drop it (dropdb %s) or pass --force to replace it", o.localDB, o.localDB)
		}
	}
	conn, closeTunnel, err := r.connect(ctx, rem)
	if err != nil {
		return err
	}
	defer closeTunnel()
	env := remoteEnv(rem.password)
	source, err := r.remoteMajor(ctx, conn, env)
	if err != nil {
		return err
	}
	target := 0
	if o.toFile == "" {
		if target, err = r.localMajor(ctx, "postgres"); err != nil {
			return err
		}
	}
	r.logf("remote server: PostgreSQL %s", majorString(source))
	if err := r.checkToolVersions(ctx, source, target); err != nil {
		return err
	}

	if o.toFile != "" {
		r.logf("dumping to %s", o.toFile)
		args := append(dumpArgs(conn, o), "--file="+o.toFile)
		if err := command(ctx, r.tools.pgDump, args, env, r.log).Run(); err != nil {
			return fmt.Errorf("pg_dump failed (%v); see its messages above", err)
		}
		r.logf("done: restore it with pg_restore --no-owner --no-acl --dbname=<db> %s", o.toFile)
		return nil
	}

	// The copy lands in a temporary database so a failed pull leaves an existing one untouched.
	tmp := "fly_pg_pull_tmp_" + o.localDB
	if _, err := r.localSQL(ctx, "DROP DATABASE IF EXISTS "+quoteIdent(tmp)); err != nil {
		return fmt.Errorf("dropping the leftover temporary database %q: %w", tmp, err)
	}
	if _, err := r.localSQL(ctx, "CREATE DATABASE "+quoteIdent(tmp)); err != nil {
		return fmt.Errorf("creating %q: %w", tmp, err)
	}
	discard := func(cause error) error {
		if _, err := r.localSQL(context.Background(), "DROP DATABASE IF EXISTS "+quoteIdent(tmp)); err != nil {
			r.logf("warning: could not drop the temporary database %q: %v", tmp, err)
		}
		if exists {
			r.logf("local database %q is unchanged", o.localDB)
		}
		return cause
	}
	r.logf("copying %s into temporary local database %q", rem.display(), tmp)
	dump := command(ctx, r.tools.pgDump, dumpArgs(conn, o), env, r.log)
	restore := command(ctx, r.tools.pgRestore, restoreArgs(localConn(tmp), o, false), nil, r.log)
	if err := pipe(dump, restore); err != nil {
		return discard(err)
	}
	if exists {
		r.logf("replacing local database %q (--force)", o.localDB)
		if _, err := r.localSQL(ctx, "DROP DATABASE "+quoteIdent(o.localDB)); err != nil {
			return discard(fmt.Errorf("dropping %q: %w", o.localDB, err))
		}
	}
	if _, err := r.localSQL(ctx, "ALTER DATABASE "+quoteIdent(tmp)+" RENAME TO "+quoteIdent(o.localDB)); err != nil {
		return fmt.Errorf("renaming %q to %q; the copy is in %q: %w", tmp, o.localDB, tmp, err)
	}
	r.logf("done: pulled %s into %q", o.app, o.localDB)
	return nil
}

func (r *runner) localSQL(ctx context.Context, sql string) (string, error) {
	return psql(ctx, r.tools.psql, localConn("postgres"), nil, sql)
}

func (r *runner) push(ctx context.Context) error {
	o := r.opts
	if err := r.findTools(); err != nil {
		return err
	}
	rem, err := r.remote()
	if err != nil {
		return err
	}
	exists, err := r.localDBExists(ctx, o.localDB)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("local database %q does not exist", o.localDB)
	}
	source, err := r.localMajor(ctx, o.localDB)
	if err != nil {
		return err
	}
	conn, closeTunnel, err := r.connect(ctx, rem)
	if err != nil {
		return err
	}
	defer closeTunnel()
	env := remoteEnv(rem.password)
	target, err := r.remoteMajor(ctx, conn, env)
	if err != nil {
		return err
	}
	r.logf("remote server: PostgreSQL %s", majorString(target))
	if err := r.checkToolVersions(ctx, source, target); err != nil {
		return err
	}
	out, err := psql(ctx, r.tools.psql, conn, env, countRelationsSQL)
	if err != nil {
		return fmt.Errorf("inspecting the remote database: %w", err)
	}
	n, err := strconv.Atoi(out)
	if err != nil {
		return fmt.Errorf("could not read the remote database's table count from %q; nothing was written", out)
	}
	if n > 0 && !o.force {
		return fmt.Errorf("the remote database %q is not empty (%d tables, views or sequences). push only writes into an empty database; "+
			"pass --force to restore over it with pg_restore --clean --if-exists, which drops and recreates every object in the dump", rem.dbname(), n)
	}
	fmt.Fprintf(r.log, "\n !  This writes local database %q into %s on %s.\n", o.localDB, rem.display(), o.app)
	if n > 0 {
		fmt.Fprintf(r.log, " !  The remote database holds %d tables, views or sequences; objects that are also in the dump are dropped and replaced.\n", n)
	}
	if err := confirmTarget(r.stdin, r.log, o.app, o.confirm, r.interactive); err != nil {
		return err
	}
	r.logf("pushing %q to %s", o.localDB, o.app)
	dump := command(ctx, r.tools.pgDump, dumpArgs(localConn(o.localDB), o), nil, r.log)
	restore := command(ctx, r.tools.pgRestore, restoreArgs(conn, o, n > 0), env, r.log)
	if err := pipe(dump, restore); err != nil {
		return err
	}
	r.logf("done: pushed %q to %s", o.localDB, o.app)
	return nil
}
