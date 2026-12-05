package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/joyautomation/nautilus/alarm"
	"github.com/joyautomation/nautilus/checkout"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/runtime"
)

// listCkProject is a bound I/O list with every kind of row bound here
// (scalar DI, DO, AI, AO on a Modbus module) and bound elsewhere: a
// devices: row's read-only and writable points, and a wiring instance's
// from: and to: members, one to: with a readback: (design §3.3). A both:
// member is not bound on Modbus yet (#1458), so it is not here. mode is the manifest's
// device-commands ("" or members).
func listCkProject(t *testing.T, mode string) string {
	t.Helper()
	dir := t.TempDir()
	prof, err := os.ReadFile(filepath.Join("..", "..", "devprofile", "profiles", "abb-acs355-fmbt21.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	sim, err := os.ReadFile(filepath.Join("..", "..", "devprofile", "profiles", "abb-drives.st"))
	if err != nil {
		t.Fatal(err)
	}
	manifest := `name: plant
tasks: [{ program: main.st, scan: 20ms }]
plant: plant.yaml
drivers: [{ type: modbus, scan-rate: 20ms }]
devices:
  - { name: CONV, profile: abb-acs355-fmbt21, endpoint: "192.0.2.1" }
io-list: io.yaml
alarms:
  defs:
    - { id: HiHi, tag: LSHH101, equipment: Panel }
wirings:
  - type: Pump
    params: { endpoint: null }
    sources:
      drive: { driver: modbus, endpoint: "{endpoint}" }
    members:
      Running:  { from: drive, table: coil, address: 0 }
      Cmd.Start: { to: drive, table: coil, address: 10 }
      Speed:    { from: drive, table: holding, address: 22, format: float32 }
      Cmd.SpeedRef: { to: drive, table: holding, address: 20, format: float32, readback: Speed }
instances:
  - { name: P1, type: Pump, params: { endpoint: 192.0.2.2 } }
`
	program := "PROGRAM Main\nCONV_Reference1 := 0;\nP1.Cmd.Start := P1.Running;\nWetWell_Horn := LSHH101;\nEND_PROGRAM\n"
	if mode != "" {
		manifest += "device-commands: " + mode + "\n"
		program = "PROGRAM Main\nCONV.Cmd.Reference1 := 0;\nP1.Cmd.Start := P1.Running;\nWetWell_Horn := LSHH101;\nEND_PROGRAM\n"
	}
	files := map[string]string{
		"nautilus.yaml":                   manifest,
		"main.st":                         program,
		"types.st":                        "TYPE PumpCmd : STRUCT\n  Start : BOOL;\n  SpeedRef : REAL;\nEND_STRUCT; END_TYPE\nTYPE Pump : STRUCT\n  Running : BOOL;\n  Speed : REAL;\n  Cmd : PumpCmd;\nEND_STRUCT; END_TYPE\n",
		"plant.yaml":                      "areas: [{ id: Station }, { id: Line }]\nequipment:\n  - { id: WetWell, area: Station }\n  - { id: Panel, area: Station }\n  - { id: Conveyor, area: Line }\n  - { id: Pump1, area: Line }\n",
		"profiles/abb-acs355-fmbt21.yaml": string(prof),
		"profiles/abb-drives.st":          string(sim),
		"io.yaml": `modules:
  - id: RIO
    driver: modbus
    endpoint: "192.0.2.3"
    groups:
      DI: { channels: 8, table: discrete }
      AI: { channels: 2, table: input, format: int16, raw: [0, 10000] }
      DO: { channels: 4, table: coil }
      AO: { channels: 2, table: holding, format: int16, raw: [0, 4000] }
signals:
  - { signal: WetWell.Level, tag: LIT101_Level, at: RIO.AI0, range: [0, 10], unit: ft, desc: "Wet well level" }
  - { signal: WetWell.HiHi, tag: LSHH101, at: RIO.DI0 }
  - { signal: WetWell.Horn, at: RIO.DO1, fail: off }
  - { signal: WetWell.Valve, tag: FV101_Pos, at: RIO.AO0, range: [0, 100], unit: "%" }
  - { signal: Panel.EStop, tag: ESTOP, at: RIO.DI1, monitor: true }
  - { at: RIO.DI7, spare: true }
  - { signal: Conveyor.Speed, at: CONV.Reference1, desc: "Speed reference" }
  - { signal: Conveyor.Amps, at: CONV.Current, range: [0, 50], unit: A }
  - { signal: Pump1.Running, at: P1.Running }
  - { signal: Pump1.Start, at: P1.Cmd.Start }
  - { signal: Pump1.Speed, at: P1.Speed }
  - { signal: Pump1.SpeedRef, at: P1.Cmd.SpeedRef }
`,
	}
	for name, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// initAndCheck runs naut checkout init on the project, turns the checkout
// on, and runs naut check (with args before the directory): the sheet init
// writes must pass check with no checkout error, or a force would be
// refused (or worse, reach a point that is not the row's).
func initAndCheck(t *testing.T, dir string, args ...string) *checkout.Sheet {
	t.Helper()
	var out, errb bytes.Buffer
	if code := checkoutMain([]string{"init", "--project", dir}, &out, &errb); code != 0 {
		t.Fatalf("init: %d\n%s%s", code, out.String(), errb.String())
	}
	b, err := os.ReadFile(filepath.Join(dir, "checkout.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var sh checkout.Sheet
	if err := yaml.Unmarshal(b, &sh); err != nil {
		t.Fatal(err)
	}
	man := filepath.Join(dir, "nautilus.yaml")
	m, err := os.ReadFile(man)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(man, append(m, "checkout: {}\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	got, code := capture(t, func() int { return runCheck(append(args, dir)) })
	if code != 0 || strings.Contains(got, "checkout point \"") {
		t.Fatalf("naut check on the sheet init wrote = %d\n%s\nsheet:\n%s", code, got, b)
	}
	return &sh
}

type ckRow struct{ tag, kind, method, device, address, equipment, plantArea, expect string }

// ckDescs is each point's desc, by tag.
func ckDescs(sh *checkout.Sheet) map[string]string {
	out := map[string]string{}
	for _, p := range sh.Points {
		out[p.Tag] = p.Desc
	}
	return out
}

// ckAlarmEngine is the project's alarm engine, as the controller runs it,
// for what the checkout's force interlock asks of it.
func ckAlarmEngine(t *testing.T, dir string) *alarm.Engine {
	t.Helper()
	proj, err := project.Load(os.DirFS(dir), "")
	if err != nil {
		t.Fatal(err)
	}
	rt, err := runtime.New(proj.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	eng, err := proj.AlarmEngine(rt)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { eng.Close() })
	return eng
}

func ckRows(sh *checkout.Sheet) map[string]ckRow {
	out := map[string]ckRow{}
	for _, p := range sh.Points {
		if p.ID != p.Tag {
			out["id "+p.ID] = ckRow{tag: p.Tag}
		}
		out[p.Tag] = ckRow{p.Tag, p.Kind, p.Method, p.Device, p.Address, p.Equipment, p.PlantArea, p.Expect}
	}
	return out
}

// naut checkout init from an I/O list (design §11): one point per
// non-spare row, in the list's order, with the row's kind, place, plant
// area and an analog's range; the list's equipment shows in plant-area and
// desc. equipment keeps its meaning without a list, the equipment of an
// alarm on the tag, since the force interlock takes it out of service: a
// plant id that holds no alarm cannot be (Fable on #1731). An output's
// point is what the program writes, so a force drives the row's own point:
// a writable device point's command, never its read-back. Each sheet
// passes naut check, in both device-command modes.
func TestCheckoutInitFromTheIOList(t *testing.T) {
	for _, mode := range []string{"", "members"} {
		t.Run("device-commands="+mode, func(t *testing.T) {
			cmd := "CONV_Reference1"
			if mode != "" {
				cmd = "CONV.Cmd.Reference1"
			}
			dir := listCkProject(t, mode)
			sh := initAndCheck(t, dir)
			var order []string
			for _, p := range sh.Points {
				order = append(order, p.Tag)
			}
			want := []string{"LIT101_Level", "LSHH101", "WetWell_Horn", "FV101_Pos", "ESTOP", cmd, "CONV.Current", "P1.Running", "P1.Cmd.Start", "P1.Speed", "P1.Cmd.SpeedRef"}
			if len(order) < len(want) || strings.Join(order[:len(want)], ",") != strings.Join(want, ",") {
				t.Fatalf("points %v, want %v first: the list's rows in order, no spare", order, want)
			}
			// after them, the input and output tags the list does not
			// declare, as without a list (the devices' companions and, in
			// tags mode, their other command tags), none of the list's twice
			seen := map[string]bool{}
			for _, tag := range order {
				if seen[tag] {
					t.Errorf("%s is on the sheet twice: %v", tag, order)
				}
				seen[tag] = true
			}
			if !seen["CONV__Online"] {
				t.Errorf("the device's companion is not listed after the list's rows: %v", order)
			}
			rows := ckRows(sh)
			for tag, w := range map[string]ckRow{
				"LIT101_Level":    {"LIT101_Level", "AI", "observe", "RIO", "RIO.AI0", "", "Station", "low 0, mid 5, high 10 ft (raw 0, 5000, 10000)"},
				"LSHH101":         {"LSHH101", "DI", "observe", "RIO", "RIO.DI0", "Panel", "Station", ""},
				"WetWell_Horn":    {"WetWell_Horn", "DO", "force", "RIO", "RIO.DO1", "", "Station", "on loss of I/O: off, recorded, not enforced by nautilus"},
				"FV101_Pos":       {"FV101_Pos", "AO", "force", "RIO", "RIO.AO0", "", "Station", "low 0, mid 50, high 100 % (raw 0, 2000, 4000)"},
				cmd:               {cmd, "AO", "force", "CONV", "CONV.Reference1", "", "Line", ""},
				"CONV.Current":    {"CONV.Current", "AI", "observe", "CONV", "CONV.Current", "", "Line", "low 0, mid 25, high 50 A"},
				"P1.Running":      {"P1.Running", "DI", "observe", "P1", "P1.Running", "", "Line", ""},
				"P1.Cmd.Start":    {"P1.Cmd.Start", "DO", "force", "P1", "P1.Cmd.Start", "", "Line", ""},
				"P1.Speed":        {"P1.Speed", "AI", "observe", "P1", "P1.Speed", "", "Line", ""},
				"P1.Cmd.SpeedRef": {"P1.Cmd.SpeedRef", "AO", "force", "P1", "P1.Cmd.SpeedRef", "", "Line", ""},
			} {
				if got := rows[tag]; got != w {
					t.Errorf("%s:\n got %+v\nwant %+v", tag, got, w)
				}
			}
			for _, p := range sh.Points {
				if p.Area != "" {
					t.Errorf("%s: area %q: the project has no auth areas, so the plant's is plant-area only", p.ID, p.Area)
				}
			}
			descs := ckDescs(sh)
			if descs["LIT101_Level"] != "WetWell.Level: Wet well level" || descs["P1.Running"] != "Pump1.Running" {
				t.Errorf("desc names the list's signal (and its desc): %q, %q", descs["LIT101_Level"], descs["P1.Running"])
			}
			// Each equipment init wrote is one the force interlock can take
			// out of service; a plant id that holds no alarm (WetWell)
			// could not be, which is why equipment is not the list's.
			eng := ckAlarmEngine(t, dir)
			for _, p := range sh.Points {
				if p.Equipment == "" {
					continue
				}
				if err := eng.CheckOutOfService(p.Equipment, time.Now().Add(time.Hour), "I/O checkout"); err != nil {
					t.Errorf("%s: equipment %q cannot be taken out of service, so its force could never start: %v", p.ID, p.Equipment, err)
				}
			}
			if err := eng.CheckOutOfService("WetWell", time.Now().Add(time.Hour), "I/O checkout"); !errors.Is(err, alarm.ErrNoEquipment) {
				t.Errorf("WetWell holds no alarm, so it is not equipment the interlock can use: %v", err)
			}
		})
	}
}

// A rack row with bindings off (the bench sharing the field's list) is on
// the sheet at its card's channel; with bindings on (a Logix build) its
// address also gives the alias, and an IO020 row says where its fail-state
// is enforced, from its allow:. Hand-declared input and output tags that
// are not on the list follow the list's rows, as without one.
func TestCheckoutInitFromRackRows(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{
		"nautilus.yaml": "name: bench\ntasks: [{ program: main.st, scan: 20ms }]\nplant: plant.yaml\nio-list: { file: io.yaml, bind: false }\n",
		"main.st":       "PROGRAM Main\nRunCmd := StartPB;\nEND_PROGRAM\n",
		"plant.yaml":    "areas: [{ id: Area1 }]\nequipment:\n  - { id: Line, area: Area1 }\n",
		"io.yaml":       rackIOList,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	rows := ckRows(initAndCheck(t, dir))
	if got := rows["StartPB"]; got != (ckRow{"StartPB", "DI", "observe", "DI1", "DI1.0", "Line", "Area1", ""}) {
		t.Errorf("bindings off, StartPB: %+v", got)
	}
	if got := rows["RunCmd"]; got.method != "force" || got.address != "DO2.0" {
		t.Errorf("bindings off, RunCmd: %+v", got)
	}

	logix := rackProject(t, rackIOList)
	// FlowAlm and FlowSw, tags the list does not declare, are listed after
	// its rows. (FlowSw gets an init: a declared input with none is not in
	// the store until a driver delivers it, and naut check's checkout rule
	// reads the store: a separate, older gap.)
	if err := os.WriteFile(filepath.Join(logix, "tags", "logix.yaml"), []byte("- { name: FlowAlm, role: output, init: false }\n- { name: FlowSw, role: input, type: BOOL, init: false, alias: \"Remote1:1:I.Data.0\" }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sh := initAndCheck(t, logix, "--target", "logix")
	rows = ckRows(sh)
	if got := rows["StartPB"]; got.address != "DI1.0 · Local:1:I.Data.0" || got.device != "DI1" {
		t.Errorf("bound, StartPB: %+v", got)
	}
	if got := rows["RunCmd"]; got.expect != "on loss of I/O: off, recorded, not enforced by nautilus (enforced: DO2 fault mode off, module properties)" || got.method != "force" {
		t.Errorf("bound, RunCmd: %+v", got)
	}
	n := 0
	for _, p := range sh.Points {
		if p.Tag == "StartPB" || p.Tag == "StopPB" || p.Tag == "RunCmd" {
			n++
			continue
		}
		if n != 3 {
			t.Errorf("%s comes before the list's rows: %v", p.Tag, sh.Points)
			break
		}
	}
	if _, ok := rows["FlowAlm"]; !ok || n != 3 {
		t.Errorf("the hand-declared output FlowAlm is not listed after the list's rows: %+v", sh.Points)
	}
	if got := rows["FlowSw"]; got.address != "Remote1:1:I.Data.0" || got.plantArea != "" {
		t.Errorf("a hand-declared tag is listed as without a list: %+v", got)
	}
}

// eipCkProject is an I/O list whose rows are bound by EtherNet/IP wiring
// members a force of which is never sent, or that are no one I/O point: a
// both: member (the logic's view, runtime.TestPushBothForceIsNoCommand), an
// event: command (its forced value at its baseline sends nothing), and a
// whole struct written by a to: member, listed with kind: given.
func eipCkProject(t *testing.T, withStruct bool) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{
		"nautilus.yaml": `name: st
tasks: [{ program: main.st, scan: 20ms }]
plant: plant.yaml
drivers: [{ type: eip, name: line-plc, host: "192.0.2.9", manifest: eip.yaml, scan-rate: 20ms }]
io-list: io.yaml
wirings:
  - type: Drive
    sources: { plc: { driver: line-plc } }
    members:
      SpeedSP: { both: plc, read: Drive_SpeedFb, write: Drive_SpeedSP }
      Run: { to: plc, tag: Drive_Run, event: true }
instances:
  - { name: D1, type: Drive }
`,
		"types.st":   "TYPE DriveCmd : STRUCT\n  A : REAL;\n  B : REAL;\nEND_STRUCT; END_TYPE\nTYPE Drive : STRUCT\n  SpeedSP : REAL;\n  Cmd : DriveCmd;\n  Run : BOOL;\nEND_STRUCT; END_TYPE\n",
		"main.st":    "PROGRAM Main\nEND_PROGRAM\n",
		"eip.yaml":   "types:\n  - name: DriveCmd\n    fields:\n      - { name: A, type: REAL }\n      - { name: B, type: REAL }\ntags: []\n",
		"plant.yaml": "areas: [{ id: A }]\nequipment:\n  - { id: Drv, area: A }\n",
		"io.yaml":    "signals:\n  - { signal: Drv.SP, at: D1.SpeedSP }\n  - { signal: Drv.Run, at: D1.Run }\n",
	} {
		if withStruct {
			// the build refuses a whole-struct to: on EtherNet/IP; init must
			// leave its row out whatever the driver says
			body = strings.Replace(body, "      Run: {", "      Cmd: { to: plc, tag: Drive_Cmd }\n      Run: {", 1)
			body = strings.Replace(body, "  - { signal: Drv.Run,", "  - { signal: Drv.Cmd, at: D1.Cmd, kind: AO }\n  - { signal: Drv.Run,", 1)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// init observes an output whose force is never sent, saying why, so its
// sheet passes naut check with no checkout error or warning; a whole
// struct row is not one I/O point and is left out (§11). A hand-written
// force on such a member is refused with its own reason, not "declare the
// tag role: output".
func TestCheckoutInitObservesWhatAForceWouldNotSend(t *testing.T) {
	dir := eipCkProject(t, false)
	sh := initAndCheck(t, dir)
	rows := ckRows(sh)
	for tag, why := range map[string]string{"D1.SpeedSP": "is a both: member: a force of it is never sent", "D1.Run": "is an event: command: a force of it is never sent"} {
		if got := rows[tag]; got.method != "observe" || got.kind == "" || !strings.Contains(got.expect, why) {
			t.Errorf("%s: %+v, want observed, saying it %s", tag, got, why)
		}
	}
	sdir := eipCkProject(t, true)
	var out, errb bytes.Buffer
	if code := checkoutMain([]string{"init", "--project", sdir}, &out, &errb); code != 0 {
		t.Fatalf("init: %d\n%s%s", code, out.String(), errb.String())
	}
	b, _ := os.ReadFile(filepath.Join(sdir, "checkout.yaml"))
	if strings.Contains(string(b), "D1.Cmd") || !strings.Contains(errb.String(), "D1.Cmd") || !strings.Contains(string(b), "tag: D1.Run") {
		t.Errorf("a whole struct row is on the sheet, or not reported as left out:\n%s\n%s", b, errb.String())
	}
	for _, c := range []struct{ tag, want string }{
		{"D1.SpeedSP", `"D1.SpeedSP" is a both: member, and a force of it is never sent`},
		{"D1.Run", `"D1.Run" is an event: command, and a force of it is never sent`},
	} {
		if err := os.WriteFile(filepath.Join(dir, "checkout.yaml"), []byte("title: T\npoints:\n  - {id: X, tag: "+c.tag+", kind: AO, method: force}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		out, code := capture(t, func() int { return runCheck([]string{dir}) })
		if code != 1 || !strings.Contains(out, c.want) || strings.Contains(out, "declare the tag role: output") {
			t.Errorf("a force on %s: naut check = %d\n%s\nwant its own reason: %s", c.tag, code, out, c.want)
		}
	}
}
