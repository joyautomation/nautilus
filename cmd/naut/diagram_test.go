package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func runDiagramOut(t *testing.T, stdin string, args ...string) (int, map[string]any) {
	t.Helper()
	var code int
	r, w, _ := os.Pipe()
	old := os.Stdin
	os.Stdin = r
	go func() { _, _ = w.WriteString(stdin); w.Close() }()
	out := stdoutWhile(t, func() { code = runDiagram(args) })
	os.Stdin = old
	var m map[string]any
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		t.Fatalf("not one JSON object: %v\n%s", err, out)
	}
	return code, m
}

func TestDiagramModelCLI(t *testing.T) {
	dir := t.TempDir()
	ld := "PROGRAM P\nVAR_EXTERNAL a : BOOL; b : BOOL; END_VAR\nLD\n  RUNG r\n    a ( b )\nEND_LD\nEND_PROGRAM\n"
	f := filepath.Join(dir, "p.ld")
	os.WriteFile(f, []byte(ld), 0o644)

	code, m := runDiagramOut(t, "", "model", f)
	if code != 0 || m["schema"] != float64(1) || m["lang"] != "ld" || m["model"] == nil {
		t.Errorf("file: exit %d %v", code, m)
	}
	code, m = runDiagramOut(t, ld, "model", "-", "--at", f)
	if code != 0 || m["file"] != "" {
		t.Errorf("stdin with --at: exit %d %v", code, m)
	}
	code, m = runDiagramOut(t, ld, "model", "-")
	if code != 0 || m["lang"] != "ld" {
		t.Errorf("stdin: exit %d %v", code, m)
	}
	code, m = runDiagramOut(t, "", "model", filepath.Join(dir, "none.ld"))
	if e, _ := m["error"].(map[string]any); code != 2 || e["code"] != "read" {
		t.Errorf("unreadable: exit %d %v", code, m)
	}
	bad := filepath.Join(dir, "p.fbd")
	os.WriteFile(bad, []byte(ld), 0o644)
	code, m = runDiagramOut(t, "", "model", bad)
	if e, _ := m["error"].(map[string]any); code != 1 || e["code"] != "wrong_language" {
		t.Errorf("wrong extension: exit %d %v", code, m)
	}
	if code := runDiagram([]string{"model"}); code != 2 {
		t.Errorf("no file: exit %d", code)
	}
	if !strings.Contains(diagramUsage, "naut diagram model") {
		t.Error("usage")
	}
}

func TestDiagramDiffCLI(t *testing.T) {
	dir := t.TempDir()
	ld := "PROGRAM P\nVAR_EXTERNAL a : BOOL; b : BOOL; END_VAR\nLD\n  RUNG r\n    a ( b )\nEND_LD\nEND_PROGRAM\n"
	f := filepath.Join(dir, "p.ld")
	os.WriteFile(f, []byte(ld), 0o644)
	edited := strings.Replace(ld, "a ( b )", "/a ( b )", 1)

	code, m := runDiagramOut(t, edited, "diff", f, "-", "--at-head", f)
	items, _ := m["items"].([]any)
	if code != 0 || m["changed"] != true || m["lang"] != "ld" || len(items) != 1 {
		t.Errorf("edit: exit %d %v", code, m)
	}
	code, m = runDiagramOut(t, "", "diff", f, f)
	if items, ok := m["items"].([]any); code != 0 || m["changed"] != false || !ok || len(items) != 0 {
		t.Errorf("same: exit %d %v", code, m)
	}
	code, m = runDiagramOut(t, "", "diff", os.DevNull, f)
	if code != 0 || m["changed"] != true {
		t.Errorf("added file: exit %d %v", code, m)
	}
	code, m = runDiagramOut(t, "", "diff", f, filepath.Join(dir, "none.ld"))
	if e, _ := m["error"].(map[string]any); code != 2 || e["code"] != "read" || m["side"] != "head" {
		t.Errorf("unreadable: exit %d %v", code, m)
	}
	for _, args := range [][]string{{"diff", f}, {"diff", "-", "-"}, {"diff", f, f, f}} {
		if code := runDiagram(args); code != 2 {
			t.Errorf("%v: exit %d", args, code)
		}
	}
	if !strings.Contains(diagramUsage, "naut diagram diff") {
		t.Error("usage")
	}
}

// --at-base and --at-head each give their own side its project.
func TestDiagramDiffCLIProjects(t *testing.T) {
	project := func(pins string) string {
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, "nautilus.yaml"), []byte("name: x\n"), 0o644)
		os.WriteFile(filepath.Join(dir, "lib.st"), []byte("FUNCTION_BLOCK Valve\nVAR_INPUT\n  Open : BOOL;\n"+pins+"END_VAR\nEND_FUNCTION_BLOCK\n"), 0o644)
		return filepath.Join(dir, "p.fbd")
	}
	one, two := project(""), project("  Stop : BOOL;\n")
	src := "PROGRAM D\nVAR a : BOOL; END_VAR\nFBD\n  v : Valve(Open := a)\nEND_FBD\nEND_PROGRAM\n"
	f := filepath.Join(t.TempDir(), "p.fbd")
	os.WriteFile(f, []byte(src), 0o644)

	for _, c := range []struct {
		base, head string
		changed    bool
	}{{one, two, true}, {one, one, false}, {two, two, false}} {
		code, m := runDiagramOut(t, "", "diff", f, f, "--at-base", c.base, "--at-head", c.head)
		if code != 0 || m["changed"] != c.changed {
			t.Errorf("%v: exit %d %v", c.changed, code, m)
		}
	}
}
