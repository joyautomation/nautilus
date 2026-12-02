package io

import (
	"slices"
	"testing"
)

// Memory stands in for a refusing source: SetRefused moves the revision
// and sets the list, sorted; nothing refused is revision 0 and nil.
func TestMemoryRefusal(t *testing.T) {
	m := NewMemory()
	if m.RefusedRevision() != 0 || m.RefusedMembers() != nil {
		t.Fatalf("fresh: %d %v", m.RefusedRevision(), m.RefusedMembers())
	}
	m.SetRefused("Pump.Span", "Arr[2].X")
	if r := m.RefusedRevision(); r == 0 {
		t.Error("SetRefused did not move the revision")
	}
	if got := m.RefusedMembers(); !slices.Equal(got, []string{"Arr[2].X", "Pump.Span"}) {
		t.Errorf("members = %v", got)
	}
	got := m.RefusedMembers()
	got[0] = "changed"
	if m.RefusedMembers()[0] != "Arr[2].X" {
		t.Error("RefusedMembers handed out its own slice")
	}
	r := m.RefusedRevision()
	m.SetRefused()
	if m.RefusedRevision() == r || m.RefusedMembers() != nil {
		t.Error("clearing the list must move the revision and empty it")
	}
}

// A project with several drivers sees each child's refusals: Multi sums
// the revisions (so any child's move moves it) and merges the lists.
func TestMultiForwardsRefusals(t *testing.T) {
	a, b := NewMemory(), NewMemory()
	m, err := NewMulti(NamedDriver{"a", ownedMemory{a, []string{"Pump"}}}, NamedDriver{"b", ownedMemory{b, []string{"Tank"}}})
	if err != nil {
		t.Fatal(err)
	}
	if m.RefusedRevision() != 0 || m.RefusedMembers() != nil {
		t.Fatalf("nothing refused: %d %v", m.RefusedRevision(), m.RefusedMembers())
	}
	b.SetRefused("Tank.Lvl")
	r := m.RefusedRevision()
	if r == 0 {
		t.Error("a child's refusal did not move the Multi's revision")
	}
	a.SetRefused("Pump.Span")
	if m.RefusedRevision() == r {
		t.Error("the other child's refusal did not move it again")
	}
	if got := m.RefusedMembers(); !slices.Equal(got, []string{"Pump.Span", "Tank.Lvl"}) {
		t.Errorf("merged = %v", got)
	}
}

// ownedMemory is a Memory that declares its tags, as a Multi child must;
// the refusal methods are Memory's own, promoted.
type ownedMemory struct {
	*Memory
	in []string
}

func (o ownedMemory) InputNames() []string  { return o.in }
func (o ownedMemory) OutputNames() []string { return nil }

// A Replace swaps a child, and with it the child's refusal list: the
// revision moves even when the new child's own revision equals the old
// one's (a sum of the children's would not have moved: Fable re-check of
// #1637, N2, reproduced with exactly this).
func TestMultiRevisionMovesOnReplace(t *testing.T) {
	a, b := NewMemory(), NewMemory()
	a.SetRefused("Pump.Span")
	m, err := NewMulti(NamedDriver{"a", ownedMemory{a, []string{"Pump"}}})
	if err != nil {
		t.Fatal(err)
	}
	r1 := m.RefusedRevision()
	b.SetRefused("Pump.Other") // b's revision equals a's: 1
	if a.RefusedRevision() != b.RefusedRevision() {
		t.Fatal("the test needs equal child revisions")
	}
	if _, err := m.Replace("a", startedMemory{ownedMemory{b, []string{"Pump"}}}); err != nil {
		t.Fatal(err)
	}
	if r2 := m.RefusedRevision(); r2 == r1 {
		t.Errorf("revision stayed %d across a Replace that changed the list", r2)
	}
	if got := m.RefusedMembers(); !slices.Equal(got, []string{"Pump.Other"}) {
		t.Errorf("members after Replace = %v", got)
	}
	if again := m.RefusedRevision(); again != m.RefusedRevision() {
		t.Error("the revision moved with nothing changing")
	}
}

// startedMemory reports itself started, as Replace requires.
type startedMemory struct{ ownedMemory }

func (startedMemory) Started() bool { return true }
