package diff

import (
	"strings"
	"testing"
)

const itemSumsDoc = `<?xml version="1.0" encoding="UTF-8"?>
<RSLogix5000Content TargetType="Controller" ContainsContext="false">
<Controller Name="C" ProcessorType="1756-L85E" MajorRev="38" MinorRev="11" LastModifiedDate="Mon Jan 01 00:00:00 2026">
<DataTypes/>
<Modules/>
<AddOnInstructionDefinitions>
<AddOnInstructionDefinition Name="Pulse" Revision="1.0" EditedDate="2026-01-01T00:00:00.000Z" EditedBy="a">
<Parameters/>
<LocalTags/>
<Routines>
<Routine Name="Logic" Type="RLL">
<RLLContent>
<Rung Number="0" Type="N">
<Text>
<![CDATA[XIC(Go)OTE(Q);]]>
</Text>
</Rung>
</RLLContent>
</Routine>
</Routines>
</AddOnInstructionDefinition>
</AddOnInstructionDefinitions>
<Tags>
<Tag Name="N" TagType="Base" DataType="DINT" Radix="Decimal" Constant="false" ExternalAccess="Read/Write">
<Description>
<![CDATA[a count]]>
</Description>
<Data Format="L5K">
<![CDATA[7]]>
</Data>
<Data Format="Decorated">
<DataValue DataType="DINT" Radix="Decimal" Value="7"/>
</Data>
</Tag>
<Tag Name="T" TagType="Base" DataType="TIMER" Constant="false" ExternalAccess="Read/Write">
<Data Format="L5K">
<![CDATA[[0,5000,0]]]>
</Data>
</Tag>
</Tags>
<Programs/>
<Tasks>
<Task Name="Main" Type="CONTINUOUS" Priority="10" Watchdog="500"/>
</Tasks>
</Controller>
</RSLogix5000Content>
`

// An item's fingerprint moves when somebody edits the item, whatever the
// edit, and with nothing else: not with values, not with edit stamps.
func TestItemSums(t *testing.T) {
	sums := func(doc string) map[string]string {
		t.Helper()
		rep, err := CompareXML([]byte(doc), []byte(doc), Options{IgnoreValues: true})
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, it := range rep.Items {
			if it.UploadSum != it.ProjectSum {
				t.Errorf("%s %s: one document, two fingerprints", it.Kind, it.Name)
			}
			out[it.Kind+" "+it.Name] = it.UploadSum
		}
		return out
	}
	was := sums(itemSumsDoc)
	for _, k := range []string{"controller C", "task Main", "tag N", "tag T", "aoi Pulse", "routine AOI:Pulse/Logic"} {
		if was[k] == "" {
			t.Errorf("%s has no fingerprint: %v", k, was)
		}
	}
	for _, c := range []struct{ from, to, moves string }{
		{`Value="7"`, `Value="8"`, ""},
		{"[CDATA[7]]", "[CDATA[8]]", ""},
		{"[0,5000,0]", "[-1073741824,5000,1234]", ""},
		{`EditedDate="2026-01-01`, `EditedDate="2026-02-02`, ""},
		{`EditedBy="a"`, `EditedBy="b"`, ""},
		{"Mon Jan 01 00:00:00 2026", "Tue Jan 02 00:00:00 2026", ""},
		{"a count", "the count", "tag N"},
		{`DataType="DINT" Radix="Decimal" Constant`, `DataType="DINT" Radix="Hex" Constant`, "tag N"},
		{`Radix="Decimal" Constant="false" ExternalAccess="Read/Write"`, `Radix="Decimal" Constant="false" ExternalAccess="Read/Write" OpcUaAccess="None"`, "tag N"},
		{"XIC(Go)", "XIO(Go)", "routine AOI:Pulse/Logic"},
		{`Revision="1.0"`, `Revision="1.1"`, "aoi Pulse"},
		{`Watchdog="500"`, `Watchdog="400"`, "task Main"},
		{`MajorRev="38"`, `MajorRev="37"`, "controller C"},
		{`Name="C" `, `Name="C" DataExchangeId="{1}" `, "controller C"},
	} {
		doc := strings.Replace(itemSumsDoc, c.from, c.to, 1)
		if doc == itemSumsDoc {
			t.Fatalf("no %q in the document", c.from)
		}
		var moved []string
		for k, s := range sums(doc) {
			if s != was[k] {
				moved = append(moved, k)
			}
		}
		if got := strings.Join(moved, ", "); got != c.moves {
			t.Errorf("%s to %s moves %q, want %q", c.from, c.to, got, c.moves)
		}
	}
	// What cannot be read, or what was compared with its values, has none.
	if rep, _ := CompareXML([]byte(itemSumsDoc), []byte(itemSumsDoc), Options{}); rep.Items[0].UploadSum != "" {
		t.Error("a fingerprint of a document with its values")
	}
	if s := sums(strings.Replace(itemSumsDoc, "XIC(Go)OTE(Q);", "XIC(Go", 1)); s["routine AOI:Pulse/Logic"] != "" {
		t.Error("a fingerprint of a rung nobody can read")
	}
}

