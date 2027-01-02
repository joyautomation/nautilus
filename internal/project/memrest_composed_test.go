package project

import (
	"slices"
	"testing"
)

// driver: {type: memory} with instances: composes a Modbus driver beside it:
// the project loads, and memory owns the plain tags only.
func TestMemoryDriverBesideComposedModbus(t *testing.T) {
	manifest := `name: plant
tasks:
  - {program: main.st, scan: 100ms}
` + pumpWiring + `instances:
  - { name: P101, type: Pump, params: { endpoint: "192.0.2.10" } }
driver: {type: memory}
tags:
  - {name: Level, role: input, type: REAL, init: 1}
  - {name: Lamp, role: output, type: BOOL}
`
	p, err := Load(wiredProject(manifest, "PROGRAM Main\nEND_PROGRAM\n"), "")
	if err != nil {
		t.Fatal(err)
	}
	_, in, out := MemoryOwned(p.Runtime.Driver)
	if !slices.Equal(in, []string{"Level"}) || !slices.Equal(out, []string{"Lamp"}) {
		t.Errorf("memory owns inputs %v outputs %v, want Level and Lamp", in, out)
	}
}
