//go:build !js

package iobind

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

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

func TestIO004(t *testing.T) {
	head := "modules:\n  - id: P\n    driver: modbus\n    endpoint: 10.0.0.1\nsignals:\n"
	for _, c := range []struct{ name, rows, want string }{
		{"reads share a word", "  - { signal: A.Run, kind: DI, at: P, table: holding, address: 5, format: \"bit:0\" }\n  - { signal: A.Word, kind: AI, at: P, table: holding, address: 5, format: uint16 }", ""},
		{"write on a read", "  - { signal: A.Run, kind: DI, at: P, table: holding, address: 5, format: \"bit:0\" }\n  - { signal: A.Cmd, kind: DO, at: P, table: holding, address: 5, format: \"bit:0\" }", "io.yaml:7: IO004: signal A.Cmd and signal A.Run (line 6) are both on P holding 5"},
		{"two writes, other bits", "  - { signal: A.Cmd1, kind: DO, at: P, table: holding, address: 5, format: \"bit:0\" }\n  - { signal: A.Cmd2, kind: DO, at: P, table: holding, address: 5, format: \"bit:1\" }", ""},
		{"a write spans a read", "  - { signal: A.Set, kind: AO, at: P, table: holding, address: 4, format: float32 }\n  - { signal: A.Act, kind: AI, at: P, table: holding, address: 5, format: int16 }", "IO004: signal A.Act and signal A.Set (line 6)"},
		{"other table", "  - { signal: A.Set, kind: AO, at: P, table: holding, address: 4, format: int16 }\n  - { signal: A.Act, kind: AI, at: P, table: input, address: 4, format: int16 }", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			set, probs := resolve(t, head+c.rows+"\n", Env{Bind: true, Plant: plantOf("A"), Driver: modbusDriver})
			if probs != "" {
				t.Fatal(probs)
			}
			_, ps := set.ModbusManifest(all)
			got := ""
			if err := iolist.Err(ps); err != nil {
				got = err.Error()
			}
			if c.want == "" && got != "" || !strings.Contains(got, c.want) {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestModulesOnOneDevice(t *testing.T) {
	src := "modules:\n  - { id: A1, driver: modbus, endpoint: 10.0.0.1, unit-id: 1 }\n  - { id: A2, driver: modbus, endpoint: \"10.0.0.1:502\", unit-id: 1 }\n  - { id: A3, driver: modbus, endpoint: 10.0.0.1, unit-id: 2 }\n  - { id: A4, driver: modbus }\n"
	set, probs := resolve(t, src, env(true))
	if probs != "" {
		t.Fatal(probs)
	}
	m, ps := set.ModbusManifest(all)
	got := iolist.Err(ps).Error()
	for _, want := range []string{
		"io.yaml:3: IO008: module A1 and module A2 are both on 10.0.0.1:502 unit 1",
		"io.yaml:5: IO008: module A4: a Modbus source needs endpoint:",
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
	_ = time.Second
}
