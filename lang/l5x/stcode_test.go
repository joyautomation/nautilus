package l5x

import "testing"

func TestSTSameCode(t *testing.T) {
	for _, c := range []struct {
		name, a, b string
		same       bool
	}{
		{"equal", "x := 1;\n", "x := 1;\n", true},
		{"a comment changed", "x := 1; // \xf0\x9f\x98\x80 hi\n", "x := 1; // &#x01F600; hi\n", true},
		{"a block comment and layout", "x := 1; (* a *)\n\ny := 2;", "x := 1;\n(* b\n c *) y := 2;", true},
		{"a comment added", "x := 1;", "// new\nx := 1;", true},
		{"an operand changed", "x := 1; // a", "x := 2; // b", false},
		{"an operator changed", "x := a + 1;", "x := a - 1; // c", false},
		{"a parenthesis changed", "x := (a + 1);", "x := a + 1;", false},
		{"a statement lost", "x := 1; y := 2;", "x := 1;", false},
		{"a stray character in the code", "x := 1;", "x := 1; @", false},
		{"an unterminated comment", "x := 1;", "x := 1; (* open", false},
		{"an unterminated string", "x := 'a;", "x := 'a;", false},
	} {
		if got := STSameCode(c.a, c.b); got != c.same {
			t.Errorf("%s: STSameCode = %v, want %v", c.name, got, c.same)
		}
	}
}
