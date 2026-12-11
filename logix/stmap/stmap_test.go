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
