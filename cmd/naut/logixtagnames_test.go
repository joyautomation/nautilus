package main

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The names Logix gets are the ones judged, not nautilus's for them.

// longTag is as long as a Logix name may be, so nautilus's name for it as
// program Line's tag, Line_<longTag>, is longer.
const longTag = "Conveyor_Discharge_Speed_Setpoint_Shift2"

// renamedUpload is splitUpload with its shared program tag, which a ladder
// and an ST routine use, under another name.
func renamedUpload(t *testing.T, name string) string {
	t.Helper()
	up := splitUpload(t)
	editFile(t, up, func(s string) string { return regexp.MustCompile(`\bShared\b`).ReplaceAllString(s, name) })
	return up
}

func TestLogixProgramTagNameIsJudgedAsTheControllerHasIt(t *testing.T) {
	if len(longTag) != 40 {
		t.Fatalf("longTag is %d characters, want 40", len(longTag))
	}
	// Line__Shared's underscores are no fault of the tag's, and neither is the
	// one after a keyword (Line_Retain_).
	for _, name := range []string{longTag, "_Shared", "Retain", "var"} {
		t.Run(name, func(t *testing.T) {
			up := renamedUpload(t, name)
			proj := importOf(t, up)
			if said, code := checkLogix(t, proj); code != 0 || strings.Contains(said, "logix/name") {
				t.Errorf("naut check: exit %d:\n%s", code, said)
			}
			out, code := diffAll(t, proj, up)
			for _, want := range []string{"SAME            tag Line." + name, "SAME            routine Line/Ladder", "SAME            routine Line/Calc"} {
				if code != 0 || !strings.Contains(out, want) {
					t.Errorf("exit %d, want %q:\n%s", code, want, out)
				}
			}
			editProject(t, proj, "Line_Ladder.ld", "3) ( Lamp )", "4) ( Lamp )")
			doc, said, code := ontoRun(t, proj, up)
			if code != 0 || !strings.Contains(string(doc), "GT("+name+",4)OTE(Lamp);") {
				t.Errorf("the write: exit %d:\n%s", code, said)
			}
		})
	}
}

// A name Logix would refuse is refused as Logix has it, by check and write,
// and so is one that is no program's tag.
func TestLogixNamesTooLongForLogix(t *testing.T) {
	const long = longTag + "x"
	for _, c := range []struct{ name, tag, attrs, want string }{
		{"a program's tag", "Line_" + long, `, logix: { program: "Line" }`, "Line_" + long + " (program Line's tag " + long + "): a Logix tag name is at most 40 characters, this one is 41"},
		{"underscores in a program's tag", "Line_A__B", `, logix: { program: "Line" }`, "Line_A__B (program Line's tag A__B): a Logix tag name cannot have consecutive or trailing underscores; rename it, e.g. Line_A_B"},
		{"a controller's tag", "Line_" + longTag, "", "Line_" + longTag + ": a Logix tag name is at most 40 characters, this one is 45"},
	} {
		t.Run(c.name, func(t *testing.T) {
			up := splitUpload(t)
			proj := importOf(t, up)
			editFile(t, filepath.Join(proj, "tags", "logix.yaml"), func(s string) string {
				return s + "- { name: " + c.tag + ", role: output, type: DINT, init: 0" + c.attrs + " }\n"
			})
			editProject(t, proj, "Line_Ladder.ld", "VAR_EXTERNAL\n", "VAR_EXTERNAL\n    "+c.tag+" : DINT;\n")
			if said, code := checkLogix(t, proj); code == 0 || !strings.Contains(said, c.want) {
				t.Errorf("naut check: exit %d, want %q:\n%s", code, c.want, said)
			}
			doc, said, code := ontoRun(t, proj, up)
			if code == 0 || doc != nil || !strings.Contains(said, c.want) {
				t.Errorf("the write: exit %d, want %q:\n%s", code, c.want, said)
			}
		})
	}
}

// A program called like a keyword: its files and tags are named after
// Return_ here, and nothing of that reaches the controller.
func TestLogixProgramNamedLikeAKeyword(t *testing.T) {
	up := renamedUpload(t, "Type")
	editFile(t, up, func(s string) string { return strings.ReplaceAll(s, `Name="Line"`, `Name="Return"`) })
	proj := importOf(t, up)
	if tags := readText(t, filepath.Join(proj, "tags", "logix.yaml")); !strings.Contains(tags, "name: Return__Type_,") {
		t.Fatalf("the import does not name the tag Return__Type_:\n%s", tags)
	}
	if said, code := checkLogix(t, proj); code != 0 {
		t.Errorf("naut check: exit %d:\n%s", code, said)
	}
	if out, code := diffAll(t, proj, up); code != 0 || !strings.Contains(out, "SAME            tag Return.Type") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	editProject(t, proj, "Return__Ladder.ld", "3) ( Lamp )", "4) ( Lamp )")
	if doc, said, code := ontoRun(t, proj, up); code != 0 || !strings.Contains(string(doc), "GT(Type,4)OTE(Lamp);") {
		t.Errorf("the write: exit %d:\n%s", code, said)
	}
}

