package main

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/deploy"
)

// Writing a recorded project onto the controller's own export
// (naut logix write --project DIR --onto UPLOAD.L5X), on the fixture of
// logixdiff_split_test.go: program Line with ladder, ST and FBD routines and
// a generated main routine.

// ontoRun writes the project onto the upload; doc is nil when nothing was
// written.
func ontoRun(t *testing.T, proj, up string, more ...string) (doc []byte, stderr string, code int) {
	t.Helper()
	out := filepath.Join(t.TempDir(), "out.L5X")
	before, _ := deploy.ReadBase(proj)
	rawBefore, _ := os.ReadFile(filepath.Join(proj, deploy.BaseName))
	stderr, _ = captureStderr(t, func() int {
		captureStdout(t, func() int {
			code = runLogixWrite(append([]string{"--project", proj, "--onto", up, "-o", out}, more...))
			return code
		})
		return code
	})
	// A write adds what it sent to the base, and takes what an earlier one
	// sent as the controller's: nothing else is a write's to say.
	after, _ := deploy.ReadBase(proj)
	if before != nil && after != nil {
		for k, r := range before.Routines {
			if now := after.Routines[k]; r.Sent != nil && now.Controller == r.Sent.Controller && now.Project == r.Sent.Project {
				before.Routines[k] = deploy.BaseRoutine{Controller: now.Controller, Project: now.Project}
				if before.Had != nil && !slices.Contains(before.Had.Routines, k) {
					before.Had.Routines = append(before.Had.Routines, k)
				}
			}
		}
		for k, v := range before.SentSettings {
			if after.Settings[k] == v {
				before.Settings[k] = v
			}
		}
		for _, n := range before.SentTags {
			if after.Had != nil && slices.Contains(after.Had.Tags, n) {
				before.Had.Tags = append(before.Had.Tags, n)
			}
		}
		for _, b := range []*deploy.Base{before, after} {
			if b.Had != nil {
				slices.Sort(b.Had.Tags)
				slices.Sort(b.Had.Routines)
			}
		}
	}
	if a, b := withoutSent(before), withoutSent(after); !reflect.DeepEqual(a, b) {
		t.Errorf("a write changed more of %s than what it sent:\n%+v\n%+v", deploy.BaseName, a, b)
	}
	if raw, _ := os.ReadFile(filepath.Join(proj, deploy.BaseName)); code != 0 && !bytes.Equal(raw, rawBefore) {
		t.Errorf("a run that wrote nothing changed %s", deploy.BaseName)
	}
	doc, err := os.ReadFile(out)
	if err != nil {
		doc = nil
	}
	if (code == 0) != (doc != nil) {
		t.Errorf("exit %d, and a file written: %v\n%s", code, doc != nil, stderr)
	}
	return doc, stderr, code
}

// withoutSent is a base without what writes recorded in it.
func withoutSent(b *deploy.Base) *deploy.Base {
	out := deploy.NewBase()
	if b == nil {
		return out
	}
	for k, r := range b.Routines {
		if r.Sent = nil; r != (deploy.BaseRoutine{}) {
			out.Routines[k] = r
		}
	}
	out.Settings, out.Had, out.Differing = b.Settings, b.Had, b.Differing // not SentSettings and SentTags
	return out
}

