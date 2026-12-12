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
