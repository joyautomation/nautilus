package iolist

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// vocab is a Modbus-shaped vocabulary, as iobind hands it.
var vocab = Vocab{
	Module: []string{"endpoint", "unit-id", "word-order", "byte-order", "timeout", "max-block"},
	Group:  []string{"table", "format", "scan-class", "rewrite"},
	Row:    []string{"table", "address", "format", "scan-class", "rewrite"},
}

const good = `
modules:
  - id: RIO
    driver: modbus
    endpoint: 192.168.20.20
    unit-id: 3
    desc: "Wet-well remote I/O"
    groups:
      DI: { channels: 8, table: discrete }
      AI: { channels: 2, table: input, format: int16, raw: [0, 10000] }
      DO: { channels: 4, first: 1, base: 16, table: coil }
  - { id: P101, driver: modbus, endpoint: 192.168.20.11, unit-id: 1, desc: "P-101 VFD" }
signals:
  - { signal: WetWell.Level, tag: LIT101_Level, at: RIO.AI0, range: [0, 100], unit: "%",
      instrument: LIT-101, desc: "Wet-well level", doc: "IO-01 sh.3" }
  - { signal: WetWell.HiHi, tag: LSHH101, at: RIO.DI0, instrument: LSHH-101, desc: "High-high float" }
  - { signal: WetWell.Horn, at: RIO.DO4, fail: off }
  - { signal: P101.Running, kind: DI, at: P101, table: holding, address: 2000, format: "bit:0" }
  - { signal: P101.SpeedHz, kind: AI, at: P101, table: holding, address: 2001, format: int16, scale: 0.01 }
  - { signal: P101.RunCmd, kind: DO, at: P101, table: holding, address: 2100, format: "bit:0" }
  - { signal: P101.Speed, at: P101dev.Speed }
  - { at: RIO.DI6, spare: true, desc: "spare" }
`

func decodeCheck(t *testing.T, src string) (*File, string) {
	t.Helper()
	f, err := Decode("io.yaml", []byte(src), vocab)
	if err != nil {
		return nil, err.Error()
	}
	if err := Err(f.Check()); err != nil {
		return f, err.Error()
	}
	return f, ""
}

func TestGoodListDecodesAndResolves(t *testing.T) {
	f, err := Decode("io.yaml", []byte(good), vocab)
	if err != nil {
		t.Fatal(err)
	}
	if ps := f.Check(); len(ps) > 0 {
		t.Fatalf("problems: %v", Err(ps))
	}
	if len(f.Modules) != 2 || len(f.Signals) != 8 {
		t.Fatalf("got %d modules, %d signals", len(f.Modules), len(f.Signals))
	}
	rio := f.Modules[0]
	if rio.Keys["endpoint"] != "192.168.20.20" || rio.Keys["unit-id"] != 3 {
		t.Errorf("RIO keys: %v", rio.Keys)
	}
	if got := []string{rio.Groups[0].Kind, rio.Groups[1].Kind, rio.Groups[2].Kind}; strings.Join(got, ",") != "DI,DO,AI" {
		t.Errorf("groups in kind order: %v", got)
	}
	if ai := rio.Group(AI); ai.Raw == nil || ai.Raw.Hi != 10000 || ai.Cols["format"] != "int16" {
		t.Errorf("AI group: %+v", ai)
	}
	level := f.Signals[0]
	if level.Module != 0 || level.Channel != 0 || f.EffectiveKind(&level) != AI || level.Equipment() != "WetWell" || level.Name() != "Level" {
		t.Errorf("level: module %d channel %d kind %s", level.Module, level.Channel, f.EffectiveKind(&level))
	}
	horn := f.Signals[2]
	if horn.Channel != 4 || f.EffectiveKind(&horn) != DO {
		t.Errorf("horn: channel %d kind %s", horn.Channel, f.EffectiveKind(&horn))
	}
	run := f.Signals[3]
	if run.Module != 1 || run.Channel != -1 || run.Cols["address"] != 2000 || f.EffectiveKind(&run) != DI {
		t.Errorf("running: %+v", run)
	}
	if sp := f.Signals[6]; !sp.Elsewhere || sp.Module != -1 {
		t.Errorf("a row on a non-module is bound elsewhere: %+v", sp)
	}
	if !f.Signals[7].Spare {
		t.Error("spare")
	}
}

