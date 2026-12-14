package ld

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/ir"
)

// A coil ahead of other elements, or in a branch leg, writes the power
// that reached it and passes that same power on (IEC 61131-3; decision
// #80). These run the lowered program over every input combination and
// compare it with the scan worked out by hand, element by element, the
// way Logix and an IEC scan evaluate a rung: left to right, legs top to
// bottom, each element once.

func bools(h *ldHost, names ...string) []bool {
	out := make([]bool, len(names))
	for i, n := range names {
		out[i] = h.vals[n].B
	}
	return out
}

func eqBools(a, b []bool) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// midrungTable runs src over every combination of the inputs (and of the
// outputs' values before the scan, which a latch or a coil read back
// depends on) and checks outs against want.
func midrungTable(t *testing.T, src string, ins, outs []string, want func(in, before []bool) []bool) {
	t.Helper()
	scan, h := runLD(t, src)
	n := len(ins) + len(outs)
	combos(n, func(v []bool) {
		set := map[string]ir.Value{}
		for i, name := range ins {
			set[name] = b2v(v[i])
		}
		for i, name := range outs {
			set[name] = b2v(v[len(ins)+i])
		}
		scan(set)
		in, before := v[:len(ins)], v[len(ins):]
		if got, w := bools(h, outs...), want(in, before); !eqBools(got, w) {
			t.Fatalf("%v=%v, %v before=%v: got %v, want %v", ins, in, outs, before, got, w)
		}
	})
}

func midrungSrc(vars, rung string) string {
	return "PROGRAM p\nVAR_EXTERNAL " + vars + " END_VAR\nLD\n  RUNG r " + rung + "\nEND_LD\nEND_PROGRAM"
}

func TestMidRungCoilInSeriesPassesPowerOn(t *testing.T) {
	src := midrungSrc("A : BOOL; B : BOOL; X : BOOL; Y : BOOL;", "A ( X ) B ( Y )")
	midrungTable(t, src, []string{"A", "B"}, []string{"X", "Y"}, func(in, _ []bool) []bool {
		a, b := in[0], in[1]
		return []bool{a, a && b}
	})
}

// The coil's own tag read later on the same rung reads the value the coil
// just wrote: Logix XIC(A)OTE(X)XIC(X)OTE(Y).
func TestMidRungCoilsOwnTagReadLaterSeesTheWrite(t *testing.T) {
	src := midrungSrc("A : BOOL; X : BOOL; Y : BOOL;", "A ( X ) X ( Y )")
	midrungTable(t, src, []string{"A"}, []string{"X", "Y"}, func(in, _ []bool) []bool {
		x := in[0]
		return []bool{x, in[0] && x}
	})
}

// What a coil passes on is the power that reached it, never the power
// re-read after its write: XIO(X)OTE(X)XIO(X)OTE(Y). The power /X had
// before X changed reaches the second /X, which reads the new X.
func TestMidRungCoilPassesStoredPowerNotReread(t *testing.T) {
	src := midrungSrc("X : BOOL; Y : BOOL; Z : BOOL;", "/X ( X ) /X ( Y ) ( Z )")
	midrungTable(t, src, nil, []string{"X", "Y", "Z"}, func(_, before []bool) []bool {
		p := !before[0] // the rung-in at the first coil
		x := p
		y := p && !x
		return []bool{x, y, y}
	})
	// The same with nothing after the coil but more coils: the trailing
	// coils get the power that reached the first.
	src = midrungSrc("X : BOOL; Y : BOOL; Z : BOOL;", "/X ( X ) Z ( Y )")
	midrungTable(t, src, nil, []string{"X", "Y", "Z"}, func(_, before []bool) []bool {
		p := !before[0]
		return []bool{p, p && before[2], before[2]}
	})
}

func TestMidRungCoilWrittenTwiceInOneRung(t *testing.T) {
	src := midrungSrc("A : BOOL; B : BOOL; X : BOOL; Y : BOOL;", "A ( X ) B ( X ) X ( Y )")
	midrungTable(t, src, []string{"A", "B"}, []string{"X", "Y"}, func(in, _ []bool) []bool {
		a, b := in[0], in[1]
		x := a     // first OTE
		x = a && b // second OTE
		y := a && b && x
		return []bool{x, y}
	})
}

