package st_test

import (
	"testing"

	"github.com/joyautomation/nautilus/lang/fbd"
	"github.com/joyautomation/nautilus/lang/ld"
	"github.com/joyautomation/nautilus/lang/sfc"
	"github.com/joyautomation/nautilus/lang/st"
)

// A diagram's declarations are ST's, so a `[...]` value holds there too.
func TestArrayInitialValueInDiagrams(t *testing.T) {
	const head = "PROGRAM P\nVAR\n  v : ARRAY[1..2] OF INT := [4, 5];\n  x : BOOL; y : BOOL;\nEND_VAR\n"
	for name, c := range map[string]struct {
		src       string
		transpile func(string) (string, error)
	}{
		"ld": {head + "LD\n  RUNG r\n    x ( y )\nEND_LD\nEND_PROGRAM\n", func(s string) (string, error) {
			out, err := ld.Transpile(s)
			if err != nil {
				return "", err
			}
			return fbd.TranspileLadder(out)
		}},
		"fbd": {head + "FBD\n  NETWORK\n    y := x\nEND_FBD\nEND_PROGRAM\n", func(s string) (string, error) { out, err := fbd.Transpile(s); return out, err }},
		"sfc": {head + "SFC\n  INITIAL_STEP S1:\n  END_STEP\nEND_SFC\nEND_PROGRAM\n", func(s string) (string, error) { out, err := sfc.Transpile(s); return out, err }},
	} {
		out, err := c.transpile(c.src)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		prog, err := st.Parse(out)
		if err != nil {
			t.Errorf("%s: %v\n%s", name, err, out)
			continue
		}
		p, err := st.Lower(prog)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if got := p.Slots[0].Init.Arr; len(got) != 2 || got[0].I != 4 || got[1].I != 5 {
			t.Errorf("%s: v starts at %v", name, got)
		}
	}
}