func TestDecodeRefusesUnknownKeysWithDidYouMean(t *testing.T) {
	for _, c := range []struct{ name, src, want string }{
		{"row key", "signals:\n  - { signal: A.B, at: M.DI0, rnage: [0, 1] }\n", `io.yaml:2: signal A.B: unknown key "rnage" (did you mean range?)`},
		{"row column", "signals:\n  - { signal: A.B, at: M, adress: 3 }\n", `unknown key "adress" (did you mean address?)`},
		{"module key", "modules:\n  - { id: M, driver: modbus, endpiont: x }\n", `module M: unknown key "endpiont" (did you mean endpoint?)`},
		{"group key", "modules:\n  - id: M\n    groups:\n      DI: { chanels: 8 }\n", `module M group DI: unknown key "chanels" (did you mean channels?)`},
		{"group kind", "modules:\n  - id: M\n    groups:\n      DX: { channels: 8 }\n", `group "DX" is not a kind`},
		{"file key", "signal:\n  - {}\n", `unknown key "signal" (did you mean signals?)`},
		{"kind value", "signals:\n  - { signal: A.B, at: M, kind: DQ }\n", `kind "DQ" is DI, DO, AI or AO`},
		{"range shape", "signals:\n  - { signal: A.B, at: M.AI0, range: [0] }\n", `range is two numbers`},
		{"bool", "signals:\n  - { signal: A.B, at: M.AI0, spare: yes please }\n", `spare "yes please" is true or false`},
		{"octal row address", "signals:\n  - { signal: A.B, at: M, kind: DO, table: coil, address: 010 }\n", "io.yaml:2: IO003: signal A.B: address 010 is not written in decimal"},
		{"hex row address", "signals:\n  - { signal: A.B, at: M, kind: DO, table: coil, address: 0x11 }\n", "IO003: signal A.B: address 0x11 is not written in decimal"},
		{"quoted octal address", "signals:\n  - { signal: A.B, at: M, kind: DO, table: coil, address: \"010\" }\n", "IO003: signal A.B: address 010 is not written in decimal"},
		{"octal unit-id", "modules:\n  - { id: M, driver: modbus, endpoint: 10.0.0.1, unit-id: 010 }\n", "io.yaml:2: IO003: module M: unit-id 010 is not written in decimal"},
		{"octal group base", "modules:\n  - id: M\n    groups:\n      DI: { channels: 8, base: 010 }\n", "io.yaml:4: IO003: module M group DI: base 010 is not written in decimal"},
		{"hex group base", "modules:\n  - id: M\n    groups:\n      DI: { channels: 0x10 }\n", "IO003: module M group DI: channels 0x10 is not written in decimal"},
		{"octal range", "signals:\n  - { signal: A.B, at: M.AI0, range: [0, 0o100] }\n", "IO003: signal A.B: range 0o100 is not written in decimal"},
		{"underscore", "signals:\n  - { signal: A.B, at: M, kind: AI, table: input, address: 1_000 }\n", "IO003: signal A.B: address 1_000 is not written in decimal"},
		{"leading-zero scale", "signals:\n  - { signal: A.B, at: M.AI0, scale: 00.5 }\n", "IO003: signal A.B: scale 00.5 is not written in decimal"},
		{"twice", "signals:\n  - { signal: A.B, at: M.AI0, at: M.AI1 }\n", `at is given twice`},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := Decode("io.yaml", []byte(c.src), vocab)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want %q", err, c.want)
			}
		})
	}
}

const mods = `
modules:
  - id: RIO
    driver: modbus
    groups:
      DI: { channels: 8, table: discrete }
      DO: { channels: 4, first: 1, table: coil }
      AI: { channels: 2, table: input, raw: [0, 10000] }
      AO: { channels: 2, table: holding }
  - { id: P101, driver: modbus }
`

