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
	head := "modules:\n  - id: RIO\n    driver: modbus\n    endpoint: 10.0.0.1\n    groups:\n      DI: { channels: 8, table: discrete }\n      AI: { channels: 2, table: input, format: int16 }\n      DO: { channels: 2, table: coil }\n  - { id: P101, driver: modbus, endpoint: 10.0.0.2 }\nsignals:\n"
	for _, c := range []struct {
		name, rows string
		edit       func(*Env)
		want       string
	}{
		{"no plant", "  - { signal: A.B, at: RIO.DI0 }", func(e *Env) { e.Plant = nil }, "IO001: signal A.B: the manifest names no plant:"},
		{"not in plant", "  - { signal: Tank9.Hi, at: RIO.DI0 }", nil, "IO001: signal Tank9.Hi: Tank9 is not an equipment id in the plant"},
		{"bound elsewhere", "  - { signal: P101.Speed, at: Pump.Speed }", func(e *Env) {
			e.Elsewhere = func(x string) (string, bool) { return "devices: row Pump", strings.EqualFold(x, "Pump") }
		}, "io.yaml:11: signal P101.Speed: at: Pump.Speed is a point of the devices: row Pump, and rows bound elsewhere arrive in slice 3 of #1706: remove this row for now"},
		{"nowhere", "  - { signal: P101.Speed, at: Nope.Speed }", nil, "IO002: signal P101.Speed: at: Nope.Speed: Nope is no module, devices: row or wiring instance"},
		{"declared elsewhere", "  - { signal: P101.Run, at: RIO.DI0 }", func(e *Env) { e.Declared = map[string]string{"P101_RUN": "tags:"} }, "IO005: signal P101.Run declares the tag P101_Run, which tags: declares too"},
		{"declared twice", "  - { signal: P101.Run, at: RIO.DI0 }\n  - { signal: P101.Other, tag: p101_run, at: RIO.DI1 }", nil, "IO005: signal P101.Other declares the tag p101_run, which signal P101.Run (line 11) declares too"},
		{"module named like a device", "  - { signal: P101.Run, at: RIO.DI0 }", func(e *Env) {
			e.Elsewhere = func(x string) (string, bool) { return "wiring instance RIO", strings.EqualFold(x, "RIO") }
		}, "IO008: module RIO has the name of the wiring instance RIO"},
		{"driver unresolved", "  - { signal: P101.Run, at: RIO.DI0 }", func(e *Env) { e.Driver = func(string) (string, bool) { return "", false } }, "IO008: module RIO: driver modbus is neither a drivers: entry nor a driver type"},
		{"driver not modbus", "  - { signal: P101.Run, at: RIO.DI0 }", func(e *Env) { e.Driver = func(string) (string, bool) { return "opcua-client", true } }, "IO008: module RIO: driver modbus is an opcua-client driver"},
		{"bind off in field build", "  - { signal: P101.Run, at: RIO.DI0 }", func(e *Env) { e.Bind = false; e.FieldDrivers = []string{"modbus"} }, "io.yaml: IO009: io-list: bind: false, and the project configures a field driver (modbus)"},
		{"raw AI channel", "  - { signal: P101.Amps, at: RIO.AI0 }", nil, "IO006: signal P101.Amps: a Modbus channel delivers its raw count"},
		{"int type on scaled AI", "  - { signal: P101.Amps, at: RIO.AI0, scale: 0.1, type: INT }", nil, "IO003: signal P101.Amps: type INT, and a scaled AI channel delivers REAL"},
		{"networked no table", "  - { signal: P101.Run, kind: DI, at: P101, address: 1 }", nil, "IO003: signal P101.Run needs table:"},
		{"networked no address", "  - { signal: P101.Run, kind: DI, at: P101, table: coil }", nil, "IO003: signal P101.Run needs address:"},
		{"DO on a read-only table", "  - { signal: P101.Run, kind: DO, at: P101, table: discrete, address: 1 }", nil, "IO003: signal P101.Run: a DO is written, and table discrete is read-only"},
		{"DI on a word", "  - { signal: P101.Run, kind: DI, at: P101, table: holding, address: 1, format: int16 }", nil, "IO003: signal P101.Run: a DI, and holding (format int16) delivers INT"},
		{"AI on a bit", "  - { signal: P101.Amps, kind: AI, at: P101, table: holding, address: 1, format: \"bit:2\" }", nil, "IO003: signal P101.Amps: an AI, and holding (format bit:2) delivers BOOL"},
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
		{"AO on input", "AO: { channels: 2, table: input, format: int16 }", "IO003: module M group AO: an AO is written, and table input is read-only"},
		{"format on coils", "DO: { channels: 2, table: coil, format: int16 }", `IO003: module M group DO: format "int16" does not fit table coil`},
		{"rewrite on DI", "DI: { channels: 2, table: discrete, rewrite: 1s }", "IO003: module M group DI: rewrite: re-asserts a command"},
		{"DI on words", "DI: { channels: 2, table: holding, format: int16 }", "IO003: module M group DI: a DI, and holding (format int16) delivers INT"},
		{"AI on coils", "AI: { channels: 2, table: coil }", "IO003: module M group AI: an AI, and coil (format bool) delivers BOOL"},
		{"packed bits", "DI: { channels: 2, table: holding, format: \"bit:0\" }", "IO003: module M group DI: format bit:0 reads one bit"},
		{"DI on a register bool", "DI: { channels: 2, table: holding, format: bool }", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			src := "modules:\n  - id: M\n    driver: modbus\n    endpoint: 10.0.0.1\n    groups:\n      " + c.group + "\n"
			_, got := resolve(t, src, env(true))
			if c.want == "" && got != "" || !strings.Contains(got, c.want) {
				t.Fatalf("got\n%s\nwant %q", got, c.want)
			}
		})
	}
}

