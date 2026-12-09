package main

import (
	"bytes"
	"github.com/joyautomation/nautilus/acceptance"
	"gopkg.in/yaml.v3"
	"os"
	"path/filepath"
	"reflect"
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
	for _, f := range []string{"io-list.md", "functional-spec.md", "fat-procedure.md"} {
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
	if n := strings.Count(got, "None in this project."); n != 6 {
		t.Errorf("want 6 (list, plant, requirements, alarms, fat requirements, checkout), got %d:\n%s", n, got)
	}
}

func TestDocsRefusals(t *testing.T) {
	var out, errb bytes.Buffer
	if code := docsMain([]string{"pdf"}, &out, &errb); code != 2 || !strings.Contains(errb.String(), `unknown document "pdf"`) {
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

func TestDocsFATLiftStationGolden(t *testing.T) {
	golden(t, "lift-station-fat-procedure.md", renderDocs(t, "--project", "../../examples/lift-station", "fat"))
}

// A suite worded as a procedure: time keys, forces, a matcher, an expression
// and the one-step shorthand.
func TestDocsFATWordsEveryStepShape(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"nautilus.yaml":     "name: w\nrequirements: requirements.yaml\ntags:\n  - { name: A, role: state, init: 0.0 }\n  - { name: B, role: state, init: false }\n",
		"requirements.yaml": "requirements:\n  - { id: R1, title: One, text: One thing. }\n",
		"w_test.yaml": `tests:
  - name: R1 shorthand
    given: { A: 1.5 }
    advance: 2s
    expect: { B: false }
  - name: R1 steps
    steps:
      - force: { B: true }
        until: 10s
        hold: 1s
        expect: { A: { near: 72, tol: 0.5 } }
      - expect: A > 1.0
        always: { B: true }
      - unforce: all
        scans: 3
`,
	}
	for n, c := range files {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got := renderDocs(t, "--project", dir, "fat")
	for _, want := range []string{
		"| 1 | set A to 1.5; wait 2s | B is false |",
		"force B to true; wait up to 10s for the expected result, which must then hold for 1s | A is {near: 72, tol: 0.5} |",
		"|  | A > 1.0 holds; throughout: B is true |",
		"release forced: all; run 3 scans |",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q:\n%s", want, got)
		}
	}
}

// A suite that does not load stops the FAT procedure: one without its tests
// would read as requirements nothing checks.
func TestDocsFATRefusesABrokenSuite(t *testing.T) {
	dir := t.TempDir()
	for n, c := range map[string]string{"nautilus.yaml": "name: b\n", "b_test.yaml": "tests:\n  - name: x\n    bogus-key: 1\n"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var out, errb bytes.Buffer
	if code := docsMain([]string{"--project", dir, "fat"}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "b_test.yaml does not load") {
		t.Errorf("exit %d, %q", code, errb.String())
	}
}

func TestDocsFATLinesUpByName(t *testing.T) {
	raw := []rawTest{{Name: "a"}, {Name: "b"}}
	if err := linesUp("x_test.yaml", 1, "b", 2, raw); err != nil {
		t.Errorf("matching: %v", err)
	}
	if err := linesUp("x_test.yaml", 1, "c", 2, raw); err == nil || !strings.Contains(err.Error(), "wrong test") {
		t.Errorf("a name mismatch must stop the render: %v", err)
	}
	if err := linesUp("x_test.yaml", 0, "a", 3, raw); err == nil {
		t.Error("a count mismatch must stop the render")
	}
}

// Every key the acceptance grammar gives a step, or a test as a one-step
// shorthand, is worded in the sheet. A key added to acceptance without
// wording it here fails this test, instead of silently vanishing from a
// customer's FAT sheet.
func TestDocsFATWordsEveryAcceptanceKey(t *testing.T) {
	sample := map[string]string{
		"given": "{A: 1}", "scans": "2", "advance": "1s", "until": "1s", "hold": "1s\nuntil: 1s",
		"expect": "{A: 1}", "always": "{A: 1}", "alarms": "{A: active}", "ack": "A", "shelve": "A",
		"unshelve": "A", "force": "{A: 1}", "unforce": "all", "substitute": "{tag: A, value: 1}",
		"restore": "all", "ack-substitutes": "all", "plant": "{A: 1}", "repeat": "3",
		"steps": "[{expect: {A: 1}}]",
	}
	testOnly := map[string]bool{"name": true, "suspend": true, "tolerance": true, "skip": true, "skip-until": true}
	keys := func(v any, skip map[string]bool) []string {
		var out []string
		rt := reflect.TypeOf(v)
		for i := 0; i < rt.NumField(); i++ {
			tag := strings.Split(rt.Field(i).Tag.Get("yaml"), ",")[0]
			if tag != "" && tag != "-" && !skip[tag] {
				out = append(out, tag)
			}
		}
		return out
	}
	seen := map[string]bool{}
	for _, k := range append(keys(acceptance.Step{}, nil), keys(acceptance.Test{}, testOnly)...) {
		if seen[k] {
			continue
		}
		seen[k] = true
		v, ok := sample[k]
		if !ok {
			t.Errorf("acceptance has the key %q: add a sample here and word it in docsfat.go", k)
			continue
		}
		var r rawStep
		if err := yaml.Unmarshal([]byte(k+": "+v+"\n"), &r); err != nil {
			t.Errorf("%s: %v", k, err)
			continue
		}
		steps := wordSteps(rawStep{Steps: []rawStep{r}})
		var words int
		for _, s := range steps {
			words += len(s.Do) + len(s.Expect)
		}
		if words == 0 {
			t.Errorf("the key %q is not worded in the FAT sheet", k)
		}
	}
}

// A group of steps and a repeat are worded, in order.
func TestDocsFATWordsGroupsAndRepeats(t *testing.T) {
	var r rawStep
	src := "steps:\n  - { given: {A: 1}, advance: 1s, expect: {B: true}, repeat: 2 }\n  - repeat: 3\n    steps:\n      - { advance: 1s }\n      - { expect: {B: false} }\n"
	if err := yaml.Unmarshal([]byte(src), &r); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range wordSteps(r) {
		got = append(got, strings.Join(s.Do, "; ")+" => "+strings.Join(s.Expect, "; "))
	}
	want := []string{
		"set A to 1; wait 1s; repeat this step 2 times => B is true",
		"repeat the next 2 steps 3 times => ",
		"wait 1s => ",
		" => B is false",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestDocsFATWordsPlantAndSubstitutes(t *testing.T) {
	var r rawStep
	src := "plant: {Pump_Plug: true}\nsubstitute: {tag: A, value: 1, for: 5m}\nrestore: all\nack-substitutes: [A]\n"
	if err := yaml.Unmarshal([]byte(src), &r); err != nil {
		t.Fatal(err)
	}
	s, _ := wordStep(r)
	want := "set plant value Pump_Plug to true; substitute {for: 5m, tag: A, value: 1}; restore substituted: all; acknowledge substitutes: [A]"
	if got := strings.Join(s.Do, "; "); got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

// The printable pages are goldens too, and hold nothing external or active.
func TestDocsHTMLLiftStationGolden(t *testing.T) {
	for name, args := range map[string][]string{
		"lift-station-io-list.html":         {"--project", "../../examples/lift-station", "-m", "field.yaml", "--format", "html", "io"},
		"lift-station-functional-spec.html": {"--project", "../../examples/lift-station", "--format", "html", "spec"},
		"lift-station-fat-procedure.html":   {"--project", "../../examples/lift-station", "--format", "html", "fat"},
	} {
		got := renderDocs(t, args...)
		golden(t, name, got)
		for _, bad := range []string{"<script", "http://", "https://", "@import", "url(", "<link", "<img"} {
			if strings.Contains(got, bad) {
				t.Errorf("%s loads or runs something: %q", name, bad)
			}
		}
	}
}

// -o writes the three .html files, and a bad format is refused.
func TestDocsHTMLWritesFilesAndRefusesUnknownFormat(t *testing.T) {
	dir := t.TempDir()
	renderDocs(t, "--project", "../../examples/lift-station", "--format", "html", "-o", dir, "all")
	for _, f := range []string{"io-list.html", "functional-spec.html", "fat-procedure.html"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Errorf("%s not written: %v", f, err)
		}
	}
	var out, errb bytes.Buffer
	if code := docsMain([]string{"--format", "pdf", "io"}, &out, &errb); code != 2 {
		t.Errorf("--format pdf: exit %d, want 2", code)
	}
}
