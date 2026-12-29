package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/internal/project"
)

func styleProject(style string, extra map[string]string) map[string]string {
	files := map[string]string{
		"nautilus.yaml":                  "name: s\nplant: plant.yaml\nstyle: style.yaml\ntasks:\n  - program: main.st\n    scan: 100ms\ntags:\n  - { name: P1, type: BOOL, role: state }\n",
		"main.st":                        "PROGRAM main\nVAR_EXTERNAL P1 : BOOL; END_VAR\nP1 := TRUE;\nEND_PROGRAM\n",
		"plant.yaml":                     "equipment:\n  - { id: P101, type: Pump, tag: P1 }\n  - { id: Lift1, type: Station, tag: P1 }\n",
		"asset-types/Pump.asset.yaml":    "type: Pump\ncomponent: Pump\nreadings:\n  - { tag: \"{tag}\", label: Running }\n",
		"asset-types/Station.asset.yaml": "type: Station\nreadings:\n  - { tag: \"{tag}\", label: Running }\n",
		// Lift1 has no component of its own: the drawing says which draws it
		"main.mimic.json": `{"canvas":{"width":400,"height":200},"equipment":[{"id":"a","component":"Pump","x":0,"y":0,"plant":"Lift1"}]}`,
		"style.yaml":      style,
	}
	for k, v := range extra {
		files[k] = v
	}
	return files
}

// checkStyleIn is checkIn with no browser: these rules need none.
func checkStyleIn(t *testing.T, files map[string]string) (string, int) {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return capture(t, func() int { return runCheck([]string{"-render=false", dir}) })
}

func TestCheckStyle(t *testing.T) {
	out, code := checkStyleIn(t, styleProject("types: { Pump: { spin: false } }\nequipment: { Lift1: { outline-width: 2 }, P101: { body: s1 } }\n", nil))
	if code != 0 || strings.Contains(out, "warning: style.yaml") {
		t.Errorf("a clean style: exit %d\n%s", code, out)
	}
	out, code = checkStyleIn(t, styleProject("types: { Pump: { spn: true } }\n", nil))
	if code != 0 || !strings.Contains(out, "did you mean spin?") {
		t.Errorf("an unknown option: exit %d\n%s", code, out)
	}
	off := styleProject("types: { Pump: { spn: true } }\nglobal: { warning: { dark: \"#da6666\", light: \"#c22f2f\" } }\n", nil)
	off["nautilus.yaml"] += "check: { disable: [style/warning, style/look-alike] }\n"
	out, code = checkStyleIn(t, off)
	if code != 0 || strings.Contains(out, "warning: style.yaml") {
		t.Errorf("disabled rules: exit %d\n%s", code, out)
	}
	out, code = checkStyleIn(t, styleProject("globl: {}\n", nil))
	if code == 0 || !strings.Contains(out, "globl") {
		t.Errorf("an unreadable file: exit %d\n%s", code, out)
	}
	// a project's own list replaces the kit's
	own := styleProject("types: { Pump: { spin: true } }\n", map[string]string{
		"Pump.component.json": `{"options":[{"id":"gloss","ui":"switch","name":"Gloss","default":false}]}`,
	})
	out, _ = checkStyleIn(t, own)
	if !strings.Contains(out, "spin is not one of its options") {
		t.Errorf("own list:\n%s", out)
	}
	// ... and a sidecar with only ports keeps the kit's
	ports := styleProject("types: { Pump: { spin: true } }\n", map[string]string{"Pump.component.json": `{"ports":[]}`})
	if out, _ = checkStyleIn(t, ports); strings.Contains(out, "warning: style.yaml") {
		t.Errorf("a ports-only sidecar hid the kit's options:\n%s", out)
	}
}

