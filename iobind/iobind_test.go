package iobind

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/internal/iolist"
)

const station = `
modules:
  - id: RIO
    driver: modbus
    endpoint: 192.168.20.20
    unit-id: 3
    groups:
      DI: { channels: 8, table: discrete }
      AI: { channels: 2, table: input, format: int16, raw: [0, 10000] }
      AO: { channels: 2, first: 1, base: 100, table: holding, format: float32 }
  - { id: P101, driver: modbus, endpoint: 192.168.20.11, unit-id: 1 }
signals:
  - { signal: WetWell.Level, tag: LIT101_Level, at: RIO.AI0, range: [0, 100], unit: "%", desc: "Wet-well level" }
  - { signal: WetWell.HiHi, tag: LSHH101, at: RIO.DI0 }
  - { signal: WetWell.Valve, at: RIO.AO2, scale: 1 }
  - { signal: P101.Running, kind: DI, at: P101, table: holding, address: 2000, format: "bit:0" }
  - { signal: P101.VfdFault, kind: DI, at: P101, table: holding, address: 2000, format: "bit:3" }
  - { signal: P101.SpeedHz, kind: AI, at: P101, table: holding, address: 2001, format: int16, scale: 0.01 }
  - { signal: P101.Status, kind: AI, at: P101, table: holding, address: 2003, format: uint16 }
  - { signal: P101.RunCmd, kind: DO, at: P101, table: holding, address: 2100, format: "bit:0", init: false }
  - { signal: P101.SpeedCmd, kind: AO, at: P101, table: holding, address: 2101, format: int16, scale: 0.01, rewrite: 1s }
  - { at: RIO.DI6, spare: true }
`

func plantOf(ids ...string) func(string) bool {
	return func(id string) bool {
		for _, x := range ids {
			if strings.EqualFold(x, id) {
				return true
			}
		}
		return false
	}
}

func modbusDriver(name string) (string, bool) {
	if strings.EqualFold(name, "modbus") {
		return "modbus", true
	}
	return "", false
}

func env(bind bool) Env {
	return Env{Bind: bind, Plant: plantOf("WetWell", "P101"), Driver: modbusDriver}
}

func resolve(t *testing.T, src string, e Env) (*Set, string) {
	t.Helper()
	f, err := iolist.Decode("io.yaml", []byte(src), Vocab())
	if err != nil {
		t.Fatal(err)
	}
	if err := iolist.Err(f.Check()); err != nil {
		t.Fatal(err)
	}
	set, ps := Resolve(f, e)
	if err := iolist.Err(ps); err != nil {
		return set, err.Error()
	}
	return set, ""
}

func tagLine(t Tag) string {
	return strings.Join([]string{t.Name, t.Role, t.Type}, " ")
}