func TestCheckRules(t *testing.T) {
	for _, c := range []struct{ name, rows, want string }{
		{"no module", "  - { signal: A.B, at: RIX }", "IO002: signal A.B: at: RIX names no module (did you mean RIO?)"},
		{"no group", "  - { signal: A.B, at: RIO.AO9 }", "IO002: signal A.B: at: RIO.AO9: RIO's AO channels are AO0..AO1"},
		{"one past the last", "  - { signal: A.B, at: RIO.AO2 }", "IO002: signal A.B: at: RIO.AO2: RIO's AO channels are AO0..AO1"},
		{"one past the last from first", "  - { signal: A.B, at: RIO.DO5 }", "IO002: signal A.B: at: RIO.DO5: RIO's DO channels are DO1..DO4"},
		{"below first", "  - { signal: A.B, at: RIO.DO0 }", "RIO's DO channels are DO1..DO4"},
		{"not a channel", "  - { signal: A.B, at: RIO.X }", `IO002: signal A.B: at: RIO.X: "X" is not a channel (DI0..DI7, DO1..DO4, AI0..AI1, AO0..AO1)`},
		{"grouped needs channel", "  - { signal: A.B, at: RIO }", "IO002: signal A.B: at: RIO needs a channel"},
		{"networked takes no channel", "  - { signal: A.B, at: P101.DI0, kind: DI }", "IO002: signal A.B: P101 is a networked device"},
		{"networked needs kind", "  - { signal: A.B, at: P101, table: holding, address: 1 }", "IO003: signal A.B: a row on a networked device needs kind:"},
		{"kind vs channel", "  - { signal: A.B, at: RIO.DI0, kind: AI }", "IO003: signal A.B: kind AI, and channel RIO.DI0 is DI"},
		{"unknown type", "  - { signal: A.B, at: RIO.AI0, type: FLOAT, range: [0, 1] }", "IO003: signal A.B: type FLOAT is not an IEC elementary type"},
		{"type on DI", "  - { signal: A.B, at: RIO.DI0, type: INT }", "IO003: signal A.B: type INT, and a DI is BOOL"},
		{"BOOL on AI", "  - { signal: A.B, at: RIO.AI0, type: BOOL, range: [0, 1] }", "IO003: signal A.B: type BOOL, and an AI is a number"},
		{"channel twice", "  - { signal: A.B, at: RIO.DI1 }\n  - { signal: A.C, at: rio.di1 }", "IO004: signal A.C: channel rio.di1 is already signal A.B (line 12)"},
		{"spare on used channel", "  - { signal: A.B, at: RIO.DI1 }\n  - { at: RIO.DI1, spare: true }", "IO004: spare RIO.DI1: channel RIO.DI1 is already signal A.B"},
		{"scale zero", "  - { signal: A.B, at: RIO.AI0, scale: 0 }", "IO006: signal A.B: scale 0 would read every value as offset"},
		{"signal twice", "  - { signal: A.B, at: RIO.DI1 }\n  - { signal: a.b, at: RIO.DI2 }", "io.yaml:13: signal a.b is listed twice (line 12 and line 13)"},
		{"both scaling forms", "  - { signal: A.B, at: RIO.AI0, range: [0, 100], scale: 2 }", "IO006: signal A.B: give one scaling form"},
		{"range with no raw", "  - { signal: A.B, at: RIO.AO0, range: [0, 100] }", "IO006: signal A.B: range: needs a raw range"},
		{"raw alone", "  - { signal: A.B, at: RIO.AO0, raw: [0, 100] }", "IO006: signal A.B: raw: needs range:"},
		{"flat range", "  - { signal: A.B, at: RIO.AI0, range: [5, 5] }", "IO006: signal A.B: range [5, 5] is no range"},
		{"scaled DI", "  - { signal: A.B, at: RIO.DI0, scale: 2 }", "IO006: signal A.B: range, raw, scale and offset scale an analog value"},
		{"columns on a channel row", "  - { signal: A.B, at: RIO.DI0, table: coil, address: 3 }", "signal A.B: address, table on a channel row"},
		{"spare keys", "  - { at: RIO.DI2, spare: true, tag: X }", "spare RIO.DI2: a spare has only at, desc and doc, and tag is given"},
		{"spare off-module", "  - { at: X.Y, spare: true }", "IO002: spare X.Y: a spare is a module's channel"},
		{"no signal", "  - { at: RIO.DI2 }", "needs signal: (<equipment>.<name>), or spare: true"},
		{"signal shape", "  - { signal: WetWell, at: RIO.DI2 }", "signal WetWell: a signal is <equipment>.<name>"},
		{"no at", "  - { signal: A.B }", "IO002: signal A.B needs at:"},
		{"tag shape", "  - { signal: A.B, at: RIO.DI2, tag: 1x }", `tag "1x" is a letter`},
		{"fail DO", "  - { signal: A.B, at: RIO.DO1, fail: 3 }", "fail: on a DO is off, on or hold"},
		{"fail AO", "  - { signal: A.B, at: RIO.AO1, fail: off }", "fail: on an AO is hold or a value"},
		{"fail DI", "  - { signal: A.B, at: RIO.DI3, fail: off }", "fail: on a DI is the value the program should see, true or false"},
		{"fail AI", "  - { signal: A.B, at: RIO.AI1, fail: hold }", "fail: on an AI is the value the program should see, a number"},
		{"allow error", "  - { signal: A.B, at: RIO.DI3, allow: { IO004: x } }", "allow: IO004: only a warning is silenced"},
		{"allow unknown", "  - { signal: A.B, at: RIO.DI3, allow: { W123: x } }", "allow: W123 is not an I/O list warning"},
		{"allow no reason", "  - { signal: A.B, at: RIO.DI3, allow: { IO020: \"\" } }", "allow: IO020 needs a reason"},
		{"allow blank reason", "  - { signal: A.B, at: RIO.DI3, allow: { IO020: \"  \" } }", "allow: IO020 needs a reason"},
		{"allow null reason", "  - { signal: A.B, at: RIO.DI3, allow: { IO020: ~ } }", "allow: IO020 needs a reason"},
		{"allow null word", "  - { signal: A.B, at: RIO.DI3, allow: { IO010: null } }", "allow: IO010 needs a reason"},
		{"allow no value", "  - { signal: A.B, at: RIO.DI3, allow: { IO012: } }", "allow: IO012 needs a reason"},
		{"allow list reason", "  - { signal: A.B, at: RIO.DI3, allow: { IO020: [a, b] } }", "allow: IO020 needs a reason"},
		{"dotted tag on a channel", "  - { signal: A.B, at: RIO.DI2, tag: VFD1.Run }", `tag "VFD1.Run" is a letter`},
		{"columns elsewhere", "  - { signal: A.B, at: VFD1.Speed, table: holding, address: 3 }", "signal A.B: address, table on a row bound elsewhere: VFD1.Speed binds the point with its own address"},
		{"scale elsewhere", "  - { signal: A.B, at: VFD1.Speed, scale: 2 }", "IO006: signal A.B: raw, scale and offset scale a raw value, and VFD1.Speed is scaled by what binds it"},
		{"range on a bit elsewhere", "  - { signal: A.B, kind: DI, at: VFD1.Run, range: [0, 1] }", "IO006: signal A.B: range: is an analog value's, and a DI is a bit"},
		{"type elsewhere", "  - { signal: A.B, kind: DI, at: VFD1.Run, type: INT }", "IO003: signal A.B: type INT, and a DI is BOOL"},
		{"fail elsewhere", "  - { signal: A.B, kind: DO, at: VFD1.Run, fail: 3 }", "fail: on a DO is off, on or hold"},
		{"allow elsewhere", "  - { signal: A.B, at: VFD1.Run, allow: { IO004: x } }", "allow: IO004: only a warning is silenced"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, got := decodeCheck(t, mods+"signals:\n"+c.rows+"\n")
			if !strings.Contains(got, c.want) {
				t.Fatalf("got\n%s\nwant %q", got, c.want)
			}
		})
	}
}

