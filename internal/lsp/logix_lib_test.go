//go:build !js

package lsp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A refusal inside a library's block is not squiggled on the program line that
// has the library's number: it sits on the PROGRAM line and names the library's.
func TestLogixRefusalInALibraryNamesItsFileAndLine(t *testing.T) {
	dir := t.TempDir()
	lib := "FUNCTION_BLOCK Clamp\nVAR_INPUT\n    x : REAL;\nEND_VAR\nVAR_OUTPUT\n    y : REAL;\nEND_VAR\n\ny := LIMIT(0.0, x, 1.0);\nEND_FUNCTION_BLOCK\n"
	prog := "PROGRAM A\nVAR\n    c : Clamp;\nEND_VAR\nc(x := 2.0);\nEND_PROGRAM\n"
	for name, text := range map[string]string{"nautilus.yaml": "name: t\ntasks:\n  - { program: a.st, scan: 100ms }\n", "lib/Clamp.st": lib, "a.st": prog} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got := logixDiagnostics(filepath.Join(dir, "a.st"), prog, []string{lib}, map[string]string{lib: filepath.Join(dir, "lib", "Clamp.st")})
	if len(got) != 1 || got[0].Range.Start.Line != 0 || !strings.HasPrefix(got[0].Message, "Clamp.st:9: LIMIT()") {
		t.Errorf("diagnostics = %+v", got)
	}
}
