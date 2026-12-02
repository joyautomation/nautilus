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

// Review of #1655: a function block passed as an input pin is still the
// caller's instance (a store does not copy one), so it keeps timing.
func TestFBInputPinStaysTheCallersInstance(t *testing.T) {
	p := lowerOK(t, `FUNCTION_BLOCK Wrap
VAR_INPUT tm : TON; go : BOOL; END_VAR
VAR_OUTPUT q : BOOL; END_VAR
tm(IN := go, PT := T#250MS);
q := tm.Q;
END_FUNCTION_BLOCK
PROGRAM P
VAR_EXTERNAL Done : BOOL; END_VAR
VAR mine : TON; w : Wrap; END_VAR
w(tm := mine, go := TRUE);
Done := w.q;
END_PROGRAM`)
	frame := ir.NewFrame(p)
	h := newFakeHost()
	h.now = 1000
	for i := 0; i < 5; i++ {
		if err := ir.Run(p, frame, h); err != nil {
			t.Fatal(err)
		}
		if want := i >= 3; h.vals["Done"].B != want {
			t.Errorf("scan %d (+%d ms): Done = %v, want %v", i, i*100, h.vals["Done"].B, want)
		}
		h.now += 100
	}
}

// An FB's initializer may build an instance of an FB declared further
// down, which holds one of a third: each is built once all are complete.
func TestInitializerOnAnFBDeclaredLater(t *testing.T) {
	p := lowerOK(t, `FUNCTION_BLOCK B
VAR_INPUT gain : INT; END_VAR
VAR_OUTPUT out : INT; END_VAR
VAR c : C; END_VAR
c(x := gain);
out := c.y;
END_FUNCTION_BLOCK
FUNCTION_BLOCK A
VAR_OUTPUT out : INT; END_VAR
VAR b : B := (gain := 3); END_VAR
b();
out := b.out * 12;
END_FUNCTION_BLOCK
FUNCTION_BLOCK C
VAR_INPUT x : INT; END_VAR
VAR_OUTPUT y : INT; END_VAR
y := x;
END_FUNCTION_BLOCK
PROGRAM P
VAR_EXTERNAL Out : INT; END_VAR
VAR a : A; END_VAR
a();
Out := a.out;
END_PROGRAM`)
	h := newFakeHost()
	if err := ir.Run(p, ir.NewFrame(p), h); err != nil {
		t.Fatal(err)
	}
	if got := h.vals["Out"].I; got != 36 {
		t.Errorf("Out = %d, want 36", got)
	}
}

// A nested list changes only what it names: the member's own declared
// initial value stays for the rest.
func TestNestedInitializerKeepsTheMembersDeclaredValue(t *testing.T) {
	p := lowerOK(t, `TYPE Point : STRUCT X : REAL; Y : REAL; END_STRUCT; END_TYPE
TYPE Outer : STRUCT P : Point := (X := 3.0); Q : Point; END_STRUCT; END_TYPE
PROGRAM P
VAR_EXTERNAL X : REAL; Y : REAL; END_VAR
VAR o : Outer := (P := (Y := 1.0),); END_VAR
X := o.P.X;
Y := o.P.Y;
END_PROGRAM`)
	h := newFakeHost()
	if err := ir.Run(p, ir.NewFrame(p), h); err != nil {
		t.Fatal(err)
	}
	if h.vals["X"].F != 3.0 || h.vals["Y"].F != 1.0 {
		t.Errorf("P = (%v, %v), want (3, 1)", h.vals["X"].F, h.vals["Y"].F)
	}
}

func TestInitializerMemberTypes(t *testing.T) {
	for _, c := range []struct{ decl, want string }{
		{"t : TON := (PT := TRUE);", "PT: cannot initialise a TIME"},
		{"p : Pt := (X := TRUE);", "X: cannot initialise a REAL"},
		{"o : Outer := (P := 5);", "P: "},
	} {
		src := `TYPE Pt : STRUCT X : REAL; END_STRUCT; END_TYPE
TYPE Outer : STRUCT P : Pt; END_STRUCT; END_TYPE
PROGRAM P
VAR
  ` + c.decl + `
END_VAR
END_PROGRAM`
		prog, err := Parse(src)
		if err == nil {
			_, err = Lower(prog)
		}
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", c.decl, err, c.want)
		}
	}
	// A wrong member is reported on its own line.
	prog, err := Parse("PROGRAM P\nVAR\n  t : TON := (\n    IN := TRUE,\n    PX := T#1S);\nEND_VAR\nEND_PROGRAM")
	if err == nil {
		_, err = Lower(prog)
	}
	if err == nil || !strings.Contains(err.Error(), "line 5") {
		t.Errorf("err = %v, want it at line 5", err)
	}
}

