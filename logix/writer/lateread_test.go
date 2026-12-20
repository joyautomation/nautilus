package writer

import (
	"fmt"
	"strings"
	"testing"
)

// lateRung writes a program whose first rung is rung (a second, r2, when
// next is set) and gives its diagnostics; aliases are the manifest's.
func lateRung(t *testing.T, rung, next string, aliases map[string]string) []Diag {
	t.Helper()
	vars := "q : Tally; q2 : Tally; p : Plain; g : Gate; t : TOF; t2 : TON; k : CTU; k2 : CTU; t3 : TONR;"
	src := "PROGRAM P\nVAR_EXTERNAL A, B, F, Y : BOOL; C, D, R, i, Wd : DINT; Arr : ARRAY [0..3] OF DINT; CA, SA : DINT; S, S2 : St; Sa : ARRAY [0..3] OF St; END_VAR\n" +
		"VAR " + vars + " END_VAR\nLD\n  RUNG r\n    " + rung + "\n"
	if next != "" {
		src += "  RUNG r2\n    " + next + "\n"
	}
	src += "END_LD\nEND_PROGRAM\n"
	opts := Options{Controller: "T", Libs: []string{heldLib, "TYPE St : STRUCT a : DINT; b : DINT; END_STRUCT; END_TYPE\n"}, Aliases: aliases, ExportDate: "(pinned)"}
	_, whole, err := Write(src, opts)
	if err != nil {
		t.Fatal(err)
	}
	_, online, err := WriteRungs(src, opts)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(whole) != fmt.Sprint(online) {
		t.Errorf("%s: a whole write says %v, an online edit %v", rung, whole, online)
	}
	return whole
}

