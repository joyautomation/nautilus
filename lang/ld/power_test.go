package ld

import (
	"fmt"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/ir"
)

// The power at a point of a rung is computed once, from the values the
// rung saw when power reached that point, and a branch leg's power-in is
// the branch's. These run the lowered program, not its text.

func b2v(b bool) ir.Value { return ir.BoolVal(b) }

// combos calls f with every assignment of n booleans.
func combos(n int, f func(v []bool)) {
	for m := 0; m < 1<<n; m++ {
		v := make([]bool, n)
		for i := range v {
			v[i] = m&(1<<i) != 0
		}
		f(v)
	}
}

// An assignment that writes what the rung's condition read does not change
// the power the rest of the rung sees: Logix evaluates EQU(n,0) once, the
// MOV writes n, the OTE still gets the rung-in.
func TestPowerReadOnceAcrossAnAssignment(t *testing.T) {
	src := `PROGRAM p
VAR_EXTERNAL n : DINT; Y : BOOL; END_VAR
LD
  RUNG r1 EQ(n, 0) { n := 1 } ( Y )
END_LD
END_PROGRAM`
	scan, h := runLD(t, src)
	scan(map[string]ir.Value{"n": ir.IntVal(0)})
	if h.vals["n"].I != 1 || !h.vals["Y"].B {
		t.Fatalf("n=0: want n=1 Y=TRUE (power read before the write), got n=%d Y=%v", h.vals["n"].I, h.vals["Y"].B)
	}
	scan(map[string]ir.Value{"n": ir.IntVal(5)})
	if h.vals["n"].I != 5 || h.vals["Y"].B {
		t.Fatalf("n=5: want n=5 Y=FALSE, got n=%d Y=%v", h.vals["n"].I, h.vals["Y"].B)
	}
}

// An index the power reads, written later in the rung: Arr[i] is read
// before i changes.
func TestPowerReadOnceAcrossAnIndexWrite(t *testing.T) {
	src := `PROGRAM p
VAR_EXTERNAL i : DINT; Y : BOOL; END_VAR
VAR Arr : ARRAY[0..3] OF BOOL; END_VAR
LD
  RUNG r0 { Arr[0] := TRUE }
  RUNG r1 Arr[i] { i := 2 } ( Y )
END_LD
END_PROGRAM`
	scan, h := runLD(t, src)
	scan(map[string]ir.Value{"i": ir.IntVal(0)})
	if h.vals["i"].I != 2 || !h.vals["Y"].B {
		t.Fatalf("want i=2 Y=TRUE (Arr[0] read before i:=2), got i=%d Y=%v", h.vals["i"].I, h.vals["Y"].B)
	}
}

// A leg's power-in is the branch's: an assignment in a leg is made only
// when the prefix ahead of the branch and the leg's own contacts pass.
func TestLegAssignmentSeesThePrefix(t *testing.T) {
	src := `PROGRAM p
VAR_EXTERNAL a : BOOL; b : BOOL; c : BOOL; n : DINT; x : BOOL; END_VAR
LD
  RUNG r1 a [ b { n := 1 } | c ] ( x )
END_LD
END_PROGRAM`
	scan, h := runLD(t, src)
	combos(3, func(v []bool) {
		scan(map[string]ir.Value{"a": b2v(v[0]), "b": b2v(v[1]), "c": b2v(v[2]), "n": ir.IntVal(0)})
		wantN := int64(0)
		if v[0] && v[1] {
			wantN = 1
		}
		wantX := v[0] && (v[1] || v[2])
		if h.vals["n"].I != wantN || h.vals["x"].B != wantX {
			t.Errorf("a=%v b=%v c=%v: want n=%d x=%v, got n=%d x=%v", v[0], v[1], v[2], wantN, wantX, h.vals["n"].I, h.vals["x"].B)
		}
	})
}

