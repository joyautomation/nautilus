//go:build !js

package project

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/devbind"
	"github.com/joyautomation/nautilus/modbus"
)

// serialFile is a Modbus manifest file with one serial source.
func serialFile(id, port, unit, tag string) string {
	return "sources:\n  - {id: " + id + ", serial: " + port + ", unitid: " + unit + "}\ntags:\n  - {name: " + tag + ", source: " + id + ", table: coil, address: 0, writable: true}\n"
}

// A serial source in a redundant project is refused at load, naming the
// source and why; without redundancy: it loads.
func TestSerialRefusedUnderRedundancy(t *testing.T) {
	one := "name: d\ntasks: [{ program: main.st }]\ndriver: { type: modbus, manifest: a.yaml }\n"
	for name, extra := range map[string]string{"alone": "", "redundant": "redundancy:\n  lease: l\n"} {
		fsys := twoDriversProject(one+extra, serialFile("Skid", "/dev/ttyUSB0", "1", "Run"), "")
		_, err := Load(fsys, "")
		if extra == "" {
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			continue
		}
		for _, want := range []string{"source Skid", "/dev/ttyUSB0", "cannot be fenced"} {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("%s: got %v, want %q in it", name, err, want)
			}
		}
	}
}

// A serial port has one opener: two drivers on it are refused even at
// different unit ids; two ports load.
func TestSerialPortHasOneDriver(t *testing.T) {
	a := serialFile("Skid", "/dev/ttyUSB0", "1", "RunA")
	_, err := Load(twoDriversProject(twoDriversManifest, a, serialFile("Skid2", "/dev/ttyUSB0", "2", "RunB")), "")
	if err == nil || !strings.Contains(err.Error(), "serial port /dev/ttyUSB0 is used by driver a and driver b") {
		t.Fatalf("one port, two drivers: %v", err)
	}
	if _, err := Load(twoDriversProject(twoDriversManifest, a, serialFile("Skid2", "/dev/ttyUSB1", "1", "RunB")), ""); err != nil {
		t.Fatalf("two ports: %v", err)
	}
}

// A live apply does not probe a serial source: the running driver holds the
// port, so a second opener would only be told it is busy.
func TestSerialSourceIsNotProbed(t *testing.T) {
	for port, want := range map[string]string{"/dev/ttyUSB0": devbind.ValidateStatic, "": devbind.ValidateLive} {
		c := &IOCandidate{
			configs: map[string]DriverConfig{"a": {Type: "modbus"}},
			units:   map[string]ioUnit{unitKey("a", "S"): {driver: "a", device: "S", src: modbus.Source{ID: "S", Serial: port, Host: "192.0.2.1"}}},
		}
		got := probeTargets(c, []IOChange{{Driver: "a", Device: "S"}}, nil)
		if len(got) != 1 || got[0].Mode != want {
			t.Errorf("serial %q: %+v, want mode %s", port, got, want)
		}
	}
}
