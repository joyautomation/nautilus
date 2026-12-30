package writer

import (
	"testing"
	"time"
)

// A declaration's `[...]` initial value is not written for TIA yet: every
// place one can stand is refused, and nothing is emitted.
// The "INT temp yet" rows are refused for the array temp itself, before its
// value is looked at.
func TestArrayInitializerRefused(t *testing.T) {
	const arr = "ARRAY[0..2] OF INT := [7, 8, 9]"
	lib := "TYPE\n R : STRUCT a : ARRAY[0..2] OF INT := [7, 8, 9]; END_STRUCT;\n S : STRUCT a : ARRAY[0..2] OF INT; END_STRUCT;\n P2 : STRUCT k : INT; END_STRUCT;\nEND_TYPE\n"
	prog := func(vars string) string { return "PROGRAM P\n" + vars + "\nEND_PROGRAM\n" }
	fb := func(sec string) string {
		return "FUNCTION_BLOCK B\n" + sec + " q : " + arr + "; END_VAR\nVAR_OUTPUT o : INT; END_VAR\no := q[1];\nEND_FUNCTION_BLOCK\n"
	}
	use := prog("VAR b : B; X : INT; END_VAR\nb();\nX := b.o;")
	fn := func(sec string) string {
		return "FUNCTION F : INT\nVAR_INPUT k : INT; END_VAR\n" + sec + " q : " + arr + "; END_VAR\nF := q[k];\nEND_FUNCTION\n"
	}
	call := prog("VAR X : INT; END_VAR\nX := F(k := 1);")
	const init = "an array initializer in a declaration"
	for name, c := range map[string]struct{ src, lib, want string }{
		"program var":      {prog("VAR A : " + arr + "; END_VAR"), "", init},
		"program retain":   {prog("VAR RETAIN A : " + arr + "; END_VAR"), "", init},
		"program constant": {prog("VAR CONSTANT A : " + arr + "; END_VAR"), "", init},
		"program temp":     {prog("VAR_TEMP A : " + arr + "; END_VAR"), "", "INT temp yet"},
		"block var":        {use, fb("VAR"), init},
		"block input":      {use, fb("VAR_INPUT"), init},
		"block temp":       {use, fb("VAR_TEMP"), "INT temp yet"},
		"function var":     {call, fn("VAR"), "INT temp yet"},
		"function const":   {call, fn("VAR CONSTANT"), init},
		"field default":    {prog("VAR s : R; END_VAR"), "", init},
		"struct value":     {prog("VAR s : S := (a := [7, 8, 9]); END_VAR"), "", "a struct variable's initializer"},
		"array of struct":  {prog("VAR s : ARRAY[0..1] OF P2 := [(k := 7), (k := 8)]; END_VAR"), "", init},
	} {
		libs := []string{lib}
		if c.lib != "" {
			libs = append(libs, c.lib)
		}
		out, diags, err := Write(Input{Programs: []Program{{Path: "p.st", Source: c.src, Libs: libs}},
			Tasks: []Task{{Name: "main", Program: "P", Interval: time.Second}}, BlockPrefix: "naut_"})
		if err != nil {
			t.Fatal(name, err)
		}
		if !hasDiag(diags, c.want) || len(out.Files) != 0 {
			t.Errorf("%s: want %q and no files, got %d files and %v", name, c.want, len(out.Files), diags)
		}
	}
}
