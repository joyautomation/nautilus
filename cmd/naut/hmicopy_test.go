package main

import (
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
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
	for _, c := range [][2]string{{"Pump", "Taken"}, {"Pump", "TaKen"}, {"Pump", "Sidecar"}, {"Pump", "Valve"}, {"Pump", "../x"}, {"Pump", "myPump"}, {"Nope", "MyNope"}} {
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

// A project inside this one keeps its own drawings, and an asset type whose
// component the rewrite misses is named, not left in silence.
func TestHMICopyLeavesNestedProjectsAndNamesByHand(t *testing.T) {
	dir := pumpScheme(t)
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeProjectFile(t, dir, "sub/nautilus.yaml", "name: sub\n")
	nested := readProjectFile(t, dir, "station.mimic.json")
	writeProjectFile(t, dir, "sub/sub.mimic.json", nested)
	writeProjectFile(t, dir, "asset-types/Spaced.asset.yaml", "component : Pump\n")
	out, code := copyPump(t, dir, "Pump", "MyPump")
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if readProjectFile(t, dir, "sub/sub.mimic.json") != nested || strings.Contains(out, "sub/") {
		t.Errorf("the nested project was rewritten\n%s", out)
	}
	if !strings.Contains(out, "asset-types/Spaced.asset.yaml still names Pump") {
		t.Errorf("a form the rewrite misses is not named\n%s", out)
	}
}

// A write that fails takes back what was written, so the copy can be run again.
func TestHMICopyUndoesAHalfCopy(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes a read-only file")
	}
	dir := pumpScheme(t)
	full := filepath.Join(dir, "station.mimic.json") // rewritten after the asset type
	if err := os.Chmod(full, 0o444); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, dir)
	out, code := copyPump(t, dir, "Pump", "MyPump")
	if code == 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if after := snapshot(t, dir); !maps.Equal(before, after) {
		t.Errorf("the project changed: %d files, then %d", len(before), len(after))
	}
	if err := os.Chmod(full, 0o644); err != nil {
		t.Fatal(err)
	}
	if out, code := copyPump(t, dir, "Pump", "MyPump"); code != 0 {
		t.Fatalf("again: exit %d\n%s", code, out)
	}
}

// A project's own app registers its components itself, and is told how.
func TestHMICopySaysHowAnAppRegistersIt(t *testing.T) {
	dir := pumpScheme(t)
	if err := os.MkdirAll(filepath.Join(dir, "hmi", "src", "routes"), 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := readProjectFile(t, dir, "nautilus.yaml")
	writeProjectFile(t, dir, "nautilus.yaml", strings.Replace(manifest, "server:\n", "server:\n  hmi: ./hmi\n", 1))
	out, code := copyPump(t, dir, "Pump", "MyPump")
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	for _, want := range []string{"added hmi/src/lib/MyPump.svelte", "won't draw it until", "import MyPump from '$lib/MyPump.svelte';", "registry={{ MyPump }}"} {
		if !strings.Contains(out, want) {
			t.Errorf("copy did not say %q\n%s", want, out)
		}
	}
}

// A scheme written after the copy draws its flows to the copy's ports, at the
// size of the symbol it was copied from.
func TestHMICopyKeepsItsFlowsOnAScheme(t *testing.T) {
	dir := pumpScheme(t)
	if out, code := copyPump(t, dir, "Pump", "MyPump"); code != 0 {
		t.Fatalf("copy: exit %d\n%s", code, out)
	}
	if out, code := addPump(t, dir); code != 0 {
		t.Fatalf("add: exit %d\n%s", code, out)
	}
	plantFile := readProjectFile(t, dir, "plant.yaml")
	plantFile = strings.Replace(plantFile, "{ id: P102,", "{ id: P102, area: station,", 1)
	writeProjectFile(t, dir, "plant.yaml", plantFile+"flows:\n  - { from: P101, to: P102 }\n")
	if err := os.Remove(filepath.Join(dir, "station.mimic.json")); err != nil {
		t.Fatal(err)
	}
	if out, code := capture(t, func() int { return runHMIScheme([]string{dir}) }); code != 0 {
		t.Fatalf("scheme: exit %d\n%s", code, out)
	}
	d := readScheme(t, []byte(readProjectFile(t, dir, "station.mimic.json")))
	if len(d.Pipes) != 1 || d.Pipes[0].From.Port != "out" || d.Pipes[0].To.Port != "in" {
		t.Fatalf("pipes %+v", d.Pipes)
	}
	if e := d.Equipment[0]; e.Component != "MyPump" || e.Width != 90 || e.Height != 80 {
		t.Errorf("equipment %+v", e)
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
	// options that change only what a reference names, or a control's state,
	// are drawn too
	writeProjectFile(t, dir, "symbols/Refs.svelte", `<script>
	let { options = {} } = $props();
	let uid = $props.id();
</script>

<svg width="40" height="40">
	<linearGradient id="{uid}-a"><stop offset="0" stop-color="#111" /></linearGradient>
	<linearGradient id="{uid}-b"><stop offset="0" stop-color="#eee" /></linearGradient>
	<rect width="40" height="40" fill="url(#{uid}-{options.shade ? 'a' : 'b'})" />
	<use href="#{options.round ? 'round' : 'square'}" />
</svg>
<input type="checkbox" checked={options.tick} />
`)
	writeProjectFile(t, dir, "symbols/Refs.component.json", `{"options": [{"id": "shade", "ui": "switch", "name": "Shade", "default": true}, {"id": "tick", "ui": "switch", "name": "Tick", "default": true}, {"id": "round", "ui": "switch", "name": "Round", "default": true}], "examples": {"on": {}}}`)
	if out := check(); strings.Contains(out, "changes nothing") {
		t.Errorf("a reference or a control:\n%s", out)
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