// Two instances of an FB whose internal instance has an initializer each
// run their own copy of it.
func TestInitializedInternalIsPerInstance(t *testing.T) {
	p := lowerOK(t, `FUNCTION_BLOCK Counter2
VAR_INPUT pulse : BOOL; END_VAR
VAR_OUTPUT done : BOOL; END_VAR
VAR c : CTU := (PV := 2); END_VAR
c(CU := pulse);
done := c.Q;
END_FUNCTION_BLOCK
PROGRAM P
VAR_EXTERNAL DoneA : BOOL; DoneB : BOOL; END_VAR
VAR a : Counter2; b : Counter2; n : INT; END_VAR
n := n + 1;
a(pulse := (n MOD 2) = 1);
b(pulse := FALSE);
DoneA := a.done;
DoneB := b.done;
END_PROGRAM`)
	frame := ir.NewFrame(p)
	h := newFakeHost()
	for i := 0; i < 4; i++ {
		if err := ir.Run(p, frame, h); err != nil {
			t.Fatal(err)
		}
	}
	if !h.vals["DoneA"].B || h.vals["DoneB"].B {
		t.Errorf("DoneA = %v, DoneB = %v; want a counted to 2 and b untouched", h.vals["DoneA"].B, h.vals["DoneB"].B)
	}
}

// An initializer builds an FB whose own internal has an initializer: that
// one is applied first, whatever the declaration order or names.
func TestInitializerOrderFollowsContainment(t *testing.T) {
	p := lowerOK(t, `FUNCTION_BLOCK A
VAR_OUTPUT out : INT; END_VAR
VAR b : B := (gain := 3); END_VAR
b();
out := b.out;
END_FUNCTION_BLOCK
FUNCTION_BLOCK B
VAR_INPUT gain : INT; END_VAR
VAR_OUTPUT out : INT; END_VAR
VAR c : C := (x := 4); END_VAR
c();
out := c.y + gain;
END_FUNCTION_BLOCK
FUNCTION_BLOCK C
VAR_INPUT x : INT; END_VAR
VAR_OUTPUT y : INT; END_VAR
y := x;
END_FUNCTION_BLOCK
PROGRAM P
VAR_EXTERNAL Out : INT; END_VAR
VAR a : A; END_VAR
a();
Out := a.out;
END_PROGRAM`)
	h := newFakeHost()
	if err := ir.Run(p, ir.NewFrame(p), h); err != nil {
		t.Fatal(err)
	}
	if got := h.vals["Out"].I; got != 7 {
		t.Errorf("Out = %d, want 7 (B's c starts at x := 4)", got)
	}
}

