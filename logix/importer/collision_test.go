package importer

import (
	"strings"
	"testing"
)

// A program with more than one routine has its tags promoted to
// controller tags named <Program>_<Tag>. When the export already has a
// controller tag of that name, the two used to become one tag with no
// word said, and a write-back put both programs' data on it. The
// operand is refused by name instead, in ladder and in ST.
const collisionExport = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<RSLogix5000Content SchemaRevision="1.0" SoftwareRevision="38.01" TargetName="Tank" TargetType="Controller" ContainsContext="false" ExportDate="(pinned)">
<Controller Name="Tank" ProcessorType="1756-L85E" MajorRev="38" MinorRev="11">
<DataTypes/>
<AddOnInstructionDefinitions>
<AddOnInstructionDefinition Name="Pulse" Revision="1.0" ExecutePrescan="false" ExecutePostscan="false" ExecuteEnableInFalse="false">
<Parameters>
<Parameter Name="EnableIn" TagType="Base" DataType="BOOL" Usage="Input" Radix="Decimal" Required="false" Visible="false" ExternalAccess="Read Only"/>
<Parameter Name="EnableOut" TagType="Base" DataType="BOOL" Usage="Output" Radix="Decimal" Required="false" Visible="false" ExternalAccess="Read Only"/>
<Parameter Name="Q" TagType="Base" DataType="BOOL" Usage="Output" Radix="Decimal" Required="false" Visible="true" ExternalAccess="Read Only"/>
</Parameters>
<Routines>
<Routine Name="Logic" Type="RLL">
<RLLContent>
<Rung Number="0" Type="N">
<Text>
<![CDATA[OTE(Q);]]>
</Text>
</Rung>
</RLLContent>
</Routine>
</Routines>
</AddOnInstructionDefinition>
</AddOnInstructionDefinitions>
<Tags>
<Tag Name="Fill_Beat" TagType="Base" DataType="Pulse" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="Fill_Count" TagType="Base" DataType="DINT" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="Go" TagType="Base" DataType="BOOL" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/>
</Tags>
<Programs>
<Program Name="Fill" TestEdits="false" MainRoutineName="MainRoutine" Disabled="false" UseAsFolder="false">
<Tags>
<Tag Name="Count" TagType="Base" DataType="DINT" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="Steps" TagType="Base" DataType="DINT" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="Beat" TagType="Base" DataType="Pulse" Constant="false" ExternalAccess="Read/Write"/>
</Tags>
<Routines>
<Routine Name="MainRoutine" Type="RLL">
<RLLContent>
<Rung Number="0" Type="N">
<Text>
<![CDATA[XIC(Go)ADD(Count,1,Count);]]>
</Text>
</Rung>
<Rung Number="1" Type="N">
<Text>
<![CDATA[XIC(Go)ADD(Steps,1,Steps);]]>
</Text>
</Rung>
<Rung Number="2" Type="N">
<Text>
<![CDATA[Pulse(Beat);]]>
</Text>
</Rung>
</RLLContent>
</Routine>
<Routine Name="Calc" Type="ST">
<STContent>
<Line Number="0">
<![CDATA[Count := Count + 1;]]>
</Line>
</STContent>
</Routine>
</Routines>
</Program>
</Programs>
<Tasks>
<Task Name="MainTask" Type="PERIODIC" Rate="10" Priority="10" Watchdog="500">
<ScheduledPrograms>
<ScheduledProgram Name="Fill"/>
</ScheduledPrograms>
</Task>
</Tasks>
</Controller>
</RSLogix5000Content>
`

func TestPromotedNameCollidingWithAControllerTagIsRefused(t *testing.T) {
	p := mustImport(t, []byte(collisionExport))
	ld := string(p.Files["Fill_MainRoutine.ld"])
	if !strings.Contains(ld, "// not imported (collision") {
		t.Errorf("the rung on the colliding tag should be refused:\n%s", ld)
	}
	// The tag with no clash still promotes and imports.
	if !strings.Contains(ld, "Fill_Steps") {
		t.Errorf("Steps should come in as Fill_Steps:\n%s", ld)
	}
	// An AOI instance in the program collides the same way.
	if strings.Contains(ld, "Fill_Beat :") || !strings.Contains(ld, "// not imported (collision") || strings.Count(ld, "// not imported (collision") != 2 {
		t.Errorf("the AOI call on the colliding instance should be refused too:\n%s", ld)
	}
	if strings.Contains(ld, "Fill_Count :") {
		t.Errorf("the colliding name was declared:\n%s", ld)
	}
	st := string(p.Files["Fill_Calc.st"])
	if strings.Contains(st, "Fill_Count :") {
		t.Errorf("the ST routine declared the colliding name:\n%s", st)
	}
	if !strings.Contains(st, "NOT deployable") {
		t.Errorf("the ST routine should say it is incomplete:\n%s", st)
	}
	var noted int
	for _, n := range p.Notes {
		if n.Reason == "collision" && strings.Contains(n.Text+n.Why, "program tag Count becomes controller tag Fill_Count") {
			noted++
		}
	}
	if noted < 2 {
		t.Errorf("want a collision note for the ladder rung and the ST routine, got %d: %v", noted, p.Notes)
	}
	// The AOI's own Logic routine is complete; Fill's ladder routine is not.
	if p.Routines-p.Complete != 1 {
		t.Errorf("%d of %d ladder routines complete, want exactly one incomplete", p.Complete, p.Routines)
	}
	// The controller tag stays as it was: one tag, its own.
	if tags := string(p.Files["tags/logix.yaml"]); strings.Count(tags, "name: Fill_Count") != 1 {
		t.Errorf("tag file:\n%s", tags)
	}
}

// A MESSAGE tag in a multi-routine program collides the same way: the
// MSG rung is refused (through the operand lookup every MSG takes), never
// run on the controller tag of that name.
func TestPromotedMessageTagCollisionIsRefused(t *testing.T) {
	doc := string(msgL5X([]string{"Go:BOOL", "Main_Poll:DINT", "Line2:LineStatus"},
		[]string{"Poll|CIP Data Table Read|LineStatusRemote|Line2|2, 192.0.2.12|"},
		"XIC(Go)MSG(Poll);"))
	i := strings.Index(doc, `<Tag Name="Poll"`)
	j := strings.Index(doc[i:], "</Tag>\n") + i + len("</Tag>\n")
	poll := doc[i:j]
	doc = doc[:i] + doc[j:]
	doc = strings.Replace(doc, "<Tags/>", "<Tags>\n"+poll+"</Tags>", 1)
	doc = strings.Replace(doc, "</Routine>\n</Routines>", "</Routine>\n<Routine Name=\"Other\" Type=\"RLL\">\n<RLLContent>\n<Rung Number=\"0\" Type=\"N\">\n<Text>\n<![CDATA[XIC(Go)OTE(Go);]]>\n</Text>\n</Rung>\n</RLLContent>\n</Routine>\n</Routines>", 1)
	p := mustImport(t, []byte(doc))
	ld := string(p.Files["Main_MainRoutine.ld"])
	if !strings.Contains(ld, "// not imported (collision") {
		t.Errorf("the MSG on the colliding tag should be refused:\n%s", ld)

	}
}
