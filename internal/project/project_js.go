//go:build js

// The browser playground's half of the manifest loader (project_full.go is
// the native one). A browser tab has no network, so every field driver is
// replaced by a simulated device, and the servers that would open a port
// (OPC UA, Sparkplug) are left off. Nothing is refused: the project's logic,
// tags, alarms and tests all run, and Project.Notices says what changed.

package project

import (
	"fmt"
	"io/fs"
	"os"
	"strings"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/wirebind"
)

func checkNetworkSections(Manifest) error { return nil }

func checkDriverOutputs([]runtime.TagDef, nio.Driver) error { return nil }

func markReplicas(nio.Driver, bool) {}

func buildChannel(ChannelConfig) (runtime.ChannelIO, error) { return offlineChannel{}, nil }

func buildDriver(_ fs.FS, d DriverConfig) (nio.Driver, error) {
	if err := statusTagsOnlyOnRuntime(d); err != nil {
		return nil, err
	}
	switch strings.ToLower(d.Type) {
	case "", "memory":
		return nio.NewMemory(), nil
	case "runtime": // the runtime's own health: real in the browser too
		return newRuntimeStatus(d)
	}
	return newSimulated(d), nil
}

func driverHealth(nio.Driver) func() bool { return nil }

func commsDriver(d nio.Driver) bool {
	if u, ok := d.(interface{ Unwrap() nio.Driver }); ok {
		return commsDriver(u.Unwrap()) // beside the runtime's status driver
	}
	_, ok := d.(*simulated)
	return ok
}

func platformNotices(m Manifest) []string {
	var out []string
	configs := m.Drivers
	if m.Driver.Type != "" {
		configs = append([]DriverConfig{m.Driver}, configs...)
	}
	for _, c := range configs {
		t := strings.ToLower(c.Type)
		if t == "" || t == "memory" {
			continue
		}
		name := c.Name
		if name == "" {
			name = t
		}
		out = append(out, fmt.Sprintf("driver %s (%s) is simulated: its inputs hold their init: values and its devices read as online (a siemens CPU as in RUN). Install naut to run it against real equipment.", name, t))
	}
	for _, c := range m.Channels {
		out = append(out, fmt.Sprintf("channel %s (%s) reaches no peer in the browser: its READ and WRITE blocks report ERROR with STATUS -2. Install naut to run them against real equipment.", c.Name, strings.ToLower(c.Type)))
	}
	if m.wired != nil && len(m.wired.Instances) > 0 {
		out = append(out, "instances: their Modbus, OPC UA and EtherNet/IP connections are simulated, so a device member reads as not connected until a test gives it, and each member's address (a Modbus register, an OPC UA node, a controller tag) is checked by naut check, not here. Install naut to run them against real equipment.")
	}
	if m.OPCUA != nil {
		out = append(out, "opcua: the OPC UA server is off in the browser (nothing can connect to a tab). Install naut to serve this project's tags over OPC UA.")
	}
	if m.Sparkplug != nil {
		out = append(out, "sparkplug: Sparkplug B publishing is off in the browser (there is no MQTT broker to reach). Install naut to publish this project's tags.")
	}
	if m.Alarms != nil && strings.EqualFold(m.Alarms.Journal.Sink, "file") {
		out = append(out, "alarms: the journal is kept in memory only in the browser, not in its file. Install naut to keep it across a restart.")
	}
	return out
}

// oneDriverPerModbusDevice: the playground does not apply the one-device
// rule (#1721): every field driver is simulated, and nothing dials a device.
func noSerialUnderRedundancy(fs.FS, []DriverConfig) error { return nil }

func oneDriverPerModbusDevice(fs.FS, []nio.NamedDriver, []DriverConfig) error { return nil }

// withWiredOPCUA: in the browser every driver is simulated and an
// address is checked by naut check, not here, so an instance's own OPC UA
// connection only needs a driver of its name for its inputs and companion.
func withWiredOPCUA(configs, _ []DriverConfig, set *wirebind.Set) ([]DriverConfig, error) {
	for _, in := range set.InstancesList() {
		for _, c := range in.Conns {
			if c.DriverType == "opcua-client" && !c.Shared {
				configs = append(configs, DriverConfig{Type: "opcua-client", Name: c.ID})
			}
		}
	}
	return configs, nil
}

// wiredWarnings: the playground simulates the instances' connections, so
// it has nothing to say about how they connect (naut check does).
func wiredWarnings(*Manifest) []string { return nil }

func checkTakeoverHold(*TakeoverHoldConfig, []TagConfig, []nio.NamedDriver) error { return nil }

// The playground runs no pair: redundancy.takeover-hold is checked by the
// controller's build only (takeoverhold.go).
func checkTakeoverHoldConfig(*TakeoverHoldConfig) error { return nil }

// Sim-only is a mode of naut run and naut check (simmode.go): the playground
// has no project directory and reaches nothing anyway.
func simManifest(*Manifest, string) error { return nil }

// simMembers: the playground does not run instances beside the runtime's status
// driver yet, and the runtime says so at the start. simmode.go's costs more of
// the size limit (.github/wasm-budget.txt) than is left.
func simMembers(*simulatedBeside, *wirebind.Set) {}

func simReplaced(*Manifest, []nio.NamedDriver) []SimReplaced { return nil }

// DirFS is a project's directory.
func DirFS(dir string) fs.FS { return os.DirFS(dir) }

// SimPath refuses nothing outside sim-only.
func SimPath(dir, name string) error { return nil }

// SimReplaced is what sim-only replaced (simmode.go); there is none here.
type SimReplaced struct{}
