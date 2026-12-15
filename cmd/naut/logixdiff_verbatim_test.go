package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/runtime"
)

// keptSplit is a rung the import refuses to split: a box ahead of an
// edge coil with a coil after it (a coil the writer would not write in
// place, so the import splits the rung there), which Logix runs once and a
// split would run once per rung. It spells n as N, as a hand-edited Logix
// rung may.
const keptSplit = "ADD(N,1,n)OSR(s,f)OTE(y);"

// keptSplitUpload is an upload, as the Logix writer writes one, whose
// second rung is keptSplit.
func keptSplitUpload(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	prog := `PROGRAM Main
VAR_EXTERNAL Run : BOOL; Out : BOOL; f : BOOL; s : BOOL; y : BOOL; n : DINT; m : DINT; END_VAR
LD
  RUNG r0 (* drive the output *)
    Run ( Out )
  RUNG r1 (* to be the kept rung *)
    Run ( f )
  RUNG r2
    f { m := n }
END_LD
END_PROGRAM
`
	manifest := "name: p\ntasks:\n  - program: Main.ld\n    scan: 100ms\ntags:\n" +
		"  - { name: Run, role: input, init: false }\n  - { name: Out, role: output, init: false }\n" +
		"  - { name: f, role: state, init: false }\n  - { name: s, role: state, init: false }\n  - { name: y, role: state, init: false }\n  - { name: n, role: state, type: DINT }\n  - { name: m, role: state, type: DINT }\n" +
		"target:\n  logix:\n    controller: Mini\n    processor: 1756-L85E\n    revision: \"38.11\"\n    task: MainTask\n"
	writeFiles2(t, dir, map[string]string{"nautilus.yaml": manifest, "Main.ld": prog})
	up := filepath.Join(t.TempDir(), "up.L5X")
	var c int
	e, _ := captureStderr(t, func() int {
		captureStdout(t, func() int {
			c = runLogixWrite([]string{filepath.Join(dir, "Main.ld"), "-o", up, "--controller", "Mini"})
			return c
		})
		return c
	})
	if c != 0 {
		t.Fatalf("write: %d %s", c, e)
	}
	raw, err := os.ReadFile(up)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "<![CDATA[XIC(Run)OTE(f);]]>") {
		t.Fatalf("fixture: the upload lacks the rung to replace:\n%s", raw)
	}
	if err := os.WriteFile(up, []byte(strings.Replace(string(raw), "<![CDATA[XIC(Run)OTE(f);]]>", "<![CDATA["+keptSplit+"]]>", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	return up
}

// A rung the import cannot carry as nautilus logic, kept as its Logix
// text (@logix verbatim), goes back byte for byte: `naut logix diff`
// finds the import SAME as its upload, nothing refused, nothing not
// carried (#1868). Its text spells a tag in another case than the tag's
// declaration (N for n): kept as it was written.
func TestLogixVerbatimRungRoundTrip(t *testing.T) {
	up := keptSplitUpload(t)
	proj := importOf(t, up)
	matches, _ := filepath.Glob(filepath.Join(proj, "*.ld"))
	if len(matches) != 1 {
		t.Fatalf("imported ladder files: %v", matches)
	}
	src, _ := os.ReadFile(matches[0])
	if s := string(src); !strings.Contains(s, "@logix verbatim text: '"+keptSplit+"'") || strings.Contains(s, "not imported") {
		t.Fatalf("the import does not keep the rung as its Logix text:\n%s", s)
	}
	stdout, _, code := diffRun(t, proj, up)
	if code != 0 {
		t.Errorf("the import differs from its upload (exit %d):\n%s", code, stdout)
	}
	for _, l := range strings.Split(stdout, "\n") {
		if strings.HasPrefix(l, "CHANGED") || strings.HasPrefix(l, "REFUSED") || strings.HasPrefix(l, "EQUIVALENT-TEXT") || strings.HasPrefix(l, "NOT-CARRIED") || strings.HasPrefix(l, "ONLY-") {
			t.Errorf("the import differs from its upload: %s", l)
		}
	}
}

// A project the import made with a rung kept as Logix text is the Logix
// writer's alone: every path that would run it refuses it, naming the
// rung, rather than run the program with that rung silently skipped. The
// project's load and compile (what the playground runs), naut run, naut
// build, naut test and naut deploy (which builds first).
func TestImportedKeptRungRefusedOutsideTheLogixTarget(t *testing.T) {
	proj := importOf(t, keptSplitUpload(t))
	const refused = "is kept as Logix text"
	p, err := project.Load(os.DirFS(proj), "")
	if err == nil {
		_, err = runtime.New(p.Runtime)
	}
	if err == nil || !strings.Contains(err.Error(), refused) {
		t.Errorf("the project's load and compile: %v, want the kept rung refused", err)
	}
	// A runtime file deploy would build on (an executable's magic number
	// is all its check reads): never run, never sent.
	runner := filepath.Join(t.TempDir(), "naut.exe")
	writeFiles2(t, filepath.Dir(runner), map[string]string{"naut.exe": "MZ, never run"})
	t.Setenv("NAUTILUS_ADDR", "127.0.0.1:0")
	for _, c := range []struct {
		name string
		run  func() int
	}{
		{"naut run", func() int {
			done := make(chan int, 1)
			go func() { done <- runRun([]string{proj}) }()
			select {
			case code := <-done:
				return code
			case <-time.After(20 * time.Second):
				fmt.Fprintln(os.Stderr, "naut run started")
				return 0
			}
		}},
		{"naut build", func() int { return runBuild([]string{"-o", filepath.Join(t.TempDir(), "ctl"), proj}) }},
		{"naut test", func() int { return runTest([]string{proj}) }},
		{"naut deploy", func() int {
			return runDeploy([]string{"install", "-runtime", runner, "nobody@192.0.2.1", proj})
		}},
	} {
		_, out, code := captureOutErr(t, c.run)
		if code == 0 || !strings.Contains(out, refused) {
			t.Errorf("%s: exit %d, want the kept rung refused:\n%s", c.name, code, out)
		}
	}
}
