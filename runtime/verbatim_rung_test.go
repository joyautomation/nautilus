package runtime

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A rung kept as Logix text (@logix verbatim) is a hole nautilus cannot
// run: a runtime is never built from a program or a library that holds
// one, and nothing in the runtime lets one through.
func TestVerbatimRungNeverRuns(t *testing.T) {
	const keep = "  RUNG keep (* @logix verbatim text: 'OTE(Out);', operands: 'Out', reason: 'kept' *)\n"
	prog := "PROGRAM Main\nVAR_EXTERNAL Run : BOOL; Out : BOOL; END_VAR\nLD\n  RUNG r0 Run ( Out )\n" + keep + "END_LD\nEND_PROGRAM\n"
	tags := []TagDef{State("Run", false), State("Out", false)}
	if _, err := New(Options{Program: prog, Tags: tags}); err == nil || !strings.Contains(err.Error(), "rung keep is kept as Logix text") {
		t.Errorf("a program with a verbatim rung: New = %v, want it refused", err)
	}
	lib := "FUNCTION_BLOCK Blk\nVAR_INPUT Go : BOOL; END_VAR\nVAR_OUTPUT Out : BOOL; END_VAR\nLD\n  RUNG r0 Go ( Out )\n" + keep + "END_LD\nEND_FUNCTION_BLOCK\n"
	main := "PROGRAM Main\nVAR_EXTERNAL Run : BOOL; Out : BOOL; END_VAR\nVAR b : Blk; END_VAR\nb(Go := Run);\nOut := b.Out;\nEND_PROGRAM\n"
	if _, err := New(Options{Program: main, Libraries: []string{lib}, Tags: tags}); err == nil || !strings.Contains(err.Error(), "rung keep is kept as Logix text") {
		t.Errorf("a library with a verbatim rung: New = %v, want it refused", err)
	}

	// The two ways lang/ld lets a verbatim rung through are for analysis
	// (naut check, the Logix writer); the runtime uses neither.
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, way := range []string{"AllowVerbatim", "AnalysisSource"} {
			if strings.Contains(string(b), way) {
				t.Errorf("%s uses ld.%s: the runtime must refuse a verbatim rung", f, way)
			}
		}
	}
}
