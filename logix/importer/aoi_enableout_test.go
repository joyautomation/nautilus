package importer

import (
	"regexp"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/fbd"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/lang/ld"
	"github.com/joyautomation/nautilus/lang/st"
	"github.com/joyautomation/nautilus/logix/writer"
)

// In Logix the rung's power after an Add-On Instruction call is the
// instance's EnableOut, which the logic may clear even with EnableIn true,
// and the logic does not run at all with EnableIn false. The import gives
// the block an ENO (IEC 61131-3) that its body presets and may clear; a
// call under a condition runs the body only with the condition, and the
// rung goes on with ENO. These tests run the imported project.

const enoDoc = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<RSLogix5000Content SchemaRevision="1.0" SoftwareRevision="38.01" TargetName="Tank" TargetType="Controller" ContainsContext="false" ExportDate="(pinned)">
<Controller Name="Tank" ProcessorType="1756-L85E" MajorRev="38" MinorRev="11">
<DataTypes/>
<AddOnInstructionDefinitions>
<AddOnInstructionDefinition Name="Tally" Revision="1.0" ExecutePrescan="false" ExecutePostscan="false" ExecuteEnableInFalse="false">
<Parameters>
<Parameter Name="EnableIn" TagType="Base" DataType="BOOL" Usage="Input" Radix="Decimal" Required="false" Visible="false" ExternalAccess="Read Only"/>
<Parameter Name="EnableOut" TagType="Base" DataType="BOOL" Usage="Output" Radix="Decimal" Required="false" Visible="false" ExternalAccess="Read Only"/>
<Parameter Name="Limit" TagType="Base" DataType="DINT" Usage="Input" Radix="Decimal" Required="true" Visible="true" ExternalAccess="Read/Write"/>
<Parameter Name="N" TagType="Base" DataType="DINT" Usage="Output" Radix="Decimal" Required="false" Visible="true" ExternalAccess="Read Only"/>
<Parameter Name="Pass" TagType="Base" DataType="BOOL" Usage="Output" Radix="Decimal" Required="false" Visible="true" ExternalAccess="Read Only"/>
</Parameters>
<LocalTags/>
<Routines>
@LOGIC@
</Routines>
</AddOnInstructionDefinition>
</AddOnInstructionDefinitions>
<Tags>
<Tag Name="A" TagType="Base" DataType="BOOL" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="Y" TagType="Base" DataType="BOOL" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="X" TagType="Base" DataType="BOOL" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="Cnt" TagType="Base" DataType="DINT" Constant="false" ExternalAccess="Read/Write"/>
</Tags>
<Programs>
<Program Name="Fill" TestEdits="false" MainRoutineName="Main" Disabled="false" UseAsFolder="false">
<Tags>
<Tag Name="Inst" TagType="Base" DataType="Tally" Constant="false" ExternalAccess="Read/Write"/>
</Tags>
<Routines>
@MAIN@
</Routines>
</Program>
</Programs>
<Tasks>
<Task Name="MainTask" Type="CONTINUOUS" Priority="10" Watchdog="500">
<ScheduledPrograms>
<ScheduledProgram Name="Fill"/>
</ScheduledPrograms>
</Task>
</Tasks>
</Controller>
</RSLogix5000Content>
`

const (
	enoRLL = `<Routine Name="Logic" Type="RLL"><RLLContent>
<Rung Number="0" Type="N"><Text><![CDATA[ADD(N,1,N);]]></Text></Rung>
<Rung Number="1" Type="N"><Text><![CDATA[GT(N,Limit)OTU(EnableOut);]]></Text></Rung>
<Rung Number="2" Type="N"><Text><![CDATA[EQ(N,1)OTE(Pass);]]></Text></Rung>
</RLLContent></Routine>`
	enoST = `<Routine Name="Logic" Type="ST"><STContent>
<Line Number="0"><![CDATA[N := N + 1;]]></Line>
<Line Number="1"><![CDATA[IF N > Limit THEN EnableOut := 0; END_IF;]]></Line>
<Line Number="2"><![CDATA[IF N = 1 THEN Pass := 1; ELSE Pass := 0; END_IF;]]></Line>
</STContent></Routine>`
	enoMain = `<Routine Name="Main" Type="RLL"><RLLContent>
