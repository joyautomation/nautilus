package importer

import (
	"strings"
	"testing"
)

// An Add-On Instruction's parameter and local tag keep their whole
// description, as a declaration's trailing comment, whatever the language of
// its logic; one a comment cannot hold keeps its first line, with a note.
func TestAOIParameterAndLocalKeepTheirWholeDescription(t *testing.T) {
	logics := map[string]string{
		"ST": `<Routine Name="Logic" Type="ST"><STContent><Line Number="0"><![CDATA[Used := Start;]]></Line><Line Number="1"><![CDATA[Run := Used OR Run;]]></Line></STContent></Routine>`,
		"FBD": `<Routine Name="Logic" Type="FBD"><FBDContent SheetSize="Letter - 8.5 x 11 in" SheetOrientation="Landscape"><Sheet Number="1">` +
			`<IRef ID="0" X="100" Y="100" Operand="Start" HideDesc="false"/><ORef ID="1" X="300" Y="100" Operand="Used" HideDesc="false"/>` +
			`<IRef ID="2" X="100" Y="200" Operand="Used" HideDesc="false"/><ORef ID="3" X="300" Y="200" Operand="Run" HideDesc="false"/>` +
			`<Wire FromID="0" ToID="1"/><Wire FromID="2" ToID="3"/></Sheet></FBDContent></Routine>`,
		"ladder": `<Routine Name="Logic" Type="RLL"><RLLContent><Rung Number="0" Type="N"><Text><![CDATA[XIC(Start)OTE(Used)XIC(Used)OTE(Run);]]></Text></Rung></RLLContent></Routine>`,
	}
	desc := func(s string) string { return "<Description><![CDATA[" + s + "]]></Description>" }
	for name, logic := range logics {
		t.Run(name, func(t *testing.T) {
			doc := strings.Replace(unusedLocalsAOI, "@LOGIC@", logic, 1)
			doc = strings.Replace(doc, `ExternalAccess="Read/Write"/>`, `ExternalAccess="Read/Write">`+desc("start it\nsecond line")+`</Parameter>`, 1)
			doc = strings.Replace(doc, `Name="Run" TagType="Base" DataType="BOOL" Usage="Output" Radix="Decimal" Required="false" Visible="true" ExternalAccess="Read Only"/>`, `Name="Run" TagType="Base" DataType="BOOL" Usage="Output" Radix="Decimal" Required="false" Visible="true" ExternalAccess="Read Only">`+desc("has *) in it\nsecond")+`</Parameter>`, 1)
			doc = strings.Replace(doc, `<LocalTag Name="Spare" DataType="BOOL" Radix="Decimal" ExternalAccess="None">`, `<LocalTag Name="Spare" DataType="BOOL" Radix="Decimal" ExternalAccess="None">`+desc("spare\nflag"), 1)
			p := mustImport(t, []byte(doc))
			var src string
			for f, b := range p.Files {
				if strings.HasPrefix(f, "lib/Pump.") {
					src = string(b)
				}
			}
			for _, want := range []string{
				"Start : BOOL; (* start it\n        second line *)",
				"Spare : BOOL := TRUE; (* spare\n        flag *)",
				"Run : BOOL; (* has * ) in it *)", // cut to its first line
			} {
				if !strings.Contains(src, want) {
					t.Errorf("the block lacks %q:\n%s", want, src)
				}
			}
			n := 0
			for _, note := range p.Notes {
				if strings.Contains(note.Text, "Run: its description cannot be a declaration's comment") {
					n++
				}
			}
			if n != 1 {
				t.Errorf("%d notes for the description a comment cannot hold, want one: %+v", n, p.Notes)
			}
		})
	}
}
