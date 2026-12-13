package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// An empty RUNG is nautilus's comment rung: the Logix writer writes it as
// NOP(), the form Studio verifies (an empty rung, `;`, imports but fails
// verification), and an import carries every NOP() rung, with a comment or
// without, as an empty RUNG where it stood, so `naut logix diff` finds the
// import SAME as its upload. Until this, the import kept a commented one as
// a `// not imported (NOP)` comment and the writer refused the whole
// routine for it, a NOP rung with no comment was silently dropped, and the
// ones it kept moved to the routine's top.
const emptyRungProg = `PROGRAM Main
VAR_EXTERNAL Run : BOOL; Out : BOOL; Out2 : BOOL; END_VAR
LD
  // Section: start-up
  RUNG r0

  RUNG r1 (* drive the output *)
    Run ( Out )

  // Spare rung kept for later
  // a second line
  RUNG r2

  RUNG r3

  RUNG r4 (* spare *)

  RUNG r5 (* last *)
    Run ( Out2 )
END_LD
END_PROGRAM
`

func emptyRungUpload(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{
		"nautilus.yaml": "name: p\ntasks:\n  - program: Main.ld\n    scan: 100ms\ntags:\n  - { name: Run, role: input, init: false }\n  - { name: Out, role: output, init: false }\n  - { name: Out2, role: output, init: false }\ntarget:\n  logix:\n    controller: Mini\n    processor: 1756-L85E\n    revision: \"38.11\"\n    task: MainTask\n",
		"Main.ld":       emptyRungProg,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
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
	return up
}

func TestLogixEmptyAndNOPRungsRoundTrip(t *testing.T) {
	up := emptyRungUpload(t)
	f, err := l5x.ParseFile(up)
	if err != nil {
		t.Fatal(err)
	}
	var rungs []l5x.Rung
	for _, p := range f.Controller.Programs {
		for _, r := range p.Routines {
			rungs = append(rungs, r.Rungs...)
		}
	}
	// What the writer gives Logix: each empty rung is NOP(), in its place,
	// with its comment.
	want := []struct{ text, comment string }{
		{"NOP();", "Section: start-up"},
		{"XIC(Run)OTE(Out);", "drive the output"},
		{"NOP();", "Spare rung kept for later\na second line"},
		{"NOP();", ""},
		{"NOP();", "spare"},
		{"XIC(Run)OTE(Out2);", "last"},
	}
	if len(rungs) != len(want) {
		t.Fatalf("the upload has %d rungs, want %d: %+v", len(rungs), len(want), rungs)
	}
	for i, w := range want {
		if rungs[i].Text != w.text || rungs[i].Comment != w.comment {
			t.Errorf("upload rung %d = %q (* %q *), want %q (* %q *)", i, rungs[i].Text, rungs[i].Comment, w.text, w.comment)
		}
	}

	proj := importOf(t, up)
	src, err := os.ReadFile(filepath.Join(proj, "MainProgram.ld"))
	if err != nil {
		matches, _ := filepath.Glob(filepath.Join(proj, "*.ld"))
		if len(matches) != 1 {
			t.Fatalf("imported ladder files: %v (%v)", matches, err)
		}
		src, _ = os.ReadFile(matches[0])
	}
	if s := string(src); strings.Contains(s, "not imported") || strings.Contains(s, "NOT deployable") || strings.Contains(s, "NOP") || strings.Count(s, "RUNG ") != 6 {
		t.Errorf("the import does not carry the empty and NOP rungs as rungs:\n%s", s)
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

// An export holding an empty rung (`;`) did not verify in Studio. The
// import carries it as an empty RUNG all the same, so the routine stays
// whole and writable, and says so in a note; the writer gives it back as
// NOP(), so the diff does not call that rung SAME.
func TestLogixImportedEmptyRungIsNotedAndNotSame(t *testing.T) {
	up := emptyRungUpload(t)
	raw, err := os.ReadFile(up)
	if err != nil {
		t.Fatal(err)
	}
	// Rung 3 (no comment) becomes `;`, as an unverified export holds it.
	n := strings.Count(string(raw), "<![CDATA[NOP();]]>")
	if n != 4 {
		t.Fatalf("fixture: %d NOP rungs in the upload, want 4", n)
	}
	parts := strings.SplitN(string(raw), "<![CDATA[NOP();]]>", 4)
	edited := parts[0] + "<![CDATA[NOP();]]>" + parts[1] + "<![CDATA[NOP();]]>" + parts[2] + "<![CDATA[;]]>" + parts[3]
	if err := os.WriteFile(up, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	proj := filepath.Join(t.TempDir(), "proj")
	out := captureStdout(t, func() int { return runLogixImport([]string{"--project", proj, up}) })
	if !strings.Contains(out, "rung 3 is empty (;), which Studio does not verify") {
		t.Errorf("the import does not note the empty rung:\n%s", out)
	}
	matches, _ := filepath.Glob(filepath.Join(proj, "*.ld"))
	if len(matches) != 1 {
		t.Fatalf("imported ladder files: %v", matches)
	}
	src, _ := os.ReadFile(matches[0])
	if s := string(src); strings.Contains(s, "not imported") || strings.Count(s, "RUNG ") != 6 {
		t.Errorf("the empty rung is not carried as a rung:\n%s", s)
	}
	stdout, _, code := diffRun(t, proj, up)
	if code == 0 || !strings.Contains(stdout, "rung 3") {
		t.Errorf("diff exit %d, want the rung written back as NOP() named as a difference:\n%s", code, stdout)
	}
}