// IO004 runs in the tag half, so a bench with bindings off holds a list to
// it as the field build does.
func TestIO004(t *testing.T) {
	head := "modules:\n  - id: P\n    driver: modbus\n    endpoint: 10.0.0.1\nsignals:\n"
	groups := func(g string) string {
		return "modules:\n  - id: R\n    driver: modbus\n    endpoint: 10.0.0.1\n    groups:\n" + g
	}
	for _, c := range []struct{ name, src, want string }{
		{"reads share a word", head + "  - { signal: A.Run, kind: DI, at: P, table: holding, address: 5, format: \"bit:0\" }\n  - { signal: A.Word, kind: AI, at: P, table: holding, address: 5, format: uint16 }\n", ""},
		{"write on a read", head + "  - { signal: A.Run, kind: DI, at: P, table: holding, address: 5, format: \"bit:0\" }\n  - { signal: A.Cmd, kind: DO, at: P, table: holding, address: 5, format: \"bit:0\" }\n", "io.yaml:7: IO004: signal A.Cmd and signal A.Run (line 6) are both on P holding 5"},
		{"two writes, other bits", head + "  - { signal: A.Cmd1, kind: DO, at: P, table: holding, address: 5, format: \"bit:0\" }\n  - { signal: A.Cmd2, kind: DO, at: P, table: holding, address: 5, format: \"bit:1\" }\n", ""},
		{"a write spans a read", head + "  - { signal: A.Set, kind: AO, at: P, table: holding, address: 4, format: float32 }\n  - { signal: A.Act, kind: AI, at: P, table: holding, address: 5, format: int16 }\n", "IO004: signal A.Act and signal A.Set (line 6) are both on P holding 5"},
		{"a 64-bit write spans a read", head + "  - { signal: A.Set, kind: AO, at: P, table: holding, address: 4, format: float64 }\n  - { signal: A.Act, kind: AI, at: P, table: holding, address: 7, format: int16 }\n", "IO004: signal A.Act and signal A.Set (line 6) are both on P holding 7"},
		{"next to a 64-bit write", head + "  - { signal: A.Set, kind: AO, at: P, table: holding, address: 4, format: float64 }\n  - { signal: A.Act, kind: AI, at: P, table: holding, address: 8, format: int16 }\n", ""},
		{"other table", head + "  - { signal: A.Set, kind: AO, at: P, table: holding, address: 4, format: int16 }\n  - { signal: A.Act, kind: AI, at: P, table: input, address: 4, format: int16 }\n", ""},
		{"groups overlap", groups("      AI: { channels: 4, table: holding, format: int32 }\n      AO: { channels: 2, base: 6, table: holding, format: int16 }\n"), "IO004: module R: groups AI and AO both use holding 6..7"},
		{"groups abut", groups("      AI: { channels: 4, table: holding, format: int32 }\n      AO: { channels: 2, base: 8, table: holding, format: int16 }\n"), ""},
		{"groups on bit tables", groups("      DI: { channels: 8, table: coil }\n      DO: { channels: 8, base: 7, table: coil }\n"), "IO004: module R: groups DI and DO both use coil 7..7"},
		{"groups on other tables", groups("      DI: { channels: 8, table: discrete }\n      DO: { channels: 8, table: coil }\n"), ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			for _, bind := range []bool{true, false} {
				e := Env{Bind: bind, Plant: plantOf("A"), Driver: modbusDriver}
				_, got := resolve(t, c.src, e)
				if c.want == "" && got != "" || !strings.Contains(got, c.want) {
					t.Fatalf("bind %v: got %q, want %q", bind, got, c.want)
				}
			}
		})
	}
}

