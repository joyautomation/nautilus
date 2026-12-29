package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/runtime"
)

// A rung kept as Logix text (@logix verbatim) is said on the rung, never
// as a bare transpile failure: an error for a project with no Logix
// target, which cannot run it; a warning on a Logix project, whose writer
// sends it back unchanged, that says nautilus does not run or simulate it.
func TestCheckVerbatimRung(t *testing.T) {
	prog := `PROGRAM Main
VAR_EXTERNAL Run : BOOL; Out : BOOL; Src : ARRAY[0..9] OF DINT; Dst : ARRAY[0..9] OF DINT; END_VAR
LD
  RUNG r0 (* drive *)
    Run ( Out )
  RUNG keep (* @logix verbatim text: 'COP(Src[0],Dst[0],10);', operands: 'Src, Dst', reason: 'COP reads past its source' *)
END_LD
END_PROGRAM
`
	manifest := "name: p\ntasks:\n  - program: Main.ld\n    scan: 100ms\ntags:\n" +
		"  - { name: Run, role: input, init: false }\n  - { name: Out, role: output, init: false }\n" +
		"  - { name: Src, role: state, type: \"ARRAY[0..9] OF DINT\" }\n  - { name: Dst, role: state, type: \"ARRAY[0..9] OF DINT\" }\n"
	logix := "target:\n  logix:\n    controller: Mini\n    processor: 1756-L85E\n    revision: \"38.11\"\n    task: MainTask\n"
	for _, c := range []struct {
		name, manifest, id, sev, msg string
		code                         int
	}{
		{"no target", manifest, "ld/verbatim-rung", "error", "or write it for any target but Logix", 1},
		{"logix target", manifest + logix, "logix/verbatim-rung", "warning", "sends it back unchanged, and nautilus does not run or simulate it", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, code, _ := checkJSONIn(t, map[string]string{"nautilus.yaml": c.manifest, "Main.ld": prog})
			if code != c.code {
				t.Errorf("exit %d, want %d", code, c.code)
			}
			if len(r.Diagnostics) != 1 {
				t.Fatalf("want one diagnostic: %+v", r.Diagnostics)
			}
			d := r.Diagnostics[0]
			if d.ID != c.id || d.Severity != c.sev || d.Line != 6 || !strings.HasSuffix(d.File, "Main.ld") || !strings.Contains(d.Message, c.msg) {
				t.Errorf("got %+v, want %s %s on Main.ld line 6", d, c.id, c.sev)
			}
		})
	}
}

// In a library block (where an import keeps an Add-On Instruction's rung)
// the rung is said on the library's rung too, once, not as a block missing
// from the programs that use it (nor again by the Logix writer's rules,
// which see it through the program).
func TestCheckVerbatimRungInALibrary(t *testing.T) {
	blk := `FUNCTION_BLOCK Blk
VAR_INPUT Go : BOOL; END_VAR
VAR_OUTPUT Done : BOOL; END_VAR
VAR Src : ARRAY[0..9] OF DINT; Dst : ARRAY[0..9] OF DINT; END_VAR
LD
  RUNG r0 (* done *)
    Go ( Done )
  RUNG keep (* @logix verbatim text: 'COP(Src[0],Dst[0],10);', operands: 'Src, Dst', reason: 'COP reads past its source' *)
END_LD
END_FUNCTION_BLOCK
`
	main := "PROGRAM Main\nVAR_EXTERNAL Run : BOOL; Out : BOOL; END_VAR\nVAR b : Blk; END_VAR\nLD\n  RUNG r0 (* drive *)\n    Run b:Blk() ( Out )\nEND_LD\nEND_PROGRAM\n"
	manifest := "name: p\ntasks:\n  - program: Main.ld\n    scan: 100ms\ntags:\n  - { name: Run, role: input, init: false }\n  - { name: Out, role: output, init: false }\n"
	logix := "target:\n  logix:\n    controller: Mini\n    processor: 1756-L85E\n    revision: \"38.11\"\n    task: MainTask\n"
	for _, c := range []struct {
		name, manifest, id, sev string
		code                    int
	}{
		{"no target", manifest, "ld/verbatim-rung", "error", 1},
		{"logix target", manifest + logix, "logix/verbatim-rung", "warning", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, code, _ := checkJSONIn(t, map[string]string{"nautilus.yaml": c.manifest, "Main.ld": main, "Blk.ld": blk})
			if code != c.code {
				t.Errorf("exit %d, want %d: %+v", code, c.code, r.Diagnostics)
			}
			found := 0
			for _, d := range r.Diagnostics {
				if d.ID == c.id && d.Severity == c.sev && d.Line == 8 && strings.HasSuffix(d.File, "Blk.ld") && strings.Contains(d.Message, "rung keep") {
					found++
				}
			}
			if found != 1 || (c.code == 0 && len(r.Diagnostics) != 1) {
				t.Errorf("want one %s %s on Blk.ld line 8 (and on a Logix target nothing else): %+v", c.id, c.sev, r.Diagnostics)
			}
		})
	}
}

