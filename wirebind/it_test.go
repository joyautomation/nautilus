//go:build !js

package wirebind

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/wiring"
)

// write: on a to: member names an IT-hardware manifest write (#1458 slice
// 15b). wiring.Check lets it through for any driver, so every other driver
// refuses it here, never accepting and ignoring it.
func TestWriteOnAToIsRefusedOffIT(t *testing.T) {
	typ := &ir.Type{Kind: ir.TypeStruct, Struct: &ir.StructDef{Name: "Pump", Fields: []ir.StructField{{Name: "Start", Type: ir.BoolT}}}}
	for _, drv := range []string{"modbus", "opcua-client", "eip", "sparkplug-host"} {
		t.Run(drv, func(t *testing.T) {
			f, err := wiring.Decode("w.yaml", []byte(`wirings:
  - type: Pump
    sources: { s: { driver: `+drv+` } }
    members:
      Start: { to: s, write: SOME_Cmd }
instances:
  - { name: P1, type: Pump }
`))
			if err != nil {
				t.Fatal(err)
			}
			_, problems := Resolve([]*wiring.File{f}, Env{Types: map[string]*ir.Type{"Pump": typ}})
			want := "write: on a to: member names an IT-hardware manifest write (snmp, redfish); a " + drv + " command takes its address keys directly"
			for _, p := range problems {
				if strings.Contains(p.Msg, want) {
					return
				}
			}
			t.Fatalf("problems %v, want one containing %q", problems, want)
		})
	}
}

// An instance's wire: override that brings write: onto a non-IT to: member
// is refused too, not ignored (Fable review of #1554).
func TestWireOverrideWriteRefusedOffIT(t *testing.T) {
	typ := &ir.Type{Kind: ir.TypeStruct, Struct: &ir.StructDef{Name: "Pump", Fields: []ir.StructField{{Name: "Start", Type: ir.BoolT}}}}
	f, err := wiring.Decode("w.yaml", []byte(`wirings:
  - type: Pump
    sources: { s: { driver: modbus } }
    members:
      Start: { to: s, table: coil, address: 1 }
instances:
  - { name: P1, type: Pump, wire: { Start: { write: SOME_Cmd } } }
`))
	if err != nil {
		t.Fatal(err)
	}
	_, problems := Resolve([]*wiring.File{f}, Env{Types: map[string]*ir.Type{"Pump": typ}})
	want := "instance P1: wire: Start: write: on a to: member names an IT-hardware manifest write"
	for _, p := range problems {
		if strings.Contains(p.Msg, want) {
			return
		}
	}
	t.Fatalf("problems %v, want one containing %q", problems, want)
}
