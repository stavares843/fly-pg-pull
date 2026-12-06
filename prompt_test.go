package main

import (
	"strings"
	"testing"
)

func TestConfirmTyped(t *testing.T) {
	var out strings.Builder
	if err := confirmTarget(strings.NewReader("my-db\n"), &out, "my-db", "", true); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "type my-db") {
		t.Fatalf("prompt = %q", out.String())
	}
}

func TestConfirmTrimsWhitespaceAndCRLF(t *testing.T) {
	if err := confirmTarget(strings.NewReader("  my-db \r\n"), &strings.Builder{}, "my-db", "", true); err != nil {
		t.Fatal(err)
	}
}

func TestConfirmWithoutNewlineAtEOF(t *testing.T) {
	if err := confirmTarget(strings.NewReader("my-db"), &strings.Builder{}, "my-db", "", true); err != nil {
		t.Fatal(err)
	}
}

func TestConfirmRejects(t *testing.T) {
	cases := map[string]string{
		"wrong name":   "other-db\n",
		"prefix only":  "my\n",
		"case differs": "MY-DB\n",
		"yes":          "y\n",
		"empty line":   "\n",
		"no input":     "",
	}
	for name, input := range cases {
		err := confirmTarget(strings.NewReader(input), &strings.Builder{}, "my-db", "", true)
		if err == nil {
			t.Errorf("%s: expected refusal", name)
		} else if !strings.Contains(err.Error(), "nothing was written") {
			t.Errorf("%s: error should say nothing was written: %v", name, err)
		}
	}
}

func TestConfirmFlag(t *testing.T) {
	if err := confirmTarget(strings.NewReader(""), &strings.Builder{}, "my-db", "my-db", false); err != nil {
		t.Fatal(err)
	}
	if err := confirmTarget(strings.NewReader("my-db\n"), &strings.Builder{}, "my-db", "other", true); err == nil {
		t.Fatal("a mismatched --confirm must be refused even when stdin would match")
	}
}

func TestConfirmNonInteractiveRefuses(t *testing.T) {
	var out strings.Builder
	err := confirmTarget(strings.NewReader("my-db\n"), &out, "my-db", "", false)
	if err == nil || !strings.Contains(err.Error(), "--confirm") {
		t.Fatalf("expected a refusal that mentions --confirm, got %v", err)
	}
	if out.Len() != 0 {
		t.Fatalf("no prompt should be printed, got %q", out.String())
	}
}

func TestIsTerminalOnNonFile(t *testing.T) {
	if isTerminal(strings.NewReader("")) {
		t.Fatal("a string reader is not a terminal")
	}
}
