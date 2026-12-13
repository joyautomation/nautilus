package stproject

import (
	"strings"
	"testing"
)

// A ladder library holding a rung kept as Logix text (@logix verbatim)
// does not compose to ST: nothing built from the composition runs or
// writes it.
func TestLibrarySTRefusesAVerbatimRung(t *testing.T) {
	lib := "FUNCTION_BLOCK Blk\nVAR_INPUT Go : BOOL; END_VAR\nVAR_OUTPUT Done : BOOL; END_VAR\nLD\n  RUNG r0 Go ( Done )\n" +
		"  RUNG keep (* @logix verbatim text: 'OTE(Done);', operands: 'Done', reason: 'kept' *)\nEND_LD\nEND_FUNCTION_BLOCK\n"
	if _, err := LibraryST("Blk.ld", lib); err == nil || !strings.Contains(err.Error(), "rung keep is kept as Logix text") {
		t.Errorf("LibraryST = %v, want the verbatim rung refused", err)
	}
}
