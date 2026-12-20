package importer

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/writer"
	"github.com/joyautomation/nautilus/runtime"
)

var pulseTags = []string{"a:BOOL", "b:BOOL", "c:BOOL", "x:BOOL", "y:BOOL", "z:BOOL", "st:BOOL", "s2:BOOL", "n:DINT", "m:DINT", "flags:DINT", "arr:DINT[4]", "r:REAL", "t:TIMER=1000", "t2:TIMER=500", "k:COUNTER=5", "retain:BOOL", "constant:DINT", "i:DINT", "ts:TIMER[4]"}

// pulseAOI is an Add-On Instruction whose parameters and locals have
// pulseTags' names, so a rung reads the same in it as in a program.
func pulseAOI(rungs ...string) []byte {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<RSLogix5000Content SchemaRevision="1.0" SoftwareRevision="38.01" TargetName="Mini" TargetType="Controller" ContainsContext="false" ExportDate="(pinned)">
<Controller Name="Mini" ProcessorType="1756-L85E" MajorRev="38" MinorRev="11">
<DataTypes/>
<AddOnInstructionDefinitions>
<AddOnInstructionDefinition Name="Pulser" Revision="1.0" ExecutePrescan="false" ExecutePostscan="false" ExecuteEnableInFalse="false" CreatedDate="2026-01-01T00:00:00.000Z" CreatedBy="x" EditedDate="2026-01-01T00:00:00.000Z" EditedBy="x" SoftwareRevision="v38.01">
<Parameters>
<Parameter Name="EnableIn" TagType="Base" DataType="BOOL" Usage="Input" Radix="Decimal" Required="false" Visible="false" ExternalAccess="Read Only"/>
<Parameter Name="EnableOut" TagType="Base" DataType="BOOL" Usage="Output" Radix="Decimal" Required="false" Visible="false" ExternalAccess="Read Only"/>
`)
	var locals []string
	for _, tag := range pulseTags {
		name, typ, _ := strings.Cut(tag, ":")
		switch name {
		case "a", "b", "c":
			fmt.Fprintf(&b, "<Parameter Name=%q TagType=\"Base\" DataType=\"BOOL\" Usage=\"Input\" Radix=\"Decimal\" Required=\"true\" Visible=\"true\" ExternalAccess=\"Read/Write\"><DefaultData Format=\"Decorated\"><DataValue DataType=\"BOOL\" Radix=\"Decimal\" Value=\"0\"/></DefaultData></Parameter>\n", name)
		case "y":
			b.WriteString("<Parameter Name=\"y\" TagType=\"Base\" DataType=\"BOOL\" Usage=\"Output\" Radix=\"Decimal\" Required=\"false\" Visible=\"true\" ExternalAccess=\"Read Only\"/>\n")
		default:
			typ, pre, _ := strings.Cut(typ, "=")
			typ, dim, _ := strings.Cut(typ, "[")
			data := fmt.Sprintf("<DataValue DataType=%q Radix=\"Decimal\" Value=\"0\"/>", typ)
			if typ == "REAL" {
				data = `<DataValue DataType="REAL" Radix="Float" Value="0.0"/>`
			}
			attr := ""
			if dim != "" {
				attr, data = fmt.Sprintf(" Dimensions=%q", strings.TrimSuffix(dim, "]")), ""
			}
			if pre != "" {
				data = fmt.Sprintf("<Structure DataType=%q><DataValueMember Name=\"PRE\" DataType=\"DINT\" Radix=\"Decimal\" Value=%q/><DataValueMember Name=\"ACC\" DataType=\"DINT\" Radix=\"Decimal\" Value=\"0\"/></Structure>", typ, pre)
			}
			if data != "" {
				data = `<DefaultData Format="Decorated">` + data + `</DefaultData>`
			}
			locals = append(locals, fmt.Sprintf("<LocalTag Name=%q DataType=%q%s ExternalAccess=\"None\">%s</LocalTag>\n", name, typ, attr, data))
		}
	}
	b.WriteString("</Parameters>\n<LocalTags>\n" + strings.Join(locals, "") + "</LocalTags>\n<Routines>\n<Routine Name=\"Logic\" Type=\"RLL\">\n<RLLContent>\n")
	for i, r := range rungs {
		fmt.Fprintf(&b, "<Rung Number=\"%d\" Type=\"N\">\n<Text>\n<![CDATA[%s]]>\n</Text>\n</Rung>\n", i, r)
	}
	b.WriteString(`</RLLContent>
</Routine>
</Routines>
</AddOnInstructionDefinition>
</AddOnInstructionDefinitions>
<Tags>
<Tag Name="p1" TagType="Base" DataType="Pulser" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="i1" TagType="Base" DataType="BOOL" Constant="false" ExternalAccess="Read/Write"/>
</Tags>
<Programs>
<Program Name="Main" TestEdits="false" MainRoutineName="MainRoutine" Disabled="false" UseAsFolder="false">
<Tags/>
<Routines>
<Routine Name="MainRoutine" Type="RLL">
<RLLContent>
<Rung Number="0" Type="N">
<Text>
<![CDATA[Pulser(p1,i1,i1,i1);]]>
</Text>
</Rung>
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
	return []byte(b.String())
}

// pulsePlace is where a rung under test stands: the ladder the import makes
// of it, and the rungs the writer gives back with every tag name written.
type pulsePlace struct {
	name string
	doc  func(rungs ...string) []byte
	file string
}

