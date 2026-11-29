package st

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/ir"
)

// ACCEPTED(<path>), the expr: stage's other built-in (#1458 slice 12): it
// reads the push state of a both: leaf, as WRITTEN does of a to: leaf.

// Its argument is marked: never read as a value, so quality, the input gate
// and the dependency order leave it out.
func TestAcceptedArgIsMarked(t *testing.T) {
	sib := func(n string) bool { return n == "SpeedSP" }
	out, refs, err := RewriteExpr("D1", sib, "NOT accepted(SpeedSP)")
	if err != nil {
		t.Fatal(err)
	}
	if out != "NOT accepted(D1.SpeedSP)" {
		t.Errorf("rewritten %q", out)
	}
	if len(refs) != 1 || !refs[0].Written || refs[0].Full("D1") != "D1.SpeedSP" {
		t.Errorf("refs %+v", refs)
	}
}

// Only a body lowered with LowerOpts.Accepted has ACCEPTED; it lowers to
// the host function with the id the resolver gave, and the path is no
// value read. A FUNCTION has none, and WRITTEN's option does not give it.
func TestAcceptedOnlyInTheBodyGivenIt(t *testing.T) {
	asked := []string{}
	opts := LowerOpts{
		ImplicitGlobals: map[string]*ir.Type{"D1": nil},
		Accepted: func(p string) (int, error) {
			asked = append(asked, p)
			return 3, nil
		},
	}
	prog, err := Parse("PROGRAM E\nVAR x : BOOL; END_VAR\nx := NOT ACCEPTED(D1.SpeedSP);\nEND_PROGRAM\n")
	if err != nil {
		t.Fatal(err)
	}
	low, err := LowerWithOpts(prog, opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(low.Globals) != 0 {
		t.Errorf("the path was read as a value: globals %v", low.Globals)
	}
	if len(asked) != 1 || asked[0] != "D1.SpeedSP" {
		t.Errorf("asked %v", asked)
	}
	var call *ir.Call
	if u, ok := low.Body[0].(*ir.Assign).Value.(*ir.UnOp); ok {
		call, _ = u.X.(*ir.Call)
	}
	if call == nil || call.HostFn == nil || call.Args[0].(*ir.Lit).V.I != 3 {
		t.Fatalf("lowered %#v", low.Body[0].(*ir.Assign).Value)
	}
	v, _ := call.HostFn(nil, []ir.Value{ir.IntVal(3)})
	if !v.B {
		t.Error("a host that cannot answer said FALSE: nothing is known refused")
	}

	fn, _ := Parse("FUNCTION F : BOOL\nVAR_INPUT y : INT; END_VAR\nF := ACCEPTED(y);\nEND_FUNCTION\nPROGRAM E\nEND_PROGRAM\n")
	if _, err := LowerWithOpts(fn, opts); err == nil || !strings.Contains(err.Error(), `unknown function "ACCEPTED": ACCEPTED(<path>) is an expr: member's built-in`) {
		t.Errorf("a FUNCTION's ACCEPTED: %v", err)
	}
	only := LowerOpts{ImplicitGlobals: opts.ImplicitGlobals, Written: func(string) (int, error) { return 0, nil }}
	if _, err := LowerWithOpts(prog, only); err == nil || !strings.Contains(err.Error(), `unknown function "ACCEPTED"`) {
		t.Errorf("WRITTEN's option gave ACCEPTED: %v", err)
	}
}

// A project FUNCTION named ACCEPTED hides the built-in for an expression
// that calls it; inside a FUNCTION, ACCEPTED is impure.
func TestAcceptedClashAndPurity(t *testing.T) {
	opts := LowerOpts{ImplicitGlobals: map[string]*ir.Type{"D1": nil}, Accepted: func(string) (int, error) { return 0, nil }}
	prog, _ := Parse("FUNCTION Accepted : BOOL\nVAR_INPUT x : INT; END_VAR\nAccepted := x > 0;\nEND_FUNCTION\nPROGRAM E\nVAR x : BOOL; END_VAR\nx := ACCEPTED(D1.SpeedSP);\nEND_PROGRAM\n")
	if _, err := LowerWithOpts(prog, opts); err == nil || !strings.Contains(err.Error(), "hides the built-in ACCEPTED(<path>)") {
		t.Errorf("a FUNCTION Accepted: %v", err)
	}
	lib, _ := Parse("FUNCTION Ac : BOOL\nVAR_INPUT x : INT; END_VAR\nAc := ACCEPTED(x);\nEND_FUNCTION\nPROGRAM E\nEND_PROGRAM\n")
	e, _ := ParseExpr("ACCEPTED(D1.SpeedSP) AND Ac(1)")
	ps := ExprPurity(lib, e)
	if len(ps) != 1 || ps[0].Func != "Ac" || !strings.Contains(ps[0].Rule, "calls ACCEPTED(), which only an expr: itself may call") {
		t.Errorf("problems %+v", ps)
	}
}
