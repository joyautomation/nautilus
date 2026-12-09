package writer

import (
	"slices"
	"strings"
	"testing"
)

// wantDiagAt fails unless diags hold one at line whose message contains
// want.
func wantDiagAt(t *testing.T, what string, diags []Diag, line int, want string) {
	t.Helper()
	if !slices.ContainsFunc(diags, func(d Diag) bool { return d.Line == line && strings.Contains(d.Message, want) }) {
		t.Errorf("%s: no diagnostic %q at line %d in %v", what, want, line, diags)
	}
}

// TestNegativeDurationsRefused (#1812): a negative duration is no Logix
// timer preset. The old reader refused T#-5s by accident (its unit pattern
// had no sign); the exact reader takes a sign, so each path refuses it by
// line: a rung preset (TON, TOF, an array element), a TIME variable used
// as a preset, an LD expression, an ST PT (-T#5s included), an FBD
// instance's PT and call pin. A TIME literal is no typed integer either:
// y : DINT := T#500 is refused, not written as 500.
func TestNegativeDurationsRefused(t *testing.T) {
	_, diags, err := Write(`PROGRAM P
VAR
  Go : BOOL; Done : BOOL; I : DINT; x : DINT;
  t : TON; f : TOF; u : TON; ts : ARRAY [0..1] OF TON;
  d : TIME := T#-5s;
  y : DINT := T#500;
  z : DINT := TIME#5s;
END_VAR
LD
  RUNG a  Go t:TON(PT := T#-5s) ( Done )
  RUNG b  Go f:TOF(PT := T#-1ms) ( Done )
  RUNG c  Go ts[I]:TON(PT := T#-5s) ( Done )
  RUNG d  Go u:TON(PT := d) ( Done )
  RUNG e  { x := T#-5s + x; }
END_LD
END_PROGRAM`, Options{})
	if err != nil {
		t.Fatal(err)
	}
	neg := "is negative, which a Logix timer preset cannot be"
	wantDiagAt(t, "TON", diags, 10, "t:TON: preset: the time literal T#-5s "+neg)
	wantDiagAt(t, "TOF", diags, 11, "f:TOF: preset: the time literal T#-1ms "+neg)
	wantDiagAt(t, "array TON", diags, 12, "the time literal T#-5s "+neg)
	wantDiagAt(t, "TIME variable", diags, 5, "d: the time literal T#-5s "+neg)
	wantDiagAt(t, "LD expression", diags, 14, "the literal T#-5s (negative")
	wantDiagAt(t, "DINT := T#500", diags, 6, "y:")
	wantDiagAt(t, "DINT := TIME#5s", diags, 7, "z:")

	// (ST and FBD do not parse T#-5s; ST's -T#5s is a negated literal.)
	for _, pt := range []string{"-T#5s", "-TIME#5s"} {
		_, diags, _ = WriteProgram("p.st", "PROGRAM P\nVAR t : TON; go : BOOL; END_VAR\nt(IN := go, PT := "+pt+");\nEND_PROGRAM\n", Options{Controller: "C"})
		wantDiagAt(t, "ST PT := "+pt, diags, 3, "negative")
	}

	opts := Options{Controller: "C", Program: "P", Routine: "Main"}
	_, diags, err = WriteRoutine("P.fbd", `PROGRAM P
VAR_EXTERNAL Go : BOOL; Done : BOOL; END_VAR
VAR
    t : TON := (PT := T#-5s);
END_VAR
FBD
  t(IN := Go)
  Done := t.Q
END_FBD
END_PROGRAM`, opts)
	if err != nil {
		t.Fatal(err)
	}
	wantDiagAt(t, "FBD instance PT", diags, 4, "t.PT: the time literal T#-5s "+neg)
}

// TestFBDTimeChips (#1812): a time literal an FBD assignment reads (an
// IRef chip, x := T#5s, or one wired to a timer's PRE) is its
// milliseconds, LT# alike; one Logix cannot hold is refused at its line,
// never written as raw text.
func TestFBDTimeChips(t *testing.T) {
	opts := Options{Controller: "C", Program: "P", Routine: "Main"}
	doc, diags, err := WriteRoutine("P.fbd", `PROGRAM P
VAR_EXTERNAL Go : BOOL; END_VAR
VAR x : TIME; y : TIME; END_VAR
FBD
  x := T#5s
  y := LT#1500ms
END_FBD
END_PROGRAM`, opts)
	if err != nil || len(diags) != 0 {
		t.Fatalf("%v %v", err, diags)
	}
	for _, want := range []string{`Operand="5000"`, `Operand="1500"`} {
		if !strings.Contains(string(doc), want) {
			t.Errorf("no %s in\n%s", want, doc)
		}
	}
	for _, c := range []struct{ lit, want string }{
		{"T#30d", "the time literal T#30d is beyond the DINT"},
		{"T#1.5ms", "the time literal T#1.5ms is finer than the millisecond"},
		{"LT#1.5ms", "is finer than the millisecond"}, // the FBD reader spells it T#
		{"LTIME#30d", "is beyond the DINT"},
	} {
		doc, diags, err := WriteRoutine("P.fbd", "PROGRAM P\nVAR_EXTERNAL Go : BOOL; END_VAR\nVAR x : TIME; END_VAR\nFBD\n  x := "+c.lit+"\nEND_FBD\nEND_PROGRAM\n", opts)
		if err != nil {
			t.Fatal(err)
		}
		wantDiagAt(t, "x := "+c.lit, diags, 5, c.want)
		if strings.Contains(string(doc), "#") {
			t.Errorf("x := %s written as raw text:\n%s", c.lit, doc)
		}
	}
}

// TestAOITimeDefaultsSayWhy (#1812): a block's TIME parameter default
// Logix cannot hold is refused with the reason. (A negative one does not
// parse; an instance's T#-5s is aoidata_test's.)
func TestAOITimeDefaultsSayWhy(t *testing.T) {
	for _, c := range []struct{ lit, want string }{
		// (#1816: a declaration's value is nautilus's, folded first.)
		{"T#30d", "block Blk: Hold: initial value folds to 2592000000 ms, beyond the DINT"},
		{"T#1.5ms", "block Blk: Hold: initial value: the time literal 1.5ms: finer than the millisecond"},
	} {
		lib := "FUNCTION_BLOCK Blk\nVAR_INPUT Hold : TIME := " + c.lit + "; END_VAR\nVAR_OUTPUT Q : BOOL; END_VAR\nQ := TRUE;\nEND_FUNCTION_BLOCK\n"
		_, diags, _ := WriteST("PROGRAM Main\nVAR b : Blk; END_VAR\nb();\nEND_PROGRAM\n", Options{Controller: "C", Libs: []string{lib}})
		if !slices.ContainsFunc(diags, func(d Diag) bool { return strings.Contains(d.Message, c.want) }) {
			t.Errorf("Hold := %s: %v", c.lit, diags)
		}
	}
}
