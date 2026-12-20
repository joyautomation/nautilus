package importer

import (
	"github.com/joyautomation/nautilus/logix/writer"
	"strings"
	"testing"
)

// A tag called TRUE or FALSE, in any case: Logix's structured text and FBD
// read the tag where nautilus reads the literal (measured on a controller:
// with the tag True at 0, `y := True` gave 0). A routine that names one by a
// bare name is not carried, and says which tag; a member of that name, a
// string and a comment name nothing; a ladder rung names the tag as an
// operand and comes in.

const trueFalseExport = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<RSLogix5000Content SchemaRevision="1.0" SoftwareRevision="38.01" TargetName="Mini" TargetType="Controller" ContainsContext="false" ExportDate="(pinned)">
<Controller Name="Mini" ProcessorType="1756-L85E" MajorRev="38" MinorRev="11">
<DataTypes>
<DataType Name="Flags" Family="NoFamily" Class="User"><Members>
<Member Name="True" DataType="BOOL" Dimension="0" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/>
</Members></DataType>
</DataTypes>
<AddOnInstructionDefinitions>
<AddOnInstructionDefinition Name="Gate" Revision="1.0" ExecutePrescan="false" ExecutePostscan="false" ExecuteEnableInFalse="false">
<Parameters>
<Parameter Name="EnableIn" TagType="Base" DataType="BOOL" Usage="Input" Radix="Decimal" Required="false" Visible="false" ExternalAccess="Read Only"/>
<Parameter Name="EnableOut" TagType="Base" DataType="BOOL" Usage="Output" Radix="Decimal" Required="false" Visible="false" ExternalAccess="Read Only"/>
<Parameter Name="Start" TagType="Base" DataType="BOOL" Usage="Input" Radix="Decimal" Required="false" Visible="true" ExternalAccess="Read/Write"/>
<Parameter Name="Run" TagType="Base" DataType="BOOL" Usage="Output" Radix="Decimal" Required="false" Visible="true" ExternalAccess="Read Only"/>
</Parameters>
<LocalTags>
<LocalTag Name="False" DataType="BOOL" Radix="Decimal" ExternalAccess="None">
<DefaultData Format="L5K"><![CDATA[0]]></DefaultData>
<DefaultData Format="Decorated"><DataValue DataType="BOOL" Radix="Decimal" Value="0"/></DefaultData>
</LocalTag>
</LocalTags>
<Routines>
@AOI@
</Routines>
</AddOnInstructionDefinition>
</AddOnInstructionDefinitions>
<Tags>
<Tag Name="True" TagType="Base" DataType="BOOL" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="Y" TagType="Base" DataType="BOOL" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="Fl" TagType="Base" DataType="Flags" Constant="false" ExternalAccess="Read/Write"/>
</Tags>
<Programs>
<Program Name="Prog" TestEdits="false" MainRoutineName="Main" Disabled="false" UseAsFolder="false">
<Tags>
<Tag Name="FALSE" TagType="Base" DataType="BOOL" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/>
</Tags>
<Routines>
<Routine Name="Main" Type="@TYPE@">
@BODY@
</Routine>
</Routines>
</Program>
</Programs>
<Tasks/>
</Controller>
</RSLogix5000Content>
`

func tfSTBody(lines ...string) string {
	var b strings.Builder
	b.WriteString("<STContent>")
	for i, l := range lines {
		b.WriteString(`<Line Number="` + string(rune('0'+i)) + `"><![CDATA[` + l + `]]></Line>`)
	}
	return b.String() + "</STContent>"
}

func tfFBDBody(operand string) string {
	return `<FBDContent SheetSize="Letter - 8.5 x 11 in" SheetOrientation="Landscape"><Sheet Number="1">` +
		`<IRef ID="0" X="100" Y="100" Operand="` + operand + `" HideDesc="false"/>` +
		`<ORef ID="1" X="300" Y="100" Operand="Y" HideDesc="false"/>` +
		`<Wire FromID="0" ToID="1"/></Sheet></FBDContent>`
}

func tfLadderBody(text string) string {
	return `<RLLContent><Rung Number="0" Type="N"><Text><![CDATA[` + text + `]]></Text></Rung></RLLContent>`
}

func TestARoutineNamingATagCalledTrueOrFalseIsNotCarried(t *testing.T) {
	for _, c := range []struct {
		name, typ, body string
		complete        bool
		tag             string // the tag the note names, "" for none
	}{
		{"ST, a controller tag", "ST", tfSTBody("Y := True;"), false, "True"},
		{"ST, upper case", "ST", tfSTBody("Y := TRUE;"), false, "TRUE"},
		{"ST, lower case", "ST", tfSTBody("IF true THEN Y := 1; END_IF;"), false, "true"},
		{"ST, a program tag", "ST", tfSTBody("Y := NOT False;"), false, "False"},
		{"ST, on a later line", "ST", tfSTBody("Y := 1;", "Fl.True := Y;", "Y := true;"), false, "true"},
		{"ST, a member", "ST", tfSTBody("Fl.True := Y;"), true, ""},
		{"ST, a comment and a string", "ST", tfSTBody("Y := 1; (* True *)", "// False"), true, ""},
		{"ST, no such name", "ST", tfSTBody("Y := 1;"), true, ""},
		{"FBD, a tag", "FBD", tfFBDBody("True"), false, "True"},
		{"FBD, a program tag", "FBD", tfFBDBody("false"), false, "false"},
		{"FBD, other tags", "FBD", tfFBDBody("Y"), true, ""},
		{"ladder, an operand", "RLL", tfLadderBody("XIC(True)OTE(Y);"), true, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			doc := strings.NewReplacer("@TYPE@", c.typ, "@BODY@", c.body, "@AOI@", `<Routine Name="Logic" Type="RLL"><RLLContent><Rung Number="0" Type="N"><Text><![CDATA[XIC(Start)OTE(Run);]]></Text></Rung></RLLContent></Routine>`).Replace(trueFalseExport)
			p := mustImport(t, []byte(doc))
			if len(p.RoutineResults) != 1 {
				t.Fatalf("%d routine results", len(p.RoutineResults))
			}
			r := p.RoutineResults[0]
			var said []string
			for _, n := range p.Notes {
				if n.Owner == "Prog/Main" && (n.Reason == "true-false-tag" || n.Reason == "fbd" && strings.Contains(n.Text, "is a tag, and")) {
					said = append(said, n.Text)
				}
			}
			if r.Complete != c.complete {
				t.Errorf("complete = %v, want %v (%v)", r.Complete, c.complete, r.Reasons)
			}
			if c.tag == "" && len(said) > 0 || c.tag != "" && (len(said) != 1 || !strings.Contains(said[0], c.tag+" is a tag, and ") || !strings.Contains(said[0], "not carried")) {
				t.Errorf("notes %q, want one about %q", said, c.tag)
			}
		})
	}
}

func TestAnAddOnInstructionBodyNamingATagCalledTrueOrFalseIsNotCarried(t *testing.T) {
	for _, c := range []struct {
		name, body string
		clean      bool
	}{
		{"ST, a local tag", `<Routine Name="Logic" Type="ST">` + tfSTBody("Run := Start AND False;") + `</Routine>`, false},
		{"FBD, a local tag", `<Routine Name="Logic" Type="FBD">` + tfFBDBody("False") + `</Routine>`, false},
		{"ST, a member of the name", `<Routine Name="Logic" Type="ST">` + tfSTBody("Run := Start;") + `</Routine>`, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			doc := strings.NewReplacer("@TYPE@", "RLL", "@BODY@", tfLadderBody("XIC(Y)OTE(Y);"), "@AOI@", c.body).Replace(trueFalseExport)
			p := mustImport(t, []byte(doc))
			said := 0
			for _, n := range p.Notes {
				if strings.HasPrefix(n.Owner, "AOI:") && strings.Contains(n.Text, "is a tag, and") {
					said++
				}
			}
			if (said == 0) != c.clean {
				t.Errorf("%d note(s) of a tag called False, want clean = %v; notes %+v", said, c.clean, p.Notes)
			}
		})
	}
}

// The literal is the literal when no tag has that name.
func TestTheLiteralWithNoTagOfThatNameIsCarried(t *testing.T) {
	doc := strings.NewReplacer("@TYPE@", "ST", "@BODY@", tfSTBody("Y := TRUE;", "IF Y = FALSE THEN Y := 1; END_IF;"), "@AOI@", "",
		`Name="True" TagType`, `Name="Tru" TagType`, `Name="FALSE" TagType`, `Name="Fals" TagType`, `<LocalTag Name="False"`, `<LocalTag Name="Loc"`).Replace(trueFalseExport)
	p := mustImport(t, []byte(doc))
	if r := p.RoutineResults[0]; !r.Complete {
		t.Errorf("not carried: %v", r.Reasons)
	}
	for _, n := range p.Notes {
		if n.Reason == "true-false-tag" {
			t.Errorf("note: %s", n.Text)
		}
	}
}

// A ladder rung that names the tag as an operand is kept as its Logix text
// (the self-check: nautilus would call the tag True_, and the writer gives
// that back as another name), so it goes back to the controller as it was,
// with no True_ declared and nothing to rename. A rung that cannot be kept
// so, and a tag the routine declares, come in as True_, with a note (once),
// and the write refuses that name until the tag is renamed.
func TestALadderRungNamingATagCalledTrueIsKeptAsLogixTextOrComesInAsTrueUnderscore(t *testing.T) {
	only := []string{`Name="FALSE" TagType`, `Name="Fals" TagType`, `<LocalTag Name="False"`, `<LocalTag Name="Loc"`}
	opts := writer.Options{Controller: "Mini", Program: "Prog"}
	t.Run("kept as Logix text", func(t *testing.T) {
		p := tfImport(t, "RLL", tfLadderBody("XIC(True)OTE(Y);"), "", only...)
		src := string(p.Files["Prog.ld"])
		if !strings.Contains(src, "@logix verbatim text: 'XIC(True)OTE(Y);'") || strings.Contains(src, "True_ :") {
			t.Fatalf("not kept as text, or True_ declared:\n%s", src)
		}
		if said := tfNotes(p, "Prog/Main", "true-false-tag-name"); len(said) != 0 {
			t.Errorf("a note about a name that does not come in: %q", said)
		}
		out, diags, err := writer.WriteRoutine("p.ld", src, opts)
		if err != nil || len(diags) > 0 || !strings.Contains(string(out), "XIC(True)OTE(Y);") {
			t.Errorf("the write does not send the rung as it was: %v %v", err, diags)
		}
	})
	t.Run("declared as True_", func(t *testing.T) {
		p := tfImport(t, "RLL", tfLadderBody("XIC(Y)MOV(True,Y);"), "", only...)
		if said := tfNotes(p, "Prog/Main", "true-false-tag-name"); len(said) != 1 || !strings.Contains(said[0], "tag True comes in as True_") || !strings.Contains(said[0], "refuses that name") {
			t.Errorf("the import says %q, want one note", said)
		}
		src := string(p.Files["Prog.ld"])
		if !strings.Contains(src, "True_") {
			t.Fatalf("no True_ in the ladder:\n%s", src)
		}
		// the writer refuses the name (the import's own source is marked not
		// deployable for the MOV of a BOOL, so the name is tried alone)
		_, diags, err := writer.WriteRoutine("p.ld", "PROGRAM Prog\nVAR_EXTERNAL\n  True_ : BOOL; Y : BOOL;\nEND_VAR\nLD\n  RUNG r0 True_ ( Y )\nEND_LD\nEND_PROGRAM\n", opts)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, d := range diags {
			found = found || strings.Contains(d.Message, "True_") && strings.Contains(d.Message, "TRUE")
		}
		if !found {
			t.Errorf("the writer does not refuse True_ by name: %v", diags)
		}
	})
}
