package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func TestParseCheck(t *testing.T) {
	out := `tank.ld:12:5: undeclared identifier "Hornn"
control.fbd:3:1: warning: local Level shadows the project tag Level — delete the VAR declaration
nautilus.yaml: warning: nautilus.yaml declares input "Sensor", which no program binds — remove it
nautilus.yaml: warning: the programs write "Horn", which nautilus.yaml declares no tag for — add one
x.ld:4:2: warning: Horn is driven by coils on 3 rungs [ld-multi-coil]
naut check: 3 file(s), 1 with errors, 3 warning(s)
`
	r := ParseCheck(out, 1)
	if r.Errors != 1 || r.Warnings != 4 {
		t.Fatalf("errors %d warnings %d, want 1 and 4", r.Errors, r.Warnings)
	}
	want := map[string]int{"shadowed-tag": 1, "unbound-tag": 1, "undeclared-write": 1, "ld-multi-coil": 1}
	if !reflect.DeepEqual(r.WarningIDs, want) {
		t.Errorf("ids %v, want %v", r.WarningIDs, want)
	}
	if d := r.Diagnostics[0]; d.File != "tank.ld" || d.Line != 12 || d.Severity != "error" {
		t.Errorf("first diagnostic %+v", d)
	}

	clean := ParseCheck("naut check: 2 file(s), 0 with errors\n", 0)
	if clean.Errors != 0 || clean.Warnings != 0 || clean.WarningIDs != nil {
		t.Errorf("clean output parsed as %+v", clean)
	}

	// A failure with no positioned line still counts.
	broken := ParseCheck("naut check: yaml: line 3: mapping values are not allowed\n", 1)
	if broken.Errors != 1 {
		t.Errorf("unpositioned failure: errors = %d, want 1", broken.Errors)
	}
}

func TestWarningID(t *testing.T) {
	cases := map[string]string{
		"ld-multi-coil: Horn has three writers":              "ld-multi-coil",
		"Horn has three writers [ld.multi-coil]":             "ld.multi-coil",
		"empty chart — no PROGRAM yet; open it as a diagram": "empty-chart",
		`rung "fill" has 9 elements in series — split it`:    "rung-has-elements-in-series",
	}
	for msg, want := range cases {
		if got := WarningID(msg); got != want {
			t.Errorf("WarningID(%q) = %q, want %q", msg, got, want)
		}
	}
}

func TestRequirements(t *testing.T) {
	for name, want := range map[string][]string{
		"R5.2 R9 Auto pumps stay stopped": {"R5.2", "R9"},
		"R1.1 a pump in Off":              {"R1.1"},
		"a test with no ID":               nil,
		"R3 then R4 later in the name":    {"R3"},
		"Rx is not an ID":                 nil,
		// One grammar with naut check (reqs.Cited): two levels, from 1.
		"R1.2.3 three levels": nil,
		"R01 leading zero":    nil,
	} {
		if got := RequirementIDs(name); !reflect.DeepEqual(got, want) {
			t.Errorf("RequirementIDs(%q) = %v, want %v", name, got, want)
		}
	}
	got := Requirements(TestResult{
		Names:    []string{"R1 a", "R1 R2 b", "R2 c", "untagged"},
		Failures: []string{"R1 R2 b"},
	})
	want := map[string]ReqResult{"R1": {Passed: 1, Total: 2}, "R2": {Passed: 1, Total: 2}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Requirements = %v, want %v", got, want)
	}
	if Requirements(TestResult{Names: []string{"plain"}}) != nil {
		t.Error("a suite with no IDs should give nil")
	}
	ids := []string{"R10", "R2.1", "R2", "R1.10", "R1.2"}
	sort.Slice(ids, func(i, j int) bool { return reqLess(ids[i], ids[j]) })
	if want := []string{"R1.2", "R1.10", "R2", "R2.1", "R10"}; !reflect.DeepEqual(ids, want) {
		t.Errorf("reqLess order %v, want %v", ids, want)
	}
}

