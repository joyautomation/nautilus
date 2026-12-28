package st

import (
	"strings"
	"testing"
)

// A based literal's prefix is 2, 8, 10 or 16; a signed one read as base 10
// with the digits alone (INT#-16#10 was 10). A quoted string holding a '#'
// is still a string.
func TestBasedLiteralPrefix(t *testing.T) {
	prog := func(expr string) string {
		return "PROGRAM Main\nVAR\n    d : DINT;\n    s : STRING;\nEND_VAR\n" + expr + ";\nEND_PROGRAM\n"
	}
	for _, src := range []string{"d := INT#-16#10", "d := 3#12"} {
		_, err := Parse(prog(src))
		pos, ok := ParseErrorPos(err)
		if err == nil || !strings.Contains(err.Error(), "with no sign") || !ok || pos.Line != 6 {
			t.Errorf("%s: %v (line %d)", src, err, pos.Line)
		}
	}
	for _, src := range []string{"d := INT#16#10", "d := 2#101", "d := -16#10", "s := STRING#'a#b'"} {
		if _, err := Parse(prog(src)); err != nil {
			t.Errorf("%s: %v", src, err)
		}
	}
}