<Rung Number="0" Type="N"><Text><![CDATA[XIC(A)Tally(Inst,2)OTE(Y);]]></Text></Rung>
<Rung Number="1" Type="N"><Text><![CDATA[MOVE(Inst.N,Cnt);]]></Text></Rung>
</RLLContent></Routine>`
)

func enoImport(t *testing.T, logic, main string) *Project {
	t.Helper()
	d := strings.Replace(strings.Replace(enoDoc, "@LOGIC@", logic, 1), "@MAIN@", main, 1)
	return mustImport(t, []byte(d))
}

// simHost is a flat tag store for ir.Run.
type simHost map[string]ir.Value

func (h simHost) ReadGlobal(n string) (ir.Value, error)  { return h[n], nil }
func (h simHost) WriteGlobal(n string, v ir.Value) error { h[n] = v; return nil }
func (h simHost) NowMs() int64                           { return 1_700_000_000_000 }

// simulate composes the imported project's block library and program into
// ST and returns a scan func over its tag store.
func simulate(t *testing.T, p *Project, program string) (simHost, func()) {
	t.Helper()
	toST := func(src string) string {
		fbdSrc, err := ld.Transpile(src)
		if err != nil {
			t.Fatalf("ld: %v\n%s", err, src)
		}
		out, err := fbd.TranspileLadder(fbdSrc)
		if err != nil {
			t.Fatalf("fbd: %v\n%s", err, fbdSrc)
		}
		return out
	}
	var lib string
	if b, ok := p.Files["lib/Tally.ld"]; ok {
		lib = toST(string(b))
	} else {
		lib = string(p.Files["lib/Tally.st"])
	}
	var prog string
	if b, ok := p.Files[program+".ld"]; ok {
		fbdSrc, err := ld.Transpile(string(b), string(p.Files["lib/Tally.ld"]), string(p.Files["lib/Tally.st"]))
		if err != nil {
			t.Fatalf("ld %s: %v\n%s", program, err, b)
		}
		prog, err = fbd.TranspileLadder(fbdSrc)
		if err != nil {
			t.Fatalf("fbd: %v\n%s", err, fbdSrc)
		}
	} else {
		prog = string(p.Files[program+".st"])
	}
	ast, err := st.Parse(lib + "\n" + prog)
	if err != nil {
		t.Fatalf("parse: %v\n%s\n%s", err, lib, prog)
	}
	irp, err := st.Lower(ast)
	if err != nil {
		t.Fatalf("lower: %v\n%s\n%s", err, lib, prog)
	}
	h := simHost{}
	frame := ir.NewFrame(irp)
	return h, func() {
		t.Helper()
		if err := ir.Run(irp, frame, h); err != nil {
			t.Fatalf("run: %v", err)
		}
	}
}

// The body counts its runs and clears EnableOut once past the limit. With
// the rung off the body does not run (the count holds) and the coil after
// the call is off; with it on, the coil follows EnableOut.
func TestAOICallPowerLeavesOnEnableOut(t *testing.T) {
	for _, c := range []struct{ name, logic string }{{"ladder body", enoRLL}, {"ST body", enoST}} {
		t.Run(c.name, func(t *testing.T) {
			p := enoImport(t, c.logic, enoMain)
			h, scan := simulate(t, p, "Fill")
			for i, s := range []struct {
				a   bool
				cnt int64
				y   bool
			}{{false, 0, false}, {true, 1, true}, {false, 1, false}, {true, 2, true}, {true, 3, false}, {false, 3, false}} {
				h["A"] = ir.BoolVal(s.a)
				scan()
				if h["Cnt"].I != s.cnt || h["Y"].B != s.y {
					t.Fatalf("scan %d (A=%v): Cnt=%d Y=%v, want %d %v", i, s.a, h["Cnt"].I, h["Y"].B, s.cnt, s.y)
				}
			}
		})
	}
}

// The round trip changes nothing: the call is the bare Logix call with its
// condition ahead of it, the definition has no ENO and no preset, and the
// body's EnableOut is EnableOut again.
func TestAOICallEnableOutRoundTrip(t *testing.T) {
	for _, c := range []struct {
		name, logic string
		body        []string
	}{
		{"ladder body", enoRLL, []string{"ADD(N,1,N);", "GT(N,Limit)OTU(EnableOut);", "EQ(N,1)OTE(Pass);"}},
		{"ST body", enoST, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := enoImport(t, c.logic, enoMain)
			lib := string(p.Files["lib/Tally.ld"]) + string(p.Files["lib/Tally.st"])
			if !regexp.MustCompile(`ENO +: BOOL;`).MatchString(lib) {
				t.Fatalf("want the block to declare ENO:\n%s", lib)
			}
			out, diags, err := writer.Write(string(p.Files["Fill.ld"]), writer.Options{Controller: "Tank", Libs: libsOf(p), ExportDate: "(pinned)"})
			if err != nil || len(diags) > 0 {
				t.Fatalf("write-back: %v %v", err, diags)
			}
			f, err := l5x.Parse(out)
			if err != nil {
				t.Fatal(err)
			}
			var main, body []string
			for _, pg := range f.Controller.Programs {
				for _, r := range pg.Routines {
					for _, rg := range r.Rungs {
						main = append(main, norm(rg.Text))
					}
				}
			}
			for _, a := range f.Controller.AOIs {
				for _, r := range a.Routines {
					for _, rg := range r.Rungs {
						body = append(body, norm(rg.Text))
					}
					if r.Type == "ST" {
						body = nil
						// The routine as the export had it, line for line: no
						// preset, no ENO, no parentheses of the writer's.
						if strings.TrimSpace(r.Text) != "N := N + 1;\nIF N > Limit THEN EnableOut := 0; END_IF;\nIF N = 1 THEN Pass := 1; ELSE Pass := 0; END_IF;" {
							t.Errorf("ST body written back as %q", r.Text)
						}
						c.body = nil
					}
				}
				for _, pr := range a.Parameters {
					if strings.EqualFold(pr.Name, "ENO") {
						t.Errorf("the definition carries a parameter ENO")
					}
				}
			}
			if strings.Join(main, "|") != "XIC(A)Tally(Inst,2)OTE(Y);|MOVE(Inst.N,Cnt);" {
				t.Errorf("program written back as %q", main)
			}
			if strings.Join(body, "|") != strings.Join(c.body, "|") {
				t.Errorf("body written back as %q, want %q", body, c.body)
			}
		})
	}
}

// A member the block already has named ENO is refused loudly: the block is
// not imported, and the report says why.
func TestAOIWithAnENOMemberIsRefused(t *testing.T) {
	d := strings.Replace(enoDoc, `<Parameter Name="N" `, `<Parameter Name="ENO" TagType="Base" DataType="BOOL" Usage="Output" Radix="Decimal" Required="false" Visible="true" ExternalAccess="Read Only"/>