func TestParseTestJSON(t *testing.T) {
	out := `{"suite":"h_test.yaml","name":"a","line":3,"passed":true,"scans":5,"elapsedMs":500}
{"suite":"h_test.yaml","name":"b","line":9,"passed":false,"scans":5,"failure":{"step":1},"elapsedMs":500}
not json
{"type":"requirement","requirement":"R4.2","status":"failed","tests":2,"ran":2,"failed":1}
`
	// naut test --json ends with one event per requirement (requirements.md
	// §5): no name key, so it is not a test.
	r := ParseTestJSON(out)
	if r.Total != 2 || r.Passed != 1 || !reflect.DeepEqual(r.Failures, []string{"b"}) || !reflect.DeepEqual(r.Names, []string{"a", "b"}) {
		t.Errorf("got %+v", r)
	}
}

// buildNaut builds the naut CLI once for the end-to-end scoring tests.
func buildNaut(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("builds naut; skipped with -short")
	}
	bin := filepath.Join(t.TempDir(), "naut")
	cmd := exec.Command("go", "build", "-o", bin, "github.com/joyautomation/nautilus/cmd/naut")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build naut: %v\n%s", err, out)
	}
	return bin
}

// The scorer, end to end: every reference solution is Good, and a known
// mistake in each part of the verdict is caught.
func TestScoreReferencesAndMutants(t *testing.T) {
	naut := buildNaut(t)
	s := &Scorer{Naut: naut}
	tasks, err := LoadTasks("tasks", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range tasks {
		sc, err := s.ScoreProject(filepath.Join(task.Dir, "reference"), task)
		if err != nil {
			t.Fatal(err)
		}
		if !sc.Verdict.Good {
			t.Errorf("%s reference: %v (check %+v, hidden %+v)", task.ID, sc.Verdict.Reasons, sc.Check, sc.Hidden)
		}
	}

	byID := map[string]*Task{}
	for _, task := range tasks {
		byID[task.ID] = task
	}
	mutants := []struct {
		name, task, file, old, new string
		want                       Verdict
	}{
		{"motor without its seal-in", "motor-seal-in", "motor.ld",
			"[ StartPB | Motor_Run ] StopPB", "StartPB StopPB",
			Verdict{Clean: true, Structured: true}},
		{"tank with a 3 s high-high delay", "tank-fill", "tank.ld",
			"T#2S", "T#3S",
			Verdict{Clean: true, Structured: true}},
		{"pid acting the wrong way", "analog-pid", "heater.fbd",
			"DIRECT := FALSE", "DIRECT := TRUE",
			Verdict{Clean: true, Structured: true}},
		{"traffic light with a 25 s green", "traffic-light", "traffic.ld",
			"LT(cycTmr.ET, T#20S)", "LT(cycTmr.ET, T#25S)",
			Verdict{Clean: true, Structured: true}},
		{"conveyor jam that never latches", "conveyor-fbd", "conveyor.fbd",
			"JamAlm := AND(OR(jamTmr.Q, JamAlm), NOT resetOk)", "JamAlm := jamTmr.Q",
			Verdict{Clean: true, Structured: true}},
		{"totalizer counting levels, not edges", "totalizer-st", "dosing.st",
			"IF pulseEdge.Q THEN", "IF FT201_Pulse THEN",
			Verdict{Clean: true, Structured: true}},
		{"batch whose transitions test a step number", "batch-sfc", "batch.sfc",
			"TRANSITION t_start FROM Idle TO Fill := StartPB;", "TRANSITION t_start FROM Idle TO Fill := StartPB OR BatchCount = 99;\n  END_TRANSITION\n  TRANSITION t_odd FROM Idle TO Fill := BatchCount = 98;",
			Verdict{Correct: true, Clean: true}},
		{"booster without lead alternation", "booster-station", "duty.ld",
			"-AnyAutoRun { LeadPump := 3 - LeadPump }", "-AnyAutoRun { LeadPump := LeadPump }",
			Verdict{Clean: true, Structured: true}},
		{"booster pump in Hand stopped by the pressure trips", "booster-station", "lib/pump.ld",
			"Hand /Auto EstopOk", "Hand /Auto EstopOk Auto",
			Verdict{Clean: true, Structured: true}},
		{"motor with a check warning", "motor-seal-in", "nautilus.yaml",
			"  - program: motor.ld", "  - name: motor\n    program: motor.ld",
			Verdict{Correct: true, Structured: true}},
		{"motor written in ST", "motor-seal-in", "nautilus.yaml",
			"program: motor.ld", "program: motor.st",
			Verdict{}},
	}
	for _, m := range mutants {
		task := byID[m.task]
		dir := t.TempDir()
		if err := copyProject(filepath.Join(task.Dir, "reference"), dir); err != nil {
			t.Fatal(err)
		}
		if m.name == "motor written in ST" {
			st := "PROGRAM Motor\nIF OL_Trip THEN Motor_Fault := TRUE; END_IF;\nIF ResetPB AND NOT OL_Trip THEN Motor_Fault := FALSE; END_IF;\n" +
				"Motor_Run := (StartPB OR Motor_Run) AND StopPB AND NOT OL_Trip AND NOT Motor_Fault;\nEND_PROGRAM\n"
			if err := os.WriteFile(filepath.Join(dir, "motor.st"), []byte(st), 0o644); err != nil {
				t.Fatal(err)
			}
			os.Remove(filepath.Join(dir, "motor.ld"))
		}
		p := filepath.Join(dir, m.file)
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), m.old) {
			t.Fatalf("%s: %q not in %s", m.name, m.old, m.file)
		}
		if err := os.WriteFile(p, []byte(strings.Replace(string(raw), m.old, m.new, 1)), 0o644); err != nil {
			t.Fatal(err)
		}
		sc, err := s.ScoreProject(dir, task)
		if err != nil {
			t.Fatal(err)
		}
		got := sc.Verdict
		got.Reasons = nil
		if m.name == "motor written in ST" {
			// Correct behaviour, wrong language: only the language fails it.
			if got.Correct || got.Good || len(sc.MissingLanguages) != 1 || sc.Hidden.Passed != sc.Hidden.Total {
				t.Errorf("%s: %+v missing %v hidden %+v", m.name, sc.Verdict, sc.MissingLanguages, sc.Hidden)
			}
			continue
		}
		if !reflect.DeepEqual(got, m.want) {
			t.Errorf("%s: got %+v, want %+v (reasons %v)", m.name, got, m.want, sc.Verdict.Reasons)
		}
	}
}

