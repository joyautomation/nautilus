package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An export of a CompactLogix 5370 L1 whose <Modules> lacks the embedded
// Discrete_IO module (Local only), or has no <Modules> at all, imports
// with a note and a hardware.L5X without the module, so the write and
// naut check warn: the project, like the export, has no Discrete_IO, and
// Logix Designer would add it at its defaults. The whole export carries
// the module and warns about nothing, and so does a project made by hand
// with no hardware configuration, which gets the module the writer knows.
func TestImportL1WithoutEmbeddedModuleWarns(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "logix", "writer", "testdata", "local", "1769-L16ER-BB1B.L5X"))
	if err != nil {
		t.Fatal(err)
	}
	full := strings.ReplaceAll(string(raw), "\r\n", "\n")
	cut := func(from, to string, keepTo bool) string {
		i, j := strings.Index(full, from), strings.Index(full, to)
		if i < 0 || j < 0 {
			t.Fatalf("no %s / %s", from, to)
		}
		if !keepTo {
			j += len(to) + 1
		}
		return full[:i] + full[j:]
	}
	const src = "PROGRAM Probe\nVAR\n  run : BOOL;\n  lamp : BOOL;\nEND_VAR\nlamp := run;\nEND_PROGRAM\n"
	const warn = "embedded Discrete_IO module is not in it"
	for _, c := range []struct {
		name, upload string
		warn, note   bool
	}{
		{"Local only", cut(`<Module Name="Discrete_IO"`, "</Modules>", true), true, true},
		{"no Modules", cut("<Modules>", "</Modules>", false), true, true},
		{"whole export", full, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			up := filepath.Join(dir, "up.L5X")
			os.WriteFile(up, []byte(c.upload), 0o644)
			proj := filepath.Join(dir, "p")
			out, code := capture(t, func() int {
				errOut, code := captureStderr(t, func() int { return runLogixImport([]string{"--project", proj, up}) })
				os.Stdout.WriteString(errOut)
				return code
			})
			if code != 0 {
				t.Fatalf("import exit %d:\n%s", code, out)
			}
			if got := strings.Contains(out, "no embedded Discrete_IO module"); got != c.note {
				t.Errorf("import note %v, want %v:\n%s", got, c.note, out)
			}
			hw, err := os.ReadFile(filepath.Join(proj, "hardware.L5X"))
			if err != nil {
				t.Fatalf("no hardware.L5X: %v", err)
			}
			if got := strings.Contains(string(hw), `Name="Discrete_IO"`); got == c.warn {
				t.Errorf("hardware.L5X has the module: %v", got)
			}
			os.WriteFile(filepath.Join(proj, "probe.st"), []byte(src), 0o644)
			man, _ := os.ReadFile(filepath.Join(proj, "nautilus.yaml"))
			withTask := strings.Replace(string(man), "tasks:\n  []\n", "tasks:\n  - program: probe.st\n    scan: 10ms\n", 1)
			if withTask == string(man) {
				t.Fatalf("manifest has no empty tasks:\n%s", man)
			}
			os.WriteFile(filepath.Join(proj, "nautilus.yaml"), []byte(withTask), 0o644)
			doc := filepath.Join(dir, "w.L5X")
			errOut, code := captureStderr(t, func() int {
				return runLogixWrite([]string{"-processor", "1769-L16ER-BB1B", "-o", doc, filepath.Join(proj, "probe.st")})
			})
			if code != 0 {
				t.Fatalf("write exit %d:\n%s", code, errOut)
			}
			if got := strings.Contains(errOut, warn); got != c.warn {
				t.Errorf("write warning %v, want %v:\n%s", got, c.warn, errOut)
			}
			w, _ := os.ReadFile(doc)
			if n := strings.Count(string(w), `<Module Name="Discrete_IO"`); n != map[bool]int{true: 0, false: 1}[c.warn] {
				t.Errorf("%d Discrete_IO modules written", n)
			}
			chk, _ := capture(t, func() int { return runCheck([]string{proj}) })
			if got := strings.Contains(chk, warn); got != c.warn {
				t.Errorf("check warning %v, want %v:\n%s", got, c.warn, chk)
			}
		})
	}
	// Made by hand, no hardware: the writer's own module, no warning.
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "nautilus.yaml"), []byte("tasks:\n  - program: probe.st\n    scan: 10ms\ntarget:\n  logix:\n    processor: 1769-L16ER-BB1B\n    revision: \"38.11\"\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "probe.st"), []byte(src), 0o644)
	doc := filepath.Join(dir, "w.L5X")
	errOut, code := captureStderr(t, func() int {
		return runLogixWrite([]string{"-processor", "1769-L16ER-BB1B", "-o", doc, filepath.Join(dir, "probe.st")})
	})
	w, _ := os.ReadFile(doc)
	if code != 0 || strings.Contains(errOut, "warning") || strings.Count(string(w), `<Module Name="Discrete_IO"`) != 1 {
		t.Errorf("by hand: exit %d, stderr %q, modules:\n%s", code, errOut, w)
	}
}