// OTL / OTU mid-rung: ( S X ) then ( R X ) on the same tag, and a later
// contact on it.
func TestMidRungSetAndResetCoils(t *testing.T) {
	src := midrungSrc("A : BOOL; B : BOOL; X : BOOL; Y : BOOL;", "A ( S X ) B ( R X ) /X ( Y )")
	midrungTable(t, src, []string{"A", "B"}, []string{"X", "Y"}, func(in, before []bool) []bool {
		a, b := in[0], in[1]
		x := before[0]
		if a {
			x = true // OTL
		}
		if a && b {
			x = false // OTU
		}
		y := a && b && !x
		return []bool{x, y}
	})
}

// Coils in branch legs: each writes the power at its point in the leg,
// and the leg passes it on. A leg holding only a coil conducts.
func TestCoilsInBranchLegs(t *testing.T) {
	src := midrungSrc("A : BOOL; B : BOOL; C : BOOL; D : BOOL; X : BOOL; Y : BOOL; Z : BOOL;",
		"A [ B ( X ) | C ( Y ) ] D ( Z )")
	midrungTable(t, src, []string{"A", "B", "C", "D"}, []string{"X", "Y", "Z"}, func(in, _ []bool) []bool {
		a, b, c, d := in[0], in[1], in[2], in[3]
		return []bool{a && b, a && c, a && (b || c) && d}
	})
	src = midrungSrc("A : BOOL; C : BOOL; D : BOOL; X : BOOL; Z : BOOL;", "A [ ( X ) | C ] D ( Z )")
	midrungTable(t, src, []string{"A", "C", "D"}, []string{"X", "Z"}, func(in, _ []bool) []bool {
		a, d := in[0], in[2]
		return []bool{a, a && d}
	})
}

// An output branch: the rung ends in a branch whose legs end in coils.
// That is the shape Logix writes as [XIC(B)OTE(X) ,XIC(C)OTE(Y) ].
func TestRungEndingInAnOutputBranch(t *testing.T) {
	src := midrungSrc("A : BOOL; B : BOOL; C : BOOL; X : BOOL; Y : BOOL;", "A [ B ( X ) | C ( Y ) ]")
	midrungTable(t, src, []string{"A", "B", "C"}, []string{"X", "Y"}, func(in, _ []bool) []bool {
		a, b, c := in[0], in[1], in[2]
		return []bool{a && b, a && c}
	})
	src = midrungSrc("A : BOOL; X : BOOL; Y : BOOL;", "A [ ( X ) | ( Y ) ]")
	midrungTable(t, src, []string{"A"}, []string{"X", "Y"}, func(in, _ []bool) []bool {
		return []bool{in[0], in[0]}
	})
}

// A later leg reads what an earlier leg's coil wrote, and an earlier
// leg's power was read before a later leg's coil wrote it: legs run top
// to bottom.
func TestLegCoilsRunTopToBottom(t *testing.T) {
	src := midrungSrc("A : BOOL; X : BOOL; Y : BOOL;", "[ A ( X ) | X ] ( Y )")
	midrungTable(t, src, []string{"A"}, []string{"X", "Y"}, func(in, _ []bool) []bool {
		a := in[0]
		x := a
		return []bool{x, a || x}
	})
	src = midrungSrc("A : BOOL; X : BOOL; Y : BOOL;", "[ X | A ( X ) ] ( Y )")
	midrungTable(t, src, []string{"A"}, []string{"X", "Y"}, func(in, before []bool) []bool {
		a := in[0]
		leg1 := before[0] // read before the second leg writes X
		x := a
		return []bool{x, leg1 || a}
	})
}

// Coils at every depth of nested branches.
func TestCoilsInNestedLegs(t *testing.T) {
	src := midrungSrc("A : BOOL; B : BOOL; C : BOOL; E : BOOL; X : BOOL; Y : BOOL; W : BOOL; Z : BOOL;",
		"A [ B [ C ( X ) | ( Y ) ] ( W ) | E ] ( Z )")
	midrungTable(t, src, []string{"A", "B", "C", "E"}, []string{"X", "Y", "W", "Z"}, func(in, _ []bool) []bool {
		a, b, c, e := in[0], in[1], in[2], in[3]
		x := a && b && c
		y := a && b
		inner := c || true // the coil-only leg conducts
		w := a && b && inner
		leg1 := b && inner
		z := a && (leg1 || e)
		return []bool{x, y, w, z}
	})
}

