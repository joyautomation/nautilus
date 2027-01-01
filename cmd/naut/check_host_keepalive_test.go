package main

import (
	"strings"
	"testing"
)

// naut check refuses a sparkplug-host keepalive MQTT cannot carry, in
// sim-only too, where the host driver is never built.
func TestCheckRefusesHostKeepalive(t *testing.T) {
	files := map[string]string{
		"nautilus.yaml": `name: d
tasks:
  - program: program.st
    scan: 100ms
tags:
  - {name: m1_kw, role: input, type: REAL}
driver:
  type: sparkplug-host
  broker: tcp://mqtt.invalid:1883
  host-id: h
  group-id: G
  manifest: m.yaml
  keepalive: 500ms
`,
		"program.st": "PROGRAM main\nVAR_EXTERNAL m1_kw : REAL; END_VAR\nEND_PROGRAM\n",
		"m.yaml":     "group: G\nnodes:\n    - edgenode: W1\ntags:\n    - { name: m1_kw, node: W1, device: \"\", metric: M, type: Double, arraylen: 0, writable: false }\n",
	}
	r, code := mfCheck(t, files)
	var found bool
	for _, d := range r.Diagnostics {
		found = found || strings.Contains(d.Message, "sparkplug-host: keepalive")
	}
	if code == 0 || !found {
		t.Errorf("check: exit %d, %+v, want the keepalive refused", code, r.Diagnostics)
	}
}