// editUpload is a copy of the upload with one change, as made in Studio.
func editUpload(t *testing.T, up, from, to string) string {
	t.Helper()
	raw, err := os.ReadFile(up)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(raw), from) != 1 {
		t.Fatalf("the upload holds %q %d times, want once", from, strings.Count(string(raw), from))
	}
	p := filepath.Join(t.TempDir(), "up2.L5X")
	if err := os.WriteFile(p, []byte(strings.Replace(string(raw), from, to, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func editProject(t *testing.T, proj, file, from, to string) {
	t.Helper()
	editFile(t, filepath.Join(proj, file), func(s string) string {
		if strings.Count(s, from) != 1 {
			t.Fatalf("%s holds %q %d times, want once:\n%s", file, from, strings.Count(s, from), s)
		}
		return strings.Replace(s, from, to, 1)
	})
}

// routineEl cuts a program routine's element out of a document: the rest,
// and the element.
func routineEl(t *testing.T, doc []byte, name string) (rest, el string) {
	t.Helper()
	re := regexp.MustCompile(`(?s)<Routine Name="` + name + `".*?</Routine>`)
	loc := re.FindIndex(doc)
	if loc == nil {
		t.Fatalf("no routine %s", name)
	}
	return string(doc[:loc[0]]) + string(doc[loc[1]:]), string(doc[loc[0]:loc[1]])
}

func wantAll(t *testing.T, got string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("want %q in:\n%s", w, got)
		}
	}
}

const (
	projCalc = "Shared > 1000" // in Line_Calc.st
	upCalc   = "Shared &gt; 1000"
)

// upCalcText is how the upload spells the ST condition.
func upCalcText(t *testing.T, up string) string {
	raw, _ := os.ReadFile(up)
	if strings.Contains(string(raw), upCalc) {
		return upCalc
	}
	return projCalc
}

// controllerEdit changes the ST routine in the controller.
func controllerEdit(t *testing.T, up, to string) string {
	c := upCalcText(t, up)
	return editUpload(t, up, c, strings.Replace(c, "1000", to, 1))
}

func TestLogixWriteOntoUnchangedIsTheUpload(t *testing.T) {
	up := splitUpload(t)
	proj := importOf(t, up)
	raw, _ := os.ReadFile(up)
	doc, stderr, code := ontoRun(t, proj, up)
	if code != 0 || !bytes.Equal(doc, raw) {
		t.Errorf("exit %d; the result should be the upload byte for byte:\n%s", code, stderr)
	}
	wantAll(t, stderr, "nothing to send")
	base, err := os.ReadFile(filepath.Join(proj, deploy.BaseName))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"format": "1.1.st2"`, `"Line/Ladder": { "controller": "`, `"Line/Calc": {`, `"Line/Logic": {`, `"Line/Manual": {`, `"Line/MainRoutine": {`, `"Line.T1.PRE": "5000"`} {
		if !strings.Contains(string(base), want) {
			t.Errorf("the base lacks %s:\n%s", want, base)
		}
	}
	if n := strings.Count(string(base), `"project": "`); n != 5 {
		t.Errorf("%d routines have the project's fingerprint, want 5:\n%s", n, base)
	}
}

// The plant runs: the upload's tag values are not the import's. They are
// nobody's edit, and the write keeps them.
func TestLogixWriteOntoKeepsTheRunningValues(t *testing.T) {
	up := splitUpload(t)
	proj := importOf(t, up)
	raw, _ := os.ReadFile(up)
	s := string(raw)
	for _, c := range [][2]string{{`[0,5000,0]`, `[0,5000,1234]`}, {`<DataValueMember Name="ACC" DataType="DINT" Radix="Decimal" Value="0"/>`, `<DataValueMember Name="ACC" DataType="DINT" Radix="Decimal" Value="1234"/>`}, {`<![CDATA[255]]>`, `<![CDATA[77]]>`}} {
		if strings.Count(s, c[0]) != 1 {
			t.Fatalf("the upload holds %s %d times:\n%s", c[0], strings.Count(s, c[0]), s)
		}
		s = strings.Replace(s, c[0], c[1], 1)
	}
	s = strings.Replace(s, `Value="16#0000_00ff"`, `Value="16#0000_004d"`, 1)
	live := filepath.Join(t.TempDir(), "live.L5X")
	if err := os.WriteFile(live, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
	if doc, stderr, code := ontoRun(t, proj, live); code != 0 || string(doc) != s {
		t.Errorf("exit %d, want the running upload as it is:\n%s", code, stderr)
	}
	// A preset the source changes goes; the timer's running value stays.
	editProject(t, proj, "Line_Ladder.ld", "PT := T#5S", "PT := T#7S")
	doc, stderr, code := ontoRun(t, proj, live)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, stderr)
	}
	wantAll(t, stderr, "settings to change:", "Line.T1.PRE", "5000 → 7000")
	want := strings.Replace(s, `[0,5000,1234]`, `[0,7000,1234]`, 1)
	want = strings.Replace(want, `<DataValueMember Name="PRE" DataType="DINT" Radix="Decimal" Value="5000"/>`, `<DataValueMember Name="PRE" DataType="DINT" Radix="Decimal" Value="7000"/>`, 1)
	if string(doc) != want {
		t.Errorf("only the preset should change:\n%s", doc)
	}
}

// A changed routine of each kind goes, and only it: every other byte is the
// controller's, and the result reads as the project.
func TestLogixWriteOntoSendsWhatTheProjectChanged(t *testing.T) {
	up := splitUpload(t)
	raw, _ := os.ReadFile(up)
	for name, c := range map[string]struct{ file, from, to, routine, has string }{
		"ladder":     {"Line_Ladder.ld", "GT(", "GE(", "Ladder", "GE"},
		"ST":         {"Line_Calc.st", "1000", "2000", "Calc", "2000"},
		"FBD":        {"Line_Logic.fbd", "", "", "Logic", `Operand="Lamp"`},
		"dispatcher": {"nautilus.yaml", "", "", "MainRoutine", `SheetSize="Letter - 8.5 x 11 in"`}, // the record's, not the controller's
	} {
		t.Run(name, func(t *testing.T) {
			proj := importOf(t, up)
			switch name {
			case "dispatcher":
				a := "  - program: Line_Ladder.ld\n    scan: 10ms # continuous task MainTask in the export\n"
				b := "  - program: Line_Calc.st\n    scan: 10ms # continuous task MainTask in the export\n"
				editProject(t, proj, c.file, a+b, b+a)
				editProject(t, proj, c.file, `sheet-size: "Tabloid - 11 x 17 in"`, `sheet-size: "Letter - 8.5 x 11 in"`)
			case "FBD":
				editFile(t, filepath.Join(proj, c.file), func(s string) string { return strings.ReplaceAll(s, "Flag", "Lamp") })
			default:
				editProject(t, proj, c.file, c.from, c.to)
			}
			doc, stderr, code := ontoRun(t, proj, up)
			if code != 0 {
				t.Fatalf("exit %d:\n%s", code, stderr)
			}
			wantAll(t, stderr, "routines to replace:\n  Line/"+c.routine+"\n")
			rest, el := routineEl(t, doc, c.routine)
			was, old := routineEl(t, raw, c.routine)
			if rest != was {
				t.Errorf("something besides routine %s changed:\n%s", c.routine, doc)
			}
			if el == old || !strings.Contains(el, c.has) || strings.Contains(el, "Use=") {
				t.Errorf("routine %s is not the project's:\n%s", c.routine, el)
			}
			p := filepath.Join(t.TempDir(), "sent.L5X")
			if err := os.WriteFile(p, doc, 0o644); err != nil {
				t.Fatal(err)
			}
			if out, code := diffAll(t, proj, p); code != 0 {
				t.Errorf("the result does not read as the project (exit %d):\n%s", code, out)
			}
		})
	}
}

