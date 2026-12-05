package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func plantProject(t *testing.T, packageJSON *string) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"nautilus.yaml":               "name: t\ntasks: [{ program: main.st, scan: 100ms }]\nplant: plant.yaml\ntags:\n  - { name: LT1, role: input, type: REAL, init: 0.0 }\n",
		"main.st":                     "PROGRAM Main\nVAR_EXTERNAL LT1 : REAL; END_VAR\nEND_PROGRAM\n",
		"plant.yaml":                  "areas: [{ id: A }]\nequipment:\n  - { id: T1, area: A, tag: LT1, type: Tank }\n",
		"asset-types/Tank.asset.yaml": "type: Tank\ncomponent: Tank\nreadings:\n  - { tag: \"{tag}\", label: Level }\n",
	}
	if packageJSON != nil {
		files["package.json"] = *packageJSON
	}
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// A zero-byte package.json, which a sandboxed agent's tools leave in the
// project root, is not an HMI app: a plant project checks clean, with one
// information line, never a warning. The bundler used to fail 47 times on it.
func TestCheckEmptyPackageJSON(t *testing.T) {
	for _, body := range []string{"", " \n\t\n"} {
		dir := plantProject(t, &body)
		out, code := capture(t, func() int { return runCheck([]string{dir}) })
		if code != 0 || !strings.Contains(out, "hmi: package.json is empty: not read as an HMI app") || strings.Contains(out, "warning") || !strings.Contains(out, "0 with errors") {
			t.Errorf("body %q: exit %d\n%s", body, code, out)
		}
		if got, _ := os.ReadFile(filepath.Join(dir, "package.json")); string(got) != body {
			t.Errorf("check changed the project's package.json: %q", got)
		}
		if !strings.Contains(out, "the plant model's pages builds") {
			t.Errorf("the pages were not built:\n%s", out)
		}
	}
}

// A package.json with content that is not JSON stays an error, said once.
func TestCheckBrokenPackageJSON(t *testing.T) {
	body := "{\n  \"name\": \"x\",\n  \"scripts\": {\n"
	dir := plantProject(t, &body)
	out, code := capture(t, func() int { return runCheck([]string{dir}) })
	if code == 0 || strings.Count(out, "package.json:") != 1 || !strings.Contains(out, "not valid JSON") {
		t.Errorf("exit %d\n%s", code, out)
	}
	if !strings.Contains(out, "package.json:4:") && !strings.Contains(out, "package.json:3:") {
		t.Errorf("no position near the break:\n%s", out)
	}
}

// A valid package.json beside a plant project is no news.
func TestCheckValidPackageJSON(t *testing.T) {
	body := "{ \"name\": \"x\" }\n"
	dir := plantProject(t, &body)
	out, code := capture(t, func() int { return runCheck([]string{dir}) })
	if code != 0 || strings.Contains(out, "package.json") {
		t.Errorf("exit %d\n%s", code, out)
	}
}
