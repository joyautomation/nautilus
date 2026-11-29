package main

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joyautomation/nautilus/runtime"
)

// The write-back of an instance's retained memory member (#1458 slice 6):
// into the instance's set:, never the TYPE. A set: value is replaced in
// place; a member whose initial value is the TYPE's gets a set: entry, in
// the instance's set: mapping or a new one, each instance once however many
// of its members move; every other byte stays.

const memberManifest = `name: x
tasks:
  - program: main.st
wiring-files: [plant.yaml]
retain: {}
wirings:
  - type: Pump
    members:
      Running: { memory: initial }
instances:
  # the lift pumps
  - { name: P101, type: Pump }
  - { name: P102, type: Pump, set: { SpeedSP: 40.0 } }   # tuned
  - name: P103
    type: Pump
    set:
      Lim:
        Hi: 90
  - name: P104   # spare
    type: Pump
`

const memberWiringFile = `instances:
  - { name: P201, type: Pump, set: {} }
`

const memberTypes = `TYPE Lim : STRUCT
  Hi : REAL := 95.0;
  Lo : REAL := 5.0;
END_STRUCT; END_TYPE
TYPE Pump : STRUCT
  Running : BOOL;
  SpeedSP : REAL := 50.0;
  Lim     : Lim;
  Levels  : ARRAY[1..2] OF INT;
END_STRUCT; END_TYPE
`

func memberFiles() map[string]string {
	return map[string]string{
		"nautilus.yaml": memberManifest,
		"plant.yaml":    memberWiringFile,
		"types.st":      memberTypes,
		"main.st":       "PROGRAM main\nEND_PROGRAM\n",
	}
}

func TestParamPlanMemberSet(t *testing.T) {
	plan := planFor(t, memberFiles(),
		pp("P101.SpeedSP", 50.0, 45.0), // TYPE's: a new set: on a flow item
		pp("P101.Lim.Lo", 5.0, 6.0),    // the same instance: one set:
		pp("P102.SpeedSP", 40.0, 42.5), // in place
		pp("P103.Lim.Hi", 90, 85),      // in place, nested
		pp("P103.Lim.Lo", 5.0, 4.0),    // added to a block set:
		pp("P104.SpeedSP", 50.0, 55.0), // a new set: on a block item
		pp("P201.Levels[2]", 0, 3),     // a wiring file's {} set:
	)
	if len(plan.Unwritable) != 0 {
		t.Fatalf("unwritable: %+v", plan.Unwritable)
	}
	got := map[string]string{}
	for _, f := range plan.Files {
		got[f.path] = f.run
	}
	want := strings.NewReplacer(
		"  - { name: P101, type: Pump }\n", "  - { set: { SpeedSP: 45, Lim.Lo: 6 }, name: P101, type: Pump }\n",
		"set: { SpeedSP: 40.0 } }", "set: { SpeedSP: 42.5 } }",
		"      Lim:\n        Hi: 90\n", "      Lim.Lo: 4\n      Lim:\n        Hi: 85\n",
		"  - name: P104   # spare\n", "  - name: P104   # spare\n    set: { SpeedSP: 55 }\n",
	).Replace(memberManifest)
	// The block set: gets its new entry first, at the entries' indent.
	if got["nautilus.yaml"] != want {
		t.Errorf("manifest:\n%s\nwant:\n%s", got["nautilus.yaml"], want)
	}
	if got["plant.yaml"] != "instances:\n  - { name: P201, type: Pump, set: {\"Levels[2]\": 3} }\n" {
		t.Errorf("wiring file:\n%q", got["plant.yaml"])
	}
	if len(plan.Written) != 7 || len(plan.Lines) != 7 {
		t.Errorf("written %v, lines %v", plan.Written, plan.Lines)
	}
}

// What the edit cannot do is left as drift, with why.
func TestParamPlanMemberUnwritable(t *testing.T) {
	files := memberFiles()
	files["nautilus.yaml"] = strings.NewReplacer(
		"set: { SpeedSP: 40.0 }", "set: { SpeedSP: 41.0, Levels: [1, 2] }",
		"  - { name: P101, type: Pump }", "  - &p1 { name: P101, type: Pump }",
		"  - name: P104   # spare\n    type: Pump\n", "  - name: P104   # spare\n    type: Pump\n    set:\n",
	).Replace(memberManifest)
	tm := pp("P102.Delay", 5000, 3000)
	tm.Manual = "a TIME member is not pulled or reset by naut params yet"
	plan := planFor(t, files,
		pp("P102.SpeedSP", 40.0, 42.5), // the repo moved: 41 is not what it started with
		pp("P102.Levels[1]", 1, 7),     // set whole as a list
		pp("P999.SpeedSP", 50.0, 1.0),  // no such instance written
		tm,                             // a type the tools do not write
		pp("P101.SpeedSP", 50.0, 45.0), // an anchored item
		pp("P104.SpeedSP", 50.0, 45.0), // an empty set: (null), no mapping to add to
		pp("P201.SpeedSP", 50.0, 45.0), // fine: the others do not stop it
	)
	why := map[string]string{}
	for _, u := range plan.Unwritable {
		why[u.Name] = u.Why
	}
	for n, w := range map[string]string{
		"P102.SpeedSP":   "the repo moved since",
		"P102.Levels[1]": "set: gives Levels whole",
		"P999.SpeedSP":   "its instance P999 is not written",
		"P102.Delay":     "not pulled or reset by naut params yet",
		"P101.SpeedSP":   "an anchor, an alias or a merge key",
		"P104.SpeedSP":   "is not a mapping",
	} {
		if !strings.Contains(why[n], w) {
			t.Errorf("%s: %q, want %q", n, why[n], w)
		}
	}
	if len(plan.Files) != 1 || plan.Files[0].path != "plant.yaml" || !strings.Contains(plan.Files[0].run, "set: {SpeedSP: 45}") {
		t.Errorf("files written: %+v, want only P201's set:", plan.Files)
	}
}