// An online edit (MigrateFrame) keeps a running instance's values over a
// changed or new initializer; a NEW variable starts at its initializer.
func TestMigrateWithInitializers(t *testing.T) {
	compile := func(decls string) *ir.Program {
		return lowerOK(t, `PROGRAM P
VAR_EXTERNAL Q : BOOL; END_VAR
VAR `+decls+` n : INT; END_VAR
n := n + 1;
c(CU := (n MOD 2) = 1);
Q := c.Q;
END_PROGRAM`)
	}
	old := compile("c : CTU := (PV := 5);")
	frame := ir.NewFrame(old)
	h := newFakeHost()
	for i := 0; i < 3; i++ {
		if err := ir.Run(old, frame, h); err != nil {
			t.Fatal(err)
		}
	}
	next := compile("c : CTU := (PV := 9); d : CTU := (PV := 7);")
	nf, resets := ir.MigrateFrame(next, old, frame)
	if len(resets) != 1 || resets[0] != "d" {
		t.Fatalf("resets %v, want only the new d", resets)
	}
	ci, di := next.SlotIndex["c"], next.SlotIndex["d"]
	c, d := nf.Slots[ci].FB, nf.Slots[di].FB
	// CTU slots: CU, R, PV | Q, CV | _prevCU.
	if c.Slots[2].I != 5 || c.Slots[4].I != 2 {
		t.Errorf("migrated c: PV %d CV %d, want the running PV 5 and CV 2", c.Slots[2].I, c.Slots[4].I)
	}
	if d.Slots[2].I != 7 {
		t.Errorf("new d: PV %d, want its initializer's 7", d.Slots[2].I)
	}
	if c == frame.Slots[old.SlotIndex["c"]].FB {
		t.Errorf("the migrated frame shares the old frame's instance")
	}
	// Running the migrated frame leaves the new program's initial value
	// alone: a cold start of it takes the changed initializer, at zero.
	for i := 0; i < 3; i++ {
		if err := ir.Run(next, nf, h); err != nil {
			t.Fatal(err)
		}
	}
	if cold := ir.NewFrame(next).Slots[ci].FB; cold.Slots[2].I != 9 || cold.Slots[4].I != 0 {
		t.Errorf("a cold frame's c: PV %d CV %d, want the new initializer's 9 and 0", cold.Slots[2].I, cold.Slots[4].I)
	}
	if cold := ir.NewFrame(old).Slots[old.SlotIndex["c"]].FB; cold.Slots[2].I != 5 || cold.Slots[4].I != 0 {
		t.Errorf("the old program's initial c changed: PV %d CV %d, want 5 and 0", cold.Slots[2].I, cold.Slots[4].I)
	}
}

// Re-check of #1655 (M1): the TYPEs resolve before the blocks'
// signatures, so a member initializer over a structure holding an
// in-file FB baked in an empty instance and every scan failed. It is
// refused by name; a variable of the structure takes the initializer and
// gets a whole instance, its own initializers applied.
func TestMemberInitializerOverAnFBIsRefused(t *testing.T) {
	const fb = `FUNCTION_BLOCK MyFB
VAR_INPUT x : INT := 4; END_VAR
VAR c : CTU := (PV := 2); END_VAR
END_FUNCTION_BLOCK
`
	prog, err := Parse(`TYPE
Inner : STRUCT n : INT; f : MyFB; END_STRUCT;
Outer : STRUCT i : Inner := (n := 1); END_STRUCT;
END_TYPE
` + fb + `PROGRAM P
VAR o : Outer; END_VAR
END_PROGRAM`)
	if err == nil {
		_, err = Lower(prog)
	}
	if err == nil || !strings.Contains(err.Error(), "a member holding a function-block instance takes no initial value") {
		t.Fatalf("err = %v, want the member initializer refused", err)
	}
	p := lowerOK(t, `TYPE
Inner : STRUCT n : INT; f : MyFB; END_STRUCT;
Outer : STRUCT i : Inner; END_STRUCT;
END_TYPE
`+fb+`PROGRAM P
VAR_EXTERNAL Out : INT; N : INT; END_VAR
VAR o : Outer := (i := (n := 1)); END_VAR
N := o.i.n;
Out := o.i.f.c.PV + o.i.f.x;
END_PROGRAM`)
	h := newFakeHost()
	if err := ir.Run(p, ir.NewFrame(p), h); err != nil {
		t.Fatal(err)
	}
	if h.vals["N"].I != 1 || h.vals["Out"].I != 6 {
		t.Errorf("N = %d, Out = %d; want 1 and 6 (PV 2 + x 4)", h.vals["N"].I, h.vals["Out"].I)
	}
}

// Re-check of #1655 (S1): a FUNCTION local of an FB type starts as the
// instance its declaration builds, the FB's own initializers applied, as
// the same declaration does in a PROGRAM.
func TestFunctionLocalInitializerSeesTheFBsOwn(t *testing.T) {
	p := lowerOK(t, `TYPE S : STRUCT n : INT; m : MyFB; END_STRUCT; END_TYPE
FUNCTION_BLOCK MyFB
VAR_INPUT x : INT; END_VAR
VAR_OUTPUT y : INT; END_VAR
VAR c : CTU := (PV := 2); END_VAR
y := x + c.PV;
END_FUNCTION_BLOCK
FUNCTION F : INT
VAR m : MyFB := (x := 5); END_VAR
m();
F := m.y;
END_FUNCTION
FUNCTION G : INT
VAR s : S := (n := 5); END_VAR
G := s.n + s.m.c.PV;
END_FUNCTION
PROGRAM P
VAR_EXTERNAL A : INT; B : INT; END_VAR
A := F();
B := G();
END_PROGRAM`)
	h := newFakeHost()
	if err := ir.Run(p, ir.NewFrame(p), h); err != nil {
		t.Fatal(err)
	}
	if h.vals["A"].I != 7 || h.vals["B"].I != 7 {
		t.Errorf("A = %d, B = %d; want 7 and 7 (5 + the FB's own PV 2)", h.vals["A"].I, h.vals["B"].I)
	}
}