// Nested: a branch inside a leg inside a branch, with a contact in the
// outer leg ahead of the inner branch.
func TestNestedLegAssignmentSeesEveryPrefix(t *testing.T) {
	src := `PROGRAM p
VAR_EXTERNAL a : BOOL; b : BOOL; c : BOOL; d : BOOL; e : BOOL; n : DINT; x : BOOL; END_VAR
LD
  RUNG r1 a [ b [ c { n := 1 } | d ] | e ] ( x )
END_LD
END_PROGRAM`
	scan, h := runLD(t, src)
	combos(5, func(v []bool) {
		a, b, c, d, e := v[0], v[1], v[2], v[3], v[4]
		scan(map[string]ir.Value{"a": b2v(a), "b": b2v(b), "c": b2v(c), "d": b2v(d), "e": b2v(e), "n": ir.IntVal(0)})
		wantN := int64(0)
		if a && b && c {
			wantN = 1
		}
		wantX := a && ((b && (c || d)) || e)
		if h.vals["n"].I != wantN || h.vals["x"].B != wantX {
			t.Errorf("%v: want n=%d x=%v, got n=%d x=%v", v, wantN, wantX, h.vals["n"].I, h.vals["x"].B)
		}
	})
}

// A block in a nested leg gets the whole power-in on its power pin. A
// CTU with PV 1 counts on the scan its CU rises, so one scan of a fresh
// program shows what reached CU.
func TestNestedLegBlockSeesEveryPrefix(t *testing.T) {
	src := `PROGRAM p
VAR_EXTERNAL a : BOOL; b : BOOL; c : BOOL; d : BOOL; e : BOOL; q : BOOL; x : BOOL; END_VAR
VAR t1 : CTU; END_VAR
LD
  RUNG r1 a [ b [ c t1:CTU(PV := 1) | d ] | e ] ( x )
  RUNG r2 t1.Q ( q )
END_LD
END_PROGRAM`
	combos(5, func(v []bool) {
		scan, h := runLD(t, src)
		a, b, c, d, e := v[0], v[1], v[2], v[3], v[4]
		scan(map[string]ir.Value{"a": b2v(a), "b": b2v(b), "c": b2v(c), "d": b2v(d), "e": b2v(e)})
		wantQ := a && b && c
		// The leg's output ANDs with the prefix, as the Logix writer
		// writes it: a && (b && (Q || d) || e).
		wantX := a && ((b && (wantQ || d)) || e)
		if h.vals["q"].B != wantQ || h.vals["x"].B != wantX {
			t.Errorf("%v: want q=%v x=%v, got q=%v x=%v", v, wantQ, wantX, h.vals["q"].B, h.vals["x"].B)
		}
	})
}

// A leg that is only a block: its power pin is the prefix.
func TestLegOfOnlyABlockSeesThePrefix(t *testing.T) {
	src := `PROGRAM p
VAR_EXTERNAL a : BOOL; e : BOOL; q : BOOL; x : BOOL; END_VAR
VAR t1 : CTU; END_VAR
LD
  RUNG r1 a [ t1:CTU(PV := 1) | e ] ( x )
  RUNG r2 t1.Q ( q )
END_LD
END_PROGRAM`
	combos(2, func(v []bool) {
		scan, h := runLD(t, src)
		scan(map[string]ir.Value{"a": b2v(v[0]), "e": b2v(v[1])})
		wantQ := v[0]
		wantX := v[0] && (wantQ || v[1])
		if h.vals["q"].B != wantQ || h.vals["x"].B != wantX {
			t.Errorf("a=%v e=%v: want q=%v x=%v, got q=%v x=%v", v[0], v[1], wantQ, wantX, h.vals["q"].B, h.vals["x"].B)
		}
	})
}

