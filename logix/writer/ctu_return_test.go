package writer

import (
	"strings"
	"testing"
)

// A counter's reset is a rung that runs right after the counter's rung,
// ahead of what continues it, so a ( RETURN ), a TND that ends the routine,
// never comes before it (nautilus resets, then returns on what is left).
func TestCounterResetRunsBeforeTheReturn(t *testing.T) {
	for _, c := range []struct{ name, rung, want string }{
		{"a condition", "A k:CTU(PV := 3, R := B) ( RETURN )", "XIC(A)CTU(k,?,?);|XIC(B)CLR(k.ACC)OTU(k.DN);|XIC(k.DN)TND();"},
		{"on the rail", "k:CTU(PV := 3, R := B) ( RETURN )", "CTU(k,?,?);|XIC(B)CLR(k.ACC)OTU(k.DN);|XIC(k.DN)TND();"},
		{"beside another output", "A k:CTU(PV := 3, R := B) ( Y ) ( RETURN )", "XIC(A)CTU(k,?,?);|XIC(B)CLR(k.ACC)OTU(k.DN);|XIC(k.DN)[OTE(Y) ,TND() ];"},
		{"a contact after the call", "A k:CTU(PV := 3, R := B) B ( RETURN )", "XIC(A)CTU(k,?,?);|XIC(B)CLR(k.ACC)OTU(k.DN);|XIC(k.DN)XIC(B)TND();"},
		{"a timer after the call", "A k:CTU(PV := 3, R := B) t:TOF(PT := T#1S) ( RETURN )", "XIC(A)CTU(k,?,?);|XIC(B)CLR(k.ACC)OTU(k.DN);|XIC(k.DN)TOF(t,?,?);|XIC(t.DN)TND();"},
		// What has no RETURN has the reset in the same place.
		{"no RETURN", "A k:CTU(PV := 3, R := B) ( Y )", "XIC(A)CTU(k,?,?);|XIC(B)CLR(k.ACC)OTU(k.DN);|XIC(k.DN)OTE(Y);"},
		// A reset-less counter, a timer and a resettable timer have nothing behind the call.
		{"no reset", "A k:CTU(PV := 3) ( RETURN )", "XIC(A)CTU(k,?,?);|XIC(k.DN)TND();"},
		{"a timer", "A t2:TON(PT := T#1S) ( RETURN )", "XIC(A)TON(t2,?,?)XIC(t2.DN)TND();"},
		{"a resettable timer", "A t3:TONR(PT := T#1S, RESET := B) ( RETURN )", "XIC(B)RES(t3);|XIC(A)TON(t3,?,?)XIC(t3.DN)TND();"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, diags := heldRungs(t, c.rung)
			if len(diags) > 0 || strings.Join(got, "|") != c.want {
				t.Errorf("got  %s\nwant %s\n%v", strings.Join(got, "|"), c.want, diags)
			}
		})
	}
}

// The same inside an Add-On Instruction's logic.
func TestCounterResetRunsBeforeTheReturnInABlock(t *testing.T) {
	lib := heldLib + `
FUNCTION_BLOCK Counted
VAR_INPUT Go : BOOL; Clr : BOOL; END_VAR
VAR_OUTPUT Hit : BOOL; END_VAR
VAR kc : CTU; END_VAR
LD
  RUNG a Go kc:CTU(PV := 3, R := Clr) ( RETURN )
  RUNG b Go ( Hit )
END_LD
END_FUNCTION_BLOCK
`
	src := "PROGRAM P\nVAR_EXTERNAL A, F : BOOL; END_VAR\nVAR u : Counted; END_VAR\nLD\n  RUNG r\n    A u:Counted(Clr := F)\nEND_LD\nEND_PROGRAM\n"
	out, diags, err := Write(src, Options{Controller: "T", Libs: []string{lib}, ExportDate: "(pinned)"})
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	want := "XIC(Go)CTU(kc,?,?);\nXIC(Clr)CLR(kc.ACC)OTU(kc.DN);\nXIC(kc.DN)TND();"
	got := strings.ReplaceAll(strings.ReplaceAll(string(out), "<![CDATA[", ""), "]]>", "")
	var rungs []string
	for _, l := range strings.Split(got, "\n") {
		if strings.Contains(l, "(kc") {
			rungs = append(rungs, strings.TrimSpace(l))
		}
	}
	if strings.Join(rungs, "\n") != want {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(rungs, "\n"), want)
	}
}
