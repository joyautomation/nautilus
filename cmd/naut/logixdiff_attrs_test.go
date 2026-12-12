package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A tag's ExternalAccess and Radix come across the import (the tag file's
// logix: key) and are written back as they were: Read Only and None decide
// whether an HMI may write the tag, Hex is how Studio shows it. Without the
// carry the diff of the import against its own upload reads CHANGED on each.
func TestLogixImportCarriesExternalAccessAndRadix(t *testing.T) {
	doc := string(miniUploadForAttrs())
	for _, c := range []struct{ name, from, to string }{
		// The data is spelled in the tag's radix, as Studio exports it:
		// 16#0000_00ff under Hex, never a Hex tag with a Decimal value.
		{"Mask value", `<DataValue DataType="DINT" Radix="Decimal" Value="0"/></Data>
</Tag>
<Tag Name="Hidden"`, `<DataValue DataType="DINT" Radix="Hex" Value="16#0000_00ff"/></Data>
</Tag>
<Tag Name="Hidden"`},
		{"Level value", `<DataValue DataType="REAL" Radix="Float" Value="0.0"/>`, `<DataValue DataType="REAL" Radix="Exponential" Value="1.50000000e+000"/>`},
		{"Mask", `<Tag Name="Mask" TagType="Base" DataType="DINT" Constant="false" ExternalAccess="Read/Write">`, `<Tag Name="Mask" TagType="Base" DataType="DINT" Radix="Hex" Constant="false" ExternalAccess="Read Only">`},
		{"Hidden", `<Tag Name="Hidden" TagType="Base" DataType="BOOL" Constant="false" ExternalAccess="Read/Write">`, `<Tag Name="Hidden" TagType="Base" DataType="BOOL" Radix="Decimal" Constant="false" ExternalAccess="None">`},
		{"Level", `<Tag Name="Level" TagType="Base" DataType="REAL" Constant="false" ExternalAccess="Read/Write">`, `<Tag Name="Level" TagType="Base" DataType="REAL" Radix="Exponential" Constant="false" ExternalAccess="Read/Write">`},
	} {
		if !strings.Contains(doc, c.from) {
			t.Fatalf("fixture lacks %s", c.name)
		}
		doc = strings.Replace(doc, c.from, c.to, 1)
	}
	up := filepath.Join(t.TempDir(), "up.L5X")
	os.WriteFile(up, []byte(doc), 0o644)
	dir := filepath.Join(t.TempDir(), "proj")
	captureStdout(t, func() int { return runLogixImport([]string{"--project", dir, up}) })
	tags, _ := os.ReadFile(filepath.Join(dir, "tags", "logix.yaml"))
	for _, want := range []string{`external-access: "Read Only"`, `radix: "Hex"`, `external-access: "None"`, `radix: "Exponential"`} {
		if !strings.Contains(string(tags), want) {
			t.Errorf("tag file lacks %s:\n%s", want, tags)
		}
	}
	// A default is never written.
	if strings.Contains(string(tags), `"Read/Write"`) || strings.Contains(string(tags), `radix: "Decimal"`) {
		t.Errorf("a default was carried:\n%s", tags)
	}
	stdout, _, _ := diffRun(t, dir, up)
	for _, name := range []string{"Mask", "Hidden", "Level"} {
		if i := strings.Index(stdout, "tag "+name+"\n"); i >= 0 {
			t.Errorf("tag %s differs after the round trip:\n%s", name, stdout)
		}
	}
}

