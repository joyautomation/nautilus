package main

import (
	"encoding/json"
	"io/fs"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/internal/hmicheck"
	"github.com/joyautomation/nautilus/internal/hmistyle"
)

// pumpScheme is a project with a pump, a scheme over it and style values for
// the pump by its asset type and by its plant id.
func pumpScheme(t *testing.T) string {
	t.Helper()
	dir := newMinimal(t)
	if out, code := addPump(t, dir); code != 0 {
		t.Fatalf("add: exit %d\n%s", code, out)
	}
	plantFile := readProjectFile(t, dir, "plant.yaml")
	plantFile = strings.Replace(plantFile, "equipment:\n", "areas:\n  - { id: station }\nequipment:\n", 1)
	plantFile = strings.Replace(plantFile, "{ id: P101,", "{ id: P101, area: station,", 1)
	writeProjectFile(t, dir, "plant.yaml", plantFile)
	if out, code := capture(t, func() int { return runHMIScheme([]string{dir}) }); code != 0 {
		t.Fatalf("scheme: exit %d\n%s", code, out)
	}
	writeProjectFile(t, dir, "nautilus.yaml", readProjectFile(t, dir, "nautilus.yaml")+"style: style.yaml\n")
	writeProjectFile(t, dir, "style.yaml", "types:\n  Pump: { outline-width: 2 }\nequipment:\n  P101: { spin: false }\n")
	return dir
}

func copyPump(t *testing.T, dir, symbol, name string) (string, int) {
	t.Helper()
	return capture(t, func() int { return runHMI([]string{"copy", symbol, name, dir}) })
}

// snapshot is every file of the project.
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := fs.WalkDir(os.DirFS(dir), ".", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			out[p] = readProjectFile(t, dir, p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestHMICopyPointsTheProjectAtTheCopy(t *testing.T) {
	dir := pumpScheme(t)
	style := readProjectFile(t, dir, "style.yaml")
	mimic := readProjectFile(t, dir, "station.mimic.json")
	asset := readProjectFile(t, dir, "asset-types/Pump.asset.yaml")
	out, code := copyPump(t, dir, "Pump", "MyPump")
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	for _, want := range []string{"added symbols/MyPump.svelte", "added symbols/MyPump.component.json", "rewrote asset-types/Pump.asset.yaml", "rewrote station.mimic.json", "naut no longer updates it"} {
		if !strings.Contains(out, want) {
			t.Errorf("copy did not say %q\n%s", want, out)
		}
	}
	// only the component name changes
	if got := readProjectFile(t, dir, "station.mimic.json"); got != strings.Replace(mimic, `"Pump"`, `"MyPump"`, 1) || got == mimic {
		t.Errorf("the drawing:\n%s", got)
	}
	if got := readProjectFile(t, dir, "asset-types/Pump.asset.yaml"); got != strings.Replace(asset, "component: Pump", "component: MyPump", 1) || got == asset {
		t.Errorf("the asset type:\n%s", got)
	}
	if readProjectFile(t, dir, "style.yaml") != style {
		t.Error("style.yaml changed")
	}
	// the copy builds, and the pump's values still belong to a known option
	check, cc := capture(t, func() int { return runCheck([]string{"-render=false", dir}) })
	if cc != 0 || strings.Contains(check, "style.yaml: warning") || !strings.Contains(check, "/components") {
		t.Errorf("check: exit %d\n%s", cc, check)
	}
}

// Refusals write nothing: the name is taken (by either file, whatever its
// case), is the kit's or isn't a name, or the symbol can't be copied.
func TestHMICopyRefusals(t *testing.T) {
	dir := pumpScheme(t)
	writeProjectFile(t, dir, "Taken.svelte", "<p>mine</p>\n")
	writeProjectFile(t, dir, "Sidecar.component.json", "{}\n")
	before := snapshot(t, dir)
	for _, c := range [][2]string{{"Pump", "Taken"}, {"Pump", "taken"}, {"Pump", "Sidecar"}, {"Pump", "Valve"}, {"Pump", "../x"}, {"Pump", "myPump"}, {"Nope", "MyNope"}} {
		if out, code := copyPump(t, dir, c[0], c[1]); code == 0 {
			t.Errorf("%v was taken\n%s", c, out)
		}
	}
	after := snapshot(t, dir)
	if len(after) != len(before) {
		t.Errorf("files: %d, then %d", len(before), len(after))
	}
	for name, body := range before {
		if after[name] != body {
			t.Errorf("%s changed", name)
		}
	}
}

// The ports of a copy are the kit's own, and every symbol that has options can
// be copied.
func TestHMICopyKnowsTheKit(t *testing.T) {
	ts, err := os.ReadFile("../../hmi/src/lib/mimic.ts")
	if err != nil {
		t.Fatal(err)
	}
	_, table, ok := strings.Cut(string(ts), "BUILTIN_PORTS")
	if !ok {
		t.Fatal("no BUILTIN_PORTS")
	}
	for name := range hmistyle.KitComponents() {
		sym, ok := copyable[name]
		if !ok {
			t.Errorf("%s has style options and naut hmi copy can't copy it", name)
			continue
		}
		block := regexp.MustCompile(`(?s)\n\t` + name + `: \[(.*?)\n\t\]`).FindStringSubmatch(table)
		if block == nil {
			t.Fatalf("no ports of %s in mimic.ts", name)
		}
		entries := regexp.MustCompile(`\{ name: '(\w+)', part: '(\w+)', x: ([\d.]+), y: ([\d.]+) \}`).FindAllStringSubmatch(block[1], -1)
		if len(entries) != len(sym.ports) {
			t.Fatalf("%s: kit has %d ports, copy %d", name, len(entries), len(sym.ports))
		}
		for i, e := range entries {
			p := sym.ports[i]
			got := []string{p["name"].(string), p["part"].(string), copyNum(p["x"]), copyNum(p["y"])}
			if strings.Join(got, " ") != strings.Join(e[1:], " ") {
				t.Errorf("%s port %d: copy %v, kit %v", name, i, got, e[1:])
			}
		}
	}
}

// A fresh copy of the Pump names no option, and an option wired to nothing is
// named. Runs in the rig job (naut-rig-tests.txt), which has Chrome; skips
// without one, and in -short.
func TestHMICopyOptionCheck(t *testing.T) {
	if testing.Short() {
		t.Skip("renders in a browser")
	}
	if hmicheck.FindBrowser() == "" {
		t.Skip("no Chrome, Chromium or Edge on this machine")
	}
	dir := pumpScheme(t)
	if out, code := copyPump(t, dir, "Pump", "MyPump"); code != 0 {
		t.Fatalf("copy: exit %d\n%s", code, out)
	}
	check := func() string {
		out, code := capture(t, func() int { return runCheck([]string{dir}) })
		if code != 0 || !strings.Contains(out, "rendered") {
			t.Fatalf("check: exit %d\n%s", code, out)
		}
		return out
	}
	if out := check(); strings.Contains(out, "changes nothing") {
		t.Errorf("a fresh copy:\n%s", out)
	}
	const sidecar = "symbols/MyPump.component.json"
	body := readProjectFile(t, dir, sidecar)
	writeProjectFile(t, dir, sidecar, strings.Replace(body, `"options": [`, `"options": [{"id":"unwired","ui":"switch","name":"Unwired thing","default":true},`, 1))
	out := check()
	if !strings.Contains(out, `option "Unwired thing" (unwired) of MyPump changes nothing`) || strings.Count(out, "changes nothing") != 1 {
		t.Errorf("an unwired option:\n%s", out)
	}
}

func copyNum(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
