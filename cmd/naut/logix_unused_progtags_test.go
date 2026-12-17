package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// #1877: a program's tags no rung names are imported all the same, as the
// program's VARs (type, value, description), so a write-back gives the
// program every tag it had and the diff reads SAME. One the import cannot
// declare (a program-scoped alias) is noted by name, never dropped
// without a word.

const unusedLadder = `PROGRAM Line
VAR
  Run   : BOOL;
  Spare : BOOL := TRUE;
  Count : DINT := 5;
  Gain  : REAL := 1.5;
  Tm    : TON;
END_VAR
LD
  RUNG r1
    Run ( Run )
END_LD
END_PROGRAM
`

func unusedUpload(t *testing.T) string {
	t.Helper()
	src := t.TempDir()
	p := filepath.Join(src, "Line.ld")
	if err := os.WriteFile(p, []byte(unusedLadder), 0o644); err != nil {
		t.Fatal(err)
	}
	up := filepath.Join(src, "up.L5X")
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
	return up
}

func TestLogixImportKeepsProgramTagsNoRungNames(t *testing.T) {
	up := unusedUpload(t)
	editFile(t, up, func(s string) string {
		old := `<Tag Name="Spare" TagType="Base" DataType="BOOL" Radix="Decimal" Constant="false" ExternalAccess="Read/Write">`
		if !strings.Contains(s, old) {
			t.Fatalf("the upload lacks Spare:\n%s", s)
		}
		return strings.Replace(s, old, old+"\n<Description>\n<![CDATA[a spare bit]]>\n</Description>", 1)
	})
	proj := importOf(t, up)
	ld, _ := os.ReadFile(filepath.Join(proj, "Line.ld"))
	for _, want := range []string{"Spare : BOOL := TRUE; (* a spare bit *)", "Count : DINT := 5;", "Gain  : REAL := 1.5;", "Tm    : TON;"} {
		if !strings.Contains(string(ld), want) {
			t.Errorf("the import lacks %q:\n%s", want, ld)
		}
	}
	out, code := diffAll(t, proj, up)
	for _, tag := range []string{"Line.Spare", "Line.Count", "Line.Gain", "Line.Tm"} {
		if regexp.MustCompile(`(CHANGED|REFUSED|NOT-CARRIED)\s+tag ` + regexp.QuoteMeta(tag) + `\n`).MatchString(out) {
			t.Errorf("tag %s should be carried:\n%s", tag, out)
		}
	}
	if code != 0 {
		t.Errorf("diff exit %d, want 0:\n%s", code, out)
	}
}

// A program-scoped alias no rung names cannot be declared (nautilus binds
// an alias on a controller tag): it is noted by name.
func TestLogixImportNotesAProgramAliasNoRungNames(t *testing.T) {
	up := unusedUpload(t)
	editFile(t, up, func(s string) string {
		old := `<Tag Name="Spare" `
		if !strings.Contains(s, old) {
			t.Fatalf("the upload lacks Spare")
		}
		return strings.Replace(s, old, `<Tag Name="Mirror" TagType="Alias" AliasFor="Run" ExternalAccess="Read/Write"/>`+"\n"+old, 1)
	})
	proj := filepath.Join(t.TempDir(), "proj")
	out := captureStdout(t, func() int { return runLogixImport([]string{"--project", proj, up}) })
	if !strings.Contains(out, "Mirror: no rung names it, and it is not carried: Mirror is a program-scoped alias tag (of Run)") {
		t.Errorf("the import should note Mirror by name:\n%s", out)
	}
	ld, _ := os.ReadFile(filepath.Join(proj, "Line.ld"))
	if strings.Contains(string(ld), "Mirror") {
		t.Errorf("Mirror should not be declared:\n%s", ld)
	}
}

