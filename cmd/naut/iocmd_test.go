package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/modbus"
)

const ioTestList = `modules:
  - id: RIO
    driver: modbus
    endpoint: 192.0.2.20
    unit-id: 3
    groups:
      DI: { channels: 8, table: discrete }
      AI: { channels: 2, table: input, format: int16, raw: [0, 10000] }
      DO: { channels: 2, table: coil }
  - { id: P101, driver: modbus, endpoint: 192.0.2.11, unit-id: 1 }
signals:
  - { signal: WetWell.Level, tag: LIT101_Level, at: RIO.AI0, range: [0, 100] }
  - { signal: WetWell.HiHi, tag: LSHH101, at: RIO.DI0 }
  - { signal: WetWell.Horn, at: RIO.DO1, fail: off }
  - { signal: P101.SpeedCmd, kind: AO, at: P101, table: holding, address: 2101, format: int16, scale: 0.01, rewrite: 1s }
`

func ioTestProject(t *testing.T, ioList string) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"nautilus.yaml": "name: s\ntasks: [{ program: main.st, scan: 100ms }]\nplant: plant.yaml\n" + ioList,
		"main.st":       "PROGRAM Main\nWetWell_Horn := LSHH101;\nEND_PROGRAM\n",
		"plant.yaml":    "equipment:\n  - { id: WetWell }\n  - { id: P101 }\n",
		"io.yaml":       ioTestList,
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestIORender(t *testing.T) {
	dir := ioTestProject(t, "io-list: io.yaml\n")
	var out, errb bytes.Buffer
	if code := ioMain([]string{"render", "--project", dir}, &out, &errb); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	got := out.String()
	for _, want := range []string{
		"io list io.yaml: 4 signals on 2 modules, bound",
		"LIT101_Level   input   REAL  WetWell.Level",
		"WetWell_Horn   output  BOOL  WetWell.Horn",
		"module RIO (driver modbus): 192.0.2.20:502 unit 3",
		"LIT101_Level  input 0     int16  scale 0.01 offset 0",
		"WetWell_Horn  coil 1      bool   writable",
		"P101_SpeedCmd  holding 2101  int16  scale 0.01 offset 0, writable, rewrite 1s",
		"WetWell.Horn  WetWell_Horn  fail: off  recorded, not enforced (modbus)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("render lacks %q:\n%s", want, got)
		}
	}
}

func TestIORenderModbusRoundTrips(t *testing.T) {
	dir := ioTestProject(t, "io-list: io.yaml\n")
	file := filepath.Join(t.TempDir(), "rio.yaml")
	var out, errb bytes.Buffer
	if code := ioMain([]string{"render", "--project", dir, "-modbus", "rio", "-o", file}, &out, &errb); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	mm, err := modbus.ParseManifest(raw)
	if err != nil {
		t.Fatalf("the written manifest does not parse: %v\n%s", err, raw)
	}
	if len(mm.Sources) != 1 || mm.Sources[0].ID != "RIO" || len(mm.Tags) != 3 {
		t.Fatalf("one module's sources and bindings: %+v", mm)
	}
	if !strings.Contains(string(raw), "naut io render -modbus RIO") {
		t.Errorf("the header says how to regenerate it:\n%s", raw)
	}
	for _, b := range mm.Tags {
		if b.Name == "LIT101_Level" && (b.Scale != 0.01 || b.Table != "input" || b.Address != 0) {
			t.Errorf("level binding: %+v", b)
		}
	}
}

