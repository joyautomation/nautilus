package writer

import (
	"testing"

	"github.com/joyautomation/nautilus/lang/lint"
)

// A Logix target warning the FBD writer raises is switched off everywhere
// it is reported (naut check and the editor through CheckProgramWarnings,
// a write's Warn) by `(* @allow <rule>: reason *)` in the POU header or by
// the project's check: disable: (Options.Quiet). The FBD writer raises no
// warning of its own today (the last, an AOI initializer not written, is
// written now), so the test raises logix/pair-state through it.
func TestFBDWarningIsSwitchedOff(t *testing.T) {
	warn := func(pragma string, quiet map[string]bool) (warns []Diag, written []string) {
		t.Helper()
		src := "PROGRAM P\n" + pragma + "VAR_EXTERNAL L : REAL; R : REAL; END_VAR\nFBD\n  R := L\nEND_FBD\nEND_PROGRAM"
		w, err := lowerFBD(src, Options{Quiet: quiet, Warn: func(s string) { written = append(written, s) }})
		if err != nil || len(w.diags) > 0 {
			t.Fatal(err, w.diags)
		}
		w.warn(PairStateRule, 3, "a warning")
		for _, d := range w.warns {
			if d.Rule == PairStateRule && !d.Off {
				warns = append(warns, d)
			}
		}
		return warns, written
	}
	if warns, written := warn("", nil); len(warns) != 1 || len(written) != 1 {
		t.Fatalf("without a pragma: %v, %q; want the warning once each", warns, written)
	}
	for _, pragma := range []string{
		"(* @allow logix/pair-state: the pair runs on the nautilus side only *)\n",
		"(* @allow logix/pair-state *)\n", // the reason is optional, as for a structure rule
		"(* @allow FBD001, logix/pair-state: imported *)\n",
	} {
		if warns, written := warn(pragma, nil); len(warns) != 0 || len(written) != 0 {
			t.Errorf("%q: still warned: %v, %q", pragma, warns, written)
		}
	}
	// A pragma for another rule leaves it on.
	if warns, _ := warn("(* @allow FBD001: imported *)\n", nil); len(warns) != 1 {
		t.Errorf("a pragma for FBD001 switched %s off: %v", PairStateRule, warns)
	}
	// check: disable: switches it off; an error rule named there does not.
	for quiet, want := range map[string]int{PairStateRule: 0, "logix/fbd": 1, "": 1} {
		if _, written := warn("", map[string]bool{quiet: true}); len(written) != want {
			t.Errorf("Quiet %q: warnings %q, want %d", quiet, written, want)
		}
	}
}

// Every warning rule, by each way it is switched off, is kept, marked and
// not handed to Options.Warn, so naut check can list it.
func TestEveryLogixWarningIsMarkedWhenOff(t *testing.T) {
	for _, rule := range WarningRules() {
		pragmas, _ := logixAllows("(* @allow " + rule + ": why *)\n")
		for _, c := range []struct {
			name, why string
			opts      Options
			allows    []lint.TargetAllow
		}{
			{"@allow", "why", Options{}, pragmas},
			{"check.disable", "", Options{Quiet: map[string]bool{rule: true}}, nil},
		} {
			var warns []Diag
			said := 0
			c.opts.Warn = func(string) { said++ }
			addWarning(&warns, c.opts, c.allows, 1, Diag{Rule: rule})
			if len(warns) != 1 || !warns[0].Off || warns[0].Why != c.why || said != 0 {
				t.Errorf("%s %s: %+v, said %d", rule, c.name, warns, said)
			}
		}
	}
}
