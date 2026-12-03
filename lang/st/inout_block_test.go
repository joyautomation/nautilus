package st

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/ir"
)

// inoutBlockLib is a block passed by reference (Analog), and a block that
// takes one as its VAR_IN_OUT (Monitor): it calls it, writes one of its
// members and reads another.
const inoutBlockLib = `FUNCTION_BLOCK Analog
VAR_INPUT Raw : REAL; END_VAR
VAR_OUTPUT Value : REAL; END_VAR
VAR Scale : REAL := 2.0; calls : DINT; END_VAR
Value := Raw * Scale;
calls := calls + 1;
END_FUNCTION_BLOCK
FUNCTION_BLOCK Monitor
VAR_IN_OUT AI : Analog; END_VAR
VAR_INPUT Gain : REAL := 1.0; END_VAR
VAR_OUTPUT Seen : REAL; END_VAR
AI.Scale := Gain;
AI(Raw := 5.0);
Seen := AI.Value;
END_FUNCTION_BLOCK
`

type inoutHost struct {
	g   map[string]ir.Value
	now int64
}

func (h *inoutHost) ReadGlobal(n string) (ir.Value, error)  { return h.g[n], nil }
func (h *inoutHost) WriteGlobal(n string, v ir.Value) error { h.g[n] = v; return nil }
func (h *inoutHost) NowMs() int64                           { return h.now }

func runInOut(t *testing.T, src string, scans int) (*ir.Program, *ir.Frame) {
	t.Helper()
	p, err := lowerSrc(inoutBlockLib + src)
	if err != nil {
		t.Fatal(err)
	}
	f := ir.NewFrame(p)
	h := &inoutHost{g: map[string]ir.Value{}}
	for range scans {
		if err := ir.Run(p, f, h); err != nil {
			t.Fatal(err)
		}
	}
	return p, f
}

func fbMember(t *testing.T, p *ir.Program, f *ir.Frame, path ...string) ir.Value {
	t.Helper()
	var v ir.Value
	for i, s := range p.Slots {
		if s.Name == path[0] {
			v = f.Slots[i]
		}
	}
	for _, m := range path[1:] {
		if v.Kind == ir.TypeArray {
			var n int
			for _, c := range m {
				n = n*10 + int(c-'0')
			}
			v = v.Arr[n]
			continue
		}
		j, ok := v.FB.Def.SlotOf(m)
		if !ok {
			t.Fatalf("no member %s in %v", m, path)
		}
		v = v.FB.Slots[j]
	}
	return v
}

// A function-block instance passed to a VAR_IN_OUT is the caller's own
// instance for the call (IEC 61131-3 ed.3; a Logix AOI InOut of an AOI
// type): the callee's call steps it, its member write lands in it, and its
// read sees it. The callee's pin keeps nothing of it after the call.
func TestInOutBlockIsTheCallersInstance(t *testing.T) {
	p, f := runInOut(t, `PROGRAM Main
VAR a : Analog; m : Monitor; out : REAL; END_VAR
m(AI := a, Gain := 3.0);
out := m.Seen;
END_PROGRAM`, 3)
	if n := fbMember(t, p, f, "a", "calls").I; n != 3 {
		t.Errorf("a.calls %d after 3 scans, want 3: the callee's call steps the caller's instance", n)
	}
	if s := fbMember(t, p, f, "a", "Scale").F; s != 3 {
		t.Errorf("a.Scale %v, want the 3.0 the callee wrote through the pin", s)
	}
	if o := fbMember(t, p, f, "out").F; o != 15 {
		t.Errorf("out %v, want 15 (5.0 * 3.0, read back through the pin)", o)
	}
	if n, s := fbMember(t, p, f, "m", "AI", "calls").I, fbMember(t, p, f, "m", "AI", "Scale").F; n != 0 || s != 2 {
		t.Errorf("the pin's placeholder holds calls %d, Scale %v after the call; want its own 0 and 2.0: nothing of the caller's stays", n, s)
	}
}

// Passed on: a block hands its in-out pin to another block's, and that
// one's call still reaches the first caller's instance. An array element
// is an instance too. Two pins given one instance alias it.
func TestInOutBlockPassedOnArraysAndAliases(t *testing.T) {
	p, f := runInOut(t, `FUNCTION_BLOCK Relay
VAR_IN_OUT X : Analog; END_VAR
VAR inner : Monitor; END_VAR
inner(AI := X, Gain := 4.0);
END_FUNCTION_BLOCK
FUNCTION_BLOCK Pair
VAR_IN_OUT L : Analog; R : Analog; END_VAR
L(Raw := 1.0);
R(Raw := 1.0);
END_FUNCTION_BLOCK
PROGRAM Main
VAR arr : ARRAY[0..2] OF Analog; r : Relay; pr : Pair; one : Analog; END_VAR
r(X := arr[1]);
pr(L := one, R := one);
END_PROGRAM`, 2)
	if n, s := fbMember(t, p, f, "arr", "1", "calls").I, fbMember(t, p, f, "arr", "1", "Scale").F; n != 2 || s != 4 {
		t.Errorf("arr[1]: calls %d Scale %v, want 2 and 4.0 through two pins", n, s)
	}
	if n := fbMember(t, p, f, "arr", "0", "calls").I; n != 0 {
		t.Errorf("arr[0].calls %d, want 0: only element 1 was passed", n)
	}
	if n := fbMember(t, p, f, "one", "calls").I; n != 4 {
		t.Errorf("one.calls %d after 2 scans through two pins, want 4: both pins are the one instance", n)
	}
}