<Parameter Name="N" `, 1)
	d = strings.Replace(strings.Replace(d, "@LOGIC@", enoRLL, 1), "@MAIN@", enoMain, 1)
	p := mustImport(t, []byte(d))
	if _, ok := p.Files["lib/Tally.ld"]; ok {
		t.Errorf("an AOI with an ENO member was imported:\n%s", p.Files["lib/Tally.ld"])
	}
	if g := string(p.Files["Fill.ld"]); strings.Contains(g, "Inst:Tally(") {
		t.Errorf("the call of the block that was not imported is carried:\n%s", g)
	}
	found := false
	for _, n := range p.Notes {
		found = found || n.Reason == "eno-name"
	}
	if !found {
		t.Errorf("want an eno-name note, got %+v", p.Notes)
	}
}

// An ST call of the same block keeps compiling and running with the ENO
// output: the call binds nothing new.
func TestAOISTCallWithENO(t *testing.T) {
	main := `<Routine Name="Main" Type="ST"><STContent>
<Line Number="0"><![CDATA[IF A THEN Tally(Inst,2); END_IF;]]></Line>
<Line Number="1"><![CDATA[Cnt := Inst.N; Y := A;]]></Line>
</STContent></Routine>`
	p := enoImport(t, enoRLL, main)
	h, scan := simulate(t, p, "Fill")
	for i, s := range []struct {
		a   bool
		cnt int64
		y   bool
	}{{false, 0, false}, {true, 1, true}, {false, 1, false}, {true, 2, true}, {true, 3, true}} {
		h["A"] = ir.BoolVal(s.a)
		scan()
		if h["Cnt"].I != s.cnt || h["Y"].B != s.y {
			t.Fatalf("scan %d: Cnt=%d Y=%v, want %d %v\n%s", i, h["Cnt"].I, h["Y"].B, s.cnt, s.y, p.Files["Fill.st"])
		}
	}
}

const enoBare = `<Routine Name="Main" Type="RLL"><RLLContent>
<Rung Number="0" Type="N"><Text><![CDATA[Tally(Inst,2)OTE(Y);]]></Text></Rung>
<Rung Number="1" Type="N"><Text><![CDATA[MOVE(Inst.N,Cnt);]]></Text></Rung>
</RLLContent></Routine>`

// A coil after a bare call takes its power from EnableOut, not from the
// block's first BOOL output: Pass is true only on the first run, EnableOut
// until the count passes the limit. It is the bare call, on the rail, and
// it comes back as written, with no contact on Pass.
func TestAOICallCoilIsNotPoweredByPass(t *testing.T) {
	for _, c := range []struct{ name, logic string }{{"ladder body", enoRLL}, {"ST body", enoST}} {
		t.Run(c.name, func(t *testing.T) {
			p := enoImport(t, c.logic, enoBare)
			h, scan := simulate(t, p, "Fill")
			for i, want := range []bool{true, true, false, false} { // N = 1, 2, 3, 4
				scan()
				if h["Y"].B != want {
					t.Fatalf("scan %d: Y=%v, want %v\n%s", i, h["Y"].B, want, p.Files["Fill.ld"])
				}
			}
			out, diags, err := writer.Write(string(p.Files["Fill.ld"]), writer.Options{Controller: "Tank", Libs: libsOf(p), ExportDate: "(pinned)"})
			if err != nil || len(diags) > 0 {
				t.Fatalf("write-back: %v %v", err, diags)
			}
			if !strings.Contains(string(out), "<![CDATA[Tally(Inst,2)OTE(Y);]]>") || strings.Contains(string(out), "Inst.Pass") {
				t.Errorf("want the bare call back as it came, with no XIC of Pass:\n%s", out)
			}
		})
	}
}

// A BOOL input bound to 1 on a conditioned call is that input, not the
// rung's power: the rung off still keeps the body from running.
func TestAOICallBoolOperandOneIsNotPower(t *testing.T) {
	d := strings.Replace(enoDoc, `<Parameter Name="Limit" `, `<Parameter Name="Run" TagType="Base" DataType="BOOL" Usage="Input" Radix="Decimal" Required="true" Visible="true" ExternalAccess="Read/Write"/>
