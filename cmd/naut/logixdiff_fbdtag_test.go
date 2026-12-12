package main

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/importer"
	"github.com/joyautomation/nautilus/logix/writer"
)

// An FBD program's own tag keeps ExternalAccess and Constant across the
// import and the write: the imported routine carries the pragma and the
// written routine has the upload's tag attributes. (The diff does not
// compare FBD programs yet, so this reads the written XML directly.)
func TestLogixFBDProgramTagAttrsRoundTrip(t *testing.T) {
	f, err := l5x.Parse([]byte(oneTaskFBD))
	if err != nil {
		t.Fatal(err)
	}
	p, err := importer.Import(f, importer.Options{})
	if err != nil {
		t.Fatal(err)
	}
	file := string(p.Files["Line.fbd"])
	const pragma = `@logix external-access: "Read Only", constant: true`
	if !strings.Contains(file, pragma) {
		t.Fatalf("the imported routine lacks the pragma; files %v:\n%s", func() (n []string) {
			for k := range p.Files {
				n = append(n, k)
			}
			return
		}(), file)
	}
	opts := writer.Options{Controller: "Mini", Program: "Line", Routine: "Logic"}
	out, diags, err := writer.WriteRoutine("Line.fbd", file, opts)
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	want := `<Tag Name="Level" TagType="Base" DataType="REAL" Radix="Float" Constant="true" ExternalAccess="Read Only">`
	if !strings.Contains(string(out), want) {
		t.Errorf("the written routine lacks %s:\n%s", want, out)
	}
	if !strings.Contains(string(out), `<Tag Name="Alarm" TagType="Base" DataType="BOOL" Constant="false" ExternalAccess="Read/Write"/>`) {
		t.Errorf("a plain tag changed:\n%s", out)
	}
	// A controller tag's Constant (the tag file's logix: key) is written too.
	copts := opts
	copts.LogixAttrs = map[string]writer.TagAttrs{"LevelHi": {Constant: true, ExternalAccess: "Read Only"}}
	cout, _, _ := writer.WriteRoutine("Line.fbd", file, copts)
	if !strings.Contains(string(cout), `<Tag Name="LevelHi" TagType="Base" DataType="REAL" Constant="true" ExternalAccess="Read Only"/>`) {
		t.Errorf("a controller Constant is not written:\n%s", cout)
	}
	// A pragma on a VAR the project moves to controller scope is an error:
	// one source per tag.
	opts.ControllerScoped = []string{"Level"}
	_, diags, _ = writer.WriteRoutine("Line.fbd", file, opts)
	found := false
	for _, d := range diags {
		found = found || strings.Contains(d.Message, "tag file's logix: key")
	}
	if !found {
		t.Errorf("a pragma on a controller-scoped VAR: want an error, got %v", diags)
	}
}

const oneTaskFBD = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<RSLogix5000Content SchemaRevision="1.0" SoftwareRevision="38.01" TargetName="Mini" TargetType="Controller" ContainsContext="false" ExportDate="(pinned)">
<Controller Name="Mini" ProcessorType="1756-L85E" MajorRev="38" MinorRev="11">
<DataTypes/>
<Tags>
<Tag Name="LevelHi" TagType="Base" DataType="REAL" Radix="Float" Constant="false" ExternalAccess="Read/Write">
<Data Format="L5K"><![CDATA[0.0]]></Data>
<Data Format="Decorated"><DataValue DataType="REAL" Radix="Float" Value="0.0"/></Data>
</Tag>
</Tags>
<Programs>
<Program Name="Line" TestEdits="false" MainRoutineName="Logic" Disabled="false" UseAsFolder="false">
<Tags>
<Tag Name="Level" TagType="Base" DataType="REAL" Radix="Float" Constant="true" ExternalAccess="Read Only">
<Data Format="L5K"><![CDATA[1.5]]></Data>
<Data Format="Decorated"><DataValue DataType="REAL" Radix="Float" Value="1.5"/></Data>
</Tag>
<Tag Name="Alarm" TagType="Base" DataType="BOOL" Radix="Decimal" Constant="false" ExternalAccess="Read/Write">
<Data Format="L5K"><![CDATA[0]]></Data>
<Data Format="Decorated"><DataValue DataType="BOOL" Radix="Decimal" Value="0"/></Data>
</Tag>
</Tags>
<Routines>
<Routine Name="Logic" Type="FBD">
<FBDContent SheetSize="Letter - 8.5 x 11 in" SheetOrientation="Landscape">
<Sheet Number="1">
<IRef ID="0" X="60" Y="100" Operand="Level" HideDesc="false"/>
<IRef ID="1" X="60" Y="200" Operand="LevelHi" HideDesc="false"/>
<ORef ID="10" X="700" Y="100" Operand="Alarm" HideDesc="false"/>
<Block Type="GT" ID="20" X="420" Y="100" Operand="GT_01" VisiblePins="SourceA SourceB Dest" HideDesc="false"/>
<Wire FromID="0" ToID="20" ToParam="SourceA"/>
<Wire FromID="1" ToID="20" ToParam="SourceB"/>
<Wire FromID="20" FromParam="Dest" ToID="10"/>
</Sheet>
</FBDContent>
</Routine>
</Routines>
</Program>
</Programs>
<Tasks>
<Task Name="MainTask" Type="CONTINUOUS" Priority="10" Watchdog="500" DisableUpdateOutputs="false" InhibitTask="false">
<ScheduledPrograms>
<ScheduledProgram Name="Line"/>
</ScheduledPrograms>
</Task>
</Tasks>
</Controller>
</RSLogix5000Content>
`

// A radix the writer cannot spell a value in (ASCII, a BOOL in Hex) is not
// carried on a program tag, and the import says so.
func TestLogixImportNotesAProgramTagRadixItDrops(t *testing.T) {
	doc := strings.Replace(oneTaskFBD, `DataType="REAL" Radix="Float" Constant="true" ExternalAccess="Read Only">
<Data Format="L5K"><![CDATA[1.5]]></Data>
<Data Format="Decorated"><DataValue DataType="REAL" Radix="Float" Value="1.5"/></Data>`, `DataType="DINT" Radix="ASCII" Constant="false" ExternalAccess="Read/Write">
<Data Format="L5K"><![CDATA[65]]></Data>
<Data Format="Decorated"><DataValue DataType="DINT" Radix="ASCII" Value="&apos;A&apos;"/></Data>`, 1)
	f, err := l5x.Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	p, err := importer.Import(f, importer.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range p.Notes {
		if n.Reason == "radix" && strings.Contains(n.Text, "Level") && strings.Contains(n.Text, "ASCII") {
			return
		}
	}
	t.Errorf("no radix note; notes: %+v", p.Notes)
}