// A channel lands at base + (ch - first) times its format's width: one
// address for a bit, one register for 16 bits, two for 32, four for 64.
func TestChannelWidthPerFormat(t *testing.T) {
	for _, c := range []struct {
		table, format string
		width         int
	}{
		{"coil", "", 1}, {"discrete", "bool", 1},
		{"holding", "bool", 1}, {"input", "int16", 1}, {"input", "uint16", 1},
		{"input", "int32", 2}, {"input", "uint32", 2}, {"holding", "float32", 2},
		{"holding", "float64", 4},
	} {
		kind, extra := "AI", ", scale: 1"
		if c.table == "coil" || c.table == "discrete" || c.format == "bool" {
			kind, extra = "DI", ""
		}
		format := ""
		if c.format != "" {
			format = ", format: " + c.format
		}
		src := "modules:\n  - id: R\n    driver: modbus\n    endpoint: 10.0.0.1\n    groups:\n      " + kind + ": { channels: 4, first: 1, base: 10, table: " + c.table + format + " }\n" +
			"signals:\n  - { signal: A.X, at: R." + kind + "3" + extra + " }\n"
		set, probs := resolve(t, src, Env{Bind: true, Plant: plantOf("A"), Driver: modbusDriver})
		if probs != "" {
			t.Fatalf("%s %s: %s", c.table, c.format, probs)
		}
		if got, want := set.at[0].addr, 10+2*c.width; got != want || set.at[0].width != c.width {
			t.Errorf("%s %q: channel 3 of a group from 1 at base 10 lands at %d (width %d), want %d (width %d)", c.table, c.format, got, set.at[0].width, want, c.width)
		}
	}
}

func TestModuleNeedsEndpoint(t *testing.T) {
	for _, bind := range []bool{true, false} {
		_, got := resolve(t, "modules:\n  - { id: A4, driver: modbus }\n", Env{Bind: bind, Driver: modbusDriver})
		if !strings.Contains(got, "io.yaml:2: IO008: module A4 needs endpoint:") {
			t.Errorf("bind %v: %q", bind, got)
		}
	}
}

func TestIntegerRowStartsAtIntegerZero(t *testing.T) {
	set, probs := resolve(t, station, env(true))
	if probs != "" {
		t.Fatal(probs)
	}
	for _, tg := range set.Tags {
		if tg.Name == "P101_Status" && (tg.Type != "UINT" || tg.Init != 0) {
			t.Errorf("an unscaled uint16 row: type %s, init %#v", tg.Type, tg.Init)
		}
	}
}
