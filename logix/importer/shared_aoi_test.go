package importer

import (
	"strings"
	"testing"
)

// An Add-On Instruction instance one routine calls and others read is
// one instance in Logix. The import makes a program per routine, and a
// nautilus instance belongs to one program: each reading routine used to
// declare a copy of its own that never ran, and read its zero outputs.
// Every routine naming a shared instance now leaves those rungs out (or,
// verbatim ST, is incomplete) and says why.
const sharedAOIExport = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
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
<Tag Name="Lamp" TagType="Base" DataType="BOOL" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="Alone" TagType="Base" DataType="Pulse" Constant="false" ExternalAccess="Read/Write"/>
</Tags>
<Programs>
<Program Name="Fill" TestEdits="false" MainRoutineName="Caller" Disabled="false" UseAsFolder="false">
<Tags>
<Tag Name="Beat" TagType="Base" DataType="Pulse" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="Seen" TagType="Base" DataType="BOOL" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="Only" TagType="Base" DataType="Pulse" Constant="false" ExternalAccess="Read/Write"/>
</Tags>
<Routines>
<Routine Name="Caller" Type="RLL">
<RLLContent>
<Rung Number="0" Type="N">
<Text>
<![CDATA[Pulse(Beat);]]>
</Text>
</Rung>
<Rung Number="1" Type="N">
<Text>
<![CDATA[Pulse(Alone);]]>
</Text>
</Rung>
<Rung Number="2" Type="N">
<Text>
<![CDATA[Pulse(Only);]]>
</Text>
</Rung>
</RLLContent>
</Routine>
<Routine Name="Reader" Type="RLL">
<RLLContent>
<Rung Number="0" Type="N">
<Text>
<![CDATA[XIC(Beat.Q)OTE(Lamp);]]>
</Text>
</Rung>
</RLLContent>
</Routine>
<Routine Name="Calc" Type="ST">
<STContent>
<Line Number="0">
<![CDATA[Seen := Beat.Q;]]>
</Line>
</STContent>
</Routine>
</Routines>
</Program>
<Program Name="Drain" TestEdits="false" MainRoutineName="Main" Disabled="false" UseAsFolder="false">
<Tags>
<Tag Name="Only" TagType="Base" DataType="Pulse" Constant="false" ExternalAccess="Read/Write"/>
</Tags>
<Routines>
<Routine Name="Main" Type="RLL">
<RLLContent>
<Rung Number="0" Type="N">
<Text>
<![CDATA[Pulse(Only);]]>
</Text>
</Rung>
</RLLContent>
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

func TestSharedAOIInstanceIsRefused(t *testing.T) {
	p := mustImport(t, []byte(sharedAOIExport))
	caller, reader, calc := string(p.Files["Fill_Caller.ld"]), string(p.Files["Fill_Reader.ld"]), string(p.Files["Fill_Calc.st"])
	// The call and both reads of Beat are left out, each saying why.
	if !strings.Contains(caller, "// not imported (shared-instance") || !strings.Contains(reader, "// not imported (shared-instance") {
		t.Errorf("the rungs on the shared instance should be refused:\n%s\n%s", caller, reader)
	}
	if strings.Contains(reader, "Beat : Pulse") || strings.Contains(calc, "Beat : Pulse") {
		t.Errorf("a reading routine declared its own copy of the instance")
	}
	if !strings.Contains(calc, "NOT deployable") {
		t.Errorf("the ST routine naming the shared instance should be incomplete:\n%s", calc)
	}
	// Another program's program tag of the same name is its own tag: Fill's
	// Only is named by Fill's Caller alone.
	if strings.Contains(caller, "not imported (shared-instance") && strings.Contains(caller, "Pulse(Only)") {
		t.Errorf("Fill's Only is not shared (Drain's Only is another tag):\n%s", caller)
	}
	// An instance only one routine names is carried as before.
	if !strings.Contains(caller, "Alone:Pulse") && !strings.Contains(caller, "Alone : Pulse") {
		t.Errorf("an unshared instance should still be imported:\n%s", caller)
	}
	n := 0
	for _, note := range p.Notes {
		if note.Reason == "shared-instance" && strings.Contains(note.Text+note.Why, "Beat is an Add-On Instruction instance other routines also use") {
			n++
		}
	}
	if n < 3 {
		t.Errorf("want a shared-instance note per routine naming Beat, got %d: %v", n, p.Notes)
	}
}
