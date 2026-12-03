package st

import "testing"

// `a, b : INT := 5` starts every name at the initializer (IEC 61131-3),
// not just the first: the runtime, the palette and the Logix writers all
// read it so.
func TestMultiNameDeclarationSharesTheInitializer(t *testing.T) {
	p, err := Parse("PROGRAM P\nVAR a, b, c : INT := 5; d : INT; END_VAR\nEND_PROGRAM\n")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, vb := range p.VarBlocks {
		for _, v := range vb.Variables {
			got[v.Name] = "none"
			if n, ok := v.Initial.(*NumberLit); ok {
				got[v.Name] = n.Value
			}
		}
	}
	for name, want := range map[string]string{"a": "5", "b": "5", "c": "5", "d": "none"} {
		if got[name] != want {
			t.Errorf("%s starts at %s, want %s (all: %v)", name, got[name], want, got)
		}
	}
}
