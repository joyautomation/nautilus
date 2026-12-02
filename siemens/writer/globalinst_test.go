package writer

import (
	"strings"
	"testing"
	"time"
)

// A global block instance (a manifest tag of a block type, #1661) is a
// writer gap: refused naming the instance, never a lowering error that
// reads as the program's fault.
func TestGlobalInstanceIsAWriterGap(t *testing.T) {
	const lib = "FUNCTION_BLOCK Cnt\nVAR_INPUT IN : BOOL; END_VAR\nVAR_OUTPUT N : DINT; END_VAR\nN := N + 1;\nEND_FUNCTION_BLOCK\n"
	for typ, src := range map[string]string{
		"Cnt": "PROGRAM Main\nMix1(IN := TRUE);\nEND_PROGRAM\n",
		"TON": "PROGRAM Main\nVAR_EXTERNAL Mix1 : TON; END_VAR\nMix1(IN := TRUE, PT := T#1s);\nEND_PROGRAM\n",
	} {
		_, diags, err := Write(Input{
			Programs:    []Program{{Path: "Main.st", Source: src, Libs: []string{lib}}},
			Globals:     []Global{{Name: "Mix1", Type: typ}},
			Tasks:       []Task{{Name: "main", Program: "Main", Interval: 100 * time.Millisecond}},
			BlockPrefix: "naut_",
		})
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, d := range diags {
			found = found || strings.Contains(d.Message, "Mix1 is a global block instance; the Siemens writer doesn't translate one yet (#1661)")
		}
		if !found {
			t.Errorf("type %s: diags = %+v, want the global-instance writer gap", typ, diags)
		}
	}
}
