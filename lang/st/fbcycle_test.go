package st

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/ir"
)

// #1568: two blocks that hold each other's instances (or one that holds
// itself, or an array of itself) are refused by name at compile time; they
// used to overflow the stack building the first instance.
func TestABlockThatHoldsItselfIsRefusedByName(t *testing.T) {
	for name, tc := range map[string]struct{ src, want string }{
		"mutual": {"FUNCTION_BLOCK A\nVAR b : B; END_VAR\nEND_FUNCTION_BLOCK\nFUNCTION_BLOCK B\nVAR a : A; END_VAR\nEND_FUNCTION_BLOCK\nPROGRAM Main\nVAR x : A; END_VAR\nEND_PROGRAM\n", "FUNCTION_BLOCK A holds itself (A -> B -> A)"},
		"self":   {"FUNCTION_BLOCK A\nVAR a : A; END_VAR\nEND_FUNCTION_BLOCK\nPROGRAM Main\nEND_PROGRAM\n", "FUNCTION_BLOCK A holds itself (A -> A)"},
		// through a STRUCT: with and without an initializer, the latter
		// having passed `naut check` before it overflowed at run time
		"struct":      {"TYPE W : STRUCT inner : A; END_STRUCT; END_TYPE\nFUNCTION_BLOCK A\nVAR m : W; END_VAR\nEND_FUNCTION_BLOCK\nPROGRAM Main\nEND_PROGRAM\n", "FUNCTION_BLOCK A holds itself (A -> W -> A)"},
		"struct init": {"TYPE W : STRUCT inner : A; n : INT; END_STRUCT; END_TYPE\nFUNCTION_BLOCK A\nVAR items : ARRAY[0..1] OF W := [(n := 1)]; END_VAR\nEND_FUNCTION_BLOCK\nPROGRAM Main\nVAR x : A; END_VAR\nEND_PROGRAM\n", "FUNCTION_BLOCK A holds itself (A -> W -> A)"},
		// the loop is named from the block on it, not from the one above
		"below":   {"FUNCTION_BLOCK Top\nVAR a : A; END_VAR\nEND_FUNCTION_BLOCK\nFUNCTION_BLOCK A\nVAR a : A; END_VAR\nEND_FUNCTION_BLOCK\nPROGRAM Main\nEND_PROGRAM\n", "FUNCTION_BLOCK A holds itself (A -> A)"},
		"structs": {"TYPE W : STRUCT inner : ARRAY[0..1] OF V; END_STRUCT; V : STRUCT w : W; n : INT; END_STRUCT; END_TYPE\nPROGRAM Main\nVAR x : W := (inner := [(n := 1)]); END_VAR\nEND_PROGRAM\n", "TYPE W: a STRUCT cannot hold itself: W -> V -> W"},
		// an initializer on a member reaches the loop first, through
		// another TYPE or a STRUCT EXTENDS base: the whole loop is named
		"member init":    {"TYPE W : STRUCT v : V := (n := 1); END_STRUCT; V : STRUCT w : W; n : INT; END_STRUCT; END_TYPE\nPROGRAM Main\nEND_PROGRAM\n", "W -> V -> W"},
		"member extends": {"TYPE D : STRUCT b : B := (n := 1); END_STRUCT; B : STRUCT d : D; n : INT; END_STRUCT; END_TYPE\nPROGRAM Main\nEND_PROGRAM\n", "D -> B -> D"},
		// a block passed by VAR_IN_OUT still builds a placeholder instance
		// for the pin, so it holds: accepting it overflows at run time
		"in-out": {"FUNCTION_BLOCK A\nVAR_IN_OUT p : B; END_VAR\nEND_FUNCTION_BLOCK\nFUNCTION_BLOCK B\nVAR x : A; END_VAR\nEND_FUNCTION_BLOCK\nPROGRAM Main\nEND_PROGRAM\n", "FUNCTION_BLOCK A holds itself (A -> B -> A)"},
		"array":  {"FUNCTION_BLOCK A\nVAR a : ARRAY[0..1] OF A; END_VAR\nEND_FUNCTION_BLOCK\nPROGRAM Main\nEND_PROGRAM\n", "holds itself (A -> A)"},
	} {
		_, err := lowerSrc(tc.src)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
}

// What holds another, without a loop, is accepted, and its instance builds.
func TestABlockThatHoldsOthersIsAccepted(t *testing.T) {
	const leaf = "FUNCTION_BLOCK Leaf\nVAR n : INT; END_VAR\nEND_FUNCTION_BLOCK\n"
	for name, src := range map[string]string{
		"one":       leaf + "FUNCTION_BLOCK A\nVAR b : Leaf; END_VAR\nEND_FUNCTION_BLOCK\nPROGRAM Main\nVAR x : A; END_VAR\nEND_PROGRAM\n",
		"diamond":   leaf + "TYPE W : STRUCT l : Leaf; END_STRUCT; V : STRUCT a : W; b : W; END_STRUCT; END_TYPE\nFUNCTION_BLOCK A\nVAR v : V; w : W; p : Leaf; q : ARRAY[0..1, 0..1] OF Leaf; END_VAR\nEND_FUNCTION_BLOCK\nPROGRAM Main\nVAR x : A; END_VAR\nEND_PROGRAM\n",
		"backwards": "TYPE Arr : ARRAY[0..1] OF W; W : STRUCT l : Leaf; END_STRUCT; END_TYPE\nFUNCTION_BLOCK A\nVAR a : Arr; END_VAR\nEND_FUNCTION_BLOCK\n" + leaf + "PROGRAM Main\nVAR x : A; END_VAR\nEND_PROGRAM\n",
		"in-out":    leaf + "FUNCTION_BLOCK A\nVAR_IN_OUT p : Leaf; END_VAR\np();\nEND_FUNCTION_BLOCK\nPROGRAM Main\nVAR o : Leaf; a : A; END_VAR\na(p := o);\nEND_PROGRAM\n",
	} {
		p, err := lowerSrc(src)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		ir.NewFrame(p)
	}
}