// The two ways lang/ld lets a verbatim rung through are for analysis only:
// a copy of the source that compiles (ld.AnalysisSource) and a transpile
// that compiles the rung as its operands (ld.TranspileOptions
// .AllowVerbatim). Neither is ever a program that runs, is written to
// disk, or is deployed, so only these files may use them: check, in
// memory; the editor's analysis on a Logix target (diagnostics and
// references, through stproject.AnalysisOverlay); the Logix writer's
// lowering that finds the tags a program names; and the importer asking
// whether a rung would pass check beside the project's blocks, which keeps
// only the error (storage.go, compiles); and `naut compose` on a Logix
// target asking whether the rest of a library compiles, which keeps only
// the error too (stproject.ComposeLibraries). Anything new is a
// reviewed change to this list.
func TestVerbatimAnalysisStaysInCheck(t *testing.T) {
	allowed := map[string][]string{
		"AnalysisSource": {"lang/ld/verbatim.go", "cmd/naut/check.go", "cmd/naut/check_analysisfs.go",
			"internal/stproject/analysis.go", "internal/lsp/analysis.go", "internal/lsp/references.go", "logix/importer/storage.go"},
		"AnalysisOverlay": {"internal/stproject/analysis.go", "cmd/naut/check_analysisfs.go", "internal/lsp/server.go"},
		"AllowVerbatim":   {"lang/ld/ld.go", "cmd/naut/check.go", "logix/writer/uses.go", "internal/stproject/composelogix.go"},
		// compose's lenient library set: never the project's load.
		"ComposeLibraries": {"internal/stproject/composelogix.go", "internal/stproject/composelogix_js.go", "internal/composecmd/composecmd.go"},
		// check's own wrappers, in the package naut run and naut test
		// live in too.
		"analysisFS":      {"cmd/naut/check_analysisfs.go", "cmd/naut/check.go"},
		"verbatimOverlay": {"cmd/naut/check_analysisfs.go", "cmd/naut/check.go"},
	}
	root := filepath.Join("..", "..")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "testdata":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		for way, files := range allowed {
			if strings.Contains(string(b), way) && !slices.Contains(files, rel) {
				t.Errorf("%s uses %s, which is for naut check's analysis only (allowed in %v)", rel, way, files)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Every kept rung is said on its own, and the rest of the file is still
// checked: two kept rungs and a contact on an undeclared name are three
// diagnostics, on either target, the target's rules not saying the kept
// rungs again.
func TestCheckEveryVerbatimRungAndTheRest(t *testing.T) {
	prog := `PROGRAM Main
VAR_EXTERNAL Run : BOOL; Out : BOOL; Src : ARRAY[0..9] OF DINT; Dst : ARRAY[0..9] OF DINT; END_VAR
LD
  RUNG keep1 (* @logix verbatim text: 'COP(Src[0],Dst[0],10);', operands: 'Src, Dst', reason: 'first' *)
  RUNG r1 (* drive *)
    Nowhere ( Out )
  RUNG keep2 (* @logix verbatim text: 'COP(Dst[0],Src[0],10);', operands: 'Src, Dst', reason: 'second' *)
END_LD
END_PROGRAM
`
	manifest := "name: p\ntasks:\n  - program: Main.ld\n    scan: 100ms\ntags:\n" +
		"  - { name: Run, role: input, init: false }\n  - { name: Out, role: output, init: false }\n" +
		"  - { name: Src, role: state, type: \"ARRAY[0..9] OF DINT\" }\n  - { name: Dst, role: state, type: \"ARRAY[0..9] OF DINT\" }\n"
	logix := "target:\n  logix:\n    controller: Mini\n    processor: 1756-L85E\n    revision: \"38.11\"\n    task: MainTask\n"
	for _, c := range []struct{ name, manifest, id string }{
		{"no target", manifest, "ld/verbatim-rung"},
		{"logix target", manifest + logix, "logix/verbatim-rung"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, code, _ := checkJSONIn(t, map[string]string{"nautilus.yaml": c.manifest, "Main.ld": prog})
			if code != 1 {
				t.Errorf("exit %d, want 1", code)
			}
			var got []string
			for _, d := range r.Diagnostics {
				got = append(got, d.ID+"@"+strconv.Itoa(d.Line))
			}
			if len(r.Diagnostics) != 3 || r.Diagnostics[0].ID != c.id || r.Diagnostics[0].Line != 4 || r.Diagnostics[1].ID != c.id || r.Diagnostics[1].Line != 7 ||
				r.Diagnostics[2].Line != 5 || !strings.Contains(r.Diagnostics[2].Message, "Nowhere") {
				t.Errorf("diagnostics %v, want %s on lines 4 and 7 and the undeclared contact on rung r1, line 5:\n%+v", got, c.id, r.Diagnostics)
			}
		})
	}
}

// The analysis copy is check's alone. A Logix project whose kept rungs (in
// its program and in a block) pass `naut check --target logix` is still
// refused by everything that runs it: naut run's load and compile, naut
// build (which naut deploy runs first) and naut test, each reading the
// files as written.
func TestVerbatimRungRefusedOutsideCheck(t *testing.T) {
	main := `PROGRAM Main
VAR_EXTERNAL Run : BOOL; Out : BOOL; Sp : DINT; Dst : DINT; END_VAR
VAR b : Blk; END_VAR
LD
  RUNG r0 (* drive *)
    Run b:Blk(Lim := Sp) ( Out )
  RUNG keep (* @logix verbatim text: 'XIC(Run)MOV(Sp,Dst);', operands: 'Run, Sp, Dst', reason: 'kept' *)
END_LD
END_PROGRAM
`
	blk := `FUNCTION_BLOCK Blk
VAR_INPUT Go : BOOL; Lim : DINT; END_VAR
VAR_OUTPUT Done : BOOL; END_VAR
VAR Acc : DINT; END_VAR
LD
  RUNG r0 (* done *)
    Go ( Done )
  RUNG keep (* @logix verbatim text: 'XIC(Go)MOV(Lim,Acc);', operands: 'Go, Lim, Acc', reason: 'kept' *)
END_LD
END_FUNCTION_BLOCK
`
	manifest := "name: p\ntasks:\n  - program: Main.ld\n    scan: 100ms\ntags:\n" +
		"  - { name: Run, role: input, init: false }\n  - { name: Out, role: output, init: false }\n" +
		"  - { name: Sp, role: setpoint, type: DINT }\n  - { name: Dst, role: state, type: DINT }\n" +
		"target:\n  logix:\n    controller: Mini\n    processor: 1756-L85E\n    revision: \"38.11\"\n    task: MainTask\n"
	r, code, dir := checkJSONIn(t, map[string]string{"nautilus.yaml": manifest, "Main.ld": main, "Blk.ld": blk})
	if code != 0 || len(r.Diagnostics) != 2 {
		t.Fatalf("check: exit %d, want 0 with the two kept rungs' warnings: %+v", code, r.Diagnostics)
	}
	for _, d := range r.Diagnostics {
		if d.ID != "logix/verbatim-rung" || d.Severity != "warning" {
			t.Errorf("check: %+v, want only logix/verbatim-rung warnings", d)
		}
	}

	const refused = "is kept as Logix text"
	proj, err := project.Load(os.DirFS(dir), "")
	if err == nil {
		_, err = runtime.New(proj.Runtime)
	}
	if err == nil || !strings.Contains(err.Error(), refused) {
		t.Errorf("the project's load and compile: %v, want the kept rung refused", err)
	}
	t.Setenv("NAUTILUS_ADDR", "127.0.0.1:0")
	for _, c := range []struct {
		name string
		run  func() int
	}{
		{"naut run", func() int {
			// A run that starts would serve until stopped: one that has not
			// refused within the deadline did not refuse.
			done := make(chan int, 1)
			go func() { done <- runRun([]string{dir}) }()
			select {
			case code := <-done:
				return code
			case <-time.After(20 * time.Second):
				fmt.Fprintln(os.Stderr, "naut run started")
				return 0
			}
		}},
		{"naut build", func() int { return runBuild([]string{"-o", filepath.Join(t.TempDir(), "ctl"), dir}) }},
		{"naut test", func() int { return runTest([]string{dir}) }},
	} {
		_, out, code := captureOutErr(t, c.run)
		if code == 0 || !strings.Contains(out, refused) {
			t.Errorf("%s: exit %d, want the kept rung refused:\n%s", c.name, code, out)
		}
	}
}

// logix/verbatim-rung is a warning, so it can be switched off: by an
// @allow (one without a reason still does, and is warned of, as every
// @allow is) or by check: disable: in nautilus.yaml.
func TestCheckVerbatimRungWarningSilenced(t *testing.T) {
	prog := func(allow string) string {
		return "PROGRAM Main\n" + allow + `VAR_EXTERNAL Run : BOOL; Out : BOOL; Src : ARRAY[0..9] OF DINT; Dst : ARRAY[0..9] OF DINT; END_VAR
LD
  RUNG r0 (* drive *)
    Run ( Out )
  RUNG keep (* @logix verbatim text: 'COP(Src[0],Dst[0],10);', operands: 'Src, Dst', reason: 'COP reads past its source' *)
END_LD
END_PROGRAM
`
	}
	manifest := "name: p\ntasks:\n  - program: Main.ld\n    scan: 100ms\ntags:\n" +
		"  - { name: Run, role: input, init: false }\n  - { name: Out, role: output, init: false }\n" +
		"  - { name: Src, role: state, type: \"ARRAY[0..9] OF DINT\" }\n  - { name: Dst, role: state, type: \"ARRAY[0..9] OF DINT\" }\n" +
		"target:\n  logix:\n    controller: Mini\n    processor: 1756-L85E\n    revision: \"38.11\"\n    task: MainTask\n"
	for _, c := range []struct {
		name, manifest, prog string
		want                 []string // the diagnostics' IDs
	}{
		{"said", manifest, prog(""), []string{"logix/verbatim-rung"}},
		{"@allow", manifest, prog("(* @allow logix/verbatim-rung: the COP stays as Studio wrote it *)\n"), nil},
		{"@allow without a reason", manifest, prog("(* @allow logix/verbatim-rung *)\n"), []string{"lint/allow-no-reason"}},
		{"check: disable:", manifest + "check:\n  disable: [logix/verbatim-rung]\n", prog(""), nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, code, _ := checkJSONIn(t, map[string]string{"nautilus.yaml": c.manifest, "Main.ld": c.prog})
			var got []string
			for _, d := range r.Diagnostics {
				got = append(got, d.ID)
			}
			if code != 0 || !slices.Equal(got, c.want) {
				t.Errorf("exit %d, diagnostics %v, want 0 and %v:\n%+v", code, got, c.want, r.Diagnostics)
			}
		})
	}
}
