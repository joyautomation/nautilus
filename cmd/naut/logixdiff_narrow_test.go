package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/writer"
)

// An import that left an Add-On Instruction incomplete (a rung kept as a
// "// not imported" comment) refuses every write that would carry it. The
// diff narrows that: a block nothing in the render names is left out of
// the render and reads REFUSED with the import's reason, and the rest is
// judged. Anything that names it (a call, a tag of its type) keeps it in,
// and the render is refused as before. write, deploy and serve never
// narrow.

const narrowLadder = `PROGRAM Line
VAR_EXTERNAL Run : BOOL; Lamp : BOOL; END_VAR
LD
  RUNG r1
    Run ( Lamp )
END_LD
END_PROGRAM
`

const narrowAOI = `<AddOnInstructionDefinitions>
<AddOnInstructionDefinition Name="Bad" Revision="1.0" ExecutePrescan="false" ExecutePostscan="false" ExecuteEnableInFalse="false" CreatedDate="2026-01-01T00:00:00.000Z" CreatedBy="x" EditedDate="2026-01-01T00:00:00.000Z" EditedBy="x" SoftwareRevision="v38.01">
<Parameters/><LocalTags/><Routines><Routine Name="Logic" Type="RLL"><RLLContent><Rung Number="0" Type="N"><Text><![CDATA[NOP();]]></Text></Rung></RLLContent></Routine></Routines>
</AddOnInstructionDefinition>
</AddOnInstructionDefinitions>
`

// narrowProject writes a one-routine upload that also holds AOI Bad,
// imports it, and marks Bad's imported source incomplete. It returns the
// project, the upload and Bad's source file.
func narrowProject(t *testing.T) (proj, up, lib string) {
	t.Helper()
	src := t.TempDir()
	p := filepath.Join(src, "Line.ld")
	if err := os.WriteFile(p, []byte(narrowLadder), 0o644); err != nil {
		t.Fatal(err)
	}
	up = filepath.Join(src, "up.L5X")
	var c int
	e, _ := captureStderr(t, func() int {
		captureStdout(t, func() int {
			c = runLogixWrite([]string{p, "-o", up, "--controller", "Mini", "--program", "Line", "--routine", "Main"})
			return c
		})
		return c
	})
	if c != 0 {
		t.Fatalf("write: %d %s", c, e)
	}
	editFile(t, up, func(s string) string {
		if !strings.Contains(s, "<Tags>") {
			t.Fatalf("no <Tags> in the upload")
		}
		return strings.Replace(s, "<Tags>", narrowAOI+"<Tags>", 1)
	})
	proj = importOf(t, up)
	filepath.WalkDir(filepath.Join(proj, "lib"), func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if b, _ := os.ReadFile(path); strings.Contains(string(b), "FUNCTION_BLOCK Bad") {
				lib = path
			}
		}
		return nil
	})
	if lib == "" {
		t.Fatalf("the import wrote no source for AOI Bad")
	}
	editFile(t, lib, func(s string) string {
		if !strings.Contains(s, "END_LD") {
			t.Fatalf("Bad's source is not ladder:\n%s", s)
		}
		return strings.Replace(s, "END_LD", "  // not imported (COP: x): COP(a, b, 1);\nEND_LD", 1)
	})
	return proj, up, lib
}

// (a) Nothing names the incomplete block: the routine is judged, the block
// reads REFUSED with the import's reason.
func TestLogixDiffLeavesOutAnUncalledIncompleteAOI(t *testing.T) {
	proj, up, _ := narrowProject(t)
	out, code := diffAll(t, proj, up)
	if code != 3 {
		t.Errorf("exit %d, want 3 (the AOI is REFUSED):\n%s", code, out)
	}
	if !strings.Contains(out, "SAME            routine Line/Main") {
		t.Errorf("the routine should be judged SAME:\n%s", out)
	}
	if !strings.Contains(out, "REFUSED         aoi Bad") || !strings.Contains(out, "not carried: rung") {
		t.Errorf("AOI Bad should be REFUSED with the import's reason:\n%s", out)
	}
	if strings.Contains(out, "routine Line/Main was refused") {
		t.Errorf("nothing should be refused for the routine's render:\n%s", out)
	}
}

