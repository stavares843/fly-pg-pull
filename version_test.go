package main

import (
	"strings"
	"testing"
)

func TestParseToolMajor(t *testing.T) {
	cases := map[string]int{
		"pg_dump (PostgreSQL) 14.15 (Homebrew)\n":            1400,
		"pg_restore (PostgreSQL) 17.2":                       1700,
		"psql (PostgreSQL) 16.4 (Ubuntu 16.4-1.pgdg24.04+1)": 1600,
		"pg_dump (PostgreSQL) 18beta1":                       1800,
		"pg_dump (PostgreSQL) 9.6.24":                        906,
	}
	for in, want := range cases {
		got, err := parseToolMajor(in)
		if err != nil || got != want {
			t.Errorf("parseToolMajor(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	if _, err := parseToolMajor("command not found"); err == nil {
		t.Error("expected an error for unrelated output")
	}
}

func TestParseServerVersionNum(t *testing.T) {
	cases := map[string]int{"170002": 1700, "160004\n": 1600, "100023": 1000, "90624": 906, "90520": 905}
	for in, want := range cases {
		got, err := parseServerVersionNum(in)
		if err != nil || got != want {
			t.Errorf("parseServerVersionNum(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "abc", "17.2", "70400"} {
		if _, err := parseServerVersionNum(bad); err == nil {
			t.Errorf("parseServerVersionNum(%q): expected an error", bad)
		}
	}
}

func TestMajorString(t *testing.T) {
	if majorString(1700) != "17" || majorString(906) != "9.6" {
		t.Fatalf("got %q and %q", majorString(1700), majorString(906))
	}
}

func TestCheckVersions(t *testing.T) {
	cases := []struct {
		name               string
		v                  versions
		problems, warnings int
		mention            string
	}{
		{"all equal", versions{1600, 1600, 1600, 1600}, 0, 0, ""},
		{"newer tools are fine", versions{1700, 1700, 1600, 1700}, 0, 0, ""},
		{"pg_dump older than the server", versions{1400, 1400, 1600, 1600}, 1, 0, "pg_dump 14 cannot dump a PostgreSQL 16 server"},
		{"pg_restore older than pg_dump", versions{1700, 1600, 1600, 1700}, 1, 0, "pg_restore 16 is older than pg_dump 17"},
		{"target older than the source", versions{1700, 1700, 1700, 1600}, 0, 1, "older than the source's 17"},
		{"pg_dump newer than the target", versions{1700, 1700, 1600, 1600}, 0, 1, "pg_dump 17 is newer than the PostgreSQL 16 target"},
		{"to a file skips restore checks", versions{1700, 1500, 1600, 0}, 0, 0, ""},
		{"to a file still checks pg_dump", versions{1500, 0, 1600, 0}, 1, 0, "Install the PostgreSQL 16 client tools"},
		{"pre-10 servers", versions{1400, 1400, 906, 1400}, 0, 0, ""},
	}
	for _, c := range cases {
		p, w := checkVersions(c.v)
		if len(p) != c.problems || len(w) != c.warnings {
			t.Errorf("%s: got problems %q warnings %q", c.name, p, w)
			continue
		}
		all := strings.Join(append(p, w...), "\n")
		if c.mention != "" && !strings.Contains(all, c.mention) {
			t.Errorf("%s: %q does not mention %q", c.name, all, c.mention)
		}
	}
}