// A flow mapping that ends in a comma still takes an entry: it goes in
// after the opening brace, so nothing inside is scanned.
func TestParamPlanMemberTrailingComma(t *testing.T) {
	files := memberFiles()
	files["nautilus.yaml"] = strings.NewReplacer(
		"  - { name: P101, type: Pump }", "  - { name: P101, type: Pump, }",
		"set: { SpeedSP: 40.0 }", "set: { SpeedSP: 40.0, }",
	).Replace(memberManifest)
	plan := planFor(t, files, pp("P101.SpeedSP", 50.0, 45.0), pp("P102.Lim.Lo", 5.0, 6.0))
	if len(plan.Files) != 1 || !strings.Contains(plan.Files[0].run, "  - { set: { SpeedSP: 45 }, name: P101, type: Pump, }") ||
		!strings.Contains(plan.Files[0].run, "set: { Lim.Lo: 6, SpeedSP: 40.0, }") {
		t.Fatalf("files %+v, unwritable %+v", plan.Files, plan.Unwritable)
	}
}

// A planned write that would not read back is no write at all.
func TestParamPlanMemberReadsBack(t *testing.T) {
	plan := planFor(t, memberFiles(), runtime.Parameter{Name: "P101.SpeedSP", Init: 50.0, Value: 45.0, State: runtime.ParamPlantAhead})
	if len(plan.Files) != 1 || !strings.Contains(plan.Files[0].run, "{ set: { SpeedSP: 45 }, name: P101") {
		t.Fatalf("files %+v", plan.Files)
	}
}

// The read-back is the last line: files that do not say what the plan
// meant are refused, a member that reads back is not.
func TestVerifyMemberSets(t *testing.T) {
	fsys := fstest.MapFS{}
	for p, s := range memberFiles() {
		fsys[p] = &fstest.MapFile{Data: []byte(s)}
	}
	if err := verifyMemberSets(fsys, "nautilus.yaml", nil, map[string]any{"P102.SpeedSP": 40.0, "P103.Lim.Hi": 90}); err != nil {
		t.Errorf("values the files hold: %v", err)
	}
	for _, w := range []map[string]any{{"P102.SpeedSP": 41.0}, {"P101.SpeedSP": 50.0}, {"P201.Levels[2]": 3}} {
		if err := verifyMemberSets(fsys, "nautilus.yaml", nil, w); err == nil || !strings.Contains(err.Error(), "does not read back") {
			t.Errorf("%v: err %v, want a refusal", w, err)
		}
	}
}

// An instance whose set: holds an anchor or an alias anywhere is left alone:
// an edit there would change another instance's too (Fable on #1527). A
// quote in a neighbour's plain scalar does not misplace an insert.
func TestParamPlanMemberNestedAnchorAndQuotes(t *testing.T) {
	files := memberFiles()
	files["nautilus.yaml"] = strings.NewReplacer(
		"  - { name: P101, type: Pump }", "  - { name: P101, type: Pump, desc: Bob's pump }",
		"set: { SpeedSP: 40.0 } }", "set: { SpeedSP: 40.0 }, desc: Al's pump }",
		"      Lim:\n        Hi: 90\n", "      Lim: &L\n        Hi: 90\n  - { name: P105, type: Pump, set: { Lim: *L } }\n",
	).Replace(memberManifest)
	plan := planFor(t, files, pp("P103.Lim.Hi", 90, 85), pp("P101.SpeedSP", 50.0, 45.0))
	if len(plan.Unwritable) != 1 || plan.Unwritable[0].Name != "P103.Lim.Hi" || !strings.Contains(plan.Unwritable[0].Why, "an anchor, an alias or a merge key") {
		t.Errorf("unwritable %+v, want P103.Lim.Hi refused for its anchor", plan.Unwritable)
	}
	if len(plan.Files) != 1 || !strings.Contains(plan.Files[0].run, "  - { set: { SpeedSP: 45 }, name: P101, type: Pump, desc: Bob's pump }") || !strings.Contains(plan.Files[0].run, "        Hi: 90\n") {
		t.Errorf("files %+v", plan.Files)
	}
}

// A member edit that does not read back leaves the members for a hand edit,
// with why, and every other parameter still goes.
func TestParamPlanMemberFailureLeavesTheRest(t *testing.T) {
	old := setEntry
	setEntry = func(key, val string) string { return key + ": [" + val } // broken YAML
	t.Cleanup(func() { setEntry = old })
	files := memberFiles()
	files["nautilus.yaml"] = strings.Replace(memberManifest, "retain: {}\n", "retain: {}\ntags:\n  - { name: SP, role: setpoint, init: 65 }\n", 1)
	plan := planFor(t, files, pp("P101.SpeedSP", 50.0, 45.0), pp("SP", 65, 70))
	if len(plan.Unwritable) != 1 || plan.Unwritable[0].Name != "P101.SpeedSP" || !strings.Contains(plan.Unwritable[0].Why, "would not read back") {
		t.Errorf("unwritable %+v", plan.Unwritable)
	}
	if len(plan.Files) != 1 || !strings.Contains(plan.Files[0].run, "init: 70 }") || strings.Contains(plan.Files[0].run, "SpeedSP: [") {
		t.Errorf("files %+v", plan.Files)
	}
}