var pulsePlaces = []pulsePlace{
	{"program", func(rungs ...string) []byte { return miniL5X(pulseTags, rungs...) }, "Main.ld"},
	{"aoi", pulseAOI, "lib/Pulser.ld"},
}

// back writes an import and returns the place's rungs, and every name of a
// tag, parameter or local in the written project.
func (pl pulsePlace) back(t *testing.T, p *Project) (doc []byte, rungs, names []string) {
	t.Helper()
	src := string(p.Files["Main.ld"])
	opts := writer.Options{Controller: "Mini", Libs: libsOf(p)}
	doc, diags, err := writer.Write(src, opts)
	if err != nil || len(diags) > 0 {
		t.Fatalf("write-back: %v %v\n%s", err, diags, p.Files[pl.file])
	}
	f, err := l5x.Parse(doc)
	if err != nil {
		t.Fatal(err)
	}
	c := f.Controller
	from := c.Programs[0].Routines[0]
	for _, tag := range slices.Concat(c.Tags, c.Programs[0].Tags) {
		names = append(names, tag.Name)
	}
	for _, a := range c.AOIs {
		from = a.Routines[0]
		for _, tag := range a.LocalTags {
			names = append(names, tag.Name)
		}
		for _, q := range a.Parameters {
			names = append(names, q.Name)
		}
	}
	for _, rg := range from.Rungs {
		rungs = append(rungs, strings.TrimSpace(rg.Text))
	}
	return doc, rungs, names
}