// Logix Designer v38 writes these on every export (measured on a 5580).
// Their presence alone is no change and is said; any other value is one.
func TestStudioDefaultsAreNoChange(t *testing.T) {
	for _, c := range []struct{ item, from, to, says string }{
		{"tag N", `DataType="DINT" Radix="Decimal" Constant="false"`, `DataType="DINT" Radix="Decimal" Constant="false" OpcUaAccess="%"`, `OpcUaAccess="None"`},
		{"task Main", `Watchdog="500"`, `Watchdog="500" SynchronizeRedundancyDataDisabled="%"`, `SynchronizeRedundancyDataDisabled="false"`},
		{"controller C", "</Tasks>", "</Tasks>\n<OpcUaInfo EnabledPorts=\"%\"/>", "an empty OpcUaInfo"},
	} {
		off := map[string]string{"tag N": "None", "task Main": "false", "controller C": ""}[c.item]
		for value, want := range map[string]Verdict{off: EquivalentText, "true": Changed} {
			with := strings.Replace(itemSumsDoc, c.from, strings.Replace(c.to, "%", value, 1), 1)
			for side, docs := range map[string][2]string{"upload": {with, itemSumsDoc}, "project": {itemSumsDoc, with}} {
				rep, err := CompareXML([]byte(docs[0]), []byte(docs[1]), Options{})
				if err != nil {
					t.Fatal(err)
				}
				for _, it := range rep.Items {
					w, says := Same, ""
					if it.Kind+" "+it.Name == c.item {
						if w = want; w == EquivalentText {
							says = "only in the " + side + ": " + c.says + ","
						}
					}
					if it.Verdict != w || it.OnlyOff != (w == EquivalentText) || !strings.Contains(strings.Join(it.Details, "; "), says) {
						t.Errorf("%q in the %s: %s %s is %v (%v), want %v %q", value, side, it.Kind, it.Name, it.Verdict, it.Details, w, says)
					}
				}
			}
		}
		// On both sides it is the same item.
		both := strings.Replace(itemSumsDoc, c.from, strings.Replace(c.to, "%", off, 1), 1)
		rep, err := CompareXML([]byte(both), []byte(both), Options{})
		if err != nil || rep.ExitCode() != ExitSame || rep.Counts()[EquivalentText] != 0 {
			t.Errorf("%s on both sides: %+v (%v)", c.says, rep, err)
		}
	}
	// Beside a changed description, the item's text does differ.
	doc := strings.Replace(strings.Replace(itemSumsDoc, `Radix="Decimal" Constant="false"`, `Radix="Decimal" Constant="false" OpcUaAccess="None"`, 1), "a count", "the count", 1)
	doc = strings.Replace(doc, `Watchdog="500"/>`, `Watchdog="500" SynchronizeRedundancyDataDisabled="false"><Description>Runs all</Description></Task>`, 1)
	rep, err := CompareXML([]byte(doc), []byte(itemSumsDoc), Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range rep.Items {
		if (it.Name == "N" || it.Kind == "task") && (it.Verdict != EquivalentText || it.OnlyOff || len(it.Details) != 2) {
			t.Errorf("a description and what is off: %+v", it)
		}
	}
	// A project rendered in pieces is read the same way.
	on := strings.Replace(itemSumsDoc, `Radix="Decimal" Constant="false"`, `Radix="Decimal" Constant="false" OpcUaAccess="None"`, 1)
	rep, err = CompareRenders([]byte(itemSumsDoc), []Piece{{XML: []byte(on)}}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range rep.Items {
		if it.Name == "N" && (it.Verdict != EquivalentText || !it.OnlyOff) {
			t.Errorf("OpcUaAccess in a render: %+v", it)
		}
	}
}

// What two renders of the project say differently is no one thing to
// remember.
func TestItemSumsOfRendersThatDisagree(t *testing.T) {
	other := strings.Replace(itemSumsDoc, `DataType="DINT" Radix="Decimal" Constant="false"`, `DataType="DINT" Radix="Decimal" Constant="true"`, 1)
	rep, err := CompareRenders([]byte(itemSumsDoc), []Piece{{XML: []byte(itemSumsDoc)}, {XML: []byte(other)}}, Options{IgnoreValues: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range rep.Items {
		if it.Kind == "tag" && (it.ProjectSum == "") != (it.Name == "N") {
			t.Errorf("tag %s: %+v", it.Name, it)
		}
	}
}
