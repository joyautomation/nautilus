package st

import "testing"

// A FUNCTION_BLOCK's body is the text after its last declaration up to
// END_FUNCTION_BLOCK, as a PROGRAM's is.
func TestFunctionBlockBodyRange(t *testing.T) {
	for _, c := range []struct{ name, src, body string }{
		{"declarations", "FUNCTION_BLOCK B\nVAR_INPUT a : INT; END_VAR\nVAR x : INT; END_VAR\n  x := a;\nEND_FUNCTION_BLOCK\n", "\n  x := a;\n"},
		{"none", "FUNCTION_BLOCK B\n  // empty\nEND_FUNCTION_BLOCK\n", "\n  // empty\n"},
		{"two blocks", "FUNCTION_BLOCK A\nVAR x : INT; END_VAR\nx := 1;\nEND_FUNCTION_BLOCK\nFUNCTION_BLOCK B\nVAR y : INT; END_VAR\ny := 2;\nEND_FUNCTION_BLOCK\n", "\ny := 2;\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			prog, err := Parse(c.src)
			if err != nil {
				t.Fatal(err)
			}
			fb := prog.FBDecls[len(prog.FBDecls)-1]
			if fb.BodyEnd <= fb.BodyStart || c.src[fb.BodyStart:fb.BodyEnd] != c.body {
				t.Errorf("body = %q, want %q (%d..%d)", c.src[fb.BodyStart:fb.BodyEnd], c.body, fb.BodyStart, fb.BodyEnd)
			}
		})
	}
}
