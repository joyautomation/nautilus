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

// recordForget records the outputs it is told to forget.
type recordForget struct {
	named
	forgot *[]string
}

func (r recordForget) ForgetOutput(name string) { *r.forgot = append(*r.forgot, name) }

// ForgetOutput reaches the child that owns the output, and no other.
func TestMultiForgetOutputRoutes(t *testing.T) {
	var fa, fb []string
	a := recordForget{named: named{Memory: NewMemory(), outs: []string{"Acmd"}}, forgot: &fa}
	b := recordForget{named: named{Memory: NewMemory(), outs: []string{"Bcmd"}}, forgot: &fb}
	m, err := NewMulti(NamedDriver{Name: "a", Driver: a}, NamedDriver{Name: "b", Driver: b})
	if err != nil {
		t.Fatal(err)
	}
	m.ForgetOutput("Bcmd")
	m.ForgetOutput("Nobody")
	if len(fa) != 0 || len(fb) != 1 || fb[0] != "Bcmd" {
		t.Errorf("forgot a=%v b=%v, want only b's Bcmd", fa, fb)
	}
}

// partialOut is a child that owns the given outputs and takes only those in
// took, as a master whose port refused a value does (#1497).
type partialOut struct {
	failing
	outs []string
	took map[string]bool
}

func (f partialOut) WriteOutputs(v Values) error {
	taken := map[string]bool{}
	for k := range v {
		if f.took[k] {
			taken[k] = true
		}
	}
	return NewPartialWriteError(errSocket, taken)
}
func (f partialOut) OutputNames() []string { return f.outs }

// A child that is itself partial took what it says it took: those keys are
// taken, its refused ones are not, and a sibling's plain failure still
// takes nothing (#1497).
func TestMultiChildPartialWrite(t *testing.T) {
	a := named{Memory: NewMemory(), outs: []string{"Acmd"}}
	m, err := NewMulti(
		NamedDriver{Name: "a", Driver: a},
		NamedDriver{Name: "p", Driver: partialOut{outs: []string{"Ptook", "Prefused"}, took: map[string]bool{"Ptook": true, "Bcmd": true}}},
		NamedDriver{Name: "b", Driver: failingOut{outs: []string{"Bcmd"}}},
	)
	if err != nil {
		t.Fatal(err)
	}
	err = m.WriteOutputs(Values{"Acmd": int64(1), "Ptook": int64(2), "Prefused": int64(3), "Bcmd": int64(4)})
	var p *PartialWriteError
	if !errors.As(err, &p) {
		t.Fatalf("WriteOutputs = %v (%T), want a *PartialWriteError", err, err)
	}
	for k, want := range map[string]bool{"Acmd": true, "Ptook": true, "Prefused": false, "Bcmd": false} {
		if got := p.Taken(k); got != want {
			t.Errorf("Taken(%s) = %v, want %v", k, got, want)
		}
	}
	if !strings.Contains(err.Error(), `driver "p"`) || !strings.Contains(err.Error(), `driver "b"`) {
		t.Errorf("the error does not name both failing children: %v", err)
	}
}

// exceptOut is a child that owns the given outputs and refuses only those
// in refused, in the "all but these" shape a master's ports use (#1497).
type exceptOut struct {
	failing
	outs    []string
	refused []string
}

func (f exceptOut) WriteOutputs(Values) error {
	return NewPartialWriteErrorExcept(errSocket, f.refused...)
}
func (f exceptOut) OutputNames() []string { return f.outs }

// The "all but these" shape: every key but the refused is taken, alone and
// as a child of a Multi, where it answers only for its own share (a
// sibling's key its Taken would call taken stays the sibling's to say).
func TestPartialWriteExcept(t *testing.T) {
	e := NewPartialWriteErrorExcept(errSocket, "Prefused")
	if !e.Taken("Ptook") || e.Taken("Prefused") || !errors.Is(e, errSocket) {
		t.Errorf("Taken(Ptook) = %v, Taken(Prefused) = %v, cause %v", e.Taken("Ptook"), e.Taken("Prefused"), errors.Unwrap(e))
	}
	if none := NewPartialWriteErrorExcept(errSocket); !none.Taken("Any") {
		t.Error("refusing nothing took nothing; want every key taken")
	}
	a := named{Memory: NewMemory(), outs: []string{"Acmd"}}
	m, err := NewMulti(
		NamedDriver{Name: "a", Driver: a},
		NamedDriver{Name: "p", Driver: exceptOut{outs: []string{"Ptook", "Prefused"}, refused: []string{"Prefused"}}},
		NamedDriver{Name: "b", Driver: failingOut{outs: []string{"Bcmd"}}},
	)
	if err != nil {
		t.Fatal(err)
	}
	err = m.WriteOutputs(Values{"Acmd": int64(1), "Ptook": int64(2), "Prefused": int64(3), "Bcmd": int64(4), "Nobody": int64(5)})
	var p *PartialWriteError
	if !errors.As(err, &p) {
		t.Fatalf("WriteOutputs = %v (%T), want a *PartialWriteError", err, err)
	}
	for k, want := range map[string]bool{"Acmd": true, "Ptook": true, "Prefused": false, "Bcmd": false, "Nobody": false} {
		if got := p.Taken(k); got != want {
			t.Errorf("Taken(%s) = %v, want %v", k, got, want)
		}
	}
}
