package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// One Logix program, four routines: a ladder routine and an ST routine that
// share program tag Shared, an FBD routine, a main routine that only calls
// the three (an FBD sheet of JSRs), and a ladder routine nothing calls.
// Program tag Spare is named by no routine; program tag T1 is a timer the
// ladder routine runs. `naut logix import` makes a
// program file per routine and records which Logix program they are
// (target.logix.programs); `naut logix diff` must find the upload SAME.

const splitLadder = `PROGRAM Ladder
VAR_EXTERNAL Run : BOOL; Lamp : BOOL; Count : DINT; Flag : BOOL; END_VAR
VAR
  Shared : DINT := 255; (* @logix radix: Hex, external-access: "Read Only" *)
  Spare : BOOL;
  T1 : TON;
END_VAR
LD
  RUNG r1
    Run GT(Shared, 3) ( Lamp )
  RUNG r2
    Run T1:TON(PT := T#5S)
END_LD
END_PROGRAM
`

const splitCalc = `PROGRAM Calc
VAR_EXTERNAL Count : DINT; END_VAR
VAR Shared : DINT; END_VAR
Shared := Shared + 1;
IF Shared > 1000 THEN
  Shared := 0;
END_IF;
Count := Shared;
END_PROGRAM
`

const splitLogic = `<Routine Name="Logic" Type="FBD">
<FBDContent SheetSize="Letter - 8.5 x 11 in" SheetOrientation="Landscape">
<Sheet Number="1">
<IRef ID="0" X="100" Y="100" Operand="Run" HideDesc="false"/>
<ORef ID="1" X="300" Y="100" Operand="Flag" HideDesc="false"/>
<Wire FromID="0" ToID="1"/>
</Sheet>
</FBDContent>
</Routine>`

const splitMain = `<Routine Name="MainRoutine" Type="FBD">
<FBDContent SheetSize="Tabloid - 11 x 17 in" SheetOrientation="Landscape">
<Sheet Number="1">
<Description>
<![CDATA[Calls each routine once per scan]]>
</Description>
<JSR ID="0" X="80" Y="40" Routine="Ladder"/>
<JSR ID="1" X="300" Y="40" Routine="Calc"/>
<JSR ID="2" X="520" Y="40" Routine="Logic"/>
<TextBox ID="3" X="80" Y="300" Width="0">
<Text>
<![CDATA[Runs each routine in turn]]>
</Text>
</TextBox>
</Sheet>
<Sheet Number="2"/>
</FBDContent>
</Routine>`

const splitManual = `<Routine Name="Manual" Type="RLL">
<RLLContent>
<Rung Number="0" Type="N">
<Text>
<![CDATA[XIC(Run)OTE(Lamp);]]>
</Text>
</Rung>
</RLLContent>
</Routine>`