// A coil deep in a leg that writes a tag an enclosing prefix and an
// earlier leg read: both were read before the write.
func TestNestedLegCoilWritesWhatEnclosingPowerRead(t *testing.T) {
	src := midrungSrc("A : BOOL; X : BOOL; Y : BOOL; Z : BOOL;", "X [ A | [ A | /A ( X ) ] ( Y ) ] ( Z )")
	midrungTable(t, src, []string{"A"}, []string{"X", "Y", "Z"}, func(in, before []bool) []bool {
		a, x0 := in[0], before[0]
		// prefix X (old); leg1 A; leg2: inner branch [ A | /A ( X ) ] then ( Y )
		x := x0
		if x0 { // the coil's power-in: prefix, then /A
			x = !a
		} else {
			x = false
		}
		inner := a || !a
		y := x0 && inner
		z := x0 && (a || inner)
		return []bool{x, y, z}
	})
}

// Edge coils mid-rung: the one-shot's input is the power that reached the
// coil, and what follows sees that power, not the pulse.
func TestMidRungEdgeCoils(t *testing.T) {
	src := midrungSrc("A : BOOL; B : BOOL; X : BOOL; Y : BOOL; Z : BOOL; F : BOOL;",
		"A ( P X ) ( N F ) B ( Y ) ( Z )")
	scan, h := runLD(t, src)
	steps := []struct {
		a, b       bool
		x, f, y, z bool
	}{
		{false, true, false, false, false, false},
		{true, true, true, false, true, true},  // A rises: X pulses, Y follows power-in
		{true, true, false, false, true, true}, // held: no pulse, Y still on
		{true, false, false, false, false, false},
		{false, false, false, true, false, false}, // A falls: F pulses
		{false, false, false, false, false, false},
	}
	for i, s := range steps {
		scan(map[string]ir.Value{"A": b2v(s.a), "B": b2v(s.b)})
		got := bools(h, "X", "F", "Y", "Z")
		if w := []bool{s.x, s.f, s.y, s.z}; !eqBools(got, w) {
			t.Fatalf("step %d (A=%v B=%v): X F Y Z = %v, want %v", i, s.a, s.b, got, w)
		}
	}
}

// A rising-edge coil and a rising-edge contact on the same tag share the
// rt_<rung>_<tag> name scheme: the graph names the contact's one-shot the
// instance the compiler made for it, so a live overlay reads its .Q.
func TestEdgeNamesAfterAMidRungEdgeCoil(t *testing.T) {
	src := midrungSrc("A : BOOL; X : BOOL; Y : BOOL;", "A ( P X ) +X ( Y )")
	m, err := Graph(src)
	if err != nil {
		t.Fatal(err)
	}
	var trig string
	for _, e := range m.Rungs[0].Elements {
		if e.Kind == "edge" {
			trig = e.Trig
		}
	}
	out, err := Transpile(src)
	if err != nil {
		t.Fatal(err)
	}
	if trig == "" || !strings.Contains(out, trig+" : R_TRIG(CLK := X)") {
		t.Fatalf("the edge contact's Trig %q is not the instance the compiler gave +X:\n%s", trig, out)
	}
	// And it runs: X pulses on A's rise, then +X sees X rise in the same
	// scan.
	scan, h := runLD(t, src)
	scan(map[string]ir.Value{"A": b2v(false)})
	scan(map[string]ir.Value{"A": b2v(true)})
	if !h.vals["X"].B || !h.vals["Y"].B {
		t.Fatalf("A rises: want X and Y TRUE, got X=%v Y=%v", h.vals["X"].B, h.vals["Y"].B)
	}
	scan(map[string]ir.Value{"A": b2v(true)})
	if h.vals["X"].B || h.vals["Y"].B {
		t.Fatalf("A held: want X and Y FALSE, got X=%v Y=%v", h.vals["X"].B, h.vals["Y"].B)
	}
}

