package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/runtime"
)

// Where a comment may stand around a RUNG header, through what a user meets
// it in: naut compose (the rung in a library) and runtime.Compile (the rung
// in the program). Refused or not, never a panic.
func TestRungCommentPlaces(t *testing.T) {
	for _, c := range []struct{ name, rung, want string }{ // want: the refusal, "" when accepted
		{"before RUNG", "  (* note *) RUNG r\n    Run ( Out )\n", "a comment before RUNG on its line"},
		{"before a one-line rung", "  (* note *) RUNG r Run ( Out )\n", "a comment before RUNG on its line"},
		{"after the name", "  RUNG r (* note *)\n    Run ( Out )\n", ""},
		{"a // note on the line above", "  // note\n  RUNG r\n    Run ( Out )\n", ""},
		{"alone on the line above", "  (* note *)\n  RUNG r\n    Run ( Out )\n", "rung elements before any RUNG"},
	} {
		t.Run(c.name, func(t *testing.T) {
			check := func(what string, code int, msg string) {
				t.Helper()
				if (code == 0) != (c.want == "") || !strings.Contains(msg, c.want) {
					t.Errorf("%s: exit %d %q, want %q", what, code, msg, c.want)
				}
			}
			body := "LD\n" + c.rung + "END_LD\n"
			dir := writeTree(t, map[string]string{
				"nautilus.yaml": "name: p\ntasks:\n  - program: Main.st\n    scan: 100ms\n",
				"Main.st":       "PROGRAM Main\nVAR b : Blk; END_VAR\nb();\nEND_PROGRAM\n",
				"lib/blk.ld":    "FUNCTION_BLOCK Blk\nVAR_INPUT Run : BOOL; END_VAR\nVAR_OUTPUT Out : BOOL; END_VAR\n" + body + "END_FUNCTION_BLOCK\n",
			})
			_, stderr, code := compose(t, "", filepath.Join(dir, "Main.st"))
			check("compose", code, stderr)

			_, err := runtime.Compile("PROGRAM Main\nVAR_EXTERNAL Run : BOOL; Out : BOOL; END_VAR\n" + body + "END_PROGRAM\n")
			if err != nil {
				check("runtime.Compile", 1, err.Error())
			} else {
				check("runtime.Compile", 0, "")
			}
		})
	}
}
