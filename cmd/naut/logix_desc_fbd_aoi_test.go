package main

import (
	"regexp"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/importer"
	"github.com/joyautomation/nautilus/logix/writer"
)

// The description of an FBD program's own variable, and of an Add-On
// Instruction's parameter and local tag, is its declaration's trailing comment,
// every line of it, as a ladder or ST program's tag has it (logix_vardesc_test.go).

func cdataDesc(s string) string { return "\n<Description>\n<![CDATA[" + s + "]]>\n</Description>" }

// fbdDescDoc is oneTaskFBD with a description on the program tag Alarm.
func fbdDescDoc(desc string) string {
	const tag = `<Tag Name="Alarm" TagType="Base" DataType="BOOL" Radix="Decimal" Constant="false" ExternalAccess="Read/Write">`
	return strings.Replace(oneTaskFBD, tag, tag+cdataDesc(desc), 1)
}

// itemLines are the diff's lines for the items that match name, each with the
// line under it.
func itemLines(out string, name *regexp.Regexp) []string {
	var got []string
	lines := strings.Split(out, "\n")
	for i, l := range lines {
		if name.MatchString(l) {
			x := l
			if i+1 < len(lines) && strings.HasPrefix(lines[i+1], "    ") {
				x += " " + strings.TrimSpace(lines[i+1])
			}
			got = append(got, x)
		}
	}
	return got
}

func TestLogixFBDProgramTagDescriptionRoundTrips(t *testing.T) {
	alarm := regexp.MustCompile(`tag Line\.Alarm$`)
	for name, d := range map[string]string{
		"one line": "the alarm", "several lines": "first\nsecond\nthird", "blank line": "first\n\nthird",
		"quotes": `say "hi" & <b> 'x'`, "nested balanced": "a (* nested *) b\nand (* two\nlines *) more", "names itself": "Alarm is on\nAlarm again",
	} {
		d := d
		t.Run(name, func(t *testing.T) {
			proj, up, said := progScopeImport(t, fbdDescDoc(d))
			if strings.Contains(said, "its description cannot be") {
				t.Errorf("a note where the comment holds it:\n%s", said)
			}
			out, _ := diffAll(t, proj, up)
			got := itemLines(out, alarm)
			if len(got) != 1 || !strings.HasPrefix(got[0], "SAME") {
				t.Errorf("the tag's lines: %q\n%s", got, out)
			}
		})
	}
	// What a comment cannot hold keeps its first line, with one note, and is
	// text only.
	for name, d := range map[string]string{"unbalanced": "has *) in it\nmore", "at sign": "@ first\nsecond", "like a note": "the export's thing\nmore"} {
		d := d
		t.Run("cannot hold "+name, func(t *testing.T) {
			proj, up, said := progScopeImport(t, fbdDescDoc(d))
			if n := strings.Count(said, "Alarm: its description cannot be a declaration's comment"); n != 1 {
				t.Errorf("%d notes, want one:\n%s", n, said)
			}
			out, _ := diffAll(t, proj, up)
			for _, l := range itemLines(out, alarm) {
				if strings.HasPrefix(l, "CHANGED") || strings.HasPrefix(l, "REFUSED") {
					t.Errorf("a description alone must not be more than text: %s", l)
				}
			}
		})
	}
}

// Edited in the project, the description is the one written; deleted, none.
func TestLogixFBDProgramTagDescriptionEditedInTheProjectIsWritten(t *testing.T) {
	f, err := l5x.Parse([]byte(fbdDescDoc("old\ntext")))
	if err != nil {
		t.Fatal(err)
	}
	p, err := importer.Import(f, importer.Options{})
	if err != nil {
		t.Fatal(err)
	}
	src := string(p.Files["Line.fbd"])
	write := func(src string) string {
		out, diags, err := writer.WriteRoutine("Line.fbd", src, writer.Options{Controller: "Mini", Program: "Line", Routine: "Logic"})
		if err != nil || len(diags) > 0 {
			t.Fatal(err, diags)
		}
		return string(out)
	}
	edited := regexp.MustCompile(`(?s)\(\* old\n\s*text \*\)`).ReplaceAllString(src, "(* new text\n        over two lines *)")
	if edited == src {
		t.Fatalf("the import has no multi-line comment:\n%s", src)
	}
	if got := write(edited); !regexp.MustCompile(`<Tag Name="Alarm"[^>]*>\s*<Description>\s*<!\[CDATA\[new text\nover two lines\]\]>`).MatchString(got) {
		t.Errorf("the write lacks the edited description:\n%s", got)
	}
	gone := regexp.MustCompile(`(?s) \(\* new text.*?\*\)`).ReplaceAllString(edited, "")
	if got := write(gone); strings.Contains(got, "new text") {
		t.Errorf("the deleted description is still written")
	}
}