// Both rules in one rung: the leg assignment is gated by the prefix, and
// the prefix it writes is read once, before the write.
func TestLegPowerInAndReadOnceTogether(t *testing.T) {
	src := `PROGRAM p
VAR_EXTERNAL b : BOOL; c : BOOL; n : DINT; x : BOOL; END_VAR
LD
  RUNG r1 EQ(n, 0) [ b { n := 1 } | c ] ( x )
END_LD
END_PROGRAM`
	scan, h := runLD(t, src)
	for _, n0 := range []int64{0, 5} {
		combos(2, func(v []bool) {
			scan(map[string]ir.Value{"b": b2v(v[0]), "c": b2v(v[1]), "n": ir.IntVal(n0)})
			wantN := n0
			if n0 == 0 && v[0] {
				wantN = 1
			}
			wantX := n0 == 0 && (v[0] || v[1])
			if h.vals["n"].I != wantN || h.vals["x"].B != wantX {
				t.Errorf("n=%d b=%v c=%v: want n=%d x=%v, got n=%d x=%v", n0, v[0], v[1], wantN, wantX, h.vals["n"].I, h.vals["x"].B)
			}
		})
	}
}

// A later leg writes what an earlier leg's output read: the OR still sees
// the earlier leg's value. And a leg writes the prefix: the rung's output
// still ANDs with the prefix as it was read.
func TestLaterLegWriteDoesNotReachEarlierPower(t *testing.T) {
	src := `PROGRAM p
VAR_EXTERNAL a : BOOL; b : BOOL; x : BOOL; y : BOOL; z : BOOL; g : BOOL; w : BOOL; END_VAR
LD
  RUNG r1 a [ x { y := TRUE } | { x := FALSE } b ] ( z )
  RUNG r2 g [ { g := FALSE } | b ] ( w )
END_LD
END_PROGRAM`
	scan, h := runLD(t, src)
	combos(3, func(v []bool) {
		a, b, x := v[0], v[1], v[2]
		scan(map[string]ir.Value{"a": b2v(a), "b": b2v(b), "x": b2v(x), "y": b2v(false), "g": b2v(a)})
		wantZ := a && (x || b)
		if h.vals["z"].B != wantZ {
			t.Errorf("a=%v b=%v x=%v: want z=%v, got %v", a, b, x, wantZ, h.vals["z"].B)
		}
		if h.vals["w"].B != a {
			t.Errorf("g=%v b=%v: want w=%v (g read before the leg wrote it), got %v", a, b, a, h.vals["w"].B)
		}
	})
}

// A user block that can write past its instance (a VAR_IN_OUT here) is a
// write of anything: the power passing through it is read before it runs.
func TestPowerReadOnceAcrossAnInOutBlock(t *testing.T) {
	src := `FUNCTION_BLOCK Bump
VAR_INPUT  En : BOOL; END_VAR
VAR_IN_OUT v : DINT; END_VAR
LD
  RUNG b1 En { v := v + 1 }
END_LD
END_FUNCTION_BLOCK

PROGRAM p
VAR_EXTERNAL n : DINT; Out : BOOL; END_VAR
VAR z1 : Bump; END_VAR
LD
  RUNG r1 EQ(n, 0) z1:Bump(v := n) ( Out )
END_LD
END_PROGRAM`
	scan, h := runLD(t, src)
	scan(map[string]ir.Value{"n": ir.IntVal(0)})
	if h.vals["n"].I != 1 || !h.vals["Out"].B {
		t.Fatalf("want n=1 Out=TRUE, got n=%d Out=%v", h.vals["n"].I, h.vals["Out"].B)
	}
}

// What does not change: a write that is the rung's last read of its power
// stays inlined, a block that writes only its own instance stores nothing,
// and the multi-coil __power form is as it was.
func TestPowerStaysInlineWhenNothingRereadsIt(t *testing.T) {
	for _, c := range []struct{ rung, want string }{
		{"EQ(n, 60) { n := 0 }", "n := SEL(EQ(n, 60), n, 0)"},
		{"a [ b | c ] ( x )", "x := AND(a, OR(b, c))"},
		{"/x ( x ) ( y )", "r1__power := NOT x"},
		{"a t1:TON(PT := T#1S) ( x )", "t1 : TON(IN := a, PT := T#1S)"},
	} {
		src := fmt.Sprintf(`PROGRAM p
VAR_EXTERNAL n : DINT; a : BOOL; b : BOOL; c : BOOL; x : BOOL; y : BOOL; END_VAR
VAR t1 : TON; END_VAR
LD
  RUNG r1 %s
END_LD
END_PROGRAM`, c.rung)
		out, err := Transpile(src)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out, c.want) || strings.Contains(out, "__p1") {
			t.Errorf("%s: want %q and no stored power:\n%s", c.rung, c.want, out)
		}
	}
}

