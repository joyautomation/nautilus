package main

import (
	"strings"
	"testing"
)

// A tag written to a member of a template that no struct tag reads can never
// be confirmed: check says so, and a pragma on the tag's entry switches it off.
func TestCheckWarnsOfAnUnreadMember(t *testing.T) {
	const member = "  - { name: W1_Pump1_SpeedSP, node: W1, metric: Pump1, member: SpeedSP, type: Pump, writable: true }\n"
	run := func(bindings, before, more string) string {
		t.Helper()
		out, code := checkIn(t, map[string]string{
			"nautilus.yaml": `tasks:
  - program: program.st
driver:
  type: sparkplug-host
  broker: "tcp://mqtt.invalid:1883"
  group-id: G
  host-id: h1
  manifest: sparkplug_manifest.yaml
tags:
` + before + "  - { name: W1_Pump1_SpeedSP, role: output, init: 0.0 }\n" + more,
			"sparkplug_manifest.yaml": "group: G\nnodes:\n  - { edgenode: W1, prefix: W1 }\ntypes:\n" +
				"  - { name: Pump, fields: [{ name: SpeedSP, type: Double }] }\ntags:\n" + bindings,
			"program.st": "PROGRAM Main\nVAR_EXTERNAL W1_Pump1_SpeedSP : LREAL; END_VAR\nW1_Pump1_SpeedSP := 1.0;\nEND_PROGRAM\n",
		})
		if code != 0 {
			t.Fatalf("exit %d:\n%s", code, out)
		}
		return out
	}
	const says = "W1_Pump1_SpeedSP writes a member of template metric W1/Pump1, which no struct tag reads"
	if out := run(member, "", ""); strings.Count(out, says) != 1 {
		t.Errorf("want the warning once:\n%s", out)
	}
	if out := run(member, "  # (* @allow sparkplug/member-unread: the site never reports it *)\n", ""); strings.Contains(out, says) || strings.Contains(out, "switches nothing off") {
		t.Errorf("@allow did not switch it off:\n%s", out)
	}
	if out := run(member, "  # (* @allow sparkplug/member-unread *)\n", ""); strings.Contains(out, says) || !strings.Contains(out, "gives no reason") {
		t.Errorf("want only the no-reason warning:\n%s", out)
	}
	if out := run(member, "", "check: { disable: [sparkplug/member-unread] }\n"); strings.Contains(out, says) {
		t.Errorf("check: disable: did not switch it off:\n%s", out)
	}
	if out := run("  - { name: W1_Pump1, node: W1, metric: Pump1, type: Pump }\n"+member, "", ""); strings.Contains(out, says) {
		t.Errorf("warned although a struct tag reads the metric:\n%s", out)
	}
}