// splitUpload builds the upload from the writer's own output, so that every
// part but the program's shape is what a render gives back: the ladder
// routine's whole project, the ST routine's routine, the FBD routines by
// hand.
func splitUpload(t *testing.T) string {
	t.Helper()
	src := t.TempDir()
	write := func(file, body, routine string) string {
		p := filepath.Join(src, file)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		out := filepath.Join(src, routine+".L5X")
		var c int
		e, _ := captureStderr(t, func() int {
			captureStdout(t, func() int {
				c = runLogixWrite([]string{p, "-o", out, "--controller", "Mini", "--program", "Line", "--routine", routine})
				return c
			})
			return c
		})
		if c != 0 {
			t.Fatalf("write %s: %d %s", file, c, e)
		}
		raw, _ := os.ReadFile(out)
		return string(raw)
	}
	doc := write("Ladder.ld", splitLadder, "Ladder")
	calc := write("Calc.st", splitCalc, "Calc")
	at := strings.Index(calc, `<Routine Name="Calc"`)
	st := calc[at : at+strings.Index(calc[at:], "</Routine>")+len("</Routine>")]
	prog := strings.Index(doc, `<Program Name="Line"`)
	end := prog + strings.Index(doc[prog:], "</Routines>")
	doc = doc[:end] + st + "\n" + splitLogic + "\n" + splitMain + "\n" + splitManual + "\n" + doc[end:]
	doc = strings.Replace(doc, `MainRoutineName="Ladder"`, `MainRoutineName="MainRoutine"`, 1)
	// A description on the shared program tag.
	tag := `<Tag Name="Shared" TagType="Base" DataType="DINT" Radix="Hex" Constant="false" ExternalAccess="Read Only">`
	if !strings.Contains(doc, tag) {
		t.Fatalf("the ladder write lacks %s:\n%s", tag, doc)
	}
	doc = strings.Replace(doc, tag, tag+"\n<Description>\n<![CDATA[Scan count]]>\n</Description>", 1)
	up := filepath.Join(t.TempDir(), "up.L5X")
	if err := os.WriteFile(up, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	return up
}

func diffAll(t *testing.T, dir, up string) (string, int) {
	t.Helper()
	var out string
	code := 0
	captureStderr(t, func() int {
		out = captureStdout(t, func() int {
			code = runLogixDiff([]string{"--project", dir, "-v", up})
			return code
		})
		return code
	})
	return out, code
}

func TestLogixSplitProgramRoundTrip(t *testing.T) {
	up := splitUpload(t)
	proj := importOf(t, up)
	m, _ := os.ReadFile(filepath.Join(proj, "nautilus.yaml"))
	for _, want := range []string{
		"    programs:\n      - name: Line\n        main: MainRoutine\n",
		`dispatcher: { sheets: 2, sheet-descriptions: [{ sheet: 1, text: "Calls each routine once per scan" }], sheet-size: "Tabloid - 11 x 17 in", sheet-orientation: "Landscape", text-boxes: [{ sheet: 1, x: 80, y: 300, text: "Runs each routine in turn" }] }`,
		`- { name: Ladder, file: "Line_Ladder.ld", at: { sheet: 1, x: 80, y: 40 } }`,
		`- { name: Manual, file: "Line_Manual.ld", unscheduled: true }`,
	} {
		if !strings.Contains(string(m), want) {
			t.Errorf("the manifest lacks %s:\n%s", want, m)
		}
	}
	tags, _ := os.ReadFile(filepath.Join(proj, "tags", "logix.yaml"))
	for _, want := range []string{
		// The shared tag keeps its value, radix, access and description;
		// the one no routine names comes back too.
		`- { name: Line_Shared, role: input, type: DINT, init: 255, logix: { program: "Line", external-access: "Read Only", radix: "Hex" }, desc: "Scan count" }`,
		`- { name: Line_Spare, role: input, init: false, logix: { program: "Line" } }`,
	} {
		if !strings.Contains(string(tags), want) {
			t.Errorf("the tag file lacks %s:\n%s", want, tags)
		}
	}
	out, code := diffAll(t, proj, up)
	if code != 0 {
		t.Errorf("the import differs from its upload (exit %d):\n%s", code, out)
	}
	for _, want := range []string{"SAME            task MainTask", "SAME            program Line", "SAME            routine Line/MainRoutine",
		"SAME            routine Line/Ladder", "SAME            routine Line/Calc", "SAME            routine Line/Logic", "SAME            routine Line/Manual",
		"SAME            tag Line.Shared", "SAME            tag Line.Spare", "SAME            tag Line.T1"} {
		if !strings.Contains(out, want) {
			t.Errorf("want %q:\n%s", want, out)
		}
	}
	ld, _ := os.ReadFile(filepath.Join(proj, "Line_Ladder.ld"))
	if !strings.Contains(string(ld), "T1 : TON;\n") || !strings.Contains(string(ld), "Run T1:TON(PT := T#5S)") {
		t.Errorf("the program's timer should be the ladder file's own T1, named so in its rung:\n%s", ld)
	}
	if strings.Contains(out, "Line_Shared") {
		t.Errorf("a program tag reached the controller under its nautilus name:\n%s", out)
	}
}

// splitAOIUpload is splitUpload with Add-On Instruction Pulse, which routine
// Manual calls twice: on the program's own instance Beat, whose output it
// reads, and on the controller's Beat2.
func splitAOIUpload(t *testing.T) string {
	t.Helper()
	param := func(name, usage, required, visible, access, data string) string {
		return `<Parameter Name="` + name + `" TagType="Base" DataType="BOOL" Usage="` + usage + `" Radix="Decimal" Required="` + required + `" Visible="` + visible + `" ExternalAccess="` + access + `">` + "\n" + data + "</Parameter>\n"
	}
	sys := func(d string) string {
		return "<Description>\n<![CDATA[" + d + " - System Defined Parameter]]>\n</Description>\n"
	}
	const zero = "<DefaultData Format=\"L5K\">\n<![CDATA[0]]>\n</DefaultData>\n<DefaultData Format=\"Decorated\">\n<DataValue DataType=\"BOOL\" Radix=\"Decimal\" Value=\"0\"/>\n</DefaultData>\n"
	aoi := `<AddOnInstructionDefinitions>
<AddOnInstructionDefinition Name="Pulse" Revision="1.0" ExecutePrescan="false" ExecutePostscan="false" ExecuteEnableInFalse="false" CreatedDate="2026-01-01T00:00:00.000Z" CreatedBy="x" EditedDate="2026-01-01T00:00:00.000Z" EditedBy="x" SoftwareRevision="v38.01">
<Parameters>
` + param("EnableIn", "Input", "false", "false", "Read Only", sys("Enable Input")) + param("EnableOut", "Output", "false", "false", "Read Only", sys("Enable Output")) +
		param("Go", "Input", "true", "true", "Read/Write", zero) + param("Q", "Output", "false", "true", "Read Only", zero) + `</Parameters>
<LocalTags/>
<Routines>
<Routine Name="Logic" Type="RLL">
<RLLContent>
<Rung Number="0" Type="N">
<Text>
<![CDATA[XIC(Go)OTE(Q);]]>
</Text>
</Rung>
</RLLContent>
</Routine>
</Routines>
</AddOnInstructionDefinition>
</AddOnInstructionDefinitions>
`
	inst := func(name string) string {
		out := `<Tag Name="` + name + `" TagType="Base" DataType="Pulse" Constant="false" ExternalAccess="Read/Write">
<Data Format="Decorated">
<Structure DataType="Pulse">
`
		for _, m := range []string{"EnableIn", "EnableOut", "Go", "Q"} {
			out += `<DataValueMember Name="` + m + `" DataType="BOOL" Value="0"/>` + "\n"
		}
		return out + "</Structure>\n</Data>\n</Tag>\n"
	}
	up := splitUpload(t)
	editFile(t, up, func(s string) string {
		prog := strings.Index(s, `<Program Name="Line"`)
		ctrl := strings.Replace(s[:prog], "<AddOnInstructionDefinitions/>\n", "", 1)
		n := len(s) - prog + len(ctrl)
		ctrl = strings.Replace(ctrl, "<Tags>\n", aoi+"<Tags>\n"+inst("Beat2"), 1)
		prg := strings.Replace(s[prog:], "<Tags>\n", "<Tags>\n"+inst("Beat"), 1)
		out := ctrl + strings.Replace(prg, "XIC(Run)OTE(Lamp);", "Pulse(Beat,Run)XIC(Beat.Q)Pulse(Beat2,Run)OTE(Lamp);", 1)
		if len(out) != n+len(aoi)+len(inst("Beat2"))+len(inst("Beat"))+len("Pulse(Beat,Run)XIC(Beat.Q)Pulse(Beat2,Run)OTE(Lamp);")-len("XIC(Run)OTE(Lamp);") {
			t.Fatalf("the upload does not have what the fixture edits:\n%s", s)
		}
		return out
	})
	return up
}

// A ladder routine of a split program calls an Add-On Instruction on the
// program's own instance: the import keeps its name and its scope, as it
// does a timer's, beside one the controller holds.
func TestLogixSplitProgramKeepsItsAOIInstance(t *testing.T) {
	up := splitAOIUpload(t)
	proj := importOf(t, up)
	ld := readText(t, filepath.Join(proj, "Line_Manual.ld"))
	if want := "Beat:Pulse(Go := Run) Beat.Q Beat2:Pulse(Go := Run)"; !strings.Contains(ld, want) || strings.Contains(ld, "Line_Beat") {
		t.Errorf("the ladder lacks %q, or names another instance:\n%s", want, ld)
	}
	if !strings.Contains(ld, "Beat  : Pulse;\n") {
		t.Errorf("Beat is declared as more than the program's instance:\n%s", ld)
	}
	if out, code := diffAll(t, proj, up); code != 0 {
		t.Errorf("the import differs from its upload (exit %d):\n%s", code, out)
	}

	// A controller tag of the same name is another tag, and keeps its type.
	editFile(t, up, func(s string) string {
		at := strings.Index(s, `<Tag Name="Beat2"`)
		el := s[at : at+strings.Index(s[at:], "</Tag>\n")+len("</Tag>\n")]
		return s[:at] + strings.Replace(el, "Beat2", "Beat", 1) + s[at:]
	})
	tags := readText(t, filepath.Join(importOf(t, up), "tags", "logix.yaml"))
	if !regexp.MustCompile(`name: Beat, [^\n]*type: Pulse`).MatchString(tags) {
		t.Errorf("the controller's Beat is not typed Pulse:\n%s", tags)
	}
}

// splitFBDAOIUpload is splitAOIUpload with the program's instance Beat
// called from the FBD routine Logic, not from the ladder.
func splitFBDAOIUpload(t *testing.T) string {
	t.Helper()
	up := splitAOIUpload(t)
	editFile(t, up, func(s string) string {
		for _, r := range [][2]string{
			{"Pulse(Beat,Run)XIC(Beat.Q)Pulse(Beat2,Run)OTE(Lamp);", "XIC(Run)OTE(Lamp);"},
			{`Operand="Flag" HideDesc="false"/>
<Wire FromID="0" ToID="1"/>`, `Operand="Flag" HideDesc="false"/>
<AddOnInstruction Name="Pulse" ID="2" X="200" Y="100" Operand="Beat" VisiblePins="Go Q" HideDesc="false"/>
<Wire FromID="2" FromParam="Q" ToID="1"/>
<Wire FromID="0" ToID="2" ToParam="Go"/>`},
		} {
			if strings.Count(s, r[0]) != 1 {
				t.Fatalf("the upload does not have %q once:\n%s", r[0], s)
			}
			s = strings.Replace(s, r[0], r[1], 1)
		}
		return s
	})
	return up
}

// An FBD routine of a split program calls an Add-On Instruction on the
// program's own instance: the call, its output pin and the declaration
// all name that instance.
func TestLogixSplitProgramKeepsItsAOIInstanceInFBD(t *testing.T) {
	up := splitFBDAOIUpload(t)
	proj := importOf(t, up)
	fbd := readText(t, filepath.Join(proj, "Line_Logic.fbd"))
	for _, want := range []string{"Beat : Pulse(Go := Run)", "Flag := Beat.Q"} {
		if !strings.Contains(fbd, want) {
			t.Errorf("the routine lacks %q:\n%s", want, fbd)
		}
	}
	if strings.Contains(fbd, "Line_Beat") {
		t.Errorf("the routine names another instance:\n%s", fbd)
	}
	if out, code := diffAll(t, proj, up); code != 0 {
		t.Errorf("the import differs from its upload (exit %d):\n%s", code, out)
	}

	// A connector of the instance's name, written ahead of the call, would
	// be read as the instance: the sheet is refused by name.
	editFile(t, up, func(s string) string {
		const call = `<AddOnInstruction Name="Pulse" ID="2"`
		return strings.Replace(s, call, `<OCon ID="3" X="200" Y="20" Name="Beat"/>`+"\n"+call, 1)
	})
	editFile(t, up, func(s string) string {
		const wire = `<Wire FromID="0" ToID="2" ToParam="Go"/>`
		return strings.Replace(s, wire, `<Wire FromID="0" ToID="3"/>`+"\n"+wire, 1)
	})
	fbd = readText(t, filepath.Join(importOf(t, up), "Line_Logic.fbd"))
	if !strings.Contains(fbd, "Beat names both a block or connector and a tag") {
		t.Errorf("a connector took the instance's name:\n%s", fbd)
	}
}

// Moving a task entry reorders the main routine's calls: CHANGED.
func TestLogixSplitProgramTaskOrderIsCompared(t *testing.T) {
	up := splitUpload(t)
	proj := importOf(t, up)
	editFile(t, filepath.Join(proj, "nautilus.yaml"), func(s string) string {
		a := "  - program: Line_Ladder.ld\n    scan: 10ms # continuous task MainTask in the export\n"
		b := "  - program: Line_Calc.st\n    scan: 10ms # continuous task MainTask in the export\n"
		if !strings.Contains(s, a+b) {
			t.Fatalf("the tasks are not Ladder, Calc:\n%s", s)
		}
		return strings.Replace(s, a+b, b+a, 1)
	})
	out, code := diffAll(t, proj, up)
	if code != 1 || !strings.Contains(out, "CHANGED         routine Line/MainRoutine") || !strings.Contains(out, "run in another order") {
		t.Errorf("exit %d, want 1 with the main routine's call order CHANGED:\n%s", code, out)
	}
}

// Without its program mark, a program tag is a controller tag: CHANGED.
func TestLogixSplitProgramTagMarkIsCompared(t *testing.T) {
	up := splitUpload(t)
	proj := importOf(t, up)
	editFile(t, filepath.Join(proj, "tags", "logix.yaml"), func(s string) string {
		return strings.Replace(s, `logix: { program: "Line", external-access`, `logix: { external-access`, 1)
	})
	out, code := diffAll(t, proj, up)
	if code == 0 || !strings.Contains(out, "CHANGED         routine Line/Ladder") || !strings.Contains(out, "CHANGED         tag Line_Shared") {
		t.Errorf("exit %d, want the ladder routine and a stray controller tag CHANGED:\n%s", code, out)
	}
}

// What the record cannot mean is an error of naut check and refuses the
// diff: a file the record names that no task runs, unless marked
// unscheduled, and a VAR two routines of the program both declare.
func TestLogixSplitProgramRecordProblems(t *testing.T) {
	up := splitUpload(t)
	type change struct{ file, from, to string }
	for name, c := range map[string]struct {
		changes []change
		wants   string
	}{
		"unscheduled mark dropped": {[]change{{"nautilus.yaml", `file: "Line_Manual.ld", unscheduled: true`, `file: "Line_Manual.ld"`}}, "is in no task"},
		"one VAR in two files": {[]change{
			{"Line_Ladder.ld", "END_VAR\n", "END_VAR\nVAR Twice : BOOL; END_VAR\n"},
			{"Line_Calc.st", "END_VAR\n", "END_VAR\nVAR Twice : BOOL; END_VAR\n"},
		}, "declares VAR twice"},
		"unscheduled file deleted":        {[]change{{"Line_Manual.ld", "", ""}}, "routine Manual's file Line_Manual.ld does not read"},
		"record entry dropped, file kept": {[]change{{"nautilus.yaml", `- { name: Manual, file: "Line_Manual.ld", unscheduled: true }`, ""}}, "file Line_Manual.ld is in no task and not in the record"},
	} {
		t.Run(name, func(t *testing.T) {
			proj := importOf(t, up)
			for _, ch := range c.changes {
				if ch.from == "" {
					if err := os.Remove(filepath.Join(proj, ch.file)); err != nil {
						t.Fatal(err)
					}
					continue
				}
				editFile(t, filepath.Join(proj, ch.file), func(s string) string {
					if !strings.Contains(s, ch.from) {
						t.Fatalf("%s lacks %q:\n%s", ch.file, ch.from, s)
					}
					return strings.Replace(s, ch.from, ch.to, 1)
				})
			}
			out, code := capture(t, func() int { return runCheck([]string{proj}) })
			if code == 0 || !strings.Contains(out, "error: target.logix.programs: ") || !strings.Contains(out, c.wants) {
				t.Errorf("naut check exit %d, want a target.logix.programs error saying %q:\n%s", code, c.wants, out)
			}
			_, stderr, code := diffRun(t, proj, up)
			if code != 3 || !strings.Contains(stderr, c.wants) {
				t.Errorf("diff exit %d, want 3 refused for %q:\n%s", code, c.wants, stderr)
			}
		})
	}
}

func editFile(t *testing.T, path string, fn func(string) string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(fn(string(raw))), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Writing or deploying a recorded program is not built yet: the Logix
// commands that take one task refuse it rather than send its first routine
// as a program of its own (no main routine, no other routines), even when
// the record has a single task.
func TestLogixSplitProgramIsNotWrittenYet(t *testing.T) {
	up := splitUpload(t)
	proj := importOf(t, up)
	editFile(t, filepath.Join(proj, "nautilus.yaml"), func(s string) string {
		for _, f := range []string{"Line_Calc.st", "Line_Logic.fbd"} {
			task := "  - program: " + f + "\n    scan: 10ms # continuous task MainTask in the export\n"
			if !strings.Contains(s, task) {
				t.Fatalf("no task %s:\n%s", f, s)
			}
			s = strings.Replace(s, task, "", 1)
			s = strings.Replace(s, `file: "`+f+`", at: { sheet: 1, x: 300, y: 40 } }`, `file: "`+f+`", unscheduled: true }`, 1)
			s = strings.Replace(s, `file: "`+f+`", at: { sheet: 1, x: 520, y: 40 } }`, `file: "`+f+`", unscheduled: true }`, 1)
		}
		return s
	})
	_, err := loadLogixProject(proj)
	if err == nil || !strings.Contains(err.Error(), "target.logix.programs") {
		t.Fatalf("a recorded project of one task should be refused by the one-task commands, got %v", err)
	}
}

// An FBD routine renders as its program only offline: an Add-On Instruction
// the upload has and no render carries may be one it uses, so it is
// REFUSED with that cause, never NOT-CARRIED.
func TestLogixSplitProgramFBDLeavesAOIsUnjudged(t *testing.T) {
	up := splitUpload(t)
	proj := importOf(t, up)
	editFile(t, up, func(s string) string {
		aoi := `<AddOnInstructionDefinitions>
<AddOnInstructionDefinition Name="Unused" Revision="1.0" ExecutePrescan="false" ExecutePostscan="false" ExecuteEnableInFalse="false" CreatedDate="2026-01-01T00:00:00.000Z" CreatedBy="x" EditedDate="2026-01-01T00:00:00.000Z" EditedBy="x" SoftwareRevision="v38.01">
<Parameters/><LocalTags/><Routines><Routine Name="Logic" Type="RLL"><RLLContent><Rung Number="0" Type="N"><Text><![CDATA[NOP();]]></Text></Rung></RLLContent></Routine></Routines>
</AddOnInstructionDefinition>
</AddOnInstructionDefinitions>
<Tags>`
		if !strings.Contains(s, "<Tags>") {
			t.Fatalf("no <Tags> in the upload")
		}
		return strings.Replace(s, "<Tags>", aoi, 1)
	})
	out, code := diffAll(t, proj, up)
	// The FBD routine's declarations render with the whole-project export now
	// (writer.WriteSkeleton); no routine uses the AOI, so the writer would
	// not send it: NOT-CARRIED, not the old "FBD renders as its program only".
	if code != 3 || !strings.Contains(out, "NOT-CARRIED     aoi Unused") || strings.Contains(out, "renders as its program only") {
		t.Errorf("exit %d, want the unused AOI NOT-CARRIED:\n%s", code, out)
	}
}

// With the ladder routine refused and all-tags off, only the FBD routine
// renders the program tags it names. Their scope, value, description and
// attributes come from the project (the tag file's marks), never from the
// upload: a fresh import reads SAME, and each edit to the tag file reads.
func TestLogixSplitProgramFBDTagsComeFromTheProject(t *testing.T) {
	up := splitUpload(t)
	editFile(t, up, func(s string) string {
		s = strings.Replace(s, `Operand="Run" HideDesc`, `Operand="Spare" HideDesc`, 1)
		return strings.Replace(s, `<Wire FromID="0" ToID="1"/>`, `<Wire FromID="0" ToID="1"/>
<IRef ID="2" X="100" Y="200" Operand="Shared" HideDesc="false"/>
<ORef ID="3" X="300" Y="200" Operand="Count" HideDesc="false"/>
<Wire FromID="2" ToID="3"/>`, 1)
	})
	proj := importOf(t, up)
	editFile(t, filepath.Join(proj, "Line_Ladder.ld"), func(s string) string {
		return strings.Replace(s, "END_LD", "  // not imported (TND: x): TND();\nEND_LD", 1)
	})
	editFile(t, filepath.Join(proj, "nautilus.yaml"), func(s string) string {
		if !strings.Contains(s, "all-tags: true") {
			t.Fatalf("no all-tags in the manifest:\n%s", s)
		}
		return strings.Replace(s, "all-tags: true", "all-tags: false", 1)
	})
	tf := filepath.Join(proj, "tags", "logix.yaml")
	orig, _ := os.ReadFile(tf)
	spare := `- { name: Line_Spare, role: input, init: false, logix: { program: "Line" } }`
	if !strings.Contains(string(orig), spare) {
		t.Fatalf("the tag file lacks %s:\n%s", spare, orig)
	}
	for _, c := range []struct{ name, to, want string }{
		{"fresh import", spare, "SAME            tag Line.Spare"},
		{"init", `- { name: Line_Spare, role: input, init: true, logix: { program: "Line" } }`, "CHANGED         tag Line.Spare"},
		{"mark dropped", `- { name: Line_Spare, role: input, init: false }`, "CHANGED         routine Line/Logic"},
		{"description", `- { name: Line_Spare, role: input, init: false, logix: { program: "Line" }, desc: "added" }`, "EQUIVALENT-TEXT tag Line.Spare"},
		{"not recorded", ``, "its scope is not recorded"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if err := os.WriteFile(tf, []byte(strings.Replace(string(orig), spare, c.to, 1)), 0o644); err != nil {
				t.Fatal(err)
			}
			out, _ := diffAll(t, proj, up)
			if !strings.Contains(out, c.want) {
				t.Errorf("want %q:\n%s", c.want, out)
			}
			// The shared tag the FBD routine names keeps its value, radix,
			// access and description from the project: SAME throughout.
			if !strings.Contains(out, "SAME            tag Line.Shared") {
				t.Errorf("want Line.Shared SAME:\n%s", out)
			}
		})
	}
}

// With all-tags off, a controller tag only the FBD routine names (Flag) is
// one the ladder render does not declare and the FBD piece names only as
// context: REFUSED with the FBD routine's cause, never CHANGED. A
// controller tag the ladder routine names (Lamp) is still judged.
func TestLogixSplitProgramFBDOnlyControllerTagIsDeclared(t *testing.T) {
	up := splitUpload(t)
	proj := importOf(t, up)
	editFile(t, filepath.Join(proj, "nautilus.yaml"), func(s string) string {
		if !strings.Contains(s, "all-tags: true") {
			t.Fatalf("no all-tags in the manifest:\n%s", s)
		}
		return strings.Replace(s, "all-tags: true", "all-tags: false", 1)
	})
	out, _ := diffAll(t, proj, up)
	// The FBD routine's declarations (VAR_EXTERNAL Flag) render through the
	// whole-project export: the tag is declared and compared.
	if !strings.Contains(out, "SAME            tag Flag") {
		t.Errorf("want tag Flag SAME from the FBD declarations piece:\n%s", out)
	}
	if !strings.Contains(out, "SAME            tag Lamp") {
		t.Errorf("want tag Lamp judged SAME:\n%s", out)
	}
}

// `naut logix write` of one routine file of a recorded program is refused;
// a file of the same project that the record does not name is written.
func TestLogixSplitProgramFileIsNotWrittenAlone(t *testing.T) {
	proj := importOf(t, splitUpload(t))
	write := func(file string) (int, string) {
		var c int
		e, _ := captureStderr(t, func() int {
			captureStdout(t, func() int {
				c = runLogixWrite([]string{filepath.Join(proj, file), "-o", filepath.Join(t.TempDir(), "out.L5X")})
				return c
			})
			return c
		})
		return c, e
	}
	if c, e := write("Line_Ladder.ld"); c == 0 || !strings.Contains(e, "is routine Ladder of Logix program Line") {
		t.Errorf("a recorded routine's file was written alone: exit %d %s", c, e)
	}
	other := filepath.Join(proj, "Other.ld")
	if err := os.WriteFile(other, []byte("PROGRAM Other\nVAR_EXTERNAL Run : BOOL; Lamp : BOOL; END_VAR\nLD\n  RUNG r1\n    Run ( Lamp )\nEND_LD\nEND_PROGRAM\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if c, e := write("Other.ld"); c != 0 {
		t.Errorf("a file the record does not name should still be written: exit %d %s", c, e)
	}
}

// Run from inside the project, a relative path names the same recorded
// file: refused too, never written because it does not place under the
// project's absolute directory.
func TestLogixSplitProgramFileIsNotWrittenByARelativePath(t *testing.T) {
	proj := importOf(t, splitUpload(t))
	t.Chdir(proj)
	for _, file := range []string{"Line_Ladder.ld", "./Line_Ladder.ld", "Line_Calc.st", "Line_Manual.ld"} {
		var c int
		e, _ := captureStderr(t, func() int {
			captureStdout(t, func() int {
				c = runLogixWrite([]string{file, "-o", filepath.Join(t.TempDir(), "out.L5X")})
				return c
			})
			return c
		})
		if c == 0 || !strings.Contains(e, "of Logix program Line") {
			t.Errorf("%s from inside the project was written alone: exit %d %s", file, c, e)
		}
	}
}

// The record's drawing of the dispatcher (sheets, sheet-size, at:) is
// compared: an edit reads EQUIVALENT-TEXT, naming what differs, never SAME.
func TestLogixSplitProgramDispatcherDrawingIsCompared(t *testing.T) {
	up := splitUpload(t)
	proj := importOf(t, up)
	mf := filepath.Join(proj, "nautilus.yaml")
	orig, _ := os.ReadFile(mf)
	for _, c := range []struct{ name, from, to, detail string }{
		{"sheets", "{ sheets: 2,", "{ sheets: 3,", "3 sheet(s)"},
		{"sheet-size", `sheet-size: "Tabloid - 11 x 17 in"`, `sheet-size: "Letter - 8.5 x 11 in"`, "Letter - 8.5 x 11 in"},
		{"at", `file: "Line_Ladder.ld", at: { sheet: 1, x: 80, y: 40 }`, `file: "Line_Ladder.ld", at: { sheet: 1, x: 60, y: 90 }`, "jsr ladder at sheet 1 (60, 90)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if !strings.Contains(string(orig), c.from) {
				t.Fatalf("the manifest lacks %s:\n%s", c.from, orig)
			}
			if err := os.WriteFile(mf, []byte(strings.Replace(string(orig), c.from, c.to, 1)), 0o644); err != nil {
				t.Fatal(err)
			}
			out, _ := diffAll(t, proj, up)
			if !strings.Contains(out, "EQUIVALENT-TEXT routine Line/MainRoutine") || !strings.Contains(out, c.detail) {
				t.Errorf("want the main routine EQUIVALENT-TEXT naming %q:\n%s", c.detail, out)
			}
		})
	}
}

