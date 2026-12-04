package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// lint/allow-no-reason reaches naut check for ladder and ST files alike,
// as a warning (exit 0), pointing at the pragma's line.
func TestCheckWarnsOnAnAllowWithNoReason(t *testing.T) {
	const manifestHead = "name: p\ntasks:\n  - program: %s\n    scan: 100ms\ntags:\n  - { name: A, role: input,  type: BOOL, init: false }\n  - { name: Y, role: output, type: BOOL, init: false }\n"
	ld := func(pragma string) string {
		return "PROGRAM Main\n" + pragma + "LD\n  RUNG r (* copies A to Y *) A ( Y )\nEND_LD\nEND_PROGRAM\n"
	}
	st := func(pragma string) string { return "PROGRAM Main\n" + pragma + "Y := A;\nEND_PROGRAM\n" }
	for _, c := range []struct {
		file, src string
		warn      bool
	}{
		{"main.ld", ld("(* @allow LD003 *)\n"), true},
		{"main.ld", ld("(* @allow LD003: short rungs only *)\n"), false},
		{"main.st", st("(* @allow logix/pair-state *)\n"), true},
		{"main.st", st("(* @allow logix/pair-state: not on a pair *)\n"), false},
	} {
		dir := t.TempDir()
		for n, b := range map[string]string{"nautilus.yaml": fmt.Sprintf(manifestHead, c.file), c.file: c.src} {
			if err := os.WriteFile(filepath.Join(dir, n), []byte(b), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		out, code := capture(t, func() int { return runCheck([]string{dir}) })
		if code != 0 {
			t.Fatalf("%s: check failed (%d):\n%s", c.file, code, out)
		}
		if got := strings.Contains(out, ":2:1: warning: this @allow pragma gives no reason") && strings.Contains(out, "[lint/allow-no-reason]"); got != c.warn {
			t.Errorf("%s %q: warned = %v, want %v:\n%s", c.file, c.src, got, c.warn, out)
		}
	}
}