// A mid-rung coil ahead of a function block: the block's power-in is the
// coil's, and power continues from the block's output.
func TestMidRungCoilAheadOfABlock(t *testing.T) {
	src := midrungSrc("A : BOOL; X : BOOL; Y : BOOL;", "A ( X ) c1:CTU(PV := 2) ( Y )")
	scan, h := runLD(t, src)
	for i, s := range []struct{ a, x, y bool }{
		{true, true, false}, {false, false, false}, {true, true, true},
	} {
		scan(map[string]ir.Value{"A": b2v(s.a)})
		if h.vals["X"].B != s.x || h.vals["Y"].B != s.y {
			t.Fatalf("step %d A=%v: X=%v Y=%v, want %v %v", i, s.a, h.vals["X"].B, h.vals["Y"].B, s.x, s.y)
		}
	}
}

func TestMidRungCoilRefusals(t *testing.T) {
	for _, c := range []struct{ rung, want string }{
		{"A ( RETURN ) B ( Y )", "( RETURN ) must be the rung's last element"},
		{"A [ ( RETURN ) | B ] ( Y )", "( RETURN ) must be the rung's last element"},
		{"A ( X ) B", "drive nothing"},
	} {
		_, err := Transpile(midrungSrc("A : BOOL; B : BOOL; X : BOOL; Y : BOOL;", c.rung))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want an error containing %q, got %v", c.rung, c.want, err)
		}
	}
}

// An edit elsewhere on a rung that holds a coil mid-rung and in a leg
// leaves the coils where they are, and a copied rung pastes with them.
func TestEditKeepsMidRungCoils(t *testing.T) {
	src := midrungSrc("A : BOOL; B : BOOL; C : BOOL; D : BOOL; X : BOOL; Y : BOOL; Z : BOOL;",
		"A ( X ) B [ C ( S Y ) | D ] ( Z )")
	out := applyStep(t, src, EditOp{Type: "setRef", Rung: "r", Path: []int{0}, Ref: "D"})
	if !strings.Contains(out, "D ( X ) B [ C ( S Y ) | D ] ( Z )") {
		t.Fatalf("retag of the first contact:\n%s", out)
	}
	m, err := Graph(src)
	if err != nil {
		t.Fatal(err)
	}
	r := m.Rungs[0]
	out = applyStep(t, src, EditOp{Type: "pasteRung", Name: "r", After: "r", Body: &RungBody{Elements: r.Elements, Coils: r.Coils}})
	if strings.Count(out, "( X ) B [ C ( S Y ) | D ] ( Z )") != 2 {
		t.Fatalf("pasted rung:\n%s", out)
	}
}

// Dragging a coil from the series into the coil zone lands it at the drop:
// toIndex counts coil-zone slots, not the series the coil came from, so
// removing the coil from its series must not shift it. With S and R on one
// tag, the slot decides which coil wins.
func TestMoveSeriesCoilIntoCoilZone(t *testing.T) {
	vars := "A : BOOL; B : BOOL; C : BOOL; X : BOOL; Y : BOOL; Z : BOOL;"
	cases := []struct {
		rung string
		path []int
		to   int
		want string
	}{
		{"( X ) A ( Y ) ( Z )", []int{0}, 0, "RUNG r A ( X ) ( Y ) ( Z )"},
		{"( X ) A ( Y ) ( Z )", []int{0}, 1, "RUNG r A ( Y ) ( X ) ( Z )"},
		{"( X ) A ( Y ) ( Z )", []int{0}, 2, "RUNG r A ( Y ) ( Z ) ( X )"},
		{"( S X ) A ( R X )", []int{0}, 1, "RUNG r A ( R X ) ( S X )"},
		{"A ( X ) B ( Y )", []int{1}, 1, "RUNG r A B ( Y ) ( X )"},
		{"A [ B ( X ) | C ] ( Y )", []int{1, 0, 1}, 1, "RUNG r A [ B | C ] ( Y ) ( X )"},
	}
	for _, c := range cases {
		out := applyStep(t, midrungSrc(vars, c.rung), EditOp{Type: "move", Rung: "r", Path: c.path, ToCoil: true, ToIndex: c.to})
		if !strings.Contains(out, c.want+"\n") {
			t.Errorf("%s: move %v to coil slot %d:\n%s\nwant %q", c.rung, c.path, c.to, out, c.want)
		}
	}
}