// A one-shot of a whole condition is R_TRIG on the rung, its storage bit in
// the marker: nautilus runs the rung, and the writer gives the controller
// the rung it had, with no tag for the instance. The written project imports
// to the same source again.
func TestONSPulseFolds(t *testing.T) {
	for _, c := range []struct {
		name  string
		rungs []string
		want  string // the first rung's body
	}{
		{"move", []string{"XIC(a)XIC(b)ONS(st)MOVE(1,n);"}, "a b st_trig:R_TRIG() { n := 1 }"},
		{"latch", []string{"XIC(a)XIC(b)ONS(st)OTL(y);"}, "a b st_trig:R_TRIG() ( S y )"},
		{"outputs in a branch", []string{"XIC(a)XIC(b)ONS(st)[MOVE(1,n) ,OTU(x) ];"}, "a b st_trig:R_TRIG() [ { n := 1 } | ( R x ) ]"},
		{"a coil and a box", []string{"XIC(a)XIC(b)ONS(st)OTE(y)MOVE(1,n);"}, "a b st_trig:R_TRIG() ( y ) { n := 1 }"},
		{"a condition behind", []string{"XIC(a)XIC(b)ONS(st)XIC(c)OTE(y);"}, "a b st_trig:R_TRIG() c ( y )"},
		{"a compare ahead", []string{"GT(n,3)ONS(st)MOVE(1,m);"}, "GT(n, 3) st_trig:R_TRIG() { m := 1 }"},
		{"a branch ahead", []string{"[XIC(a) ,XIO(b) XIC(c) ]ONS(st)OTL(y);"}, "[ a | /b c ] st_trig:R_TRIG() ( S y )"},
		{"a coil ahead", []string{"XIC(a)OTE(x)XIC(b)ONS(st)OTL(y);"}, "a ( x ) b st_trig:R_TRIG() ( S y )"},
		{"a timer", []string{"XIC(a)XIC(b)ONS(st)TON(t,?,?);"}, "a b st_trig:R_TRIG() t:TON(PT := T#1S)"},
		{"a timer and its done bit", []string{"XIC(a)XIC(b)ONS(st)TON(t,?,?)XIC(t.DN)OTE(y);"}, "a b st_trig:R_TRIG() t:TON(PT := T#1S) ( y )"},
		{"a timer ahead", []string{"XIC(a)TON(t2,?,?)XIC(t2.DN)ONS(st)OTL(y);"}, "a t2:TON(PT := T#500MS) st_trig:R_TRIG() ( S y )"},
		{"a counter", []string{"XIC(a)XIC(b)ONS(st)CTU(k,?,?);"}, "a b st_trig:R_TRIG() k:CTU(PV := 5)"},
		{"a counter, its reset and its done bit", []string{"XIC(a)XIC(b)ONS(st)CTU(k,?,?);", "XIC(c)RES(k);", "XIC(k.DN)XIC(a)OTE(y);"}, "a b st_trig:R_TRIG() k:CTU(PV := 5, R := c) a ( y )"},
		{"the rung after a counter", []string{"XIC(a)CTU(k,?,?);", "XIC(k.DN)XIC(c)ONS(st)MOVE(4,m);"}, ""},
		{"the rung after an off-delay timer", []string{"XIC(a)TOF(t,?,?);", "XIC(t.DN)XIC(c)ONS(st)MOVE(4,m);"}, "a t:TOF(PT := T#1S) c st_trig:R_TRIG() { m := 4 }"},
		{"a bit of a tag", []string{"XIC(a)XIC(b)ONS(flags.3)OTL(y);"}, "a b flags_3_trig:R_TRIG() ( S y )"},
		{"a bit of an element", []string{"XIC(a)XIC(b)ONS(arr[1].2)OTL(y);"}, "a b arr_1_2_trig:R_TRIG() ( S y )"},
		{"one on each of two rungs", []string{"XIC(a)XIC(b)ONS(st)OTL(y);", "XIC(a)XIC(c)ONS(s2)OTU(y);"}, "a b st_trig:R_TRIG() ( S y )"},
		{"a limit test ahead", []string{"XIC(a)LIMIT(1,n,5)ONS(st)ADD(n,1,n);"}, "a GE(n, 1) LE(n, 5) st_trig:R_TRIG() { n := n + 1 }"},
		{"a CLR", []string{"XIC(a)XIC(b)ONS(st)CLR(n);"}, "a b st_trig:R_TRIG() { n := 0 (* @logix CLR *) }"},
		{"a CLR and a counter", []string{"XIC(a)XIC(b)ONS(st)CLR(n)CTU(k,?,?);"}, "a b st_trig:R_TRIG() { n := 0 (* @logix CLR *) } k:CTU(PV := 5)"},
		{"a CLR on the rung after an off-delay timer", []string{"XIC(a)TOF(t,?,?);", "XIC(t.DN)XIC(c)ONS(st)CLR(n);"}, "a t:TOF(PT := T#1S) c st_trig:R_TRIG() { n := 0 (* @logix CLR *) }"},
		{"a NEG", []string{"XIC(a)XIC(b)ONS(st)NEG(n,m);"}, "a b st_trig:R_TRIG() { m := -n (* @logix NEG *) }"},
		{"a MOD", []string{"XIC(a)XIC(b)ONS(st)MOD(n,3,m);"}, "a b st_trig:R_TRIG() { m := n MOD 3 (* @logix MOD *) }"},
		// Names that are IEC keywords, which the project ends in "_": the
		// rung and its storage bit go back under the controller's.
		{"a storage bit named like a keyword", []string{"XIC(a)XIC(b)ONS(retain)MOVE(constant,n);"}, "a b retain_trig:R_TRIG() { n := constant_ }"},
		{"a bit of a tag named like a keyword", []string{"XIC(a)XIC(retain)ONS(constant.3)OTL(y);"}, "a retain_ constant_3_trig:R_TRIG() ( S y )"},
		{"a CPT spelled as the writer does", []string{"XIC(a)XIC(b)ONS(st)CPT(n,m * 2);"}, "a b st_trig:R_TRIG() { n := m * 2 (* @logix CPT *) }"},
	} {
		for _, pl := range pulsePlaces {
			t.Run(c.name+"/"+pl.name, func(t *testing.T) {
				p := mustImport(t, pl.doc(c.rungs...))
				src := string(p.Files[pl.file])
				if strings.Contains(src, "verbatim") || strings.Contains(src, "not imported") || !strings.Contains(src, ":R_TRIG()") {
					t.Fatalf("want the rung as ladder:\n%s", src)
				}
				if !strings.Contains(src, c.want) {
					t.Errorf("want %s in\n%s", c.want, src)
				}
				doc, rungs, names := pl.back(t, p)
				if !slices.Equal(rungs, c.rungs) {
					t.Errorf("written back\n%s\nwant\n%s", strings.Join(rungs, "\n"), strings.Join(c.rungs, "\n"))
				}
				if slices.ContainsFunc(names, func(n string) bool { return strings.HasSuffix(n, "_trig") }) || strings.Contains(string(doc), "_trig") {
					t.Errorf("the instance reached the controller: %v", names)
				}
				if pl.name != "program" {
					// RoundTrip compares the program's rungs; here that is the call.
				} else if _, problems, err := writer.RoundTrip(string(p.Files["Main.ld"]), writer.Options{Controller: "Mini", Libs: libsOf(p)}); err != nil || len(problems) > 0 {
					t.Errorf("round trip: %v %v", err, problems)
				}
				if again := string(mustImport(t, doc).Files[pl.file]); ldBody(again) != ldBody(src) {
					t.Errorf("a second import gives\n%s\nthe first\n%s", ldBody(again), ldBody(src))
				}
				runsClean(t, p)
			})
		}
	}
}

