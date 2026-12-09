package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/eip/logix"
)

const logixInstTypes = `TYPE Limits : STRUCT
  Hi : REAL := 90.0;
  Lo : REAL := 10.0;
END_STRUCT; END_TYPE
TYPE Pump : STRUCT
  Running : BOOL;
  SpeedSP : REAL := 50.0;
  Start   : BOOL;
  Count   : DINT;
  Lim     : Limits;
  Hist    : ARRAY [0..2] OF INT;
  Spare   : ARRAY [0..1] OF Limits;
END_STRUCT; END_TYPE
`

const logixInstMain = "PROGRAM main\nVAR_EXTERNAL P101 : Pump; P102 : Pump; Q1 : Pump; END_VAR\nQ1.Start := P102.Start;\nIF P101.Start THEN P101.Count := P101.Count + 1; END_IF;\nP101.Running := P101.Start;\nEND_PROGRAM\n"

// logixInstOne names only P101: for the projects that declare nothing else.
const logixInstOne = "PROGRAM main\nVAR_EXTERNAL P101 : Pump; END_VAR\nIF P101.Start THEN P101.Count := P101.Count + 1; END_IF;\nP101.Running := P101.Start;\nEND_PROGRAM\n"

const logixInstHead = "name: d\ntasks:\n  - program: main.st\n    scan: 100ms\nretain: {}\ntarget:\n  logix: {}\n"

// The instance and the tags: row it is equivalent to (Q15): a state tag
// of the type whose init: is the instance's set:, and whose desc: is the
// instance's.
const logixInstWiring = `wirings:
  - type: Pump
    members:
      Start: { memory: initial }
instances:
  - name: P101
    type: Pump
    desc: Lead pump
    set: { SpeedSP: 42.5, Count: 7, Lim.Hi: 80.0, "Hist[1]": 5 }
`

const logixInstTagRow = `tags:
  - name: P101
    role: state
    type: Pump
    desc: Lead pump
    init: { SpeedSP: 42.5, Count: 7, Lim: { Hi: 80.0 }, Hist: [null, 5] }
`

