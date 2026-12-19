package writer

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// A LOCAL_TIME call's `PIN => target` binding copies the output when the
// call runs, as the other blocks' output bindings do. The copy follows the
// GSV in the same rung, so a rung that is false leaves the target alone.
func localTimeProg(rung string) string {
	return "PROGRAM P\nVAR_EXTERNAL A : BOOL; B : BOOL; F : BOOL; D : DINT; E : DINT; G : REAL; Flag : BOOL; T : ARRAY [0..6] OF DINT; END_VAR\nVAR lt : LOCAL_TIME; sc : SET_CLOCK; END_VAR\nLD\n  RUNG r " + rung + "\nEND_LD\nEND_PROGRAM\n"
}

func TestLocalTimeOutputsAreCopied(t *testing.T) {
	const gsv = "GSV(WallClockTime,,LocalDateTime,lt[0])"
	for _, c := range []struct{ name, rung, want string }{
		{"one output", "A lt:LOCAL_TIME(YEAR => D) ( F )", "XIC(A)" + gsv + "MOVE(lt[0],D)OTE(F);"},
		{"outputs in call order", "A lt:LOCAL_TIME(SECOND => E, MONTH => D) ( F )", "XIC(A)" + gsv + "MOVE(lt[5],E)MOVE(lt[1],D)OTE(F);"},
		{"milliseconds", "A lt:LOCAL_TIME(MILLISECOND => D) ( F )", "XIC(A)" + gsv + "DIV(lt[6],1000,D)OTE(F);"},
		{"into a REAL", "A lt:LOCAL_TIME(HOUR => G) ( F )", "XIC(A)" + gsv + "MOVE(lt[3],G)OTE(F);"},
		{"in a branch leg", "A [ lt:LOCAL_TIME(DAY => D) | B ] ( F )", "XIC(A)[" + gsv + " MOVE(lt[2],D) ,XIC(B) ]OTE(F);"},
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
		{"SET_CLOCK's error", "A sc:SET_CLOCK(YEAR := D, ERR => E) ( F )", "no error output"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, diags, err := Write(localTimeProg(c.rung), Options{Controller: "C"})
			if err != nil {
				t.Fatal(err)
			}
			if len(diags) != 1 || diags[0].Rule != ruleFBPin || diags[0].Line == 0 || !strings.Contains(diags[0].Message, c.want) {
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
