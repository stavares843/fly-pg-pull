// Command fakepg stands in for pg_dump, pg_restore and psql in tests, chosen by the name it is run as.
//
// Local databases are files under FAKEPG_DIR/local, the remote database is FAKEPG_DIR/remote.
// Every call except --version is appended to FAKEPG_LOG as tool|target|args or SQL|PG* variables.
// FAKEPG_DUMP_FAIL fails pg_dump; FAKEPG_RESTORE_FAIL fails pg_restore after it reads the archive,
// FAKEPG_RESTORE_ABORT before; FAKEPG_RELATIONS is the remote table count psql reports.
package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var (
	existsRE = regexp.MustCompile(`^SELECT 1 FROM pg_database WHERE datname = '(.*)'$`)
	dropRE   = regexp.MustCompile(`^DROP DATABASE (IF EXISTS )?"(.*)"$`)
	createRE = regexp.MustCompile(`^CREATE DATABASE "(.*)"$`)
	renameRE = regexp.MustCompile(`^ALTER DATABASE "(.*)" RENAME TO "(.*)"$`)
)

func main() {
	tool := strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe")
	args := os.Args[1:]
	if len(args) == 1 && args[0] == "--version" {
		fmt.Printf("%s (PostgreSQL) %s\n", tool, envOr("FAKEPG_VERSION", "17.2"))
		return
	}
	var conn, sql, file string
	var rest []string
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case strings.HasPrefix(a, "--dbname="):
			conn = strings.TrimPrefix(a, "--dbname=")
		case strings.HasPrefix(a, "--file="):
			file = strings.TrimPrefix(a, "--file=")
		case a == "-c" && i+1 < len(args):
			i++
			sql = args[i]
		default:
			rest = append(rest, a)
		}
	}
	remote := strings.HasPrefix(conn, "postgres")
	target, db := "remote", ""
	if !remote {
		db = localDB(conn)
		target = "local:" + db
	}
	detail := sql
	if tool != "psql" {
		detail = strings.Join(rest, " ")
	}
	logCall(tool, target, detail)

	dir := os.Getenv("FAKEPG_DIR")
	dataPath := filepath.Join(dir, "remote")
	if !remote {
		dataPath = filepath.Join(dir, "local", db)
	}
	switch tool {
	case "psql":
		fmt.Println(runSQL(dir, sql))
	case "pg_dump":
		if msg := os.Getenv("FAKEPG_DUMP_FAIL"); msg != "" {
			fail("pg_dump: error: " + msg)
		}
		data, err := os.ReadFile(dataPath)
		if err != nil {
			fail("pg_dump: error: " + err.Error())
		}
		var out io.Writer = os.Stdout
		if file != "" {
			f, err := os.Create(file)
			if err != nil {
				fail("pg_dump: error: " + err.Error())
			}
			defer f.Close()
			out = f
		}
		// The padding outlasts a pipe buffer, so a reader that stops early breaks the pipe.
		if _, err := fmt.Fprintf(out, "FAKEDUMP %s\n%s", data, make([]byte, 256<<10)); err != nil {
			fail("pg_dump: error: could not write to output file: " + err.Error())
		}
	case "pg_restore":
		if msg := os.Getenv("FAKEPG_RESTORE_ABORT"); msg != "" {
			fail("pg_restore: error: " + msg)
		}
		in := bufio.NewReader(os.Stdin)
		line, err := in.ReadString('\n')
		_, _ = io.Copy(io.Discard, in)
		data, ok := strings.CutPrefix(line, "FAKEDUMP ")
		if err != nil || !ok {
			fail("pg_restore: error: input file does not appear to be a valid archive")
		}
		if msg := os.Getenv("FAKEPG_RESTORE_FAIL"); msg != "" {
			fail("pg_restore: error: " + msg)
		}
		if _, err := os.Stat(dataPath); err != nil && !remote {
			fail(fmt.Sprintf("pg_restore: error: database %q does not exist", db))
		}
		if err := os.WriteFile(dataPath, []byte(strings.TrimSuffix(data, "\n")), 0o600); err != nil {
			fail("pg_restore: error: " + err.Error())
		}
	default:
		fail("fakepg: run as an unknown tool " + tool)
	}
}

func runSQL(dir, sql string) string {
	local := func(name string) string { return filepath.Join(dir, "local", name) }
	exists := func(name string) bool { _, err := os.Stat(local(name)); return err == nil }
	switch {
	case sql == "SHOW server_version_num":
		return envOr("FAKEPG_SERVER_VERSION", "170002")
	case strings.HasPrefix(sql, "SELECT count(*) FROM pg_class"):
		return envOr("FAKEPG_RELATIONS", "0")
	}
	if m := existsRE.FindStringSubmatch(sql); m != nil {
		if exists(m[1]) {
			return "1"
		}
		return ""
	}
	if m := dropRE.FindStringSubmatch(sql); m != nil {
		if !exists(m[2]) && m[1] == "" {
			fail(fmt.Sprintf("ERROR:  database %q does not exist", m[2]))
		}
		_ = os.Remove(local(m[2]))
		return ""
	}
	if m := createRE.FindStringSubmatch(sql); m != nil {
		if exists(m[1]) {
			fail(fmt.Sprintf("ERROR:  database %q already exists", m[1]))
		}
		if err := os.WriteFile(local(m[1]), nil, 0o600); err != nil {
			fail(err.Error())
		}
		return ""
	}
	if m := renameRE.FindStringSubmatch(sql); m != nil {
		if !exists(m[1]) || exists(m[2]) {
			fail(fmt.Sprintf("ERROR:  cannot rename %q to %q", m[1], m[2]))
		}
		if err := os.Rename(local(m[1]), local(m[2])); err != nil {
			fail(err.Error())
		}
		return ""
	}
	fail("fakepg: unsupported SQL: " + sql)
	return ""
}

func localDB(conn string) string {
	s := strings.TrimSuffix(strings.TrimPrefix(conn, "dbname='"), "'")
	return strings.NewReplacer(`\'`, `'`, `\\`, `\`).Replace(s)
}

func logCall(tool, target, detail string) {
	path := os.Getenv("FAKEPG_LOG")
	if path == "" {
		return
	}
	var pg []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(strings.ToUpper(kv), "PG") {
			pg = append(pg, kv)
		}
	}
	sort.Strings(pg)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		fail(err.Error())
	}
	defer f.Close()
	fmt.Fprintf(f, "%s|%s|%s|%s\n", tool, target, strings.ReplaceAll(detail, "\n", " "), strings.Join(pg, ","))
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, msg)
	os.Exit(1)
}