// runsClean fails the test unless the imported project runs a scan cleanly.
func runsClean(t *testing.T, p *Project) *runtime.Runtime {
	t.Helper()
	fsys := fstest.MapFS{}
	for name, raw := range p.Files {
		fsys[name] = &fstest.MapFile{Data: raw}
	}
	proj, err := project.Load(fsys, "")
	if err != nil {
		t.Fatal(err)
	}
	rt, err := runtime.New(proj.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	rt.Scan()
	if e := rt.Stats().LastError; e != "" {
		t.Fatal(e)
	}
	return rt
}

// The shapes that look like it and are not carried: the rung stays the
// controller's own text, with no instance left declared.
func TestONSPulseLookAlikesKeepTheirText(t *testing.T) {
	for _, c := range []struct{ name, rung, why string }{
		{"in a leg", "XIC(a)[XIC(b) ONS(st) ,XIC(y) ]MOVE(1,n);", "a pulse tag and a second rung"},
		{"in a leg that drives", "XIC(a)[XIC(b) ONS(st) MOVE(1,n) ,XIC(c) OTE(y) ];", "a pulse tag and a second rung"},
		{"nothing ahead of it", "ONS(st)MOVE(1,n);", ""},
		{"only a box ahead of it", "MOVE(1,m)ONS(st)MOVE(1,n);", "nothing ahead of it that can be false"},
		{"behind the first-scan bit", "XIC(S:FS)XIC(a)ONS(st)MOVE(1,n);", "behind the first-scan bit S:FS"},
		{"behind the first-scan bit in a leg", "XIC(b)[XIC(a) ,XIO(s:fs) ]ONS(st)MOVE(1,n);", "behind the first-scan bit S:FS"},
		{"two on the rung", "XIC(a)XIC(b)ONS(st)XIC(c)ONS(s2)MOVE(1,n);", "beside another one-shot"},
		{"beside an OSR", "XIC(a)XIC(b)ONS(st)OSR(s2,y);", "beside another one-shot"},
		{"ends in a condition", "XIC(a)XIC(b)ONS(st)MOVE(1,n)XIC(c);", "ends in a condition"},
		{"a NOP", "XIC(a)XIC(b)ONS(st)NOP()MOVE(1,n);", "another way than the controller has it"},
		{"coils in series", "XIC(a)XIC(b)ONS(st)OTU(x)OTE(y);", "another way than the controller has it"},
		{"XPY", "XIC(a)XIC(b)ONS(st)XPY(r,2.0,r);", "another way than the controller has it"},
		{"CPT", "XIC(a)XIC(b)ONS(st)CPT(n,m*2);", "another way than the controller has it"},
		{"a space", "XIC(a)XIC(b)ONS(st)MOVE( 1,n);", "another way than the controller has it"},
		{"an integer quotient into a REAL", "XIC(a)XIC(b)ONS(st)DIV(n,m,r);", "the Logix writer refuses once it is ladder (logix/conversion)"},
		{"a BOOL into a number", "XIC(a)XIC(b)ONS(st)MOVE(c,n);", "SEL inputs must share a type"},
		{"its bit read on the rung", "XIC(a)XIC(b)ONS(st)XIO(st)MOVE(1,n);", "its storage bit st is also named by XIO"},
	} {
		for _, pl := range pulsePlaces {
			t.Run(c.name+"/"+pl.name, func(t *testing.T) {
				p := mustImport(t, pl.doc(c.rung))
				src := string(p.Files[pl.file])
				if !strings.Contains(src, "RUNG r0 (* @logix verbatim text: '"+c.rung+"'") || !strings.Contains(src, c.why) || strings.Contains(src, "R_TRIG") {
					t.Fatalf("want its Logix text, for %q:\n%s", c.why, src)
				}
				if _, rungs, _ := pl.back(t, p); !slices.Equal(rungs, []string{c.rung}) {
					t.Errorf("written back %v", rungs)
				}
			})
		}
	}
}

// With a timer or counter on the rung there is no Logix text to fall back
// to: the import says why the one-shot is not carried.
func TestONSPulseRefusalSaysWhy(t *testing.T) {
	for _, c := range []struct{ rung, why string }{
		{"XIC(a)[XIC(b) ONS(st) ,XIC(c) ]CTU(k,?,?);", "a pulse tag and a second rung"},
		{"MOVE(1,m)ONS(st)CTU(k,?,?);", "nothing ahead of it that can be false"},
		{"XIC(a)XIC(b)ONS(st)XIC(c)ONS(s2)CTU(k,?,?);", "beside another one-shot"},
		{"XIC(a)CTU(k,?,?)XIC(b)ONS(st)OTL(y);", "it would be more than the one rung the controller has"},
		{"XIC(a)XIC(b)ONS(st)CPT(n,m*2)CTU(k,?,?);", "another way than the controller has it"},
		{"XIC(a)TOF(t,?,?);\nXIC(t.DN)XIC(c)ONS(st)CPT(n,m*2);", "another way than the controller has it"},
		{"XIC(a)XIC(b)ONS(st)XIC(t.TT)MOVE(1,n);", "another way than the controller has it"},
	} {
		for _, pl := range pulsePlaces {
			t.Run(c.rung+"/"+pl.name, func(t *testing.T) {
				src := string(mustImport(t, pl.doc(strings.Split(c.rung, "\n")...)).Files[pl.file])
				if !strings.Contains(src, "// not imported (ONS: ") || !strings.Contains(src, c.why) || strings.Contains(src, "R_TRIG") {
					t.Errorf("want it refused for %q:\n%s", c.why, src)
				}
			})
		}
	}
}

// The instance is named from the storage bit, so a rung that moved keeps its
// name, and never takes a name the program already has.
func TestONSPulseName(t *testing.T) {
	const rung = "XIC(a)XIC(b)ONS(st)OTL(y);"
	first := string(mustImport(t, miniL5X(pulseTags, rung)).Files["Main.ld"])
	moved := string(mustImport(t, miniL5X(pulseTags, "XIC(c)OTE(x);", rung)).Files["Main.ld"])
	for _, src := range []string{first, moved} {
		if !strings.Contains(src, "(* @logix ONS st_trig=st *)\n    a b st_trig:R_TRIG() ( S y )") {
			t.Errorf("want st_trig:\n%s", src)
		}
	}
	p := mustImport(t, miniL5X(append([]string{"ST_Trig:BOOL"}, pulseTags...), rung, "XIC(ST_Trig)OTE(x);"))
	if src := string(p.Files["Main.ld"]); !strings.Contains(src, "a b st_trig2:R_TRIG() ( S y )") {
		t.Errorf("want a free name beside the tag ST_Trig:\n%s", src)
	}
	if _, rungs, _ := pulsePlaces[0].back(t, p); rungs[0] != rung {
		t.Errorf("written back %v", rungs)
	}
	// r_trig is the block's own name, f_trig its twin's
	p = mustImport(t, miniL5X([]string{"a:BOOL", "b:BOOL", "r:BOOL", "f:BOOL", "n:DINT"}, "XIC(a)XIC(b)ONS(r)MOVE(1,n);", "XIC(a)XIO(b)ONS(f)MOVE(2,n);"))
	for _, want := range []string{"a b r_trig2:R_TRIG() { n := 1 }", "a /b f_trig2:R_TRIG() { n := 2 }"} {
		if src := string(p.Files["Main.ld"]); !strings.Contains(src, want) {
			t.Errorf("want %s:\n%s", want, src)
		}
	}
}

// A name that is no tag is taken too where a rung kept as Logix text goes on
// naming it: a routine, a label. The instance would be refused beside it.
func TestONSPulseNameOfARoutineOrLabel(t *testing.T) {
	const sub = `<Routine Name="%s" Type="RLL"><RLLContent><Rung Number="0" Type="N"><Text><![CDATA[%s]]></Text></Rung></RLLContent></Routine>` + "\n</Routines>"
	rungs := []string{"XIC(a)XIC(b)ONS(st)MOVE(1,n);", "XIC(x)JSR(st_trig,0);", "XIC(a)XIC(x)ONS(s2)MOVE(2,n);", "XIC(x)JMP(s2_trig);", "LBL(s2_trig)XIC(a)OTE(x);"}
	doc := strings.Replace(string(miniL5X(pulseTags, rungs...)), "</Routines>", fmt.Sprintf(sub, "ST_trig", "XIC(b)OTE(y);"), 1)
	p := mustImport(t, []byte(doc))
	src := string(p.Files["Main_MainRoutine.ld"])
	for _, want := range []string{"a b st_trig2:R_TRIG() { n := 1 }", "a x s2_trig2:R_TRIG() { n := 2 }"} {
		if !strings.Contains(src, want) {
			t.Errorf("want %s:\n%s", want, src)
		}
	}
	if out, diags, err := writer.Write(src, writer.Options{Controller: "Mini", Libs: libsOf(p)}); err != nil || len(diags) > 0 {
		t.Errorf("write-back: %v %v", err, diags)
	} else if got := writtenRungs(string(out)); got != "<![CDATA["+strings.Join(rungs, "]]>\n<![CDATA[")+"]]>" {
		t.Errorf("written back:\n%s", got)
	}
	// a routine nothing calls here, and a label in another one
	doc = strings.Replace(string(miniL5X(pulseTags, rungs[0], rungs[2])), "</Routines>", fmt.Sprintf(sub, "st_trig", "XIC(x)JMP(s2_trig);"), 1)
	src = string(mustImport(t, []byte(doc)).Files["Main_MainRoutine.ld"])
	if !strings.Contains(src, "st_trig2:R_TRIG()") || !strings.Contains(src, "s2_trig2:R_TRIG()") {
		t.Errorf("want st_trig2 and s2_trig2:\n%s", src)
	}
	// the same in an Add-On Instruction
	p = mustImport(t, pulseAOI(rungs[2:]...))
	if src := string(p.Files["lib/Pulser.ld"]); !strings.Contains(src, "a x s2_trig2:R_TRIG()") {
		t.Errorf("want s2_trig2 in the block:\n%s", src)
	}
	if _, got, _ := pulsePlaces[1].back(t, p); !slices.Equal(got, rungs[2:]) {
		t.Errorf("written back %q", got)
	}
}

// One count per rise of (a AND b), whichever of the two comes last, in a
// program and behind a timer: what Logix does.
func TestONSPulseCountsEachRise(t *testing.T) {
	p := mustImport(t, miniL5X(pulseTags, "XIC(a)XIC(b)ONS(st)CTU(k,?,?);", "MOVE(k.ACC,m);", "XIC(a)XIC(b)ONS(s2)TON(t,?,?);", "XIC(t.EN)ADD(n,1,n);"))
	if src := string(p.Files["Main.ld"]); strings.Contains(src, "not imported") {
		t.Fatal(src)
	}
	rt := runsClean(t, p)
	want := int64(0)
	prev := false
	for i, in := range []struct{ a, b bool }{
		{true, false}, {true, true}, {true, true}, // a already TRUE when b rises
		{false, true}, {true, true}, // b already TRUE when a rises
		{true, false}, {false, false}, {true, true}, {true, true}, // both at once
		{false, true}, {true, false}, {false, true}, // never both
	} {
		for name, v := range map[string]bool{"a": in.a, "b": in.b} {
			if err := rt.Tags().Force(name, v); err != nil {
				t.Fatal(err)
			}
		}
		rt.Scan()
		if e := rt.Stats().LastError; e != "" {
			t.Fatal(e)
		}
		if on := in.a && in.b; on && !prev {
			want++
		}
		prev = in.a && in.b
		for _, name := range []string{"m", "n"} { // the counter's, the timer's
			if v, err := rt.Tags().ReadGlobal(name); err != nil || v.I != want {
				t.Errorf("scan %d: %s = %d, want %d (%v)", i, name, v.I, want, err)
			}
		}
	}
}

// A one-shot behind an Add-On Instruction call sits beside the held copies of
// the call's outputs (the rungs after it), and beside a split edge's: both
// come back as they were. A call behind the one-shot keeps the rung's text.
func TestONSPulseBesideAnAOICall(t *testing.T) {
	for _, c := range []struct {
		name  string
		rungs []string
		want  string
	}{
		{"a call ahead", []string{"XIC(A)Tally(Inst,2)XIC(Y)ONS(X)MOVE(1,i);"}, "A Inst:Tally(Limit := 2) Y X_trig:R_TRIG() { i := 1 }"},
		{"a call ahead with a held copy", []string{"XIC(A)Tally(Inst,2)XIC(Y)ONS(X)MOVE(1,i);", heldCnt}, "A Inst:Tally(Limit := 2, N => Cnt) Y X_trig:R_TRIG() { i := 1 }"},
		{"a held copy ahead of the one-shot's rung", []string{"XIC(A)Tally(Inst,2)OTE(Y);", heldCnt, "XIC(A)XIC(Y)ONS(X)MOVE(1,i);"}, "A Inst:Tally(Limit := 2, N => Cnt) ( Y )"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, program, back := heldTrip(t, c.rungs...)
			if !strings.Contains(program, c.want+"\n") || !strings.Contains(program, "X_trig:R_TRIG()") || strings.Contains(program, "verbatim") {
				t.Errorf("want %s in\n%s", c.want, program)
			}
			if !slices.Equal(back, c.rungs) {
				t.Errorf("written back as\n%s\nwant\n%s", strings.Join(back, "\n"), strings.Join(c.rungs, "\n"))
			}
		})
	}
	for _, rungs := range [][]string{
		{"XIC(A)XIC(Y)ONS(X)Tally(Inst,2);"},
		{"XIC(A)XIC(Y)ONS(X)Tally(Inst,2);", heldCnt},
		{"XIC(A)XIC(Y)ONS(X)Tally(Inst,2)MOVE(1,i);", heldCnt},
	} {
		t.Run(rungs[0], func(t *testing.T) {
			_, program, back := heldTrip(t, rungs...)
			if strings.Contains(program, "R_TRIG") || !strings.Contains(program, "ahead of a call of the Add-On Instruction Tally") {
				t.Errorf("want the call's rung kept as Logix text:\n%s", program)
			}
			if !slices.Equal(back, rungs) {
				t.Errorf("written back as\n%s\nwant\n%s", strings.Join(back, "\n"), strings.Join(rungs, "\n"))
			}
		})
	}
}

