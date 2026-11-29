package io

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

// switchable is a child that reads, or fails while down.
type switchable struct {
	named
	down *bool
}

func (s switchable) ReadInputsInto(dst Values) error {
	if *s.down {
		return errors.New("bus down")
	}
	return s.named.ReadInputsInto(dst)
}

// tagged names its companions itself (OnlineTagger).
type tagged struct {
	failing
	online []string
}

func (t tagged) OnlineTags() []string  { return t.online }
func (t tagged) OutputNames() []string { return nil }

// #1502: a read one child fails delivers the others. The result is a
// PartialReadError naming the child and wrapping its cause; Held is the
// failed child's inputs, Offline its companions (named by the __Online
// suffix); dst holds the healthy child's values and NONE of the failed
// child's, not even the ones an earlier read left in the reused map.
func TestMultiPartialRead(t *testing.T) {
	a := named{Memory: NewMemory(), ins: []string{"A", "A__Online"}}
	_ = a.WriteOutputs(Values{"A": 1.0, "A__Online": true})
	down := false
	bm := NewMemory()
	_ = bm.WriteOutputs(Values{"B": 2.0, "B__Online": true})
	b := switchable{named: named{Memory: bm, ins: []string{"B", "B__Online"}}, down: &down}
	m, err := NewMulti(NamedDriver{"good", a}, NamedDriver{"dark-bus", b})
	if err != nil {
		t.Fatal(err)
	}
	dst := Values{}
	if err := m.ReadInputsInto(dst); err != nil {
		t.Fatal(err)
	}
	if dst["B"] != 2.0 {
		t.Fatalf("first read dst = %v", dst)
	}

	down = true
	err = m.ReadInputsInto(dst)
	var pe *PartialReadError
	if !errors.As(err, &pe) {
		t.Fatalf("read err = %v (%T), want a *PartialReadError", err, err)
	}
	if !strings.Contains(err.Error(), "dark-bus") || !strings.Contains(err.Error(), "bus down") {
		t.Errorf("err = %v, want it to name the child and its cause", err)
	}
	if got, want := pe.Held(), []string{"B", "B__Online"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Held = %v, want %v", got, want)
	}
	if got, want := pe.Offline(), []string{"B__Online"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Offline = %v, want %v", got, want)
	}
	if want := (Values{"A": 1.0, "A__Online": true}); !reflect.DeepEqual(dst, want) {
		t.Errorf("dst = %v, want only the healthy child's %v (the reused map's B keys gone)", dst, want)
	}

	// The plain read returns what was delivered beside the error.
	vals, err := m.ReadInputs()
	if !errors.As(err, &pe) || vals["A"] != 1.0 || len(vals) != 2 {
		t.Errorf("ReadInputs = %v, %v; want the healthy values and the PartialReadError", vals, err)
	}
	// Held and Offline are the caller's own.
	pe.Held()[0] = "X"
	if pe.Held()[0] != "B" {
		t.Error("Held handed out its own slice")
	}
}

// Every child down is still a partial read (each companion listed), and a
// child that names its companions (OnlineTagger) is taken at its word.
func TestMultiPartialReadEveryChildAndOnlineTagger(t *testing.T) {
	m, err := NewMulti(
		NamedDriver{"one", failing{ins: []string{"X", "X__Online"}}},
		NamedDriver{"two", tagged{failing: failing{ins: []string{"Y", "SiteUp"}}, online: []string{"SiteUp"}}},
	)
	if err != nil {
		t.Fatal(err)
	}
	err = m.ReadInputsInto(Values{})
	var pe *PartialReadError
	if !errors.As(err, &pe) {
		t.Fatalf("err = %v, want a *PartialReadError with every child down", err)
	}
	if got, want := pe.Offline(), []string{"SiteUp", "X__Online"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Offline = %v, want %v", got, want)
	}
	if got, want := m.OnlineTags(), []string{"SiteUp", "X__Online"}; !reflect.DeepEqual(got, want) {
		t.Errorf("OnlineTags = %v, want %v", got, want)
	}
}

// A set inside a set: the inner set's healthy children are delivered, and
// its held and offline lists reach the outer error.
func TestMultiPartialReadNested(t *testing.T) {
	good := named{Memory: NewMemory(), ins: []string{"G"}}
	_ = good.WriteOutputs(Values{"G": 7.0})
	inner, err := NewMulti(NamedDriver{"good", good}, NamedDriver{"bad", failing{ins: []string{"B", "B__Online"}}})
	if err != nil {
		t.Fatal(err)
	}
	other := named{Memory: NewMemory(), ins: []string{"O"}}
	_ = other.WriteOutputs(Values{"O": 1.0})
	outer, err := NewMulti(NamedDriver{"inner", inner}, NamedDriver{"other", other})
	if err != nil {
		t.Fatal(err)
	}
	dst := Values{}
	err = outer.ReadInputsInto(dst)
	var pe *PartialReadError
	if !errors.As(err, &pe) {
		t.Fatalf("err = %v, want a *PartialReadError", err)
	}
	if want := (Values{"G": 7.0, "O": 1.0}); !reflect.DeepEqual(dst, want) {
		t.Errorf("dst = %v, want %v (the inner set's healthy child too)", dst, want)
	}
	if got, want := pe.Held(), []string{"B", "B__Online"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Held = %v, want %v", got, want)
	}
	if got, want := pe.Offline(), []string{"B__Online"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Offline = %v, want %v", got, want)
	}
}

// A key cannot be both a healthy child's and a failed child's: the set
// refuses two children claiming one input, at composition and at a live
// replace, so a failed child's held keys never take a healthy child's value
// out of the delivery.
func TestMultiPartialReadKeysAreDisjoint(t *testing.T) {
	a := named{Memory: NewMemory(), ins: []string{"K"}}
	if _, err := NewMulti(NamedDriver{"a", a}, NamedDriver{"b", failing{ins: []string{"K"}}}); err == nil {
		t.Fatal("two children claiming input K were composed")
	}
	m, err := NewMulti(NamedDriver{"a", a}, NamedDriver{"b", failing{ins: []string{"L"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Replace("b", startedFailing{failing{ins: []string{"K"}}}); err == nil {
		t.Fatal("a replacement claiming the other child's K was swapped in")
	}
}

type startedFailing struct{ failing }

func (startedFailing) Started() bool { return true }
