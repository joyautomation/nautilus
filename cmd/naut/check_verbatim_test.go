package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// A rung kept as Logix text (@logix verbatim) is an error on the rung: for
// a project with no Logix target, which cannot run it, and on a Logix
// project, whose writer does not send it back yet; never a bare transpile
// failure.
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
		name, manifest, id, msg string
	}{
		{"no target", manifest, "ld/verbatim-rung", "or write it for any target but Logix"},
		{"logix target", manifest + logix, "logix/verbatim-rung", "the Logix writer does not send that text back yet"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, code, _ := checkJSONIn(t, map[string]string{"nautilus.yaml": c.manifest, "Main.ld": prog})
			if code != 1 {
				t.Errorf("exit %d, want 1", code)
			}
			if len(r.Diagnostics) != 1 {
				t.Fatalf("want one diagnostic: %+v", r.Diagnostics)
			}
			d := r.Diagnostics[0]
			if d.ID != c.id || d.Severity != "error" || d.Line != 6 || !strings.HasSuffix(d.File, "Main.ld") || !strings.Contains(d.Message, c.msg) {
				t.Errorf("got %+v, want %s on Main.ld line 6", d, c.id)
			}
		})
	}
}

// In a library block (where an import keeps an Add-On Instruction's rung)
// the refusal is on the library's rung too, not only a block missing from
// the programs that use it.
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
	for _, c := range []struct{ name, manifest, id string }{
		{"no target", manifest, "ld/verbatim-rung"},
		{"logix target", manifest + logix, "logix/verbatim-rung"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, code, _ := checkJSONIn(t, map[string]string{"nautilus.yaml": c.manifest, "Main.ld": main, "Blk.ld": blk})
			if code != 1 {
				t.Errorf("exit %d, want 1", code)
			}
			found := false
			for _, d := range r.Diagnostics {
				found = found || (d.ID == c.id && d.Severity == "error" && d.Line == 8 && strings.HasSuffix(d.File, "Blk.ld") && strings.Contains(d.Message, "rung keep"))
			}
			if !found {
				t.Errorf("no %s on Blk.ld line 8: %+v", c.id, r.Diagnostics)
			}
		})
	}
}

// The two ways lang/ld lets a verbatim rung through are for analysis only:
// a copy of the source that compiles (ld.AnalysisSource) and a transpile
// that compiles the rung as its operands (ld.TranspileOptions
// .AllowVerbatim). Neither is ever a program that runs, is written to
// disk, or is deployed, so only these files may use them: check, in
// memory, and the Logix writer's lowering that finds the tags a program
// names. Anything new is a reviewed change to this list.
func TestVerbatimAnalysisStaysInCheck(t *testing.T) {
	allowed := map[string][]string{
		"AnalysisSource": {"lang/ld/verbatim.go", "cmd/naut/check.go"},
		"AllowVerbatim":  {"lang/ld/ld.go", "cmd/naut/check.go", "logix/writer/uses.go"},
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

// Every kept rung is its own error, and the rest of the file is still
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
