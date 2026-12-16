package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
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
<AddOnInstructionDefinition Name="%s" Revision="1.0" ExecutePrescan="false" ExecutePostscan="false" ExecuteEnableInFalse="false" CreatedDate="2026-01-01T00:00:00.000Z" CreatedBy="x" EditedDate="2026-01-01T00:00:00.000Z" EditedBy="x" SoftwareRevision="v38.01">
<Parameters/><LocalTags/><Routines><Routine Name="Logic" Type="RLL"><RLLContent><Rung Number="0" Type="N"><Text><![CDATA[NOP();]]></Text></Rung></RLLContent></Routine></Routines>
</AddOnInstructionDefinition>
</AddOnInstructionDefinitions>
`

// narrowProject writes a one-routine upload that also holds AOI Bad,
// imports it, and marks Bad's imported source incomplete. It returns the
// project, the upload and Bad's source file.
func narrowProject(t *testing.T) (proj, up, lib string) {
	t.Helper()
	return narrowProjectOf(t, "Bad", true)
}

// narrowProjectOf is narrowProject for an AOI of any name, its source
// marked incomplete or left as the import wrote it.
func narrowProjectOf(t *testing.T, aoi string, incomplete bool) (proj, up, lib string) {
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
	proj, lib = importWithAOI(t, up, aoi, incomplete)
	return proj, up, lib
}

// importWithAOI adds the AOI to the upload, imports it and returns the
// project and the AOI's source file, marked incomplete or left as it is.
func importWithAOI(t *testing.T, up, aoi string, incomplete bool) (proj, lib string) {
	t.Helper()
	editFile(t, up, func(s string) string {
		const none = "<AddOnInstructionDefinitions/>\n"
		if strings.Count(s, none) != 1 {
			t.Fatalf("the upload does not have one empty %s", none)
		}
		return strings.Replace(s, none, strings.Replace(narrowAOI, "%s", aoi, 1), 1)
	})
	proj = importOf(t, up)
	filepath.WalkDir(filepath.Join(proj, "lib"), func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if b, _ := os.ReadFile(path); strings.Contains(string(b), "FUNCTION_BLOCK "+l5x.Ident(aoi)+"\n") {
				lib = path
			}
		}
		return nil
	})
	if lib == "" {
		t.Fatalf("the import wrote no source for AOI %s", aoi)
	}
	if !incomplete {
		return proj, lib
	}
	editFile(t, lib, func(s string) string {
		if !strings.Contains(s, "END_LD") {
			t.Fatalf("Bad's source is not ladder:\n%s", s)
		}
		return strings.Replace(s, "END_LD", "  // not imported (COP: x): COP(a, b, 1);\nEND_LD", 1)
	})
	return proj, lib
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
	if code != 3 || !routineRefusedForBad(out) {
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
	if code != 3 || !routineRefusedForBad(out) {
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
	if code != 3 || !routineRefusedForBad(out) {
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

// routineRefusedForBad reports whether the diff output reads the routine
// itself REFUSED for incomplete block Bad, the render refused as before:
// not only an "aoi Bad" line.
func routineRefusedForBad(out string) bool {
	return regexp.MustCompile(`REFUSED\s+routine Line/Main\n\s+Bad is an import that did not carry every rung`).MatchString(out)
}

// (f) The upload has no Add-On Instruction of the left-out block's name:
// the block still reads REFUSED, as an item of its own, and the diff never
// exits 0 while it is left out (write would refuse the project).
func TestLogixDiffLeftOutBlockTheUploadLacksIsRefused(t *testing.T) {
	proj, up, _ := narrowProject(t)
	editFile(t, up, func(s string) string {
		i, j := strings.Index(s, "<AddOnInstructionDefinitions>"), strings.Index(s, "</AddOnInstructionDefinitions>")
		if i < 0 || j < i {
			t.Fatalf("no AOI block in the upload")
		}
		return s[:i] + s[j+len("</AddOnInstructionDefinitions>"):]
	})
	out, code := diffAll(t, proj, up)
	if code != 3 {
		t.Errorf("exit %d, want 3 (a block is left out of the render):\n%s", code, out)
	}
	if !regexp.MustCompile(`REFUSED\s+aoi Bad\n\s+Bad is an import that did not carry every rung[^\n]*\n\s+the upload holds no Add-On Instruction of this name`).MatchString(out) {
		t.Errorf("AOI Bad should be REFUSED with the import's reason and the upload's lack:\n%s", out)
	}
	if !strings.Contains(out, "SAME            routine Line/Main") {
		t.Errorf("the routine should still be judged SAME:\n%s", out)
	}
}

// (g) A block whose Logix name is a keyword: the import names it Exit_, the
// upload Exit. The block is matched as the import names it, so the upload's
// AOI reads REFUSED for the import's reason, not NOT-CARRIED.
func TestLogixDiffLeftOutBlockMatchesTheUploadAsImported(t *testing.T) {
	proj, up, lib := narrowProjectOf(t, "Exit", true)
	if b, _ := os.ReadFile(lib); !strings.Contains(string(b), "FUNCTION_BLOCK Exit_\n") {
		t.Fatalf("the import should name the block Exit_:\n%s", b)
	}
	out, code := diffAll(t, proj, up)
	if code != 3 || !regexp.MustCompile(`REFUSED\s+aoi Exit\n\s+Exit_? is an import that did not carry every rung`).MatchString(out) {
		t.Errorf("exit %d, want the upload's AOI Exit REFUSED for the import's reason:\n%s", code, out)
	}
	if strings.Contains(out, "aoi Exit_") || strings.Contains(out, "NOT-CARRIED     aoi") {
		t.Errorf("the block should be the upload's Exit, not an item of its own or NOT-CARRIED:\n%s", out)
	}
	if !strings.Contains(out, "SAME            routine Line/Main") {
		t.Errorf("the routine should be judged SAME:\n%s", out)
	}
}

// (h) The block's name differs from the upload's in case only (Logix and
// IEC names are not case-sensitive): it is still the upload's AOI.
func TestLogixDiffLeftOutBlockMatchesTheUploadInAnyCase(t *testing.T) {
	proj, up, lib := narrowProject(t)
	editFile(t, lib, func(s string) string { return strings.Replace(s, "FUNCTION_BLOCK Bad\n", "FUNCTION_BLOCK bAD\n", 1) })
	out, code := diffAll(t, proj, up)
	if code != 3 || !regexp.MustCompile(`REFUSED\s+aoi Bad\n\s+bAD is an import that did not carry every rung`).MatchString(out) {
		t.Errorf("exit %d, want the upload's AOI Bad REFUSED for the import's reason:\n%s", code, out)
	}
	if strings.Contains(out, "aoi bAD") || strings.Contains(out, "NOT-CARRIED     aoi") {
		t.Errorf("the block should be the upload's Bad, not an item of its own or NOT-CARRIED:\n%s", out)
	}
}

// (i) An incomplete library that declares more than one block, a TYPE or a
// VAR_GLOBAL is never left out, even when nothing names its block: the
// render is refused as before (the check errs toward refusing).
func TestLogixDiffKeepsAnIncompleteLibraryOfSeveralDeclarations(t *testing.T) {
	for name, extra := range map[string]string{
		"two blocks": "FUNCTION_BLOCK Other\nVAR x : BOOL; END_VAR\nx := TRUE;\nEND_FUNCTION_BLOCK\n",
		"a TYPE":     "TYPE Rec :\nSTRUCT\n  x : BOOL;\nEND_STRUCT;\nEND_TYPE\n",
		"VAR_GLOBAL": "VAR_GLOBAL\n  g : BOOL;\nEND_VAR\n",
	} {
		t.Run(name, func(t *testing.T) {
			proj, up, lib := narrowProject(t)
			editFile(t, lib, func(s string) string { return s + "\n" + extra })
			out, code := diffAll(t, proj, up)
			if code != 3 || !routineRefusedForBad(out) {
				t.Errorf("exit %d, want the routine REFUSED for the incomplete block:\n%s", code, out)
			}
		})
	}
}

// (i2) An incomplete library that declares only a TYPE stays in, though
// nothing names it: a data type is not an Add-On Instruction the writer
// leaves out when unused.
func TestLogixDiffKeepsAnIncompleteTypeLibrary(t *testing.T) {
	proj, up, lib := narrowProjectOf(t, "Bad", false)
	rec := "TYPE Rec :\nSTRUCT\n  x : BOOL;\nEND_STRUCT;\nEND_TYPE\n// not imported (COP: x): COP(a, b, 1);\n"
	if err := os.WriteFile(filepath.Join(filepath.Dir(lib), "Rec.st"), []byte(rec), 0o644); err != nil {
		t.Fatal(err)
	}
	out, code := diffAll(t, proj, up)
	if code != 3 || !regexp.MustCompile(`REFUSED\s+routine Line/Main\n[^\n]*is an import that did not carry every rung`).MatchString(out) {
		t.Errorf("exit %d, want the routine REFUSED for the incomplete TYPE library:\n%s", code, out)
	}
}

// (j) A complete library nothing names is never left out as incomplete: its
// block goes back as the controller has it, and is not REFUSED.
func TestLogixDiffKeepsACompleteUncalledLibrary(t *testing.T) {
	proj, up, _ := narrowProjectOf(t, "Bad", false)
	out, code := diffAll(t, proj, up)
	if code != 0 || !strings.Contains(out, "SAME            aoi Bad\n") || !strings.Contains(out, "SAME            routine Line/Main") {
		t.Errorf("exit %d, want AOI Bad and the routine SAME:\n%s", code, out)
	}
	// A project of an older import has no copy of it, and the writer leaves
	// out an unused block.
	editFile(t, filepath.Join(proj, "nautilus.yaml"), func(s string) string {
		return regexp.MustCompile(`(?m)^    definitions:\n(      .*\n)+`).ReplaceAllString(s, "")
	})
	out, code = diffAll(t, proj, up)
	if code != 3 || !regexp.MustCompile(`NOT-CARRIED\s+aoi Bad\n\s+the writer sends an Add-On Instruction only when the project's program uses it`).MatchString(out) {
		t.Errorf("exit %d, want AOI Bad NOT-CARRIED as the writer leaves out an unused block:\n%s", code, out)
	}
	if strings.Contains(out, "REFUSED         ") || !strings.Contains(out, "SAME            routine Line/Main") {
		t.Errorf("a complete library should refuse nothing:\n%s", out)
	}
}

