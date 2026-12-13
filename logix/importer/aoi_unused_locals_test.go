package importer

import (
	"regexp"
	"strings"
	"testing"
)

// unusedLocalsAOI is an Add-On Instruction whose Logic routine is @LOGIC@,
// with three local tags: Used, which the logic names, and Spare and Hold,
// which it does not.
const unusedLocalsAOI = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<RSLogix5000Content SchemaRevision="1.0" SoftwareRevision="38.01" TargetName="Mini" TargetType="Controller" ContainsContext="false" ExportDate="(pinned)">
<Controller Name="Mini" ProcessorType="1756-L85E" MajorRev="38" MinorRev="11">
<DataTypes/>
<AddOnInstructionDefinitions>
<AddOnInstructionDefinition Name="Pump" Revision="1.0" ExecutePrescan="false" ExecutePostscan="false" ExecuteEnableInFalse="false">
<Parameters>
<Parameter Name="EnableIn" TagType="Base" DataType="BOOL" Usage="Input" Radix="Decimal" Required="false" Visible="false" ExternalAccess="Read Only"/>
<Parameter Name="EnableOut" TagType="Base" DataType="BOOL" Usage="Output" Radix="Decimal" Required="false" Visible="false" ExternalAccess="Read Only"/>
<Parameter Name="Start" TagType="Base" DataType="BOOL" Usage="Input" Radix="Decimal" Required="false" Visible="true" ExternalAccess="Read/Write"/>
<Parameter Name="Run" TagType="Base" DataType="BOOL" Usage="Output" Radix="Decimal" Required="false" Visible="true" ExternalAccess="Read Only"/>
</Parameters>
<LocalTags>
<LocalTag Name="Used" DataType="BOOL" Radix="Decimal" ExternalAccess="None">
<DefaultData Format="L5K"><![CDATA[0]]></DefaultData>
<DefaultData Format="Decorated"><DataValue DataType="BOOL" Radix="Decimal" Value="0"/></DefaultData>
</LocalTag>
<LocalTag Name="Spare" DataType="BOOL" Radix="Decimal" ExternalAccess="None">
<DefaultData Format="L5K"><![CDATA[1]]></DefaultData>
<DefaultData Format="Decorated"><DataValue DataType="BOOL" Radix="Decimal" Value="1"/></DefaultData>
</LocalTag>
<LocalTag Name="Hold" DataType="DINT" Radix="Decimal" ExternalAccess="None">
<DefaultData Format="L5K"><![CDATA[0]]></DefaultData>
<DefaultData Format="Decorated"><DataValue DataType="DINT" Radix="Decimal" Value="0"/></DefaultData>
</LocalTag>
</LocalTags>
<Routines>
@LOGIC@
</Routines>
</AddOnInstructionDefinition>
</AddOnInstructionDefinitions>
<Tags/>
<Programs/>
<Tasks/>
</Controller>
</RSLogix5000Content>
`

// An ST or FBD Add-On Instruction's local tags its logic does not name
// are declared all the same, as a ladder one's are: they are part of every
// instance's data, and a write-back without them gives the instruction
// fewer locals than the controller has. The one the logic names is
// declared once.
func TestAOILocalsNoLogicNamesAreDeclared(t *testing.T) {
	for _, c := range []struct{ name, file, unit, logic string }{
		{"ST", "lib/Pump.st", "statement", `<Routine Name="Logic" Type="ST"><STContent>` +
			`<Line Number="0"><![CDATA[Used := Start;]]></Line>` +
			`<Line Number="1"><![CDATA[Run := Used OR Run;]]></Line>` +
			`</STContent></Routine>`},
		{"FBD", "lib/Pump.fbd", "block", `<Routine Name="Logic" Type="FBD"><FBDContent SheetSize="Letter - 8.5 x 11 in" SheetOrientation="Landscape"><Sheet Number="1">` +
			`<IRef ID="0" X="100" Y="100" Operand="Start" HideDesc="false"/>` +
			`<ORef ID="1" X="300" Y="100" Operand="Used" HideDesc="false"/>` +
			`<IRef ID="2" X="100" Y="200" Operand="Used" HideDesc="false"/>` +
			`<ORef ID="3" X="300" Y="200" Operand="Run" HideDesc="false"/>` +
			`<Wire FromID="0" ToID="1"/><Wire FromID="2" ToID="3"/>` +
			`</Sheet></FBDContent></Routine>`},
	} {
		p := mustImport(t, []byte(strings.Replace(unusedLocalsAOI, "@LOGIC@", c.logic, 1)))
		raw, ok := p.Files[c.file]
		src := string(raw)
		if !ok {
			var names []string
			for f := range p.Files {
				names = append(names, f)
			}
			t.Fatalf("%s: no %s in %v", c.name, c.file, names)
		}
		for _, want := range []string{`Spare\s*: BOOL := TRUE;`, `Hold\s*: DINT;`} {
			if !regexp.MustCompile(want).MatchString(src) {
				t.Errorf("%s: %s lacks %s:\n%s", c.name, c.file, want, src)
			}
		}
		if n := len(regexp.MustCompile(`\bUsed\s*: BOOL`).FindAllString(src, -1)); n != 1 {
			t.Errorf("%s: Used declared %d times:\n%s", c.name, n, src)
		}

		// One whose type nautilus cannot declare is noted, naming what in
		// the logic would have named it.
		big := `<LocalTag Name="Big" DataType="AB:1756_IF8:I:0" ExternalAccess="None"/>`
		p = mustImport(t, []byte(strings.Replace(strings.Replace(unusedLocalsAOI, "@LOGIC@", c.logic, 1), "</LocalTags>", big+"</LocalTags>", 1)))
		var notes []string
		for _, n := range p.Notes {
			notes = append(notes, n.Text)
		}
		if want := "Big (AB:1756_IF8:I:0): no " + c.unit + " names it"; !strings.Contains(strings.Join(notes, "\n"), want) {
			t.Errorf("%s: no note %q in %q", c.name, want, notes)
		}
	}
}