// An FBD routine's source does not say its sheet size or which pins Studio
// shows: the controller's stay, and a pin the project wires is shown too.
func TestLogixWriteOntoKeepsTheDrawing(t *testing.T) {
	up := splitUpload(t)
	up = editUpload(t, up, `<FBDContent SheetSize="Letter - 8.5 x 11 in" SheetOrientation="Landscape">
<Sheet Number="1">
<IRef ID="0" X="100" Y="100" Operand="Run" HideDesc="false"/>
<ORef ID="1" X="300" Y="100" Operand="Flag" HideDesc="false"/>
<Wire FromID="0" ToID="1"/>`, `<FBDContent SheetSize="Legal - 8.5 x 14 in" SheetOrientation="Portrait">
<Sheet Number="1">
<IRef ID="0" X="100" Y="100" Operand="Count" HideDesc="false"/>
<IRef ID="1" X="100" Y="200" Operand="Count" HideDesc="false"/>
<ORef ID="2" X="500" Y="100" Operand="Count" HideDesc="false"/>
<Block Type="ADD" ID="3" X="300" Y="100" Operand="ADD_01" VisiblePins="EnableIn SourceA Dest" HideDesc="false"/>
<Wire FromID="0" ToID="3" ToParam="SourceA"/>
<Wire FromID="1" ToID="3" ToParam="SourceB"/>
<Wire FromID="3" FromParam="Dest" ToID="2"/>`)
	up = editUpload(t, up, `<Tag Name="Spare"`, `<Tag Name="ADD_01" TagType="Base" DataType="FBD_MATH" Constant="false" ExternalAccess="Read/Write">
</Tag>
<Tag Name="Spare"`)
	proj := importOf(t, up)
	src, _ := os.ReadFile(filepath.Join(proj, "Line_Logic.fbd"))
	if strings.Count(string(src), "ADD(DINT_TO_REAL(Count), DINT_TO_REAL(Count))") != 1 {
		t.Fatalf("the import:\n%s", src)
	}
	editProject(t, proj, "Line_Logic.fbd", "ADD(DINT_TO_REAL(Count), DINT_TO_REAL(Count))", "ADD(DINT_TO_REAL(Count), DINT_TO_REAL(Line_Shared))")
	editProject(t, proj, "Line_Logic.fbd", "END_VAR", "  Line_Shared : DINT;\nEND_VAR")
	doc, stderr, code := ontoRun(t, proj, up)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, stderr)
	}
	_, el := routineEl(t, doc, "Logic")
	wantAll(t, el, `<FBDContent SheetSize="Legal - 8.5 x 14 in" SheetOrientation="Portrait">`, `VisiblePins="EnableIn SourceA Dest SourceB"`, `Operand="Shared"`)
}