func TestResolveTags(t *testing.T) {
	set, probs := resolve(t, station, env(true))
	if probs != "" {
		t.Fatal(probs)
	}
	var got []string
	for _, tg := range set.Tags {
		got = append(got, tagLine(tg))
	}
	want := []string{
		"LIT101_Level input REAL",
		"LSHH101 input BOOL",
		"WetWell_Valve output REAL",
		"P101_Running input BOOL",
		"P101_VfdFault input BOOL",
		"P101_SpeedHz input REAL",
		"P101_Status input UINT",
		"P101_RunCmd output BOOL",
		"P101_SpeedCmd output REAL",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("tags:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if set.Tags[0].Unit != "%" || set.Tags[0].Desc != "Wet-well level" || set.Tags[0].Init != 0.0 || set.Tags[1].Init != false {
		t.Errorf("meta and inits: %+v %+v", set.Tags[0], set.Tags[1])
	}
	if set.TagOf(9) != "" || set.TagOf(3) != "P101_Running" {
		t.Errorf("TagOf: %q %q", set.TagOf(9), set.TagOf(3))
	}
	if s := set.Signalled(); !s["wetwell"] || !s["p101"] || len(s) != 2 {
		t.Errorf("signalled: %v", s)
	}
}

func TestBindingsOffDeclaresInputsAsState(t *testing.T) {
	e := env(false)
	e.Driver = nil // not resolved with bindings off: a bench need not have it
	set, probs := resolve(t, station, e)
	if probs != "" {
		t.Fatal(probs)
	}
	for _, tg := range set.Tags {
		want := "state"
		if strings.HasSuffix(tg.Name, "Cmd") || tg.Name == "WetWell_Valve" {
			want = "output"
		}
		if tg.Role != want {
			t.Errorf("%s: role %s, want %s", tg.Name, tg.Role, want)
		}
	}
	for i, d := range set.Drivers {
		if d != "" {
			t.Errorf("module %d bound to %q with bindings off", i, d)
		}
	}
}

func TestResolveRules(t *testing.T) {
	head := "modules:\n  - id: RIO\n    driver: modbus\n    groups:\n      DI: { channels: 8, table: discrete }\n      AI: { channels: 2, table: input, format: int16 }\n      DO: { channels: 2, table: coil }\n  - { id: P101, driver: modbus }\nsignals:\n"
	for _, c := range []struct {
		name, rows string
		edit       func(*Env)
		want       string
	}{
		{"no plant", "  - { signal: A.B, at: RIO.DI0 }", func(e *Env) { e.Plant = nil }, "IO001: signal A.B: the manifest names no plant:"},
		{"not in plant", "  - { signal: Tank9.Hi, at: RIO.DI0 }", nil, "IO001: signal Tank9.Hi: Tank9 is not an equipment id in the plant"},
		{"bound elsewhere", "  - { signal: P101.Speed, at: Pump.Speed }", func(e *Env) {
			e.Elsewhere = func(x string) (string, bool) { return "devices: row Pump", strings.EqualFold(x, "Pump") }
		}, "io.yaml:10: signal P101.Speed: at: Pump.Speed is a point of the devices: row Pump, and rows bound elsewhere arrive in slice 3 of #1706: remove this row for now"},
		{"nowhere", "  - { signal: P101.Speed, at: Nope.Speed }", nil, "IO002: signal P101.Speed: at: Nope.Speed: Nope is no module, devices: row or wiring instance"},
		{"declared elsewhere", "  - { signal: P101.Run, at: RIO.DI0 }", func(e *Env) { e.Declared = map[string]string{"P101_RUN": "tags:"} }, "IO005: signal P101.Run declares the tag P101_Run, which tags: declares too"},
		{"declared twice", "  - { signal: P101.Run, at: RIO.DI0 }\n  - { signal: P101.Other, tag: p101_run, at: RIO.DI1 }", nil, "IO005: signal P101.Other declares the tag p101_run, which signal P101.Run (line 10) declares too"},
		{"module named like a device", "  - { signal: P101.Run, at: RIO.DI0 }", func(e *Env) {
			e.Elsewhere = func(x string) (string, bool) { return "wiring instance RIO", strings.EqualFold(x, "RIO") }
		}, "IO008: module RIO has the name of the wiring instance RIO"},
		{"driver unresolved", "  - { signal: P101.Run, at: RIO.DI0 }", func(e *Env) { e.Driver = func(string) (string, bool) { return "", false } }, "IO008: module RIO: driver modbus is neither a drivers: entry nor a driver type"},
		{"driver not modbus", "  - { signal: P101.Run, at: RIO.DI0 }", func(e *Env) { e.Driver = func(string) (string, bool) { return "opcua-client", true } }, "IO008: module RIO: driver modbus is a opcua-client driver"},
		{"bind off in field build", "  - { signal: P101.Run, at: RIO.DI0 }", func(e *Env) { e.Bind = false; e.FieldDrivers = []string{"modbus"} }, "io.yaml: IO009: io-list: bind: false, and the project configures a field driver (modbus)"},
		{"raw AI channel", "  - { signal: P101.Amps, at: RIO.AI0 }", nil, "IO006: signal P101.Amps: a Modbus channel delivers its raw count"},
		{"int type on scaled AI", "  - { signal: P101.Amps, at: RIO.AI0, scale: 0.1, type: INT }", nil, "IO003: signal P101.Amps: type INT, and a scaled AI channel delivers REAL"},
		{"networked no table", "  - { signal: P101.Run, kind: DI, at: P101, address: 1 }", nil, "IO003: signal P101.Run needs table:"},
		{"networked no address", "  - { signal: P101.Run, kind: DI, at: P101, table: coil }", nil, "IO003: signal P101.Run needs address:"},
		{"DO on a read-only table", "  - { signal: P101.Run, kind: DO, at: P101, table: discrete, address: 1 }", nil, "IO003: signal P101.Run: a DO is written, and table discrete is read-only"},
		{"DI on a word", "  - { signal: P101.Run, kind: DI, at: P101, table: holding, address: 1, format: int16 }", nil, "IO003: signal P101.Run: a DI, and holding (format int16) delivers INT"},
		{"AI on a bit", "  - { signal: P101.Amps, kind: AI, at: P101, table: holding, address: 1, format: \"bit:2\" }", nil, "IO003: signal P101.Amps: a AI, and holding (format bit:2) delivers BOOL"},
		{"no format on a register", "  - { signal: P101.Amps, kind: AI, at: P101, table: holding, address: 1 }", nil, "IO003: signal P101.Amps: table holding needs format:"},
		{"bad format", "  - { signal: P101.Amps, kind: AI, at: P101, table: holding, address: 1, format: int8 }", nil, `IO003: signal P101.Amps: format "int8" is int16`},
		{"rewrite on a read", "  - { signal: P101.Amps, kind: AI, at: P101, table: holding, address: 1, format: int16, rewrite: 1s }", nil, "IO003: signal P101.Amps: rewrite: re-asserts a command"},
		{"INT on a scaled register", "  - { signal: P101.Amps, kind: AI, at: P101, table: holding, address: 1, format: int16, scale: 0.1, type: INT }", nil, "IO003: signal P101.Amps: type INT, and holding (format int16, scaled or a float) delivers REAL"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := env(true)
			e.Plant = plantOf("A", "P101")
			if c.edit != nil {
				c.edit(&e)
			}
			_, got := resolve(t, head+c.rows+"\n", e)
			if !strings.Contains(got, c.want) {
				t.Fatalf("got\n%s\nwant %q", got, c.want)
			}
		})
	}
}

func TestGroupColumns(t *testing.T) {
	for _, c := range []struct{ name, group, want string }{
		{"no table", "DI: { channels: 2 }", "IO003: module M group DI needs table:"},
		{"AO on input", "AO: { channels: 2, table: input, format: int16 }", "IO003: module M group AO: a AO is written, and table input is read-only"},
		{"format on coils", "DO: { channels: 2, table: coil, format: int16 }", `IO003: module M group DO: format "int16" does not fit table coil`},
		{"rewrite on DI", "DI: { channels: 2, table: discrete, rewrite: 1s }", "IO003: module M group DI: rewrite: re-asserts a command"},
	} {
		t.Run(c.name, func(t *testing.T) {
			src := "modules:\n  - id: M\n    driver: modbus\n    groups:\n      " + c.group + "\n"
			_, got := resolve(t, src, env(true))
			if !strings.Contains(got, c.want) {
				t.Fatalf("got\n%s\nwant %q", got, c.want)
			}
		})
	}
}
