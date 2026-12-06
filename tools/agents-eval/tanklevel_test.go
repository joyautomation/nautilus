package main

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// scoreTankLevel scores the tank-level-station reference with edit applied
// to its files (a map of file name to a function over its text).
func scoreTankLevel(t *testing.T, s *Scorer, task *Task, edit map[string]func(string) string) *Score {
	t.Helper()
	dir := t.TempDir()
	if err := copyProject(filepath.Join(task.Dir, "reference"), dir); err != nil {
		t.Fatal(err)
	}
	for name, f := range edit {
		p := filepath.Join(dir, name)
		raw, err := os.ReadFile(p)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(f(string(raw))), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sc, err := s.ScoreProject(dir, task)
	if err != nil {
		t.Fatal(err)
	}
	return sc
}

func replaceOnce(t *testing.T, old, new string) func(string) string {
	return func(s string) string {
		if !strings.Contains(s, old) {
			t.Fatalf("%q not found", old)
		}
		return strings.Replace(s, old, new, 1)
	}
}

// The hidden plant makes tank-level-station discriminate: a working PI loop
// passes everything, and each known mistake fails the requirement it breaks
// and nothing else of the loop's.
func TestTankLevelStationDiscriminates(t *testing.T) {
	s := &Scorer{Naut: buildNaut(t)}
	task, err := LoadTask("tasks/tank-level-station")
	if err != nil {
		t.Fatal(err)
	}
	failed := func(sc *Score) string {
		var ids []string
		for id, r := range sc.Requirements {
			if r.Passed != r.Total {
				ids = append(ids, id)
			}
		}
		sort.Strings(ids)
		return strings.Join(ids, " ")
	}

	cases := []struct {
		name string
		edit map[string]func(string) string
		want string // the requirements that fail, "" = none
	}{
		{"reference", nil, ""},
		// An agent's own plant model under the hidden one's name, or in a file
		// of that name, is replaced: two models would fight over LT101.
		{"own plant task is replaced", map[string]func(string) string{
			"nautilus.yaml": replaceOnce(t, "    scan: 100ms\n", "    scan: 100ms\n  - name: plant\n    program: mysim.st\n    scan: 100ms\n"),
			"mysim.st":      func(string) string { return "PROGRAM MySim\nLT101 := 0.0;\nEND_PROGRAM\n" },
		}, ""},
		{"own plant in plant.st is replaced", map[string]func(string) string{
			"nautilus.yaml": replaceOnce(t, "    scan: 100ms\n", "    scan: 100ms\n  - program: plant.st\n    scan: 100ms\n"),
			"plant.st":      func(string) string { return "PROGRAM Plant\nLT101 := 0.0;\nEND_PROGRAM\n" },
		}, ""},
		// P-only: with the outlet drawing flow a P loop sits off setpoint (R1), and
		// without the integral the switch to Auto steps to the P term (R3.1).
		{"proportional only", map[string]func(string) string{
			"level.st": replaceOnce(t, "KI := LevelKi", "KI := 0.0"),
		}, "R1.1 R1.2 R3.1"},
		// The integral is zeroed on Manual to Auto: the valve falls from the
		// operator's 40 % to the P term, a bump.
		{"output reset on Manual to Auto", map[string]func(string) string{
			"level.st": func(s string) string {
				s = strings.Replace(s, "    sp      : REAL;\n", "    sp      : REAL;\n    wasAuto : BOOL;\n", 1)
				s = strings.Replace(s, "lic(AUTO := AutoSel,", "lic(RESET := AutoSel AND NOT wasAuto, AUTO := AutoSel,", 1)
				return strings.Replace(s, "IF HiHiTrip OR fail THEN", "wasAuto := AutoSel;\nIF HiHiTrip OR fail THEN", 1)
			},
		}, "R3.1"},
		{"acting the wrong way", map[string]func(string) string{
			"level.st": replaceOnce(t, "DIRECT := FALSE", "DIRECT := TRUE"),
		}, "R1.1 R1.2 R3.1"},
		{"high-high does not close the valve in Manual", map[string]func(string) string{
			"level.st": replaceOnce(t, "IF HiHiTrip OR fail THEN", "IF (HiHiTrip AND AutoSel) OR fail THEN"),
		}, "R5 R8"},
	}
	for _, c := range cases {
		sc := scoreTankLevel(t, s, task, c.edit)
		if got := failed(sc); got != c.want {
			t.Errorf("%s: failing requirements %q, want %q (hidden %+v)", c.name, got, c.want, sc.Hidden)
		}
		if (c.want == "") != sc.Verdict.Good {
			t.Errorf("%s: good = %v, reasons %v", c.name, sc.Verdict.Good, sc.Verdict.Reasons)
		}
	}
}
