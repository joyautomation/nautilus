package main

import (
	"strings"
	"testing"
)

// #1795 (a): a project that allows downloads confirmed by flags but pins
// neither agent: nor serial: is warned, once per missing key, naming the
// key, and check.disable silences each on its own.
func TestCheckLogixDownloadPin(t *testing.T) {
	const head = "name: d\ntasks:\n  - program: main.st\n    scan: 100ms\ntarget:\n  logix:\n    controller: C\n"
	const prog = "PROGRAM main\nVAR x : BOOL; END_VAR\nx := TRUE;\nEND_PROGRAM\n"
	run := func(body string) (string, int) {
		return checkIn(t, map[string]string{"nautilus.yaml": head + body, "main.st": prog})
	}
	const noAgent, noSerial = "[logix/downloads-no-agent]", "[logix/downloads-no-serial]"

	out, code := run("    downloads: allowed\n")
	if code != 0 || !strings.Contains(out, noAgent) || !strings.Contains(out, noSerial) ||
		!strings.Contains(out, "set target.logix.agent") || !strings.Contains(out, "set target.logix.serial") {
		t.Fatalf("both keys missing: exit %d:\n%s", code, out)
	}
	out, _ = run("    downloads: allowed\n    agent: http://h:8188\n")
	if strings.Contains(out, noAgent) || !strings.Contains(out, noSerial) {
		t.Errorf("agent set: only serial warns:\n%s", out)
	}
	out, _ = run("    downloads: allowed\n    serial: \"0123ABCD\"\n")
	if !strings.Contains(out, noAgent) || strings.Contains(out, noSerial) {
		t.Errorf("serial set: only agent warns:\n%s", out)
	}
	out, _ = run("    downloads: allowed\n    agent: http://h:8188\n    serial: \"0123ABCD\"\n")
	if strings.Contains(out, "downloads-no") {
		t.Errorf("both set: no warning:\n%s", out)
	}
	for _, d := range []string{"", "    downloads: refused\n"} {
		if out, _ = run(d); strings.Contains(out, "downloads-no") {
			t.Errorf("downloads not allowed (%q): no warning:\n%s", d, out)
		}
	}
	out, code = checkIn(t, map[string]string{"nautilus.yaml": "check:\n  disable: [logix/downloads-no-agent]\n" + head + "    downloads: allowed\n", "main.st": prog})
	if code != 0 || strings.Contains(out, noAgent) || !strings.Contains(out, noSerial) {
		t.Errorf("disable one: exit %d:\n%s", code, out)
	}
	out, _ = checkIn(t, map[string]string{"nautilus.yaml": "check:\n  disable: [logix/downloads-no-agent, logix/downloads-no-serial]\n" + head + "    downloads: allowed\n", "main.st": prog})
	if strings.Contains(out, "downloads-no") {
		t.Errorf("disable both:\n%s", out)
	}
}
