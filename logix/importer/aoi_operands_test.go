package importer

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/fbd"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/lang/l5x"
	lad "github.com/joyautomation/nautilus/lang/ld"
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
<Tags>` + tag("c", "DINT") + tag("sum", "DINT") + tag("hit", "BOOL") + tag("go", "BOOL") + tag("q", "BOOL") + tag("r", "BOOL") + `</Tags>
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

// A block with an FBD body has no ENO, so nautilus cannot skip its call: one
// behind a condition stays Logix text, also where a BOOL operand is 1, which
// nautilus would give the condition. What passes power on is no condition.
func TestAOICallBehindAConditionNautilusCannotHold(t *testing.T) {
	needsNB := []string{`Name="NB" TagType="Base" DataType="BOOL" Usage="Input" Radix="Decimal" Required="false"`, `Name="NB" TagType="Base" DataType="BOOL" Usage="Input" Radix="Decimal" Required="true"`}
	noBOOLOut := []string{`Name="Hit" TagType="Base" DataType="BOOL"`, `Name="Hit" TagType="Base" DataType="DINT"`, `<Tag Name="hit" TagType="Base" DataType="BOOL"`, `<Tag Name="hit" TagType="Base" DataType="DINT"`}
	clears := append([]string{`Operand="Sum"`, `Operand="EnableOut"`}, noBOOLOut...)
	const call = "m:Tally(NB := m.NB, Sum => sum, C := c, Hit => hit)"
	for _, c := range []struct {
		name, rung, want string // want "": kept as Logix text
		edit             []string
	}{
		{"a contact", "XIC(go)Tally(m,sum,c,hit);", "", nil},
		{"a compare", "GT(c,1)Tally(m,sum,c,hit);", "", nil},
		{"a branch with a contact", "[XIC(go),MOVE(1,c)]Tally(m,sum,c,hit);", "", nil},
		{"a contact ahead of the call's branch", "XIC(go)[Tally(m,sum,c,hit)OTE(q),OTE(r)];", "", nil},
		{"a contact, and a BOOL operand 1", "XIC(go)Tally(m,1,sum,c,hit);", "", needsNB},
		{"a contact, and a MOVE after it", "XIC(go)MOVE(1,c)Tally(m,sum,c,hit);", "", nil},
		{"a MOVE", "MOVE(1,c)Tally(m,sum,c,hit);", "{ c := 1 } " + call, nil},
		{"a MOVE, and a BOOL operand 1", "MOVE(1,c)Tally(m,1,sum,c,hit);", "{ c := 1 } m:Tally(Sum => sum, C := c, Hit => hit)", needsNB},
		// the program's tag, as the writer declares its helper
		{"the writer's en_ tag", "XIC(go)OTE(en_r0_m);]]></Text></Rung><Rung Number=\"1\" Type=\"N\"><Text><![CDATA[Tally(m,en_r0_m,sum,c,hit);", "go m:Tally(Sum => sum, C := c, Hit => hit)",
			append([]string{`<Tag Name="m" `, `<Tag Name="en_r0_m" TagType="Base" DataType="BOOL" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/><Tag Name="m" `}, needsNB...)},
		// an en_ tag that is no helper of the writer's (no helper rung
		// ahead of the call) gives the call no condition: it stays behind
		// go, and Logix text
		{"an en_ tag that is no helper of the writer's", "XIC(go)Tally(m,en_x,sum,c,hit);", "",
			append([]string{`<Tag Name="go"`, `<Tag Name="en_x" TagType="Base" DataType="BOOL" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/><Tag Name="go"`}, needsNB...)},
		// the writer continues a call with no BOOL output from its helper,
		// XIC(en_x), a second use of it: a tag of the program's, the
		// contact a contact
		{"the writer's en_ tag, the call continued from it", "XIC(go)OTE(en_r0_m);]]></Text></Rung><Rung Number=\"1\" Type=\"N\"><Text><![CDATA[Tally(m,en_r0_m,sum,c,hit)XIC(en_r0_m)OTE(q);", "m:Tally(NB := en_r0_m, Sum => sum, C := c, Hit => hit) en_r0_m ( q )",
			append(append([]string{`<Tag Name="m" `, `<Tag Name="en_r0_m" TagType="Base" DataType="BOOL" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/><Tag Name="m" `}, needsNB...), noBOOLOut...)},
		// nautilus continues from the first BOOL output, or from none.
		{"a call with a BOOL output", "Tally(m,sum,c,hit)Tally(m2,sum,c,hit);", "", nil},
		{"a call with none", "Tally(m,sum,c,hit)Tally(m2,sum,c,hit);", call + " m2:Tally(NB := m2.NB, Sum => sum, C := c, Hit => hit)", noBOOLOut},
		{"a call that writes EnableOut", "Tally(m,sum,c,hit)Tally(m2,sum,c,hit);", "", clears},
	} {
		t.Run(c.name, func(t *testing.T) {
			doc := mixDoc(mixFBD, c.rung)
			at := strings.Index(doc, `<Tag Name="m" `)
			m := doc[at : at+strings.Index(doc[at:], "</Tag>")+len("</Tag>")]
			doc = strings.Replace(doc, m, m+strings.Replace(m, `Name="m"`, `Name="m2"`, 1), 1)
			p := mustImport(t, []byte(strings.NewReplacer(c.edit...).Replace(doc)))
			ld := string(p.Files["Fill.ld"])
			if c.want != "" {
				if !strings.Contains(ld, "    "+c.want+"\n") {
					t.Fatalf("want the call %s:\n%s", c.want, ld)
				}
				// And nautilus compiles it: each call has its power.
				lib, err := fbd.Transpile(string(p.Files["lib/Tally.fbd"]))
				if err == nil {
					_, err = lad.Transpile(ld, lib)
				}
				if err != nil {
					t.Errorf("%v\n%s", err, ld)
				}
				return
			}
			if !strings.Contains(ld, "@logix verbatim text: '"+c.rung+"'") || !strings.Contains(ld, "AOI: Tally is called behind a condition") {
				t.Fatalf("want the rung kept as Logix text, by name:\n%s", ld)
			}
		})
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