// Anything else that names the storage bit keeps the rung's text, as for any
// carried ONS: nautilus never writes the bit.
func TestONSPulseSharedStorageKeepsItsText(t *testing.T) {
	const rung = "XIC(a)XIC(b)ONS(%s)MOVE(1,n);"
	for _, c := range []struct{ name, st, beside string }{
		{"a contact", "st", "XIC(st)OTE(x);"},
		{"a coil", "st", "XIC(c)OTU(st);"},
		{"its word", "flags.3", "MOVE(0,flags);"},
		{"through an index", "arr[1].2", "XIC(c)MOVE(5,arr[m]);"},
		{"another one-shot", "st", "XIC(a)XIC(c)ONS(st)MOVE(2,m);"},
	} {
		for _, pl := range pulsePlaces {
			t.Run(c.name+"/"+pl.name, func(t *testing.T) {
				want := []string{fmt.Sprintf(rung, c.st), c.beside}
				p := mustImport(t, pl.doc(want...))
				src := string(p.Files[pl.file])
				if !strings.Contains(src, "RUNG r0 (* @logix verbatim") || strings.Contains(src, "R_TRIG") {
					t.Errorf("want r0 kept as Logix text:\n%s", src)
				}
				if _, rungs, _ := pl.back(t, p); !slices.Equal(rungs, want) {
					t.Errorf("written back %q, want %q", rungs, want)
				}
			})
		}
	}
	// an alias of the controller's st is no alias of the program's own st
	own := strings.Replace(string(miniL5X(pulseTags, fmt.Sprintf(rung, "st"))), "<Tags/>", "<Tags><Tag Name=\"st\" TagType=\"Base\" DataType=\"BOOL\" Constant=\"false\" ExternalAccess=\"Read/Write\"/></Tags>", 1)
	own = strings.Replace(own, "<Tags>\n", "<Tags>\n<Tag Name=\"seen\" TagType=\"Alias\" AliasFor=\"st\" ExternalAccess=\"Read/Write\"/>\n", 1)
	if src := string(mustImport(t, []byte(own)).Files["Main.ld"]); !strings.Contains(src, "a b st_trig:R_TRIG() { n := 1 }") {
		t.Errorf("want the program's own bit carried:\n%s", src)
	}
	// an alias of the bit no logic names, and a parameter of an Add-On Instruction
	doc := strings.Replace(string(miniL5X(pulseTags, fmt.Sprintf(rung, "st"))), "<Tags>\n", "<Tags>\n<Tag Name=\"seen\" TagType=\"Alias\" AliasFor=\"st\" ExternalAccess=\"Read/Write\"/>\n", 1)
	for name, p := range map[string]*Project{"Main.ld": mustImport(t, []byte(doc)), "lib/Pulser.ld": mustImport(t, pulseAOI(fmt.Sprintf(rung, "y")))} {
		if src := string(p.Files[name]); !strings.Contains(src, "RUNG r0 (* @logix verbatim") || strings.Contains(src, "R_TRIG") {
			t.Errorf("want r0 kept as Logix text:\n%s", src)
		}
	}
}

