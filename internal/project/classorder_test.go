package project

import (
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joyautomation/nautilus/modbus"
	"github.com/joyautomation/nautilus/opcua"
)

// #1568: a driver's tag-classes: are handed to it in sorted class order, so
// a tag two classes' patterns match lands in the same class every start (a
// later assignment overrides an earlier one). Ranging the map directly
// gave a random class per start.
func TestTagClassesReachADriverInSortedOrder(t *testing.T) {
	files := fstest.MapFS{
		"nautilus.yaml": &fstest.MapFile{Data: []byte(`
name: order
tasks:
  - program: program.st
    scan: 50ms
tags:
  - { name: Temp, role: input }
  - { name: Src__Online, role: input }
driver:
  type: modbus
  manifest: modbus_manifest.yaml
  scan-rate: 500ms
  scan-classes: { a: 1s, b: 2s, c: 3s, d: 4s }
  tag-classes: { a: ["Temp"], b: ["Temp"], c: ["Temp"], d: ["Temp"] }
`)},
		"program.st": &fstest.MapFile{Data: []byte(`PROGRAM Main
VAR_EXTERNAL Temp : REAL; Src__Online : BOOL; END_VAR
END_PROGRAM`)},
		"modbus_manifest.yaml": &fstest.MapFile{Data: []byte(`sources:
  - id: Src
    host: 127.0.0.1
tags:
  - {name: Temp, source: Src, table: holding, address: 1, format: float32}
`)},
	}
	// Temp matches all four classes' patterns; the last assignment wins, so
	// the class it lands in is the last in sorted order, every load.
	// (Ranging the map directly picked a random one per start.)
	for i := 0; i < 40; i++ {
		p, err := Load(files, "")
		if err != nil {
			t.Fatal(err)
		}
		drv, ok := p.Runtime.Driver.(*modbus.Driver)
		if !ok {
			t.Fatalf("driver = %T", p.Runtime.Driver)
		}
		if got := drv.ScanClasses()["d"]; !reflect.DeepEqual(got, []string{"Temp"}) {
			t.Fatalf("load %d: Temp landed outside class d: %v", i, drv.ScanClasses())
		}
	}
}

// #1568: the OPC UA client's status row pluralises "scan class" right.
func TestOPCUAClientStatusSaysScanClasses(t *testing.T) {
	s := opcuaClientStatus(opcua.Health{State: "connected", Tags: 3, Classes: 2})
	if !strings.HasSuffix(s.Message, "in 2 scan classes") {
		t.Errorf("message = %q", s.Message)
	}
	s = opcuaClientStatus(opcua.Health{State: "connected", Tags: 1, Classes: 1})
	if !strings.HasSuffix(s.Message, "1 tag in 1 scan class") {
		t.Errorf("message = %q", s.Message)
	}
}
