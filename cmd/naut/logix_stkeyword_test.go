package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const stKeywordL5X = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<RSLogix5000Content SchemaRevision="1.0" SoftwareRevision="38.01" TargetName="Mini" TargetType="Controller" ContainsContext="false" ExportDate="(pinned)">
<Controller Name="Mini" ProcessorType="1756-L85E" MajorRev="38" MinorRev="11">
<DataTypes>
<DataType Name="Box" Family="NoFamily" Class="User">
<Members>
<Member Name="To" DataType="DINT" Dimension="0" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/>
<Member Name="Id" DataType="DINT" Dimension="0" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/>
</Members>
</DataType>
</DataTypes>
<Tags>
<Tag Name="Constant" TagType="Base" DataType="Box" Constant="false" ExternalAccess="Read/Write">
<Data Format="Decorated">
<Structure DataType="Box">
<DataValueMember Name="To" DataType="DINT" Radix="Decimal" Value="3"/>
<DataValueMember Name="Id" DataType="DINT" Radix="Decimal" Value="0"/>
</Structure>
</Data>
</Tag>
<Tag Name="Type" TagType="Base" DataType="DINT" Radix="Decimal" Constant="false" ExternalAccess="Read/Write">
<Data Format="Decorated"><DataValue DataType="DINT" Radix="Decimal" Value="0"/></Data>
</Tag>
<Tag Name="Note" TagType="Base" DataType="STRING" Constant="false" ExternalAccess="Read/Write"/>
</Tags>
<Programs>
<Program Name="Main" TestEdits="false" MainRoutineName="Main" Disabled="false" UseAsFolder="false">
<Routines>
<Routine Name="Main" Type="ST">
<STContent>
<Line Number="0">
<![CDATA[// Type counts the To of Constant, as 'Type To'.]]>
</Line>
<Line Number="1">
<![CDATA[Type := Constant.To + Type; (* Constant.To *)]]>
</Line>
<Line Number="2">
<![CDATA[type := CONSTANT.to;]]>
</Line>
</STContent>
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

// A member named like an IEC keyword is spelled in an ST routine as its
// declaration is (Constant.To is Constant_.To_), a keyword in a comment is
// not respelled, and the write gives back the controller's text.
func TestLogixImportSpellsAKeywordMemberInST(t *testing.T) {
	dir := t.TempDir()
	up := filepath.Join(dir, "Mini.L5X")
	if err := os.WriteFile(up, []byte(stKeywordL5X), 0o644); err != nil {
		t.Fatal(err)
	}
	proj := importOf(t, up)
	src := readText(t, filepath.Join(proj, "Main.st"))
	for _, want := range []string{"// Type counts the To of Constant, as 'Type To'.", "(* Constant.To *)", "Type_ := Constant_.To_ + Type_;", "Type_ := Constant_.to_;"} {
		if !strings.Contains(src, want) {
			t.Errorf("the project's ST lacks %q:\n%s", want, src)
		}
	}
	if out, code := capture(t, func() int { return runCheck([]string{"--target", "logix", proj}) }); code != 0 {
		t.Errorf("naut check: exit %d\n%s", code, out)
	}
	back := filepath.Join(dir, "back.L5X")
	if out, code := capture(t, func() int { return runLogix([]string{"write", "-o", back, filepath.Join(proj, "Main.st")}) }); code != 0 {
		t.Fatalf("write: exit %d\n%s", code, out)
	}
	doc := readText(t, back)
	for _, want := range []string{"// Type counts the To of Constant, as 'Type To'.", "Type := Constant.To + Type; (* Constant.To *)", "Type := Constant.to;"} {
		if !strings.Contains(doc, want) {
			t.Errorf("the write lacks %q:\n%s", want, doc)
		}
	}
}
