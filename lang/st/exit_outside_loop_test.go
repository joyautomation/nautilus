package st

import "testing"

// EXIT leaves the innermost loop; outside every loop it is an error with
// a position (Logix refuses it at import, and the runtime used to skip the
// rest of the scan after it).
func TestExitOutsideLoop(t *testing.T) {
	body := func(stmts string) string {
		return "PROGRAM P\nVAR\n  x : INT;\n  i : INT;\n  j : INT;\nEND_VAR\n" + stmts + "\nEND_PROGRAM\n"
	}
	cases := []struct {
		name, src string
		wantLine  int // 0 = must lower
	}{
		{"bare", body("  x := 1;\n  EXIT;"), 8},
		{"in IF outside a loop", body("  IF x = 0 THEN\n    EXIT;\n  END_IF;"), 8},
		{"after a loop ended", body("  FOR i := 1 TO 3 DO\n    x := x + 1;\n  END_FOR;\n  EXIT;"), 10},
		{"after a nested loop ended, in the outer loop", body("  WHILE x < 5 DO\n    FOR i := 1 TO 3 DO\n      x := x + 1;\n    END_FOR;\n    EXIT;\n  END_WHILE;\n  EXIT;"), 13},
		{"CONTINUE bare", body("  x := 1;\n  CONTINUE;"), 8},
		{"CONTINUE after a loop ended", body("  FOR i := 1 TO 3 DO\n    CONTINUE;\n  END_FOR;\n  CONTINUE;"), 10},
		{"in IF in a loop", body("  FOR i := 1 TO 3 DO\n    IF i = 2 THEN\n      EXIT;\n    END_IF;\n  END_FOR;"), 0},
		{"in CASE in a loop", body("  REPEAT\n    CASE x OF\n      1: EXIT;\n    END_CASE;\n    x := x + 1;\n  UNTIL x > 3 END_REPEAT;"), 0},
		{"in a nested loop", body("  WHILE TRUE DO\n    FOR i := 1 TO 3 DO\n      EXIT;\n    END_FOR;\n    EXIT;\n  END_WHILE;"), 0},
		{"in a function block body", "FUNCTION_BLOCK FB\nVAR\n  x : INT;\nEND_VAR\n  EXIT;\nEND_FUNCTION_BLOCK\n\nPROGRAM P\nVAR\n  f : FB;\nEND_VAR\n  f();\nEND_PROGRAM\n", 5},
		{"in a function body", "FUNCTION F : INT\nVAR_INPUT\n  a : INT;\nEND_VAR\n  EXIT;\n  F := a;\nEND_FUNCTION\n\nPROGRAM P\nVAR\n  x : INT;\nEND_VAR\n  x := F(a := 1);\nEND_PROGRAM\n", 5},
		{"a loop in the caller does not cover a function body", "FUNCTION F : INT\nVAR_INPUT\n  a : INT;\nEND_VAR\n  EXIT;\n  F := a;\nEND_FUNCTION\n\nPROGRAM P\nVAR\n  x : INT;\n  i : INT;\nEND_VAR\n  FOR i := 1 TO 2 DO\n    x := F(a := i);\n  END_FOR;\nEND_PROGRAM\n", 5},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := lowerSrc(c.src)
			if c.wantLine == 0 {
				if err != nil {
					t.Fatalf("want ok, got %v", err)
				}
				return
			}
			le, ok := AsLowerError(err)
			if !ok {
				t.Fatalf("want a positioned error, got %v", err)
			}
			if le.Pos.Line != c.wantLine {
				t.Errorf("line = %d, want %d (%v)", le.Pos.Line, c.wantLine, err)
			}
		})
	}
}
