package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// golden compares got with testdata/docs/<name>; UPDATE_DOCS_GOLDEN=1 rewrites it.
func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", "docs", name)
	if os.Getenv("UPDATE_DOCS_GOLDEN") != "" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(want) != got {
		t.Errorf("%s differs from the render (UPDATE_DOCS_GOLDEN=1 rewrites it); first lines of the render:\n%s", name, head(got, 12))
	}
}

func head(s string, n int) string {
	l := strings.SplitN(s, "\n", n+1)
	if len(l) > n {
		l = l[:n]
	}
	return strings.Join(l, "\n")
}

func renderDocs(t *testing.T, args ...string) string {
	t.Helper()
	var out, errb bytes.Buffer
	if code := docsMain(args, &out, &errb); code != 0 {
		t.Fatalf("naut docs %v: exit %d: %s", args, code, errb.String())
	}
	return out.String()
}

// The lift station is the worked example: its I/O list (field build, the one
// that binds the list) and its spec (the bench manifest, which has the
// requirements) render to a golden file kept in testdata, never in the example.
func TestDocsLiftStationGolden(t *testing.T) {
	golden(t, "lift-station-io-list.md", renderDocs(t, "--project", "../../examples/lift-station", "-m", "field.yaml", "io"))
	golden(t, "lift-station-functional-spec.md", renderDocs(t, "--project", "../../examples/lift-station", "spec"))
}

// The same files give the same bytes, and -o writes what stdout prints.
func TestDocsDeterministicAndWritesFiles(t *testing.T) {
	a := renderDocs(t, "--project", "../../examples/lift-station", "all")
	if b := renderDocs(t, "--project", "../../examples/lift-station", "all"); a != b {
		t.Fatal("two renders of the same project differ")
	}
	dir := t.TempDir()
	renderDocs(t, "--project", "../../examples/lift-station", "-o", dir, "all")
	for _, f := range []string{"io-list.md", "functional-spec.md"} {
		raw, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil || len(raw) == 0 || !strings.Contains(a, string(raw)) {
			t.Errorf("%s: err %v, or not what stdout prints", f, err)
		}
	}
}

// A project with no I/O list, plant or requirements still renders: each
// section says so, and it is not an error.
func TestDocsMissingSourcesSaySo(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "nautilus.yaml"), []byte("name: bare\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := renderDocs(t, "--project", dir, "all")
	if n := strings.Count(got, "None in this project."); n != 4 {
		t.Errorf("want 4 'None in this project.' (list, plant, requirements, alarms), got %d:\n%s", n, got)
	}
}

func TestDocsRefusals(t *testing.T) {
	var out, errb bytes.Buffer
	if code := docsMain([]string{"fat"}, &out, &errb); code != 2 || !strings.Contains(errb.String(), `unknown document "fat"`) {
		t.Errorf("unknown document: exit %d, %q", code, errb.String())
	}
	errb.Reset()
	if code := docsMain([]string{"--project", t.TempDir(), "io"}, &out, &errb); code != 1 {
		t.Errorf("no manifest: exit %d, %q", code, errb.String())
	}
}

// A manifest with an alarm rule: the spec counts it.
func TestDocsCountsAlarmRules(t *testing.T) {
	dir := t.TempDir()
	m := "name: r\ntags:\n  - { name: A, role: state, init: false }\nalarms:\n  rules:\n    - match: { type: Anything }\n"
	if err := os.WriteFile(filepath.Join(dir, "nautilus.yaml"), []byte(m), 0o644); err != nil {
		t.Skipf("fixture manifest: %v", err)
	}
	got := renderDocs(t, "--project", dir, "spec")
	if !strings.Contains(got, "1 alarm rule generates further alarms that are not listed here.") {
		t.Errorf("rule not counted:\n%s", got)
	}
}
