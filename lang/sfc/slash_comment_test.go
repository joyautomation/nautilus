package sfc

import "testing"

// A /* … */ comment between SFC elements is trivia, as (* … *) is (#1648),
// and a "*)" inside it is text, not a closer that spills the rest as code.
func TestSlashStarCommentBetweenSteps(t *testing.T) {
	src := `PROGRAM P
VAR_EXTERNAL Go : BOOL; Done : BOOL; END_VAR
SFC
  /* the sequence (* not a nested opener *) starts here */
  INITIAL_STEP Idle:
  END_STEP
  /* a step that sets Done */
  STEP Run:
    N Mark;
  END_STEP
  TRANSITION FROM Idle TO Run := Go; END_TRANSITION
  ACTION Mark:
    Done := TRUE;
  END_ACTION
END_SFC
END_PROGRAM`
	if _, err := Compile(src); err != nil {
		t.Fatalf("Compile: %v", err)
	}
}