// A tag marked as a Logix program's (logix: { program: P }) in a project of
// several tasks and no record is refused by the diff: no record says which
// program P is (the record check in loadLogixProjectTask).
func TestLogixMarkWithoutARecordIsRefused(t *testing.T) {
	up := splitUpload(t)
	proj := importOf(t, up)
	editFile(t, filepath.Join(proj, "nautilus.yaml"), func(s string) string {
		at := strings.Index(s, "    programs:\n")
		if at < 0 {
			t.Fatalf("no programs: record:\n%s", s)
		}
		return s[:at] // the record is the target's last key
	})
	out, stderr, code := diffRun(t, proj, up)
	if code != 3 || !strings.Contains(out+stderr, "target.logix.programs") || !strings.Contains(out+stderr, "Line_Shared") {
		t.Errorf("diff exit %d, want the marked tag refused for want of a record:\n%s\n%s", code, out, stderr)
	}
}

// Two programs in one task, the second of <Programs> scheduled first: the
// import follows the schedule (the tasks: order is the run order), so a
// fresh import reads the same task back.
func TestLogixSplitProgramsFollowTheSchedule(t *testing.T) {
	up := splitUpload(t)
	editFile(t, up, func(s string) string {
		aux := `<Program Name="Aux" TestEdits="false" MainRoutineName="Main" Disabled="false" UseAsFolder="false">
<Tags/>
<Routines>
<Routine Name="Main" Type="RLL">
<RLLContent>
<Rung Number="0" Type="N">
<Text>
<![CDATA[XIC(Run)OTE(Flag);]]>
</Text>
</Rung>
</RLLContent>
</Routine>
</Routines>
</Program>
</Programs>`
		for _, need := range []string{"</Programs>", `<ScheduledProgram Name="Line"/>`} {
			if strings.Count(s, need) != 1 {
				t.Fatalf("the upload has %d %s", strings.Count(s, need), need)
			}
		}
		s = strings.Replace(s, "</Programs>", aux, 1)
		return strings.Replace(s, `<ScheduledProgram Name="Line"/>`, `<ScheduledProgram Name="Aux"/>`+"\n"+`<ScheduledProgram Name="Line"/>`, 1)
	})
	proj := importOf(t, up)
	m, _ := os.ReadFile(filepath.Join(proj, "nautilus.yaml"))
	aux, line := strings.Index(string(m), "  - program: Aux.ld"), strings.Index(string(m), "  - program: Line_Ladder.ld")
	if aux < 0 || line < 0 || aux > line {
		t.Errorf("want Aux's task before Line's:\n%s", m)
	}
	out, code := diffAll(t, proj, up)
	if code != 0 || !strings.Contains(out, "SAME            task MainTask") {
		t.Errorf("exit %d, want the task SAME:\n%s", code, out)
	}
}

