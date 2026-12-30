package writer

import (
	"strings"
	"testing"
)

// A declaration's `[...]` initial value is not written for Logix yet:
// every place one can stand is refused by rule, and nothing is emitted.
func TestArrayInitializerRefused(t *testing.T) {
	const arr = "ARRAY [0..2] OF INT := [7, 8, 9]"
	lib := []string{"TYPE\n S : STRUCT a : ARRAY[0..2] OF INT; v : INT; END_STRUCT;\nEND_TYPE\n"}
	prog := func(vars string) string {
		return "PROGRAM P\nVAR\n" + vars + " X : BOOL; Y : BOOL;\nEND_VAR\nLD\n RUNG r X ( Y )\nEND_LD\nEND_PROGRAM\n"
	}
	block := func(vars string) string {
		return "FUNCTION_BLOCK B\n" + vars + "\nVAR_OUTPUT o : INT; END_VAR\no := 1;\nEND_FUNCTION_BLOCK\nPROGRAM P\nVAR b : B; X : INT; END_VAR\nb();\nX := b.o;\nEND_PROGRAM\n"
	}
	for name, c := range map[string]struct{ src, rule string }{
		"program var":     {prog("A : " + arr + ";"), ruleArrayInit},
		"allowed":         {prog("A : " + arr + "; (* @allow logix/array-init: no *)\n"), ruleArrayInit},
		"external":        {"PROGRAM P\nVAR_EXTERNAL g : " + arr + "; END_VAR\nVAR X : INT; END_VAR\nX := g[1];\nEND_PROGRAM\n", ruleArrayInit},
		"array of struct": {prog("s : ARRAY [0..1] OF S := [(v := 7), (v := 8)];"), ruleArrayInit},
		"struct value":    {prog("s : S := (a := [7, 8, 9]);"), ruleInit},
		"block local":     {block("VAR q : " + arr + "; END_VAR"), ruleArrayInit},
		"block struct":    {block("VAR q : S := (a := [7, 8, 9]); END_VAR"), ruleInit},
		"block input":     {block("VAR_INPUT q : " + arr + "; END_VAR"), ruleType},
		"block output":    {block("VAR_OUTPUT q : " + arr + "; END_VAR"), ruleType},
	} {
		doc, diags, err := Write(c.src, Options{Libs: lib})
		if err != nil {
			t.Fatal(name, err)
		}
		found := false
		for _, d := range diags {
			found = found || d.Rule == c.rule
		}
		if !found || doc != nil {
			t.Errorf("%s: want %s and no document, got %d bytes and:\n%s", name, c.rule, len(doc), joinDiags(diags))
		}
	}
}

// A STRUCT member's declared array value reaches the tag.
func TestMemberArrayDefaultWritten(t *testing.T) {
	doc, diags, err := Write("PROGRAM P\nVAR s : R; X : BOOL; Y : BOOL; END_VAR\nLD\n RUNG r X ( Y )\nEND_LD\nEND_PROGRAM\n",
		Options{Libs: []string{"TYPE\n R : STRUCT a : ARRAY[0..2] OF INT := [2(7), 9]; END_STRUCT;\nEND_TYPE\n"}})
	if err != nil || len(diags) != 0 {
		t.Fatal(err, joinDiags(diags))
	}
	for _, want := range []string{`Index="[0]" Value="7"`, `Index="[1]" Value="7"`, `Index="[2]" Value="9"`} {
		if !strings.Contains(string(doc), want) {
			t.Errorf("missing %s", want)
		}
	}
}