<Parameter Name="Limit" `, 1)
	main := strings.Replace(enoMain, "Tally(Inst,2)", "Tally(Inst,1,2)", 1)
	d = strings.Replace(strings.Replace(d, "@LOGIC@", enoRLL, 1), "@MAIN@", main, 1)
	p := mustImport(t, []byte(d))
	h, scan := simulate(t, p, "Fill")
	for i, s := range []struct {
		a   bool
		cnt int64
		y   bool
	}{{false, 0, false}, {true, 1, true}, {false, 1, false}} {
		h["A"] = ir.BoolVal(s.a)
		scan()
		if h["Cnt"].I != s.cnt || h["Y"].B != s.y {
			t.Fatalf("scan %d: Cnt=%d Y=%v, want %d %v\n%s", i, h["Cnt"].I, h["Y"].B, s.cnt, s.y, p.Files["Fill.ld"])
		}
	}
	// Logix ladder text has no TRUE: the literal goes back as the 1 it was.
	out, diags, err := writer.Write(string(p.Files["Fill.ld"]), writer.Options{Controller: "Tank", Libs: libsOf(p), ExportDate: "(pinned)"})
	if err != nil || len(diags) > 0 || !strings.Contains(string(out), "<![CDATA[XIC(A)Tally(Inst,1,2)OTE(Y);]]>") {
		t.Errorf("write-back: %v %v\n%s", err, diags, out)
	}
}

// A call inside a branch leg is not lifted: the rung is kept as its Logix
// text and goes back unchanged.
func TestAOICallInABranchLegStaysLogixText(t *testing.T) {
	const rung = "XIC(A)[Tally(Inst,2) ,XIC(Cnt) ]OTE(Y);"
	main := `<Routine Name="Main" Type="RLL"><RLLContent>