// A row bound elsewhere may give range: alone (the engineering range, for
// checkout) and a dotted tag: (the member a program reads), and leaves its
// address and scaling to what binds it.
func TestCheckElsewhereRow(t *testing.T) {
	f, got := decodeCheck(t, mods+"signals:\n  - { signal: A.B, at: VFD1.Speed, tag: VFD1.Speed, range: [0, 60], unit: Hz, fail: hold, kind: AO }\n")
	if got != "" {
		t.Fatal(got)
	}
	if s := f.Signals[0]; !s.Elsewhere || s.Module != -1 || s.Range == nil {
		t.Errorf("%+v", s)
	}
}

func TestCheckModules(t *testing.T) {
	for _, c := range []struct{ name, src, want string }{
		{"duplicate id", "modules:\n  - { id: M, driver: modbus }\n  - { id: m, driver: modbus }\n", "io.yaml:3: module m is declared twice (line 2 and line 3)"},
		{"no id", "modules:\n  - { driver: modbus }\n", "a module needs id:"},
		{"bad id", "modules:\n  - { id: 1M, driver: modbus }\n", `module "1M": an id is a letter`},
		{"no driver", "modules:\n  - { id: M }\n", "module M needs driver:"},
		{"no channels", "modules:\n  - id: M\n    driver: modbus\n    groups:\n      DI: { table: discrete }\n", "module M group DI needs channels:"},
		{"raw on DI", "modules:\n  - id: M\n    driver: modbus\n    groups:\n      DI: { channels: 2, raw: [0, 1] }\n", "IO006: module M group DI: raw: scales an analog channel"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, got := decodeCheck(t, c.src)
			if !strings.Contains(got, c.want) {
				t.Fatalf("got\n%s\nwant %q", got, c.want)
			}
		})
	}
}

