package writer

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/lang/ld"
)

// A LOCAL_TIME call's `PIN => target` binding copies the output when the
// call runs, as the other blocks' output bindings do. The copy follows the
// GSV in the same rung, so a rung that is false leaves the target alone.
func localTimeProg(rung string) string {
	return "PROGRAM P\nVAR_EXTERNAL A : BOOL; B : BOOL; F : BOOL; D : DINT; E : DINT; G : REAL; Lr : LREAL; Si : SINT; I2 : INT; Flag : BOOL; T : ARRAY [0..6] OF DINT; END_VAR\nVAR lt : LOCAL_TIME; sc : SET_CLOCK; tm : TON; END_VAR\nLD\n  RUNG r " + rung + "\nEND_LD\nEND_PROGRAM\n"
}

func TestLocalTimeOutputsAreCopied(t *testing.T) {
	const gsv = "GSV(WallClockTime,,LocalDateTime,lt[0])"
	for _, c := range []struct{ name, rung, want string }{
		{"one output", "A lt:LOCAL_TIME(YEAR => D) ( F )", "XIC(A)" + gsv + "MOVE(lt[0],D)OTE(F);"},
		{"outputs in call order", "A lt:LOCAL_TIME(SECOND => E, MONTH => D) ( F )", "XIC(A)" + gsv + "MOVE(lt[5],E)MOVE(lt[1],D)OTE(F);"},
		{"milliseconds", "A lt:LOCAL_TIME(MILLISECOND => D) ( F )", "XIC(A)" + gsv + "DIV(lt[6],1000,D)OTE(F);"},
		{"into a REAL", "A lt:LOCAL_TIME(HOUR => G) ( F )", "XIC(A)" + gsv + "MOVE(lt[3],G)OTE(F);"},
		{"in a branch leg", "A [ lt:LOCAL_TIME(DAY => D) | B ] ( F )", "XIC(A)[" + gsv + " MOVE(lt[2],D) ,XIC(B) ]OTE(F);"},
		{"every output, in any case", "A lt:LOCAL_TIME(year => D, Month => E, DAY => T[0], hour => T[1], MINUTE => T[2], second => T[3], MILLISECOND => T[4]) ( F )",
			"XIC(A)" + gsv + "MOVE(lt[0],D)MOVE(lt[1],E)MOVE(lt[2],T[0])MOVE(lt[3],T[1])MOVE(lt[4],T[2])MOVE(lt[5],T[3])DIV(lt[6],1000,T[4])OTE(F);"},
		{"spaces in the target", "A lt:LOCAL_TIME(YEAR => T[ 5 ]) ( F )", "XIC(A)" + gsv + "MOVE(lt[0],T[5])OTE(F);"},
		{"into an LREAL", "A lt:LOCAL_TIME(YEAR => Lr) ( F )", "XIC(A)" + gsv + "MOVE(lt[0],Lr)OTE(F);"},
		{"no outputs bound", "A lt:LOCAL_TIME() ( F )", "XIC(A)" + gsv + "OTE(F);"},
	} {
		t.Run(c.name, func(t *testing.T) {
			src := localTimeProg(c.rung)
			out, diags, err := Write(src, Options{Controller: "C", ExportDate: "(pinned)"})
			if err != nil || len(diags) > 0 {
				t.Fatal(err, diags)
			}
			if got := rungTexts(parseL5X(t, out).Controller.Programs[0].Routines[0]); len(got) != 1 || got[0] != c.want {
				t.Errorf("rungs %q, want %q", got, c.want)
			}
			if _, problems, err := RoundTrip(src, Options{Controller: "C"}); err != nil || len(problems) > 0 {
				t.Errorf("round trip: %v %v", err, problems)
			}
		})
	}
}