// A block whose every BOOL input is bound has nowhere for power to land:
// in a leg behind a prefix that is power too, so it is refused there as
// on a conditioned rung (it would run ungated).
func TestLegBlockWithNoPowerPinBehindAPrefixIsRefused(t *testing.T) {
	lib := `FUNCTION_BLOCK Latch
VAR_INPUT Set : BOOL; Clear : BOOL; END_VAR
VAR_OUTPUT Q : BOOL; END_VAR
Q := (Q OR Set) AND NOT Clear;
END_FUNCTION_BLOCK`
	src := `PROGRAM p
VAR_EXTERNAL a : BOOL; b : BOOL; S : BOOL; C : BOOL; x : BOOL; END_VAR
VAR l1 : Latch; END_VAR
LD
  RUNG r1 a [ l1:Latch(Set := S, Clear := C) | b ] ( x )
END_LD
END_PROGRAM`
	if _, err := Transpile(src, lib); err == nil || !strings.Contains(err.Error(), "no free BOOL input") {
		t.Fatalf("want the no-free-input refusal, got %v", err)
	}
}

// After a block in a leg, power is the block's output ANDed with the
// branch's power-in (the Logix writer's XIC(c1.DN) on the leg): a counter
// that stays done does not carry the leg on when the prefix drops.
func TestLegAfterABlockStillSeesThePrefix(t *testing.T) {
	src := `PROGRAM p
VAR_EXTERNAL a : BOOL; e : BOOL; n : DINT; x : BOOL; END_VAR
VAR c1 : CTU; END_VAR
LD
  RUNG r1 a [ c1:CTU(PV := 1) { n := 1 } | e ] ( x )
END_LD
END_PROGRAM`
	scan, h := runLD(t, src)
	scan(map[string]ir.Value{"a": b2v(true), "e": b2v(false), "n": ir.IntVal(0)})
	if h.vals["n"].I != 1 || !h.vals["x"].B {
		t.Fatalf("a: want n=1 x=TRUE, got n=%d x=%v", h.vals["n"].I, h.vals["x"].B)
	}
	scan(map[string]ir.Value{"a": b2v(false), "n": ir.IntVal(0)})
	if h.vals["n"].I != 0 || h.vals["x"].B {
		t.Fatalf("a dropped, counter still done: want n=0 x=FALSE, got n=%d x=%v", h.vals["n"].I, h.vals["x"].B)
	}
}

// Two assignments in one element read the power in turn: the second still
// sees the power from before the first wrote.
func TestPowerReadOnceAcrossAssignmentsInOneBox(t *testing.T) {
	src := `PROGRAM p
VAR_EXTERNAL n : DINT; m : DINT; END_VAR
LD
  RUNG r1 EQ(n, 0) { n := 1; m := 2 }
END_LD
END_PROGRAM`
	scan, h := runLD(t, src)
	scan(map[string]ir.Value{"n": ir.IntVal(0), "m": ir.IntVal(0)})
	if h.vals["n"].I != 1 || h.vals["m"].I != 2 {
		t.Fatalf("want n=1 m=2, got n=%d m=%d", h.vals["n"].I, h.vals["m"].I)
	}
}

