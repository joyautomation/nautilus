package ld

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/ir"
)

const returnSrc = `PROGRAM p
VAR_EXTERNAL Stop : BOOL; Mid : BOOL; Early : BOOL; Late : BOOL; END_VAR
LD
  RUNG first  Mid ( Early )
  RUNG halt   Stop ( RETURN )
  RUNG last   TRUE ( Late )
END_LD
END_PROGRAM`

// ( RETURN ) ends the scan when its rung is true: rungs before it ran, rungs
// after it do not, and the skipped rungs' outputs keep their last value
// (they are not cleared), as a Logix TND leaves them.
func TestReturnCoilEndsTheScan(t *testing.T) {
	out, err := Transpile(returnSrc)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "RETURN := Stop") {
		t.Fatalf("netlist:\n%s", out)
	}
	prog := compileST(t, toST(t, returnSrc))
	frame := ir.NewFrame(prog)
	h := newHost()
	scan := func(stop, mid bool) {
		t.Helper()
		h.vals["Stop"], h.vals["Mid"] = ir.BoolVal(stop), ir.BoolVal(mid)
		if err := ir.Run(prog, frame, h); err != nil {
			t.Fatal(err)
		}
	}
	scan(false, true)
	if !h.vals["Early"].B || !h.vals["Late"].B {
		t.Fatalf("no RETURN: want both rungs run, got Early=%v Late=%v", h.vals["Early"].B, h.vals["Late"].B)
	}
	h.vals["Late"] = ir.BoolVal(false) // a sentinel: a skipped rung must not touch it
	scan(true, false)
	if h.vals["Early"].B != false {
		t.Errorf("the rung before RETURN did not run: Early=%v", h.vals["Early"].B)
	}
	if h.vals["Late"].B {
		t.Errorf("the rung after a true RETURN ran")
	}
	h.vals["Early"] = ir.BoolVal(true)
	scan(true, true)
	if !h.vals["Early"].B {
		t.Errorf("rung before RETURN stopped running")
	}
}

// The text, the model and the editor's print agree on the element.
func TestReturnCoilRoundTrip(t *testing.T) {
	m, err := Graph(returnSrc)
	if err != nil {
		t.Fatal(err)
	}
	c := m.Rungs[1].Coils
	if len(c) != 1 || c[0].Kind != "coil" || c[0].Mode != "RETURN" || c[0].Ref != "" {
		t.Fatalf("model: %+v", c)
	}
	if got := printElement(&c[0]); got != "( RETURN )" {
		t.Errorf("print: %q", got)
	}
	if _, err := Transpile(strings.Replace(returnSrc, "Stop ( RETURN )", "Stop ( Mid ) ( return )", 1)); err != nil {
		t.Errorf("RETURN after another coil, lower case: %v", err)
	}
	if _, err := Transpile(strings.Replace(returnSrc, "Stop ( RETURN )", "Stop ( RETURN ) ( Mid )", 1)); err == nil || !strings.Contains(err.Error(), "last coil") {
		t.Errorf("a coil after RETURN must be refused, got %v", err)
	}
}
