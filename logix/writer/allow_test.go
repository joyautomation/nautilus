package writer_test

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/writer"
)

// aoiInitSrc is a program with one Add-On Instruction instance whose
// initializer the writer does not write yet (logix/init-unwritten), with
// pragma as the POU header's comment ("" for none).
func aoiInitSrc(pragma string) string {
	return "PROGRAM P\n" + pragma + reviewVars + "VAR x : Scaler := (RawMax := 5.0); END_VAR\nFBD\n  x(Raw := L)\n  R := x.Value\nEND_FBD\nEND_PROGRAM"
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

// `(* @allow logix/init-unwritten: reason *)` in the POU header switches
// the warning off everywhere it is reported: naut check and the editor
// (CheckProgramWarnings) and a write's Warn.
func TestAllowSwitchesOffALogixWarning(t *testing.T) {
	check := func(src string) (warns []writer.Diag, written []string) {
		t.Helper()
		diags, warns, err := writer.CheckProgramWarnings("P.fbd", src)
		if err != nil || len(diags) > 0 {
			t.Fatal(err, diags)
		}
		_, diags, err = writer.WriteRoutine("P.fbd", src, writer.Options{Controller: "C", Program: "P", Routine: "Main",
			Warn: func(s string) { written = append(written, s) }})
		if err != nil || len(diags) > 0 {
			t.Fatal(err, diags)
		}
		return warns, written
	}
	warns, written := check(aoiInitSrc(""))
	if len(ruled(warns, "logix/init-unwritten")) != 1 || len(written) != 1 {
		t.Fatalf("without a pragma: %v, %q; want the warning once each", warns, written)
	}
	for _, pragma := range []string{
		"(* @allow logix/init-unwritten: the controller holds these settings *)\n",
		"(* @allow logix/init-unwritten *)\n", // the reason is optional, as for a structure rule
		"(* @allow FBD001, logix/init-unwritten: imported *)\n",
	} {
		warns, written := check(aoiInitSrc(pragma))
		if len(warns) != 0 || len(written) != 0 {
			t.Errorf("%q: still warned: %v, %q", pragma, warns, written)
		}
	}
	// A pragma for another rule leaves it on.
	warns, _ = check(aoiInitSrc("(* @allow FBD001: imported *)\n"))
	if len(ruled(warns, "logix/init-unwritten")) != 1 {
		t.Errorf("a pragma for FBD001 switched logix/init-unwritten off: %v", warns)
	}
}

// @allow on an error rule does nothing, and the pragma says so; so does
// one naming no Logix rule. Neither is ever silent.
func TestAllowOnALogixErrorDoesNothingAndSaysSo(t *testing.T) {
	// FBD: a TIME initializer that is no TIME literal is a logix/init error.
	src := "PROGRAM P\n(* @allow logix/init logix/nope: imported *)\n" + reviewVars + "VAR d : TIME := 5; END_VAR\nFBD\n  R := L\nEND_FBD\nEND_PROGRAM"
	diags, warns, err := writer.CheckProgramWarnings("P.fbd", src)
	if err != nil {
		t.Fatal(err)
	}
	if len(ruled(diags, "logix/init")) != 1 {
		t.Errorf("the logix/init error was switched off: %v", diags)
	}
	notes := ruled(warns, "@allow")
	if len(notes) != 2 || notes[0].Line != 2 ||
		!strings.Contains(notes[0].Message, "logix/init is an error, not a warning, so this pragma does not switch it off") ||
		!strings.Contains(notes[1].Message, "logix/nope is not a Logix target rule") || !strings.Contains(notes[1].Message, "logix/init-unwritten") {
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
	diags, warns, err = writer.CheckProgramWarnings("P.st", st)
	if err != nil {
		t.Fatal(err)
	}
	if notes := ruled(warns, "@allow"); len(notes) != 1 || !strings.Contains(notes[0].Message, "logix/function-block is an error") {
		t.Errorf("ST pragma notes %v (diags %v)", warns, diags)
	}
}

// A pragma is a setting for naut check: it never reaches the controller.
func TestAllowIsNotWrittenToLogix(t *testing.T) {
	out, diags, err := writer.WriteRoutine("P.fbd", aoiInitSrc("(* @allow logix/init-unwritten: kept *)\n"), writer.Options{Controller: "C", Program: "P", Routine: "Main"})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	if strings.Contains(string(out), "@allow") {
		t.Errorf("the pragma is in the L5X")
	}
}

// A project's check: disable: (Options.Quiet) switches the FBD warning off
// on a write too; an error named there switches nothing off.
func TestQuietSwitchesOffAnFBDWarning(t *testing.T) {
	for quiet, want := range map[string]int{"logix/init-unwritten": 0, "logix/fbd": 1, "": 1} {
		var written []string
		_, diags, err := writer.WriteRoutine("P.fbd", aoiInitSrc(""), writer.Options{Controller: "C", Program: "P", Routine: "Main",
			Quiet: map[string]bool{quiet: true}, Warn: func(s string) { written = append(written, s) }})
		if err != nil || len(diags) > 0 {
			t.Fatal(err, diags)
		}
		if len(written) != want {
			t.Errorf("Quiet %q: warnings %q, want %d", quiet, written, want)
		}
	}
}
