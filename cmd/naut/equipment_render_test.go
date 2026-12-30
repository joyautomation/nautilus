package main

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/internal/eqtemplate"
	"github.com/joyautomation/nautilus/internal/hmicheck"
)

// A fresh project with one of each template and its screen passes its own
// render check, light and dark: the faceplate's Auto toggle is a struct member, so it must be drawn as present,
// not faded as a tag the controller never published. Runs in the rig job
// (naut-rig-tests.txt), which has Chrome; skips without one, and in -short.
func TestEquipmentAddSchemeRendersClean(t *testing.T) {
	if testing.Short() {
		t.Skip("renders in a browser")
	}
	if hmicheck.FindBrowser() == "" {
		t.Skip("no Chrome, Chromium or Edge on this machine")
	}
	t.Chdir(t.TempDir())
	if code := quietly(func() int { return runNew([]string{"plant"}) }); code != 0 {
		t.Fatalf("naut new: exit %d", code)
	}
	for _, typ := range eqtemplate.Names() {
		if out, code := capture(t, func() int { return runEquipment([]string{"add", typ, "plant"}) }); code != 0 {
			t.Fatalf("add %s: exit %d\n%s", typ, code, out)
		}
	}
	// the scheme is drawn per area, so give the equipment one
	plantFile := readProjectFile(t, "plant", "plant.yaml")
	plantFile = strings.Replace(plantFile, "equipment:\n", "areas:\n  - { id: station }\nequipment:\n", 1)
	plantFile = strings.ReplaceAll(plantFile, ", type:", ", area: station, type:")
	if !strings.Contains(plantFile, "areas:") || strings.Count(plantFile, "area: station") != len(eqtemplate.Names()) {
		t.Fatalf("the plant file took no area:\n%s", plantFile)
	}
	writeProjectFile(t, "plant", "plant.yaml", plantFile)
	if out, code := capture(t, func() int { return runHMIScheme([]string{"plant"}) }); code != 0 {
		t.Fatalf("scheme: exit %d\n%s", code, out)
	}
	out, code := capture(t, func() int { return runCheck([]string{"plant"}) })
	if code != 0 || !strings.Contains(out, "0 errors, 0 warnings") {
		t.Errorf("check: exit %d\n%s", code, out)
	}
}