// The FBD routine's cause covers the types and Add-On Instructions alone: a
// program tag deleted from the project reads as one, not REFUSED with it.
func TestLogixSplitProgramFBDCauseIsForTypesOnly(t *testing.T) {
	up := splitUpload(t)
	proj := importOf(t, up)
	editFile(t, filepath.Join(proj, "tags", "logix.yaml"), func(s string) string {
		spare := `- { name: Line_Spare, role: input, init: false, logix: { program: "Line" } }`
		if !strings.Contains(s, spare) {
			t.Fatalf("no %s:\n%s", spare, s)
		}
		return strings.Replace(s, spare, "", 1)
	})
	out, _ := diffAll(t, proj, up)
	if !strings.Contains(out, "CHANGED         tag Line.Spare") && !strings.Contains(out, "NOT-CARRIED     tag Line.Spare") {
		t.Errorf("a deleted program tag should read CHANGED or NOT-CARRIED:\n%s", out)
	}
}

// A timer two routines of a split program share (one runs it, one reads
// T1.DN) is one instance: the program's tag in the tag file, a global TON
// with its preset, named Line_T1 in each file's VAR_EXTERNAL. The import
// checks clean and reads SAME, preset included. A shared timer a RES makes
// a TONR is refused by name, never imported twice.
func TestLogixSplitProgramSharedTimer(t *testing.T) {
	up := splitUpload(t)
	manual := "<![CDATA[XIC(Run)OTE(Lamp);]]>"
	editFile(t, up, func(s string) string {
		if !strings.Contains(s, manual) {
			t.Fatalf("no %s in the upload", manual)
		}
		return strings.Replace(s, manual, "<![CDATA[XIC(T1.DN)OTE(Lamp);]]>", 1)
	})
	proj := importOf(t, up)
	files := map[string][]string{
		"Line_Ladder.ld":  {"Line_T1     : TON;", "Run Line_T1:TON(PT := T#5S)"},
		"Line_Manual.ld":  {"Line_T1 : TON;", "Line_T1.Q ( Lamp )"},
		"tags/logix.yaml": {`- { name: Line_T1, role: state, type: TON, init: { PT: 5000 }, logix: { program: "Line" } }`},
	}
	for f, wants := range files {
		b, _ := os.ReadFile(filepath.Join(proj, f))
		for _, w := range wants {
			if !strings.Contains(string(b), w) {
				t.Errorf("%s lacks %s:\n%s", f, w, b)
			}
		}
		if strings.Contains(string(b), "T1 : TON;\nEND_VAR") && strings.HasSuffix(f, ".ld") && strings.Contains(string(b), "VAR\n    T1") {
			t.Errorf("%s declares its own T1:\n%s", f, b)
		}
	}
	if out, code := capture(t, func() int { return runCheck([]string{proj}) }); code != 0 {
		t.Errorf("the import does not check (exit %d):\n%s", code, out)
	}
	out, code := diffAll(t, proj, up)
	if code != 0 || !strings.Contains(out, "SAME            tag Line.T1") {
		t.Errorf("exit %d, want every item SAME:\n%s", code, out)
	}

	// A RES on the shared timer: not a plain TON, refused by name.
	editFile(t, up, func(s string) string {
		return strings.Replace(s, "<![CDATA[XIC(T1.DN)OTE(Lamp);]]>", "<![CDATA[XIC(T1.DN)RES(T1);]]>", 1)
	})
	refused := importOf(t, up)
	b, _ := os.ReadFile(filepath.Join(refused, "Line_Manual.ld"))
	if !strings.Contains(string(b), "not imported") || strings.Contains(string(b), "T1 : TON") {
		t.Errorf("the RES rung should be kept as a comment, its timer undeclared:\n%s", b)
	}
	if !strings.Contains(string(b), "shared-instance") {
		t.Errorf("the file should say why (shared-instance):\n%s", b)
	}
}

