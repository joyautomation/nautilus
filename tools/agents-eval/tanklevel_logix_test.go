package main

import (
	"bytes"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// The Logix variant of tank-level-station shares the base task's hidden
// plant, hidden tests and narrative; only the I/O list (it has rack
// addresses) and the spec differ. Keep the shared files from drifting.
func TestTankLevelStationLogixSharesBase(t *testing.T) {
	for _, f := range []string{"hidden/plant.st", "hidden_test.yaml", "inputs/narrative.md"} {
		a, err := os.ReadFile(filepath.Join("tasks/tank-level-station", f))
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join("tasks/tank-level-station-logix", f))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(a, b) {
			t.Errorf("%s differs between tank-level-station and tank-level-station-logix", f)
		}
	}
}

// On the Logix target there is no PID block, so the task needs a loop
// written by hand: a solution that calls PID is refused, a hand-written
// loop passes, and each known mistake fails the requirement it breaks.
func TestTankLevelStationLogixDiscriminates(t *testing.T) {
	s := &Scorer{Naut: buildNaut(t)}
	task, err := LoadTask("tasks/tank-level-station-logix")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		edit map[string]func(string) string
		want string
	}{
		{"reference", nil, ""},
		{"proportional only", map[string]func(string) string{
			"level.st": replaceOnce(t, "integ := integ + LevelKi * err * 0.1;", "integ := 0.0;"),
		}, "R1.1 R1.2 R3.1"},
		{"integral cleared in Manual", map[string]func(string) string{
			"level.st": replaceOnce(t, "integ := cv - LevelKp * err;", "integ := 0.0;"),
		}, "R3.1"},
		{"acting the wrong way", map[string]func(string) string{
			"level.st": replaceOnce(t, "err := sp - LT101;", "err := LT101 - sp;"),
		}, "R1.1 R1.2 R3.1"},
		// The nautilus PID block does not exist on the Logix target: a
		// solution that calls it is refused by the check, so it is not Good.
		{"calls the PID block", map[string]func(string) string{
			"level.st": func(s string) string {
				a := strings.Index(s, "err := sp - LT101;")
				b := strings.Index(s, "IF HiHiTrip OR fail THEN")
				s = s[:a] + "lic(AUTO := AutoSel, PV := LT101, SP := sp, KP := LevelKp, KI := LevelKi, CV_MAN := ManOut, CV_MIN := 0.0, CV_MAX := 100.0, DIRECT := FALSE);\ncv := lic.CV;\n" + s[b:]
				return strings.Replace(s, "    err     : REAL;\n", "    lic     : PID;\n    err     : REAL;\n", 1)
			},
		}, "-"},
	}
	for _, c := range cases {
		sc := scoreTankLevel(t, s, task, c.edit)
		if c.want == "-" {
			if sc.Verdict.Good || sc.Compiles || sc.Check.Errors == 0 {
				t.Errorf("%s: PID call was not refused (good %v, compiles %v, check %+v)", c.name, sc.Verdict.Good, sc.Compiles, sc.Check)
			}
			refused := false
			for _, d := range sc.Check.Diagnostics {
				refused = refused || (d.Severity == "error" && d.ID == "logix/fb")
			}
			if !refused {
				t.Errorf("%s: no logix/fb error in %+v", c.name, sc.Check.Diagnostics)
			}
			continue
		}
		if got := failedReqs(sc); got != c.want {
			t.Errorf("%s: failing requirements %q, want %q (hidden %+v, reasons %v)", c.name, got, c.want, sc.Hidden, sc.Verdict.Reasons)
		}
		if (c.want == "") != sc.Verdict.Good {
			t.Errorf("%s: good = %v, reasons %v", c.name, sc.Verdict.Good, sc.Verdict.Reasons)
		}
	}
}

func failedReqs(sc *Score) string {
	var ids []string
	for id, r := range sc.Requirements {
		if r.Passed != r.Total {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return strings.Join(ids, " ")
}