// AGENTS.md is the harness's file, so its agents-md warning is not the
// agent's: it leaves the count, the IDs and the diagnostics, and any other
// warning stays.
func TestHarnessWarningsDropped(t *testing.T) {
	out := "nautilus.yaml: warning: AGENTS.md: it is an older naut's guidance with edits inside it, so naut cannot tell its text from yours — move your own notes above or below the nautilus text, then run naut agents -force\n" +
		"main.st:4:3: warning: variable \"x\" is never used\n" +
		"naut check: 4 file(s), 0 with errors, 2 warning(s)\n"
	raw := ParseCheck(out, 0)
	if raw.WarningIDs["agents-md"] != 1 {
		t.Fatalf("the fixture no longer parses as agents-md: %v", raw.WarningIDs)
	}
	got := withoutHarnessWarnings(raw)
	if got.Warnings != 1 || got.WarningIDs["agents-md"] != 0 || len(got.WarningIDs) != 1 || len(got.Diagnostics) != 1 {
		t.Errorf("got %d warnings, ids %v, %d diagnostics; want only the unused variable", got.Warnings, got.WarningIDs, len(got.Diagnostics))
	}
	only := withoutHarnessWarnings(ParseCheck(strings.SplitAfter(out, "\n")[0], 0))
	if only.Warnings != 0 || only.WarningIDs != nil || len(only.Diagnostics) != 0 {
		t.Errorf("agents-md alone: %+v; want a clean check", only)
	}
}