// The files of one Logix program share its scope (naut check says so), so
// two storage bits that would give one name give two.
func TestONSPulseNameAcrossRoutines(t *testing.T) {
	doc := string(miniL5X(append([]string{"arr_1:DINT"}, pulseTags...), "XIC(a)XIC(b)ONS(arr[1].2)MOVE(1,n);", "JSR(Other,0);"))
	doc = strings.Replace(doc, "</Routines>", "<Routine Name=\"Other\" Type=\"RLL\"><RLLContent><Rung Number=\"0\" Type=\"N\"><Text><![CDATA[XIC(a)XIC(c)ONS(arr_1.2)MOVE(1,m);]]></Text></Rung></RLLContent></Routine>\n</Routines>", 1)
	var all string
	for name, src := range mustImport(t, []byte(doc)).Files {
		if strings.HasSuffix(name, ".ld") {
			all += string(src)
		}
	}
	for _, want := range []string{"arr_1_2_trig:R_TRIG()", "arr_1_2_trig2:R_TRIG()"} {
		if strings.Count(all, want) != 1 {
			t.Errorf("want %s once:\n%s", want, all)
		}
	}
}

// A program of several routines gives its own tags the program's name in the
// project: an instance does not take the name one of them gets.
func TestONSPulseNameBesideAPromotedTag(t *testing.T) {
	doc := string(miniL5X([]string{"a:BOOL", "b:BOOL", "n:DINT"}, "XIC(a)XIC(b)ONS(st)MOVE(1,n);", "JSR(Other,0);"))
	doc = strings.Replace(doc, "<Tags/>", `<Tags><Tag Name="st" TagType="Base" DataType="BOOL" Constant="false" ExternalAccess="Read/Write"/><Tag Name="st_trig" TagType="Base" DataType="BOOL" Constant="false" ExternalAccess="Read/Write"/></Tags>`, 1)
	doc = strings.Replace(doc, "</Routines>", "<Routine Name=\"Other\" Type=\"RLL\"><RLLContent><Rung Number=\"0\" Type=\"N\"><Text><![CDATA[XIC(a)OTE(b);]]></Text></Rung></RLLContent></Routine>\n</Routines>", 1)
	if src := string(mustImport(t, []byte(doc)).Files["Main_MainRoutine.ld"]); !strings.Contains(src, "a b Main_st_trig2:R_TRIG() { n := 1 }") {
		t.Errorf("want Main_st_trig2, Main_st_trig being the program's tag st_trig:\n%s", src)
	}
}