// miniUploadForAttrs is a one-task controller with three tags and one rung
// naming them.
func miniUploadForAttrs() []byte {
	return []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<RSLogix5000Content SchemaRevision="1.0" SoftwareRevision="38.01" TargetName="Mini" TargetType="Controller" ContainsContext="false" ExportDate="(pinned)">
<Controller Name="Mini" ProcessorType="1756-L85E" MajorRev="38" MinorRev="11">
<DataTypes/>
<Tags>
<Tag Name="Mask" TagType="Base" DataType="DINT" Constant="false" ExternalAccess="Read/Write">
<Data Format="Decorated"><DataValue DataType="DINT" Radix="Decimal" Value="0"/></Data>
</Tag>
<Tag Name="Hidden" TagType="Base" DataType="BOOL" Constant="false" ExternalAccess="Read/Write">
<Data Format="Decorated"><DataValue DataType="BOOL" Radix="Decimal" Value="0"/></Data>
</Tag>
<Tag Name="Level" TagType="Base" DataType="REAL" Constant="false" ExternalAccess="Read/Write">
<Data Format="Decorated"><DataValue DataType="REAL" Radix="Float" Value="0.0"/></Data>
</Tag>
</Tags>
<Programs>
<Program Name="Main" TestEdits="false" MainRoutineName="MainRoutine" Disabled="false" UseAsFolder="false">
<Tags/>
<Routines>
<Routine Name="MainRoutine" Type="RLL">
<RLLContent>
<Rung Number="0" Type="N"><Text><![CDATA[XIC(Hidden)MOVE(Mask,Mask);]]></Text></Rung>
</RLLContent>
</Routine>
</Routines>
</Program>
</Programs>
<Tasks>
<Task Name="MainTask" Type="PERIODIC" Rate="10" Priority="10" Watchdog="500">
<ScheduledPrograms>
<ScheduledProgram Name="Main"/>
</ScheduledPrograms>
</Task>
</Tasks>
</Controller>
</RSLogix5000Content>
`)
}

// A timer a program runs is a block instance in the project, not a tag in the
// tag file: its ExternalAccess still comes back (it rides on the manifest's
// controller-scoped entry), and the diff of the import against its upload
// finds the tag unchanged.
func TestLogixImportCarriesAMovedTimersExternalAccess(t *testing.T) {
	doc := string(miniUploadForAttrs())
	doc = strings.Replace(doc, "</Tags>\n<Programs>", `<Tag Name="T1" TagType="Base" DataType="TIMER" Constant="false" ExternalAccess="Read Only">
<Data Format="L5K"><![CDATA[[0,1000,0]]]></Data>
<Data Format="Decorated"><Structure DataType="TIMER"><DataValueMember Name="PRE" DataType="DINT" Radix="Decimal" Value="1000"/><DataValueMember Name="ACC" DataType="DINT" Radix="Decimal" Value="0"/><DataValueMember Name="EN" DataType="BOOL" Value="0"/><DataValueMember Name="TT" DataType="BOOL" Value="0"/><DataValueMember Name="DN" DataType="BOOL" Value="0"/></Structure></Data>
</Tag>
</Tags>
<Programs>`, 1)
	doc = strings.Replace(doc, "XIC(Hidden)MOVE(Mask,Mask);]]></Text></Rung>", "XIC(Hidden)MOVE(Mask,Mask);]]></Text></Rung>\n<Rung Number=\"1\" Type=\"N\"><Text><![CDATA[XIC(Hidden)TON(T1,?,?);]]></Text></Rung>", 1)
	up := filepath.Join(t.TempDir(), "up.L5X")
	os.WriteFile(up, []byte(doc), 0o644)
	dir := filepath.Join(t.TempDir(), "proj")
	captureStdout(t, func() int { return runLogixImport([]string{"--project", dir, up}) })
	m, _ := os.ReadFile(filepath.Join(dir, "nautilus.yaml"))
	if !strings.Contains(string(m), `name: T1, logix: { external-access: "Read Only" }`) {
		t.Fatalf("the moved timer's ExternalAccess is not carried:\n%s", m)
	}
	stdout, _, _ := diffRun(t, dir, up)
	if strings.Contains(stdout, "external access") {
		t.Errorf("an external access differs after the round trip:\n%s", stdout)
	}
}
