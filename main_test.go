package main

import (
	"runtime/debug"
	"testing"
)

func buildInfo(v string, ok bool) func() (*debug.BuildInfo, bool) {
	return func() (*debug.BuildInfo, bool) {
		if !ok {
			return nil, false
		}
		return &debug.BuildInfo{Main: debug.Module{Version: v}}, true
	}
}

func TestResolveVersion(t *testing.T) {
	cases := []struct {
		name, ldflags string
		info          func() (*debug.BuildInfo, bool)
		want          string
	}{
		{"release build keeps the ldflags version", "1.2.3", buildInfo("v9.9.9", true), "1.2.3"},
		{"go install uses the module version", "dev", buildInfo("v1.2.3", true), "v1.2.3"},
		{"a local build stays dev", "dev", buildInfo("(devel)", true), "dev"},
		{"an empty module version stays dev", "dev", buildInfo("", true), "dev"},
		{"no build info stays dev", "dev", buildInfo("", false), "dev"},
	}
	for _, c := range cases {
		if got := resolveVersion(c.ldflags, c.info); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}