// A controller tag the FBD routine declares, whose project value differs
// from the upload's, is REFUSED by line (an FBD routine write sends no
// controller-tag data; a whole-project write would differ), never CHANGED
// and never SAME.
func TestLogixSplitProgramFBDDeclaredTagDifferenceIsRefused(t *testing.T) {
	up := splitUpload(t)
	proj := importOf(t, up)
	editFile(t, filepath.Join(proj, "nautilus.yaml"), func(s string) string {
		return strings.Replace(s, "all-tags: true", "all-tags: false", 1)
	})
	tf := filepath.Join(proj, "tags", "logix.yaml")
	b, _ := os.ReadFile(tf)
	var out string
	for _, line := range strings.Split(string(b), "\n") {
		if strings.Contains(line, "name: Flag") {
			if strings.Contains(line, "init: false") {
				line = strings.Replace(line, "init: false", "init: true", 1)
			} else {
				line = strings.Replace(line, "init: true", "init: false", 1)
			}
		}
		out += line + "\n"
	}
	if out == string(b)+"\n" || !strings.Contains(string(b), "name: Flag") {
		t.Fatalf("no Flag init to flip in:\n%s", b)
	}
	if err := os.WriteFile(tf, []byte(out), 0o644); err != nil {
		t.Fatal(err)
	}
	got, _ := diffAll(t, proj, up)
	if !strings.Contains(got, "REFUSED         tag Flag") || !strings.Contains(got, "WOULD differ") || strings.Contains(got, "CHANGED         tag Flag") || strings.Contains(got, "SAME            tag Flag") {
		t.Errorf("want tag Flag REFUSED with the FBD write cause:\n%s", got)
	}
}

// A data type the upload has and nothing the project renders names is
// NOT-CARRIED (the writer sends a type only when something it sends uses
// it), end to end through the recorded-project diff (the named case is the
// unit test above).
func TestLogixSplitProgramUnusedUDTIsNotCarried(t *testing.T) {
	up := splitUpload(t)
	proj := importOf(t, up)
	editFile(t, up, func(s string) string {
		udt := `<DataType Name="Orphan" Family="NoFamily" Class="User"><Members><Member Name="m" DataType="DINT" Dimension="0" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/></Members></DataType>`
		if strings.Contains(s, "<DataTypes>") {
			return strings.Replace(s, "<DataTypes>", "<DataTypes>"+udt, 1)
		}
		return strings.Replace(s, "<Tags>", "<DataTypes>"+udt+"</DataTypes>\n<Tags>", 1)
	})
	out, code := diffAll(t, proj, up)
	if code != 3 || !strings.Contains(out, "NOT-CARRIED     udt Orphan") {
		t.Errorf("exit %d, want udt Orphan NOT-CARRIED:\n%s", code, out)
	}
}
