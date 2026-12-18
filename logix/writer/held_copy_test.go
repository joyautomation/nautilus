package writer

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// Blocks for the copy-rung tests: Tally's power leaves on EnableOut, Plain's
// on its first BOOL output, and Gate takes the rung's power on a BOOL input.
const heldLib = `FUNCTION_BLOCK Tally
VAR_INPUT Limit : DINT; END_VAR
VAR_OUTPUT
  N : DINT;
  Pass : BOOL;
  Req : DINT; (* @logix required: true *)
  ENO : BOOL; (* @logix enable-out: true *)
END_VAR
LD
  RUNG eno ( ENO )
  RUNG a { N := N + 1; Req := N }
  RUNG b GT(N, Limit) ( R ENO )
  RUNG c EQ(N, 1) ( Pass )
END_LD
END_FUNCTION_BLOCK

FUNCTION_BLOCK Plain
VAR_INPUT Go : BOOL; END_VAR
VAR_OUTPUT Done : BOOL; N : DINT; END_VAR
LD
  RUNG a Go ( Done )
  RUNG b { N := N + 1 }
END_LD
END_FUNCTION_BLOCK

FUNCTION_BLOCK Gate
VAR_INPUT Go : BOOL; END_VAR
VAR_OUTPUT
  N : DINT;
  ENO : BOOL; (* @logix enable-out: true *)
END_VAR
LD
  RUNG eno ( ENO )
  RUNG a Go { N := N + 1 }
END_LD
END_FUNCTION_BLOCK
`

func heldRungs(t *testing.T, rung string, libs ...string) ([]string, []Diag) {
	t.Helper()
	src := "PROGRAM P\nVAR_EXTERNAL A, B, F, Y : BOOL; C, D, R : DINT; END_VAR\n" +
		"VAR q : Tally; q2 : Tally; p : Plain; g : Gate; t : TOF; END_VAR\nLD\n  RUNG r\n    " + rung + "\nEND_LD\nEND_PROGRAM\n"
	out, diags, err := Write(src, Options{Controller: "T", Libs: append([]string{heldLib}, libs...), ExportDate: "(pinned)"})
	if err != nil {
		t.Fatal(err)
	}
	if len(diags) > 0 {
		return nil, diags
	}
	f, err := l5x.Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, rg := range f.Controller.Programs[0].Routines[0].Rungs {
		got = append(got, strings.TrimSpace(rg.Text))
	}
	return got, nil
}

const (
	heldN = "XIC(q.EnableIn)MOVE(q.N,C);"
	heldP = "[XIC(q.EnableIn) XIC(q.Pass) ,XIO(q.EnableIn) XIC(F) ]OTE(F);"
)

