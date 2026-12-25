package st

import "testing"

// A REAL-prefixed literal is a REAL wherever an integer constant is wanted,
// as it is in an assignment (#1860, #1568).
func TestRealLiteralIsNotAnIntegerConstant(t *testing.T) {
	for _, src := range []string{
		"PROGRAM p VAR a : ARRAY[0..REAL#3] OF INT; END_VAR END_PROGRAM",
		"PROGRAM p VAR a : ARRAY[LREAL#0..3] OF INT; END_VAR END_PROGRAM",
		"PROGRAM p VAR a : ARRAY[-REAL#1..3] OF INT; END_VAR END_PROGRAM",
		"PROGRAM p VAR i, o : INT; END_VAR CASE i OF REAL#7: o := 1; END_CASE; END_PROGRAM",
		"PROGRAM p VAR i, o : INT; END_VAR CASE i OF 1..REAL#7: o := 1; END_CASE; END_PROGRAM",
		"PROGRAM p VAR i, o : INT; END_VAR CASE i OF 7.0: o := 1; END_CASE; END_PROGRAM",
	} {
		t.Run(src, func(t *testing.T) { lowerExpectErr(t, src, "REAL") })
	}
	for src, want := range map[string]string{
		"PROGRAM p VAR i, o : INT; END_VAR CASE i OF REAL#7: o := 1; END_CASE; END_PROGRAM": "selector is a INT; write 7",
		"PROGRAM p VAR i, o : INT; END_VAR CASE i OF -7.0: o := 1; END_CASE; END_PROGRAM":   "; write -7",
		"PROGRAM p VAR a : ARRAY[0..REAL#3] OF INT; END_VAR END_PROGRAM":                    "got REAL; write 3",
	} {
		lowerExpectErr(t, src, want)
	}
	lowerSource(t, "PROGRAM p VAR a : ARRAY[0..INT#3] OF INT; i : INT; END_VAR CASE i OF DINT#16#7: i := 1; END_CASE; END_PROGRAM")
}