// Decimals with a zero before the point, an endpoint and a duration are
// not refused by the decimal rule.
func TestDecimalRuleLeavesOrdinaryValues(t *testing.T) {
	src := "modules:\n  - { id: M, driver: modbus, endpoint: 10.0.0.1, unit-id: 0, timeout: 500ms }\nsignals:\n  - { signal: A.B, at: M, kind: AI, table: input, address: 0, format: int16, scale: 0.01, offset: -0.5 }\n  - { signal: A.C, at: M, kind: AI, table: input, address: 10, format: int16, range: [0.0, 100], raw: [0, 32000] }\n"
	f, err := Decode("io.yaml", []byte(src), vocab)
	if err != nil {
		t.Fatal(err)
	}
	if err := Err(f.Check()); err != nil {
		t.Fatal(err)
	}
	if f.Signals[0].Cols["address"] != 0 || *f.Signals[0].Scale != 0.01 || f.Modules[0].Keys["unit-id"] != 0 {
		t.Errorf("values: %+v %+v", f.Signals[0], f.Modules[0].Keys)
	}
}

func TestEmptyFileIsAnEmptyList(t *testing.T) {
	f, err := Decode("io.yaml", []byte("# nothing yet\n"), vocab)
	if err != nil || len(f.Modules)+len(f.Signals) != 0 || len(f.Check()) != 0 {
		t.Fatalf("got %v, %v", f, err)
	}
}

// A vendor rack card (§3.4): one kind, channels from 0, the alias of
// channel {ch}; its rows take the card's kind and fill the template.
func TestRackCard(t *testing.T) {
	src := "modules:\n" +
		"  - { id: S3, part: 1756-IB16, slot: 3, kind: DI, channels: 16, alias: \"Local:3:I.Data.{ch}\" }\n" +
		"  - { id: S5, kind: AI, channels: 4, alias: \"Remote1:5:I.Ch{ch}Data\" }\n" +
		"  - { id: S6, kind: DO, channels: 8, alias: \"Local:6:O.Data.{ch}\" }\n" +
		"signals:\n" +
		"  - { signal: A.Run, at: S3.2 }\n" +
		"  - { signal: A.Level, at: S5.3, range: [0, 100], unit: \"%\", fail: 0 }\n" +
		"  - { signal: A.Raw, at: S5.0, type: INT }\n" +
		"  - { signal: A.Cmd, at: S6.0, fail: off }\n" +
		"  - { signal: A.Cmd2, at: S6.1, kind: DO }\n" +
		"  - { at: S3.15, spare: true }\n"
	f, got := decodeCheck(t, src)
	if got != "" {
		t.Fatal(got)
	}
	m := &f.Modules[0]
	if !m.Rack() || m.Networked() || m.Kind != DI || m.Channels != 16 || m.Slot != 3 || m.Part != "1756-IB16" {
		t.Errorf("card: %+v", m)
	}
	if f.Modules[1].Slot != -1 {
		t.Errorf("no slot: is -1, got %d", f.Modules[1].Slot)
	}
	for i, want := range []struct {
		kind, alias string
		ch          int
	}{{DI, "Local:3:I.Data.2", 2}, {AI, "Remote1:5:I.Ch3Data", 3}, {AI, "Remote1:5:I.Ch0Data", 0}, {DO, "Local:6:O.Data.0", 0}} {
		s := &f.Signals[i]
		if !f.RackRow(s) || s.Channel != want.ch || f.EffectiveKind(s) != want.kind || f.Modules[s.Module].AliasOf(s.Channel) != want.alias {
			t.Errorf("row %d: rack %v channel %d kind %s alias %s, want %+v", i, f.RackRow(s), s.Channel, f.EffectiveKind(s), f.Modules[s.Module].AliasOf(s.Channel), want)
		}
	}
}

