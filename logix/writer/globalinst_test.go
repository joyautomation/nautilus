package writer

import (
	"strings"
	"testing"
)

// A global block instance (a VAR_EXTERNAL of a block type, #1661) is a
// writer gap the Logix writer names, for a standard block and a project
// one.
func TestGlobalInstanceIsAWriterGap(t *testing.T) {
	const lib = "FUNCTION_BLOCK Cnt\nVAR_INPUT IN : BOOL; END_VAR\nVAR_OUTPUT N : DINT; END_VAR\nN := N + 1;\nEND_FUNCTION_BLOCK\n"
	for typ, src := range map[string]string{
		"Cnt": "PROGRAM Main\nVAR_EXTERNAL Mix1 : Cnt; END_VAR\nMix1(IN := TRUE);\nEND_PROGRAM\n",
		"TON": "PROGRAM Main\nVAR_EXTERNAL Mix1 : TON; END_VAR\nMix1(IN := TRUE, PT := T#1s);\nEND_PROGRAM\n",
	} {
		diags, err := CheckProgram("main.st", src, lib)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, d := range diags {
			found = found || d.Rule == ruleGlobalInstance &&
				strings.Contains(d.Message, "Mix1 : "+typ+" is a global block instance; the Logix writer doesn't translate one yet (#1661)")
		}
		if !found {
			t.Errorf("type %s: diags = %+v, want the global-instance writer gap", typ, diags)
		}
	}
}
