package project

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	nio "github.com/joyautomation/nautilus/io"
)

// besideHost is the base project with a sparkplug-host and a memory entry:
// the host binds Sensor, so the two outputs are left to memory.
func besideHost(drivers string) fstest.MapFS {
	files := fsys(multiBase() + "drivers:\n" + drivers)
	files["m.yaml"] = &fstest.MapFile{Data: []byte(hostManifestYAML("G", "W1", "Sensor"))}
	return files
}

const memEntry = "  - type: memory\n"

func TestMemoryBesideOwnsWhatNoOtherDriverBinds(t *testing.T) {
	host := hostDriverYAML("  ", "h", "G", "m.yaml")
	for name, drivers := range map[string]string{"memory last": host + memEntry, "memory first": memEntry + host} {
		t.Run(name, func(t *testing.T) {
			p, err := Load(besideHost(drivers), "")
			if err != nil {
				t.Fatal(err)
			}
			mem, in, out := MemoryOwned(p.Runtime.Driver)
			if mem != "memory" || len(in) != 0 || !reflect.DeepEqual(out, []string{"Actuator", "Alarm"}) {
				t.Fatalf("memory owns %q in %v out %v, want Actuator and Alarm out only", mem, in, out)
			}
			multi := p.Runtime.Driver.(*nio.Multi)
			if err := multi.WriteOutputs(nio.Values{"Actuator": 4.0, "Alarm": true}); err != nil {
				t.Fatal(err)
			}
			if u := multi.Unclaimed(); len(u) != 0 {
				t.Errorf("unclaimed = %v", u)
			}
			d, _ := multi.Child("memory")
			if v, _ := d.ReadInputs(); v["Actuator"] != 4.0 {
				t.Errorf("memory reads back %v", v)
			}
			devs, err := sparkplugDevices(p.Drivers())
			if err != nil {
				t.Fatal(err)
			}
			for _, dev := range devs {
				if dev.ID == "memory" {
					t.Errorf("memory made a Sparkplug device: %+v", dev)
				}
			}
		})
	}
}

// A binding of the tag, or of a member, in any case, is the other driver's.
func TestMemoryBesideLeavesBoundTags(t *testing.T) {
	tags := []TagConfig{
		{Name: "Sensor", Role: "input"}, {Name: "Level", Role: "input"}, {Name: "Pump", Role: "output"},
		{Name: "Flow", Role: "input"}, {Name: "Spare", Role: "input"}, {Name: "Lamp", Role: "output"},
		{Name: "P1__Online", Role: "input", Type: "BOOL"},
		{Name: "Mode", Role: "state", Type: "BOOL"}, {Name: "Sp", Role: "setpoint", Type: "REAL"},
	}
	named := []nio.NamedDriver{
		{Name: "field", Driver: &namesOnly{nio.NewMemory(), []string{"sensor", "Level[2]"}, []string{"Pump.Run"}}},
		{Name: "memory", Driver: nio.NewMemory()},
		{Name: "other", Driver: &namesOnly{nio.NewMemory(), nil, []string{"Flow"}}},
	}
	configs := []DriverConfig{{Type: "modbus"}, {}, {Type: "modbus"}}
	if err := memoryBeside(named, configs, tags); err != nil {
		t.Fatal(err)
	}
	r := named[1].Driver.(*memoryRest)
	if !slices.Equal(r.in, []string{"Spare"}) || !slices.Equal(r.out, []string{"Lamp"}) {
		t.Errorf("memory owns in %v out %v, want Spare and Lamp", r.in, r.out)
	}
}

type namesOnly struct {
	*nio.Memory
	in, out []string
}

func (n *namesOnly) InputNames() []string  { return n.in }
func (n *namesOnly) OutputNames() []string { return n.out }

// Beside a simulated driver (the playground, --sim-drivers) memory owns
// nothing: the simulated one takes what is left, and the set still composes.
func TestMemoryBesideSimulatedOwnsNothing(t *testing.T) {
	tags := []TagConfig{{Name: "Sensor", Role: "input"}, {Name: "Lamp", Role: "output"}}
	named := []nio.NamedDriver{
		{Name: "sparkplug-host", Driver: newSimulated(DriverConfig{Type: "sparkplug-host"})},
		{Name: "memory", Driver: nio.NewMemory()},
	}
	if err := memoryBeside(named, []DriverConfig{{Type: "sparkplug-host"}, {Type: "memory"}}, tags); err != nil {
		t.Fatal(err)
	}
	d, ok, err := oneSimulated(named, tags, nil)
	if !ok || err != nil {
		t.Fatalf("oneSimulated: %v %v", ok, err)
	}
	if name, in, out := MemoryOwned(d); name != "memory" || len(in)+len(out) != 0 {
		t.Errorf("memory owns %v %v", in, out)
	}
}

func TestTwoMemoryEntriesBesideAreRefused(t *testing.T) {
	_, err := Load(besideHost(hostDriverYAML("  ", "h", "G", "m.yaml")+memEntry+"  - {type: memory, name: spare}\n"), "")
	if err == nil || !strings.Contains(err.Error(), "two type: memory entries (memory, spare)") {
		t.Fatalf("err = %v", err)
	}
}

// Memory writes no device, so a safe value on its output is no driver's.
func TestMemoryBesideHasNoSafeValues(t *testing.T) {
	tags := []TagConfig{{Name: "Released", Role: "state", Type: "BOOL"}, {Name: "Lamp", Role: "output"}}
	h := &TakeoverHoldConfig{Release: "Released", Safe: map[string]any{"Lamp": false}}
	err := checkTakeoverHold(h, tags, []nio.NamedDriver{{Name: "memory", Driver: &memoryRest{Memory: nio.NewMemory(), out: []string{"Lamp"}}}})
	if err == nil || !strings.Contains(err.Error(), "no driver writes this output") {
		t.Fatalf("err = %v", err)
	}
}
