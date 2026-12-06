package main

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

const usage = `fly-pg-pull copies a Fly.io Postgres database into a local one, and back.

Usage:
  fly-pg-pull pull <fly-app> <local-db> [flags]
  fly-pg-pull pull <fly-app> --to-file <path> [flags]
  fly-pg-pull push <local-db> <fly-app> [flags]

Flags:
  --url-file <path>           read the remote postgres:// URL from a file; - reads stdin.
                              Without it, pull reads $DATABASE_URL and push $FLY_PG_PUSH_URL.
                              The URL's host and port are replaced by the tunnel's.
  --url <url>                 the URL on the command line, where other local users
                              can read it with ps: prefer the two above
  --mpg                       <fly-app> is a Managed Postgres cluster ID (fly mpg proxy)
  --direct                    no tunnel: connect to the URL as given (WireGuard, public IP)
  --to-file <path>            pull: write the custom-format dump to a file instead
  --exclude-table-data <t>    dump the table's schema but not its rows; repeat or use ';'
  --force                     pull: replace an existing local database (after the copy
                              succeeds) or file
                              push: restore over a non-empty remote database
  --confirm <fly-app>         push: confirm without the interactive prompt
  --local-port <n>            local port for the tunnel (default: a free port)
  --pg-bin <dir>              directory holding pg_dump, pg_restore and psql
  --fly-bin <path>            the Fly CLI (default: fly, then flyctl, on PATH)
  --verbose                   pass --verbose to pg_dump and pg_restore
  -h, --help                  show this help
  --version                   print the version

The local server is found through the usual libpq variables:
PGHOST, PGPORT, PGUSER and PGPASSWORD.
`

type options struct {
	cmd         string
	app         string
	localDB     string
	url         string
	urlFile     string
	urlSource   string
	mpg         bool
	direct      bool
	force       bool
	verbose     bool
	toFile      string
	confirm     string
	pgBin       string
	flyBin      string
	excludeData []string
	localPort   int
	help        bool
	showVersion bool
}

var appNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*$`)

func parseArgs(args []string, getenv func(string) string) (options, error) {
	var o options
	var pos []string
	strFlags := map[string]*string{
		"--url": &o.url, "--url-file": &o.urlFile, "--to-file": &o.toFile, "--confirm": &o.confirm,
		"--pg-bin": &o.pgBin, "--fly-bin": &o.flyBin,
	}
	boolFlags := map[string]*bool{
		"--mpg": &o.mpg, "--direct": &o.direct, "--force": &o.force, "--verbose": &o.verbose,
		"--help": &o.help, "-h": &o.help, "--version": &o.showVersion,
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			pos = append(pos, a)
			continue
		}
		name, val, hasVal := strings.Cut(a, "=")
		if b, ok := boolFlags[name]; ok {
			if hasVal {
				return o, fmt.Errorf("%s takes no value", name)
			}
			*b = true
			continue
		}
		if strFlags[name] == nil && name != "--exclude-table-data" && name != "--local-port" {
			return o, fmt.Errorf("unknown flag %s", name)
		}
		if !hasVal {
			if i+1 >= len(args) {
				return o, fmt.Errorf("%s needs a value", name)
			}
			i++
			val = args[i]
		}
		switch name {
		case "--exclude-table-data":
			for _, t := range strings.Split(val, ";") {
				if t = strings.TrimSpace(t); t != "" {
					o.excludeData = append(o.excludeData, t)
				}
			}
		case "--local-port":
			n, err := strconv.Atoi(val)
			if err != nil || n < 1 || n > 65535 {
				return o, errors.New("--local-port must be a port number from 1 to 65535")
			}
			o.localPort = n
		default:
			*strFlags[name] = val
		}
	}
	if o.help || o.showVersion {
		return o, nil
	}
	if len(pos) == 0 {
		return o, errors.New("missing command: pull or push")
	}
	o.cmd, pos = pos[0], pos[1:]
	switch o.cmd {
	case "pull":
		switch {
		case o.toFile != "" && len(pos) == 1:
			o.app = pos[0]
		case o.toFile == "" && len(pos) == 2:
			o.app, o.localDB = pos[0], pos[1]
		default:
			return o, errors.New("usage: pull <fly-app> <local-db>, or pull <fly-app> --to-file <path>")
		}
	case "push":
		if o.toFile != "" {
			return o, errors.New("--to-file only applies to pull")
		}
		if len(pos) != 2 {
			return o, errors.New("usage: push <local-db> <fly-app>")
		}
		o.localDB, o.app = pos[0], pos[1]
	default:
		return o, fmt.Errorf("unknown command %q: use pull or push", o.cmd)
	}
	if !appNameRE.MatchString(o.app) {
		return o, fmt.Errorf("%q is not a Fly app name or cluster ID", o.app)
	}
	if strings.Contains(o.localDB, "://") || strings.ContainsRune(o.localDB, 0) {
		return o, errors.New("the local database must be a name; point PGHOST, PGPORT, PGUSER and PGPASSWORD at the local server")
	}
	if o.confirm != "" && o.cmd != "push" {
		return o, errors.New("--confirm only applies to push")
	}
	if o.mpg && o.direct {
		return o, errors.New("--mpg and --direct cannot be combined: --direct opens no tunnel")
	}
	if o.direct && o.localPort != 0 {
		return o, errors.New("--local-port has no effect with --direct")
	}
	// push never reads DATABASE_URL: in a dev shell it usually names some other database.
	envVar := map[string]string{"pull": "DATABASE_URL", "push": "FLY_PG_PUSH_URL"}[o.cmd]
	switch {
	case o.url != "" && o.urlFile != "":
		return o, errors.New("--url and --url-file cannot be combined")
	case o.url != "":
		o.urlSource = "--url"
	case o.urlFile != "":
	case getenv(envVar) != "":
		o.url, o.urlSource = getenv(envVar), envVar
	}
	return o, nil
}
