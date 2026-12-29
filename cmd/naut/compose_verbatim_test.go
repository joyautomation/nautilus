package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/runtime"
)

// A ladder library that keeps a rung as Logix text composes on a Logix
// target, which sends the rung back unchanged, and on no other. What it
// composes to is never a program with a hole in it: the library joins as
// written, so a nautilus controller sent that source refuses it, naming the
// rung, whatever language the program is in.
func TestComposeVerbatimRungInALibrary(t *testing.T) {
	const keep = "  RUNG keep (* @logix verbatim text: 'COP(Src[0],Dst[0],10);', operands: 'Src, Dst', reason: 'COP reads past its source' *)\n"
	const refused = "rung keep is kept as Logix text"
	blk := "FUNCTION_BLOCK Blk\nVAR_INPUT Go : BOOL; END_VAR\nVAR_OUTPUT Done : BOOL; END_VAR\n" +
		"VAR Src : ARRAY[0..9] OF DINT; Dst : ARRAY[0..9] OF DINT; END_VAR\nLD\n" + keep +
		"  RUNG r1 (* done *)\n    Go ( Done )\nEND_LD\nEND_FUNCTION_BLOCK\n"
	other := "FUNCTION_BLOCK Other\nVAR_INPUT Go : BOOL; END_VAR\nVAR_OUTPUT Done : BOOL; END_VAR\nLD\n  RUNG r0\n    Go ( Done )\nEND_LD\nEND_FUNCTION_BLOCK\n"
	head := "PROGRAM Main\nVAR_EXTERNAL Run : BOOL; Out : BOOL; END_VAR\n"
	st := head + "VAR b : Blk; END_VAR\nb(Go := Run);\nOut := b.Done;\nEND_PROGRAM\n"
	manifest := "name: p\ntasks:\n  - program: Main.st\n    scan: 100ms\n"
	logix := manifest + "target:\n  logix:\n    controller: Mini\n    processor: 1756-L85E\n    revision: \"38.11\"\n    task: MainTask\n"

	for _, c := range []struct {
		name, manifest, blk, want string // want: the refusal, "" when it composes
	}{
		{"logix target", logix, blk, ""},
		{"no target", manifest, blk, refused},
		{"siemens target", manifest + "target:\n  siemens: {}\n", blk, refused},
		{"logix: with nothing under it", manifest + "target:\n  logix:\n", blk, refused},
		{"a manifest that does not decode", manifest + "target:\n  logix: yes\n", blk, refused},
		{"logix target, another error after the kept rung", logix, strings.Replace(blk, "Go ( Done )", "Go ( Done", 1), "lib/blk.ld: ld:"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := writeTree(t, map[string]string{"nautilus.yaml": c.manifest, "Main.st": st, "lib/blk.ld": c.blk, "lib/other.ld": other})
			out, stderr, code := compose(t, "", "--json", dir)
			if c.want != "" {
				if code != 1 || !strings.Contains(stderr, c.want) || out != "" {
					t.Fatalf("compose = %d %q, want 1 and %q", code, stderr, c.want)
				}
				return
			}
			if code != 0 {
				t.Fatalf("compose = %d: %s", code, stderr)
			}
			var res composeResult
			if err := json.Unmarshal([]byte(out), &res); err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(res.Libraries, " "); got != "lib/blk.ld lib/other.ld" {
				t.Errorf("libraries = %s", got)
			}
			// As written, whole; the library with no kept rung transpiled as ever.
			if !strings.HasPrefix(res.Prelude, blk) || strings.Contains(res.Prelude[len(blk):], "RUNG") || !strings.Contains(res.Prelude, "FUNCTION_BLOCK Other") {
				t.Errorf("prelude:\n%s", res.Prelude)
			}
		})
	}

	for file, prog := range map[string]string{
		"Main.st":   st,
		"unused.st": head + "Out := Run;\nEND_PROGRAM\n",
		"Main.ld":   head + "LD\n  RUNG r\n    Run ( Out )\nEND_LD\nEND_PROGRAM\n",
		"Main.fbd":  head + "FBD\n  Out := Run\nEND_FBD\nEND_PROGRAM\n",
		"Main.sfc":  head + "SFC\n  INITIAL_STEP S0:\n  END_STEP\n  STEP S1:\n  END_STEP\n  TRANSITION FROM S0 TO S1 := Run; END_TRANSITION\nEND_SFC\nEND_PROGRAM\n",
	} {
		t.Run("a controller refuses "+file, func(t *testing.T) {
			dir := writeTree(t, map[string]string{"nautilus.yaml": strings.Replace(logix, "Main.st", file, 1), file: prog, "lib/blk.ld": blk})
			src, stderr, code := compose(t, "", filepath.Join(dir, file))
			if code != 0 {
				t.Fatalf("compose = %d: %s", code, stderr)
			}
			if _, err := runtime.Compile(src); err == nil || !strings.Contains(err.Error(), refused) {
				t.Errorf("runtime.Compile = %v, want %q", err, refused)
			}
			// The download's dry run and the download itself.
			running := head + "Out := Run;\nEND_PROGRAM\n"
			rt, err := runtime.New(runtime.Options{Program: running, Tags: []runtime.TagDef{runtime.State("Run", false), runtime.State("Out", false)}})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := rt.Program().PreviewWarm(src); err == nil || !strings.Contains(err.Error(), refused) {
				t.Errorf("PreviewWarm = %v, want %q", err, refused)
			}
			if _, err := rt.Program().SwapWarm(src); err == nil || !strings.Contains(err.Error(), refused) {
				t.Errorf("SwapWarm = %v, want %q", err, refused)
			}
		})
	}
}

