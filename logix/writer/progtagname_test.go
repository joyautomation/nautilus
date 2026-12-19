package writer

import (
	"strings"
	"testing"
)

// A block's local is the block's own, whatever program tag has its name.
func TestBlockLocalNameIsNotAProgramTags(t *testing.T) {
	const long = "Line_Conveyor_Discharge_Speed_Setpoint_Shift2" // 45 characters
	lib := "FUNCTION_BLOCK Keep\nVAR_INPUT X : DINT; END_VAR\nVAR_OUTPUT D : DINT; END_VAR\nVAR " + long + " : DINT; END_VAR\n" +
		long + " := X;\nD := " + long + ";\nEND_FUNCTION_BLOCK\n"
	src := "PROGRAM Line_Main\nVAR k : Keep; END_VAR\nk(X := 1);\nEND_PROGRAM\n"
	tags := map[string]ProgramTag{strings.ToLower(long): {Program: "Line", Name: strings.TrimPrefix(long, "Line_")}}
	_, diags, err := WriteST(src, Options{Libs: []string{lib}, Program: "Line", ProgramTags: tags})
	if err != nil || len(diags) != 1 || diags[0].Rule != ruleName || !strings.HasPrefix(diags[0].Message, long+": a Logix tag name is at most 40 characters, this one is 45") {
		t.Errorf("%v %v", err, diags)
	}
}
