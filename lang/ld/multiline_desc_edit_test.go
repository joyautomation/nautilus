package ld

import (
	"strings"
	"testing"
)

// A declaration's trailing comment is its tag's description and may run over
// several lines: the variables panel's delete, add and rename leave it whole.
const descProg = "PROGRAM p\nVAR\n    Tm  : TON; (* the Tm timer\n        runs while A, a\n        (* nested *) note *)\n    B   : BOOL;\nEND_VAR\nLD\n  RUNG one\n    A ( Out )\nEND_LD\nEND_PROGRAM"

func TestPanelEditsKeepAMultiLineDescription(t *testing.T) {
	out := applyStep(t, descProg, EditOp{Type: "deleteVar", Name: "Tm"})
	if strings.Contains(out, "runs while") || strings.Contains(out, "note *)") || !strings.Contains(out, "    B   : BOOL;\n") {
		t.Errorf("delete left part of the description, or took B:\n%s", out)
	}
	out = applyStep(t, descProg, EditOp{Type: "deleteVar", Name: "B"})
	if !strings.Contains(out, "(* nested *) note *)\nEND_VAR") || strings.Contains(out, "B   :") {
		t.Errorf("deleting the next declaration broke the comment:\n%s", out)
	}
	out = applyStep(t, descProg, EditOp{Type: "declareVar", Name: "C", VarType: "DINT", Section: "VAR"})
	if !strings.Contains(out, "(* nested *) note *)\n    B   : BOOL;\n    C : DINT;\nEND_VAR") {
		t.Errorf("add landed inside or broke the comment:\n%s", out)
	}
	out = applyStep(t, descProg, EditOp{Type: "renameVar", Name: "Tm", NewName: "Tx"})
	if !strings.Contains(out, "Tx  : TON; (* the Tm timer\n        runs while A, a\n        (* nested *) note *)") {
		t.Errorf("rename touched the comment:\n%s", out)
	}
}
