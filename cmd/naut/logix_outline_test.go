package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/fbd"
	"github.com/joyautomation/nautilus/lang/l5x"
)

const outlineFixture = "../../lang/l5x/testdata/logixview.L5X"

// `naut logix graph --list` is the extension's one call for the Logix
// tree: it must print the outline, not the default ladder render.
func TestLogixGraphListPrintsTheOutline(t *testing.T) {
	out, code := capture(t, func() int { return runLogixGraph([]string{"--list", outlineFixture}) })
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	var o l5x.Outline
	if err := json.Unmarshal([]byte(out), &o); err != nil {
		t.Fatalf("not an outline: %v\n%s", err, out)
	}
	if o.Controller != "ViewDemo" || len(o.Programs) != 3 || len(o.AOIs) != 1 || len(o.AOIs[0].Instances) != 2 {
		t.Errorf("outline = %+v", o)
	}
}

// A routine name next to --list would be ignored; refuse it instead of
// printing an outline the caller thinks is filtered.
func TestLogixGraphListRefusesARoutine(t *testing.T) {
	out, code := capture(t, func() int {
		return runLogixGraph([]string{"--list", outlineFixture, "MainProgram/MainRoutine"})
	})
	if code != 2 || out != "" {
		t.Errorf("exit %d, stdout %q; want 2 and nothing on stdout", code, out)
	}
	// -aois means nothing to an outline, which always lists AOIs.
	out, code = capture(t, func() int { return runLogixGraph([]string{"--list", "-aois", outlineFixture}) })
	if code != 2 || out != "" {
		t.Errorf("--list -aois: exit %d, stdout %q; want 2 and nothing on stdout", code, out)
	}
}

// A routine written in FBD comes out as the FBD model, which the
// extension draws in the FBD preview; a ladder routine as before.
func TestLogixGraphDrawsAnFBDRoutineAsFBD(t *testing.T) {
	out, code := capture(t, func() int {
		return runLogixGraph([]string{outlineFixture, "Program:MainProgram/FlowLogic"})
	})
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	var m fbd.Model
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		t.Fatalf("not an FBD model: %v", err)
	}
	if m.Name != "FlowLogic" || m.Scope != "Program:MainProgram" || len(m.Networks) != 2 || len(m.Nodes) == 0 {
		t.Errorf("FBD model = name %q scope %q %d networks %d nodes", m.Name, m.Scope, len(m.Networks), len(m.Nodes))
	}
	out, code = capture(t, func() int {
		return runLogixGraph([]string{outlineFixture, "Program:Aux/Tally"})
	})
	if code != 0 || !strings.Contains(out, `"rungs"`) {
		t.Errorf("a ladder routine: exit %d, %s", code, out)
	}
}
