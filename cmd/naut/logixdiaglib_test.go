package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