// aoiDescDoc is the Scaler Add-On Instruction of the unused-definitions
// export with a description on its parameters Raw and Out and on its local
// tag Gain, its logic ladder (logic ""), ST or FBD.
func aoiDescDoc(t *testing.T, logic string) string {
	t.Helper()
	s := readText(t, defsUpload)
	rep := func(old, new string) {
		if strings.Count(s, old) != 1 {
			t.Fatalf("the fixture holds %q %d times", old, strings.Count(s, old))
		}
		s = strings.Replace(s, old, new, 1)
	}
	rep(`<Parameter Name="Raw" TagType="Base" DataType="REAL" Usage="Input" Radix="Float" Required="true" Visible="true" ExternalAccess="Read/Write">`, `<Parameter Name="Raw" TagType="Base" DataType="REAL" Usage="Input" Radix="Float" Required="true" Visible="true" ExternalAccess="Read/Write">`+cdataDesc("the raw\nsecond line"))
	rep(`<Parameter Name="Out" TagType="Base" DataType="REAL" Usage="Output" Radix="Float" Required="false" Visible="true" ExternalAccess="Read Only">`, `<Parameter Name="Out" TagType="Base" DataType="REAL" Usage="Output" Radix="Float" Required="false" Visible="true" ExternalAccess="Read Only">`+cdataDesc("the out"))
	rep(`<LocalTag Name="Gain" DataType="REAL" Radix="Float" ExternalAccess="None">`, `<LocalTag Name="Gain" DataType="REAL" Radix="Float" ExternalAccess="None">`+cdataDesc("the gain\nsecond"))
	const body = `<Routine Name="Logic" Type="RLL">
<RLLContent>
<Rung Number="0" Type="N">
<Text>
<![CDATA[MUL(Raw,Gain,Out);]]>
</Text>
</Rung>
</RLLContent>`
	switch logic {
	case "ST":
		rep(body, `<Routine Name="Logic" Type="ST"><STContent><Line Number="0"><![CDATA[Out := Raw * Gain;]]></Line></STContent>`)
	case "FBD":
		rep(body, `<Routine Name="Logic" Type="FBD"><FBDContent SheetSize="Letter - 8.5 x 11 in" SheetOrientation="Landscape"><Sheet Number="1">`+
			`<IRef ID="0" X="100" Y="100" Operand="Raw" HideDesc="false"/><ORef ID="1" X="300" Y="100" Operand="Out" HideDesc="false"/><Wire FromID="0" ToID="1"/></Sheet></FBDContent>`)
	}
	return s
}

var scalerItems = regexp.MustCompile(`^\S+\s+(aoi Scaler|aoi-param Scaler\.\w+|tag AOI:Scaler\.\w+)$`)

func TestLogixAOIParameterAndLocalDescriptionRoundTrips(t *testing.T) {
	// (An FBD body is not one the write carries: logix/function-block.)
	for _, logic := range []string{"", "ST"} {
		logic := logic
		t.Run("logic "+logic, func(t *testing.T) {
			proj, up, _ := progScopeImport(t, aoiDescDoc(t, logic))
			out, _ := diffAll(t, proj, up)
			got := itemLines(out, scalerItems)
			if len(got) < 6 {
				t.Fatalf("only %d lines for Scaler:\n%s", len(got), out)
			}
			for _, l := range got {
				if !strings.HasPrefix(l, "SAME") {
					t.Errorf("Scaler differs: %s", l)
				}
			}
		})
	}
}

// A description a comment cannot hold keeps its first line, with a note, and
// differs in text only.
func TestLogixAOIParameterDescriptionACommentCannotHold(t *testing.T) {
	s := strings.Replace(aoiDescDoc(t, ""), "<![CDATA[the raw\nsecond line]]>", "<![CDATA[has *) in it\nsecond line]]>", 1)
	proj, up, said := progScopeImport(t, s)
	if n := strings.Count(said, "Raw: its description cannot be a declaration's comment"); n != 1 {
		t.Errorf("%d notes, want one:\n%s", n, said)
	}
	out, _ := diffAll(t, proj, up)
	for _, l := range itemLines(out, scalerItems) {
		if strings.HasPrefix(l, "CHANGED") || strings.HasPrefix(l, "REFUSED") {
			t.Errorf("a description alone must not be more than text: %s", l)
		}
	}
}

// Edited in the project, an Add-On Instruction's parameter description is the
// one written.
func TestLogixAOIParameterDescriptionEditedInTheProjectIsWritten(t *testing.T) {
	proj, _, _ := progScopeImport(t, aoiDescDoc(t, ""))
	editProject(t, proj, "lib/Scaler.ld", "(* the raw\n        second line *)", "(* the new raw *)")
	editProject(t, proj, "lib/Scaler.ld", "(* the gain\n        second *)", "")
	got, said, code := writeLine(t, proj)
	if code != 0 {
		t.Fatalf("write: %d\n%s", code, said)
	}
	el := element(t, got, "Scaler")
	if !regexp.MustCompile(`<Parameter Name="Raw"[^>]*>\s*<Description>\s*<!\[CDATA\[the new raw\]\]>`).MatchString(el) {
		t.Errorf("the write lacks the edited description:\n%s", el)
	}
	if strings.Contains(el, "the gain") {
		t.Errorf("the deleted description of the local is still written:\n%s", el)
	}
}