// The same in an ST program.
func TestLogixImportKeepsProgramTagsNoStatementNames(t *testing.T) {
	src := t.TempDir()
	p := filepath.Join(src, "Line.st")
	if err := os.WriteFile(p, []byte("PROGRAM Line\nVAR\n  Run : BOOL;\n  Spare : DINT := 3;\nEND_VAR\nRun := NOT Run;\nEND_PROGRAM\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	up := filepath.Join(src, "up.L5X")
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
	if b, _ := os.ReadFile(up); !strings.Contains(string(b), `<Tag Name="Spare"`) {
		t.Fatalf("the upload lacks Spare:\n%s", b)
	}
	proj := importOf(t, up)
	st, _ := os.ReadFile(filepath.Join(proj, "Line.st"))
	if !regexp.MustCompile(`Spare\s*: DINT := 3;`).Match(st) {
		t.Errorf("the import lacks Spare:\n%s", st)
	}
	if out, code := diffAll(t, proj, up); code != 0 {
		t.Errorf("diff exit %d, want 0:\n%s", code, out)
	}
}

// One whose type nautilus has no declaration for is noted by name too.
func TestLogixImportNotesATypeItCannotDeclare(t *testing.T) {
	up := unusedUpload(t)
	editFile(t, up, func(s string) string {
		old := `<Tag Name="Spare" `
		return strings.Replace(s, old, `<Tag Name="Big" TagType="Base" DataType="AB:1756_IF8:I:0" Constant="false" ExternalAccess="Read/Write"/>`+"\n"+old, 1)
	})
	proj := filepath.Join(t.TempDir(), "proj")
	out := captureStdout(t, func() int { return runLogixImport([]string{"--project", proj, up}) })
	if !strings.Contains(out, "Big (AB:1756_IF8:I:0): no rung names it, and nautilus has no declaration for its type, so it is not carried") {
		t.Errorf("the import should note Big by name:\n%s", out)
	}
}

// In a project that records its programs (target.logix.programs, one
// program split into several files), a one-file program's unused tags go
// to the tag file as the program's own, as every recorded program's do:
// they are carried once, not also as the file's VARs.
func TestLogixImportRecordedProgramsCarryUnusedTagsOnce(t *testing.T) {
	src := t.TempDir()
	p := filepath.Join(src, "Line.ld")
	if err := os.WriteFile(p, []byte(strings.Replace(unusedLadder, "PROGRAM Line", "PROGRAM Aux", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	auxUp := filepath.Join(src, "aux.L5X")
	var c int
	e, _ := captureStderr(t, func() int {
		captureStdout(t, func() int {
			c = runLogixWrite([]string{p, "-o", auxUp, "--controller", "Mini", "--program", "Aux", "--routine", "Main"})
			return c
		})
		return c
	})
	if c != 0 {
		t.Fatalf("write: %d %s", c, e)
	}
	aux, _ := os.ReadFile(auxUp)
	a := strings.Index(string(aux), `<Program Name="Aux"`)
	b := strings.Index(string(aux), "</Programs>")
	if a < 0 || b < a {
		t.Fatalf("no program Aux:\n%s", aux)
	}
	up := splitUpload(t)
	editFile(t, up, func(s string) string {
		s = strings.Replace(s, "</Programs>", string(aux[a:b])+"</Programs>", 1)
		return regexp.MustCompile(`(<ScheduledProgram Name="Line"/>)`).ReplaceAllString(s, "$1\n<ScheduledProgram Name=\"Aux\"/>")
	})
	proj := importOf(t, up)
	m, _ := os.ReadFile(filepath.Join(proj, "nautilus.yaml"))
	if !strings.Contains(string(m), "programs:") {
		t.Fatalf("the project should record its programs:\n%s", m)
	}
	var ld []byte
	filepath.WalkDir(proj, func(path string, d os.DirEntry, err error) error {
		if err == nil && strings.HasPrefix(d.Name(), "Aux") && strings.HasSuffix(path, ".ld") {
			ld, _ = os.ReadFile(path)
		}
		return nil
	})
	tags, _ := os.ReadFile(filepath.Join(proj, "tags", "logix.yaml"))
	if regexp.MustCompile(`\bSpare\b`).Match(ld) {
		t.Errorf("Aux's file should not declare Spare (the tag file does):\n%s", ld)
	}
	if n := strings.Count(string(tags), "name: Aux_Spare"); n != 1 {
		t.Errorf("the tag file should carry Aux_Spare once, has it %d times:\n%s", n, tags)
	}
}

// Review of #1880: a tag only a refused rung names is still declared (the
// rung is refused, not its tags); a one-shot's storage bit, which the
// rung's header names (@logix ONS), is declared once; and a tag whose
// nautilus name another tag's spelling took (Exit is Exit_, beside a tag
// Exit_) is noted by name.
func TestLogixImportUnusedTagsBesideRefusedAndFoldedRungs(t *testing.T) {
	up := unusedUpload(t)
	editFile(t, up, func(s string) string {
		if !strings.Contains(s, "</RLLContent>") || !strings.Contains(s, `<Tag Name="Spare" `) {
			t.Fatalf("the upload lacks its rungs or Spare:\n%s", s)
		}
		s = strings.Replace(s, "</RLLContent>", `<Rung Number="1" Type="N"><Text><![CDATA[XIC(Spare)BOGUS(Count,Gain);]]></Text></Rung>
<Rung Number="2" Type="N"><Text><![CDATA[XIC(Run)ONS(Os)OTE(Run);]]></Text></Rung>
</RLLContent>`, 1)
		var tags string
		for _, n := range []string{"Os", "Exit", "Exit_"} {
			tags += `<Tag Name="` + n + `" TagType="Base" DataType="BOOL" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/>` + "\n"
		}
		return strings.Replace(s, `<Tag Name="Spare" `, tags+`<Tag Name="Spare" `, 1)
	})
	proj := filepath.Join(t.TempDir(), "proj")
	out := captureStdout(t, func() int { return runLogixImport([]string{"--project", proj, up}) })
	ld, _ := os.ReadFile(filepath.Join(proj, "Line.ld"))
	if !strings.Contains(out, "BOGUS") {
		t.Fatalf("the BOGUS rung should be refused:\n%s", out)
	}
	for _, want := range []string{"Spare : BOOL := TRUE;", "Count : DINT := 5;", "Gain  : REAL := 1.5;"} {
		if !strings.Contains(string(ld), want) {
			t.Errorf("a tag only the refused rung names should be declared, %q missing:\n%s", want, ld)
		}
	}
	if len(regexp.MustCompile(`(?m)^\s*Os\s*:`).FindAll(ld, -1)) != 1 || !strings.Contains(string(ld), "@logix ONS Run=Os *)") {
		t.Errorf("the one-shot's storage bit should be declared once and named in its rung's header:\n%s", ld)
	}
	if n := strings.Count(out, "no rung names it, and it is not carried: its nautilus name Exit_ is "); n != 1 {
		t.Errorf("one of Exit and Exit_ should be noted by name, %d notes:\n%s\n%s", n, out, ld)
	}
}

// A program of another shape (here more than one routine, in no task, so
// nothing records its tags) does not declare an unused tag yet: it notes
// it by name. A tag only the ST routine names is not noted (#1880).
func TestLogixImportNotesUnusedTagsItDoesNotDeclareYet(t *testing.T) {
	up := splitUpload(t)
	editFile(t, up, func(s string) string {
		for _, need := range []string{`<ScheduledProgram Name="Line"/>`, `<![CDATA[Count := Shared;]]>`, `<Tag Name="Spare" `} {
			if !strings.Contains(s, need) {
				t.Fatalf("the upload lacks %s", need)
			}
		}
		s = strings.Replace(s, `<ScheduledProgram Name="Line"/>`, "", 1)
		s = strings.Replace(s, `<![CDATA[Count := Shared;]]>
</Line>`, `<![CDATA[Count := Shared;]]>
</Line>
<Line Number="5">
<![CDATA[Spare := NOT Spare;]]>
</Line>`, 1)
		return strings.Replace(s, `<Tag Name="Spare" `, `<Tag Name="Idle" TagType="Base" DataType="BOOL" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/>`+"\n"+`<Tag Name="Spare" `, 1)
	})
	proj := filepath.Join(t.TempDir(), "proj")
	out := captureStdout(t, func() int { return runLogixImport([]string{"--project", proj, up}) })
	tags, _ := os.ReadFile(filepath.Join(proj, "tags", "logix.yaml"))
	if strings.Contains(string(tags), "Idle") {
		t.Fatalf("Idle is carried in the tag file; the note would be wrong:\n%s", tags)
	}
	if !strings.Contains(out, "Idle: no routine names it, and it is not carried") {
		t.Errorf("Idle should be noted by name:\n%s", out)
	}
	for _, tag := range []string{"Spare", "Shared", "T1"} {
		if strings.Contains(out, tag+": no routine names it") {
			t.Errorf("%s is named by a routine; it should not be noted:\n%s", tag, out)
		}
	}
}

// In an ST program the note says what names a tag there: a statement.
func TestLogixImportNotesSayStatementInST(t *testing.T) {
	src := t.TempDir()
	p := filepath.Join(src, "Line.st")
	if err := os.WriteFile(p, []byte("PROGRAM Line\nVAR\n  Run : BOOL;\n  Spare : DINT := 3;\nEND_VAR\nRun := NOT Run;\nEND_PROGRAM\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	up := filepath.Join(src, "up.L5X")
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
		old := `<Tag Name="Spare" `
		return strings.Replace(s, old, `<Tag Name="Big" TagType="Base" DataType="AB:1756_IF8:I:0" Constant="false" ExternalAccess="Read/Write"/>`+"\n"+old, 1)
	})
	proj := filepath.Join(t.TempDir(), "proj")
	out := captureStdout(t, func() int { return runLogixImport([]string{"--project", proj, up}) })
	if !strings.Contains(out, "Big (AB:1756_IF8:I:0): no statement names it") {
		t.Errorf("the import should note Big, naming a statement:\n%s", out)
	}
}
