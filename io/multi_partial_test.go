package io

import (
	"errors"
	"strings"
	"testing"
)

var errSocket = errors.New("socket ate it")

type failingWith struct{ failing }

func (f failingWith) WriteOutputs(Values) error { return errSocket }

// A push one child fails is a PartialWriteError: the keys of the children
// that took their share are Taken, the failing child's are not, and the
// error still names the child and wraps its cause (#1497). A push every
// child takes is no error at all.
func TestMultiPartialWrite(t *testing.T) {
	a := named{Memory: NewMemory(), outs: []string{"Acmd"}}
	m, err := NewMulti(NamedDriver{Name: "a", Driver: a}, NamedDriver{Name: "b", Driver: failingWith{failing{}}})
	if err != nil {
		t.Fatal(err)
	}
	err = m.WriteOutputs(Values{"Acmd": int64(1), "Bcmd": int64(2)})
	var p *PartialWriteError
	if !errors.As(err, &p) {
		t.Fatalf("WriteOutputs = %v (%T), want a *PartialWriteError", err, err)
	}
	if !p.Taken("Acmd") || p.Taken("Bcmd") {
		t.Errorf("Taken(Acmd) = %v, Taken(Bcmd) = %v; want true, false", p.Taken("Acmd"), p.Taken("Bcmd"))
	}
	if !errors.Is(err, errSocket) || !strings.Contains(err.Error(), `driver "b"`) {
		t.Errorf("the error lost its child or cause: %v", err)
	}
	if v, _ := a.Memory.ReadInputs(); v["Acmd"] != int64(1) {
		t.Errorf("the healthy child did not take its share: %v", v)
	}
	if err := m.WriteOutputs(Values{"Acmd": int64(3)}); err != nil {
		t.Errorf("a push every child takes: %v", err)
	}
}

// failingOut is a child that owns the given outputs and fails every write.
type failingOut struct {
	failing
	outs []string
}

func (f failingOut) WriteOutputs(Values) error { return errSocket }
func (f failingOut) OutputNames() []string     { return f.outs }

// Two children failing: neither's keys are taken, both healthy ones' are.
// A key no child claims, and every key of the zero value, is not taken
// either: a composite that cannot tell fails safe.
func TestMultiPartialWriteTwoFail(t *testing.T) {
	a := named{Memory: NewMemory(), outs: []string{"Acmd"}}
	d := named{Memory: NewMemory(), outs: []string{"Dcmd"}}
	m, err := NewMulti(
		NamedDriver{Name: "a", Driver: a},
		NamedDriver{Name: "d", Driver: d},
		NamedDriver{Name: "b", Driver: failingOut{outs: []string{"Bcmd"}}},
		NamedDriver{Name: "c", Driver: failingOut{outs: []string{"Ccmd"}}},
	)
	if err != nil {
		t.Fatal(err)
	}
	err = m.WriteOutputs(Values{"Acmd": int64(1), "Dcmd": int64(5), "Bcmd": int64(2), "Ccmd": int64(3), "Nobody": int64(4)})
	var p *PartialWriteError
	if !errors.As(err, &p) {
		t.Fatalf("WriteOutputs = %v (%T), want a *PartialWriteError", err, err)
	}
	for k, want := range map[string]bool{"Acmd": true, "Dcmd": true, "Bcmd": false, "Ccmd": false, "Nobody": false} {
		if got := p.Taken(k); got != want {
			t.Errorf("Taken(%s) = %v, want %v", k, got, want)
		}
	}
	if !strings.Contains(err.Error(), `driver "b"`) || !strings.Contains(err.Error(), `driver "c"`) {
		t.Errorf("the error does not name both failing children: %v", err)
	}
	var zero PartialWriteError
	if zero.Taken("Acmd") || zero.Error() == "" {
		t.Errorf("the zero value: Taken = %v, Error = %q; want false and a message", zero.Taken("Acmd"), zero.Error())
	}
}

// recordOut records every WriteOutputs a child is handed.
type recordOut struct {
	named
	calls *[]Values
}

func (r recordOut) WriteOutputs(v Values) error {
	*r.calls = append(*r.calls, v)
	return nil
}

// A child whose share of the push went empty is called once with an empty
// map, so it sees its outputs go (#1458 slice 12); then not again until it
// has a share. An empty call's error is no lost write.
func TestMultiEmptyShareCalledOnce(t *testing.T) {
	var calls []Values
	a := recordOut{named: named{Memory: NewMemory(), outs: []string{"Acmd"}}, calls: &calls}
	b := named{Memory: NewMemory(), outs: []string{"Bcmd"}}
	f := failingOut{outs: []string{"Fcmd"}}
	m, err := NewMulti(NamedDriver{Name: "a", Driver: a}, NamedDriver{Name: "b", Driver: b}, NamedDriver{Name: "f", Driver: f})
	if err != nil {
		t.Fatal(err)
	}
	_ = m.WriteOutputs(Values{"Acmd": int64(1), "Bcmd": int64(1), "Fcmd": int64(1)})
	if err := m.WriteOutputs(Values{"Bcmd": int64(2)}); err != nil {
		t.Errorf("the failing child's empty share failed the push: %v", err)
	}
	_ = m.WriteOutputs(Values{"Bcmd": int64(3)})
	if len(calls) != 2 || len(calls[1]) != 0 || calls[1] == nil {
		t.Errorf("child a was handed %v, want its share then one empty map", calls)
	}
}
