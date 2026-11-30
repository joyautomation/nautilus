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
END_STRUCT; END_TYPE
`

const logixInstMain = "PROGRAM main\nVAR_EXTERNAL P101 : Pump; END_VAR\nIF P101.Start THEN P101.Count := P101.Count + 1; END_IF;\nP101.Running := P101.Start;\nEND_PROGRAM\n"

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
func logixWriteProject(t *testing.T, manifest string) ([]byte, string) {
	t.Helper()
	dir := writeInstFiles(t, map[string]string{"nautilus.yaml": manifest, "main.st": logixInstMain, "types.st": logixInstTypes})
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
func TestLogixWritesAMemoryOnlyInstanceAsItsTag(t *testing.T) {
	inst, _ := logixWriteProject(t, logixInstHead+logixInstWiring)
	row, _ := logixWriteProject(t, logixInstHead+logixInstTagRow)
	got, want := tagXML(t, inst, "P101"), tagXML(t, row, "P101")
	if got != want {
		t.Errorf("the instance's tag differs from the tags: row's:\n got %s\nwant %s", got, want)
	}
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
	_, path := logixWriteProject(t, logixInstHead+logixInstWiring)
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
		return map[string]string{"nautilus.yaml": manifest, "main.st": logixInstMain, "types.st": logixInstTypes}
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
	if code != 0 || !strings.Contains(out, "warning: instance P101: "+keeps+" Count, Hist, Lim.Hi, Lim.Lo, Running, SpeedSP, Start from their initial values (the project has no retain: section), so on this target they keep the values they had") {
		t.Errorf("no retain: exit %d:\n%s", code, out)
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