func TestIORenderRefusals(t *testing.T) {
	bound := ioTestProject(t, "io-list: io.yaml\n")
	off := ioTestProject(t, "io-list: { file: io.yaml, bind: false }\n")
	none := ioTestProject(t, "")
	for _, c := range []struct {
		name string
		args []string
		want string
	}{
		{"no such module", []string{"render", "--project", bound, "-modbus", "XYZ"}, "-modbus XYZ: no Modbus module of that id (the list's are RIO, P101, or all)"},
		{"bindings off", []string{"render", "--project", off, "-modbus", "RIO"}, "io-list: has bind: false"},
		{"no list", []string{"render", "--project", none}, "has no io-list:"},
		{"subcommand", []string{"draw"}, `unknown subcommand "draw"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			var out, errb bytes.Buffer
			if code := ioMain(c.args, &out, &errb); code == 0 || !strings.Contains(errb.String(), c.want) {
				t.Fatalf("exit %d, stderr %q; want %q", code, errb.String(), c.want)
			}
		})
	}
}

func TestIOListSummary(t *testing.T) {
	for list, want := range map[string]string{
		"io-list: io.yaml\n":                        "io list: 4 signals declared and bound on 2 modules",
		"io-list: { file: io.yaml, bind: false }\n": "io list: bindings off, 4 signals declared (inputs as state), none bound",
	} {
		m, err := project.ReadManifest(os.DirFS(ioTestProject(t, list)), "")
		if err != nil {
			t.Fatal(err)
		}
		if got := ioListSummary(m.IOListSet()); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

// naut hmi scheme reads the plant as naut check does: equipment the I/O
// list gives signals is no error for having neither tag nor device.
func TestSchemeAcceptsSignalOnlyEquipment(t *testing.T) {
	dir := ioTestProject(t, "io-list: io.yaml\n")
	if err := os.WriteFile(filepath.Join(dir, "plant.yaml"), []byte("areas: [{ id: Station }]\nequipment:\n  - { id: WetWell, area: Station }\n  - { id: P101, area: Station }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := runHMIScheme([]string{dir}); code != 0 {
		t.Fatalf("naut hmi scheme exited %d on a plant of signal-only equipment", code)
	}
}

// -m renders another manifest's list (a field build beside the bench), and
// -modbus takes several modules, or all, into one manifest, since naut
// modbus serve takes one (#1706 slice 1b). A name that is no module is
// refused with the names that are.
func TestIORenderManifestAndModules(t *testing.T) {
	dir := ioTestProject(t, "io-list: { file: io.yaml, bind: false }\n")
	field := "name: s\ntasks: [{ program: main.st, scan: 100ms }]\nplant: plant.yaml\nio-list: io.yaml\n"
	if err := os.WriteFile(filepath.Join(dir, "field.yaml"), []byte(field), 0o644); err != nil {
		t.Fatal(err)
	}
	render := func(args ...string) (string, string, int) {
		var out, errb bytes.Buffer
		code := ioMain(append([]string{"render", "--project", dir}, args...), &out, &errb)
		return out.String(), errb.String(), code
	}
	if out, _, code := render(); code != 0 || !strings.Contains(out, "bindings off") {
		t.Errorf("the default manifest is the bench: exit %d\n%s", code, out)
	}
	if out, errs, code := render("-m", "field.yaml"); code != 0 || !strings.Contains(out, "4 signals on 2 modules, bound") {
		t.Errorf("-m field.yaml: exit %d\n%s%s", code, out, errs)
	}
	for _, mods := range []string{"all", "RIO,p101", " rio , P101 "} {
		out, errs, code := render("-m", "field.yaml", "-modbus", mods)
		if code != 0 {
			t.Fatalf("-modbus %q: exit %d: %s", mods, code, errs)
		}
		mm, err := modbus.ParseManifest([]byte(out))
		if err != nil {
			t.Fatalf("-modbus %q: %v\n%s", mods, err, out)
		}
		if len(mm.Sources) != 2 || len(mm.Tags) != 4 {
			t.Errorf("-modbus %q: %d sources, %d bindings, want 2 and 4", mods, len(mm.Sources), len(mm.Tags))
		}
		for _, b := range mm.Tags {
			if (b.Table == "coil" || b.Table == "discrete") && b.Format != "bool" {
				t.Errorf("%s: format %q, want bool spelled out", b.Name, b.Format)
			}
		}
		if !strings.Contains(out, "naut io render -modbus RIO,P101") || strings.Contains(out, "device map") {
			t.Errorf("-modbus %q: the header names the list's command, not the device map's:\n%s", mods, out)
		}
	}
	if _, errs, code := render("-m", "field.yaml", "-modbus", "RIO,XYZ"); code == 0 || !strings.Contains(errs, "-modbus XYZ: no Modbus module of that id (the list's are RIO, P101, or all)") {
		t.Errorf("an unknown module in the list: exit %d, %q", code, errs)
	}
}

// naut check runs the rules that need the programs and screens: IO010 on
// a wired input nothing reads, IO020 on a fail: nothing enforces. A bench
// input the list declares as state is not also "state no program binds":
// IO010 is its rule, and monitor: true quiets it.
func TestIOCheckWarnings(t *testing.T) {
	for _, list := range []string{"io-list: io.yaml\ndrivers: [{ type: modbus }]\n", "io-list: { file: io.yaml, bind: false }\n"} {
		dir := ioTestProject(t, list)
		out, code := capture(t, func() int { return runCheck([]string{"-render=false", dir}) })
		if code != 0 {
			t.Fatalf("exit %d:\n%s", code, out)
		}
		for _, want := range []string{
			filepath.Join(dir, "io.yaml") + ":12:1: warning: signal WetWell.Level (LIT101_Level, at RIO.AI0) is wired and nothing reads it",
			filepath.Join(dir, "io.yaml") + ":14:1: warning: signal WetWell.Horn: fail: off is recorded, not enforced",
			"or make the channel a spare [IO010]",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("%s: no %q:\n%s", list, want, out)
			}
		}
		if strings.Contains(out, `state "LIT101_Level"`) {
			t.Errorf("%s: a list input warned as unbound state too:\n%s", list, out)
		}
		list2 := strings.Replace(ioTestList, "range: [0, 100] }", "range: [0, 100], monitor: true }", 1)
		list2 = strings.Replace(list2, "fail: off }", `fail: off, allow: { IO020: "rack comm-loss config" } }`, 1)
		if err := os.WriteFile(filepath.Join(dir, "io.yaml"), []byte(list2), 0o644); err != nil {
			t.Fatal(err)
		}
		out, _ = capture(t, func() int { return runCheck([]string{"-render=false", dir}) })
		if strings.Contains(out, "IO010") || strings.Contains(out, "IO020") || strings.Contains(out, `state "LIT101_Level"`) {
			t.Errorf("%s: monitor: and allow: leave it quiet:\n%s", list, out)
		}
	}
}

// The same IO010 and IO020 warnings in --json: each at its io.yaml row, as
// a warning, with its own ID.
func TestIOCheckWarningsJSON(t *testing.T) {
	dir := ioTestProject(t, "io-list: io.yaml\ndrivers: [{ type: modbus }]\n")
	var code int
	out, _ := capture(t, func() int { code = runCheck([]string{"--json", "-render=false", dir}); return code })
	var r checkReport
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("stdout is not one JSON object: %v\n%s", err, out)
	}
	got := map[string]checkDiag{}
	for _, d := range r.Diagnostics {
		got[d.ID] = d
	}
	for id, line := range map[string]int{"IO010": 12, "IO020": 14} {
		d, ok := got[id]
		if !ok || d.Severity != "warning" || d.Line != line || !strings.HasSuffix(d.File, "io.yaml") {
			t.Errorf("%s: %+v, want a warning at io.yaml:%d", id, d, line)
		}
	}
	if code != 0 || r.Errors != 0 {
		t.Errorf("exit %d, errors %d", code, r.Errors)
	}
}

// Render lists the rows bound elsewhere with what binds them, and prints
// an output's takeover-hold value beside its fail: (design §5): neither
// implies the other, so a row with only one gets its line too.
func TestIORenderElsewhereAndTakeoverHold(t *testing.T) {
	dir := ioTestProject(t, `io-list: io.yaml
drivers: [{ type: modbus }]
tags: [{ name: Go, role: state, type: BOOL }]
redundancy:
  peers: { a: "ctl-a:9450", b: "ctl-b:9450" }
  witness: "wit:9460"
  takeover-hold: { release: Go, safe: { wetwell_horn: true, P1.Cmd.Start: false, LSHH101: true } }
wirings:
  - type: Pump
    params: { endpoint: null }
    sources:
      drive: { driver: modbus, endpoint: "{endpoint}" }
    members:
      Running:  { from: drive, table: coil, address: 0 }
      Cmd.Start: { to: drive, table: coil, address: 10 }
instances:
  - { name: P1, type: Pump, params: { endpoint: 192.0.2.30 } }
`)
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("types.st", "TYPE PumpCmd : STRUCT\n  Start : BOOL;\nEND_STRUCT; END_TYPE\nTYPE Pump : STRUCT\n  Running : BOOL;\n  Cmd : PumpCmd;\nEND_STRUCT; END_TYPE\n")
	write("io.yaml", ioTestList+"  - { signal: P101.Running, at: P1.Running, fail: false }\n  - { signal: P101.Start, at: P1.Cmd.Start }\n")
	var out, errb bytes.Buffer
	if code := ioMain([]string{"render", "--project", dir}, &out, &errb); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	got := out.String()
	for _, want := range []string{
		"bound elsewhere (listed and checked, no binding added):",
		"P101.Running  P1.Running    DI  bound by the wiring instance P1",
		"P101.Start    P1.Cmd.Start  DO  bound by the wiring instance P1",
		"WetWell.Horn  WetWell_Horn  fail: off    recorded, not enforced (modbus)                      takeover hold: true",
		"P101.Running  P1.Running    fail: false  recorded, not enforced (modbus, wiring instance P1)  \n",
		"P101.Start    P1.Cmd.Start  fail: none                                                        takeover hold: false",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("render lacks %q:\n%s", want, got)
		}
	}
	m, err := project.ReadManifest(os.DirFS(dir), "")
	if err != nil {
		t.Fatal(err)
	}
	if s := ioListSummary(m.IOListSet()); s != "io list: 4 signals declared and bound on 2 modules; 2 signals bound elsewhere, checked" {
		t.Errorf("summary: %q", s)
	}
	for _, l := range strings.Split(got, "\n") {
		if strings.Contains(l, "WetWell.HiHi") && strings.Contains(l, "takeover hold") {
			t.Errorf("a takeover hold is an output's: an input in safe: gets no line: %q", l)
		}
	}
	if strings.Contains(got, "P1.Running  takeover") || strings.Contains(got, "P1.Cmd.Start  input") {
		t.Errorf("an input has no takeover hold, and a row bound elsewhere declares no tag:\n%s", got)
	}
}