<Rung Number="0" Type="N"><Text><![CDATA[` + rung + `]]></Text></Rung>
</RLLContent></Routine>`
	p := enoImport(t, enoRLL, main)
	got := string(p.Files["Fill.ld"])
	if !strings.Contains(got, "@logix verbatim text: '"+rung+"'") {
		t.Fatalf("want the rung kept as Logix text:\n%s", got)
	}
	out, diags, err := writer.Write(got, writer.Options{Controller: "Tank", Libs: libsOf(p), ExportDate: "(pinned)"})
	if err != nil || len(diags) > 0 || !strings.Contains(string(out), "<![CDATA["+rung+"]]>") {
		t.Errorf("write-back: %v %v\n%s", err, diags, out)
	}
}

// A coil ahead of the call stays in the rung (the writer writes it in place
// ahead of a bare call), and a body whose own rung is an unconditioned
// OTE(EnableOut) keeps it: only the generated preset is dropped.
func TestAOICoilAheadOfBareCallRoundTrip(t *testing.T) {
	const rung = "XIC(A)OTE(X)Tally(Inst,2)OTE(Y);"
	main := `<Routine Name="Main" Type="RLL"><RLLContent>
<Rung Number="0" Type="N"><Text><![CDATA[` + rung + `]]></Text></Rung>
</RLLContent></Routine>`
	logic := `<Routine Name="Logic" Type="RLL"><RLLContent>
<Rung Number="0" Type="N"><Text><![CDATA[OTE(EnableOut);]]></Text></Rung>
<Rung Number="1" Type="N"><Text><![CDATA[ADD(N,1,N);]]></Text></Rung>
</RLLContent></Routine>`
	p := enoImport(t, logic, main)
	got := string(p.Files["Fill.ld"])
	if !strings.Contains(got, "A ( X ) Inst:Tally(Limit := 2) ( Y )") {
		t.Fatalf("want the coil ahead of the call kept in the rung:\n%s", got)
	}
	out, diags, err := writer.Write(got, writer.Options{Controller: "Tank", Libs: libsOf(p), ExportDate: "(pinned)"})
	if err != nil || len(diags) > 0 {
		t.Fatalf("write-back: %v %v", err, diags)
	}
	f, err := l5x.Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	var main2, body []string
	for _, pg := range f.Controller.Programs {
		for _, r := range pg.Routines {
			for _, rg := range r.Rungs {
				main2 = append(main2, rg.Text)
			}
		}
	}
	for _, a := range f.Controller.AOIs {
		for _, r := range a.Routines {
			for _, rg := range r.Rungs {
				body = append(body, rg.Text)
			}
		}
	}
	if strings.Join(main2, "|") != rung {
		t.Errorf("program written back as %q, want %s", main2, rung)
	}
	if strings.Join(body, "|") != "OTE(EnableOut);|ADD(N,1,N);" {
		t.Errorf("body written back as %q", body)
	}
}

// The body writes Pass on every run, and the stored Pass is still the
// instance's start value, with a condition ahead of the call or without: a
// write-back gives the controller's data back. The body's result replaces it
// at the first call: the rung ahead of the call sees the stored value on the
// first scan only.
func TestCalledInstanceKeepsAStoredOutput(t *testing.T) {
	stored := `<Tag Name="Inst" TagType="Base" DataType="Tally" Constant="false" ExternalAccess="Read/Write">
