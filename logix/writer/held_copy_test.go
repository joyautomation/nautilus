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

FUNCTION_BLOCK Outer
VAR_INPUT Go : BOOL; END_VAR
VAR_OUTPUT Sum : DINT; Hit : BOOL; END_VAR
VAR in1 : Tally; r : DINT; END_VAR
LD
  RUNG a Go in1:Tally(Limit := 2, Req => r, N => Sum) ( Hit )
END_LD
END_FUNCTION_BLOCK
`

// heldRungs writes a program of one rung and gives its Logix rungs; heldFile
// the whole file.
func heldRungs(t *testing.T, rung string) ([]string, []Diag) {
	t.Helper()
	f, diags := heldFile(t, rung)
	if f == nil {
		return nil, diags
	}
	return rungTexts(f.Controller.Programs[0].Routines[0]), nil
}

func rungTexts(r *l5x.Routine) (got []string) {
	for _, rg := range r.Rungs {
		got = append(got, strings.TrimSpace(rg.Text))
	}
	return got
}

func heldFile(t *testing.T, rung string) (*l5x.File, []Diag) {
	t.Helper()
	vars := "q : Tally; q2 : Tally; p : Plain; g : Gate; o : Outer; t : TOF; t2 : TON; k : CTU; t3 : TONR;"
	if strings.Contains(rung, "rd:") {
		vars += " rd : READ;" // refused when no rung calls it
	}
	src := "PROGRAM P\nVAR_EXTERNAL A, B, F, Y : BOOL; C, D, R : DINT; END_VAR\n" +
		"VAR " + vars + " END_VAR\nLD\n  RUNG r\n    " + rung + "\nEND_LD\nEND_PROGRAM\n"
	out, diags, err := Write(src, Options{Controller: "T", Libs: []string{heldLib}, Channels: line2, ExportDate: "(pinned)"})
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
	return f, nil
}

const (
	heldN = "XIC(q.EnableIn)MOVE(q.N,C);"
	read  = "rd:READ(ID := 'line2', VAR_1 := 'Remote', RD_1 := D)"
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
		{"behind a contact and a message", "A " + read + " q:Tally(Limit := 2, Req => R, N => C)", "XIC(A)MSG(rd)Tally(q,2,R);|" + heldN},
		{"a branch that can stop power in every leg", "[ A | { D := 2 } B ] q:Tally(Limit := 2, Req => R, N => C)", "[XIC(A) ,MOVE(2,D) XIC(B) ]Tally(q,2,R);|" + heldN},

		{"behind a message", read + " q:Tally(Limit := 2, Req => R, N => C)", "MSG(rd)Tally(q,2,R);|MOVE(q.N,C);"},
		{"behind a branch with a leg that always passes power", "[ A | { D := 2 } ] q:Tally(Limit := 2, Req => R, N => C)", "[XIC(A) ,MOVE(2,D) ]Tally(q,2,R);|MOVE(q.N,C);"},
		{"a Required output, stored by the call, and a RETURN", "A q:Tally(Limit := 2, Req => R) ( RETURN )", "XIC(A)Tally(q,2,R)TND();"},
		{"on the rail", "q:Tally(Limit := 2, Req => R, N => C, Pass => F) ( Y )", "Tally(q,2,R)OTE(Y);|MOVE(q.N,C);|XIC(q.Pass)OTE(F);"},
		{"behind a MOVE", "{ D := 1 } q:Tally(Limit := 2, Req => R, N => C)", "MOVE(1,D)Tally(q,2,R);|MOVE(q.N,C);"},
		{"behind every data form and an edge coil", "{ D := D + 1 } { D := D - 1 } { D := D * 2 } { D := D / 2 } { D := ABS(D) } { D := D MOD 2 } ( P Y ) q:Tally(Limit := 2, Req => R, N => C)",
			"ADD(D,1,D)SUB(D,1,D)MUL(D,2,D)DIV(D,2,D)ABS(D,D)CPT(D,D MOD 2)OSR(rt_r_Y,Y)Tally(q,2,R);|MOVE(q.N,C);"},
		{"no enable-out", "A p:Plain(N => C) ( Y )", "XIC(A)OTE(en_r_p);|Plain(p,en_r_p)XIC(p.Done)OTE(Y);|MOVE(p.N,C);"},
		// The power lands on Go, so nautilus and Logix both run the call
		// every scan, and EnableIn would always be on.
		{"power on an input", "A g:Gate(N => C) ( Y )", "XIC(A)OTE(en_r_g);|Gate(g,en_r_g)OTE(Y);|MOVE(g.N,C);"},
		{"no power left on an input", "A g:Gate(Go := B, N => C) ( Y )", "XIC(A)Gate(g,B)OTE(Y);|XIC(g.EnableIn)MOVE(g.N,C);"},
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

// The rungs that copy outputs run after the whole rung. Where that is not the
// call's own outcome, the call is refused by name, and the message says the
// way out: a second call of the instance (the copy would take the last call's
// value), and a ( RETURN ), which skips the copies.
func TestAOICopyRungThatCannotCopyTheCall(t *testing.T) {
	const again, ret = "an instance of its own, or a rung of its own", "put the ( RETURN ) on a rung of its own"
	for _, c := range []struct{ name, rung, call, fix string }{
		{"called again behind a condition", "A q:Tally(Limit := 2, Req => R, N => C) q:Tally(Limit := 3, Req => R) ( Y )", "q:Tally is called again later on this rung, and the rung that copies N to C", again},
		{"called again on the rail", "q:Tally(Limit := 2, Req => R, N => C) q:Tally(Limit := 3, Req => R)", "q:Tally is called again later on this rung, and the rung that copies N to C", again},
		{"both copied", "q:Tally(Limit := 2, Req => R, N => C) q:Tally(Limit := 3, Req => R, N => D)", "q:Tally is called again later on this rung, and the rung that copies N to C", again},
		{"a timer called again, in a branch", "t2:TON(PT := T#1S, Q => F) [ t2:TON(PT := T#1S) | A ] ( Y )", "t2:TON is called again later on this rung, and the rung that copies Q to F", again},

		{"a RETURN behind a condition", "A q:Tally(Limit := 2, Req => R, N => C) ( RETURN )", "q:Tally: the rung that copies N to C", ret},
		{"a RETURN on the rail", "q:Tally(Limit := 2, Req => R, N => C) ( Y ) ( RETURN )", "q:Tally: the rung that copies N to C", ret},
		{"a block with no enable-out", "A p:Plain(N => C) ( RETURN )", "p:Plain: the rung that copies N to C", ret},
		{"a timer's output", "A t2:TON(PT := T#1S, Q => F) ( RETURN )", "t2:TON: the rung that copies Q to F", ret},
		{"a counter's value", "A k:CTU(PV := 3, CV => C) ( RETURN )", "k:CTU: the rung that copies CV to C", ret},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, diags := heldRungs(t, c.rung)
			if len(diags) != 1 || diags[0].Rule != ruleFBPin || !strings.Contains(diags[0].Message, c.call) || !strings.Contains(diags[0].Message, c.fix) {
				t.Errorf("want the call refused by name (%s … %s), got %v", c.call, c.fix, diags)
			}
		})
	}
}

// A call inside another block's body copies the same way, in that block's
// own logic.
func TestAOIHeldCopyInABlockBody(t *testing.T) {
	f, diags := heldFile(t, "A o:Outer(Sum => C)")
	if len(diags) > 0 {
		t.Fatal(diags)
	}
	for _, a := range f.Controller.AOIs {
		if a.Name == "Outer" {
			got, want := strings.Join(rungTexts(a.Routines[0]), "|"), "XIC(Go)Tally(in1,2,r)OTE(Hit);|XIC(in1.EnableIn)MOVE(in1.N,Sum);"
			if got != want {
				t.Errorf("got  %s\nwant %s", got, want)
			}
			return
		}
	}
	t.Fatal("no definition of Outer")
}

// A call inside a branch is refused, so the condition ahead of a call is all
// on its own rung, where stopsPower looks for it.
func TestAOICopyOfACallInABranchIsRefused(t *testing.T) {
	_, diags := heldRungs(t, "A [ q:Tally(Limit := 2, Req => R, N => C) | B ] ( Y )")
	if len(diags) != 1 || diags[0].Rule != ruleTOFPosition || !strings.Contains(diags[0].Message, "q:Tally inside a branch") {
		t.Errorf("want the call refused by name, got %v", diags)
	}
}
