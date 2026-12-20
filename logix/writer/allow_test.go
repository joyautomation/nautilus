package writer_test

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/writer"
)

// plainSrc is an FBD program with pragma as the POU header's comment
// ("" for none).
func plainSrc(pragma string) string {
	return "PROGRAM P\n" + pragma + reviewVars + "FBD\n  R := L\nEND_FBD\nEND_PROGRAM"
}

func ruled(ds []writer.Diag, rule string) []writer.Diag {
	var out []writer.Diag
	for _, d := range ds {
		if d.Rule == rule {
			out = append(out, d)
		}
	}
	return out
}

// @allow on an error rule does nothing, and the pragma says so; so does
// one naming no Logix rule. Neither is ever silent.
func TestAllowOnALogixErrorDoesNothingAndSaysSo(t *testing.T) {
	// FBD: a TIME initializer that is no TIME literal is a logix/init error.
	src := "PROGRAM P\n(* @allow logix/init logix/nope: imported *)\n" + reviewVars + "VAR d : TIME := 5; END_VAR\nFBD\n  R := L\nEND_FBD\nEND_PROGRAM"
	diags, warns, err := writer.CheckProgramWarnings("P.fbd", src, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(ruled(diags, "logix/init")) != 1 {
		t.Errorf("the logix/init error was switched off: %v", diags)
	}
	notes := ruled(warns, "@allow")
	if len(notes) != 2 || notes[0].Line != 2 ||
		!strings.Contains(notes[0].Message, "logix/init is an error, not a warning, so this pragma does not switch it off") ||
		!strings.Contains(notes[1].Message, "logix/nope is not a Logix target rule") || !strings.Contains(notes[1].Message, "the warnings it can switch off are logix/alias-shared-input, logix/definitions-refused, logix/downloads-no-agent, logix/downloads-no-serial, logix/local-module, logix/pair-state, logix/reset-unused, logix/restart") {
		t.Errorf("pragma notes %v", notes)
	}
	// The write refuses as before, and says the same about the pragma.
	var written []string
	_, diags, err = writer.WriteRoutine("P.fbd", src, writer.Options{Controller: "C", Program: "P", Routine: "Main", Warn: func(s string) { written = append(written, s) }})
	if err != nil || len(ruled(diags, "logix/init")) != 1 || len(written) != 2 {
		t.Errorf("write: %v %v %q", err, diags, written)
	}
	// ST: the same note from check, and the error stands.
	st := "PROGRAM P\n(* @allow logix/function-block: kept *)\nVAR x : INT := 1; END_VAR\nx := x + 1;\nEND_PROGRAM"
	diags, warns, err = writer.CheckProgramWarnings("P.st", st, nil)
	if err != nil {
		t.Fatal(err)
	}
	if notes := ruled(warns, "@allow"); len(notes) != 1 || !strings.Contains(notes[0].Message, "logix/function-block is an error") {
		t.Errorf("ST pragma notes %v (diags %v)", warns, diags)
	}
}

// A pragma is a setting for naut check: it never reaches the controller.
func TestAllowIsNotWrittenToLogix(t *testing.T) {
	out, diags, err := writer.WriteRoutine("P.fbd", plainSrc("(* @allow logix/fb-pin: kept *)\n"), writer.Options{Controller: "C", Program: "P", Routine: "Main"})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	if strings.Contains(string(out), "@allow") {
		t.Errorf("the pragma is in the L5X")
	}
}
