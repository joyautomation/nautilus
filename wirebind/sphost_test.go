//go:build !js

package wirebind

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/sparkplug/host"
)

// A both: leaf's path, as the TYPE spells it, becomes the edge's own member
// names (#1458 slice 14c): ST names are case-insensitive, the edge's are not.
func TestSphostMemberPath(t *testing.T) {
	types := map[string]host.TypeDef{
		"Pump":  {Name: "Pump", Fields: []host.FieldDef{{Name: "Count", Type: "Int32"}, {Name: "Drive", Type: "Motor"}, {Name: "Taps", Type: "Double", ArrayLen: 3}}},
		"Motor": {Name: "Motor", Fields: []host.FieldDef{{Name: "SpeedSP", Type: "Double"}}},
	}
	for rel, want := range map[string]string{
		"COUNT":         "Count",
		"drive.speedsp": "Drive.SpeedSP",
		"Taps[1]":       "is an array",
		"Count.X":       "which has no members",
		"Nope":          "has no member Nope",
	} {
		got, err := sphostMemberPath(types["Pump"], types, rel)
		if err != nil {
			got = err.Error()
		}
		if !strings.Contains(got, want) {
			t.Errorf("%s: %q, want %q", rel, got, want)
		}
	}
}
