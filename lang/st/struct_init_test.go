package st

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/ir"
)

// IEC 61131-3 structured initialization: an instance or a STRUCT starts
// at the members its declaration gives (`t : TON := (PT := T#50MS);`).
// It is how a Logix FBD block's stored settings (a TONR's PRE, an AOI's
// configuration) come into nautilus.

func lowerOK(t *testing.T, src string) *ir.Program {
	t.Helper()
	prog, err := Parse(src)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	ir, err := Lower(prog)
	if err != nil {
		t.Fatalf("lower: %v", err)
	}
	return ir
}

func TestInstanceStartsAtItsInitializer(t *testing.T) {
	p := lowerOK(t, `PROGRAM P
VAR_EXTERNAL Done : BOOL; Held : BOOL; END_VAR
VAR
    t : TON := (PT := T#50MS);
    s : SR := (Q1 := TRUE);
END_VAR
t(IN := TRUE);
Done := t.Q;
s(S1 := FALSE, R := FALSE);
Held := s.Q1;
END_PROGRAM`)
	frame := ir.NewFrame(p)
	h := newFakeHost()
	h.now = 1000
	want := []bool{false, false, false, true}
	for i, w := range want {
		if err := ir.Run(p, frame, h); err != nil {
			t.Fatal(err)
		}
		if got := h.vals["Done"].B; got != w {
			t.Errorf("scan %d (+%d ms): Done = %v, want %v (PT from the initializer)", i, i*20, got, w)
		}
		if !h.vals["Held"].B {
			t.Errorf("scan %d: Held = false; the latch starts set", i)
		}
		h.now += 20
	}
}

func TestStructStartsAtItsInitializer(t *testing.T) {
	p := lowerOK(t, `TYPE Point : STRUCT X : REAL; Y : REAL; END_STRUCT; END_TYPE
TYPE Seg : STRUCT A : Point; B : Point; Tag : INT := 7; END_STRUCT; END_TYPE
PROGRAM P
VAR_EXTERNAL Out : REAL; Tag : INT; END_VAR
VAR CONSTANT K : INT := 1; END_VAR
VAR
    s : Seg := (A := (X := 1.5), B := (Y := 2.5));
    x : INT := (K + 2);
END_VAR
Out := s.A.X + s.B.Y + s.A.Y;
Tag := s.Tag + x;
END_PROGRAM`)
	h := newFakeHost()
	if err := ir.Run(p, ir.NewFrame(p), h); err != nil {
		t.Fatal(err)
	}
	if got := h.vals["Out"].F; got != 4.0 {
		t.Errorf("Out = %v, want 4.0 (A.X 1.5 + B.Y 2.5, A.Y left at zero)", got)
	}
	if got := h.vals["Tag"].I; got != 10 {
		t.Errorf("Tag = %v, want 10 (a member left out keeps its declared 7; a parenthesized expression still folds)", got)
	}
}

// Each frame runs its own copy of the declared instance: running one
// moves neither the program's initial value nor another frame's.
func TestInitializedInstanceIsNotSharedBetweenFrames(t *testing.T) {
	p := lowerOK(t, `PROGRAM P
VAR_EXTERNAL Done : BOOL; END_VAR
VAR c : CTU := (PV := 2); END_VAR
c(CU := NOT c.CU);
Done := c.Q;
END_PROGRAM`)
	a, b := ir.NewFrame(p), ir.NewFrame(p)
	h := newFakeHost()
	for i := 0; i < 4; i++ {
		if err := ir.Run(p, a, h); err != nil {
			t.Fatal(err)
		}
	}
	if !h.vals["Done"].B {
		t.Fatalf("frame a never counted to its PV of 2")
	}
	if err := ir.Run(p, b, h); err != nil {
		t.Fatal(err)
	}
	if h.vals["Done"].B {
		t.Errorf("frame b started where frame a had counted to: the instance is shared")
	}
	if c := ir.NewFrame(p); c.Slots[0].FB.Slots[0].B || c.Slots[0].FB == a.Slots[0].FB {
		t.Errorf("a new frame is not a fresh copy of the declared instance")
	}
}

func TestInitializerErrors(t *testing.T) {
	for _, c := range []struct{ decl, want string }{
		{"t : TON := (PX := T#1S);", "has no input or output PX"},
		{"t : TON := (PT := T#1S, PT := T#2S);", "PT is given twice"},
		{"t : Gate := (n := 3);", "Gate.n is not an input or an output"},
		{"i : INT := (A := 1);", "is for a function block instance or a STRUCT"},
	} {
		src := `FUNCTION_BLOCK Gate
VAR_INPUT In : BOOL; END_VAR
VAR n : INT; END_VAR
n := n + 1;
END_FUNCTION_BLOCK
PROGRAM P
VAR ` + c.decl + ` END_VAR
END_PROGRAM`
		prog, err := Parse(src)
		if err == nil {
			_, err = Lower(prog)
		}
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want it to say %q", c.decl, err, c.want)
		}
	}
}
