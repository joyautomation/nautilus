package main

import (
	"strings"
	"testing"
)

// A memory entry beside other drivers: check says what it owns, as a
// notice, and keeps the warnings it gave about the other drivers' bindings.
func TestCheckMemoryBeside(t *testing.T) {
	files := map[string]string{
		"nautilus.yaml": `name: d
tasks:
  - program: program.st
    scan: 100ms
tags:
  - {name: m1_kw, role: input, type: REAL}
  - {name: Renamed, role: input, type: REAL, alias: "Old"}
  - {name: Lamp, role: output}
drivers:
  - type: sparkplug-host
    broker: tcp://mqtt.invalid:1883
    host-id: h
    group-id: G
    manifest: m.yaml
  - type: memory
`,
		"program.st": "PROGRAM main\nVAR_EXTERNAL m1_kw : REAL; Renamed : REAL; Lamp : BOOL; END_VAR\nLamp := m1_kw > Renamed;\nEND_PROGRAM\n",
		"m.yaml":     "group: G\nnodes:\n    - edgenode: W1\ntags:\n    - { name: M1_KW, node: W1, device: \"\", metric: M, type: Double, arraylen: 0, writable: false }\n",
	}
	r, _ := mfCheck(t, files)
	d := mfFind(r, "driver/memory-tags")
	if d == nil || d.Severity != sevInfo || !strings.Contains(d.Message, "Lamp, Renamed") || strings.Contains(d.Message, "m1_kw") {
		t.Fatalf("notice = %+v, want info naming Lamp, Renamed only", d)
	}
	if mfFind(r, "driver/binding-case") == nil {
		t.Errorf("no binding-case error: %+v", r.Diagnostics)
	}
	var alias bool
	for _, x := range r.Diagnostics {
		if x.Severity == sevWarning && strings.Contains(x.Message, "Renamed") {
			alias = true
		}
	}
	if !alias {
		t.Errorf("no undelivered-alias warning for Renamed: %+v", r.Diagnostics)
	}
}