// (b) The routine calls the incomplete block: it stays in, and the routine's
// render is refused as before.
func TestLogixDiffKeepsACalledIncompleteAOI(t *testing.T) {
	proj, up, _ := narrowProject(t)
	editFile(t, filepath.Join(proj, "Line.ld"), func(s string) string {
		if !strings.Contains(s, "END_LD") {
			t.Fatalf("no program file Line_Main.ld:\n%s", s)
		}
		return strings.Replace(strings.Replace(s, "END_LD", "  RUNG r9\n    Run b1:Bad()\nEND_LD", 1), "LD\n", "VAR b1 : Bad; END_VAR\nLD\n", 1)
	})
	out, code := diffAll(t, proj, up)
	if code != 3 || !strings.Contains(out, "is an import that did not carry every rung") || strings.Contains(out, "SAME            routine Line/Main") {
		t.Errorf("exit %d, want the routine REFUSED for the incomplete block it calls:\n%s", code, out)
	}
}

// (d) A tag of the block's type names it too: it stays in, and the render is
// refused as before.
func TestLogixDiffKeepsAnIncompleteAOIATagIsAnInstanceOf(t *testing.T) {
	proj, up, _ := narrowProject(t)
	editFile(t, filepath.Join(proj, "tags", "logix.yaml"), func(s string) string {
		return s + "- { name: Inst1, role: state, type: Bad }\n"
	})
	out, code := diffAll(t, proj, up)
	if code != 3 || !strings.Contains(out, "is an import that did not carry every rung") || strings.Contains(out, "SAME            routine Line/Main") {
		t.Errorf("exit %d, want the render REFUSED for the instance tag's block:\n%s", code, out)
	}
}

// (e) Another library calls the incomplete block: it stays in, and the
// render is refused as before (the caller would not build without it).
func TestLogixDiffKeepsAnIncompleteAOIAnotherLibraryCalls(t *testing.T) {
	proj, up, lib := narrowProject(t)
	caller := "FUNCTION_BLOCK Caller\nVAR b1 : Bad; END_VAR\nb1();\nEND_FUNCTION_BLOCK\n"
	if err := os.WriteFile(filepath.Join(filepath.Dir(lib), "Caller.st"), []byte(caller), 0o644); err != nil {
		t.Fatal(err)
	}
	out, code := diffAll(t, proj, up)
	if code != 3 || !strings.Contains(out, "is an import that did not carry every rung") || strings.Contains(out, "SAME            routine Line/Main") {
		t.Errorf("exit %d, want the render REFUSED for the block another library calls:\n%s", code, out)
	}
}

// (c) The narrowing is the diff's alone: naut logix write refuses the same
// project, and so does every writer entry deploy and serve send, fed the
// libraries the project loader gives them.
func TestLogixWriteStillRefusesAnUncalledIncompleteAOI(t *testing.T) {
	proj, _, _ := narrowProject(t)
	out := filepath.Join(t.TempDir(), "out.L5X")
	var c int
	e, _ := captureStderr(t, func() int {
		captureStdout(t, func() int {
			c = runLogixWrite([]string{filepath.Join(proj, "Line.ld"), "-o", out})
			return c
		})
		return c
	})
	if c == 0 || !strings.Contains(e, "is an import that did not carry every rung") {
		t.Errorf("naut logix write: exit %d, want the incomplete import refused:\n%s", c, e)
	}
	p, err := loadLogixProject(proj)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.target.Libs) == 0 {
		t.Fatal("the loader gave no libraries")
	}
	w := writer.Options{Libs: p.target.Libs}
	for name, call := range map[string]func() error{
		"Write":               func() error { _, _, err := writer.Write(p.source, w); return err },
		"WriteSkeleton":       func() error { _, _, err := writer.WriteSkeleton("program.ld", p.source, w); return err },
		"WriteProgramPartial": func() error { _, _, err := writer.WriteProgramPartial("program.ld", p.source, w); return err },
	} {
		if err := call(); err == nil || !strings.Contains(err.Error(), "is an import that did not carry every rung") {
			t.Errorf("writer.%s: %v, want the incomplete import refused", name, err)
		}
	}
}
