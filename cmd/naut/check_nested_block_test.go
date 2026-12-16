package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A ladder function block that calls another ladder function block of lib/:
// the project checks clean, and so does each file by itself. The called
// block's own check used to report "FB Scaler has no input "IN"" against the
// calling one.
func TestCheckLadderBlockCallingALadderBlock(t *testing.T) {
	dir := t.TempDir()
	for f, src := range map[string]string{
		"nautilus.yaml": "name: p\ntasks:\n  - program: Line.ld\n    scan: 100ms\n",
		"Line.ld":       "PROGRAM Line\nVAR w : Watch; Level : REAL; Lamp : BOOL; END_VAR\nLD\n  RUNG r0 (* the lamp follows the level *)\n    w:Watch(Value := Level) ( Lamp )\nEND_LD\nEND_PROGRAM\n",
		"lib/Watch.ld":  "FUNCTION_BLOCK Watch\nVAR_INPUT Value : REAL; END_VAR\nVAR_OUTPUT High : BOOL; END_VAR\nVAR CONSTANT LIMIT_HI : REAL := 50.0; END_VAR\nVAR Inner : Scaler; END_VAR\nLD\n  RUNG r0 (* high above the limit *)\n    Inner:Scaler(Raw := Value) GT(Inner.Out, LIMIT_HI) ( High )\nEND_LD\nEND_FUNCTION_BLOCK\n",
		"lib/Scaler.ld": "FUNCTION_BLOCK Scaler\nVAR_INPUT Raw : REAL; END_VAR\nVAR_OUTPUT Out : REAL; END_VAR\nLD\n  RUNG r0 (* the sensor counts by halves *)\n    { Out := Raw * 2.0 }\nEND_LD\nEND_FUNCTION_BLOCK\n",
	} {
		p := filepath.Join(dir, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, at := range []string{"", "lib", "lib/Scaler.ld", "lib/Watch.ld", "Line.ld"} {
		var out string
		said, code := captureStderr(t, func() int {
			c := 0
			out = captureStdout(t, func() int { c = runCheck([]string{filepath.Join(dir, at)}); return c })
			return c
		})
		if code != 0 || strings.Contains(said+out, "has no") {
			t.Errorf("naut check %q: exit %d\n%s%s", at, code, out, said)
		}
	}
}
