package main

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/internal/eqtemplate"
	"github.com/joyautomation/nautilus/internal/project"
)

// newMinimal is `naut new --template minimal` in a temporary directory.
func newMinimal(t *testing.T) string {
	t.Helper()
	t.Chdir(t.TempDir())
	if code := quietly(func() int { return runNew([]string{"plant", "--template", "minimal"}) }); code != 0 {
		t.Fatalf("naut new: exit %d", code)
	}
	dir, err := filepath.Abs("plant")
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func readProjectFile(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func writeProjectFile(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func addPump(t *testing.T, dir string, args ...string) (string, int) {
	t.Helper()
	return capture(t, func() int { return runEquipment(append([]string{"add", "Pump", dir}, args...)) })
}

func checkAndTest(t *testing.T, dir string) (check string, checkCode int, test string, testCode int) {
	t.Helper()
	check, checkCode = capture(t, func() int { return runCheck([]string{"-render=false", dir}) })
	test, testCode = capture(t, func() int { return runTest([]string{dir}) })
	return
}

// The contactor-started motor is a kind of Motor: beside a drive's motor and
// a pump it checks clean and passes its test, and all three hang on the one
// start and stop block.
func TestEquipmentAddMotorDOL(t *testing.T) {
	dir := newMinimal(t)
	for _, args := range [][]string{{"add", "Pump", dir}, {"add", "Motor", dir}, {"add", "motor", dir, "--kind", "DOL"}} {
		if out, code := capture(t, func() int { return runEquipment(args) }); code != 0 {
			t.Fatalf("%v: exit %d\n%s", args, code, out)
		}
	}
	if m := readProjectFile(t, dir, "nautilus.yaml"); !strings.Contains(m, "name: M102, role: state, type: DOLMotor }") {
		t.Fatalf("no DOL motor tag\n%s", m)
	}
	check, cc, test, tc := checkAndTest(t, dir)
	if cc != 0 || strings.Contains(check, "warning:") {
		t.Errorf("check: exit %d\n%s", cc, check)
	}
	tested := []string{"P101 starts, trips and alarms", "M101 starts, follows its speed, trips and alarms", "M102 starts, trips and alarms"}
	for _, want := range tested {
		if tc != 0 || !strings.Contains(test, want) {
			t.Errorf("test (%s): exit %d\n%s", want, tc, test)
		}
	}
	// the block they share is what notices a fail to run
	lib := readProjectFile(t, dir, "lib/EquipmentStartStop.st")
	broken := strings.Replace(lib, "    FailToRun := TRUE;\n", "    FailToRun := FailToRun;\n", 1)
	if broken == lib {
		t.Fatal("nothing to break in lib/EquipmentStartStop.st")
	}
	writeProjectFile(t, dir, "lib/EquipmentStartStop.st", broken)
	writeProjectFile(t, dir, "stuck_test.yaml", `tests:
  - name: each notices a motor that does not run
    suspend: [ P101_sim, M101_sim, M102_sim ]
    steps:
      - given: { P101.Auto: true, P101.AutoRun: true, M101.Auto: true, M101.AutoRun: true, M102.Auto: true, M102.AutoRun: true }
        advance: 8s
        expect: { P101.FailToRun: true }
  - name: M101 notices
    suspend: [ M101_sim ]
    steps:
      - given: { M101.Auto: true, M101.AutoRun: true }
        advance: 8s
        expect: { M101.FailToRun: true }
  - name: M102 notices
    suspend: [ M102_sim ]
    steps:
      - given: { M102.Auto: true, M102.AutoRun: true }
        advance: 8s
        expect: { M102.FailToRun: true }
`)
	out, code := capture(t, func() int { return runTest([]string{dir}) })
	for _, want := range []string{"P101.FailToRun", "M101.FailToRun", "M102.FailToRun"} {
		if code == 0 || !strings.Contains(out, want) {
			t.Errorf("%s still noticed with the shared block broken: exit %d\n%s", want, code, out)
		}
	}
}

// A project whose pump is from before the block was shared keeps it, gains no
// shared block, and can still add another pump beside a block of its own that
// happens to be called StartStop.
func TestEquipmentAddKeepsOwnLogic(t *testing.T) {
	dir := newMinimal(t)
	if out, code := addPump(t, dir); code != 0 {
		t.Fatalf("add: %d\n%s", code, out)
	}
	writeProjectFile(t, dir, "lib/Pump.st", strings.Replace(readProjectFile(t, dir, "lib/Pump.st"), "run : EquipmentStartStop;", "run : PumpRun;", 1)+
		"\n"+strings.Replace(readProjectFile(t, dir, "lib/EquipmentStartStop.st"), "FUNCTION_BLOCK EquipmentStartStop", "FUNCTION_BLOCK PumpRun", 1))
	if err := os.Remove(filepath.Join(dir, "lib", "EquipmentStartStop.st")); err != nil {
		t.Fatal(err)
	}
	out, code := addPump(t, dir)
	if code != 0 || strings.Contains(out, "added lib/EquipmentStartStop.st") {
		t.Errorf("exit %d\n%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "lib", "EquipmentStartStop.st")); err == nil {
		t.Error("a shared block nothing calls was added")
	}
}

func TestEquipmentAddKindRefusals(t *testing.T) {
	dir := newMinimal(t)
	before := readProjectFile(t, dir, "nautilus.yaml")
	for _, c := range []struct {
		args []string
		says string
	}{
		{[]string{"add", "Motor", dir, "--kind", "vfd"}, `the Motor template has no kind "vfd" (there is dol)`},
		{[]string{"add", "Valve", dir, "--kind", "dol"}, "the Valve template has no kinds"},
		{[]string{"add", "DOLMotor", dir}, `no equipment template "DOLMotor"`},
		{[]string{"add", "Motor", dir, "--kind", "dol", "--id", "EquipmentStartStop"}, "a name the DOLMotor template declares"},
	} {
		if out, code := captureStderr(t, func() int { return runEquipment(c.args) }); code != 1 || !strings.Contains(out, c.says) {
			t.Errorf("%v: exit %d, want %q\n%s", c.args[1:], code, c.says, out)
		}
	}
	if after := readProjectFile(t, dir, "nautilus.yaml"); after != before {
		t.Errorf("a refusal wrote the manifest\n%s", after)
	}
}

// A base: that names the type itself, or a kind, is ignored and warned of; the
// warning can be switched off in the manifest or, with a reason, in the file.
func TestCheckAssetBase(t *testing.T) {
	dir := newMinimal(t)
	if out, code := capture(t, func() int { return runEquipment([]string{"add", "Motor", dir, "--kind", "dol"}) }); code != 0 {
		t.Fatalf("add: exit %d\n%s", code, out)
	}
	const file = "asset-types/DOLMotor.asset.yaml"
	asset := readProjectFile(t, dir, file)
	manifest := readProjectFile(t, dir, "nautilus.yaml")
	check := func() string {
		out, _ := capture(t, func() int { return runCheck([]string{"-render=false", dir}) })
		return out
	}
	writeProjectFile(t, dir, file, strings.Replace(asset, "base: Motor", "base: dolmotor", 1))
	if out := check(); !strings.Contains(out, "plant/asset-base") || !strings.Contains(out, "names itself") {
		t.Errorf("self base:\n%s", out)
	}
	writeProjectFile(t, dir, "asset-types/Motor.asset.yaml", "type: Motor\nbase: Machine\nreadings:\n  - { tag: \"{tag}\", label: Running }\n")
	writeProjectFile(t, dir, file, asset)
	chained := check()
	if !strings.Contains(chained, "plant/asset-base") || !strings.Contains(chained, "has a base: of its own") {
		t.Errorf("chained base:\n%s", chained)
	}
	writeProjectFile(t, dir, file, "# (* @allow plant/asset-base: a test *)\n"+asset)
	if out := check(); strings.Contains(out, "plant/asset-base") {
		t.Errorf("@allow with a reason:\n%s", out)
	}
	writeProjectFile(t, dir, file, "# (* @allow plant/asset-base *)\n"+asset)
	if out := check(); strings.Contains(out, "warning: asset type DOLMotor") || !strings.Contains(out, "lint/allow-no-reason") {
		t.Errorf("@allow with none:\n%s", out)
	}
	writeProjectFile(t, dir, file, asset)
	writeProjectFile(t, dir, "nautilus.yaml", manifest+"check: { disable: [plant/asset-base] }\n")
	if out := check(); strings.Contains(out, "base: of its own") {
		t.Errorf("disabled:\n%s", out)
	}
}

// types: Motor styles a contactor-started motor in a project that has no
// Motor asset type file, and check says nothing against it.
func TestStyleReachesAKindWithoutItsBaseFile(t *testing.T) {
	dir := newMinimal(t)
	if out, code := capture(t, func() int { return runEquipment([]string{"add", "Motor", dir, "--kind", "dol"}) }); code != 0 {
		t.Fatalf("add: exit %d\n%s", code, out)
	}
	writeProjectFile(t, dir, "nautilus.yaml", readProjectFile(t, dir, "nautilus.yaml")+"style: style.yaml\n")
	writeProjectFile(t, dir, "style.yaml", "types: { Motor: { outline-width: 5 } }\n")
	out, code := capture(t, func() int { return runCheck([]string{"-render=false", dir}) })
	if code != 0 || strings.Contains(out, "warning:") {
		t.Errorf("check: exit %d\n%s", code, out)
	}
	proj, err := project.Load(project.DirFS(dir), project.ManifestName)
	if err != nil {
		t.Fatal(err)
	}
	data, err := styleData(proj, dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"bases":{"DOLMotor":"Motor"}`, `"m101":"DOLMotor"`, `"Motor":{"outline-width":5}`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("no %s in %s", want, data)
		}
	}
	if out, _ := capture(t, func() int { return runHMI([]string{"style", "--json", dir}) }); !strings.Contains(out, `"bases":{"DOLMotor":"Motor"}`) {
		t.Errorf("the editor's facts have no bases: %s", out)
	}
	// an option no motor has is still told of
	writeProjectFile(t, dir, "style.yaml", "types: { Motor: { spin: true } }\n")
	if out, _ := capture(t, func() int { return runCheck([]string{"-render=false", dir}) }); !strings.Contains(out, "spin is not one of its options") {
		t.Errorf("a wrong option on a base:\n%s", out)
	}
}

// A new project with equipment added passes check and its own test, which
// works it, faults it and sees the alarm, with nothing edited by hand.
func TestEquipmentAddEachTemplate(t *testing.T) {
	for _, c := range []struct{ typ, id, tested string }{
		{"Pump", "P101", "P101 starts, trips and alarms"},
		{"Valve", "XV101", "XV101 fails to open, closes and alarms"},
		{"Motor", "M101", "M101 starts, follows its speed, trips and alarms"},
		{"Loop", "FIC101", "FIC101 changes between manual and auto without a bump"},
		{"Conveyor", "CV101", "CV101 stays stopped in auto until a trip is reset"},
		{"Tank", "TK101", "TK101 high alarms, with their deadband"},
	} {
		t.Run(c.typ, func(t *testing.T) { addCheckAndBreakAlarm(t, c.typ, c.id, c.tested) })
	}
	// kinds: TestEquipmentAddMotorDOL, TestEquipmentAddPeristaltic, TestEquipmentAddVFDPump, TestEquipmentAddGrinder, TestEquipmentAddPD
	if len(eqtemplate.Names()) != 6 || len(eqtemplate.All()) != 11 {
		t.Errorf("a template or a kind has no case here: %v", eqtemplate.All())
	}
}

func addCheckAndBreakAlarm(t *testing.T, typ, id, tested string) {
	dir := newMinimal(t)
	before := readProjectFile(t, dir, "nautilus.yaml")
	out, code := capture(t, func() int { return runEquipment([]string{"add", typ, dir}) })
	if code != 0 {
		t.Fatalf("add: exit %d\n%s", code, out)
	}
	after := readProjectFile(t, dir, "nautilus.yaml")
	// every line that was there still is, in order
	rest := after
	for _, line := range strings.Split(before, "\n") {
		i := strings.Index(rest, line+"\n")
		if line != "" && i < 0 {
			t.Fatalf("the manifest lost or moved %q\n%s", line, after)
		}
		if i >= 0 {
			rest = rest[i+len(line)+1:]
		}
	}
	for _, want := range []string{"nautilus.yaml: { name: " + id + ", role: state, type: " + typ + " }", "nautilus.yaml: alarms: {}", "added " + strings.ToLower(id) + "_test.yaml"} {
		if !strings.Contains(out, want) {
			t.Errorf("add did not say %q\n%s", want, out)
		}
	}
	check, cc, test, tc := checkAndTest(t, dir)
	if cc != 0 || strings.Contains(check, "warning:") {
		t.Errorf("check: exit %d\n%s", cc, check)
	}
	if tc != 0 || !strings.Contains(test, tested) {
		t.Errorf("test: exit %d\n%s", tc, test)
	}

	// without the type's alarm the test has nothing to see
	asset := readProjectFile(t, dir, "asset-types/"+typ+".asset.yaml")
	head, _, ok := strings.Cut(asset, "alarms:\n")
	if !ok {
		t.Fatal("the asset type declares no alarms")
	}
	writeProjectFile(t, dir, "asset-types/"+typ+".asset.yaml", head)
	if _, _, test, tc := checkAndTest(t, dir); tc == 0 {
		t.Errorf("the test passes with no alarm rule\n%s", test)
	}
}

func TestEquipmentAddSecondAndRefusals(t *testing.T) {
	dir := newMinimal(t)
	if out, code := addPump(t, dir); code != 0 {
		t.Fatalf("add: %d\n%s", code, out)
	}
	// the project's edit of a shared file stays
	lib := readProjectFile(t, dir, "lib/Pump.st") + "(* ours *)\n"
	writeProjectFile(t, dir, "lib/Pump.st", lib)
	out, code := addPump(t, dir)
	if code != 0 || !strings.Contains(out, "added p102.st") || !strings.Contains(out, "kept your lib/Pump.st") {
		t.Fatalf("second add: exit %d\n%s", code, out)
	}
	if readProjectFile(t, dir, "lib/Pump.st") != lib {
		t.Error("add replaced a file")
	}
	if check, cc, test, tc := checkAndTest(t, dir); cc != 0 || tc != 0 {
		t.Errorf("two pumps: check %d, test %d\n%s\n%s", cc, tc, check, test)
	}

	manifest := readProjectFile(t, dir, "nautilus.yaml")
	plantFile := readProjectFile(t, dir, "plant.yaml")
	for _, args := range [][]string{{"--id", "P101"}, {"--id", "p102"}, {"--id", "Setpoint"}, {"--id", "../x"}, {"--id", "1P"}} {
		if out, code := addPump(t, dir, args...); code == 0 {
			t.Errorf("%v was taken\n%s", args, out)
		}
	}
	if readProjectFile(t, dir, "nautilus.yaml") != manifest {
		t.Error("a refused add changed the manifest")
	}
	if readProjectFile(t, dir, "plant.yaml") != plantFile {
		t.Error("a refused add changed the plant file")
	}
	if _, err := os.Stat(filepath.Join(dir, "setpoint.st")); err == nil {
		t.Error("a refused add wrote files")
	}
}

// A manifest a command cannot add a line to is left alone and the rows are
// printed for the person to add.
func TestEquipmentAddFlowManifest(t *testing.T) {
	dir := newMinimal(t)
	m := strings.Replace(readProjectFile(t, dir, "nautilus.yaml"), "tasks:\n  - program: program.st\n    scan: 100ms\n", "tasks: [{ program: program.st, scan: 100ms }]\n", 1)
	writeProjectFile(t, dir, "nautilus.yaml", m)
	var out string
	stderr, code := captureStderr(t, func() int {
		var c int
		out, c = addPump(t, dir)
		return c
	})
	if code != 1 || readProjectFile(t, dir, "nautilus.yaml") != m {
		t.Fatalf("exit %d, and the manifest must be unchanged\n%s\n%s", code, out, stderr)
	}
	for _, want := range []string{"not a block list", "name: P101, role: state, type: Pump", "alarms: {}", "plant: plant.yaml"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("no %q in\n%s", want, stderr)
		}
	}
}

// Asset-type alarms with no alarms: section raise nothing, and check says so
// until the section is there or the file says why not.
func TestCheckPlantNoAlarmsSection(t *testing.T) {
	dir := newMinimal(t)
	if out, code := addPump(t, dir); code != 0 {
		t.Fatalf("add: %d\n%s", code, out)
	}
	m := strings.Replace(readProjectFile(t, dir, "nautilus.yaml"), "alarms: {}\n", "", 1)
	writeProjectFile(t, dir, "nautilus.yaml", m)
	check := func() string {
		out, code := capture(t, func() int { return runCheck([]string{"-render=false", dir}) })
		if code != 0 {
			t.Fatalf("check: exit %d\n%s", code, out)
		}
		return out
	}
	if out := check(); !strings.Contains(out, "plant/no-alarms") || !strings.Contains(out, "Pump.asset.yaml") {
		t.Errorf("no warning\n%s", out)
	}
	writeProjectFile(t, dir, "nautilus.yaml", m+"check: { disable: [plant/no-alarms] }\n")
	if out := check(); strings.Contains(out, "raised") {
		t.Errorf("check.disable did not silence it\n%s", out)
	}
	writeProjectFile(t, dir, "nautilus.yaml", m)
	asset := readProjectFile(t, dir, "asset-types/Pump.asset.yaml")
	writeProjectFile(t, dir, "asset-types/Pump.asset.yaml", "# (* @allow plant/no-alarms: a bench, nobody to alarm *)\n"+asset)
	if out := check(); strings.Contains(out, "warning:") {
		t.Errorf("@allow did not silence it\n%s", out)
	}
}

// snapshotFiles is every file of the project, by path.
func snapshotFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		out[filepath.ToSlash(rel)] = readProjectFile(t, dir, rel)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// An add that cannot finish writes nothing, so the same id works once the
// reason is gone.
func TestEquipmentAddAllOrNothing(t *testing.T) {
	const flow, block = "tasks: [{ program: program.st, scan: 100ms }]\n", "tasks:\n  - program: program.st\n    scan: 100ms\n"
	for name, c := range map[string]struct {
		file, body string // written first; "" body: the manifest's tasks in flow style
		args       []string
		want       string
	}{
		"flow manifest":         {want: "not a block list"},
		"alarms: null":          {file: "nautilus.yaml", body: "+alarms: ~\n", want: "cannot fill"},
		"a type of the name":    {file: "lib/ours.st", body: "TYPE\n  Pump : STRUCT\n    Hours : REAL;\n  END_STRUCT;\nEND_TYPE\n", want: "would not compile"},
		"id is the block":       {args: []string{"--id", "pumpcontrol"}, want: "keyword or a name"},
		"id is the type":        {args: []string{"--id", "PUMP"}, want: "keyword or a name"},
		"id is a keyword":       {args: []string{"--id", "retain"}, want: "keyword or a name"},
		"broken before the add": {file: "program.st", body: "PROGRAM Main\nnope := 1;\nEND_PROGRAM\n", want: "fix that first"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := newMinimal(t)
			m := readProjectFile(t, dir, "nautilus.yaml")
			if c.file != "" {
				if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(c.file)), 0o755); err != nil {
					t.Fatal(err)
				}
				body := c.body
				if more, ok := strings.CutPrefix(body, "+"); ok {
					body = m + more
				}
				writeProjectFile(t, dir, c.file, body)
			} else if c.args == nil {
				writeProjectFile(t, dir, "nautilus.yaml", strings.Replace(m, block, flow, 1))
			}
			before := snapshotFiles(t, dir)
			var out string
			stderr, code := captureStderr(t, func() int {
				var code int
				out, code = addPump(t, dir, c.args...)
				return code
			})
			if code != 1 || !strings.Contains(stderr, c.want) {
				t.Fatalf("exit %d, want %q\n%s\n%s", code, c.want, out, stderr)
			}
			if after := snapshotFiles(t, dir); !maps.Equal(before, after) {
				t.Fatalf("a refused add changed the project: %d files, then %d", len(before), len(after))
			}
			if name == "flow manifest" {
				writeProjectFile(t, dir, "nautilus.yaml", m)
				if out, code := addPump(t, dir, "--id", "P101"); code != 0 {
					t.Fatalf("the same id after the fix: exit %d\n%s", code, out)
				}
			}
		})
	}
}

// The project's asset type in other letters stays the only one.
func TestEquipmentAddKeepsAssetType(t *testing.T) {
	dir := newMinimal(t)
	if err := os.Mkdir(filepath.Join(dir, "asset-types"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeProjectFile(t, dir, "asset-types/pump.asset.yaml", "type: pump\nreadings: [{ tag: \"{tag}.Amps\" }]\n")
	out, code := addPump(t, dir)
	if code != 0 || !strings.Contains(out, "kept your asset-types/pump.asset.yaml") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if _, ok := snapshotFiles(t, dir)["asset-types/Pump.asset.yaml"]; ok {
		t.Error("a second asset type was added")
	}
	if check, code := capture(t, func() int { return runCheck([]string{"-render=false", dir}) }); code != 0 {
		t.Errorf("check: exit %d\n%s", code, check)
	}
}

// alarms: and plant: with no value are filled, not repeated.
func TestEquipmentAddBareKeys(t *testing.T) {
	dir := newMinimal(t)
	writeProjectFile(t, dir, "nautilus.yaml", readProjectFile(t, dir, "nautilus.yaml")+"alarms: # later\nplant:\n")
	if out, code := addPump(t, dir); code != 0 {
		t.Fatalf("add: exit %d\n%s", code, out)
	}
	m := readProjectFile(t, dir, "nautilus.yaml")
	if !strings.Contains(m, "\nalarms: {} # later\nplant: plant.yaml\n") {
		t.Errorf("manifest\n%s", m)
	}
	if check, cc, test, tc := checkAndTest(t, dir); cc != 0 || tc != 0 {
		t.Errorf("check %d, test %d\n%s\n%s", cc, tc, check, test)
	}
}

// A plant file that is there takes the row, keeping its mode and the rest.
func TestEquipmentAddKeepsPlantFile(t *testing.T) {
	dir := newMinimal(t)
	const ours = "# ours\nequipment:\n  - { id: Sump, tag: Setpoint } # keep\n"
	writeProjectFile(t, dir, "plant.yaml", ours)
	if err := os.Chmod(filepath.Join(dir, "plant.yaml"), 0o640); err != nil {
		t.Fatal(err)
	}
	writeProjectFile(t, dir, "nautilus.yaml", readProjectFile(t, dir, "nautilus.yaml")+"plant: plant.yaml\n")
	if out, code := addPump(t, dir); code != 0 {
		t.Fatalf("add: exit %d\n%s", code, out)
	}
	got := readProjectFile(t, dir, "plant.yaml")
	if !strings.HasPrefix(got, ours) || !strings.Contains(got, "id: P101, type: Pump") {
		t.Errorf("plant file\n%s", got)
	}
	if st, err := os.Stat(filepath.Join(dir, "plant.yaml")); err != nil || st.Mode().Perm() != 0o640 {
		t.Errorf("mode %v, %v", st.Mode(), err)
	}
}

// A held Start or Reset acts once: it neither restarts a tripped pump when
// the trip clears nor keeps clearing a fail-to-run.
func TestEquipmentAddHeldButtons(t *testing.T) {
	dir := newMinimal(t)
	if out, code := addPump(t, dir); code != 0 {
		t.Fatalf("add: exit %d\n%s", code, out)
	}
	writeProjectFile(t, dir, "held_test.yaml", `tests:
  - name: held start
    steps:
      - given: { P101.Start: true }
        advance: 2s
        expect: { P101.Running: true }
      - given: { P101.Tripped: true }
        advance: 1s
      - given: { P101.Tripped: false }
        advance: 2s
        expect: { P101.RunCmd: false, P101.Running: false }
  - name: held reset
    suspend: [ P101_sim ]
    steps:
      - given: { P101.Auto: true, P101.AutoRun: true, P101.Reset: true }
        advance: 12s
        expect: { P101.FailToRun: true, P101.RunCmd: false }
`)
	if out, code := capture(t, func() int { return runTest([]string{dir}) }); code != 0 || !strings.Contains(out, "held reset") {
		t.Errorf("exit %d\n%s", code, out)
	}
}

// A valve's travel time is the project's to set, on its tag: a slow valve is
// not alarmed before its time, and the default is ten seconds.
func TestEquipmentValveTravelTime(t *testing.T) {
	dir := newMinimal(t)
	if out, code := capture(t, func() int { return runEquipment([]string{"add", "Valve", dir}) }); code != 0 {
		t.Fatalf("add: exit %d\n%s", code, out)
	}
	stuck := func(before, after string) {
		writeProjectFile(t, dir, "travel_test.yaml", `tests:
  - name: a valve that never opens
    suspend: [ XV101_sim ]
    steps:
      - given: { XV101.ClosedFb: true, XV101.Auto: true, XV101.AutoOpen: true }
        advance: `+before+`
        expect: { XV101.FailToOpen: false }
      - advance: 2s
        expect: { XV101.FailToOpen: `+after+` }
`)
		if out, code := capture(t, func() int { return runTest([]string{dir}) }); code != 0 {
			t.Errorf("after %s: exit %d\n%s", before, code, out)
		}
	}
	stuck("9s", "true")
	manifest := readProjectFile(t, dir, "nautilus.yaml")
	slow := strings.Replace(manifest, "type: Valve }", "type: Valve, init: { TravelTime: T#90s } }", 1)
	if slow == manifest {
		t.Fatalf("no valve tag to set\n%s", manifest)
	}
	writeProjectFile(t, dir, "nautilus.yaml", slow)
	stuck("89s", "true")

	// the bench simulator keeps up with a fast valve
	fast := strings.Replace(manifest, "type: Valve }", "type: Valve, init: { TravelTime: T#1s } }", 1)
	writeProjectFile(t, dir, "nautilus.yaml", fast)
	writeProjectFile(t, dir, "travel_test.yaml", `tests:
  - name: a fast valve on the bench
    steps:
      - advance: 3s
        expect: { XV101.Fault: false }
      - given: { XV101.Open: true }
        advance: 3s
        expect: { XV101.PositionPct: 100.0, XV101.Fault: false }
`)
	// the generated test sets its own travel time over the tag's
	if out, code := capture(t, func() int { return runTest([]string{dir}) }); code != 0 {
		t.Errorf("fast valve: exit %d\n%s", code, out)
	}
}

// A motor added to a new project passes check and its own test, which starts
// it, follows its speed, trips it and sees the alarm. Its start time is the
// project's to set, on its tag, five seconds by default.
func TestEquipmentAddMotor(t *testing.T) {
	dir := newMinimal(t)
	if out, code := capture(t, func() int { return runEquipment([]string{"add", "Motor", dir}) }); code != 0 {
		t.Fatalf("add: exit %d\n%s", code, out)
	}
	check, cc, test, tc := checkAndTest(t, dir)
	if cc != 0 || strings.Contains(check, "warning:") {
		t.Errorf("check: exit %d\n%s", cc, check)
	}
	if tc != 0 || !strings.Contains(test, "M101 starts, follows its speed, trips and alarms") {
		t.Errorf("test: exit %d\n%s", tc, test)
	}

	stuck := func(before string) {
		writeProjectFile(t, dir, "start_test.yaml", `tests:
  - name: a motor that never runs
    suspend: [ M101_sim ]
    steps:
      - given: { M101.Auto: true, M101.AutoRun: true }
        advance: `+before+`
        expect: { M101.FailToRun: false }
      - advance: 2s
        expect: { M101.FailToRun: true }
`)
		if out, code := capture(t, func() int { return runTest([]string{dir}) }); code != 0 {
			t.Errorf("after %s: exit %d\n%s", before, code, out)
		}
	}
	stuck("4s")
	manifest := readProjectFile(t, dir, "nautilus.yaml")
	setStart := func(sec string) {
		s := strings.Replace(manifest, "type: Motor }", "type: Motor, init: { StartTime: T#"+sec+"s } }", 1)
		if s == manifest {
			t.Fatalf("no motor tag to set\n%s", manifest)
		}
		writeProjectFile(t, dir, "nautilus.yaml", s)
	}
	setStart("40")
	stuck("39s")

	// the drive is never asked for more than full speed or less than none
	writeProjectFile(t, dir, "start_test.yaml", `tests:
  - name: the speed reference is clamped
    steps:
      - given: { M101.Start: true, M101.SpeedSpPct: 150.0 }
        advance: 1s
        expect: { M101.SpeedCmdPct: 100.0 }
      - given: { M101.SpeedSpPct: -10.0 }
        advance: 1s
        expect: { M101.SpeedCmdPct: 0.0 }
`)
	if out, code := capture(t, func() int { return runTest([]string{dir}) }); code != 0 {
		t.Errorf("speed clamp: exit %d\n%s", code, out)
	}

	// the bench simulator keeps up with a short start time
	setStart("1")
	writeProjectFile(t, dir, "start_test.yaml", `tests:
  - name: a quick motor on the bench
    steps:
      - given: { M101.Start: true }
        advance: 3s
        expect: { M101.Running: true, M101.SpeedPct: 100.0, M101.Fault: false }
`)
	if out, code := capture(t, func() int { return runTest([]string{dir}) }); code != 0 {
		t.Errorf("quick motor: exit %d\n%s", code, out)
	}
}

// A conveyor's start time is the project's to set, on its tag, five seconds
// by default; a belt that stops while running is caught the same way. A cord
// trip needs Reset with the cord back, and in hand a new Start.
func TestEquipmentAddConveyor(t *testing.T) {
	dir := newMinimal(t)
	if out, code := capture(t, func() int { return runEquipment([]string{"add", "Conveyor", dir}) }); code != 0 {
		t.Fatalf("add: exit %d\n%s", code, out)
	}
	run := func(what, body string) {
		t.Helper()
		writeProjectFile(t, dir, "belt_test.yaml", "tests:\n  - name: "+what+"\n"+body)
		if out, code := capture(t, func() int { return runTest([]string{dir}) }); code != 0 || !strings.Contains(out, what) {
			t.Errorf("%s: exit %d\n%s", what, code, out)
		}
	}
	stuck := func(what, before string) {
		t.Helper()
		run(what, `    suspend: [ CV101_sim ]
    steps:
      - given: { CV101.Auto: true, CV101.AutoRun: true }
        advance: `+before+`
        expect: { CV101.FailToRun: false }
      - advance: 2s
        expect: { CV101.FailToRun: true }
`)
	}
	stuck("five seconds by default", "4s")
	manifest := readProjectFile(t, dir, "nautilus.yaml")
	setStart := func(v string) {
		s := strings.Replace(manifest, "type: Conveyor }", "type: Conveyor, init: { StartTime: "+v+" } }", 1)
		if s == manifest {
			t.Fatalf("no conveyor tag to set\n%s", manifest)
		}
		writeProjectFile(t, dir, "nautilus.yaml", s)
	}
	setStart("T#0s")
	stuck("T#0s means five seconds", "4s")
	setStart("T#40s")
	stuck("its own forty", "39s")

	// the bench simulator keeps up with a short start time
	setStart("T#1s")
	run("a quick conveyor on the bench", `    steps:
      - given: { CV101.Start: true }
        advance: 3s
        expect: { CV101.Moving: true, CV101.Fault: false }
`)
	writeProjectFile(t, dir, "nautilus.yaml", manifest)
}

// Reset does not clear a trip while its switch is unhealthy, a hand-started
// conveyor waits for a new Start, a held Start does not restart it, and Stop
// stops it.
func TestEquipmentConveyorTrips(t *testing.T) {
	dir := newMinimal(t)
	if out, code := capture(t, func() int { return runEquipment([]string{"add", "Conveyor", dir}) }); code != 0 {
		t.Fatalf("add: exit %d\n%s", code, out)
	}
	writeProjectFile(t, dir, "trip_test.yaml", `tests:
  - name: a pulled cord in hand
    steps:
      - given: { CV101.Start: true }
        advance: 2s
        expect: { CV101.RunCmd: true }
      - given: { CV101.CordOk: false }
        advance: 1s
        expect: { CV101.RunCmd: false }
      - given: { CV101.Auto: true, CV101.AutoRun: true, CV101.Reset: true }
        advance: 100ms
        expect: { CV101.CordTrip: true, CV101.Fault: true, CV101.RunCmd: false }
      - given: { CV101.Auto: false, CV101.AutoRun: false, CV101.Reset: false, CV101.CordOk: true }
        advance: 1s
        expect: { CV101.CordTrip: true }
      - given: { CV101.Reset: true }
        advance: 1s
        expect: { CV101.CordTrip: false, CV101.RunCmd: false }
      - given: { CV101.Start: false }
        advance: 1s
      - given: { CV101.Start: true }
        advance: 1s
        expect: { CV101.RunCmd: true }
  - name: a belt that stops while running
    suspend: [ CV101_sim ]
    steps:
      - given: { CV101.Start: true, CV101.Moving: true }
        advance: 8s
        expect: { CV101.RunCmd: true, CV101.FailToRun: false }
      - given: { CV101.Moving: false }
        advance: 7s
        expect: { CV101.FailToRun: true, CV101.RunCmd: false }
  - name: Stop stops it and a held Start does not restart it
    steps:
      - given: { CV101.Start: true }
        advance: 2s
      - given: { CV101.Stop: true }
        advance: 1s
        expect: { CV101.RunCmd: false }
      - given: { CV101.Stop: false }
        advance: 1s
        expect: { CV101.RunCmd: false }
`)
	if out, code := capture(t, func() int { return runTest([]string{dir}) }); code != 0 || !strings.Contains(out, "a held Start") {
		t.Errorf("exit %d\n%s", code, out)
	}
}

// A tank's range and limits are the project's to set, on its tag, and its
// tests still pass: they give what they rely on. The simulator writes the
// signal in the tank's own range.
func TestEquipmentAddTank(t *testing.T) {
	dir := newMinimal(t)
	if out, code := capture(t, func() int { return runEquipment([]string{"add", "tank", dir}) }); code != 0 {
		t.Fatalf("add: exit %d\n%s", code, out)
	}
	manifest := readProjectFile(t, dir, "nautilus.yaml")
	own := strings.Replace(manifest, "type: Tank }", "type: Tank, init: { RawMin: 0.0, RawMax: 1000.0, EuMax: 3.2, HighPct: 55.0, LowPct: 45.0 } }", 1)
	if own == manifest {
		t.Fatalf("no tank tag to set\n%s", manifest)
	}
	writeProjectFile(t, dir, "nautilus.yaml", own)
	check, cc, test, tc := checkAndTest(t, dir)
	if cc != 0 || strings.Contains(check, "warning:") {
		t.Errorf("check: exit %d\n%s", cc, check)
	}
	if tc != 0 {
		t.Errorf("test: exit %d\n%s", tc, test)
	}
	writeProjectFile(t, dir, "own_test.yaml", `tests:
  - name: the bench signal is in the tank's own range
    steps:
      - advance: 5s
        expect: { TK101.LTRaw: { near: 600, tol: 10 }, TK101.LTLevel: { near: 1.92, tol: 0.05 }, TK101.High: true }
`)
	if out, code := capture(t, func() int { return runTest([]string{dir}) }); code != 0 {
		t.Errorf("own range: exit %d\n%s", code, out)
	}
}

// A loop's clamps, its gain and integral time of zero, and the deviation
// alarm's quiet in manual. The template's own test has the bumpless change of
// mode, the cascade and the alarms' limits and deadbands.
func TestEquipmentAddLoop(t *testing.T) {
	dir := newMinimal(t)
	if out, code := capture(t, func() int { return runEquipment([]string{"add", "Loop", dir, "--id", "LIC101"}) }); code != 0 {
		t.Fatalf("add: exit %d\n%s", code, out)
	}
	if check, cc, test, tc := checkAndTest(t, dir); cc != 0 || strings.Contains(check, "warning:") || tc != 0 {
		t.Errorf("check %d, test %d\n%s\n%s", cc, tc, check, test)
	}
	writeProjectFile(t, dir, "branches_test.yaml", `tests:
  - name: the output stays inside its limits in manual
    steps:
      - given: { LIC101.Mode: 0, LIC101.OutMin: 10.0, LIC101.OutMax: 80.0, LIC101.ManPct: 150.0 }
        advance: 1s
        expect: { LIC101.OutPct: 80.0 }
      - given: { LIC101.ManPct: -5.0 }
        advance: 1s
        expect: { LIC101.OutPct: 10.0 }
  - name: a gain of zero is one, and an integral time of zero is proportional only
    suspend: [ LIC101_sim ]
    steps:
      - given: { LIC101.Mode: 1, LIC101.Gain: 0.0, LIC101.Ti: T#0s, LIC101.Sp: 60.0, LIC101.Raw: 12.0 }
        advance: 30s
        expect: { LIC101.OutPct: 10.0 }
  - name: a direct acting loop opens as the value rises above the setpoint
    suspend: [ LIC101_sim ]
    steps:
      - given: { LIC101.Mode: 1, LIC101.Ti: T#0s, LIC101.Direct: true, LIC101.Sp: 30.0, LIC101.Raw: 12.0 }
        advance: 1s
        expect: { LIC101.OutPct: 20.0 }
  - name: manual quiets the deviation alarm
    suspend: [ LIC101_sim ]
    steps:
      - given: { LIC101.Mode: 1, LIC101.Sp: 90.0, LIC101.DevDelay: T#1s, LIC101.Raw: 12.0 }
        advance: 5s
        expect: { LIC101.Deviation: true, LIC101.Alarm: true }
      - given: { LIC101.Mode: 0 }
        advance: 1s
        expect: { LIC101.Deviation: false, LIC101.Alarm: false }
  - name: a change of tuning does not move the output
    suspend: [ LIC101_sim ]
    steps:
      - given: { LIC101.Mode: 1, LIC101.Sp: 50.0, LIC101.Raw: 12.0 }
        advance: 1s
        expect: { LIC101.OutPct: 50.0 }
      - given: { LIC101.Gain: 2.0 }
        advance: 100ms
        expect: { LIC101.OutPct: { near: 50.0, tol: 0.5 } }
      - given: { LIC101.Ti: T#2s }
        advance: 100ms
        expect: { LIC101.OutPct: { near: 50.0, tol: 0.5 } }
  - name: entering cascade with nothing above it moves nothing
    suspend: [ LIC101_sim ]
    steps:
      - given: { LIC101.Mode: 1, LIC101.Sp: 70.0, LIC101.Raw: 12.0 }
        advance: 1s
      - given: { LIC101.Mode: 2 }
        advance: 100ms
        expect: { LIC101.Sp: 70.0, LIC101.CascadeSp: 70.0 }
  - name: a deviation limit inside the deadband still clears
    suspend: [ LIC101_sim ]
    steps:
      - given: { LIC101.Mode: 1, LIC101.Sp: 50.0, LIC101.DevLimit: 1.0, LIC101.DevDelay: T#1s, LIC101.Raw: 13.0 }
        advance: 3s
        expect: { LIC101.Deviation: true }
      - given: { LIC101.Raw: 12.0 }
        advance: 1s
        expect: { LIC101.Deviation: false }
  - name: a transmitter with no range leaves the value alone
    suspend: [ LIC101_sim ]
    steps:
      - given: { LIC101.Raw: 12.0 }
        advance: 1s
        expect: { LIC101.Pv: 50.0 }
      - given: { LIC101.RawHi: 4.0, LIC101.Raw: 6.0 }
        advance: 1s
        expect: { LIC101.Pv: 50.0 }
`)
	if out, code := capture(t, func() int { return runTest([]string{dir}) }); code != 0 {
		t.Errorf("exit %d\n%s", code, out)
	}
}