func writeInstFiles(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// logixWriteProject runs `naut logix write -o` on the project's program and
// returns the L5X and its path.
func logixWriteProject(t *testing.T, manifest string, extra ...string) ([]byte, string) {
	t.Helper()
	files := map[string]string{"nautilus.yaml": manifest, "main.st": logixInstMain, "types.st": logixInstTypes}
	for i := 0; i+1 < len(extra); i += 2 {
		files[extra[i]] = extra[i+1]
	}
	dir := writeInstFiles(t, files)
	out := filepath.Join(dir, "out.L5X")
	if code := runLogixWrite([]string{"-o", out, filepath.Join(dir, "main.st")}); code != 0 {
		t.Fatalf("naut logix write: exit %d", code)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return b, out
}

func tagXML(t *testing.T, l5x []byte, name string) string {
	t.Helper()
	s := string(l5x)
	at := strings.Index(s, `<Tag Name="`+name+`"`)
	if at < 0 {
		t.Fatalf("no tag %s in:\n%s", name, s)
	}
	end := strings.Index(s[at:], "</Tag>")
	return s[at : at+end]
}

// A memory-only instance reaches a Logix controller as the controller tag
// of its type it is (#1458 slice 17b, Q15): exactly the tag the equivalent
// tags: row writes, its set: (nested and indexed paths alike) over the
// TYPE's initial values, its desc: the tag's description.
//
// A second instance in a wiring-files: file and a tags: row beside them
// keep their own values; an array given whole and an element of it given
// too start as the runtime starts them (the element over the list), and so
// does a member of an array of structures.
func TestLogixWritesAMemoryOnlyInstanceAsItsTag(t *testing.T) {
	const q1 = "  - { name: Q1, role: state, type: Pump, init: { SpeedSP: 5.0 } }\n"
	more := "instances:\n  - name: P102\n    type: Pump\n    set: { Hist: [1, 2, 3], \"Hist[1]\": 9, \"Spare[1].Lo\": 3.5, SpeedSP: 77.0 }\n"
	inst, _ := logixWriteProject(t, logixInstHead+"wiring-files: [more.yaml]\ntags:\n"+q1+logixInstWiring, "more.yaml", more)
	row, _ := logixWriteProject(t, logixInstHead+logixInstTagRow+q1+
		"  - { name: P102, role: state, type: Pump, init: { Hist: [1, 9, 3], Spare: [null, { Lo: 3.5 }], SpeedSP: 77.0 } }\n")
	for _, name := range []string{"P101", "P102", "Q1"} {
		if got, want := tagXML(t, inst, name), tagXML(t, row, name); got != want {
			t.Errorf("%s: the instance project's tag differs from the tags: rows':\n got %s\nwant %s", name, got, want)
		}
	}
	for _, v := range []string{`<Element Index="[0]" Value="1"/>`, `<Element Index="[1]" Value="9"/>`, `<Element Index="[2]" Value="3"/>`, `Value="77.0"`, `Value="3.5"`} {
		if p102 := tagXML(t, inst, "P102"); !strings.Contains(p102, v) {
			t.Errorf("P102 lacks %s:\n%s", v, p102)
		}
	}
	if q := tagXML(t, inst, "Q1"); !strings.Contains(q, `Name="SpeedSP" DataType="REAL" Radix="Float" Value="5.0"`) {
		t.Errorf("Q1 lost its init:\n%s", q)
	}
	got := tagXML(t, inst, "P101")
	for _, v := range []string{
		`Name="SpeedSP" DataType="REAL" Radix="Float" Value="42.5"`,
		`Name="Count" DataType="DINT" Radix="Decimal" Value="7"`,
		`Name="Hi" DataType="REAL" Radix="Float" Value="80.0"`,
		`Name="Lo" DataType="REAL" Radix="Float" Value="10.0"`,
		`<Element Index="[1]" Value="5"/>`,
		"Lead pump",
	} {
		if !strings.Contains(got, v) {
			t.Errorf("the instance's tag lacks %s:\n%s", v, got)
		}
	}
}

// The written L5X, served by `naut logix emulate` and read over
// EtherNet/IP, carries the instance's start values: no controller needed.
func TestLogixInstanceStartValuesReadBackOverEIP(t *testing.T) {
	_, path := logixWriteProject(t, logixInstHead+logixInstWiring, "main.st", logixInstOne)
	em := emulateL5X(t, path, nil, false)
	host, port := hostPort(t, em)
	p, _ := strconv.Atoi(port)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ctrl, err := logix.Dial(ctx, host, logix.WithPort(p))
	if err != nil {
		t.Fatal(err)
	}
	defer ctrl.Close()
	br, err := ctrl.Browse(ctx)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := ctrl.ReadTag(ctx, "P101", 1)
	if err != nil {
		t.Fatal(err)
	}
	v, err := logix.NewRegistry(br.Templates).Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	var walk func(prefix string, v logix.Value)
	walk = func(prefix string, v logix.Value) {
		for _, f := range v.Fields {
			walk(prefix+f.Name+".", f.Value)
		}
		for i, e := range v.Elems {
			walk(strings.TrimSuffix(prefix, ".")+fmt.Sprintf("[%d].", i), e)
		}
		if len(v.Fields) == 0 && len(v.Elems) == 0 {
			got[strings.TrimSuffix(prefix, ".")] = fmt.Sprint(v.Scalar)
		}
	}
	walk("", v)
	for k, want := range map[string]string{"SpeedSP": "42.5", "Count": "7", "Lim.Hi": "80", "Lim.Lo": "10", "Hist[1]": "5", "Hist[0]": "0", "Running": "false"} {
		if got[k] != want {
			t.Errorf("P101.%s read %q, want %q (all: %v)", k, got[k], want, got)
		}
	}
}

// naut check --target logix passes a memory-only instance and warns, per
// instance, about the members nautilus restarts from their initial value
// (Logix keeps every tag's value across a power cycle); all retained, no
// warning. A wired instance is still refused (#1478), not warned.
func TestCheckLogixWarnsAboutRestartingMembers(t *testing.T) {
	files := func(manifest string) map[string]string {
		return map[string]string{"nautilus.yaml": manifest, "main.st": logixInstOne, "types.st": logixInstTypes}
	}
	const keeps = "Logix keeps every tag's value across a power cycle; nautilus restarts"
	out, code := checkIn(t, files(logixInstHead+logixInstWiring))
	if code != 0 || !strings.Contains(out, "warning: instance P101: "+keeps+" Start from its initial value (memory: initial), so on this target it keeps the value it had") {
		t.Errorf("memory: initial: exit %d:\n%s", code, out)
	}
	// Without retain: a member written memory: retained starts over too.
	noRetain := strings.Replace(logixInstHead, "retain: {}\n", "", 1)
	retainedCount := strings.Replace(logixInstWiring, "      Start: { memory: initial }\n", "      Start: { memory: initial }\n      Count: { memory: retained }\n", 1)
	out, code = checkIn(t, files(noRetain+retainedCount))
	if code != 0 || !strings.Contains(out, "warning: instance P101: "+keeps+" Count, Hist, Lim.Hi, Lim.Lo, Running, Spare, SpeedSP, Start from their initial values (the project has no retain: section), so on this target they keep the values they had") {
		t.Errorf("no retain: exit %d:\n%s", code, out)
	}
	// Not the nautilus warning that nothing keeps them: on Logix the
	// controller does, which is what the warning above says.
	if strings.Contains(out, "nothing keeps them") {
		t.Errorf("no retain: the nautilus retained-memory warning contradicts the Logix one:\n%s", out)
	}
	allRetained := strings.Replace(logixInstWiring, "      Start: { memory: initial }\n", "      Start: { memory: retained }\n", 1)
	out, code = checkIn(t, files(logixInstHead+allRetained))
	if code != 0 || strings.Contains(out, keeps) {
		t.Errorf("all retained: exit %d:\n%s", code, out)
	}
	// Not on nautilus.
	plain := strings.Replace(logixInstHead, "target:\n  logix: {}\n", "", 1)
	out, code = checkIn(t, files(plain+logixInstWiring))
	if code != 0 || strings.Contains(out, keeps) {
		t.Errorf("on nautilus: exit %d:\n%s", code, out)
	}
	wired := strings.Replace(logixInstWiring, "    members:\n      Start: { memory: initial }\n", "    sources:\n      drive: { driver: modbus, endpoint: 192.0.2.1 }\n    members:\n      Start: { to: drive, table: coil, address: 10 }\n      Count: { memory: initial }\n", 1)
	out, code = checkIn(t, files(logixInstHead+wired))
	if code != 1 || !strings.Contains(out, "the Logix writer does not carry wiring yet (#1478)") || strings.Contains(out, keeps) {
		t.Errorf("wired: exit %d:\n%s", code, out)
	}
}

// nestSet puts wirebind's canonical set: paths into a tag init:'s shape:
// members as maps, an index as a list position less the array's lower
// bound, gaps nil; a path given whole and by member is an error.
func TestNestSet(t *testing.T) {
	lo := func(p string) int {
		if p == "Odd" {
			return 1
		}
		return 0
	}
	got, err := nestSet(map[string]any{"A": 1, "B.C": 2, "B.D[2]": 3, "E[0].F": 4, "Odd[2]": 5, "Whole": []any{6, 7}}, lo)
	if err != nil {
		t.Fatal(err)
	}
	want := "map[A:1 B:map[C:2 D:[<nil> <nil> 3]] E:[map[F:4]] Odd:[<nil> 5] Whole:[6 7]]"
	if fmt.Sprint(got) != want {
		t.Errorf("got %v\nwant %s", got, want)
	}
	// As the runtime applies them: in byte order, an element over its list.
	got, err = nestSet(map[string]any{"H": []any{1, 2, 3}, "H[1]": 9, "S": []any{nil, map[string]any{"Hi": 1}}, "S[0].Lo": 2, "S[1].Lo": 3}, lo)
	if err != nil {
		t.Fatal(err)
	}
	if want := "map[H:[1 9 3] S:[map[Lo:2] map[Hi:1 Lo:3]]]"; fmt.Sprint(got) != want {
		t.Errorf("got %v\nwant %s", got, want)
	}
	// A member a whole value spells in another case is the one a path
	// names (as the runtime matches it): the path wins, under one key.
	for i := 0; i < 20; i++ {
		got, err = nestSet(map[string]any{"S": []any{nil, map[string]any{"HI": 1.5, "lo": 4}}, "S[1].Hi": 2.5}, lo)
		if err != nil {
			t.Fatal(err)
		}
		if want := "map[S:[<nil> map[Hi:2.5 lo:4]]]"; fmt.Sprint(got) != want {
			t.Fatalf("got %v\nwant %s", got, want)
		}
	}
	for _, bad := range []map[string]any{
		{"B": 1, "B.C": 2},
		{"B[0]": 1, "B.C": 2},
		{"Odd[0]": 1},
	} {
		if _, err := nestSet(bad, lo); err == nil {
			t.Errorf("%v: no error", bad)
		}
	}
}

// A project whose manifest does not read (here a set: path the TYPE does
// not have) stops `naut logix write` with the reason, never a write of the
// program without the project's types and initial values.
func TestLogixWriteRefusesAProjectThatDoesNotRead(t *testing.T) {
	bad := strings.Replace(logixInstWiring, `"Hist[1]": 5 }`, `"Hist[1]": 5, Count.X: 1 }`, 1)
	dir := writeInstFiles(t, map[string]string{"nautilus.yaml": logixInstHead + bad, "main.st": logixInstOne, "types.st": logixInstTypes})
	out := filepath.Join(dir, "out.L5X")
	errOut, code := captureStderr(t, func() int { return runLogixWrite([]string{"-o", out, filepath.Join(dir, "main.st")}) })
	if code != 2 || !strings.Contains(errOut, `names member "Count.X"`) || !strings.Contains(errOut, "does not read: ") || !strings.Contains(errOut, "fix the project (naut check), or write the program outside it") {
		t.Errorf("exit %d:\n%s", code, errOut)
	}
	if _, err := os.Stat(out); err == nil {
		t.Errorf("an L5X was written")
	}
}

// check: disable: switches a Logix warning off for the project, carries
// its rule in the line it would print, and says so when it names one of
// the target's errors or no rule, which nothing switches off.
func TestCheckDisableSwitchesOffALogixWarning(t *testing.T) {
	files := func(manifest string) map[string]string {
		return map[string]string{"nautilus.yaml": manifest, "main.st": logixInstOne, "types.st": logixInstTypes}
	}
	const keeps = "Logix keeps every tag's value across a power cycle"
	out, code := checkIn(t, files(logixInstHead+logixInstWiring))
	if code != 0 || !strings.Contains(out, "so on this target it keeps the value it had [logix/restart]") {
		t.Fatalf("warned, with its rule: exit %d:\n%s", code, out)
	}
	out, code = checkIn(t, files(logixInstHead+"check:\n  disable: [logix/restart]\n"+logixInstWiring))
	if code != 0 || strings.Contains(out, keeps) {
		t.Errorf("check.disable: [logix/restart]: exit %d:\n%s", code, out)
	}
	// Another warning switched off leaves this one on.
	out, code = checkIn(t, files(logixInstHead+"check:\n  disable: [logix/pair-state, LD005]\n"+logixInstWiring))
	if code != 0 || !strings.Contains(out, keeps) {
		t.Errorf("check.disable of other rules: exit %d:\n%s", code, out)
	}
	for id, want := range map[string]string{
		"logix/fbd":  "check.disable: logix/fbd is an error of the Logix target, and no setting switches an error off",
		"logix/nope": "check.disable: logix/nope is not a Logix target rule; the warnings it can switch off are logix/alias-shared-input, logix/downloads-no-agent, logix/downloads-no-serial, logix/local-module, logix/pair-state, logix/restart",
	} {
		out, code = checkIn(t, files(logixInstHead+"check:\n  disable: ["+id+"]\n"+logixInstWiring))
		if code != 1 || !strings.Contains(out, want) {
			t.Errorf("check.disable: [%s]: exit %d, want 1 and %q:\n%s", id, code, want, out)
		}
	}
}