// The import asks the writer and the compiler about every such rung, and
// reads and compiles its libraries for that once, not once a rung (a large
// program took minutes): again only when a block added one.
func TestONSPulseReadsTheLibrariesOnce(t *testing.T) {
	const udt = `<DataTypes><DataType Name="Cmd" Family="NoFamily" Class="User"><Members><Member Name="go" DataType="DINT" Dimension="0" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/></Members></DataType></DataTypes>`
	imported := func(n int) *Project {
		doc := strings.Replace(string(pulseAOI("XIC(a)XIC(b)ONS(st)MOVE(1,cl.go);", "XIC(a)OTE(y);")), "<DataTypes/>", udt, 1)
		doc = strings.Replace(doc, "<LocalTags>\n", "<LocalTags>\n<LocalTag Name=\"cl\" DataType=\"Cmd\" ExternalAccess=\"None\"/>\n", 1)
		tags, rungs := "", ""
		for i := range n {
			tags += fmt.Sprintf("<Tag Name=\"os%d\" TagType=\"Base\" DataType=\"BOOL\" Constant=\"false\" ExternalAccess=\"Read/Write\"/>\n", i)
			rungs += fmt.Sprintf("<Rung Number=\"%d\" Type=\"N\"><Text><![CDATA[XIC(i1)XIC(p1.y)ONS(os%d)MOVE(%d,cmd.go);]]></Text></Rung>\n", i+1, i, i)
		}
		doc = strings.Replace(doc, "<Tag Name=\"i1\"", "<Tag Name=\"cmd\" TagType=\"Base\" DataType=\"Cmd\" Constant=\"false\" ExternalAccess=\"Read/Write\"/>\n"+tags+"<Tag Name=\"i1\"", 1)
		p := mustImport(t, []byte(strings.Replace(doc, "</Rung>\n</RLLContent>\n</Routine>\n</Routines>\n</Program>", "</Rung>\n"+rungs+"</RLLContent>\n</Routine>\n</Routines>\n</Program>", 1)))
		src := string(p.Files["Main.ld"])
		for i := range n {
			if want := fmt.Sprintf("i1 p1.y os%d_trig:R_TRIG() { cmd.go := %d }", i, i); !strings.Contains(src, want) {
				t.Fatalf("want %s:\n%s", want, src)
			}
		}
		return p
	}
	// The types for the block's rung; then, with the block's file beside
	// them, the types and the block for all of the program's.
	for _, n := range []int{1, 12} {
		if p := imported(n); p.libReads != 2 || p.libTexts != 3 {
			t.Errorf("%d rungs: libraries read %d times and compiled %d, want 2 and 3", n, p.libReads, p.libTexts)
		}
	}
}

