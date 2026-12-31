package st

import (
	"strings"
	"testing"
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
		"array":   {"FUNCTION_BLOCK A\nVAR a : ARRAY[0..1] OF A; END_VAR\nEND_FUNCTION_BLOCK\nPROGRAM Main\nEND_PROGRAM\n", "holds itself (A -> A)"},
	} {
		_, err := lowerSrc(tc.src)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
	// a block that holds a different block is fine
	if _, err := lowerSrc("FUNCTION_BLOCK B\nVAR n : INT; END_VAR\nEND_FUNCTION_BLOCK\nFUNCTION_BLOCK A\nVAR b : B; END_VAR\nEND_FUNCTION_BLOCK\nPROGRAM Main\nVAR x : A; END_VAR\nEND_PROGRAM\n"); err != nil {
		t.Errorf("A holds B: %v", err)
	}
}
