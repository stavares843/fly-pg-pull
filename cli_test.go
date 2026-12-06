package main

import (
	"reflect"
	"strings"
	"testing"
)

func noEnv(string) string { return "" }

func envWith(kv map[string]string) func(string) string {
	return func(k string) string { return kv[k] }
}

func TestParsePull(t *testing.T) {
	o, err := parseArgs([]string{"pull", "my-db", "localcopy", "--url", "postgres://u:p@h/db"}, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if o.cmd != "pull" || o.app != "my-db" || o.localDB != "localcopy" || o.url != "postgres://u:p@h/db" || o.urlSource != "--url" {
		t.Fatalf("unexpected options: %+v", o)
	}
}

func TestParseFlagsAnywhere(t *testing.T) {
	o, err := parseArgs([]string{"--force", "pull", "--local-port=15432", "my-db", "--verbose", "localcopy"}, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if !o.force || !o.verbose || o.localPort != 15432 || o.app != "my-db" || o.localDB != "localcopy" {
		t.Fatalf("unexpected options: %+v", o)
	}
}

func TestParseExcludeTableData(t *testing.T) {
	o, err := parseArgs([]string{"pull", "a", "b", "--exclude-table-data", "events; logs", "--exclude-table-data=public.audit"}, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"events", "logs", "public.audit"}
	if !reflect.DeepEqual(o.excludeData, want) {
		t.Fatalf("got %v, want %v", o.excludeData, want)
	}
}

func TestParseToFile(t *testing.T) {
	o, err := parseArgs([]string{"pull", "my-db", "--to-file", "dump.pgc"}, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if o.toFile != "dump.pgc" || o.localDB != "" {
		t.Fatalf("unexpected options: %+v", o)
	}
}

func TestParsePush(t *testing.T) {
	o, err := parseArgs([]string{"push", "localcopy", "my-db", "--confirm", "my-db", "--url", "postgres://h/db"}, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if o.cmd != "push" || o.localDB != "localcopy" || o.app != "my-db" || o.confirm != "my-db" {
		t.Fatalf("unexpected options: %+v", o)
	}
}

func TestDatabaseURLFallback(t *testing.T) {
	env := envWith(map[string]string{"DATABASE_URL": "postgres://u:p@h/db"})
	o, err := parseArgs([]string{"pull", "a", "b"}, env)
	if err != nil {
		t.Fatal(err)
	}
	if o.url != "postgres://u:p@h/db" || o.urlSource != "DATABASE_URL" {
		t.Fatalf("pull should read DATABASE_URL: %+v", o)
	}
	o, err = parseArgs([]string{"push", "b", "a"}, env)
	if err != nil {
		t.Fatal(err)
	}
	if o.url != "" {
		t.Fatalf("push must not read DATABASE_URL, got %q", o.url)
	}
	o, err = parseArgs([]string{"pull", "a", "b", "--url", "postgres://x/y"}, env)
	if err != nil || o.url != "postgres://x/y" {
		t.Fatalf("--url should win over DATABASE_URL: %+v %v", o, err)
	}
}

func TestParseHelpAndVersion(t *testing.T) {
	for _, a := range []string{"-h", "--help"} {
		o, err := parseArgs([]string{a}, noEnv)
		if err != nil || !o.help {
			t.Fatalf("%s: %+v %v", a, o, err)
		}
	}
	o, err := parseArgs([]string{"--version"}, noEnv)
	if err != nil || !o.showVersion {
		t.Fatalf("--version: %+v %v", o, err)
	}
}

func TestParseErrors(t *testing.T) {
	cases := map[string][]string{
		"missing command":        {},
		"unknown command":        {"clone", "a", "b"},
		"pull needs local-db":    {"pull", "a"},
		"pull too many":          {"pull", "a", "b", "c"},
		"to-file plus local-db":  {"pull", "a", "b", "--to-file", "x"},
		"push to-file":           {"push", "b", "a", "--to-file", "x"},
		"push needs app":         {"push", "b"},
		"unknown flag":           {"pull", "a", "b", "--yes"},
		"flag without value":     {"pull", "a", "b", "--url"},
		"bool with value":        {"pull", "a", "b", "--force=true"},
		"port not a number":      {"pull", "a", "b", "--local-port", "abc"},
		"port out of range":      {"pull", "a", "b", "--local-port", "70000"},
		"app looks like a flag":  {"pull", "--", "-x", "b"},
		"app with spaces":        {"pull", "my app", "b"},
		"local db url":           {"pull", "a", "postgres://localhost/b"},
		"confirm on pull":        {"pull", "a", "b", "--confirm", "a"},
		"mpg with direct":        {"pull", "a", "b", "--mpg", "--direct"},
		"local-port with direct": {"pull", "a", "b", "--direct", "--local-port", "5000"},
		"push local db url":      {"push", "postgresql://h/b", "a"},
		"url and url-file":       {"pull", "a", "b", "--url", "postgres://h/db", "--url-file", "u.txt"},
	}
	for name, args := range cases {
		if _, err := parseArgs(args, noEnv); err == nil {
			t.Errorf("%s: expected an error for %q", name, strings.Join(args, " "))
		}
	}
}

func TestPushURLFromEnvironment(t *testing.T) {
	env := envWith(map[string]string{"FLY_PG_PUSH_URL": "postgres://u:p@h/push", "DATABASE_URL": "postgres://u:p@h/dev"})
	o, err := parseArgs([]string{"push", "b", "a"}, env)
	if err != nil || o.url != "postgres://u:p@h/push" || o.urlSource != "FLY_PG_PUSH_URL" {
		t.Fatalf("push should read FLY_PG_PUSH_URL: %+v %v", o, err)
	}
	o, err = parseArgs([]string{"pull", "a", "b"}, env)
	if err != nil || o.url != "postgres://u:p@h/dev" {
		t.Fatalf("pull should read DATABASE_URL, not FLY_PG_PUSH_URL: %+v %v", o, err)
	}
	o, err = parseArgs([]string{"push", "b", "a", "--url-file", "u.txt"}, env)
	if err != nil || o.url != "" || o.urlFile != "u.txt" {
		t.Fatalf("--url-file should win over the environment: %+v %v", o, err)
	}
}
