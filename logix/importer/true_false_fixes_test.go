package importer

import (
	"strings"
	"testing"
)

// tfImport imports trueFalseExport with the routine and the Add-On
// Instruction's body given, and a tag G of the block.
func tfImport(t *testing.T, typ, body, aoi string, repl ...string) *Project {
	t.Helper()
	const logic = `<Routine Name="Logic" Type="RLL"><RLLContent><Rung Number="0" Type="N"><Text><![CDATA[XIC(Start)OTE(Run);]]></Text></Rung></RLLContent></Routine>`
	if aoi == "" {
		aoi = logic
	}
	r := append([]string{"@TYPE@", typ, "@BODY@", body, "@AOI@", aoi,
		`<Tag Name="Y" TagType`, `<Tag Name="G" TagType="Base" DataType="Gate" Constant="false" ExternalAccess="Read/Write"/><Tag Name="Y" TagType`,
		`Required="false" Visible="true"`, `Required="true" Visible="true"`}, repl...)
	return mustImport(t, []byte(strings.NewReplacer(r...).Replace(trueFalseExport)))
}

func tfFile(p *Project, name string) string { return string(p.Files[name]) }

func tfNotes(p *Project, owner, reason string) []string {
	var out []string
	for _, n := range p.Notes {
		if n.Owner == owner && n.Reason == reason {
			out = append(out, n.Text)
		}
	}
	return out
}

// A BOOL's 1 and 0 the import spells TRUE and FALSE stay the literals, with a
// tag of that name in the controller's, the program's or the block's scope:
// the routine does not name the tag.
func TestABoolOneAndZeroStayTheLiteralBesideATagCalledTrueOrFalse(t *testing.T) {
	for _, c := range []struct{ name, typ, body, file, want string }{
		{"ST, 1 and 0", "ST", tfSTBody("Y := 1;", "Y := 0;"), "Prog.st", "Y := TRUE;\nY := FALSE;"},
		{"ST, a call's BOOL argument", "ST", tfSTBody("Gate(G,1,Y);"), "Prog.st", "G(Start := TRUE, Run => Y);"},
		// only the controller's tag True is in scope: with a block local or a
		// program tag so called too, the write refuses their names and the
		// self-check keeps the rung as its Logix text, which also goes back
		{"ladder, a call's BOOL argument", "RLL", tfLadderBody("XIC(Y)Gate(G,1,Y);"), "Prog.ld", "Y G:Gate(Start := TRUE, Run => Y)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := tfImport(t, c.typ, c.body, "", `Name="FALSE" TagType`, `Name="Fals" TagType`, `<LocalTag Name="False"`, `<LocalTag Name="Loc"`)
			text := tfFile(p, c.file)
			body := text[strings.LastIndex(text, "END_VAR"):] // the text that came in, not the declarations
			if !strings.Contains(body, c.want) {
				t.Errorf("no %q in\n%s", c.want, body)
			}
			if strings.Contains(body, "True_") || strings.Contains(body, "FALSE_") {
				t.Errorf("the literal came in as the tag:\n%s", body)
			}
			if !p.RoutineResults[0].Complete {
				t.Errorf("not carried: %v", p.RoutineResults[0].Reasons)
			}
		})
	}
	t.Run("a block's own local, in an ST body", func(t *testing.T) {
		p := tfImport(t, "RLL", tfLadderBody("XIC(Y)OTE(Y);"), `<Routine Name="Logic" Type="ST">`+tfSTBody("Run := 1;", "Run := 0;")+`</Routine>`)
		text := tfFile(p, "lib/Gate.st")
		if !strings.Contains(text, "Run := TRUE; Run := FALSE;") && !strings.Contains(text, "Run := TRUE;\nRun := FALSE;") || strings.Contains(text, "Run := False_") {
			t.Errorf("the block's body:\n%s", text)
		}
	})
}

// A rung's CPT or CMP text that names a BOOL tag called True stays as its
// Logix text: nautilus would read the literal.
func TestACptOrCmpNamingABoolTagCalledTrueStaysAsLogixText(t *testing.T) {
	for _, rung := range []string{"CPT(Y,True);", "CMP(True = Y)OTE(Y);"} {
		t.Run(rung, func(t *testing.T) {
			p := tfImport(t, "RLL", tfLadderBody(rung), "")
			text := tfFile(p, "Prog.ld")
			if !strings.Contains(text, "@logix verbatim text: '"+rung+"'") || strings.Contains(text, ":= TRUE") || strings.Contains(text, "EQ(TRUE") {
				t.Errorf("the rung did not stay as Logix text:\n%s", text)
			}
		})
	}
}

