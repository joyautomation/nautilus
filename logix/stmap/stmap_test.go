package stmap

import "testing"

// Each entry reads the same both ways: its key is its name, FnFor and
// ByFn invert each other for every destination it maps, and no
// instruction is both mapped and refused.
func TestTableInvertsBothWays(t *testing.T) {
	for name, p := range Procs {
		if p.Name != name {
			t.Errorf("%s: Name %q", name, p.Name)
		}
		if p.Args < 2 || len(p.Dests) == 0 || p.Unmeasured == "" {
			t.Errorf("%s: incomplete entry %+v", name, p)
		}
		for _, d := range p.Dests {
			got, dest, ok := ByFn(p.FnFor(d))
			if !ok || got.Name != name || dest != d {
				t.Errorf("ByFn(%s) = %s, %s, %v; want %s, %s", p.FnFor(d), got.Name, dest, ok, name, d)
			}
		}
		if _, refused := Refused[name]; refused {
			t.Errorf("%s is both mapped and refused", name)
		}
	}
	if _, _, ok := ByFn("TO_STRING"); ok {
		t.Errorf("the overloaded TO_STRING maps to an instruction")
	}
}

// The one overlap mapped is CONCAT's append form: the destination its
// first operand and no other (#1842).
func TestAppendsIsCONCATsFirstOperandOnly(t *testing.T) {
	same := func(a, b string) bool { return a == b }
	for _, c := range []struct {
		name          string
		srcs          []string
		appends, okay bool
	}{
		{"CONCAT", []string{"d", "x"}, true, true},
		{"CONCAT", []string{"x", "y"}, false, true},
		{"CONCAT", []string{"x", "d"}, false, false},
		{"CONCAT", []string{"d", "d"}, false, false},
		{"STOD", []string{"d"}, false, false},
	} {
		if a, ok := Appends(c.name, c.srcs, "d", same); a != c.appends || ok != c.okay {
			t.Errorf("Appends(%s, %v) = %v, %v; want %v, %v", c.name, c.srcs, a, ok, c.appends, c.okay)
		}
	}
}