// What the controller cannot copy is refused by name, with the rung's line,
// where it used to be written without the copy and without a word.
func TestLocalTimeOutputsRefusedByName(t *testing.T) {
	for _, c := range []struct{ name, rung, want string }{
		{"an output it has not", "A lt:LOCAL_TIME(WEEKDAY => D) ( F )", "no output WEEKDAY"},
		{"an input", "A lt:LOCAL_TIME(YEAR := D) ( F )", "takes no inputs"},
		{"an output twice", "A lt:LOCAL_TIME(YEAR => D, YEAR => E) ( F )", "bound twice"},
		{"a BOOL target", "A lt:LOCAL_TIME(YEAR => Flag) ( F )", "BOOL"},
		{"milliseconds into a REAL", "A lt:LOCAL_TIME(MILLISECOND => G) ( F )", "keep the fraction"},
		{"milliseconds into an LREAL", "A lt:LOCAL_TIME(MILLISECOND => Lr) ( F )", "keep the fraction"},
		{"the year into a SINT", "A lt:LOCAL_TIME(YEAR => Si) ( F )", "DINT to SINT"},
		{"a second into an INT", "A lt:LOCAL_TIME(SECOND => I2) ( F )", "DINT to INT"},
		{"a number", "A lt:LOCAL_TIME(YEAR => 5) ( F )", "not a tag"},
		{"an expression", "A lt:LOCAL_TIME(YEAR => D + 1) ( F )", "not a tag"},
		{"the instance's own member", "A lt:LOCAL_TIME(YEAR => lt.MONTH) ( F )", "own tag"},
		{"a member the block has not", "A lt:LOCAL_TIME(YEAR => tm.XX) ( F )", "XX"},
		{"SET_CLOCK's error", "A sc:SET_CLOCK(YEAR := D, ERR => E) ( F )", "no error output"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, diags, err := Write(localTimeProg(c.rung), Options{Controller: "C"})
			if err != nil {
				t.Fatal(err)
			}
			if len(diags) != 1 || diags[0].Rule != ruleFBPin && diags[0].Rule != ruleMember || diags[0].Line == 0 || !strings.Contains(diags[0].Message, c.want) {
				t.Errorf("diagnostics %+v, want %q", diags, c.want)
			}
		})
	}
}

func parseL5X(t *testing.T, out []byte) *l5x.File {
	t.Helper()
	f, err := l5x.Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// A call that binds an output is not the import's call-and-copy of the whole
// clock: folding it into the GSV of the array the assignment after it names
// would leave out the call's own copy. The instance keeps its tag, the
// assignment is read as any assignment, and what it cannot spell is refused.
func TestLocalTimeOutputBesideTheImportsCopyDoesNotFold(t *testing.T) {
	rung := "A lt:LOCAL_TIME(YEAR => D) { T[0] := lt.YEAR; T[1] := lt.MONTH; T[2] := lt.DAY; T[3] := lt.HOUR; T[4] := lt.MINUTE; T[5] := lt.SECOND; T[6] := lt.MILLISECOND * 1000 } ( F )"
	_, diags, err := Write(localTimeProg(rung), Options{Controller: "C"})
	if err != nil {
		t.Fatal(err)
	}
	if len(diags) == 0 || !strings.Contains(diags[0].Message, "lt.MILLISECOND") {
		t.Errorf("diagnostics %+v", diags)
	}
}

// An ST call's output binding is not copied either, so the routine is refused
// by name where it used to write the clock read and drop the copy in silence.
func TestLocalTimeOutputBindingInSTIsRefused(t *testing.T) {
	src := "PROGRAM P\nVAR_EXTERNAL D : DINT; END_VAR\nVAR lt : LOCAL_TIME; END_VAR\nlt(YEAR => D);\nEND_PROGRAM\n"
	_, diags, err := WriteST(src, Options{Controller: "C"})
	if err != nil {
		t.Fatal(err)
	}
	if len(diags) != 1 || diags[0].Rule != ruleFBPin || diags[0].Line == 0 || !strings.Contains(diags[0].Message, "YEAR") {
		t.Errorf("diagnostics %+v", diags)
	}
}

// The comparator reads the written copies back: a copy that is changed or
// gone after the write is a problem it reports.
func TestLocalTimeCopyComparatorCanFail(t *testing.T) {
	src := localTimeProg("A lt:LOCAL_TIME(YEAR => D, MONTH => E) ( F )")
	doc, problems, err := RoundTrip(src, Options{Controller: "C"})
	if err != nil || len(problems) > 0 {
		t.Fatal(err, problems)
	}
	m, err := ld.Graph(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, from, to string }{
		{"a different target", "MOVE(lt[0],D)", "MOVE(lt[0],E)"},
		{"a different element", "MOVE(lt[1],E)", "MOVE(lt[2],E)"},
		{"a copy gone", "MOVE(lt[0],D)", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			bad := []byte(strings.Replace(string(doc), c.from, c.to, 1))
			if string(bad) == string(doc) {
				t.Fatal("nothing to change")
			}
			_, problems, err := roundTripDoc(m, bad, Options{Controller: "C"})
			if err == nil && len(problems) == 0 {
				t.Error("the comparator found nothing")
			}
		})
	}
}