// check: what a VAR_IN_OUT of a block type takes, and what it refuses.
func TestInOutBlockRefusals(t *testing.T) {
	for name, c := range map[string]struct{ src, want string }{
		"unbound": {`PROGRAM Main
VAR m : Monitor; END_VAR
m(Gain := 1.0);
END_PROGRAM`, `VAR_IN_OUT "AI" must be bound at every call site`},
		"another block": {`PROGRAM Main
VAR m : Monitor; t : TON; END_VAR
m(AI := t);
END_PROGRAM`, `FB Monitor VAR_IN_OUT "AI" needs a Analog instance, got`},
		"a scalar": {`PROGRAM Main
VAR m : Monitor; x : REAL; END_VAR
m(AI := x);
END_PROGRAM`, `FB Monitor VAR_IN_OUT "AI" needs a Analog instance, got REAL`},
		"whole assignment in the callee": {`FUNCTION_BLOCK Bad
VAR_IN_OUT AI : Analog; END_VAR
VAR other : Analog; END_VAR
AI := other;
END_FUNCTION_BLOCK
PROGRAM Main
VAR a : Analog; b : Bad; END_VAR
b(AI := a);
END_PROGRAM`, "VAR_IN_OUT AI is the caller's Analog instance, passed by reference; use its members and call it, never assign it whole"},
		"a global from a block body": {`FUNCTION_BLOCK Fwd
VAR_EXTERNAL G : Analog; END_VAR
VAR m : Monitor; END_VAR
m(AI := G);
END_FUNCTION_BLOCK
PROGRAM Main
VAR f : Fwd; END_VAR
f();
END_PROGRAM`, "G is a global block instance; a FUNCTION_BLOCK or FUNCTION body cannot pass one to a VAR_IN_OUT yet"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := lowerSrc(inoutBlockLib + c.src)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v, want %q", err, c.want)
			}
		})
	}
}

// A global instance passed to a VAR_IN_OUT by the PROGRAM is called by it:
// it becomes that program's one call of the instance (the runtime's single
// caller rule, and its private working instance).
func TestInOutBlockGlobalCountsAsACall(t *testing.T) {
	p, err := lowerSrc(inoutBlockLib + `PROGRAM Main
VAR_EXTERNAL G : Analog; END_VAR
VAR m : Monitor; END_VAR
m(AI := G);
END_PROGRAM`)
	if err != nil {
		t.Fatal(err)
	}
	if !p.GlobalInstanceCalls["G"] {
		t.Errorf("GlobalInstanceCalls %v: passing G by reference is calling it", p.GlobalInstanceCalls)
	}
}

// A callee whose Step panics, the panic recovered by its host: the pin
// still holds its own placeholder afterwards, never the caller's instance,
// so no image, retain save or online edit could capture a reference.
func TestInOutBlockPanicRestoresThePin(t *testing.T) {
	p, err := lowerSrc(inoutBlockLib + `PROGRAM Main
VAR a : Analog; m : Monitor; END_VAR
m(AI := a);
END_PROGRAM`)
	if err != nil {
		t.Fatal(err)
	}
	f := ir.NewFrame(p)
	var m *ir.FBInstance
	var a *ir.FBInstance
	for i, s := range p.Slots {
		switch s.Name {
		case "m":
			m = f.Slots[i].FB
		case "a":
			a = f.Slots[i].FB
		}
	}
	ai, _ := m.Def.SlotOf("AI")
	placeholder := m.Slots[ai].FB
	m.Def.Step = func(inst *ir.FBInstance, _ ir.FBStepCtx) error {
		if inst.Slots[ai].FB != a {
			t.Error("inside the call the pin is not the caller's instance")
		}
		panic("boom")
	}
	func() {
		defer func() { _ = recover() }()
		_ = ir.Run(p, f, &inoutHost{g: map[string]ir.Value{}})
	}()
	if got := m.Slots[ai].FB; got != placeholder {
		t.Errorf("after a recovered panic the pin holds %p, want its placeholder %p (the caller's is %p)", got, placeholder, a)
	}
}