// A copy of a block's output runs on a rung after the block's rung, so
// whatever runs after the call on that rung and names the copy's target,
// by any road, would see the value before the call on the controller and
// the new one in nautilus: the rung is refused by name, in a whole write
// and in an online edit alike, with the way out. So is a rung the writer
// sets ahead of the rung (a preset, a reset, an edge's one-shot) that reads
// what the rung writes, or copies, ahead of its element.
func TestRungOrderRefused(t *testing.T) {
	const q = "q:Tally(Req => R, "
	for _, c := range []struct{ name, rung, want string }{
		{"a compare", "A " + q + "N => C) GT(C, 1) ( Y )", "q copies its N to C on a rung after this one, and GT(C,1), later on this rung, names C"},
		{"a contact on a BOOL copy", "A " + q + "Pass => B) B ( Y )", "and XIC(B), later on this rung, names B"},
		{"a box", "A " + q + "N => C) { D := C }", "and MOVE(C,D), later on this rung"},
		{"a box that writes it again", "A " + q + "N => C) { C := 0 }", "and MOVE(0,C), later on this rung"},
		{"a second call's input", "A " + q + "N => C) q2:Tally(Req => R, Limit := C)", "and Tally(q2,C,R), later on this rung"},
		{"past a coil", "A " + q + "N => C) ( Y ) GT(C, 1) ( F )", "and GT(C,1), later on this rung"},
		{"a branch after the call", "A " + q + "N => C, Pass => B) [ B | GT(C, 1) ] ( Y )", "later on this rung"},
		{"an element of the target's array at an index a tag gives", "A " + q + "N => Arr[1]) GT(Arr[i], 1) ( Y )", "and GT(Arr[i],1), later on this rung, names Arr[1]"},
		{"the structure the target sits in", "A " + q + "N => S.a) { S2 := S }", "later on this rung, names S.a"},
		{"the element the target sits in", "A " + q + "N => Sa[1].a) { S2 := Sa[1] }", "later on this rung, names Sa[1].a"},
		{"the word a copied bit sits in", "A " + q + "Pass => Wd.0) GT(Wd, 1) ( Y )", "and GT(Wd,1), later on this rung, names Wd.0"},
		{"the member an alias stands for", "A " + q + "N => SA) GT(S.a, 1) ( Y )", "and GT(S.a,1), later on this rung, names SA (an alias of S.a)"},
		{"the copied member stored into", "A " + q + "N => C) { q.N := 0 } ( Y )", "q copies its N to C on a rung after this one, and MOVE(0,q.N), later on this rung, writes q.N: the controller copies that write to C, nautilus the call's value; write q.N on a rung after this one"},
		{"the copied member a second call's output", "A " + q + "N => C) q2:Tally(Req => q.N) ( Y )", "and Tally(q2,q2.Limit,q.N), later on this rung, writes q.N"},
		{"a late read with a copy of the instance behind it", "A " + q + "N => C) GT(C, 1) { q2 := q } ( Y )", "and GT(C,1), later on this rung, names C"},
		{"a late read with a coil on the instance behind it", "A k:CTU(PV := 3, CV => C) GT(C, 1) ( R k ) ( Y )", "k copies its CV to C on a rung after this one, and GT(C,1), later on this rung, names C"},
		{"a late write with a copy of the instance behind it", "A " + q + "N => C) { C := 0 } { q2 := q } ( Y )", "and MOVE(0,C), later on this rung, names C"},
		{"a preset copied ahead with a copy of the instance behind it", "A " + q + "N => D) k:CTU(PV := D) { q2 := q } ( Y )", "the rung MOVE(D,k.PRE) runs ahead of this one and reads D, which q copies from its N earlier on this rung"},
		{"the copied member stored into with a copy of the instance behind it", "A " + q + "N => C) { q.N := 0 } { q2 := q } ( Y )", "and MOVE(0,q.N), later on this rung, writes q.N"},
		{"the whole instance stored into, a held copy", "A " + q + "Pass => B) { q := q2 } ( Y )", "and COP(q2,q,1), later on this rung, writes q.Pass"},
		{"a preset copied ahead with a copy of its counter in front", "A { k2 := k } " + q + "N => D) k:CTU(PV := D) ( Y )", "the rung MOVE(D,k.PRE) runs ahead of this one and reads D, which q copies from its N earlier on this rung"},
		{"an index with a leading zero", "A " + q + "N => Arr[1]) GT(Arr[01], 1) ( Y )", "and GT(Arr[01],1), later on this rung, names Arr[1]"},
		{"a bit number with a leading zero", "A " + q + "Pass => Wd.0) Wd.00 ( Y )", "and XIC(Wd.00), later on this rung, names Wd.0"},
		{"a counter's count stored into", "A k:CTU(PV := 1, CV => C) { k.CV := 0 } ( Y )", "and MOVE(0,k.ACC), later on this rung, writes k.ACC"},
		{"an array the target indexes", "A " + q + "N => i) GT(Arr[i], 1) ( Y )", "and GT(Arr[i],1), later on this rung, names i"},
		{"an alias of the target", "A " + q + "N => C) GT(CA, 1) ( Y )", "and GT(CA,1), later on this rung, names C"},
		{"the alias copied, the tag read", "A " + q + "N => CA) GT(C, 1) ( Y )", "and GT(C,1), later on this rung, names CA (an alias of C)"},
		{"a timer's elapsed time", "A t2:TON(PT := T#5s, ET => C) GT(C, 1000) ( Y )", "t2 copies its ET to C"},
		{"a timer's done bit", "A t2:TON(PT := T#5s, Q => B) B ( Y )", "t2 copies its Q to B"},
		{"a counter's count on its continuation", "A k:CTU(PV := 3, CV => C) GT(C, 1) ( Y )", "k copies its CV to C"},
		{"an off-delay's time on its continuation", "A t:TOF(PT := T#5s, ET => C) GT(C, 1) ( Y )", "t copies its ET to C"},
		{"a call with a power output", "A p:Plain(N => C) GT(C, 1) ( Y )", "p copies its N to C"},
		{"an enable helper reads the target", "A " + q + "Pass => B) B g:Gate() ( Y )", "q copies its Pass to B"},
		{"a preset written ahead", "A { D := 5 } k:CTU(PV := D) ( Y )", "the rung MOVE(D,k.PRE) runs ahead of this one and reads D, which MOVE(5,D) writes earlier on this rung"},
		{"a preset copied ahead", "A " + q + "N => D) k:CTU(PV := D) ( Y )", "the rung MOVE(D,k.PRE) runs ahead of this one and reads D, which q copies from its N earlier on this rung"},
		{"a reset copied ahead", "A " + q + "Pass => B) t3:TONR(PT := T#1s, Reset := B) ( Y )", "the rung XIC(B)RES(t3) runs ahead of this one and reads B, which q copies from its Pass"},
		{"an edge copied ahead", "A " + q + "Pass => B) +B ( Y )", "runs ahead of this one and reads B, which q copies from its Pass"},
		{"an edge carried into an enable helper", "A " + q + "Pass => B) +B g:Gate() ( Y )", "runs ahead of this one and reads B, which q copies from its Pass"},
		{"a reset carried into an enable helper", "A " + q + "Pass => B) t3:TONR(PT := T#1s, Reset := B) g:Gate() ( Y )", "the rung XIC(B)RES(t3) runs ahead of this one and reads B, which q copies from its Pass"},
		{"the block's member read ahead of the write", "k.Q { D := 5 } k:CTU(PV := D) ( Y )", "the rung MOVE(D,k.PRE) runs ahead of this one and reads D, which MOVE(5,D) writes earlier on this rung"},
		{"a required output written ahead of a preset", "A q:Tally(Req => D, Limit := 2) k:CTU(PV := D) ( Y )", "the rung MOVE(D,k.PRE) runs ahead of this one and reads D, which Tally(q,2,D) writes earlier on this rung"},
		{"a counter reset by its own done bit", "A k:CTU(PV := 3, R := k.Q)", "k's reset runs on the rung XIC(k.DN)RES(k), after this one, and reads k.DN, which CTU(k,?,?) writes at or after the call: the controller resets on k.DN as that write leaves it, nautilus on k.DN as it was at the call; read it into a BOOL on a rung before this one and bind the reset to that BOOL"},
		{"a counter reset by its own done bit and another bit", "A k:CTU(PV := 3, R := AND(k.Q, F)) ( Y )", "k's reset runs on the rung XIC(k.DN)XIC(F)RES(k), after this one, and reads k.DN, which CTU(k,?,?) writes at or after the call"},
		{"a counter reset by a counter called after it", "A k:CTU(PV := 3, R := k2.Q) k2:CTU(PV := 2) ( Y )", "and reads k2.DN, which CTU(k2,?,?) writes at or after the call"},
		{"a counter reset by a coil behind it", "A k:CTU(PV := 3, R := F) ( F )", "and reads F, which OTE(F) writes at or after the call"},
		{"a preset read ahead of its block", "GT(k.PV, 2) k:CTU(PV := D) ( Y )", "the rung MOVE(D,k.PRE) runs ahead of this one and writes k.PRE, which GT(k.PRE,2) reads earlier on this rung than k: the controller reads k.PRE as that rung leaves it, nautilus as it was before the call; make that read on a rung before this one, into a tag this rung reads"},
		{"a resettable timer's done bit read ahead of it", "/t3.Q t3:TONR(PT := T#1s, Reset := B) ( Y )", "the rung XIC(B)RES(t3) runs ahead of this one and writes t3, which XIO(t3.DN) reads earlier on this rung than t3"},
		{"a resettable timer's time read ahead of it", "GT(t3.ET, T#500ms) t3:TONR(PT := T#1s, Reset := B) ( Y )", "the rung XIC(B)RES(t3) runs ahead of this one and writes t3, which CMP(t3.ACC > 500) reads"},
	} {
		got := fmt.Sprint(lateRung(t, c.rung, "", map[string]string{"CA": "C", "SA": "S.a"}))
		if !strings.Contains(got, c.want) || !strings.Contains(got, "[logix/rung-order]") {
			t.Errorf("%s: want %q, got %s", c.name, c.want, got)
		}
	}
	got := fmt.Sprint(lateRung(t, "A "+q+"N => C) GT(C, 1) ( Y )", "", nil))
	if !strings.Contains(got, "the controller runs it with C as it was before the call, nautilus with the call's new value; read q.N there, or C on a rung after this one") {
		t.Errorf("want the way out, got %s", got)
	}
	got = fmt.Sprint(lateRung(t, "A k:CTU(PV := 3, R := B)", "", map[string]string{"B": "k.DN"}))
	if !strings.Contains(got, "and reads B (an alias of k.DN), which CTU(k,?,?) writes at or after the call") {
		t.Errorf("want a reset by an alias of its own done bit refused, got %s", got)
	}
	got = fmt.Sprint(lateRung(t, "A "+q+"N => C) { C := 0 }", "", nil))
	if !strings.Contains(got, "nautilus with the call's new value; write C on a rung after this one") {
		t.Errorf("want the way out of a write, got %s", got)
	}
}

