package main

import (
	"bytes"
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
		{"no such module", []string{"render", "--project", bound, "-modbus", "XYZ"}, "-modbus XYZ: no Modbus module of that id (the list's are RIO, P101)"},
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