// `naut check --json`: info lines are neither errors nor warnings (a plant
// project prints some without a position, which the text form reads as
// errors), and a warning keeps its own ID.
func TestParseCheckJSON(t *testing.T) {
	out := `{"schema":1,"errors":0,"warnings":1,"infos":2,"diagnostics":[
	 {"file":"nautilus.yaml","severity":"info","id":"hmi/pages","message":"hmi: 9 pages"},
	 {"file":"io.yaml","line":16,"severity":"warning","id":"IO010","message":"nothing reads it"},
	 {"file":"nautilus.yaml","severity":"info","id":"plant","message":"plant: 5 pieces of equipment"}]}`
	r := ParseCheck(out, 0)
	if r.Errors != 0 || r.Warnings != 1 || r.WarningIDs["IO010"] != 1 || len(r.Diagnostics) != 1 {
		t.Errorf("%+v", r)
	}
	bad := ParseCheck(`{"schema":1,"errors":1,"diagnostics":[{"file":"io.yaml","line":3,"severity":"error","id":"IO005","message":"x"}]}`, 1)
	if bad.Errors != 1 || bad.Diagnostics[0].ID != "IO005" {
		t.Errorf("%+v", bad)
	}
	if text := ParseCheck("main.st:3:1: warning: shadows the project tag X\n", 0); text.Warnings != 1 {
		t.Errorf("the text form no longer parses: %+v", text)
	}
}

// The sandbox leaves zero-byte placeholders (package.json, .env, ...) in the
// project; they must not make a plant project fail its check, and a
// package.json with content is the agent's own and stays.
func TestPlaceholdersAreNotTheAgents(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"package.json", ".env", "yarn.lock"} {
		os.WriteFile(filepath.Join(dir, n), nil, 0o644)
	}
	os.WriteFile(filepath.Join(dir, "bunfig.toml"), []byte("x"), 0o644)
	got, cleanup, err := withoutPlaceholders(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if got == dir {
		t.Fatal("no copy was made")
	}
	for _, n := range []string{"package.json", ".env", "yarn.lock"} {
		if _, err := os.Stat(filepath.Join(got, n)); err == nil {
			t.Errorf("%s kept in the check copy", n)
		}
		if _, err := os.Stat(filepath.Join(dir, n)); err != nil {
			t.Errorf("%s removed from the project itself", n)
		}
	}
	if _, err := os.Stat(filepath.Join(got, "bunfig.toml")); err != nil {
		t.Error("a file with content was dropped")
	}
	clean := t.TempDir()
	if g, c, _ := withoutPlaceholders(clean); g != clean {
		t.Error("a project with no placeholder was copied")
	} else {
		c()
	}
	if !harnessWarnings["agents/stale"] {
		t.Error("the agents/stale harness warning is not dropped")
	}
}

// End to end: the plant reference stays Good with the sandbox's empty files
// in its root, and without the strip it would not.
func TestPlantReferenceWithPlaceholders(t *testing.T) {
	task, err := LoadTask("tasks/booster-station-drawing")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := copyProject(filepath.Join(task.Dir, "reference"), dir); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"package.json", ".env", "bunfig.toml"} {
		os.WriteFile(filepath.Join(dir, n), nil, 0o644)
	}
	sc, err := (&Scorer{Naut: buildNaut(t)}).ScoreProject(dir, task)
	if err != nil {
		t.Fatal(err)
	}
	if !sc.Verdict.Good {
		t.Errorf("%v (check %+v)", sc.Verdict.Reasons, sc.Check)
	}
}
