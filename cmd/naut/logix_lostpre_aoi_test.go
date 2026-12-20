package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An Add-On Instruction's local TIMER or array of them is carried by the call
// that runs it, as a program's is; what no call runs starts each instance at 0,
// and the import says so.
func TestLogixImportNotesTheAOILocalTimerPresetsNothingCarries(t *testing.T) {
	tm := func(pre int) string {
		return lostTimerEl("TIMER", pre, 0)
	}
	src := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<RSLogix5000Content SchemaRevision="1.0" SoftwareRevision="38.01" TargetName="Mini" TargetType="Controller" ContainsContext="false" ExportDate="(pinned)">
<Controller Name="Mini" ProcessorType="1756-L85E" MajorRev="38" MinorRev="11">
<DataTypes/>
<AddOnInstructionDefinitions>
<AddOnInstructionDefinition Name="Hold" Revision="1.0" ExecutePrescan="false" ExecutePostscan="false" ExecuteEnableInFalse="false">
<Parameters>
<Parameter Name="EnableIn" TagType="Base" DataType="BOOL" Usage="Input" Radix="Decimal" Required="false" Visible="false" ExternalAccess="Read Only"/>
<Parameter Name="EnableOut" TagType="Base" DataType="BOOL" Usage="Output" Radix="Decimal" Required="false" Visible="false" ExternalAccess="Read Only"/>
<Parameter Name="Go" TagType="Base" DataType="BOOL" Usage="Input" Radix="Decimal" Required="true" Visible="true" ExternalAccess="Read/Write"/>
<Parameter Name="Done" TagType="Base" DataType="BOOL" Usage="Output" Radix="Decimal" Required="false" Visible="true" ExternalAccess="Read Only"/>
</Parameters>
<LocalTags>
<LocalTag Name="Tl" DataType="TIMER" ExternalAccess="None">
<DefaultData Format="Decorated">` + tm(5000) + `</DefaultData>
</LocalTag>
<LocalTag Name="Tu" DataType="TIMER" ExternalAccess="None">
<DefaultData Format="Decorated">` + tm(700) + `</DefaultData>
</LocalTag>
<LocalTag Name="Ta" DataType="TIMER" Dimensions="2" ExternalAccess="None">
<DefaultData Format="Decorated"><Array DataType="TIMER" Dimensions="2"><Element Index="[0]">` + tm(100) + `</Element><Element Index="[1]">` + tm(200) + `</Element></Array></DefaultData>
</LocalTag>
</LocalTags>
<Routines>
<Routine Name="Logic" Type="RLL">
<RLLContent>
<Rung Number="0" Type="N"><Text><![CDATA[XIC(Go)TON(Tl,?,?)TON(Ta[0],?,?);]]></Text></Rung>
<Rung Number="1" Type="N"><Text><![CDATA[XIC(Tu.DN)OTE(Done);]]></Text></Rung>
</RLLContent>
</Routine>
</Routines>
</AddOnInstructionDefinition>
</AddOnInstructionDefinitions>
<Tags>
<Tag Name="go" TagType="Base" DataType="BOOL" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"><Data Format="Decorated"><DataValue DataType="BOOL" Radix="Decimal" Value="1"/></Data></Tag>
<Tag Name="dn" TagType="Base" DataType="BOOL" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"><Data Format="Decorated"><DataValue DataType="BOOL" Radix="Decimal" Value="0"/></Data></Tag>
<Tag Name="Hl" TagType="Base" DataType="Hold" Constant="false" ExternalAccess="Read/Write"><Data Format="Decorated"><Structure DataType="Hold"><DataValueMember Name="EnableIn" DataType="BOOL" Value="1"/><DataValueMember Name="EnableOut" DataType="BOOL" Value="1"/><DataValueMember Name="Go" DataType="BOOL" Value="0"/><DataValueMember Name="Done" DataType="BOOL" Value="0"/></Structure></Data></Tag>
</Tags>
<Programs>
<Program Name="Main" TestEdits="false" MainRoutineName="MainRoutine" Disabled="false" UseAsFolder="false">
<Tags/>
<Routines>
<Routine Name="MainRoutine" Type="RLL">
<RLLContent>
<Rung Number="0" Type="N"><Text><![CDATA[Hold(Hl,go,dn);]]></Text></Rung>
</RLLContent>
</Routine>
</Routines>
</Program>
</Programs>
<Tasks>
<Task Name="MainTask" Type="PERIODIC" Rate="10" Priority="10" Watchdog="500">
<ScheduledPrograms><ScheduledProgram Name="Main"/></ScheduledPrograms>
</Task>
</Tasks>
</Controller>
</RSLogix5000Content>
`
	dir := t.TempDir()
	up := filepath.Join(dir, "Mini.L5X")
	if err := os.WriteFile(up, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	said, _ := capture(t, func() int { return runLogix([]string{"import", "--project", filepath.Join(dir, "mini"), up}) })
	for _, want := range []string{
		"Hold: init: Tu (TIMER): the export's PRE=700 (no TON, TOF or CTU runs it) is not carried, so each new instance starts with 0",
		"Hold: init: Ta (TIMER[2]): the export's PRE[1]=200 (no TON, TOF or CTU runs that element) is not carried, so each new instance starts with 0",
	} {
		if !strings.Contains(said, want) {
			t.Errorf("the import does not say %q:\n%s", want, said)
		}
	}
	if strings.Contains(said, "Tl (TIMER)") || strings.Count(said, "is not carried, so each new instance") != 2 {
		t.Errorf("Tl is run by a TON and loses nothing:\n%s", said)
	}
}
