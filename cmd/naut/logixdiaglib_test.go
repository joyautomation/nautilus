package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/writer"
)

// A refusal inside a library's block is said at the library's file and line,
// once however many programs use the block; it came out as the program's
// file with the library's line number.
func TestCheckSaysABlocksRefusalAtTheLibrary(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{
		"nautilus.yaml": "name: t\ntasks:\n  - { program: a.st, scan: 100ms }\n  - { name: B, program: b.st, scan: 100ms }\n",
		"lib/Clamp.st":  "FUNCTION_BLOCK Clamp\nVAR_INPUT\n    x : REAL;\nEND_VAR\nVAR_OUTPUT\n    y : REAL;\nEND_VAR\n\ny := LIMIT(0.0, x, 1.0);\nEND_FUNCTION_BLOCK\n",
		"a.st":          "PROGRAM A\nVAR\n    c : Clamp;\n    r : REAL;\nEND_VAR\nc(x := 2.0);\nr := c.y;\nEND_PROGRAM\n",
		"b.st":          "PROGRAM B\nVAR\n    c : Clamp;\nEND_VAR\nc(x := 3.0);\nEND_PROGRAM\n",
	} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(dir)
	out, code := capture(t, func() int { return runCheck([]string{"--target", "logix"}) })
	want := filepath.Join("lib", "Clamp.st") + ":9:1: logix target: LIMIT()"
	if code != 1 || strings.Count(out, want) != 1 || strings.Contains(out, "a.st:9:") || strings.Contains(out, "b.st:9:") {
		t.Errorf("code %d, want one %q and no program line 9:\n%s", code, want, out)
	}

	// A ladder library's block is said at its own file too, and a block the
	// program declares itself stays on the program.
	for name, text := range map[string]string{
		"lib/Rung.ld": "FUNCTION_BLOCK Rung\nVAR_INPUT\n    x : BOOL;\nEND_VAR\nVAR_OUTPUT\n    y : BOOL;\nEND_VAR\nVAR\n    bad : TIME;\nEND_VAR\nLD\n  RUNG r1\n    x ( y )\nEND_LD\nEND_FUNCTION_BLOCK\n",
		"c.st":        "PROGRAM C\nVAR\n    r : Rung;\nEND_VAR\nr(x := TRUE);\nEND_PROGRAM\n",
		"d.st":        "PROGRAM D\nFUNCTION_BLOCK Own\nVAR_INPUT\n    x : REAL;\nEND_VAR\nVAR_OUTPUT\n    y : REAL;\nEND_VAR\ny := LIMIT(0.0, x, 1.0);\nEND_FUNCTION_BLOCK\nVAR\n    o : Own;\nEND_VAR\no(x := 2.0);\nEND_PROGRAM\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(name)), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out, _ = capture(t, func() int { return runCheck([]string{"--target", "logix", "c.st"}) })
	if !strings.Contains(out, filepath.Join("lib", "Rung.ld")+":9:") || strings.Contains(out, "c.st:") {
		t.Errorf("ladder block: want the refusal on lib/Rung.ld:\n%s", out)
	}
	out, _ = capture(t, func() int { return runCheck([]string{"--target", "logix", "d.st"}) })
	if !strings.Contains(out, "d.st:9:1: logix target: LIMIT()") {
		t.Errorf("own block: want d.st:9:\n%s", out)
	}
}

// A nested block's refusal stays at its own library (the block that uses it is
// told on its own declaration), a FUNCTION called from a block is said at the
// call, and diff and Diag.String name the file as check does.
func TestLogixNamesTheLibraryOnEveryPath(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{
		"nautilus.yaml": "name: t\ntarget:\n  logix:\n    comm-path: x\n    controller: T\ntasks:\n  - { program: a.st, scan: 100ms }\n",
		"lib/Inner.st":  "FUNCTION_BLOCK Inner\nVAR_INPUT\n    x : REAL;\nEND_VAR\nVAR_OUTPUT\n    y : REAL;\nEND_VAR\n\ny := LIMIT(0.0, x, 1.0);\nEND_FUNCTION_BLOCK\n",
		"lib/Outer.st":  "FUNCTION_BLOCK Outer\nVAR_INPUT\n    x : REAL;\nEND_VAR\nVAR\n    i : Inner;\nEND_VAR\ni(x := x);\nEND_FUNCTION_BLOCK\n",
		"lib/Double.st": "FUNCTION Double : REAL\nVAR_INPUT\n    x : REAL;\nEND_VAR\nDouble := x * 2.0;\nEND_FUNCTION\n",
		"lib/UsesFn.st": "FUNCTION_BLOCK UsesFn\nVAR_INPUT\n    x : REAL;\nEND_VAR\nVAR_OUTPUT\n    y : REAL;\nEND_VAR\ny := Double(x);\nEND_FUNCTION_BLOCK\n",
		"a.st":          "PROGRAM A\nVAR\n    o : Outer;\n    u : UsesFn;\nEND_VAR\no(x := 1.0);\nu(x := 1.0);\nEND_PROGRAM\n",
	} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(dir)
	wants := []string{
		filepath.Join("lib", "Inner.st") + ":9",
		filepath.Join("lib", "Outer.st") + ":6",
		filepath.Join("lib", "UsesFn.st") + ":8",
	}
	out, _ := capture(t, func() int { return runCheck([]string{"--target", "logix"}) })
	for _, want := range wants {
		if !strings.Contains(out, want+":1: logix target:") {
			t.Errorf("check: no %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "a.st:") {
		t.Errorf("check: a library's refusal on the program:\n%s", out)
	}
	// diff renders the project against an upload, with no check ahead of it.
	up, _, err := writer.WriteST("PROGRAM A\nVAR n : DINT; END_VAR\nn := 1;\nEND_PROGRAM\n", writer.Options{Controller: "T"})
	if err != nil {
		t.Fatal(err)
	}
	upload := filepath.Join(t.TempDir(), "up.L5X")
	if err := os.WriteFile(upload, up, 0o644); err != nil {
		t.Fatal(err)
	}
	out, _ = capture(t, func() int { return runLogix([]string{"diff", "--project", dir, upload}) })
	for _, want := range wants {
		if !strings.Contains(out, want+": logix target:") {
			t.Errorf("diff: no %q in:\n%s", want, out)
		}
	}
	// What the serve answer (Diag.String) says.
	lp, err := loadLogixProject(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, diags, err := writer.WriteProgram("a.st", lp.source, writer.Options{Libs: lp.target.Libs, LibNames: lp.target.LibNames})
	if err != nil {
		t.Fatal(err)
	}
	var said []string
	for _, d := range diags {
		said = append(said, d.String())
	}
	for _, want := range wants {
		if !strings.Contains(strings.Join(said, "\n"), want+": logix target:") {
			t.Errorf("Diag.String: no %q in %q", want, said)
		}
	}
}