func TestRackCardProblems(t *testing.T) {
	card := func(keys string) string { return "modules:\n  - { id: S3, " + keys + " }\n" }
	ok := `kind: DI, channels: 16, alias: "Local:3:I.Data.{ch}"`
	rows := func(rows string) string {
		return card(ok) + "  - { id: S6, kind: AO, channels: 4, alias: \"Local:6:O.Ch{ch}Data\" }\nsignals:\n" + rows + "\n"
	}
	for _, c := range []struct{ name, src, want string }{
		{"no kind", card(`channels: 16, alias: "Local:3:I.Data.{ch}"`), "module S3: a rack card needs kind:"},
		{"bad kind", card(`kind: XI, channels: 16, alias: "Local:3:I.Data.{ch}"`), `module S3: kind "XI" is DI, DO, AI or AO`},
		{"no channels", card(`kind: DI, alias: "Local:3:I.Data.{ch}"`), "module S3: a rack card needs channels:"},
		{"no alias", card(`kind: DI, channels: 16, slot: 3`), "module S3: a rack card needs alias: (the vendor address of channel {ch}, such as Local:3:I.Data.{ch})"},
		{"alias without ch", card(`kind: DI, channels: 16, alias: "Local:3:I.Data.0"`), "IO003: module S3: alias Local:3:I.Data.0 has no {ch}"},
		{"alias of a tag", card(`kind: DI, channels: 16, alias: "Inputs[{ch}]"`), "IO003: module S3: alias Inputs[{ch}] names no module's point"},
		{"slot disagrees", card(`slot: 4, ` + ok), "IO003: module S3: slot 4, and alias Local:3:I.Data.{ch} is a point of slot 3"},
		{"remote slot disagrees", card(`slot: 2, kind: DI, channels: 8, alias: "Remote1:1:I.Data.{ch}"`), "IO003: module S3: slot 2, and alias Remote1:1:I.Data.{ch} is a point of slot 1"},
		{"slot on a module alias", card(`slot: 2, kind: AI, channels: 4, alias: "Drive1:I.Ch{ch}"`), "IO003: module S3: slot 2, and alias Drive1:I.Ch{ch} names a module, not a slot"},
		{"negative slot", card(`slot: -2, ` + ok), "module S3: slot -2 is the card's slot"},
		{"input card on the output image", card(`kind: DI, channels: 16, alias: "Local:3:O.Data.{ch}"`), "IO003: module S3: a DI card, and alias Local:3:O.Data.{ch} addresses the output image (:O): an input card's channels are its input image (:I), an output card's its output image (:O). Write Local:3:I.Data.{ch}"},
		{"output card on the input image", card(`kind: DO, channels: 16, alias: "Local:3:I.Data.{ch}"`), "IO003: module S3: a DO card, and alias Local:3:I.Data.{ch} addresses the input image (:I)"},
		{"analog output on a module's input", card(`kind: AO, channels: 4, alias: "Drive1:I.Ch{ch}"`), "Write Drive1:O.Ch{ch}"},
		{"analog input on the configuration", card(`kind: AI, channels: 4, alias: "Local:3:C.Ch{ch}Data"`), "IO003: module S3: an AI card, and alias Local:3:C.Ch{ch}Data addresses the configuration (:C)"},
		{"lower-case image is the image", card(`kind: DI, channels: 16, alias: "Local:3:o.Data.{ch}"`), "addresses the output image (:O)"},
		{"driver on a card", card(`driver: modbus, ` + ok), "IO008: module S3: driver: modbus, and a rack card (alias:) is bound by no driver"},
		{"endpoint on a card", card(`endpoint: 10.0.0.1, ` + ok), "IO008: module S3: endpoint on a rack card"},
		{"groups on a card", "modules:\n  - id: S3\n    alias: \"Local:3:I.Data.{ch}\"\n    kind: DI\n    channels: 4\n    groups:\n      DI: { channels: 2 }\n", "module S3: groups: and the rack keys (alias, channels, kind) on one module"},
		{"card channels count from 0", rows("  - { signal: A.B, at: S3.16 }"), "IO002: signal A.B: at: S3.16: S3 has 16 channels, 0 to 15"},
		{"kind-prefixed channel", rows("  - { signal: A.B, at: S3.DI2 }"), `IO002: signal A.B: at: S3.DI2: "DI2" is not one of S3's channels (0 to 15): a rack card's channels are numbers, write S3.2`},
		{"no channel", rows("  - { signal: A.B, at: S3 }"), "IO002: signal A.B: at: S3 needs a channel (S3.0 to S3.15)"},
		{"leading zero channel", rows("  - { signal: A.B, at: S3.02 }"), `IO002: signal A.B: at: S3.02: "02" is not one of S3's channels`},
		{"negative channel", rows("  - { signal: A.B, at: S3.-1 }"), `IO002: signal A.B: at: S3.-1: "-1" is not one of S3's channels`},
		{"kind disagrees", rows("  - { signal: A.B, at: S3.1, kind: DO }"), "IO003: signal A.B: kind DO, and S3 is a DI card"},
		{"type on a bit", rows("  - { signal: A.B, at: S3.1, type: INT }"), "IO003: signal A.B: type INT, and a DI is BOOL"},
		{"BOOL analog", rows("  - { signal: A.B, at: S6.1, type: BOOL }"), "IO003: signal A.B: type BOOL, and an AO is a number"},
		{"raw on a card row", rows("  - { signal: A.B, at: S6.1, range: [0, 100], raw: [0, 32767] }"), "IO006: signal A.B: raw, scale and offset scale a raw count, and S6's channels are scaled by the card's module configuration"},
		{"scale on a card row", rows("  - { signal: A.B, at: S6.1, scale: 2 }"), "IO006: signal A.B: raw, scale and offset scale a raw count"},
		{"range on a bit card", rows("  - { signal: A.B, at: S3.1, range: [0, 1] }"), "IO006: signal A.B: range, raw, scale and offset scale an analog value, and a DI is a bit"},
		{"flat range on a card", rows("  - { signal: A.B, at: S6.1, range: [3, 3] }"), "IO006: signal A.B: range [3, 3] is no range"},
		{"fail on a card", rows("  - { signal: A.B, at: S6.1, fail: off }"), "IO003: signal A.B: fail: on an AO is hold or a value"},
		{"two rows on a card channel", rows("  - { signal: A.B, at: S3.1 }\n  - { signal: A.C, at: S3.1 }"), "IO004: signal A.C: channel S3.1 is already signal A.B"},
		{"spare on a used card channel", rows("  - { signal: A.B, at: S3.1 }\n  - { at: S3.1, spare: true }"), "IO004: spare S3.1: channel S3.1 is already signal A.B"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, got := decodeCheck(t, c.src)
			if !strings.Contains(got, c.want) {
				t.Fatalf("got\n%s\nwant %q", got, c.want)
			}
		})
	}
}

// Every IO ID the list's rules give is in the one table (Rules), and the
// table lists no ID nothing gives.
func TestRulesTableCoversEveryID(t *testing.T) {
	re := regexp.MustCompile(`(\{ID: )?"(IO0[0-9][0-9])"`) // {ID: is the table's own entry
	given := map[string]bool{}
	for _, dir := range []string{".", "../../iobind"} {
		files, _ := filepath.Glob(filepath.Join(dir, "*.go"))
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			src, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range re.FindAllStringSubmatch(string(src), -1) {
				if m[1] == "" {
					given[m[2]] = true
				}
			}
		}
	}
	table := map[string]bool{}
	for _, r := range Rules {
		table[r.ID] = true
		if !given[r.ID] {
			t.Errorf("%s is in Rules, and no rule gives it", r.ID)
		}
	}
	for id := range given {
		if !table[id] {
			t.Errorf("%s is given, and is not in Rules", id)
		}
	}
}
