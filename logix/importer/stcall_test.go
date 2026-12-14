package importer

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/writer"
)

// An ST routine calling an Add-On Instruction in the Logix form imports as
// an instance call and writes back as the same text (stcall.go).

func stCallExport(lines []string) []byte {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<RSLogix5000Content SchemaRevision="1.0" SoftwareRevision="38.01" TargetName="Tank" TargetType="Controller" ContainsContext="false" ExportDate="(pinned)">
<Controller Name="Tank" ProcessorType="1756-L85E" MajorRev="38" MinorRev="11">
<DataTypes/>
<AddOnInstructionDefinitions>
<AddOnInstructionDefinition Name="Pump" Revision="1.0" ExecutePrescan="false" ExecutePostscan="false" ExecuteEnableInFalse="false">
<Parameters>
<Parameter Name="EnableIn" TagType="Base" DataType="BOOL" Usage="Input" Radix="Decimal" Required="false" Visible="false" ExternalAccess="Read Only"/>
<Parameter Name="EnableOut" TagType="Base" DataType="BOOL" Usage="Output" Radix="Decimal" Required="false" Visible="false" ExternalAccess="Read Only"/>
<Parameter Name="Dial" TagType="Base" DataType="REAL" Usage="Input" Radix="Float" Required="false" Visible="false" ExternalAccess="Read/Write"/>
<Parameter Name="Start" TagType="Base" DataType="BOOL" Usage="Input" Radix="Decimal" Required="true" Visible="true" ExternalAccess="Read/Write"/>
<Parameter Name="Speed" TagType="Base" DataType="REAL" Usage="Input" Radix="Float" Required="true" Visible="true" ExternalAccess="Read/Write"/>
<Parameter Name="Count" TagType="Base" DataType="DINT" Dimensions="4" Usage="InOut" Radix="Decimal" Required="true" Visible="true"/>
<Parameter Name="Total" TagType="Base" DataType="DINT" Usage="Output" Radix="Decimal" Required="true" Visible="true" ExternalAccess="Read Only"/>
<Parameter Name="Running" TagType="Base" DataType="BOOL" Usage="Output" Radix="Decimal" Required="false" Visible="true" ExternalAccess="Read Only"/>
</Parameters>
<Routines>
<Routine Name="Logic" Type="ST">
<STContent>
<Line Number="0"><![CDATA[Running := Start;]]></Line>
<Line Number="1"><![CDATA[Count[0] := Count[0] + 1;]]></Line>
<Line Number="2"><![CDATA[Total := Count[0];]]></Line>
</STContent>
</Routine>
</Routines>
</AddOnInstructionDefinition>
</AddOnInstructionDefinitions>
<Tags>
<Tag Name="Cmd" TagType="Base" DataType="BOOL" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="Sp" TagType="Base" DataType="REAL" Radix="Float" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="Hits" TagType="Base" DataType="DINT" Dimensions="4" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="Sps" TagType="Base" DataType="REAL[4]" Radix="Float" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="Tot" TagType="Base" DataType="DINT" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="Idx" TagType="Base" DataType="DINT" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="Other" TagType="Base" DataType="DINT" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/>
</Tags>
<Programs>
<Program Name="Fill" TestEdits="false" MainRoutineName="Main" Disabled="false" UseAsFolder="false">
<Tags>
<Tag Name="P1" TagType="Base" DataType="Pump" Constant="false" ExternalAccess="Read/Write"/>
</Tags>
<Routines>
<Routine Name="Main" Type="ST">
<STContent>
`)
	for i, l := range lines {
		fmt.Fprintf(&b, "<Line Number=\"%d\"><![CDATA[%s]]></Line>\n", i, l)
	}
	b.WriteString(`</STContent>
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
`)
	return []byte(b.String())
}

// stCallRoundTrip imports the export, and returns the routine's imported
// text, the writer's ST lines for the routine, and whether the project
// is complete.
func stCallRoundTrip(t *testing.T, lines []string) (imported string, back []string, complete bool, p *Project) {
	t.Helper()
	f, err := l5x.Parse(stCallExport(lines))
	if err != nil {
		t.Fatal(err)
	}
	p, err = Import(f, Options{})
	if err != nil {
		t.Fatal(err)
	}
	var name string
	for n := range p.Files {
		if strings.HasSuffix(n, ".st") && !strings.HasPrefix(n, "lib/") {
			name = n
		}
	}
	if name == "" {
		t.Fatalf("no program file: %v", fileNames(p))
	}
	imported = string(p.Files[name])
	complete = !strings.Contains(imported, "NOT deployable")
	if !complete {
		return imported, nil, false, p
	}
	out, diags, err := writer.WriteST(imported, writer.Options{Controller: "Tank", Routine: "Main", Libs: libsOf(p)})
	if err != nil || len(diags) > 0 {
		t.Fatalf("writer refused %q: %v %v\n%s", lines, err, diags, imported)
	}
	back0, err := l5x.Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, pr := range back0.Controller.Programs {
		for _, r := range pr.Routines {
			if r.Name == "Main" {
				for _, l := range strings.Split(strings.TrimSpace(r.Text), "\n") {
					back = append(back, strings.TrimSpace(l))
				}
			}
		}
	}
	return imported, back, true, p
}

func fileNames(p *Project) []string {
	var n []string
	for k := range p.Files {
		n = append(n, k)
	}
	sort.Strings(n)
	return n
}

func TestSTAOICallRoundTrips(t *testing.T) {
	for _, call := range []string{
		"Pump(P1, Cmd, Sp, Hits, Tot);",
		"Pump(P1, 1, 2.5, Hits, Tot);",
		"Pump(P1, 0, -3, Hits, Tot);",
		"Pump(P1, Cmd, Sps[2], Hits, Tot);",
		"Pump(P1, Cmd, Sps[Idx], Hits, Tot);",
		"Pump(P1, Cmd, 1.00, Hits, Tot);",
		"Pump(P1, Cmd, 1.5e3, Hits, Tot);",
		"Pump(P1, Cmd, 2E-2, Hits, Tot);",
		"Pump(P1, Cmd, 007, Hits, Tot);",
	} {
		t.Run(call, func(t *testing.T) {
			imp, back, ok, _ := stCallRoundTrip(t, []string{call})
			if !ok {
				t.Fatalf("refused:\n%s", imp)
			}
			if len(back) != 1 || back[0] != call {
				t.Errorf("written back %q, want %q\n%s", back, call, imp)
			}
			// The required Output is an operand, the optional Input none.
			if !strings.Contains(imp, "Total => Tot") || strings.Contains(imp, "Dial") {
				t.Errorf("the required output is not bound with =>, or the optional input is:\n%s", imp)
			}
			if strings.Contains(imp, "Pump(P1") {
				t.Errorf("the call was left as written:\n%s", imp)
			}
		})
	}
}

func TestSTAOICallKeepsItsLines(t *testing.T) {
	imp, back, ok, _ := stCallRoundTrip(t, []string{"Other := 1;", "Pump(P1,", "  Cmd, Sp,", "  Hits, Tot);", "Other := 2;"})
	if !ok {
		t.Fatalf("refused:\n%s", imp)
	}
	body := imp[strings.Index(imp, "END_VAR\n\n")+len("END_VAR\n\n"):]
	if got := strings.Index(body, "Other := 2;"); strings.Count(body[:got], "\n") != 4 {
		t.Errorf("the lines moved:\n%s", body)
	}
	if len(back) < 1 || back[len(back)-1] != "Other := 2;" {
		t.Errorf("back: %q", back)
	}
}

func TestSTAOICallRefusals(t *testing.T) {
	for _, c := range []struct{ call, why string }{
		{"Pump(P1, Cmd, Sp);", "3 operands for an instance and 4 parameters"},
		{"Pump(P1, Cmd, Sp, Hits, Tot, Tot);", "6 operands for an instance and 4 parameters"},
		{"Pump(P1, Cmd, Sp, Hits);", "4 operands for an instance and 4 parameters"},
		{"Pump(P1, Dial, Cmd, Sp, Hits, Tot);", "6 operands for an instance and 4 parameters"},
		{"Pump(P1, Cmd, Sp, Hits, 5);", "Total is an Output parameter and 5 is a number"},
		{"Pump(P1, Cmd, TRUE, Hits, Tot);", "would be read as a tag"},
		{"Pump(P1, TRUE, Sp, Hits, Tot);", "would be read as a tag"},
		{"Pump(P1, False, Sp, Hits, Tot);", "would be read as a tag"},
		{"Pump(P1, Cmd, +3, Hits, Tot);", "not a tag or a plain decimal number"},
		{"Pump(P1, Cmd, 1., Hits, Tot);", "not a tag or a plain decimal number"},
		{"Pump(P1, Cmd, .5, Hits, Tot);", "not a tag or a plain decimal number"},
		{"Pump(P1, Cmd, Sp + 1, Hits, Tot);", "not a tag or a plain decimal number"},
		{"Pump(P1, Cmd, -Sp, Hits, Tot);", "not a tag or a plain decimal number"},
		{"Pump(P1, Cmd, (Sp), Hits, Tot);", "not a tag or a plain decimal number"},
		{"Pump(P1, 2, Sp, Hits, Tot);", "Start is a BOOL and 2 is not 0 or 1"},
		{"Pump(P1, Cmd, Sp, 5, Tot);", "Count is an InOut parameter and 5 is a number"},
		{"Pump(P1, Cmd, 16#FF, Hits, Tot);", "not a tag or a plain decimal number"},
		{"Pump(P1, Cmd, 1_000, Hits, Tot);", "not a tag or a plain decimal number"},
		{"Pump(Cmd, Cmd, Sp, Hits, Tot);", "Cmd is a BOOL, not one Pump"},
		{"Pump(Nope, Cmd, Sp, Hits, Tot);", "tag Nope is not in scope"},
		{"Pump(Sps[1], Cmd, Sp, Hits, Tot);", "is not a plain tag"},
		{"Other := Pump(P1, Cmd, Sp, Hits, Tot);", "statement of its own"},
	} {
		t.Run(c.call, func(t *testing.T) {
			imp, _, ok, p := stCallRoundTrip(t, []string{c.call})
			if ok {
				t.Fatalf("not refused:\n%s", imp)
			}
			var found bool
			for _, n := range p.Notes {
				if n.Reason == "st-string-refused" && strings.Contains(n.Text+n.Why, "line 1: ") && strings.Contains(n.Text+n.Why, c.why) {
					found = true
				}
			}
			if !found {
				t.Errorf("no note with %q: %v", c.why, p.Notes)
			}
		})
	}
}