// The checks look at every spelling of a name: an index, a bit, a program's
// scope.
func TestARoutineNamingATagCalledTrueByIndexBitOrProgramIsNotCarried(t *testing.T) {
	for _, c := range []struct{ name, typ, body, tag string }{
		{"FBD, an index", "FBD", tfFBDBody("True[0]"), "True"},
		{"FBD, a bit", "FBD", tfFBDBody("True.3"), "True"},
		{"FBD, a program tag's bit", "FBD", tfFBDBody("FALSE.1"), "FALSE"},
		{"ST, a program's tag", "ST", tfSTBody(`Y := \Prog.FALSE;`), "FALSE"},
		{"ST, a controller tag by its program", "ST", tfSTBody(`Y := \Prog.True;`), "True"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := tfImport(t, c.typ, c.body, "")
			if p.RoutineResults[0].Complete {
				t.Errorf("carried: %v", p.RoutineResults[0].Reasons)
			}
			said := false
			for _, n := range p.Notes {
				said = said || n.Owner == "Prog/Main" && strings.Contains(n.Text, c.tag+" is a tag, and ") && strings.Contains(n.Text, "not carried")
			}
			if !said {
				t.Errorf("no note about %s: %+v", c.tag, p.Notes)
			}
		})
	}
}

// The note that a tag comes in as True_ or False_ is said for a program's tag
// and a block's local or parameter, in a body of any language, once a name.
func TestTheTrueUnderscoreNoteIsSaidForEveryScopeOnce(t *testing.T) {
	ladder := func(text string) string {
		return `<Routine Name="Logic" Type="RLL"><RLLContent><Rung Number="0" Type="N"><Text><![CDATA[` + text + `]]></Text></Rung><Rung Number="1" Type="N"><Text><![CDATA[` + text + `]]></Text></Rung></RLLContent></Routine>`
	}
	for _, c := range []struct{ name, owner, aoi, body, name2 string }{
		{"a program's tag FALSE", "Prog/Main", "", tfLadderBody("XIC(Y)MOV(FALSE,Y);"), "FALSE"},
		{"a program's tag, lower case", "Prog/Main", "", tfLadderBody("XIC(Y)MOV(false,Y);"), "FALSE"},
		{"a block's local, in a ladder body", "AOI:Gate", ladder("XIC(False)OTE(Run);"), tfLadderBody("XIC(Y)OTE(Y);"), "False"},
		{"a block's local, in an ST body", "AOI:Gate", `<Routine Name="Logic" Type="ST">` + tfSTBody("Run := Start;") + `</Routine>`, tfLadderBody("XIC(Y)OTE(Y);"), "False"},
		{"a block's local, in an FBD body", "AOI:Gate", `<Routine Name="Logic" Type="FBD">` + tfFBDBody("Y") + `</Routine>`, tfLadderBody("XIC(Y)OTE(Y);"), "False"},
		{"a block's parameter", "AOI:Gate", ladder("XIC(True)OTE(Run);"), tfLadderBody("XIC(Y)OTE(Y);"), "True"},
	} {
		t.Run(c.name, func(t *testing.T) {
			repl := []string{}
			if c.name2 == "True" {
				repl = []string{`Name="Start" TagType`, `Name="True" TagType`}
			}
			p := tfImport(t, "RLL", c.body, c.aoi, repl...)
			var said []string
			for _, n := range tfNotes(p, c.owner, "true-false-tag-name") {
				if strings.Contains(n, "tag "+c.name2+" comes in as "+c.name2+"_:") || strings.EqualFold(c.name2, "FALSE") && strings.Contains(n, "FALSE comes in as FALSE_") {
					said = append(said, n)
				}
			}
			if len(said) != 1 {
				t.Errorf("%d note(s) for %s at %s, want one: %q", len(said), c.name2, c.owner, tfNotes(p, c.owner, "true-false-tag-name"))
			}
		})
	}
}