// A comment left open in another file can swallow the kept library, and a
// controller would then run whatever is left: compose refuses it.
func TestComposeVerbatimRungHiddenByAComment(t *testing.T) {
	blk := "FUNCTION_BLOCK Blk\nVAR_INPUT Go : BOOL; END_VAR\nVAR_OUTPUT Done : BOOL; END_VAR\nLD\n" +
		"  RUNG keep (* @logix verbatim text: 'OTE(Done);', operands: 'Done', reason: 'kept' *)\nEND_LD\nEND_FUNCTION_BLOCK\n"
	open := "FUNCTION_BLOCK Blk\nVAR_INPUT Go : BOOL; END_VAR\nVAR_OUTPUT Done : BOOL; END_VAR\nDone := Go;\nEND_FUNCTION_BLOCK\n(*\n"
	main := "PROGRAM Main\nVAR_EXTERNAL Run : BOOL; Out : BOOL; END_VAR\nVAR b : Blk; END_VAR\nb(Go := Run);\nOut := b.Done;\nEND_PROGRAM\n"
	manifest := "name: p\ntasks:\n  - program: Main.st\n    scan: 100ms\ntarget:\n  logix:\n    controller: Mini\n"
	for name, files := range map[string]map[string]string{
		"closed by the library": {"lib/blk.ld": blk + "// *)\n", "Main.st": main},
		"closed by the program": {"lib/blk.ld": blk, "Main.st": "*)\n" + main},
	} {
		t.Run(name, func(t *testing.T) {
			files["nautilus.yaml"], files["lib/a.st"] = manifest, open
			out, stderr, code := compose(t, "", "--json", writeTree(t, files))
			if code != 1 || out != "" || !strings.Contains(stderr, "lib/blk.ld keeps a rung as Logix text") {
				t.Errorf("compose = %d %q, want 1 naming lib/blk.ld:\n%s", code, stderr, out)
			}
		})
	}
}

// A kept rung in an unsaved editor buffer is one like any other.
func TestComposeVerbatimRungInABuffer(t *testing.T) {
	blk := "FUNCTION_BLOCK Blk\nVAR_INPUT Go : BOOL; END_VAR\nVAR_OUTPUT Done : BOOL; END_VAR\nLD\n  RUNG r\n    Go ( Done )\nEND_LD\nEND_FUNCTION_BLOCK\n"
	kept := strings.Replace(blk, "END_LD", "  RUNG keep (* @logix verbatim text: 'OTE(Done);', operands: 'Done', reason: 'kept' *)\nEND_LD", 1)
	main := "PROGRAM Main\nVAR_EXTERNAL Run : BOOL; Out : BOOL; END_VAR\nOut := Run;\nEND_PROGRAM\n"
	buffers, _ := json.Marshal(map[string]string{"lib/blk.ld": kept})
	for target, want := range map[string]int{"target:\n  logix:\n    controller: Mini\n": 0, "": 1} {
		dir := writeTree(t, map[string]string{"nautilus.yaml": "name: p\ntasks:\n  - program: Main.st\n    scan: 100ms\n" + target, "Main.st": main, "lib/blk.ld": blk})
		out, stderr, code := compose(t, string(buffers), "--overrides", "-", filepath.Join(dir, "Main.st"))
		if code != want || (code == 0) != strings.HasPrefix(out, kept) {
			t.Errorf("target %q: compose = %d %q, want %d", target, code, stderr, want)
		}
	}
}
