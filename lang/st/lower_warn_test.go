package st

import (
	"fmt"
	"strings"
	"testing"
)

// lowerWarnings lowers src and returns the warnings it raised, as
// "line:col: message".
func lowerWarnings(t *testing.T, src string) []string {
	t.Helper()
	prog, err := Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	warn := func(w LowerWarning) {
		out = append(out, fmt.Sprintf("%d:%d: %s", w.Pos.Line, w.Pos.Col, w.Msg))
	}
	if _, err := LowerWithOpts(prog, LowerOpts{Warn: warn}); err != nil {
		t.Fatal(err)
	}
	return out
}

// F-16: an integer where a TIME is expected compiles, read as
// milliseconds — IEC 61131-3 has no such conversion, and an author who
// meant seconds gets a timer a thousand times short. Lowering warns where
// it happens and names the literal that says the same thing; a T# literal
// and an explicit TO_TIME are silent. A REAL is not read as milliseconds:
// it is refused, as a FUNCTION argument is (#498, #1382). A FUNCTION_BLOCK's declarations are
// lowered twice (signature, body) and still warn once.
func TestIntegerWhereTimeIsExpectedWarns(t *testing.T) {
	got := lowerWarnings(t, `
FUNCTION_BLOCK Blinker
VAR_INPUT Period : TIME := 750; END_VAR
END_FUNCTION_BLOCK
PROGRAM Main
VAR
    t1 : TON;
    t2 : TON;
    t3 : TON;
    t4 : TON;
    t5 : TON;
    b  : Blinker;
    n  : DINT := 5;
    d  : TIME := 90000;
END_VAR
t1(IN := TRUE, PT := 30000);
t2(IN := TRUE, PT := n);
t3(IN := TRUE, PT := T#30S);
t4(IN := TRUE, PT := TO_TIME(n));
t5(IN := TRUE, PT := T#1500MS); (* PT := 1.5 is refused: TestFBInputFollowsTheArgumentRule *)
b(Period := 250);
END_PROGRAM`)
	want := []string{
		"3:28: initial value: integer 750 read as milliseconds where a TIME is expected; write T#750MS",
		"14:18: initial value: integer 90000 read as milliseconds where a TIME is expected; write T#1M30S",
		"16:22: TON input PT: integer 30000 read as milliseconds where a TIME is expected; write T#30S",
		"17:22: TON input PT: n (a DINT) read as milliseconds where a TIME is expected; write a T# literal, or TO_TIME(n) if milliseconds are meant",
		"21:13: Blinker input Period: integer 250 read as milliseconds where a TIME is expected; write T#250MS",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("warnings:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// #1568: a FUNCTION argument takes an integer into a TIME as an FB input
// does, read as milliseconds with the same warning, named and positional.
// It used to be refused while PT := 5000 on a TON passed.
func TestIntegerIntoTimeFunctionArgumentWarnsLikeAnInput(t *testing.T) {
	got := lowerWarnings(t, `
FUNCTION Twice : TIME
VAR_INPUT p : TIME; END_VAR
Twice := p + p;
END_FUNCTION
PROGRAM Main
VAR n : DINT := 5; a : TIME; b : TIME; c : TIME; END_VAR
a := Twice(p := 5000);
b := Twice(n);
c := Twice(T#5S);
END_PROGRAM`)
	want := []string{
		"8:17: Twice input p: integer 5000 read as milliseconds where a TIME is expected; write T#5S",
		"9:12: Twice input p: n (a DINT) read as milliseconds where a TIME is expected; write a T# literal, or TO_TIME(n) if milliseconds are meant",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("warnings:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	h, _, _ := scanN(t, `
FUNCTION Twice : TIME
VAR_INPUT p : TIME; END_VAR
Twice := p + p;
END_FUNCTION
PROGRAM Main
VAR_EXTERNAL a : TIME; END_VAR
a := Twice(p := 5000);
END_PROGRAM`, 1, nil)
	if got := h.globals["a"].I; got != 10000 {
		t.Errorf("Twice(p := 5000) = %d ms, want 10000", got)
	}
}
