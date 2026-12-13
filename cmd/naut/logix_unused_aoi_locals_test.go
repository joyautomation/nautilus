package main

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// An Add-On Instruction's local tags no rung or statement names are
// imported all the same, as the FUNCTION_BLOCK's VARs, so a write-back
// gives the instruction every local it had and the diff reads SAME (#1877,
// extended to Add-On Instructions).

func aoiLocalsUpload(t *testing.T, file, src string) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, file)
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	up := filepath.Join(dir, "up.L5X")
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
	if b, _ := os.ReadFile(up); !regexp.MustCompile(`<LocalTag Name="Spare" DataType="BOOL"`).Match(b) {
		t.Fatalf("the upload lacks the local tag Spare:\n%s", b)
	}
	return up
}

func TestLogixImportKeepsAOILocalsNoRungNames(t *testing.T) {
	up := aoiLocalsUpload(t, "Line.ld", `FUNCTION_BLOCK Pump
VAR_INPUT Start : BOOL; END_VAR
VAR_OUTPUT Run : BOOL; END_VAR
VAR Spare : BOOL := TRUE; Hold : BOOL; END_VAR
LD
  RUNG r1 [ Start | Run ] ( Run )
END_LD
END_FUNCTION_BLOCK

PROGRAM Line
VAR p1 : Pump; Go : BOOL; Out : BOOL; END_VAR
LD
  RUNG r1 Go p1:Pump() ( Out )
END_LD
END_PROGRAM
`)
	proj := importOf(t, up)
	lib, _ := os.ReadFile(filepath.Join(proj, "lib", "Pump.ld"))
	if !regexp.MustCompile(`Spare\s*: BOOL := TRUE;`).Match(lib) || !regexp.MustCompile(`Hold\s*: BOOL;`).Match(lib) {
		t.Errorf("the import lacks the unused locals:\n%s", lib)
	}
	aoiLocalsDiffSame(t, proj, up)
}

func aoiLocalsDiffSame(t *testing.T, proj, up string) {
	t.Helper()
	out, code := diffAll(t, proj, up)
	for _, tag := range []string{"AOI:Pump.Spare", "AOI:Pump.Hold"} {
		if !regexp.MustCompile(`SAME\s+tag ` + regexp.QuoteMeta(tag) + `\n`).MatchString(out) {
			t.Errorf("tag %s should be SAME:\n%s", tag, out)
		}
	}
	if code != 0 {
		t.Errorf("diff exit %d, want 0:\n%s", code, out)
	}
}

// An ST Add-On Instruction's unused locals are kept the same way. The
// instruction is called from a ladder rung: the writer's ST program is
// swapped for one, since an ST call of an Add-On Instruction is imported in
// Logix's own spelling, which the writer does not take back.
func TestLogixImportKeepsSTAOILocalsNoStatementNames(t *testing.T) {
	up := aoiLocalsUpload(t, "Line.st", `PROGRAM Line
FUNCTION_BLOCK Pump
VAR_INPUT Start : BOOL; END_VAR
VAR_OUTPUT Run : BOOL; END_VAR
VAR Spare : BOOL := TRUE; Hold : BOOL; END_VAR
Run := Start OR Run;
END_FUNCTION_BLOCK
VAR p1 : Pump; Go : BOOL; Out : BOOL; END_VAR
p1(Start := Go);
Out := p1.Run;
END_PROGRAM
`)
	raw, err := os.ReadFile(up)
	if err != nil {
		t.Fatal(err)
	}
	st := regexp.MustCompile(`(?s)<Routine Name="Main" Type="ST">.*?</Routine>`)
	if !st.Match(raw) {
		t.Fatalf("no ST routine Main in the upload:\n%s", raw)
	}
	raw = st.ReplaceAll(raw, []byte("<Routine Name=\"Main\" Type=\"RLL\">\n<RLLContent>\n<Rung Number=\"0\" Type=\"N\">\n<Text>\n<![CDATA[Pump(p1,Go);]]>\n</Text>\n</Rung>\n</RLLContent>\n</Routine>"))
	if err := os.WriteFile(up, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	proj := importOf(t, up)
	lib, _ := os.ReadFile(filepath.Join(proj, "lib", "Pump.st"))
	if !regexp.MustCompile(`Spare\s*: BOOL := TRUE;`).Match(lib) || !regexp.MustCompile(`Hold\s*: BOOL;`).Match(lib) {
		t.Errorf("the import lacks the unused locals:\n%s", lib)
	}
	aoiLocalsDiffSame(t, proj, up)
}