// Two tags that are one on the controller are refused by check and by every
// write, at controller scope and inside one program's tags, whether or not a
// program names them.
func TestLogixTwoTagsOfOneControllerName(t *testing.T) {
	for _, c := range []struct{ name, tags, want string }{
		{"the controller's", "- { name: retain_, role: output, type: DINT, init: 0 }\n- { name: Retain, role: output, type: DINT, init: 7 }\n",
			"tags Retain and retain_ are both the controller's Retain: rename one of them, or remove it"},
		{"a program's", "- { name: Line_retain_, role: output, type: DINT, init: 0, logix: { program: \"Line\" } }\n- { name: Line_retain, role: output, type: DINT, init: 7, logix: { program: \"Line\" } }\n",
			"tags Line_retain and Line_retain_ are both the controller's program Line's tag retain"},
		{"two scopes, two tags", "- { name: retain_, role: output, type: DINT, init: 0 }\n- { name: Line_retain_, role: output, type: DINT, init: 7, logix: { program: \"Line\" } }\n", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			up := splitUpload(t)
			proj := importOf(t, up)
			editFile(t, filepath.Join(proj, "tags", "logix.yaml"), func(s string) string { return s + c.tags })
			said, code := checkLogix(t, proj)
			if (code != 0) != (c.want != "") || !strings.Contains(said, c.want) {
				t.Errorf("naut check: exit %d, want %q:\n%s", code, c.want, said)
			}
			editProject(t, proj, "Line_Ladder.ld", "3) ( Lamp )", "4) ( Lamp )")
			doc, said, code := ontoRun(t, proj, up)
			if (code != 0) != (c.want != "") || (doc == nil) != (c.want != "") || !strings.Contains(said, c.want) {
				t.Errorf("the write: exit %d, want %q:\n%s", code, c.want, said)
			}
		})
	}
}

// A VAR named like a keyword is the program's tag without the underscore, so
// it meets the program's own tag of that name.
func TestLogixVarMeetsTheProgramsTag(t *testing.T) {
	up := splitUpload(t)
	proj := importOf(t, up)
	editFile(t, filepath.Join(proj, "tags", "logix.yaml"), func(s string) string {
		return s + "- { name: Line_retain_, role: output, type: DINT, init: 0, logix: { program: \"Line\" } }\n"
	})
	editProject(t, proj, "Line_Ladder.ld", "VAR_EXTERNAL\n", "VAR\n    retain_ : DINT;\nEND_VAR\nVAR_EXTERNAL\n")
	const want = "Line_Ladder.ld declares VAR retain_, which tag Line_retain_ already gives the program"
	if said, code := checkLogix(t, proj); code == 0 || !strings.Contains(said, want) {
		t.Errorf("naut check: exit %d, want %q:\n%s", code, want, said)
	}
}

// A tag no program names that cannot be written is named by the write, not
// left out without a word, and the project can switch that off.
func TestLogixTagNotWritten(t *testing.T) {
	proj, _ := defsVariant(t, "<Tags/>\n<Programs>", "<Tags/>\n<Programs>")
	tags := "tags:\n  - { name: mod_, role: output, type: DINT, init: 0 }\n  - { name: Big, role: output, type: LINT, init: 0 }\n"
	editFile(t, filepath.Join(proj, "nautilus.yaml"), func(s string) string { return s + tags })
	doc, said, code := writeLine(t, proj)
	if code != 0 || doc == "" {
		t.Fatalf("exit %d:\n%s", code, said)
	}
	for _, want := range []string{"2 of the tag file's tags, named by no program, cannot be written", "Big: type LINT", "mod_: on the controller this would be called MOD", "[logix/tag-not-written]"} {
		if strings.Count(said, want) != 1 {
			t.Errorf("the write says %q %d times, want once:\n%s", want, strings.Count(said, want), said)
		}
	}
	editFile(t, filepath.Join(proj, "nautilus.yaml"), func(s string) string { return s + "check:\n  disable: [logix/tag-not-written]\n" })
	if _, said, code := writeLine(t, proj); code != 0 || strings.Contains(said, "Big") {
		t.Errorf("switched off, the write still says it (exit %d):\n%s", code, said)
	}
}