<Data Format="Decorated"><Structure DataType="Tally">
<DataValueMember Name="EnableIn" DataType="BOOL" Value="1"/>
<DataValueMember Name="EnableOut" DataType="BOOL" Value="0"/>
<DataValueMember Name="N" DataType="DINT" Radix="Decimal" Value="5"/>
<DataValueMember Name="Pass" DataType="BOOL" Value="1"/>
</Structure></Data>
</Tag>`
	for _, call := range []string{"XIC(A)Tally(Inst,2)OTE(Y);", "Tally(Inst,2)OTE(Y);"} {
		main := `<Routine Name="Main" Type="RLL"><RLLContent>
<Rung Number="0" Type="N"><Text><![CDATA[XIC(Inst.Pass)OTE(X);]]></Text></Rung>
<Rung Number="1" Type="N"><Text><![CDATA[@CALL@]]></Text></Rung>
</RLLContent></Routine>`
		d := strings.Replace(strings.Replace(enoDoc, "@LOGIC@", enoRLL, 1), "@MAIN@", strings.Replace(main, "@CALL@", call, 1), 1)
		d = strings.Replace(d, `<Tag Name="Inst" TagType="Base" DataType="Tally" Constant="false" ExternalAccess="Read/Write"/>`, stored, 1)
		// A Required output is no operand of a ladder call's binding: its
		// stored value is kept too (N is Required here, and stored 5).
		req := strings.Replace(d, `Name="N" TagType="Base" DataType="DINT" Usage="Output" Radix="Decimal" Required="false"`, `Name="N" TagType="Base" DataType="DINT" Usage="Output" Radix="Decimal" Required="true"`, 1)
		if req == d {
			t.Fatal("the fixture's N has another shape")
		}
		req = strings.Replace(req, call, strings.Replace(call, "Tally(Inst,2)", "Tally(Inst,2,Cnt)", 1), 1)
		if got := string(mustImport(t, []byte(req)).Files["Fill.ld"]); !strings.Contains(got, "N := 5") {
			t.Errorf("%s: the stored Required output is not the start value\n%s", call, got)
		}
		p := mustImport(t, []byte(d))
		if got := string(p.Files["Fill.ld"]); !strings.Contains(got, "Pass := TRUE") {
			t.Errorf("%s: the stored Pass is not the start value\n%s", call, got)
		}
		h, scan := simulate(t, p, "Fill")
		for i, want := range []bool{true, false} {
			h["A"] = ir.BoolVal(true)
			scan()
			if h["X"].B != want {
				t.Errorf("%s: scan %d reads Pass %v, want %v", call, i, h["X"].B, want)
			}
		}
	}
}

// The body writes Pass on every run, but no program calls a controller tag
// left in the tag file, so nothing here rewrites it: its stored value is its
// start value, and a write-back gives it back.
func TestUncalledTagKeepsAStoredOutput(t *testing.T) {
	spare := `<Tag Name="Spare" TagType="Base" DataType="Tally" Constant="false" ExternalAccess="Read/Write">
<Data Format="Decorated"><Structure DataType="Tally">
<DataValueMember Name="EnableIn" DataType="BOOL" Value="1"/>
<DataValueMember Name="EnableOut" DataType="BOOL" Value="0"/>
<DataValueMember Name="N" DataType="DINT" Radix="Decimal" Value="0"/>
<DataValueMember Name="Pass" DataType="BOOL" Value="1"/>
</Structure></Data>
</Tag>`
	d := strings.Replace(strings.Replace(enoDoc, "@LOGIC@", enoRLL, 1), "@MAIN@", enoMain, 1)
	d = strings.Replace(d, `<Tag Name="A" `, spare+"\n<Tag Name=\"A\" ", 1)
	tags := string(mustImport(t, []byte(d)).Files["tags/logix.yaml"])
	if !regexp.MustCompile(`name: Spare, .*init: \{[^}]*Pass: true`).MatchString(tags) {
		t.Errorf("the stored Pass is not the tag's start value:\n%s", tags)
	}
}
