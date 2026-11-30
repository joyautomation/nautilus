//go:build !js

package hw

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/ir"
)

func TestWiringNoWritesIsNoCommand(t *testing.T) {
	res, err := Wiring("snmp", "", []WiringTag{{"SW1", "Switch"}, {"SW1_Port01", "SwitchPort"}, {"SW1_Port02", "SwitchPort"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(res.YAML), "to:") || len(res.Commands) != 0 || strings.Contains(res.TypesST, "Cmd :") {
		t.Errorf("no writes, but a command:\n%s\n%s", res.YAML, res.TypesST)
	}
	if !strings.Contains(string(res.YAML), "{ name: SW1_Port02, type: SwitchPortWired, params: { tag: SW1_Port02 } }") {
		t.Errorf("an instance per tag:\n%s", res.YAML)
	}
	if !strings.Contains(string(res.YAML), "sources: { snmp: { driver: snmp } }") {
		t.Errorf("the source names the protocol's drivers: entry by default:\n%s", res.YAML)
	}
}

func TestWiringDriverNameIsTheEntrys(t *testing.T) {
	res, err := Wiring("redfish", "bmc", []WiringTag{{"NODE1", "Server"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(res.YAML), "sources: { redfish: { driver: bmc } }") {
		t.Errorf("the entry name:\n%s", res.YAML)
	}
}

// One wiring serves every tag that has the same commands; the write name is
// the instance's, so two outlets with writes of their own share a type.
func TestWiringTagsWithTheSameCommandsShareAType(t *testing.T) {
	tags := []WiringTag{{"PDU1_Outlet01", "PDUOutlet"}, {"PDU1_Outlet02", "PDUOutlet"}, {"PDU1_Outlet03", "PDUOutlet"}}
	writes := []WiringWrite{
		{Name: "O1_Cmd", Tag: "PDU1_Outlet01", Member: "On", Set: map[string]int64{"true": 1, "false": 2}},
		{Name: "O2_Cmd", Tag: "PDU1_Outlet02", Member: "On", Set: map[string]int64{"true": 1, "false": 2}},
	}
	res, err := Wiring("snmp", "", tags, writes)
	if err != nil {
		t.Fatal(err)
	}
	y := string(res.YAML)
	if strings.Count(y, "- type: ") != 2 {
		t.Errorf("outlets 1 and 2 share a wiring, outlet 3 has its own:\n%s", y)
	}
	for _, want := range []string{"write_On: O1_Cmd", "write_On: O2_Cmd", "PDUOutletWired1", "PDUOutletWired2"} {
		if !strings.Contains(y, want) {
			t.Errorf("lacks %q:\n%s", want, y)
		}
	}
	if len(res.Commands) != 2 || res.Commands[0].Instance != "PDU1_Outlet01" || res.Commands[0].Write != "O1_Cmd" || res.Commands[0].Member != "Cmd.On" {
		t.Errorf("claimed writes: %+v", res.Commands)
	}
}

func TestWiringRedfishResets(t *testing.T) {
	tags := []WiringTag{{"NODE1", "Server"}}
	all, err := Wiring("redfish", "", tags, []WiringWrite{{Name: "NODE1_PowerCmd", Tag: "NODE1", Member: "PowerOn", Redfish: true}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Cmd.PowerOn:", "Cmd.GracefulOff:", "Cmd.ForceOff:", "Cmd.Restart:", "value: 2, event: true, readback: PowerOn"} {
		if !strings.Contains(string(all.YAML), want) {
			t.Errorf("lacks %q:\n%s", want, all.YAML)
		}
	}
	one, err := Wiring("redfish", "", tags, []WiringWrite{{Name: "NODE1_PowerCmd", Tag: "NODE1", Redfish: true, Value: 4}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(one.YAML), "Cmd.") != 1 || !strings.Contains(string(one.YAML), "Cmd.Restart:") || strings.Contains(string(one.YAML), "readback") {
		t.Errorf("a fixed value makes its own member alone, and no readback when the write names none:\n%s", one.YAML)
	}
	bad, err := Wiring("redfish", "", tags, []WiringWrite{{Name: "NODE1_PowerCmd", Tag: "NODE1", Redfish: true, Value: 9}})
	if err != nil || len(bad.Commands) != 0 || len(bad.Notes) != 1 || !strings.Contains(bad.Notes[0], "no ComputerSystem.Reset") {
		t.Errorf("a value no reset has: %v %+v", err, bad)
	}
}

// What cannot be a member is said, not guessed: writes stay as the manifest
// has them, and the scalar keeps sending.
func TestWiringSaysWhatItCannotWire(t *testing.T) {
	tags := []WiringTag{{"PDU1_Outlet01", "PDUOutlet"}}
	for name, w := range map[string]WiringWrite{
		"action without set":        {Name: "A", Tag: "PDU1_Outlet01", Member: "On"},
		"setting on a bool, no set": {Name: "B", Tag: "PDU1_Outlet01", Member: "On", Setting: true},
		"no member":                 {Name: "C", Tag: "PDU1_Outlet01", Setting: true},
		"unknown member":            {Name: "D", Tag: "PDU1_Outlet01", Member: "Nope", Setting: true},
		"a name (string) member":    {Name: "E", Tag: "PDU1_Outlet01", Member: "Name", Setting: true},
	} {
		res, err := Wiring("snmp", "", tags, []WiringWrite{w})
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if len(res.Commands) != 0 || len(res.Notes) != 1 || strings.Contains(string(res.YAML), "to:") {
			t.Errorf("%s: wired something it cannot: %+v\n%s", name, res, res.YAML)
		}
	}
}

func TestWiringRefusals(t *testing.T) {
	if _, err := Wiring("snmp", "", []WiringTag{{"X", "NoSuchType"}}, nil); err == nil || !strings.Contains(err.Error(), "no type of the hw contract set") {
		t.Errorf("an unknown hw type: %v", err)
	}
	if _, err := Wiring("snmp", "", []WiringTag{{"X", "PDUOutlet"}}, []WiringWrite{{Name: "W", Tag: "NOPE", Member: "On"}}); err == nil || !strings.Contains(err.Error(), "NOPE") {
		t.Errorf("a write on no tag: %v", err)
	}
	// Two writes on one member make one Cmd member name twice.
	two := []WiringWrite{
		{Name: "W1", Tag: "X", Member: "On", Set: map[string]int64{"true": 1, "false": 2}},
		{Name: "W2", Tag: "X", Member: "On", Set: map[string]int64{"true": 3, "false": 4}},
	}
	if _, err := Wiring("snmp", "", []WiringTag{{"X", "PDUOutlet"}}, two); err == nil || !strings.Contains(err.Error(), "both make the command member Cmd.On") {
		t.Errorf("two writes, one member: %v", err)
	}
	// The wiring's command group is Cmd: a hw member of that name collides.
	Types = append(Types, Type{Name: "HasCmd", Fields: []Field{{Name: "cmd", Kind: ir.TypeBool}}})
	defer func() { Types = Types[:len(Types)-1] }()
	if _, err := Wiring("snmp", "", []WiringTag{{"X", "HasCmd"}}, nil); err == nil || !strings.Contains(err.Error(), "member named Cmd") {
		t.Errorf("a member named Cmd: %v", err)
	}
}

// A setting is a level of the type the device takes.
func TestWiringSettingTypes(t *testing.T) {
	res, err := Wiring("snmp", "", []WiringTag{{"X", "PDUOutlet"}}, []WiringWrite{{Name: "W", Tag: "X", Member: "On", Setting: true, Set: map[string]int64{"true": 1, "false": 2}}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.TypesST, "On : BOOL;") || strings.Contains(string(res.YAML), "event") {
		t.Errorf("a bool setting is a level BOOL:\n%s\n%s", res.TypesST, res.YAML)
	}
	res, err = Wiring("snmp", "", []WiringTag{{"X", "SwitchPort"}}, []WiringWrite{{Name: "W", Tag: "X", Member: "Index", Setting: true}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.TypesST, "Index : DINT;") {
		t.Errorf("an integer setting is an integer member:\n%s", res.TypesST)
	}
}