// New tags, at both scopes, and a new routine nothing calls.
func TestLogixWriteOntoAddsTagsAndRoutines(t *testing.T) {
	up := splitUpload(t)
	proj := importOf(t, up)
	editProject(t, proj, "Line_Ladder.ld", "T1 : TON;\n", "T1 : TON;\n  Extra : DINT := 4;\n")
	editProject(t, proj, "Line_Ladder.ld", "GT(", "GE(")
	editFile(t, filepath.Join(proj, "Line_Ladder.ld"), func(s string) string {
		return strings.Replace(s, "END_LD", "  RUNG r9\n    Run EQ(Extra, 4) ( Lamp )\nEND_LD", 1)
	})
	if err := os.WriteFile(filepath.Join(proj, "Line_Spot.st"), []byte("PROGRAM Line_Spot\nVAR_EXTERNAL Count : DINT; END_VAR\nCount := 0;\nEND_PROGRAM\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	editProject(t, proj, "nautilus.yaml", `- { name: Manual, file: "Line_Manual.ld", unscheduled: true }`, `- { name: Manual, file: "Line_Manual.ld", unscheduled: true }
          - { name: Spot, file: "Line_Spot.st", unscheduled: true }`)
	doc, stderr, code := ontoRun(t, proj, up)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, stderr)
	}
	wantAll(t, stderr, "routines to replace:\n  Line/Ladder\n", "routines to add:\n  Line/Spot\n", "tags to add:\n  Line.Extra\n      DINT")
	raw, _ := os.ReadFile(up)
	rest, _ := routineEl(t, doc, "Ladder")
	rest, _ = routineEl(t, []byte(rest), "Spot")
	tag := regexp.MustCompile(`(?s)<Tag Name="Extra".*?</Tag>\n`)
	if n := len(tag.FindAllString(rest, -1)); n != 1 {
		t.Fatalf("%d tags Extra in the result:\n%s", n, doc)
	}
	was, _ := routineEl(t, raw, "Ladder")
	if got := strings.Replace(tag.ReplaceAllString(rest, ""), "</Routine>\n\n</Routines>", "</Routine>\n</Routines>", 1); strings.Join(strings.Fields(got), " ") != strings.Join(strings.Fields(was), " ") {
		t.Errorf("something besides the plan changed:\n%s", doc)
	}
	p := filepath.Join(t.TempDir(), "sent.L5X")
	_ = os.WriteFile(p, doc, 0o644)
	if out, code := diffAll(t, proj, p); code != 0 {
		t.Errorf("the result does not read as the project (exit %d):\n%s", code, out)
	}
}

// The base's table: who changed the routine decides.
func TestLogixWriteOntoBaseTable(t *testing.T) {
	up := splitUpload(t)
	theirs := controllerEdit(t, up, "3000")
	noBase := func(t *testing.T, proj string) {
		if err := os.Remove(filepath.Join(proj, deploy.BaseName)); err != nil {
			t.Fatal(err)
		}
	}
	ours := func(t *testing.T, proj string) { editProject(t, proj, "Line_Calc.st", "1000", "2000") }
	for _, c := range []struct {
		name   string
		setup  []func(t *testing.T, proj string)
		upload string
		more   []string
		code   int
		sent   string // the number the result's ST routine compares with
		says   []string
	}{
		{name: "project changed", setup: []func(*testing.T, string){ours}, upload: up, sent: "2000", says: []string{"routines to replace:\n  Line/Calc\n"}},
		{name: "controller changed", upload: theirs, sent: "3000", says: []string{"NOT sent", "routine Line/Calc", "changed on the controller since the import: import it again"}},
		{name: "controller changed, named", upload: theirs, more: []string{"--overwrite", "Line/Calc"}, code: 1, says: []string{"refused: overwrite Line/Calc: it changed on the controller"}},
		{name: "both changed", setup: []func(*testing.T, string){ours}, upload: theirs, code: 1, says: []string{"refused: routine Line/Calc was changed in the project and on the controller", "naut logix base --accept Line/Calc"}},
		{name: "both changed, named", setup: []func(*testing.T, string){ours}, upload: theirs, more: []string{"--overwrite", "Line/Calc"}, code: 1, says: []string{"refused: overwrite Line/Calc"}},
		{name: "same on both", setup: []func(*testing.T, string){func(t *testing.T, proj string) { editProject(t, proj, "Line_Calc.st", "1000", "3000") }}, upload: theirs, sent: "3000", says: []string{"nothing to send"}},
		{name: "no base", setup: []func(*testing.T, string){ours, noBase}, upload: up, code: 1, says: []string{"refused: routine Line/Calc differs, and this project has no record", "--overwrite Line/Calc"}},
		{name: "no base, named", setup: []func(*testing.T, string){ours, noBase}, upload: up, more: []string{"--overwrite", "line/calc"}, sent: "2000"},
		{name: "no base, another named", setup: []func(*testing.T, string){ours, noBase}, upload: up, more: []string{"--overwrite", "Line/Ladder"}, code: 1, says: []string{"refused: routine Line/Calc differs"}},
		{name: "no base, nothing differs", setup: []func(*testing.T, string){noBase}, upload: up, sent: "1000", says: []string{"nothing to send"}},
		{name: "a name the project lacks", upload: up, more: []string{"--overwrite", "Line/Calk"}, code: 1, says: []string{"refused: overwrite Line/Calk: the project has no routine"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			proj := importOf(t, up)
			for _, f := range c.setup {
				f(t, proj)
			}
			doc, stderr, code := ontoRun(t, proj, c.upload, c.more...)
			if code != c.code {
				t.Fatalf("exit %d, want %d:\n%s", code, c.code, stderr)
			}
			wantAll(t, stderr, c.says...)
			if c.sent == "" {
				return
			}
			raw, _ := os.ReadFile(c.upload)
			rest, el := routineEl(t, doc, "Calc")
			was, _ := routineEl(t, raw, "Calc")
			if rest != was || !strings.Contains(el, c.sent) {
				t.Errorf("want routine Calc with %s and nothing else changed:\n%s", c.sent, doc)
			}
		})
	}
}

// A routine the controller changed is never taken along with one the
// project changed.
func TestLogixWriteOntoSendsOneAndLeavesTheOther(t *testing.T) {
	up := splitUpload(t)
	proj := importOf(t, up)
	theirs := controllerEdit(t, up, "3000")
	editProject(t, proj, "Line_Ladder.ld", "GT(", "GE(")
	doc, stderr, code := ontoRun(t, proj, theirs)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, stderr)
	}
	wantAll(t, stderr, "routines to replace:\n  Line/Ladder\n", "NOT sent, the controller's stays:\n  routine Line/Calc\n")
	raw, _ := os.ReadFile(theirs)
	_, el := routineEl(t, doc, "Calc")
	if _, was := routineEl(t, raw, "Calc"); el != was {
		t.Errorf("the controller's change was overwritten:\n%s", el)
	}
}

// A comment edited on the controller is somebody's work too.
func TestLogixWriteOntoDoesNotLoseAControllersComment(t *testing.T) {
	up := splitUpload(t)
	proj := importOf(t, up)
	theirs := editUpload(t, up, "<Routine Name=\"Manual\" Type=\"RLL\">\n<RLLContent>\n<Rung Number=\"0\" Type=\"N\">\n", "<Routine Name=\"Manual\" Type=\"RLL\">\n<RLLContent>\n<Rung Number=\"0\" Type=\"N\">\n<Comment>\n<![CDATA[jog only, see ticket]]>\n</Comment>\n")
	want, _ := os.ReadFile(theirs)
	doc, stderr, code := ontoRun(t, proj, theirs)
	if code != 0 || !bytes.Equal(doc, want) || strings.Contains(stderr, "nothing to send") {
		t.Errorf("a comment alone sends nothing, and is named (exit %d):\n%s", code, stderr)
	}
	wantAll(t, stderr, "NOT sent", "routine Line/Manual", "changed on the controller since the import, only its text", "jog only, see ticket")
	editFile(t, filepath.Join(proj, "Line_Manual.ld"), func(s string) string { return strings.Replace(s, "Run ( Lamp )", "Run ( Flag )", 1) })
	src, _ := os.ReadFile(filepath.Join(proj, "Line_Manual.ld"))
	if !strings.Contains(string(src), "Flag") {
		t.Fatalf("the edit did not land:\n%s", src)
	}
	editFile(t, filepath.Join(proj, "Line_Manual.ld"), func(s string) string { return strings.Replace(s, "Lamp : BOOL", "Flag : BOOL", 1) })
	if _, stderr, code := ontoRun(t, proj, theirs); code != 1 || !strings.Contains(stderr, "routine Line/Manual was changed in the project and on the controller") {
		t.Errorf("exit %d, want the comment to count as the controller's change:\n%s", code, stderr)
	}
}

func baseRun(t *testing.T, args ...string) (out, stderr string, code int) {
	t.Helper()
	stderr, _ = captureStderr(t, func() int {
		out = captureStdout(t, func() int { code = runLogixBase(args); return code })
		return code
	})
	return
}

// The way out of "both changed": merge by hand, accept the controller's
// version from a fresh upload, write.
func TestLogixBaseAccept(t *testing.T) {
	up := splitUpload(t)
	theirs := controllerEdit(t, up, "3000")
	proj := importOf(t, up)
	editProject(t, proj, "Line_Calc.st", "1000", "2000")
	out, stderr, code := baseRun(t, "--accept", "line/calc", "--from", theirs, "--project", proj)
	if code != 0 {
		t.Fatalf("exit %d:\n%s%s", code, out, stderr)
	}
	wantAll(t, out, "Line/Calc: accepted the controller's routine", "the next write replaces it with the project's, which differs:", "3000", "2000")
	doc, stderr, code := ontoRun(t, proj, theirs)
	if code != 0 {
		t.Fatalf("exit %d after the accept:\n%s", code, stderr)
	}
	if _, el := routineEl(t, doc, "Calc"); !strings.Contains(el, "2000") {
		t.Errorf("the merged routine was not sent:\n%s", el)
	}
	// Accepted from one upload, and the controller has moved on since.
	later := controllerEdit(t, up, "4000")
	if _, stderr, code := ontoRun(t, proj, later); code != 1 || !strings.Contains(stderr, "was changed in the project and on the controller") {
		t.Errorf("exit %d: a routine changed after the accepted upload should refuse:\n%s", code, stderr)
	}
}

// Accepted with nothing merged: neither side has changed it since, yet they
// differ. Named, never sent by itself.
func TestLogixBaseAcceptWithoutAMerge(t *testing.T) {
	up := splitUpload(t)
	theirs := controllerEdit(t, up, "3000")
	proj := importOf(t, up)
	out, _, code := baseRun(t, "--accept", "Line/Calc", "--from", theirs, "--project", proj)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	wantAll(t, out, "the project has not changed it since the import, so a write leaves it alone")
	raw, _ := os.ReadFile(theirs)
	doc, stderr, code := ontoRun(t, proj, theirs)
	if code != 0 || !bytes.Equal(doc, raw) {
		t.Errorf("exit %d, want the upload as it is:\n%s", code, stderr)
	}
	wantAll(t, stderr, "NOT sent", "neither the project nor the controller changed it since the import")
	doc, stderr, code = ontoRun(t, proj, theirs, "--overwrite", "Line/Calc")
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, stderr)
	}
	if _, el := routineEl(t, doc, "Calc"); !strings.Contains(el, "1000") {
		t.Errorf("named, the project's should go:\n%s", el)
	}
}

func TestLogixBaseAcceptRefusals(t *testing.T) {
	up := splitUpload(t)
	proj := importOf(t, up)
	path := filepath.Join(proj, deploy.BaseName)
	good, _ := os.ReadFile(path)
	for name, c := range map[string]struct {
		args []string
		base string
		says string
	}{
		"no such routine":   {args: []string{"--accept", "Line/Calk", "--from", up}, says: "neither in the upload nor in"},
		"no such setting":   {args: []string{"--accept", "Line.T9.PRE", "--from", up}, says: "states no block setting"},
		"a newer format":    {args: []string{"--accept", "Line/Calc", "--from", up}, base: strings.Replace(string(good), `"format": "1.1.st2"`, `"format": "9.1"`, 1), says: "nothing accepted"},
		"a merge conflict":  {args: []string{"--accept", "Line/Calc", "--from", up}, base: "<<<<<<< ours\n" + string(good), says: "nothing accepted"},
		"no upload named":   {args: []string{"--accept", "Line/Calc"}, says: "usage:"},
		"a partial export":  {args: []string{"--accept", "Line/Calc", "--from", editUpload(t, up, `TargetType="Controller"`, `TargetType="Program"`)}, says: "not of the whole controller"},
		"no accepting name": {args: []string{"--from", up}, says: "usage:"},
	} {
		t.Run(name, func(t *testing.T) {
			b := string(good)
			if c.base != "" {
				b = c.base
			}
			if err := os.WriteFile(path, []byte(b), 0o644); err != nil {
				t.Fatal(err)
			}
			out, stderr, code := baseRun(t, append(c.args, "--project", proj)...)
			if code == 0 || !strings.Contains(stderr, c.says) {
				t.Errorf("exit %d, want %q:\n%s%s", code, c.says, out, stderr)
			}
			if now, _ := os.ReadFile(path); string(now) != b {
				t.Errorf("a refused accept changed the base")
			}
		})
	}
}

// A base of a format this naut does not know, or with a merge conflict left
// in it, is no base: never "changed", never "the same".
func TestLogixWriteOntoUnreadableBaseIsNoBase(t *testing.T) {
	up := splitUpload(t)
	for name, spoil := range map[string]func(string) string{
		"another format": func(s string) string { return strings.Replace(s, `"format": "1.1.st2"`, `"format": "2.1"`, 1) },
		"no format":      func(s string) string { return strings.Replace(s, `  "format": "1.1.st2",`+"\n", "", 1) },
		// A base from before structured text went out with its own
		// comments and parentheses (logix-st-comments): its project
		// fingerprints are of the old text. It must not read as "the
		// project changed these routines", nor as nothing; it says so.
		"an older writer": func(s string) string { return strings.Replace(s, `"format": "1.1.st2"`, `"format": "1.1"`, 1) },
		"a merge conflict": func(s string) string {
			return strings.Replace(s, `    "Line/Calc"`, "<<<<<<< ours\n"+`    "Line/Calc"`, 1)
		},
	} {
		t.Run(name, func(t *testing.T) {
			proj := importOf(t, up)
			editFile(t, filepath.Join(proj, deploy.BaseName), func(s string) string {
				if spoil(s) == s {
					t.Fatal("nothing spoiled")
				}
				return spoil(s)
			})
			if _, stderr, code := ontoRun(t, proj, up); code != 0 || !strings.Contains(stderr, "counts as one without a base") || !strings.Contains(stderr, "nothing to send") {
				t.Errorf("exit %d:\n%s", code, stderr)
			}
			editProject(t, proj, "Line_Calc.st", "1000", "2000")
			if _, stderr, code := ontoRun(t, proj, up); code != 1 || !strings.Contains(stderr, "has no record of what the controller held") {
				t.Errorf("exit %d, want the routine refused without a base:\n%s", code, stderr)
			}
		})
	}
}

// The way out the older-base message names works: `base --accept` starts
// from the older file, drops its entries for structured text routines,
// keeps the rest, and writes the current format; no file is deleted by hand.
func TestLogixBaseAcceptReadsAnOlderWritersBase(t *testing.T) {
	up := splitUpload(t)
	proj := importOf(t, up)
	path := filepath.Join(proj, deploy.BaseName)
	editFile(t, path, func(s string) string { return strings.Replace(s, `"format": "1.1.st2"`, `"format": "1.1"`, 1) })
	if _, stderr, code := ontoRun(t, proj, up); code != 0 || !strings.Contains(stderr, "naut logix base --accept") {
		t.Fatalf("exit %d, want the way out named:\n%s", code, stderr)
	}
	out, stderr, code := baseRun(t, "--accept", "Line/Calc", "--from", up, "--project", proj)
	if code != 0 || !strings.Contains(out, "older naut") {
		t.Fatalf("exit %d:\n%s%s", code, out, stderr)
	}
	now, _ := os.ReadFile(path)
	if !strings.Contains(string(now), `"format": "1.1.st2"`) || !strings.Contains(string(now), `"Line/Calc"`) {
		t.Errorf("the base was not written in the current format with the accepted routine:\n%s", now)
	}
	if _, stderr, code := ontoRun(t, proj, up); code != 0 || strings.Contains(stderr, "older naut") {
		t.Errorf("exit %d: the base should read now:\n%s", code, stderr)
	}
}

// After the one accept an older base asks for, a routine nobody edited is
// left alone: the project's present text is taken as unchanged, so the
// next write does not send "a change" nobody made, and a Studio edit stays.
func TestLogixBaseAcceptOfAnOlderBaseLeavesAnUntouchedRoutineAlone(t *testing.T) {
	up := splitUpload(t)
	theirs := controllerEdit(t, up, "3000") // Studio changes Calc
	for name, c := range map[string]struct{ accepted, then string }{
		"project equals the controller at the accept": {up, theirs},
		"studio edit made before the accept":          {theirs, theirs},
	} {
		t.Run(name, func(t *testing.T) {
			proj := importOf(t, up)
			path := filepath.Join(proj, deploy.BaseName)
			editFile(t, path, func(s string) string { return strings.Replace(s, `"format": "1.1.st2"`, `"format": "1.1"`, 1) })
			ladder := regexp.MustCompile(`"Line/Ladder": \{[^}]*\}`)
			raw, _ := os.ReadFile(path)
			ladderBefore := ladder.FindString(string(raw))
			out, stderr, code := baseRun(t, "--accept", "Line/Calc", "--from", c.accepted, "--project", proj)
			if code != 0 || !strings.Contains(out, "taken as unchanged") || !strings.Contains(out, "--overwrite Line/Calc") {
				t.Fatalf("exit %d, want what the accept does said:\n%s%s", code, out, stderr)
			}
			raw, _ = os.ReadFile(path)
			if got := ladder.FindString(string(raw)); got == "" || got != ladderBefore {
				t.Errorf("the ladder entry changed: %q, was %q", got, ladderBefore)
			}
			want, _ := os.ReadFile(c.then)
			doc, stderr, code := ontoRun(t, proj, c.then)
			if code != 0 || !bytes.Equal(doc, want) || strings.Contains(stderr, "routines to replace") {
				t.Errorf("exit %d: the controller's routine should stay, nothing sent:\n%s", code, stderr)
			}
		})
	}
}

// A routine gone from the controller is the controller's change, not a new
// routine of the project's; one only the controller has is kept.
func TestLogixWriteOntoOneSidedRoutines(t *testing.T) {
	up := splitUpload(t)
	raw, _ := os.ReadFile(up)
	gone, el := routineEl(t, raw, "Manual")
	goneUp := filepath.Join(t.TempDir(), "gone.L5X")
	if err := os.WriteFile(goneUp, []byte(gone), 0o644); err != nil {
		t.Fatal(err)
	}
	proj := importOf(t, up)
	doc, stderr, code := ontoRun(t, proj, goneUp)
	if code != 0 || string(doc) != gone {
		t.Errorf("exit %d: the routine came back:\n%s", code, stderr)
	}
	wantAll(t, stderr, "NOT sent", "routine Line/Manual", "gone from the controller since the import")
	if _, stderr, code := ontoRun(t, proj, goneUp, "--overwrite", "Line/Manual"); code != 1 || !strings.Contains(stderr, "gone from the controller") {
		t.Errorf("exit %d, want the overwrite refused:\n%s", code, stderr)
	}
	out, _, code := baseRun(t, "--accept", "Line/Manual", "--from", goneUp, "--project", proj)
	if code != 0 || !strings.Contains(out, "is gone from the controller: accepted") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if doc, stderr, code := ontoRun(t, proj, goneUp); code != 0 || !strings.Contains(string(doc), `<Routine Name="Manual"`) {
		t.Errorf("exit %d: once accepted, the project's routine should go:\n%s", code, stderr)
	}

	more := editUpload(t, up, el, el+"\n"+strings.Replace(el, `"Manual"`, `"Hand"`, 1))
	want, _ := os.ReadFile(more)
	doc, stderr, code = ontoRun(t, importOf(t, up), more)
	if code != 0 || !bytes.Equal(doc, want) {
		t.Errorf("exit %d: the controller's own routine should stay:\n%s", code, stderr)
	}
	wantAll(t, stderr, "kept, not compared", "routine Line/Hand")
}

// Tags only the controller has stay, and are named.
func TestLogixWriteOntoKeepsTheControllersTags(t *testing.T) {
	up := splitUpload(t)
	proj := importOf(t, up)
	more := editUpload(t, up, `<Tag Name="Spare"`, `<Tag Name="Own" TagType="Base" DataType="DINT" Radix="Decimal" Constant="false" ExternalAccess="Read/Write">
<Data Format="L5K">
<![CDATA[3]]>
</Data>
<Data Format="Decorated">
<DataValue DataType="DINT" Radix="Decimal" Value="3"/>
</Data>
</Tag>
<Tag Name="Spare"`)
	want, _ := os.ReadFile(more)
	doc, stderr, code := ontoRun(t, proj, more)
	if code != 0 || !bytes.Equal(doc, want) {
		t.Errorf("exit %d:\n%s", code, stderr)
	}
	wantAll(t, stderr, "kept, not compared", "tag Line.Own")
}

// What is neither a routine, a new tag nor a setting refuses, by name.
func TestLogixWriteOntoRefusesTheRest(t *testing.T) {
	up := splitUpload(t)
	for name, c := range map[string]struct {
		file, from, to string
		says           string
	}{
		"a retyped tag":     {filepath.Join("tags", "logix.yaml"), `name: Line_Spare, role: input, init: false`, `name: Line_Spare, role: input, type: DINT, init: 0`, "refused: tag Line.Spare: data type"},
		"a tag's attribute": {filepath.Join("tags", "logix.yaml"), `external-access: "Read Only"`, `external-access: "None"`, "refused: tag Line.Shared: external access"},
		"the task":          {"nautilus.yaml", "continuous: true", "continuous: false", "refused: task MainTask"},
		"a language": {"nautilus.yaml", `file: "Line_Manual.ld"`, `file: "Line_Manual.st"`,
			"refused: routine Line/Manual is RLL on the controller and ST in the project"},
	} {
		t.Run(name, func(t *testing.T) {
			proj := importOf(t, up)
			editProject(t, proj, c.file, c.from, c.to)
			if name == "a language" {
				_ = os.Remove(filepath.Join(proj, "Line_Manual.ld"))
				_ = os.WriteFile(filepath.Join(proj, "Line_Manual.st"), []byte("PROGRAM Line_Manual\nVAR_EXTERNAL Run : BOOL; Lamp : BOOL; END_VAR\nLamp := Run;\nEND_PROGRAM\n"), 0o644)
			}
			_, stderr, code := ontoRun(t, proj, up)
			if code != 1 || !strings.Contains(stderr, c.says) {
				t.Errorf("exit %d, want %q:\n%s", code, c.says, stderr)
			}
		})
	}
}

// What naut check refuses is not written, whatever the plan would say.
func TestLogixWriteOntoChecksFirst(t *testing.T) {
	up := splitUpload(t)
	proj := importOf(t, up)
	editProject(t, proj, "Line_Calc.st", "END_VAR", "  Nowhere : DINT;\nEND_VAR")
	editProject(t, proj, "Line_Calc.st", "1000", "Nowhere")
	if _, stderr, code := ontoRun(t, proj, up); code != 1 || !strings.Contains(stderr, "naut check refuses this program") {
		t.Errorf("exit %d:\n%s", code, stderr)
	}
}

// A preset: who changed it decides, as for a routine.
func TestLogixWriteOntoPresetTable(t *testing.T) {
	up := splitUpload(t)
	tune := func(ms string) string {
		return editUpload(t, editUpload(t, up, `[0,5000,0]`, `[0,`+ms+`,0]`), `Name="PRE" DataType="DINT" Radix="Decimal" Value="5000"`, `Name="PRE" DataType="DINT" Radix="Decimal" Value="`+ms+`"`)
	}
	tuned := tune("6000")
	source := func(t *testing.T, proj, v string) { editProject(t, proj, "Line_Ladder.ld", "PT := T#5S", "PT := "+v) }
	for _, c := range []struct {
		name, upload, src string
		noBase            bool
		accept            bool
		more              []string
		code              int
		pre               string
		says              []string
	}{
		{name: "source changed", upload: up, src: "T#7S", pre: "7000", says: []string{"5000 → 7000"}},
		{name: "tuned on the controller", upload: tuned, pre: "6000", says: []string{"Line.T1.PRE", "tuned on the controller, from 5000 to 6000: it keeps the controller's value"}},
		{name: "both", upload: tuned, src: "T#7S", code: 1, says: []string{"refused: Line.T1.PRE was changed on both sides since it was 5000: 6000 on the controller, 7000 in the project"}},
		{name: "both, named", upload: tuned, src: "T#7S", more: []string{"--overwrite", "Line.T1.PRE"}, code: 1, says: []string{"refused: overwrite Line.T1.PRE: it was changed on the controller, from 5000 to 6000"}},
		{name: "both, accepted", upload: tuned, src: "T#7S", accept: true, pre: "7000", says: []string{"6000 → 7000"}},
		{name: "same on both", upload: tuned, src: "T#6S", pre: "6000", says: []string{"nothing to send"}},
		{name: "no base", upload: up, src: "T#7S", noBase: true, code: 1, says: []string{"refused: Line.T1.PRE is 5000 on the controller and 7000 in the project"}},
		{name: "no base, named", upload: up, src: "T#7S", noBase: true, more: []string{"--overwrite", "Line.T1.PRE"}, pre: "7000"},
	} {
		t.Run(c.name, func(t *testing.T) {
			proj := importOf(t, up)
			if c.src != "" {
				source(t, proj, c.src)
			}
			if c.noBase {
				_ = os.Remove(filepath.Join(proj, deploy.BaseName))
			}
			if c.accept {
				if out, e, code := baseRun(t, "--accept", "line.t1.pre", "--from", c.upload, "--project", proj); code != 0 || !strings.Contains(out, "accepted the controller's 6000 (the project's is 7000)") {
					t.Fatalf("accept: exit %d\n%s%s", code, out, e)
				}
			}
			doc, stderr, code := ontoRun(t, proj, c.upload, c.more...)
			if code != c.code {
				t.Fatalf("exit %d, want %d:\n%s", code, c.code, stderr)
			}
			wantAll(t, stderr, c.says...)
			if c.pre != "" {
				wantAll(t, string(doc), `[0,`+c.pre+`,0]`, `Name="PRE" DataType="DINT" Radix="Decimal" Value="`+c.pre+`"`)
			}
		})
	}
}

// A preset stays with a routine that is not sent.
func TestLogixWriteOntoPresetStaysWithItsRoutine(t *testing.T) {
	up := splitUpload(t)
	proj := importOf(t, up)
	raw, _ := os.ReadFile(up)
	_, el := routineEl(t, raw, "Ladder")
	if !strings.Contains(el, "GT(Shared,3)") {
		t.Fatalf("the ladder routine lacks its compare:\n%s", el)
	}
	theirs := editUpload(t, up, "GT(Shared,3)", "GT(Shared,9)")
	editProject(t, proj, "Line_Ladder.ld", "PT := T#5S", "PT := T#7S")
	doc, stderr, code := ontoRun(t, proj, theirs)
	want, _ := os.ReadFile(theirs)
	if code != 0 || !bytes.Equal(doc, want) {
		t.Errorf("exit %d:\n%s", code, stderr)
	}
	wantAll(t, stderr, "routine Line/Ladder", "Line.T1.PRE", "it stays with routine Line/Ladder, which is not sent")
}

// The flags say one thing or nothing is written.
func TestLogixWriteOntoUsage(t *testing.T) {
	up := splitUpload(t)
	proj := importOf(t, up)
	for name, c := range map[string]struct {
		args []string
		says string
	}{
		"onto without a project": {[]string{"--onto", up}, "usage:"},
		"a project without onto": {[]string{"--project", proj}, "usage:"},
		"a program too":          {[]string{"--project", proj, "--onto", up, filepath.Join(proj, "Line_Calc.st")}, "usage:"},
		"an envelope flag":       {[]string{"--project", proj, "--onto", up, "--controller", "X"}, "--controller: not with --onto"},
		"over the upload":        {[]string{"--project", proj, "--onto", up, "-o", up}, "-o is the upload itself"},
		"a partial export":       {[]string{"--project", proj, "--onto", editUpload(t, up, `TargetType="Controller"`, `TargetType="Routine"`)}, "not of the whole controller"},
	} {
		t.Run(name, func(t *testing.T) {
			before, _ := os.ReadFile(up)
			var code int
			stderr, _ := captureStderr(t, func() int {
				captureStdout(t, func() int { code = runLogixWrite(c.args); return code })
				return code
			})
			if code != 2 || !strings.Contains(stderr, c.says) {
				t.Errorf("exit %d, want 2 and %q:\n%s", code, c.says, stderr)
			}
			if after, _ := os.ReadFile(up); !bytes.Equal(before, after) {
				t.Error("the upload was written")
			}
		})
	}
}

// An older base with two ST routines and a ladder one: each ST routine
// waits for its own accept (the mark is in the file, so it outlives the
// first accept's write), is refused by name until then, and once accepted
// is left alone; the ladder entry does not change.
func TestLogixBaseAcceptOfAnOlderBaseTwoRoutinesInSeparateRuns(t *testing.T) {
	up := splitUpload(t)
	raw, _ := os.ReadFile(up)
	_, calc := routineEl(t, raw, "Calc")
	calc2 := strings.Replace(calc, `"Calc"`, `"Calc2"`, 1)
	two := editUpload(t, up, calc, calc+"\n"+calc2)
	theirs := editUpload(t, two, calc2, strings.Replace(calc2, "1000", "3000", 1)) // Studio changes Calc2 only
	proj := importOf(t, two)
	path := filepath.Join(proj, deploy.BaseName)
	editFile(t, path, func(s string) string { return strings.Replace(s, `"format": "1.1.st2"`, `"format": "1.1"`, 1) })
	ladder := regexp.MustCompile(`"Line/Ladder": \{[^}]*\}`)
	was, _ := os.ReadFile(path)
	ladderBefore := ladder.FindString(string(was))

	if out, stderr, code := baseRun(t, "--accept", "Line/Calc", "--from", two, "--project", proj); code != 0 {
		t.Fatalf("first accept: exit %d\n%s%s", code, out, stderr)
	}
	now, _ := os.ReadFile(path)
	if !strings.Contains(string(now), `"awaitingAccept"`) || !strings.Contains(string(now), "line/calc2") || strings.Contains(string(now), `"line/calc"`) {
		t.Errorf("the file should still mark Calc2 and not Calc:\n%s", now)
	}
	if _, stderr, code := ontoRun(t, proj, theirs); code != 1 || !strings.Contains(stderr, "Line/Calc2") {
		t.Errorf("exit %d, want Calc2 refused by name:\n%s", code, stderr)
	}
	if out, stderr, code := baseRun(t, "--accept", "Line/Calc2", "--from", theirs, "--project", proj); code != 0 {
		t.Fatalf("second accept: exit %d\n%s%s", code, out, stderr)
	}
	now, _ = os.ReadFile(path)
	if strings.Contains(string(now), "awaitingAccept") {
		t.Errorf("both accepted, no mark should be left:\n%s", now)
	}
	if got := ladder.FindString(string(now)); got != ladderBefore {
		t.Errorf("the ladder entry changed: %q, was %q", got, ladderBefore)
	}
	want, _ := os.ReadFile(theirs)
	doc, stderr, code := ontoRun(t, proj, theirs)
	if code != 0 || !bytes.Equal(doc, want) || strings.Contains(stderr, "routines to replace") {
		t.Errorf("exit %d: nothing should be sent, Studio's edit stays:\n%s", code, stderr)
	}
}
