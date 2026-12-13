package ld

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/fbd"
)

// A /* … */ comment inside an assignment box is text (#1648): its brace
// does not close the box and its semicolon does not split a statement.
func TestSlashStarCommentInsideAnAssignmentBox(t *testing.T) {
	out, err := Transpile(`PROGRAM p
VAR_EXTERNAL go : BOOL; a : DINT; b : DINT; END_VAR
LD
  RUNG r0
    go { /* }; a := 99; */ a := b + 1 /* ; trailing */ }
END_LD
END_PROGRAM`)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "99") {
		t.Errorf("the commented-out statement was read as code:\n%s", out)
	}
	if _, err := fbd.CompileLadder(out); err != nil {
		t.Fatalf("compile: %v\n%s", err, out)
	}
}
