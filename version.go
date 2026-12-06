package main

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// A major version is kept as major*100, plus the minor before PostgreSQL 10 (9.6 is 906, 16 is 1600).

var toolVersionRE = regexp.MustCompile(`\(PostgreSQL\)\s+(\d+)(?:\.(\d+))?`)

func parseToolMajor(out string) (int, error) {
	m := toolVersionRE.FindStringSubmatch(out)
	if m == nil {
		return 0, fmt.Errorf("unrecognised version output %q", strings.TrimSpace(out))
	}
	major, _ := strconv.Atoi(m[1])
	if major < 10 {
		minor, _ := strconv.Atoi(m[2])
		return major*100 + minor, nil
	}
	return major * 100, nil
}

func parseServerVersionNum(s string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n < 80000 {
		return 0, fmt.Errorf("unrecognised server_version_num %q", strings.TrimSpace(s))
	}
	if n >= 100000 {
		return n / 10000 * 100, nil
	}
	return n/10000*100 + n/100%100, nil
}

func majorString(m int) string {
	if m >= 1000 {
		return strconv.Itoa(m / 100)
	}
	return fmt.Sprintf("%d.%d", m/100, m%100)
}

type versions struct {
	dump, restore  int
	source, target int // target is 0 when the dump goes to a file
}

// checkVersions returns problems that stop the copy and warnings worth printing.
func checkVersions(v versions) (problems, warnings []string) {
	if v.dump < v.source {
		problems = append(problems, fmt.Sprintf(
			"pg_dump %s cannot dump a PostgreSQL %s server: pg_dump refuses servers newer than itself. Install the PostgreSQL %s client tools and pass their directory with --pg-bin.",
			majorString(v.dump), majorString(v.source), majorString(v.source)))
	}
	if v.target == 0 {
		return problems, warnings
	}
	if v.restore < v.dump {
		problems = append(problems, fmt.Sprintf(
			"pg_restore %s is older than pg_dump %s and may refuse its archive (\"unsupported version in file header\"). Use pg_dump and pg_restore from the same installation (--pg-bin).",
			majorString(v.restore), majorString(v.dump)))
	}
	switch {
	case v.target < v.source:
		warnings = append(warnings, fmt.Sprintf(
			"the target server runs PostgreSQL %s, older than the source's %s: objects that use newer features will fail to restore, and pg_restore reports them and carries on.",
			majorString(v.target), majorString(v.source)))
	case v.dump > v.target:
		warnings = append(warnings, fmt.Sprintf(
			"pg_dump %s is newer than the PostgreSQL %s target: its output can include settings the older server does not know, which pg_restore reports and skips.",
			majorString(v.dump), majorString(v.target)))
	}
	return problems, warnings
}
