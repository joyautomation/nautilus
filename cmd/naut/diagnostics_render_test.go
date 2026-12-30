package main

import (
	"regexp"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/internal/eqtemplate"
	"github.com/joyautomation/nautilus/internal/hmicheck"
)

// Every equipment template adds tasks, which the built Diagnostics page lists:
// with one of each in a project the page still fits a desktop window, and is
// no wider than a phone. Runs in the rig job (naut-rig-tests.txt), which has
// Chrome; skips without one, and in -short.
func TestDiagnosticsFitsWithEveryTemplate(t *testing.T) {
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
	plantFile := readProjectFile(t, "plant", "plant.yaml")
	plantFile = strings.Replace(plantFile, "equipment:\n", "areas:\n  - { id: station }\nequipment:\n", 1)
	plantFile = regexp.MustCompile(`, type:`).ReplaceAllString(plantFile, ", area: station, type:")
	writeProjectFile(t, "plant", "plant.yaml", plantFile)
	if out, code := capture(t, func() int { return runHMIScheme([]string{"plant"}) }); code != 0 {
		t.Fatalf("scheme: exit %d\n%s", code, out)
	}
	out, code := capture(t, func() int { return runCheck([]string{"plant"}) })
	if code != 0 || !strings.Contains(out, "rendered") || strings.Contains(out, "screen /diagnostics") {
		t.Errorf("check: exit %d\n%s", code, out)
	}
}
