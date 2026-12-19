package writer

import (
	"slices"
	"testing"

	"github.com/joyautomation/nautilus/lang/ld"
)

// The round trip takes CLR, NEG and MOD for an assignment only where an
// import's mark names that box: the writer never picks one by itself.
func TestRoundTripOfMarkedBoxes(t *testing.T) {
	for _, c := range []struct {
		text string
		also []string // of MarkedMnemonics
	}{
		{"n := 0", nil},
		{"n := 0 (* @logix CLR *)", []string{"CLR"}},
		{"n := -m (* @logix NEG *)", []string{"NEG"}},
		{"n := m MOD 3 (* @logix MOD *)", []string{"MOD"}},
		{"n := m MOD 3 (* @logix CPT *)", nil},
	} {
		as, err := ld.ParseAssignments(c.text)
		if err != nil || len(as) != 1 {
			t.Fatalf("%s: %v %v", c.text, as, err)
		}
		for _, fn := range MarkedMnemonics {
			if got, want := assigns(as[0], fn), slices.Contains(c.also, fn); got != want {
				t.Errorf("%s as %s: %v, want %v", c.text, fn, got, want)
			}
		}
		if !assigns(as[0], "MOVE") || assigns(as[0], "OTE") {
			t.Errorf("%s: MOVE is a data instruction, OTE is not", c.text)
		}
	}
}