// (f2) Two left-out blocks the upload lacks are each listed REFUSED: one
// does not hide the other.
func TestLogixDiffTwoLeftOutBlocksTheUploadLacksAreBothRefused(t *testing.T) {
	proj, up, lib := narrowProject(t)
	b, err := os.ReadFile(lib)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(lib), "Worse"+filepath.Ext(lib)), []byte(strings.ReplaceAll(string(b), "Bad", "Worse")), 0o644); err != nil {
		t.Fatal(err)
	}
	editFile(t, up, func(s string) string {
		i, j := strings.Index(s, "<AddOnInstructionDefinitions>"), strings.Index(s, "</AddOnInstructionDefinitions>")
		if i < 0 || j < i {
			t.Fatalf("no AOI block in the upload")
		}
		return s[:i] + s[j+len("</AddOnInstructionDefinitions>"):]
	})
	out, code := diffAll(t, proj, up)
	for _, n := range []string{"Bad", "Worse"} {
		if !regexp.MustCompile(`REFUSED\s+aoi ` + n + `\n\s+` + n + ` is an import that did not carry every rung`).MatchString(out) {
			t.Errorf("AOI %s should be listed REFUSED with the import's reason:\n%s", n, out)
		}
	}
	if code != 3 || !strings.Contains(out, "SAME            routine Line/Main") {
		t.Errorf("exit %d, want 3 and the routine judged SAME:\n%s", code, out)
	}
}
