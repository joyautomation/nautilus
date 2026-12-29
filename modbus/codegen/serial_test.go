package codegen

import (
	"testing"
	"time"

	"github.com/joyautomation/nautilus/modbus"
)

// A serial source renders its line and no host:, and reads back the same.
func TestManifestRendersSerialSource(t *testing.T) {
	for _, in := range []modbus.Source{
		{ID: "A", Serial: "COM3", UnitID: 1},
		{ID: "B", Serial: "/dev/serial/by-id/usb-x:1", Baud: 9600, Parity: modbus.ParityNone, StopBits: 2, FrameGap: 5 * time.Millisecond, UnitID: 3},
	} {
		raw := ManifestYAML(modbus.Manifest{Sources: []modbus.Source{in}}, "cmd")
		m, err := modbus.ParseManifest(raw)
		if err != nil {
			t.Fatalf("%v:\n%s", err, raw)
		}
		if err := m.Validate(); err != nil || len(m.Sources) != 1 || m.Sources[0] != in {
			t.Errorf("round trip: %v, %+v from\n%s", err, m.Sources, raw)
		}
	}
}
