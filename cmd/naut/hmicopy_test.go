package main

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/internal/hmicheck"
	"github.com/joyautomation/nautilus/internal/hmistyle"
	"github.com/joyautomation/nautilus/internal/project"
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

// Every symbol the kit's source draws has its ports in the pack, and naut hmi
// copy takes it: a new symbol without a BUILTIN_PORTS entry fails here.
func TestHMICopyKnowsTheKit(t *testing.T) {
	src, err := os.ReadFile("../../hmi/src/lib/components/Mimic.svelte")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`const builtin: [^=]*= \{([^}]*)\}`).FindSubmatch(src)
	if m == nil {
		t.Fatal("Mimic.svelte: no list of builtin symbols")
	}
	names := strings.FieldsFunc(string(m[1]), func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\t' })
	if len(names) < 10 {
		t.Fatalf("Mimic.svelte's symbols: %v", names)
	}
	got, err := copyable()
	if err != nil {
		t.Fatal(err)
	}
	for name := range hmistyle.KitComponents() {
		names = append(names, name)
	}
	for _, name := range names {
		if sym, ok := got[name]; !ok || len(sym.examples) == 0 {
			t.Errorf("%s: a kit symbol with no entry in BUILTIN_PORTS (hmi/src/lib/mimic.ts), or an old pack", name)
		}
	}
	if v := got["Valve"].ports; len(v) != 2 || v[1]["name"] != "out" || v[1]["x"] != 1.0 {
		t.Errorf("Valve's ports: %v", v)
	}
}

// A port the copy can't read whole is refused, not dropped.
func TestHMICopyRefusesBrokenPorts(t *testing.T) {
	for _, bad := range []string{
		`export const BUILTIN_PORTS={}`, `{}`, `{"Pump": null}`,
		`{"Pump": [{"x": 0, "y": 0}]}`, `{"Pump": [{"name": "in", "y": 0}]}`, `{"Pump": [{"name": "in", "x": 0}]}`,
		`{"Pump": [{"name": "in", "x": "0", "y": 0}]}`,
	} {
		if got, err := kitPorts([]byte(bad)); err == nil {
			t.Errorf("%s was taken: %v", bad, got)
		}
	}
	if _, err := kitPorts([]byte(`{"Heater": [], "Pump": [{"name": "in", "x": 0, "y": 0.5}]}`)); err != nil {
		t.Error(err)
	}
}

// kitScreen is a project with one of every kit symbol on a screen, each then
// copied to My{Name}.
func kitScreen(t *testing.T) string {
	t.Helper()
	dir := newMinimal(t)
	syms, err := copyable()
	if err != nil {
		t.Fatal(err)
	}
	var equipment []string
	for i, name := range copyableNames() {
		equipment = append(equipment, fmt.Sprintf(`{"id": "E%d", "component": %q, "x": %d, "y": 20, "width": 90, "height": 80}`, i, name, 20+i*120))
	}
	writeProjectFile(t, dir, "kit.mimic.json", fmt.Sprintf(`{"canvas": {"width": %d, "height": 200}, "equipment": [%s]}`, len(syms)*120, strings.Join(equipment, ",\n")))
	for name := range syms {
		if out, code := copyPump(t, dir, name, "My"+name); code != 0 {
			t.Fatalf("copy %s: exit %d\n%s", name, code, out)
		}
	}
	return dir
}

// A symbol other than the Pump copies too, keeps the kit's tag checks and is
// known as what it was copied from.
func TestHMICopyAnyKitSymbol(t *testing.T) {
	dir := kitScreen(t)
	if got := readProjectFile(t, dir, "kit.mimic.json"); !strings.Contains(got, `"MyValve"`) || strings.Contains(got, `"component": "Valve"`) {
		t.Errorf("the drawing:\n%s", got)
	}
	own := project.ScreenComponents(os.DirFS(dir))
	if v := own["MyValve"]; v.Like != "Valve" || strings.Join(v.PortNames(), " ") != "in out" || len(v.Examples) == 0 {
		t.Errorf("MyValve's sidecar: %+v", v)
	}
	out, _ := capture(t, func() int { return runCheck([]string{"-render=false", dir}) })
	for _, want := range []string{"is a SetpointGroup with no items", "is a MyWriteToggle with no tag to write"} {
		if !strings.Contains(out, want) {
			t.Errorf("check of the copies did not say %q\n%s", want, out)
		}
	}
	if strings.Contains(out, "has no examples") {
		t.Errorf("a copy without examples:\n%s", out)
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
	kit := kitScreen(t)
	writeProjectFile(t, kit, "nautilus.yaml", strings.Replace(readProjectFile(t, kit, "nautilus.yaml"), "tags:\n", "tags:\n  - { name: CopyFlag, type: BOOL, role: setpoint, init: false }\n", 1))
	writeProjectFile(t, kit, "kit.mimic.json", strings.NewReplacer(
		`"MySparkline",`, `"MySparkline", "props": {"values": [1, 3, 2]},`,
		`"MySetpointGroup",`, `"MySetpointGroup", "props": {"items": [{"tag": "CopyFlag"}]},`,
		`"MyWriteToggle",`, `"MyWriteToggle", "props": {"tag": "CopyFlag"},`,
		`"MyCommandButton",`, `"MyCommandButton", "props": {"tag": "CopyFlag"},`,
	).Replace(readProjectFile(t, kit, "kit.mimic.json")))
	if out, code := capture(t, func() int { return runCheck([]string{kit}) }); code != 0 || !strings.Contains(out, "rendered") || strings.Contains(out, "changes nothing") || strings.Contains(out, "render-error") {
		t.Errorf("every symbol copied: exit %d\n%s", code, out)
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
