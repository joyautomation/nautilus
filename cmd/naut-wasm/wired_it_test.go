//go:build js && wasm

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An IT-hardware source (snmp, redfish, prometheus) runs on a controller: the
// playground refuses it in one line, since its manifests and drivers are not
// linked here (#1458 slice 15a).
func TestThePlaygroundRefusesAnITSource(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{
		"nautilus.yaml": `name: w
tasks: [{ program: main.st, scan: 50ms }]
wirings:
  - type: Port
    sources: { sw: { driver: snmp } }
    fill: { from: sw, tag: SW1_Port01 }
instances:
  - { name: Uplink, type: Port }
`,
		"types.st": "TYPE Base : STRUCT\n  Up : BOOL;\nEND_STRUCT; END_TYPE\nTYPE Port : STRUCT EXTENDS Base\nEND_STRUCT; END_TYPE\n",
		"main.st":  "PROGRAM Main\nEND_PROGRAM\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_, err := load(dir)
	if err == nil || !strings.Contains(err.Error(), "snmp/redfish/prometheus sources run on a controller, not in the playground") {
		t.Fatalf("err = %v, want the one-line refusal", err)
	}
	defer stop()
}
