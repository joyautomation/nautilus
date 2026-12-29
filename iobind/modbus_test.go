//go:build !js

package iobind

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/internal/iolist"
	"github.com/joyautomation/nautilus/modbus"
	"github.com/joyautomation/nautilus/wirebind"
)

func all(string) bool { return true }

func bindingLine(b modbus.TagBinding) string {
	s := fmt.Sprintf("%s %s %s %d %s", b.Name, b.Source, b.Table, b.Address, b.Format)
	if b.Scale != 0 || b.Offset != 0 {
		s += fmt.Sprintf(" scale %g offset %g", b.Scale, b.Offset)
	}
	if b.Writable {
		s += " writable"
	}
	if b.WriteOnly {
		s += " write-only"
	}
	if b.Rewrite > 0 {
		s += " rewrite " + b.Rewrite.String()
	}
	return s
}

func TestModbusManifest(t *testing.T) {
	set, probs := resolve(t, station, env(true))
	if probs != "" {
		t.Fatal(probs)
	}
	m, ps := set.ModbusManifest(all)
	if err := iolist.Err(ps); err != nil {
		t.Fatal(err)
	}
	if len(m.Sources) != 2 || m.Sources[0].ID != "RIO" || m.Sources[0].Host != "192.168.20.20" || m.Sources[0].UnitID != 3 || m.Sources[1].ID != "P101" {
		t.Fatalf("sources: %+v", m.Sources)
	}
	var got []string
	for _, b := range m.Tags {
		got = append(got, bindingLine(b))
	}
	want := []string{
		"LIT101_Level RIO input 0 int16 scale 0.01 offset 0",
		"LSHH101 RIO discrete 0 ",
		// AO2 on a group whose first channel is 1, at base 100, two words
		// a channel (float32): 100 + (2-1)*2.
		"WetWell_Valve RIO holding 102 float32 scale 1 offset 0 writable",
		"P101_Running P101 holding 2000 bit:0",
		"P101_VfdFault P101 holding 2000 bit:3",
		"P101_SpeedHz P101 holding 2001 int16 scale 0.01 offset 0",
		"P101_Status P101 holding 2003 uint16",
		"P101_RunCmd P101 holding 2100 bit:0 writable",
		"P101_SpeedCmd P101 holding 2101 int16 scale 0.01 offset 0 writable rewrite 1s",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("bindings:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// The driver takes it as it takes a manifest file.
	if _, err := modbus.New(m); err != nil {
		t.Fatalf("modbus.New: %v", err)
	}
}

func TestRangeScaling(t *testing.T) {
	src := "modules:\n  - id: M\n    driver: modbus\n    endpoint: 10.0.0.1\n    groups:\n      AI: { channels: 2, table: input, format: int16, raw: [4000, 20000] }\nsignals:\n  - { signal: A.Flow, at: M.AI0, range: [-50, 150] }\n  - { signal: A.Temp, at: M.AI1, range: [0, 100], raw: [0, 1000] }\n"
	set, probs := resolve(t, src, Env{Bind: true, Plant: plantOf("A"), Driver: modbusDriver})
	if probs != "" {
		t.Fatal(probs)
	}
	m, _ := set.ModbusManifest(all)
	// 4000 -> -50 and 20000 -> 150.
	b := m.Tags[0]
	for _, c := range [][2]float64{{4000, -50}, {20000, 150}, {12000, 50}} {
		if got := c[0]*b.Scale + b.Offset; got < c[1]-1e-9 || got > c[1]+1e-9 {
			t.Errorf("raw %g reads %g, want %g", c[0], got, c[1])
		}
	}
	if m.Tags[1].Scale != 0.1 || m.Tags[1].Offset != 0 {
		t.Errorf("the row's raw wins over the group's: %+v", m.Tags[1])
	}
}

func TestModulesOnOneDevice(t *testing.T) {
	src := "modules:\n  - { id: A1, driver: modbus, endpoint: 10.0.0.1, unit-id: 1 }\n  - { id: A2, driver: modbus, endpoint: \"10.0.0.1:502\", unit-id: 1 }\n  - { id: A3, driver: modbus, endpoint: 10.0.0.1, unit-id: 2 }\n  - { id: A4, driver: modbus, endpoint: \"10.0.0.1:x\" }\n"
	set, probs := resolve(t, src, env(true))
	if probs != "" {
		t.Fatal(probs)
	}
	m, ps := set.ModbusManifest(all)
	got := iolist.Err(ps).Error()
	for _, want := range []string{
		"io.yaml:3: IO008: module A1 and module A2 are both on 10.0.0.1:502 unit 1",
		"io.yaml:5: IO008: module A4: endpoint \"10.0.0.1:x\" is not host or host:port",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("got\n%s\nwant %q", got, want)
		}
	}
	if len(m.Sources) != 2 {
		t.Errorf("sources: %+v", m.Sources)
	}
}

func TestOwnsAndBindOff(t *testing.T) {
	set, _ := resolve(t, station, env(true))
	if m, _ := set.ModbusManifest(func(string) bool { return false }); len(m.Sources)+len(m.Tags) != 0 {
		t.Errorf("a driver that owns no module gets nothing: %+v", m)
	}
	e := env(false)
	off, _ := resolve(t, station, e)
	if m, _ := off.ModbusManifest(all); len(m.Sources)+len(m.Tags) != 0 {
		t.Errorf("bindings off binds nothing: %+v", m)
	}
}

// The tag half keeps its own copy of what the modbus package says, since
// the playground does not link it: pin the two together.
func TestFormatTypeMatchesIECType(t *testing.T) {
	formats := []string{"", "bool", "int16", "uint16", "int32", "uint32", "float32", "float64", "bit:0", "bit:15", "bit:16", "int8", "bit"}
	for _, table := range []string{"holding", "input", "coil", "discrete"} {
		for _, f := range formats {
			got, err := formatType(table, f)
			b := modbus.TagBinding{Table: table, Format: f}
			want := b.IECType()
			if table == "coil" || table == "discrete" {
				// IECType reads a word format on a bit table; New refuses it.
				if f != "" && f != "bool" {
					want = ""
				}
			}
			if got != want || (err != nil) != (want == "") {
				t.Errorf("%s %q: formatType %q (%v), IECType %q", table, f, got, err, want)
			}
		}
	}
}

// The tag half's widths and overlap are the modbus package's and
// wirebind's, which it cannot link under js.
func TestPlaceMatchesModbus(t *testing.T) {
	formats := []string{"", "bool", "int16", "uint16", "int32", "uint32", "float32", "float64", "bit:0", "bit:3"}
	for _, table := range []string{"holding", "input", "coil", "discrete"} {
		for _, f := range formats {
			want := 1
			if pf, err := modbus.ParseFormat(f); err == nil && table != "coil" && table != "discrete" {
				want = pf.Words()
			}
			if got := formatWidth(table, f); got != want {
				t.Errorf("%s %q: width %d, modbus %d", table, f, got, want)
			}
		}
	}
	mk := func(table string, addr int, format string) (modbus.TagBinding, place) {
		b := modbus.TagBinding{Table: table, Address: uint16(addr), Format: format}
		p := place{table: table, addr: addr, format: format, width: formatWidth(table, format), bit: -1}
		if n, ok := strings.CutPrefix(format, "bit:"); ok {
			fmt.Sscan(n, &p.bit)
		}
		return b, p
	}
	for _, ta := range []string{"holding", "input"} {
		for _, tb := range []string{"holding", "input"} {
			for a := 0; a < 6; a++ {
				for _, fa := range formats[2:] {
					for _, fb := range formats[2:] {
						ba, pa := mk(ta, 4, fa)
						bb, pb := mk(tb, a, fb)
						if got, want := pa.overlaps(pb), wirebind.Overlap(ba, bb); got != want {
							t.Fatalf("%s 4 %s vs %s %d %s: place %v, wirebind %v", ta, fa, tb, a, fb, got, want)
						}
					}
				}
			}
		}
	}
}

func TestVocabMatchesWirebind(t *testing.T) {
	source, member := wirebind.ModbusKeys()
	if !slices.Equal(source, modbusModuleKeys) {
		t.Errorf("module keys %v, wirebind's source keys %v", modbusModuleKeys, source)
	}
	// A row's scale and offset are the list's own keys (§1.2); the rest of
	// a member's address keys are a row's columns.
	var cols []string
	for _, k := range member {
		if k != "scale" && k != "offset" {
			cols = append(cols, k)
		}
	}
	slices.Sort(cols)
	row := slices.Sorted(slices.Values(modbusRowKeys))
	if !slices.Equal(cols, row) {
		t.Errorf("row columns %v, wirebind's member keys less scale/offset %v", row, cols)
	}
	for _, k := range modbusGroupKeys {
		if !slices.Contains(modbusRowKeys, k) {
			t.Errorf("group column %s is not a row column", k)
		}
	}
}

// A module is on a serial port as well as on an endpoint.
func TestModbusModuleOnSerial(t *testing.T) {
	src := "modules:\n  - { id: M, driver: modbus, serial: /dev/ttyUSB0, baud: 9600, unit-id: 2, groups: { DI: { channels: 2, table: discrete } } }\nsignals:\n  - { signal: A.Run, at: M.DI0 }\n"
	set, probs := resolve(t, src, Env{Bind: true, Plant: plantOf("A"), Driver: modbusDriver})
	if probs != "" {
		t.Fatal(probs)
	}
	m, ps := set.ModbusManifest(all)
	if len(ps) != 0 || len(m.Sources) != 1 || m.Sources[0].Serial != "/dev/ttyUSB0" || m.Sources[0].Baud != 9600 || m.Sources[0].Host != "" {
		t.Fatalf("%v, %+v", ps, m.Sources)
	}
}