// Ahead of the call both see the target before the copy; the block's own
// member is the call's value on both; a later rung runs after the copy on
// both, reading or writing; the call's own inputs and its own reset are read
// at the call in nautilus, before the copy, as on the controller; a preset
// read ahead, or written after its block, runs in the same order on both;
// another member, bit or literal element than the target is other storage,
// and the reset of a block called ahead of the call reads at that call.
func TestRungOrderPasses(t *testing.T) {
	const q = "q:Tally(Req => R, "
	for _, c := range []struct{ name, rung, next string }{
		{"read ahead of the call", "A GT(C, 1) " + q + "N => C) ( Y )", ""},
		{"the block's own member", "A " + q + "N => C) GT(q.N, 1) ( Y )", ""},
		{"read on the next rung", "A " + q + "N => C) ( Y )", "GT(C, 1) ( F )"},
		{"written again on the next rung", "A " + q + "N => C) ( Y )", "A { C := 0 }"},
		{"the call's own input", "A " + q + "Limit := C, N => C) ( Y )", ""},
		{"the counter's own reset", "+A k:CTU(R := AND(B, F), PV := 3, Q => F)", ""},
		{"two calls copy to one tag", "A " + q + "N => C) q2:Tally(Req => R, N => C) ( Y )", ""},
		{"another element of another tag", "A " + q + "N => C) GT(D, 1) ( Y )", ""},
		{"a preset read ahead of its block", "GT(D, 0) k:CTU(PV := D) ( Y )", ""},
		{"a preset written after its block", "A k:CTU(PV := D) { D := 5 }", ""},
		{"an element the preset's source indexes, written ahead", "A { Arr[D] := 5 } k:CTU(PV := D) ( Y )", ""},
		{"an input of a call ahead of a preset", "A " + q + "Limit := D) k:CTU(PV := D) ( Y )", ""},
		{"a preset copied after its block", "A k:CTU(PV := D) " + q + "N => D) ( Y )", ""},
		{"another member of the structure", "A " + q + "N => S.a) GT(S.b, 1) ( Y )", ""},
		{"another bit of the word", "A " + q + "Pass => Wd.0) Wd.1 ( Y )", ""},
		{"another literal element", "A " + q + "N => Arr[1]) GT(Arr[2], 1) ( Y )", ""},
		{"another member than the one an alias stands for", "A " + q + "N => SA) GT(S.b, 1) ( Y )", ""},
		{"the reset of a block called ahead", "A k:CTU(PV := 3, R := B) " + q + "Pass => B) ( Y )", ""},
		{"the reset of a block called after the call", "A " + q + "Pass => B) k:CTU(PV := 3, R := B) ( Y )", ""},
		{"the resets of blocks called ahead and after", "A k:CTU(PV := 3, R := B) " + q + "Pass => B) k2:CTU(PV := 3, R := B) ( Y )", ""},
		{"another member of the instance stored into", "A " + q + "N => C) { q.Limit := 0 } ( Y )", ""},
		{"a counter reset by the done bit of one called ahead", "A k:CTU(PV := 3) k2:CTU(PV := 2, R := k.Q) ( Y )", ""},
		{"a counter reset by one called ahead that resets too", "A k:CTU(PV := 3, R := F) k2:CTU(PV := 2, R := k.Q) ( Y )", ""},
		{"a counter reset by the bit it copies its done bit to", "+A k:CTU(R := F, PV := 3, Q => F)", ""},
		{"a preset read behind its block", "A k:CTU(PV := D) GT(k.PV, 2) ( Y )", ""},
		{"another member read ahead of a preset", "GT(k.CV, 2) k:CTU(PV := D, R := B) ( Y )", ""},
		{"the free-running pulse", "A t3:TONR(PT := T#1s, Reset := t3.Q) ( Y )", ""},
	} {
		if d := lateRung(t, c.rung, c.next, map[string]string{"CA": "C", "SA": "S.a"}); len(d) > 0 {
			t.Errorf("%s: %v", c.name, d)
		}
	}
}
