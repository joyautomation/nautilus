package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/joyautomation/nautilus/checkout"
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
		"plant.yaml":                      "areas: [{ id: Station }, { id: Line }]\nequipment:\n  - { id: WetWell, area: Station }\n  - { id: Conveyor, area: Line }\n  - { id: Pump1, area: Line }\n",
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
	got, code := capture(t, func() int { return runCheck(append(append([]string{"-render=false"}, args...), dir)) })
	if code != 0 || strings.Contains(got, "checkout point \"") {
		t.Fatalf("naut check on the sheet init wrote = %d\n%s\nsheet:\n%s", code, got, b)
	}
	return &sh
}

type ckRow struct{ tag, kind, method, device, address, equipment, plantArea, expect string }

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
// non-spare row, in the list's order, with the row's kind, place,
// equipment and plant area, and an analog's range. An output's point is
// what the program writes, so a force drives the row's own point: a
// writable device point's command, never its read-back. Each sheet passes
// naut check, in both device-command modes.
func TestCheckoutInitFromTheIOList(t *testing.T) {
	for _, mode := range []string{"", "members"} {
		t.Run("device-commands="+mode, func(t *testing.T) {
			cmd := "CONV_Reference1"
			if mode != "" {
				cmd = "CONV.Cmd.Reference1"
			}
			sh := initAndCheck(t, listCkProject(t, mode))
			var order []string
			for _, p := range sh.Points {
				order = append(order, p.Tag)
			}
			want := []string{"LIT101_Level", "LSHH101", "WetWell_Horn", "FV101_Pos", cmd, "CONV.Current", "P1.Running", "P1.Cmd.Start", "P1.Speed", "P1.Cmd.SpeedRef"}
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
				"LIT101_Level":    {"LIT101_Level", "AI", "observe", "RIO", "RIO.AI0", "WetWell", "Station", "low 0, mid 5, high 10 ft (raw 0, 5000, 10000)"},
				"LSHH101":         {"LSHH101", "DI", "observe", "RIO", "RIO.DI0", "WetWell", "Station", ""},
				"WetWell_Horn":    {"WetWell_Horn", "DO", "force", "RIO", "RIO.DO1", "WetWell", "Station", "on loss of I/O: off, recorded, not enforced by nautilus"},
				"FV101_Pos":       {"FV101_Pos", "AO", "force", "RIO", "RIO.AO0", "WetWell", "Station", "low 0, mid 50, high 100 % (raw 0, 2000, 4000)"},
				cmd:               {cmd, "AO", "force", "CONV", "CONV.Reference1", "Conveyor", "Line", ""},
				"CONV.Current":    {"CONV.Current", "AI", "observe", "CONV", "CONV.Current", "Conveyor", "Line", "low 0, mid 25, high 50 A"},
				"P1.Running":      {"P1.Running", "DI", "observe", "P1", "P1.Running", "Pump1", "Line", ""},
				"P1.Cmd.Start":    {"P1.Cmd.Start", "DO", "force", "P1", "P1.Cmd.Start", "Pump1", "Line", ""},
				"P1.Speed":        {"P1.Speed", "AI", "observe", "P1", "P1.Speed", "Pump1", "Line", ""},
				"P1.Cmd.SpeedRef": {"P1.Cmd.SpeedRef", "AO", "force", "P1", "P1.Cmd.SpeedRef", "Pump1", "Line", ""},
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