// A user block that writes a global its call does not name (VAR_EXTERNAL)
// is a write of anything too.
func TestPowerReadOnceAcrossABlockWritingAGlobal(t *testing.T) {
	src := `FUNCTION_BLOCK BumpG
VAR_INPUT  En : BOOL; END_VAR
VAR_EXTERNAL n : DINT; END_VAR
LD
  RUNG b1 En { n := n + 1 }
END_LD
END_FUNCTION_BLOCK

PROGRAM p
VAR_EXTERNAL n : DINT; Out : BOOL; END_VAR
VAR z1 : BumpG; END_VAR
LD
  RUNG r1 EQ(n, 0) z1:BumpG() ( Out )
END_LD
END_PROGRAM`
	scan, h := runLD(t, src)
	scan(map[string]ir.Value{"n": ir.IntVal(0)})
	if h.vals["n"].I != 1 || !h.vals["Out"].B {
		t.Fatalf("want n=1 Out=TRUE, got n=%d Out=%v", h.vals["n"].I, h.vals["Out"].B)
	}
}

// A user's tag may have a double underscore in its name: it is a tag like
// any other, read once and stored across its own write.
func TestPowerReadOnceForATagWithADoubleUnderscore(t *testing.T) {
	src := `PROGRAM p
VAR_EXTERNAL X__Y : BOOL; Z : BOOL; END_VAR
LD
  RUNG r1 X__Y { X__Y := FALSE } ( Z )
END_LD
END_PROGRAM`
	scan, h := runLD(t, src)
	scan(map[string]ir.Value{"X__Y": b2v(true)})
	if h.vals["X__Y"].B || !h.vals["Z"].B {
		t.Fatalf("want X__Y=FALSE Z=TRUE, got X__Y=%v Z=%v", h.vals["X__Y"].B, h.vals["Z"].B)
	}
}

// runLDLib is runLD with an ST library (user FUNCTIONs) composed in.
func runLDLib(t *testing.T, src, lib string) (scan func(in map[string]ir.Value), h *ldHost) {
	t.Helper()
	prog := compileST(t, lib+"\n"+toST(t, src, lib))
	frame := ir.NewFrame(prog)
	h = &ldHost{vals: map[string]ir.Value{}}
	return func(in map[string]ir.Value) {
		t.Helper()
		for k, v := range in {
			h.vals[k] = v
		}
		if err := ir.Run(prog, frame, h); err != nil {
			t.Fatalf("run: %v", err)
		}
	}, h
}

// A rung runs in the order it is written: a power stored from a block's
// output ahead of the block's call reads the output from before the call
// (the FBD hop keeps the order, lang/fbd sourceOrder).
func TestStoredPowerReadsABlockBeforeItsCall(t *testing.T) {
	src := `PROGRAM p
VAR_EXTERNAL c : BOOL; y : BOOL; q : BOOL; END_VAR
VAR c1 : CTU; END_VAR
LD
  RUNG r1 /c1.Q [ c1:CTU(PV := 1) | c ] ( y )
  RUNG r2 c1.Q ( q )
END_LD
END_PROGRAM`
	scan, h := runLD(t, src)
	wantY, wantQ := []bool{true, false, false}, []bool{true, true, true}
	for k := range 3 {
		scan(map[string]ir.Value{"c": b2v(false)})
		if h.vals["y"].B != wantY[k] || h.vals["q"].B != wantQ[k] {
			t.Fatalf("scan %d: want y=%v q=%v, got y=%v q=%v", k+1, wantY[k], wantQ[k], h.vals["y"].B, h.vals["q"].B)
		}
	}
}

// The same with the read in a leg ahead of the block's leg, and after the
// block in its own leg.
func TestLegReadsABlockBeforeAndAfterItsCall(t *testing.T) {
	src := `PROGRAM p
VAR_EXTERNAL a : BOOL; y : BOOL; END_VAR
VAR c1 : CTU; END_VAR
LD
  RUNG r1 a [ /c1.Q | c1:CTU(PV := 1) /c1.Q ] ( y )
END_LD
END_PROGRAM`
	scan, h := runLD(t, src)
	scan(map[string]ir.Value{"a": b2v(true)})
	if !h.vals["y"].B {
		t.Fatal("scan 1: the first leg reads c1.Q before the count: want y=TRUE")
	}
	scan(map[string]ir.Value{"a": b2v(true)})
	if h.vals["y"].B {
		t.Fatal("scan 2: c1 is done in both legs: want y=FALSE")
	}
}

