package importer

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/writer"
)

const (
	mixST = `<Routine Name="Logic" Type="ST"><STContent><Line Number="0"><![CDATA[Sum := C + N;]]></Line><Line Number="1"><![CDATA[Hit := NOT NB;]]></Line></STContent></Routine>`
	// An FBD body carries no ENO, so a call of it has no execution control.
	mixFBD = `<Routine Name="Logic" Type="FBD"><FBDContent SheetSize="Letter" SheetOrientation="Landscape"><Sheet Number="1"><IRef ID="0" X="100" Y="100" Operand="C" HideDesc="false"/><ORef ID="1" X="300" Y="100" Operand="Sum" HideDesc="false"/><Wire FromID="0" ToID="1"/></Sheet></FBDContent></Routine>`
)

// mixDoc is an export of a block declared NB, Sum, N, C, Hit, Deep, called
// by rung. A call passes Sum, C and Hit only: as many Outputs as there are
// Inputs left out, so the count alone never showed a misread call.
func mixDoc(body, rung string) string {
	par := func(name, typ, usage, req string) string {
		return `<Parameter Name="` + name + `" TagType="Base" DataType="` + typ + `" Usage="` + usage + `" Radix="Decimal" Required="` + req + `" Visible="true" ExternalAccess="` + map[string]string{"Input": "Read/Write", "Output": "Read Only"}[usage] + `"/>`
	}
	tag := func(name, typ string) string {
		return `<Tag Name="` + name + `" TagType="Base" DataType="` + typ + `" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/>`
	}
	return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<RSLogix5000Content SchemaRevision="1.0" SoftwareRevision="38.01" TargetName="Tank" TargetType="Controller" ContainsContext="false" ExportDate="(pinned)">
<Controller Name="Tank" ProcessorType="1756-L85E" MajorRev="38" MinorRev="11">
<DataTypes/>
<AddOnInstructionDefinitions>
<AddOnInstructionDefinition Name="Tally" Revision="1.0" ExecutePrescan="false" ExecutePostscan="false" ExecuteEnableInFalse="false">
<Parameters>
<Parameter Name="EnableIn" TagType="Base" DataType="BOOL" Usage="Input" Radix="Decimal" Required="false" Visible="false" ExternalAccess="Read Only"/>
<Parameter Name="EnableOut" TagType="Base" DataType="BOOL" Usage="Output" Radix="Decimal" Required="false" Visible="false" ExternalAccess="Read Only"/>
` + par("NB", "BOOL", "Input", "false") + par("Sum", "DINT", "Output", "true") + par("N", "DINT", "Input", "false") + par("C", "DINT", "Input", "true") + par("Hit", "BOOL", "Output", "true") + `
</Parameters>
<LocalTags/>
<Routines>` + body + `</Routines>
</AddOnInstructionDefinition>
</AddOnInstructionDefinitions>
<Tags>` + tag("c", "DINT") + tag("sum", "DINT") + tag("hit", "BOOL") + tag("go", "BOOL") + `</Tags>
<Programs>
<Program Name="Fill" TestEdits="false" MainRoutineName="MainRoutine" Disabled="false" UseAsFolder="false">
<Tags>
<Tag Name="m" TagType="Base" DataType="Tally" Constant="false" ExternalAccess="Read/Write">
<Data Format="Decorated"><Structure DataType="Tally"><DataValueMember Name="EnableIn" DataType="BOOL" Value="1"/><DataValueMember Name="EnableOut" DataType="BOOL" Value="0"/><DataValueMember Name="NB" DataType="BOOL" Value="0"/><DataValueMember Name="Sum" DataType="DINT" Radix="Decimal" Value="0"/><DataValueMember Name="N" DataType="DINT" Radix="Decimal" Value="40"/><DataValueMember Name="C" DataType="DINT" Radix="Decimal" Value="9"/><DataValueMember Name="Hit" DataType="BOOL" Value="0"/></Structure></Data>
</Tag>
</Tags>
<Routines><Routine Name="MainRoutine" Type="RLL"><RLLContent>
<Rung Number="0" Type="N"><Text><![CDATA[` + rung + `]]></Text></Rung>
</RLLContent></Routine></Routines>
</Program>
</Programs>
<Tasks>
<Task Name="MainTask" Type="CONTINUOUS" Priority="10" Watchdog="500"><ScheduledPrograms><ScheduledProgram Name="Fill"/></ScheduledPrograms></Task>
</Tasks>
</Controller>
</RSLogix5000Content>
`
}

// wantRungBack writes the imported program and wants its one rung as the
// export had it.
func wantRungBack(t *testing.T, p *Project, rung string) []byte {
	t.Helper()
	out, diags, err := writer.Write(string(p.Files["Fill.ld"]), writer.Options{Controller: "Tank", Libs: libsOf(p), ExportDate: "(pinned)"})
	if err != nil || len(diags) > 0 {
		t.Fatalf("write-back: %v %v\n%s", err, diags, p.Files["Fill.ld"])
	}
	f, err := l5x.Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	if r := f.Controller.Programs[0].Routines[0].Rungs; len(r) != 1 || norm(r[0].Text) != rung {
		t.Errorf("the rung came back as %+v, want %s", r, rung)
	}
	return out
}

// Each operand of a real call lands on its own parameter: the block then
// computes from them, and from the stored value of an input the call leaves
// out. Behind a condition the call runs only when it is true.
func TestAOICallBindsTheParametersLogixPasses(t *testing.T) {
	for _, c := range []struct {
		rung, want string
		off        bool // go off keeps the body from running
	}{
		{"Tally(m,sum,c,hit);", "m:Tally(NB := m.NB, Sum => sum, C := c, Hit => hit)", false},
		{"XIC(go)Tally(m,sum,c,hit);", "go m:Tally(NB := m.NB, Sum => sum, C := c, Hit => hit)", true},
	} {
		t.Run(c.rung, func(t *testing.T) {
			p := mustImport(t, []byte(mixDoc(mixST, c.rung)))
			ld := string(p.Files["Fill.ld"])
			if !strings.Contains(ld, "    "+c.want+"\n") || !strings.Contains(ld, "m : Tally := (N := 40);") {
				t.Fatalf("want the call %s, and N's stored value carried:\n%s", c.want, ld)
			}
			if y := string(p.Files["tags/logix.yaml"]); !strings.Contains(y, "name: sum, role: output") || strings.Contains(y, "name: c, role: output") {
				t.Errorf("want sum an output tag, as the call writes it, and c not:\n%s", y)
			}
			h, scan := simulate(t, p, "Fill")
			h["c"] = ir.IntVal(2)
			scan()
			if on := !c.off; h["sum"].I != map[bool]int64{true: 42}[on] || h["hit"].B != on {
				t.Errorf("go off: sum=%d hit=%v", h["sum"].I, h["hit"].B)
			}
			h["go"] = ir.BoolVal(true)
			scan()
			if h["sum"].I != 42 || !h["hit"].B || h["c"].I != 2 {
				t.Errorf("sum=%d hit=%v c=%d, want 42 true 2", h["sum"].I, h["hit"].B, h["c"].I)
			}
			out := wantRungBack(t, p, c.rung)
			if got := dataOf(string(out), "m", "N"); got != "40" {
				t.Errorf("N is written as %q, want the stored 40", got)
			}
			// And the other way: what the writer wrote imports as the program.
			if back := string(mustImport(t, out).Files["Fill.ld"]); back != ld {
				t.Errorf("imported again:\n%s\nwant\n%s", back, ld)
			}
		})
	}
}

// With no ENO and no BOOL operand for the rung's power, nautilus has no way
// to run the call only when the condition is true: the rung stays Logix text.
func TestAOICallBehindAConditionNothingTakes(t *testing.T) {
	const rung = "XIC(go)Tally(m,sum,c,hit);"
	p := mustImport(t, []byte(mixDoc(mixFBD, rung)))
	ld := string(p.Files["Fill.ld"])
	if !strings.Contains(ld, "@logix verbatim text: '"+rung+"'") || !strings.Contains(ld, "AOI: Tally is called behind a condition, and no BOOL operand") {
		t.Fatalf("want the rung kept as Logix text, by name:\n%s", ld)
	}
}

// An EN that is not Required has no operand, so Logix leaves it alone;
// nautilus would drive it with the rung's power.
func TestAOICallWithAnUnpassedEN(t *testing.T) {
	const rung = "Tally(m,sum,c,hit);"
	p := mustImport(t, []byte(strings.NewReplacer(`Name="NB"`, `Name="EN"`, "NOT NB", "NOT EN").Replace(mixDoc(mixST, rung))))
	if ld := string(p.Files["Fill.ld"]); !strings.Contains(ld, "AOI: Tally: EN is not Required") {
		t.Fatalf("want the rung kept as Logix text, by name:\n%s", ld)
	}
	wantRungBack(t, p, rung)
}

// The rungs the writer offers for an input a call has no operand for import
// as they were written.
func TestAOIInputSetAheadRoundTrips(t *testing.T) {
	for rung, want := range map[string]string{
		"MOVE(7,m.N);":      "{ m.N := 7 }",
		"OTE(m.NB);":        "( m.NB )",
		"OTU(m.NB);":        "( R m.NB )",
		"XIC(go)OTE(m.NB);": "go ( m.NB )",
		"XIO(go)OTE(m.NB);": "/go ( m.NB )",
	} {
		t.Run(rung, func(t *testing.T) {
			p := mustImport(t, []byte(mixDoc(mixST, rung)))
			if ld := string(p.Files["Fill.ld"]); !strings.Contains(ld, "    "+want+"\n") {
				t.Fatalf("want %s:\n%s", want, ld)
			}
			wantRungBack(t, p, rung)
		})
	}
}