// Re-check of #1655 (S3): a member initializer folds over its type's
// members wherever that TYPE is declared; one declared further down is
// resolved first.
func TestMemberInitializerOverATypeDeclaredLater(t *testing.T) {
	p := lowerOK(t, `TYPE
Outer : STRUCT i : Inner := (n := 1); END_STRUCT;
Inner : STRUCT n : INT; m : INT := 7; END_STRUCT;
END_TYPE
PROGRAM P
VAR_EXTERNAL N : INT; M : INT; END_VAR
VAR o : Outer; END_VAR
N := o.i.n;
M := o.i.m;
END_PROGRAM`)
	h := newFakeHost()
	if err := ir.Run(p, ir.NewFrame(p), h); err != nil {
		t.Fatal(err)
	}
	if h.vals["N"].I != 1 || h.vals["M"].I != 7 {
		t.Errorf("N = %d, M = %d; want 1 and 7", h.vals["N"].I, h.vals["M"].I)
	}
	prog, err := Parse(`TYPE
A : STRUCT b : B := (n := 1); END_STRUCT;
B : STRUCT n : INT; a : A := (b := (n := 2)); END_STRUCT;
END_TYPE
PROGRAM P
END_PROGRAM`)
	if err == nil {
		_, err = Lower(prog)
	}
	if err == nil {
		t.Errorf("two structures holding each other through initializers lowered")
	}
}

// A member initializer folds over every structure its member holds, at
// any depth and through arrays, in any declaration order: each is
// resolved first. One that holds a function block at depth is refused
// as at the top.
func TestMemberInitializerOverNestedTypes(t *testing.T) {
	const fb = `FUNCTION_BLOCK MyFB
VAR_INPUT x : INT := 4; END_VAR
END_FUNCTION_BLOCK
`
	for name, c := range map[string]struct{ types, read, refused string }{
		"outer first": {types: `Outer : STRUCT i : Inner := (n := 1); END_STRUCT;
Inner : STRUCT n : INT; d : Deep; END_STRUCT;
Deep : STRUCT k : INT := 7; END_STRUCT;`, read: "o.i.d.k"},
		"inner first": {types: `Inner : STRUCT n : INT; d : Deep; END_STRUCT;
Outer : STRUCT i : Inner := (n := 1); END_STRUCT;
Deep : STRUCT k : INT := 7; END_STRUCT;`, read: "o.i.d.k"},
		"through an array": {types: `Inner : STRUCT n : INT; d : ARRAY[0..1] OF Deep; END_STRUCT;
Outer : STRUCT i : Inner := (n := 1); END_STRUCT;
Deep : STRUCT k : INT := 7; END_STRUCT;`, read: "o.i.d[1].k"},
		"an FB at depth": {types: `Inner : STRUCT n : INT; d : Deep; END_STRUCT;
Outer : STRUCT i : Inner := (n := 1); END_STRUCT;
Deep : STRUCT k : INT := 7; f : MyFB; END_STRUCT;`, read: "o.i.d.k", refused: "holding a function-block instance"},
	} {
		src := "TYPE\n" + c.types + "\nEND_TYPE\n" + fb + `PROGRAM P
VAR_EXTERNAL K : INT; N : INT; END_VAR
VAR o : Outer; END_VAR
K := ` + c.read + `;
N := o.i.n;
END_PROGRAM`
		prog, err := Parse(src)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		p, err := Lower(prog)
		if c.refused != "" {
			if err == nil || !strings.Contains(err.Error(), c.refused) {
				t.Errorf("%s: err = %v, want %q", name, err, c.refused)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		h := newFakeHost()
		if err := ir.Run(p, ir.NewFrame(p), h); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if h.vals["K"].I != 7 || h.vals["N"].I != 1 {
			t.Errorf("%s: K = %d, N = %d; want 7 and 1", name, h.vals["K"].I, h.vals["N"].I)
		}
	}
}
