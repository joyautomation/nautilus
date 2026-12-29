package main

import (
	"path/filepath"
	"testing"
)

// The style pass reads component lists on every project, style file or not,
// by the screen build's own rule: a shared directory is in, and what is
// refused is the build's to say.
func TestStyleReadsSharedSidecars(t *testing.T) {
	box, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	proj, shared := filepath.Join(box, "proj"), filepath.Join(box, "shared")
	simTree(t, shared, map[string]string{"Zed.component.json": `{"options": [{"id": "gloss", "ui": "switch"}]}`})
	simTree(t, proj, map[string]string{
		"nautilus.yaml": simYAML + "style: style.yaml\n", "p.st": simST,
		"style.yaml":         "global: { gloss: true }\n",
		"o.mimic.json":       `{"version": 1, "canvas": {"width": 200, "height": 150}, "equipment": [{"id": "a", "component": "Pump", "x": 0, "y": 0}], "pipes": []}`,
		"Zed.component.json": "-> " + filepath.Join(shared, "Zed.component.json"),
	})
	env := []string{hmiSharedEnv + "=" + shared}
	if r := nautIn(t, box, env, "check", "--json", proj); r.code != 0 || r.ids("error") != "" || r.ids("warning") != "" {
		t.Errorf("shared: exit %d, errors %q\n%s%s", r.code, r.ids("error"), r.out, r.errOut)
	}
	if r := nautIn(t, box, []string{hmiSharedEnv + "="}, "check", "--json", proj); r.ids("error") != "hmi/outside-project" {
		t.Errorf("not shared: errors %q\n%s%s", r.ids("error"), r.out, r.errOut)
	}
}

// sim-only refuses a font where it refuses every other file, and a value
// JSON has no form for is set aside, not a failed build.
func TestStyleValuesThatMustNotGetThrough(t *testing.T) {
	proj := t.TempDir()
	simTree(t, proj, map[string]string{
		"nautilus.yaml": simYAML + "style: style.yaml\n", "p.st": simST,
		"style.yaml": "global: { font: .git/a.woff2 }\n", ".git/a.woff2": "x",
	})
	if r := nautIn(t, proj, nil, "check", "--json", "--sim-only", "--render=false", proj); r.ids("error") != "style/error" {
		t.Errorf(".git font: errors %q\n%s%s", r.ids("error"), r.out, r.errOut)
	}
	simTree(t, proj, map[string]string{
		"style.yaml":   "global: { text-size: .nan, spacing: .inf, body: { 1: \"#000000\" } }\n",
		"o.mimic.json": `{"version": 1, "canvas": {"width": 200, "height": 150}, "equipment": [{"id": "a", "component": "Pump", "x": 0, "y": 0}], "pipes": []}`,
	})
	if r := nautIn(t, proj, nil, "check", "--json", proj); r.code != 0 || r.ids("error") != "" {
		t.Errorf("values with no JSON: exit %d, errors %q\n%s%s", r.code, r.ids("error"), r.out, r.errOut)
	}
}