// An assignment in a leg ahead of the block's leg reads the block's output
// from before its call.
func TestLegAssignmentReadsABlockBeforeItsCall(t *testing.T) {
	src := `PROGRAM p
VAR_EXTERNAL a : BOOL; n : DINT; y : BOOL; END_VAR
VAR c1 : CTU; END_VAR
LD
  RUNG r1 a [ c1.Q { n := 1 } | c1:CTU(PV := 1) ] ( y )
END_LD
END_PROGRAM`
	scan, h := runLD(t, src)
	scan(map[string]ir.Value{"a": b2v(true), "n": ir.IntVal(0)})
	if h.vals["n"].I != 0 || !h.vals["y"].B {
		t.Fatalf("scan 1: want n=0 (c1.Q FALSE before the count) y=TRUE, got n=%d y=%v", h.vals["n"].I, h.vals["y"].B)
	}
	scan(map[string]ir.Value{"a": b2v(true), "n": ir.IntVal(0)})
	if h.vals["n"].I != 1 {
		t.Fatalf("scan 2: want n=1, got %d", h.vals["n"].I)
	}
}

const bumpLib = `FUNCTION Bump : BOOL
VAR_EXTERNAL g : DINT; END_VAR
g := g + 1;
Bump := TRUE;
END_FUNCTION

FUNCTION BumpT : TIME
VAR_EXTERNAL g : DINT; END_VAR
g := g + 1;
BumpT := T#1S;
END_FUNCTION`

// A user FUNCTION in a contact may write anything: the prefix it could
// change is read before it.
func TestUserFunctionContactIsAWrite(t *testing.T) {
	src := `PROGRAM p
VAR_EXTERNAL g : DINT; c : BOOL; n : DINT; y : BOOL; END_VAR
LD
  RUNG r1 EQ(g, 0) [ Bump() { n := 1 } | c ] ( y )
END_LD
END_PROGRAM`
	scan, h := runLDLib(t, src, bumpLib)
	scan(map[string]ir.Value{"g": ir.IntVal(0), "c": b2v(false), "n": ir.IntVal(0)})
	if h.vals["g"].I != 1 || h.vals["n"].I != 1 || !h.vals["y"].B {
		t.Fatalf("want g=1 n=1 y=TRUE, got g=%d n=%d y=%v", h.vals["g"].I, h.vals["n"].I, h.vals["y"].B)
	}
}

// A user FUNCTION in a standard block's arguments is a write too.
func TestUserFunctionInABlockArgumentIsAWrite(t *testing.T) {
	src := `PROGRAM p
VAR_EXTERNAL g : DINT; c : BOOL; y : BOOL; END_VAR
VAR t1 : TON; END_VAR
LD
  RUNG r1 EQ(g, 0) [ t1:TON(PT := BumpT()) | /c ] ( y )
END_LD
END_PROGRAM`
	scan, h := runLDLib(t, src, bumpLib)
	scan(map[string]ir.Value{"g": ir.IntVal(0), "c": b2v(false)})
	if h.vals["g"].I != 1 || !h.vals["y"].B {
		t.Fatalf("want g=1 y=TRUE, got g=%d y=%v", h.vals["g"].I, h.vals["y"].B)
	}
}

// A user FUNCTION feeding several coils runs once.
func TestUserFunctionBeforeSeveralCoilsRunsOnce(t *testing.T) {
	src := `PROGRAM p
VAR_EXTERNAL g : DINT; y : BOOL; c : BOOL; END_VAR
LD
  RUNG r1 EQ(g, 0) Bump() ( y ) ( c )
END_LD
END_PROGRAM`
	scan, h := runLDLib(t, src, bumpLib)
	scan(map[string]ir.Value{"g": ir.IntVal(0)})
	if h.vals["g"].I != 1 || !h.vals["y"].B || !h.vals["c"].B {
		t.Fatalf("want g=1 y=TRUE c=TRUE, got g=%d y=%v c=%v", h.vals["g"].I, h.vals["y"].B, h.vals["c"].B)
	}
}

