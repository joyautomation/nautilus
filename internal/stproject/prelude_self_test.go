package stproject

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const watchLD = `FUNCTION_BLOCK Watch
VAR_INPUT Value : REAL; END_VAR
VAR_OUTPUT High : BOOL; END_VAR
VAR Inner : Scaler; END_VAR
LD
  RUNG r0
    Inner:Scaler(Raw := Value) GT(Inner.Out, 50.0) ( High )
END_LD
END_FUNCTION_BLOCK
`

// A ladder library that calls a block of the file at hand is translated with
// that block's pins: Scaler has no BOOL pin, so the rung's power goes to
// none. Without them it would get a timer's IN and Q, and checking Scaler's
// own file would fail for an error in Watch's.
func TestPreludeTranslatesALibraryAgainstTheFileItself(t *testing.T) {
	for name, scaler := range map[string]string{
		"Scaler.ld": "FUNCTION_BLOCK Scaler\nVAR_INPUT Raw : REAL; END_VAR\nVAR_OUTPUT Out : REAL; END_VAR\nLD\n  RUNG r0\n    { Out := Raw * 2.0 }\nEND_LD\nEND_FUNCTION_BLOCK\n",
		"Scaler.st": "FUNCTION_BLOCK Scaler\nVAR_INPUT Raw : REAL; END_VAR\nVAR_OUTPUT Out : REAL; END_VAR\nOut := Raw * 2.0;\nEND_FUNCTION_BLOCK\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			for f, src := range map[string]string{"nautilus.yaml": "name: p\n", "lib/Watch.ld": watchLD, "lib/" + name: scaler} {
				p := filepath.Join(dir, f)
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			self := filepath.Join(dir, "lib", name)
			prelude, sources, _ := PreludeSources(self, nil)
			if !strings.Contains(prelude, "FUNCTION_BLOCK Watch") || !strings.Contains(prelude, "Inner(Raw := Value)") {
				t.Errorf("Watch's call of Scaler is not the one it wrote:\n%s", prelude)
			}
			if strings.Contains(prelude, "FUNCTION_BLOCK Scaler") || len(sources) != 1 {
				t.Errorf("the file is in its own prelude (%d sources):\n%s", len(sources), prelude)
			}
			// An unsaved edit counts: with a BOOL input, power goes there.
			prelude, _, _ = PreludeSources(self, map[string]string{self: strings.Replace(scaler, "Raw : REAL;", "Raw : REAL; Go : BOOL;", 1)})
			if !strings.Contains(prelude, "Go := ") {
				t.Errorf("the buffer's new pin is not seen:\n%s", prelude)
			}
			// A block beside a PROGRAM is the program's own, not a library's.
			prelude, _, _ = PreludeSources(self, map[string]string{self: scaler + "PROGRAM Main\nEND_PROGRAM\n"})
			if strings.Contains(prelude, "Inner(Raw := Value)") {
				t.Errorf("a program file's block serves a library:\n%s", prelude)
			}
		})
	}
}
