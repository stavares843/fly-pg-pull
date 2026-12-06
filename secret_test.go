package main

import (
	"strings"
	"testing"
)

func TestParseRemoteURLKeepsPasswordOut(t *testing.T) {
	r, err := parseRemoteURL("postgres://app_user:s3cr%40t@my-db.flycast:5432/app_db?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	if r.password != "s3cr@t" {
		t.Fatalf("password = %q", r.password)
	}
	if r.user() != "app_user" || r.dbname() != "app_db" {
		t.Fatalf("user/db = %q/%q", r.user(), r.dbname())
	}
	for _, s := range []string{r.conn(), r.via("127.0.0.1", 15432), r.display()} {
		if strings.Contains(s, "s3cr") {
			t.Fatalf("password leaked into %q", s)
		}
	}
	via := r.via("127.0.0.1", 15432)
	if !strings.HasPrefix(via, "postgres://app_user@127.0.0.1:15432/app_db?") || !strings.Contains(via, "sslmode=disable") {
		t.Fatalf("via = %q", via)
	}
	if !strings.Contains(via, "connect_timeout=15") {
		t.Fatalf("a default connect_timeout should be set: %q", via)
	}
	if got, want := r.display(), "postgres://app_user:****@my-db.flycast:5432/app_db"; got != want {
		t.Fatalf("display = %q, want %q", got, want)
	}
}

func TestParseRemoteURLPasswordInQuery(t *testing.T) {
	r, err := parseRemoteURL("postgresql://u@h/db?password=hunter2&connect_timeout=5")
	if err != nil {
		t.Fatal(err)
	}
	if r.password != "hunter2" || strings.Contains(r.conn(), "hunter2") {
		t.Fatalf("password not moved out of the query: %q %q", r.password, r.conn())
	}
	if !strings.Contains(r.conn(), "connect_timeout=5") {
		t.Fatalf("an explicit connect_timeout must be kept: %q", r.conn())
	}
}

func TestParseRemoteURLErrorsHideTheValue(t *testing.T) {
	for _, raw := range []string{
		"postgres://u:pa ss%zz@h/db",
		"mysql://u:topsecret@h/db",
		"postgres://u:topsecret@/db",
		"u:topsecret@host",
	} {
		_, err := parseRemoteURL(raw)
		if err == nil {
			t.Fatalf("%q: expected an error", raw)
		}
		if strings.Contains(err.Error(), "topsecret") || strings.Contains(err.Error(), "pa ss") {
			t.Fatalf("error leaks the value: %v", err)
		}
	}
}

func TestRedactPatterns(t *testing.T) {
	r := &redactor{}
	cases := map[string]string{
		"connecting to postgres://bob:hunter2@db:5432/x failed": "connecting to postgres://bob:****@db:5432/x failed",
		"POSTGRESQL://bob:hunter2@db/x":                         "POSTGRESQL://bob:****@db/x",
		"host=db password=hunter2 user=bob":                     "host=db password=**** user=bob",
		"password = 'hun ter2' user=bob":                        "password = **** user=bob",
		"env PGPASSWORD=hunter2 psql":                           "env PGPASSWORD=**** psql",
		"postgres://bob@db/x has no password":                   "postgres://bob@db/x has no password",
	}
	for in, want := range cases {
		if got := r.redact(in); got != want {
			t.Errorf("redact(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRedactKnownSecretInAllForms(t *testing.T) {
	r := &redactor{}
	r.add("p@ss/w rd")
	r.add("")
	for _, in := range []string{
		`FATAL: password "p@ss/w rd" rejected`,
		"query p%40ss%2Fw+rd",
		"path p@ss%2Fw%20rd",
	} {
		if got := r.redact(in); strings.Contains(got, "ss/w") || strings.Contains(got, "%40ss") {
			t.Errorf("redact(%q) = %q still holds the secret", in, got)
		}
	}
}

func TestRedactWriterAcrossWrites(t *testing.T) {
	var out strings.Builder
	r := &redactor{}
	r.add("hunter2")
	w := newRedactWriter(&out, r)
	for _, chunk := range []string{"error: pass", "word hun", "ter2 rejected\nnext line\npartial hunter2"} {
		if _, err := w.Write([]byte(chunk)); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Contains(out.String(), "partial") {
		t.Fatal("an unterminated line should wait for Flush")
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	want := "error: password **** rejected\nnext line\npartial ****"
	if out.String() != want {
		t.Fatalf("got %q, want %q", out.String(), want)
	}
}

func TestRedactSecretHoldingAt(t *testing.T) {
	r := &redactor{}
	r.add("s@cret")
	in := "connecting to postgres://u:s@cret@h/db failed"
	if got, want := r.redact(in), "connecting to postgres://u:****@h/db failed"; got != want {
		t.Fatalf("redact(%q) = %q, want %q", in, got, want)
	}
}