func TestStyleData(t *testing.T) {
	load := func(files map[string]string) (json.RawMessage, error) {
		dir := t.TempDir()
		for name, body := range files {
			p := filepath.Join(dir, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		proj, err := project.Load(project.DirFS(dir), "nautilus.yaml")
		if err != nil {
			t.Fatal(err)
		}
		return styleData(proj, dir)
	}
	if data, err := load(styleProject("", nil)); err != nil || data != nil {
		t.Errorf("an empty style: %s %v", data, err)
	}
	data, err := load(styleProject("global: { font: f.woff2 }\ntypes: { Pump: { spin: false } }\n", map[string]string{"f.woff2": "abc"}))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"plant":{"lift1":"Station","p101":"Pump"}`, `"f.woff2":"data:font/woff2;base64,YWJj"`, `"types":{"Pump":{"spin":false}}`} {
		if !bytes.Contains(data, []byte(want)) {
			t.Errorf("no %s in %s", want, data)
		}
	}
	// a font link that leaves the project is not read
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "o.woff2")
	if err := os.WriteFile(outside, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "f.woff2")); err != nil {
		t.Skip(err)
	}
	if _, err := readFont(dir, "f.woff2"); err == nil {
		t.Error("read a font outside the project")
	}
}

// The kit applies a type's values to whatever draws its equipment, so check
// does too: Station names no component, and the mimic draws Lift1 as a Pump.
func TestCheckStyleTypeDrawnByAMimic(t *testing.T) {
	out, code := checkStyleIn(t, styleProject("types: { Station: { spin: false } }\n", nil))
	if code != 0 || strings.Contains(out, "warning: style.yaml") {
		t.Errorf("exit %d\n%s", code, out)
	}
}

// The style: path is cmd/naut's to judge: ./ is fine, a way out is refused by name.
func TestCheckStylePath(t *testing.T) {
	at := func(p string) map[string]string {
		files := styleProject("types: { Pump: { spin: false } }\n", nil)
		files["nautilus.yaml"] = strings.Replace(files["nautilus.yaml"], "style: style.yaml", "style: "+p, 1)
		return files
	}
	if out, code := checkStyleIn(t, at("./style.yaml")); code != 0 {
		t.Errorf("./style.yaml: exit %d\n%s", code, out)
	}
	if out, code := checkStyleIn(t, at("../style.yaml")); code == 0 || !strings.Contains(out, "outside the project") {
		t.Errorf("../style.yaml: exit %d\n%s", code, out)
	}
}

// A project's own colour default is a role, a pair or a hex; anything else
// draws nothing.
func TestCheckStyleColourDefault(t *testing.T) {
	for def, warns := range map[string]bool{
		`"s1"`: false, `"#1a2b3c"`: false, `{"dark":"#111111","light":"#222222"}`: false,
		`"blue"`: true, `"#123"`: true, `{"dark":"#111111"}`: true,
	} {
		out, code := checkStyleIn(t, styleProject("global: {}\n", map[string]string{
			"Pump.component.json": `{"options":[{"id":"body","ui":"colour","default":` + def + `}]}`,
		}))
		if got := strings.Contains(out, "Pump.component.json: options: body: default"); code != 0 || got != warns {
			t.Errorf("%s: exit %d, warned %v, want %v\n%s", def, code, got, warns, out)
		}
	}
}

// The editor's facts are the build's data without the values, and answer
// for an empty style file and a broken one.
func TestHMIStyleFacts(t *testing.T) {
	list := `{"options":[{"id":"gloss","ui":"switch","default":false}]}`
	for name, style := range map[string]string{
		"values and a font": "global: { font: brand.woff2 }\ntypes: { Pump: { spin: false } }\n",
		"empty":             "",
		"broken":            "globl: {}\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			simTree(t, dir, styleProject(style, map[string]string{"Mixer.component.json": list, "brand.woff2": "wOF2"}))
			out, code := capture(t, func() int { return runHMI([]string{"style", "--json", dir}) })
			var got map[string]any
			if err := json.Unmarshal([]byte(out), &got); code != 0 || err != nil {
				t.Fatalf("exit %d, %v\n%s", code, err, out)
			}
			plant, _ := got["plant"].(map[string]any)
			comps, _ := got["components"].(map[string]any)
			if got["style"] != "style.yaml" || plant["p101"] != "Pump" || comps["Mixer"] == nil {
				t.Errorf("facts: %s", out)
			}
			for _, k := range []string{"global", "types", "equipment"} {
				if _, ok := got[k]; ok {
					t.Errorf("a value layer %q is in the facts", k)
				}
			}
			if name == "broken" {
				if p, _ := got["problems"].([]any); len(p) == 0 {
					t.Errorf("no problem reported: %s", out)
				}
				return
			}
			proj, err := project.Load(os.DirFS(dir), project.ManifestName)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := styleData(proj, dir)
			if err != nil {
				t.Fatal(err)
			}
			var built map[string]any
			if err := json.Unmarshal(raw, &built); err != nil {
				t.Fatal(err)
			}
			for _, k := range []string{"plant", "components", "fonts"} {
				want, ok := built[k]
				if !ok {
					want = map[string]any{}
				}
				if !reflect.DeepEqual(got[k], want) {
					t.Errorf("%s: facts %v, the build gets %v", k, got[k], want)
				}
			}
		})
	}
}

// An editor writes to the name the facts give: none that leaves the project.
func TestHMIStyleFactsRefusedPath(t *testing.T) {
	files := styleProject("", nil)
	files["nautilus.yaml"] = strings.Replace(files["nautilus.yaml"], "style: style.yaml", "style: ../outside.yaml", 1)
	dir := t.TempDir()
	simTree(t, dir, files)
	out, code := capture(t, func() int { return runHMI([]string{"style", "--json", dir}) })
	var got styleFacts
	if err := json.Unmarshal([]byte(out), &got); code != 0 || err != nil {
		t.Fatalf("exit %d, %v\n%s", code, err, out)
	}
	if got.Style != "" || !strings.Contains(strings.Join(got.Problems, "\n"), "outside the project") {
		t.Errorf("facts: %s", out)
	}
}

// The style page lists what naut check says about the values.
func TestHMIStyleFactsCheck(t *testing.T) {
	dir := t.TempDir()
	simTree(t, dir, styleProject("global: { cornres: 4 }\n", nil))
	out, code := capture(t, func() int { return runHMI([]string{"style", "--json", dir}) })
	var got styleFacts
	if err := json.Unmarshal([]byte(out), &got); code != 0 || err != nil {
		t.Fatalf("exit %d, %v\n%s", code, err, out)
	}
	if !strings.Contains(strings.Join(got.Check, "\n"), "cornres") {
		t.Errorf("facts: %s", out)
	}
}

// A warning the manifest switched off is not on the page either.
func TestHMIStyleFactsCheckDisabled(t *testing.T) {
	files := styleProject("global: { cornres: 4 }\n", nil)
	files["nautilus.yaml"] += "check:\n  disable: [style/warning]\n"
	dir := t.TempDir()
	simTree(t, dir, files)
	out, code := capture(t, func() int { return runHMI([]string{"style", "--json", dir}) })
	var got styleFacts
	if err := json.Unmarshal([]byte(out), &got); code != 0 || err != nil {
		t.Fatalf("exit %d, %v\n%s", code, err, out)
	}
	if len(got.Check) != 0 {
		t.Errorf("facts: %s", out)
	}
}
