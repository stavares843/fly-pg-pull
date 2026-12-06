# fly-pg-pull

Copy a Fly.io Postgres database into a local one with one command, the way
`heroku pg:pull` does, and push a local one back with guard rails.

![Terminal animation of fly-pg-pull running](https://raw.githubusercontent.com/stavares843/fly-pg-pull/main/docs/fly-pg-pull.gif)

It opens the tunnel with `fly proxy` (or `fly mpg proxy` for Managed Postgres),
streams `pg_dump --format=custom --no-owner --no-acl` into `pg_restore`, and
closes the tunnel when it is done, fails or is interrupted.

```
$ fly-pg-pull pull my-db myapp_dev --url-file ~/.config/fly-pg-pull/my-db.url --exclude-table-data events
==> credentials from /home/me/.config/fly-pg-pull/my-db.url: postgres://postgres:****@my-db.flycast:5432/myapp
==> opening a tunnel: /usr/local/bin/fly proxy 54012:5432 --app my-db --quiet --watch-stdin
==> remote server: PostgreSQL 16
==> copying postgres://postgres:****@my-db.flycast:5432/myapp into local database "myapp_dev"
==> done: pulled my-db into "myapp_dev"
==> tunnel closed
```

## Why

Heroku has `pg:pull` and `pg:push`. On Fly.io the same job is three terminals:
start `fly proxy`, work out the right URL for it, run `pg_dump` into
`pg_restore` with the right flags, then remember to stop the proxy. The usual
ways it goes wrong are quiet ones: a `pg_dump` older than the server, a
restore into a database that already held something, a password pasted into a
command line that ends up in shell history and `ps`. This tool does the three
steps and checks for those.

## Install

Download a binary for macOS, Linux or Windows from the releases page, or:

```sh
go install github.com/stavares843/fly-pg-pull@latest
```

Every release archive is listed in `checksums.txt`, and the checksums file
carries a GitHub artifact attestation:

```sh
gh attestation verify fly-pg-pull_1.0.0_darwin_arm64.tar.gz --repo stavares843/fly-pg-pull
```

It also needs:

- the [Fly CLI](https://docs.fly.io/flyctl/install/) (`fly` or `flyctl` on
  `PATH`), unless you use `--direct`;
- the PostgreSQL client tools `pg_dump`, `pg_restore` and `psql`, at least
  as new as the server you dump from. Point `--pg-bin` at another
  installation's `bin` directory when the one on `PATH` is too old.

### Why Go

The people who need this already have two native tools installed, `fly` and
the Postgres client, and probably no reason to install a language runtime for
a third. Go builds one static binary per platform with no runtime and, here,
no dependencies outside the standard library. A Node CLI would need Node 20+
on the machine first; `npx` is easy where Node already is, and nowhere else.

## Usage

```sh
fly-pg-pull pull <fly-app> <local-db> [flags]
fly-pg-pull pull <fly-app> --to-file <path> [flags]
fly-pg-pull push <local-db> <fly-app> [flags]
```

The argument order follows Heroku's: `pg:pull <source> <local>` and
`pg:push <local> <target>`.

```sh
# Fly Postgres app "my-db" into a new local database; the file holds postgres://postgres:PASSWORD@localhost/myapp
fly-pg-pull pull my-db myapp_dev --url-file ~/.config/fly-pg-pull/my-db.url

# With no --url-file, pull reads DATABASE_URL from the environment
fly-pg-pull pull my-db myapp_dev

# The URL piped in from a password manager
pass show fly/my-db-url | fly-pg-pull pull my-db myapp_dev --url-file -

# Skip the rows of big tables but keep their schema; repeat, or separate with ';' as Heroku does
fly-pg-pull pull my-db myapp_dev --exclude-table-data 'events;audit_log' --exclude-table-data public.sessions

# Replace a local database that already exists
fly-pg-pull pull my-db myapp_dev --force

# Managed Postgres: the first argument is the cluster ID
fly-pg-pull pull --mpg 1a2b3c4d5e6f myapp_dev --url-file ~/.config/fly-pg-pull/mpg.url

# A file instead of a database (custom format, for pg_restore)
fly-pg-pull pull my-db --to-file prod.dump

# The local server is reached through the usual libpq variables
PGHOST=localhost PGPORT=5433 PGUSER=me fly-pg-pull pull my-db myapp_dev

# A pg_dump that matches a newer server
fly-pg-pull pull my-db myapp_dev --pg-bin /opt/homebrew/opt/postgresql@17/bin

# Push a local database into an empty remote one; push reads FLY_PG_PUSH_URL, never DATABASE_URL
fly-pg-pull push myapp_dev my-db

# Or from a file
fly-pg-pull push myapp_dev my-db --url-file ~/.config/fly-pg-pull/staging.url
```

| Flag | |
| --- | --- |
| `--url-file <path>` | Read the remote `postgres://` URL from a file, or from stdin with `-` (piped, not typed). Without it, `pull` reads `$DATABASE_URL` and `push` reads `$FLY_PG_PUSH_URL`. With a tunnel only the user, password, database name and query options are used: host and port become the tunnel's. |
| `--url <url>` | The URL as an argument. Avoid it when the URL holds a password: other users on the machine can read every process's arguments with `ps`. |
| `--mpg` | The first argument is a Managed Postgres cluster ID; the tunnel is `fly mpg proxy`. |
| `--direct` | No tunnel: connect to the URL as given (over WireGuard, or a public address). |
| `--to-file <path>` | `pull` only: write the custom-format dump to a file. Refuses an existing file unless `--force`. |
| `--exclude-table-data <table>` | Passed to `pg_dump`: the table is created, its rows are not copied. Repeatable; `;` separates several. |
| `--force` | `pull`: replace an existing local database once the new copy has restored in full. `push`: restore into a non-empty remote database with `pg_restore --clean --if-exists`. |
| `--confirm <fly-app>` | `push` only: confirm without the prompt, for scripts. Must match the app exactly. |
| `--local-port <n>` | Local end of the tunnel. Default: a free port. Refused if the port is already taken. |
| `--pg-bin <dir>` | Directory holding `pg_dump`, `pg_restore` and `psql`. |
| `--fly-bin <path>` | The Fly CLI. Default: `fly`, then `flyctl`, on `PATH`. |
| `--verbose` | Passed to `pg_dump` and `pg_restore`. |

Exit codes: 0 done, 1 failed or refused, 2 bad arguments, 130 interrupted.

### Where the credentials come from

Only from `--url-file`, `--url`, or the environment: `DATABASE_URL` for
`pull`, `FLY_PG_PUSH_URL` for `push`. fly-pg-pull never runs
`fly ssh`, `fly secrets` or anything else that reads an app's environment.

- **Fly Postgres apps**: user `postgres` and its password (the one set or shown
  when the cluster was created). Fly's own guide connects the same way, with
  `fly proxy 15432:5432 -a <postgres-app-name>` and
  `psql postgres://postgres:<password>@localhost:15432`
  ([Connect with flyctl](https://docs.fly.io/postgres/connecting/connecting-with-flyctl/)).
- **Managed Postgres**: the connection string from the cluster's page in the
  dashboard. Fly's guide uses it with `fly mpg proxy` by replacing the
  `flympg.net` host with `localhost`
  ([Create and connect](https://docs.fly.io/mpg/create-and-connect/)); this
  tool replaces host and port itself.

## Safety

- **Secrets stay out of argv and output.** The password is taken out of the
  URL and given to `pg_dump`, `pg_restore` and `psql` in `PGPASSWORD`, so it
  never shows in their arguments. fly-pg-pull's own arguments are another
  matter: a URL passed with `--url` is readable by every local user through
  `ps`, and lands in shell history. Use `--url-file` or the environment
  variable instead. Everything printed,
  including the tools' own error messages and the tunnel's output, is masked:
  the password itself in plain and URL-encoded forms, and anything shaped like
  `postgres://user:...@`, `password=...` or `PGPASSWORD=...`. URL parse errors
  never echo the URL.
- **pull never writes into an existing database.** Like Heroku, it refuses
  when the local database exists. `--force` replaces it, but only after the
  copy has restored without errors into a temporary database
  (`fly_pg_pull_tmp_<local-db>`), which is then renamed; if the dump or the
  restore fails, the temporary database is dropped and the old one is kept.
- **push only writes into an empty database**, the way Heroku requires one.
  It counts the tables, views and sequences outside the system schemas and
  refuses if there are any, unless `--force`.
- **push asks for the app name.** It prints what it is about to overwrite and
  waits for the app name to be typed. Without a terminal it refuses unless
  `--confirm <fly-app>` names the app.
- **push needs its own URL**: `--url-file`, `FLY_PG_PUSH_URL` or `--url`, never
  `DATABASE_URL`, which in a development shell usually points at some other
  database.
- **Version checks before anything is written.** `pg_dump` older than the
  source server is refused (pg_dump will not dump a newer server), as is a
  `pg_restore` older than `pg_dump`. A target server older than the source,
  or a `pg_dump` newer than the target, is a warning: some objects or settings
  may fail and `pg_restore` carries on past them.
- **The tunnel is always closed**: on success, on failure, on Ctrl-C and on
  SIGTERM. `fly proxy` is started with `--watch-stdin`, so it also exits if
  fly-pg-pull is killed outright. A busy `--local-port` is refused before fly
  starts, so the copy cannot end up talking to some other server on that port.
- **The remote environment is clean.** `PGHOST`, `PGUSER`, `PGPASSWORD` and the
  other `PG*` variables describe the local server; they are removed from the
  environment of every command that talks to the remote one.

## Limits

- **Never run against a real Fly.io account.** The `fly` flags used were
  checked against Fly's current docs (listed below), and the copy itself is
  tested end to end with a fake `fly` that forwards the port to a second
  Postgres server. Fly's own behaviour behind the proxy is not exercised.
- **Fly Postgres apps** (the unmanaged kind) are marked by Fly as no longer
  supported. `fly proxy <port>:5432 --app <app>` is what Fly documents for
  them, and it is what this tool runs. On a cluster with replicas the tunnel
  is not guaranteed to reach the primary; a `pull` from a replica works, a
  `push` into one fails as read-only. Use `--direct` with a WireGuard
  connection and a URL that names the primary when that matters.
- **Managed Postgres** support is `fly mpg proxy <cluster-id> --local-port <n>`
  and a connection string you supply. `fly mpg proxy` documents no
  `--watch-stdin`, so if fly-pg-pull is killed with SIGKILL the proxy can be
  left running. Ctrl-C and SIGTERM still close it.
- **No lookup of credentials.** You supply the URL; nothing is read from the
  app, from `fly secrets` or over `fly ssh`.
- **`push --force` does not empty the database.** `--clean --if-exists` drops
  and recreates the objects in the dump; anything else in the remote database
  stays.
- **pg_restore errors do not stop the restore**, as with Heroku. They are
  printed and the exit code is 1. On `push` most of the data is usually there;
  `pull` discards its temporary copy instead, so to keep a partial copy use
  `--to-file` and run `pg_restore` by hand.
- **One stream, one job.** The dump is streamed, so `pg_restore --jobs` (which
  needs a file) is not used. For very large databases, `--to-file` then a
  parallel `pg_restore` by hand is faster.
- **The local database is a name**, not a URL; the local server comes from
  `PGHOST`, `PGPORT`, `PGUSER` and `PGPASSWORD`, and the `postgres` database
  must exist there for the existence check.
- **Remote URLs are single-host.** Options such as `sslmode` or
  `sslrootcert` go in the URL's query string, since remote commands get no
  `PG*` variables.

## Docs this follows

- [`fly proxy`](https://docs.fly.io/flyctl/proxy/): `<local:remote>`, `-a, --app`, `-q, --quiet`, `--watch-stdin`, default bind `127.0.0.1`.
- [`fly mpg proxy`](https://docs.fly.io/flyctl/mpg-proxy/): `<CLUSTER ID>`, `-p, --local-port` (default 16380), default bind `127.0.0.1`.
- [Connect to Fly Postgres with flyctl](https://docs.fly.io/postgres/connecting/connecting-with-flyctl/)
- [Managed Postgres: create and connect](https://docs.fly.io/mpg/create-and-connect/)
- [Heroku `pg:pull` and `pg:push`](https://devcenter.heroku.com/articles/managing-heroku-postgres-using-cli#pg-push-and-pg-pull)
- [`pg_dump`](https://www.postgresql.org/docs/current/app-pgdump.html) and [`pg_restore`](https://www.postgresql.org/docs/current/app-pgrestore.html)

## Development

```sh
go test ./...                     # unit tests, plus pull and push against fake fly and Postgres tools
go build .
```

`go test` builds `internal/fakefly`, a stand-in for `fly` that answers
`proxy` and `mpg proxy` by forwarding the local port to `FAKE_FLY_TARGET`,
and `internal/fakepg`, which plays `pg_dump`, `pg_restore` and `psql` with
databases kept as files, so pull and push run end to end without a server.

The integration test runs the whole pull and push against two Postgres
servers. CI starts them as service containers. It is skipped unless
`FLY_PG_PULL_IT_REMOTE` is set; to run it elsewhere, point that at the
"remote" server and the `PG*` variables at the "local" one (the same server
works: the test uses its own `fpp_it_*` databases and drops them after):

```sh
FLY_PG_PULL_IT_REMOTE=postgres://postgres:pw@127.0.0.1:5433/postgres \
PGHOST=127.0.0.1 PGPORT=5432 PGUSER=postgres \
go test -run TestIntegration -v .
```

`FLY_PG_PULL_IT_PG_BIN` picks the client tools for the test, like `--pg-bin`.

Releases are built by GoReleaser on a `v*` tag for macOS, Linux and Windows
(amd64 and arm64), with `checksums.txt` and a build provenance attestation.

## License

MIT
