package main

import (
	"strings"
	"testing"
)

// A second program of the project that does not use the controller-scoped
// instance: neither it nor the project is refused (#1665).
const otherLadder = `PROGRAM Other
VAR_EXTERNAL
    Start : BOOL;
    Count : DINT;
END_VAR
LD
  RUNG bump Start { Count := Count + 1 }
END_LD
END_PROGRAM
`

// `naut check --target logix` refuses a controller-scoped entry no program
// in the project declares as a VAR, naming it; an entry one program
// declares passes, whatever the other programs declare (#1665).
func TestCheckRefusesAControllerScopedEntryNoProgramDeclares(t *testing.T) {
	ok := "    controller-scoped:\n      - { name: Step }\n"
	dir := writeFiles(t, map[string]string{"nautilus.yaml": fillManifest("http://127.0.0.1:1", ok), "Fill.ld": fillLadder, "Other.ld": otherLadder})
	out, code := capture(t, func() int { return runCheck([]string{"--target", "logix", dir}) })
	if code != 0 || strings.Contains(out, "controller-scoped") {
		t.Fatalf("Step, declared by Fill: exit %d\n%s", code, out)
	}

	ghost := "    controller-scoped:\n      - { name: Step }\n      - { name: Ghost }\n"
	dir = writeFiles(t, map[string]string{"nautilus.yaml": fillManifest("http://127.0.0.1:1", ghost), "Fill.ld": fillLadder, "Other.ld": otherLadder})
	out, code = capture(t, func() int { return runCheck([]string{"--target", "logix", dir}) })
	if code != 1 || !strings.Contains(out, "controller-scoped names Ghost, which no program in the project declares as a VAR") || strings.Contains(out, "names Step") {
		t.Fatalf("Ghost: exit %d\n%s", code, out)
	}
}

// The deploy refuses the same entry, before anything reaches the agent.
func TestLogixDeployRefusesAControllerScopedEntryNoProgramDeclares(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	ghost := "    controller-scoped:\n      - { name: Ghost }\n"
	dir := writeFiles(t, map[string]string{"nautilus.yaml": fillManifest("http://127.0.0.1:1", ghost), "Fill.ld": fillLadder})
	out, code := captureStderr(t, func() int { return runLogixDeploy([]string{dir}) })
	if code == 0 || !strings.Contains(out, "controller-scoped names Ghost, which no program in the project declares as a VAR") {
		t.Fatalf("exit %d\n%s", code, out)
	}
}