// A call the controller can skip copies its outputs only when it ran, as
// nautilus does (lang/ld TestENOBlockHoldsItsTargetsWhileTheRungIsOff); every
// other call keeps the copy rung it had, byte for byte.
func TestAOIOutputCopyHoldsWhileTheCallIsSkipped(t *testing.T) {
	for _, c := range []struct{ name, rung, want string }{
		{"a contact", "A q:Tally(Limit := 2, Req => R, N => C, Pass => F) ( Y )", "XIC(A)Tally(q,2,R)OTE(Y);|" + heldN + "|" + heldP},
		{"at the rung's end", "A q:Tally(Limit := 2, Req => R, N => C)", "XIC(A)Tally(q,2,R);|" + heldN},
		{"a compare", "GT(D, 1) q:Tally(Limit := 2, Req => R, N => C)", "GT(D,1)Tally(q,2,R);|" + heldN},
		{"a branch", "[ A | B ] q:Tally(Limit := 2, Req => R, N => C)", "[XIC(A) ,XIC(B) ]Tally(q,2,R);|" + heldN},
		{"behind another call", "q2:Tally(Limit := 9, Req => R, N => D) q:Tally(Limit := 2, Req => R, N => C)", "Tally(q2,9,R)Tally(q,2,R);|MOVE(q2.N,D);|" + heldN},
		{"behind a block's output", "p:Plain(N => D) q:Tally(Limit := 2, Req => R, N => C)", "Plain(p,1)XIC(p.Done)Tally(q,2,R);|MOVE(p.N,D);|" + heldN},
		{"behind a timer", "A t:TOF(PT := T#1S) q:Tally(Limit := 2, Req => R, N => C)", "XIC(A)TOF(t,?,?);|XIC(t.DN)Tally(q,2,R);|" + heldN},
		{"behind a timer on the rail", "t:TOF(PT := T#1S) q:Tally(Limit := 2, Req => R, N => C)", "TOF(t,?,?);|XIC(t.DN)Tally(q,2,R);|" + heldN},
		{"behind a call with no other BOOL output", "g:Gate(Go := B) q:Tally(Limit := 2, Req => R, N => C)", "Gate(g,B)Tally(q,2,R);|" + heldN},

		{"on the rail", "q:Tally(Limit := 2, Req => R, N => C, Pass => F) ( Y )", "Tally(q,2,R)OTE(Y);|MOVE(q.N,C);|XIC(q.Pass)OTE(F);"},
		{"behind a MOVE", "{ D := 1 } q:Tally(Limit := 2, Req => R, N => C)", "MOVE(1,D)Tally(q,2,R);|MOVE(q.N,C);"},
		{"no enable-out", "A p:Plain(N => C) ( Y )", "XIC(A)OTE(en_r_p);|Plain(p,en_r_p)XIC(p.Done)OTE(Y);|MOVE(p.N,C);"},
		// The power lands on Go, so nautilus and Logix both run the call
		// every scan, and EnableIn would always be on.
		{"power on an input", "A g:Gate(N => C) ( Y )", "XIC(A)OTE(en_r_g);|Gate(g,en_r_g)OTE(Y);|MOVE(g.N,C);"},
		{"no power left on an input", "A g:Gate(Go := B, N => C) ( Y )", "XIC(A)Gate(g,B)OTE(Y);|XIC(g.EnableIn)MOVE(g.N,C);"},
		{"called again, no copy held", "q:Tally(Limit := 2, Req => R, N => C) q:Tally(Limit := 3, Req => R)", "Tally(q,2,R)Tally(q,3,R);|MOVE(q.N,C);"},
		{"called again, the last one copied", "A q:Tally(Limit := 2, Req => R) q:Tally(Limit := 3, Req => R, N => C)", "XIC(A)Tally(q,2,R)Tally(q,3,R);|" + heldN},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, diags := heldRungs(t, c.rung)
			if len(diags) > 0 || strings.Join(got, "|") != c.want {
				t.Errorf("got  %s\nwant %s\n%v", strings.Join(got, "|"), c.want, diags)
			}
		})
	}
}

// Two calls of one instance on a rung: the copies run after both, and
// EnableIn and the outputs are the last call's.
func TestAOIHeldCopyOfAnInstanceCalledAgain(t *testing.T) {
	_, diags := heldRungs(t, "A q:Tally(Limit := 2, Req => R, N => C) q:Tally(Limit := 3, Req => R) ( Y )")
	if len(diags) != 1 || diags[0].Rule != ruleFBPin || !strings.Contains(diags[0].Message, "q:Tally is called again later on this rung") ||
		!strings.Contains(diags[0].Message, "an instance of its own, or a rung of its own") {
		t.Errorf("want the call refused by name, got %v", diags)
	}
}

// A call inside a branch is refused, so the condition ahead of a call is all
// on its own rung, where stopsPower looks for it.
func TestAOICopyOfACallInABranchIsRefused(t *testing.T) {
	_, diags := heldRungs(t, "A [ q:Tally(Limit := 2, Req => R, N => C) | B ] ( Y )")
	if len(diags) != 1 || diags[0].Rule != ruleTOFPosition || !strings.Contains(diags[0].Message, "q:Tally inside a branch") {
		t.Errorf("want the call refused by name, got %v", diags)
	}
}