// A standard block's output binding (CV => n) is a write of n.
func TestBlockOutputBindingIsAWrite(t *testing.T) {
	src := `PROGRAM p
VAR_EXTERNAL n : DINT; b : BOOL; y : BOOL; END_VAR
VAR c1 : CTU; END_VAR
LD
  RUNG r1 EQ(n, 0) [ c1:CTU(PV := 5, CV => n) | /b ] ( y )
END_LD
END_PROGRAM`
	scan, h := runLD(t, src)
	scan(map[string]ir.Value{"n": ir.IntVal(0), "b": b2v(false)})
	if h.vals["n"].I != 1 || !h.vals["y"].B {
		t.Fatalf("want n=1 y=TRUE (EQ(n, 0) read before the count wrote n), got n=%d y=%v", h.vals["n"].I, h.vals["y"].B)
	}
}

// A write to an element is a write of its array: the element read ahead
// of it is stored.
func TestElementWriteIsAWriteOfItsArray(t *testing.T) {
	src := `PROGRAM p
VAR_EXTERNAL y : BOOL; END_VAR
VAR Arr : ARRAY[0..3] OF BOOL; END_VAR
LD
  RUNG r0 { Arr[0] := TRUE }
  RUNG r1 Arr[0] { Arr[0] := FALSE } ( y )
END_LD
END_PROGRAM`
	scan, h := runLD(t, src)
	scan(nil)
	if !h.vals["y"].B {
		t.Fatal("want y=TRUE (Arr[0] read before the write)")
	}
}

// A user block holding a block that writes a global, or calling a user
// FUNCTION, may write anything.
func TestUserBlockReachingAGlobalThroughAnotherIsAWrite(t *testing.T) {
	for name, body := range map[string]string{
		"nested block": `VAR i1 : Inner; END_VAR
LD
  RUNG o1 En i1:Inner()
END_LD`,
		"function call": `LD
  RUNG o1 Bump() ( Spare )
END_LD`,
	} {
		src := `FUNCTION_BLOCK Inner
VAR_INPUT En : BOOL; END_VAR
VAR_EXTERNAL g : DINT; END_VAR
LD
  RUNG i1 En { g := g + 1 }
END_LD
END_FUNCTION_BLOCK

FUNCTION_BLOCK Outer
VAR_INPUT En : BOOL; END_VAR
VAR Spare : BOOL; END_VAR
` + body + `
END_FUNCTION_BLOCK

PROGRAM p
VAR_EXTERNAL g : DINT; y : BOOL; END_VAR
VAR o1 : Outer; END_VAR
LD
  RUNG r1 EQ(g, 0) o1:Outer() ( y )
END_LD
END_PROGRAM`
		scan, h := runLDLib(t, src, bumpLib)
		scan(map[string]ir.Value{"g": ir.IntVal(0)})
		if h.vals["g"].I != 1 || !h.vals["y"].B {
			t.Errorf("%s: want g=1 y=TRUE, got g=%d y=%v", name, h.vals["g"].I, h.vals["y"].B)
		}
	}
}

// A name of the user's that a rung's power BOOL would take is refused, by
// cause.
func TestGeneratedPowerNameCollisionIsNamed(t *testing.T) {
	src := `PROGRAM p
VAR_EXTERNAL n : DINT; y : BOOL; END_VAR
VAR r1__p1 : BOOL; END_VAR
LD
  RUNG r1 EQ(n, 0) { n := 1 } ( y )
END_LD
END_PROGRAM`
	if _, err := Transpile(src); err == nil || !strings.Contains(err.Error(), "r1__p1 is the name of the BOOL this rung stores its power in") {
		t.Fatalf("want the collision named, got %v", err)
	}
}