// A rung that names a block is compiled with what the block names in turn:
// without the block's own type nothing compiles, and the rung's error would
// pass for the block's.
func TestONSPulseCompilesWithTheBlocksTypes(t *testing.T) {
	doc := strings.Replace(string(pulseAOI("XIC(a)MOVE(1,cl.go);")), "<DataTypes/>", `<DataTypes><DataType Name="Cmd" Family="NoFamily" Class="User"><Members><Member Name="go" DataType="DINT" Dimension="0" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/></Members></DataType></DataTypes>`, 1)
	doc = strings.Replace(doc, "<LocalTags>\n", "<LocalTags>\n<LocalTag Name=\"cl\" DataType=\"Cmd\" ExternalAccess=\"None\"/>\n", 1)
	doc = strings.Replace(doc, "<Tag Name=\"i1\"", "<Tag Name=\"os\" TagType=\"Base\" DataType=\"BOOL\" Constant=\"false\" ExternalAccess=\"Read/Write\"/>\n<Tag Name=\"num\" TagType=\"Base\" DataType=\"DINT\" Constant=\"false\" ExternalAccess=\"Read/Write\"/>\n<Tag Name=\"i1\"", 1)
	for _, c := range []struct{ value, want string }{{"1", "i1 p1.y os_trig:R_TRIG() { num := 1 }"}, {"i1", "nautilus does not run as ladder yet"}} {
		src := string(mustImport(t, []byte(strings.Replace(doc, "Pulser(p1,i1,i1,i1);", "XIC(i1)XIC(p1.y)ONS(os)MOVE("+c.value+",num);", 1))).Files["Main.ld"])
		if !strings.Contains(src, c.want) {
			t.Errorf("want %s:\n%s", c.want, src)
		}
	}
}

// An Add-On Instruction the rung does not call has no say in it: not one
// with a rung kept as Logix text, nor one nautilus does not compile.
func TestONSPulseIgnoresOtherBlocks(t *testing.T) {
	const udt = `<DataTypes><DataType Name="Cmd" Family="NoFamily" Class="User"><Members><Member Name="go" DataType="DINT" Dimension="0" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/></Members></DataType></DataTypes>`
	for _, inBlock := range []string{"XIC(a)OTE(y);", "XIC(a)JSR(Sub,0);", "XIC(a)MOVE(a,n);"} {
		doc := strings.Replace(string(pulseAOI(inBlock)), "<DataTypes/>", udt, 1)
		doc = strings.Replace(doc, "<Tag Name=\"i1\"", "<Tag Name=\"cmd\" TagType=\"Base\" DataType=\"Cmd\" Constant=\"false\" ExternalAccess=\"Read/Write\"/>\n<Tag Name=\"i2\" TagType=\"Base\" DataType=\"BOOL\" Constant=\"false\" ExternalAccess=\"Read/Write\"/>\n<Tag Name=\"os\" TagType=\"Base\" DataType=\"BOOL\" Constant=\"false\" ExternalAccess=\"Read/Write\"/>\n<Tag Name=\"i1\"", 1)
		doc = strings.Replace(doc, "Pulser(p1,i1,i1,i1);", "XIC(i1)XIC(i2)ONS(os)MOVE(1,cmd.go);", 1)
		if src := string(mustImport(t, []byte(doc)).Files["Main.ld"]); !strings.Contains(src, "i1 i2 os_trig:R_TRIG() { cmd.go := 1 }") {
			t.Errorf("beside a block with %s:\n%s", inBlock, src)
		}
		// nor does what is wrong with the block hide the rung's own reason
		doc = strings.Replace(doc, "MOVE(1,cmd.go)", "MOVE(i1,cmd.go)", 1)
		if src := string(mustImport(t, []byte(doc)).Files["Main.ld"]); !strings.Contains(src, "nautilus does not run as ladder yet") {
			t.Errorf("a BOOL into a number beside a block with %s:\n%s", inBlock, src)
		}
	}
}

// A split program's own storage bit folds whatever its name is there: one
// that is a keyword ends in "_" in the project, and a long one is too long
// for Logix with the program's name before it.
func TestONSPulseOfAProgramsOwnTag(t *testing.T) {
	const long = "Conveyor_Discharge_Speed_Setpoint_Shift2"
	for name, want := range map[string]string{"retain": "Main_retain_", "_x": "Main__x", long: "Main_" + long} {
		doc := string(miniL5X([]string{"a:BOOL", "type:BOOL", "n:DINT"}, "XIC(a)XIC(type)ONS("+name+")MOVE(1,n);", "JSR(Other,0);"))
		doc = strings.Replace(doc, "<Tags/>", `<Tags><Tag Name="`+name+`" TagType="Base" DataType="BOOL" Constant="false" ExternalAccess="Read/Write"/></Tags>`, 1)
		doc = strings.Replace(doc, "</Routines>", "<Routine Name=\"Other\" Type=\"RLL\"><RLLContent><Rung Number=\"0\" Type=\"N\"><Text><![CDATA[XIC(a)OTE(type);]]></Text></Rung></RLLContent></Routine>\n</Routines>", 1)
		if src := string(mustImport(t, []byte(doc)).Files["Main_MainRoutine.ld"]); !strings.Contains(src, "="+want+" *)") || !strings.Contains(src, ":R_TRIG() { n := 1 }") {
			t.Errorf("want the rung as ladder on %s:\n%s", want, src)
		}
	}
}