// A controller tag called like a keyword imports as one with any other name
// does: a timer is the program's instance and not a tag of the tag file too
// (which refused the whole project's write), an alias the logic reads is
// named for the driver stub, and a tag a program declares gets no note.
func TestLogixControllerTagNamedLikeAKeywordImportsLikeAnyOther(t *testing.T) {
	const timer = `<Tag Name="@timer" TagType="Base" DataType="TIMER" Constant="false" ExternalAccess="Read/Write">
<Data Format="L5K">
<![CDATA[[0,5000,0]]]>
</Data>
<Data Format="Decorated">
<Structure DataType="TIMER">
<DataValueMember Name="PRE" DataType="DINT" Radix="Decimal" Value="5000"/>
<DataValueMember Name="ACC" DataType="DINT" Radix="Decimal" Value="0"/>
<DataValueMember Name="EN" DataType="BOOL" Value="0"/>
<DataValueMember Name="TT" DataType="BOOL" Value="0"/>
<DataValueMember Name="DN" DataType="BOOL" Value="0"/>
</Structure>
</Data>
</Tag>
`
	const others = `<Tag Name="@alias" TagType="Alias" Radix="Decimal" AliasFor="Local:1:I.Data.0" ExternalAccess="Read/Write"/>
<Tag Name="@text" TagType="Base" DataType="Label" Constant="false" ExternalAccess="Read/Write">
<Data Format="Decorated">
<Structure DataType="Label">
<DataValueMember Name="On" DataType="BOOL" Value="0"/>
<StructureMember Name="Text" DataType="STRING">
<DataValueMember Name="LEN" DataType="DINT" Radix="Decimal" Value="3"/>
<DataValueMember Name="DATA" DataType="STRING" Radix="ASCII">
<![CDATA['Wet']]>
</DataValueMember>
</StructureMember>
</Structure>
</Data>
</Tag>
`
	const typ = `<DataType Name="Label" Family="NoFamily" Class="User">
<Members>
<Member Name="On" DataType="BOOL" Dimension="0" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/>
<Member Name="Text" DataType="STRING" Dimension="0" Radix="NullType" Hidden="false" ExternalAccess="Read/Write"/>
</Members>
</DataType>
</DataTypes>`
	// importAs is the upload with those tags under these names, imported: the
	// project, its upload, and what the import wrote and said, the names back
	// to the placeholders and runs of spaces to one.
	importAs := func(tags, rung string, names ...string) (proj, up string, got map[string]string) {
		t.Helper()
		var in, out []string
		for i, at := range []string{"@timer", "@alias", "@text"} {
			in, out = append(in, at, names[i]), append(out, names[i]+"_", at, names[i], at)
		}
		as, back := strings.NewReplacer(in...), strings.NewReplacer(out...)
		up = keptRecorded(t)
		editOnce(t, up, "</DataTypes>", typ)
		editOnce(t, up, `<Tag Name="Spare" `, as.Replace(tags)+`<Tag Name="Spare" `)
		editOnce(t, up, "XIC(Lamp)OTU(Lamp);", as.Replace(rung))
		proj = filepath.Join(t.TempDir(), "proj")
		said := ""
		errs, _ := captureStderr(t, func() int {
			code := 0
			said = captureStdout(t, func() int { code = runLogixImport([]string{"--project", proj, up}); return code })
			return code
		})
		got = map[string]string{"the import's report": strings.ReplaceAll(said+errs, proj, "")}
		for _, file := range []string{"tags/logix.yaml", "Line_Aux.ld", "nautilus.yaml"} {
			got[file] = readText(t, filepath.Join(proj, file))
		}
		for k, v := range got {
			got[k] = regexp.MustCompile(` +`).ReplaceAllString(back.Replace(v), " ")
		}
		return proj, up, got
	}
	alike := func(tags, rung string) {
		t.Helper()
		_, _, got := importAs(tags, rung, "Program", "Type", "Constant")
		_, _, want := importAs(tags, rung, "Progral", "Typf", "Constanu")
		for k := range want {
			if got[k] != want[k] {
				t.Errorf("%s:\n%s\nwith other names:\n%s", k, got[k], want[k])
			}
		}
	}
	const timed = "XIC(Lamp)TON(@timer,?,?);]]>\n</Text>\n</Rung>\n<Rung Number=\"1\" Type=\"N\">\n<Text>\n<![CDATA[XIC(@timer.DN)OTU(Lamp);"
	alike(timer, timed)
	alike(others, "XIC(@alias)XIC(@text.On)OTU(Lamp);")

	proj, up, _ := importAs(timer, timed, "Program", "", "")
	if d := keptManifest(t, proj); d.Tags["Spare"] == "" || d.Tags["Line.s1"] == "" {
		t.Errorf("the import keeps no tag data: %v", d.Tags)
	}
	if said, code := checkLogix(t, proj); code != 0 || strings.Contains(said, "Program") {
		t.Errorf("naut check: exit %d:\n%s", code, said)
	}
	out, code := diffAll(t, proj, up)
	for _, want := range []string{"SAME            routine Line/Aux", "SAME            tag Spare", "SAME            tag Line.s1", "SAME            tag Program"} {
		if code != 0 || !strings.Contains(out, want) {
			t.Errorf("exit %d, want %q:\n%s", code, want, out)
		}
	}
	editProject(t, proj, "Line_Aux.ld", "( R Line_Lamp )", "( S Line_Lamp )")
	if doc, said, code := ontoRun(t, proj, up); code != 0 || !strings.Contains(string(doc), "XIC(Program.DN)OTL(Lamp);") {
		t.Errorf("the write: exit %d:\n%s", code, said)
	}
}
