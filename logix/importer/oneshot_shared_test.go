package importer

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/writer"
)

// importAll imports doc and returns every file it wrote, concatenated.
func importAll(t *testing.T, doc string) string {
	t.Helper()
	p := mustImport(t, []byte(doc))
	var b strings.Builder
	for _, f := range p.Files {
		b.Write(f)
	}
	return b.String()
}

func withRoutine(doc []byte, routine string) string {
	return strings.Replace(string(doc), "</Routines>", routine+"\n</Routines>", 1)
}

const otherRLL = `<Routine Name="Other" Type="RLL"><RLLContent><Rung Number="0" Type="N"><Text><![CDATA[%s]]></Text></Rung></RLLContent></Routine>`

// A tag the program named rt_… or ft_… is the program's own unless it has
// the writer's exact shape for that edge and nothing else names it, not even
// a contact: folding it away would leave a reader with a tag nothing writes,
// and a writer with no one-shot to hold off.
func TestOneShotUserEdgeNamesKeepTheirBits(t *testing.T) {
	tags := []string{"a:BOOL", "b:BOOL", "x:BOOL", "y:BOOL", "pulse:BOOL", "RT_Latch:BOOL", "RT_Latch_Q:BOOL", "rt_r0_pulse:BOOL", "rt_r1_x:BOOL", "rt_r1_x_Q:BOOL"}
	for _, c := range []struct{ name, rung, other, want string }{
		// I1: a user's storage bit named rt_ read in another routine
		{"user name read elsewhere", "XIC(a)OSR(RT_Latch,pulse);", "XIC(RT_Latch)OTE(b);", "a ( P pulse ) ( RT_Latch )"},
		// the writer's shape, but another routine reads the bit: nautilus's
		// own name for the edge, so the rung is text (net.go)
		{"writer's name read elsewhere", "XIC(a)OSR(rt_r0_pulse,pulse);", "XIC(rt_r0_pulse)OTE(b);", "@logix verbatim text: 'XIC(a)OSR(rt_r0_pulse,pulse);'"},
		// a user helper-shaped pair is the program's own
		{"user helper names", "XIC(x)OSR(RT_Latch,RT_Latch_Q);", "XIC(RT_Latch)OTE(b);", "x ( P RT_Latch_Q ) ( RT_Latch )"},
		// the writer's helper names, but another routine reads its storage
		{"writer's helper, storage read elsewhere", "XIC(x)OSR(rt_r1_x,rt_r1_x_Q);", "XIC(rt_r1_x)OTE(b);", "x ( P rt_r1_x_Q ) ( rt_r1_x )"},
		// the writer's helper names, but another routine writes its output
		{"writer's helper, output written elsewhere", "XIC(x)OSR(rt_r1_x,rt_r1_x_Q);", "XIC(b)OTE(rt_r1_x_Q);", "x ( P rt_r1_x_Q ) ( rt_r1_x )"},
		// ... or reads it: only this routine's contacts become +x
		{"writer's helper, output read elsewhere", "XIC(x)OSR(rt_r1_x,rt_r1_x_Q);", "XIC(rt_r1_x_Q)OTE(b);", "x ( P rt_r1_x_Q ) ( rt_r1_x )"},
	} {
		t.Run(c.name, func(t *testing.T) {
			src := importAll(t, withRoutine(miniL5X(tags, c.rung), strings.Replace(otherRLL, "%s", c.other, 1)))
			if !strings.Contains(src, c.want) {
				t.Errorf("want %q:\n%s", c.want, src)
			}
		})
	}
	// I1: a user rt_ name another routine writes (ladder or ST) keeps its text
	for _, other := range []string{
		strings.Replace(otherRLL, "%s", "XIC(b)OTL(RT_Latch);", 1),
		`<Routine Name="Other" Type="ST"><STContent><Line Number="0"><![CDATA[RT_Latch := b;]]></Line></STContent></Routine>`,
	} {
		src := importAll(t, withRoutine(miniL5X(tags, "XIC(a)OSR(RT_Latch,pulse);"), other))
		if !strings.Contains(src, "@logix verbatim text: 'XIC(a)OSR(RT_Latch,pulse);'") {
			t.Errorf("want the one-shot kept as its Logix text:\n%s", src)
		}
	}
	// I1: the helper fold with a third rung writing the storage bit
	src := importAll(t, string(miniL5X(tags, "XIC(x)OSR(rt_r1_x,rt_r1_x_Q);", "XIC(a)XIC(rt_r1_x_Q)OTE(y);", "XIC(b)OTU(rt_r1_x);")))
	if strings.Contains(src, "+x") {
		t.Errorf("the helper folded though another rung writes its storage bit:\n%s", src)
	}
}

// I2: a write through an alias, either way round, is a write of the
// storage bit.
func TestOneShotStorageWrittenThroughAnAlias(t *testing.T) {
	alias := func(doc []byte, name, target string) []byte {
		return []byte(strings.Replace(string(doc), "</Tags>", `<Tag Name="`+name+`" TagType="Alias" AliasFor="`+target+`" ExternalAccess="Read/Write"/>`+"\n</Tags>", 1))
	}
	tags := []string{"a:BOOL", "b:BOOL", "pulse:BOOL", "st:BOOL", "words:DINT[4]"}
	for _, c := range []struct{ name, osr, other, aliasName, target string }{
		{"an alias of the bit", "XIC(a)OSR(st,pulse);", "XIC(b)OTU(stA);", "stA", "st"},
		{"the bit is an alias", "XIC(a)OSR(stA,pulse);", "XIC(b)OTU(st);", "stA", "st"},
		{"an alias of its element", "XIC(a)OSR(words[1].0,pulse);", "XIC(b)CLR(wA);", "wA", "words[1]"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := mustImport(t, alias(miniL5X(tags, c.osr, c.other), c.aliasName, c.target))
			src := string(p.Files["Main.ld"])
			if !strings.Contains(src, "@logix verbatim text: '"+c.osr+"'") {
				t.Fatalf("want the one-shot kept as its Logix text:\n%s", src)
			}
		})
	}
	// an alias that only reads is fine
	p := mustImport(t, alias(miniL5X(tags, "XIC(a)OSR(st,pulse);", "XIC(stA)OTE(b);"), "stA", "st"))
	if src := string(p.Files["Main.ld"]); !strings.Contains(src, "a ( P pulse ) ( st )") {
		t.Errorf("want the one-shot carried:\n%s", src)
	}
}

// I3: a storage bit a variable index picks is one edge memory per element
// in Logix; the edge coil has one. Alone on its rung, it keeps its text.
func TestOneShotStorageByVariableIndex(t *testing.T) {
	tags := []string{"a:BOOL", "pulse:BOOL", "words:DINT[4]", "i:DINT"}
	osr := "XIC(a)OSR(words[i].0,pulse);"
	p := mustImport(t, miniL5X(tags, osr))
	if src := string(p.Files["Main.ld"]); !strings.Contains(src, "@logix verbatim text: '"+osr+"'") || !strings.Contains(src, "variable index") {
		t.Errorf("want the one-shot kept as its Logix text:\n%s", src)
	}
}

const pulserAOI = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<RSLogix5000Content SchemaRevision="1.0" SoftwareRevision="38.01" TargetName="Mini" TargetType="Controller" ContainsContext="false" ExportDate="(pinned)">
<Controller Name="Mini" ProcessorType="1756-L85E" MajorRev="38" MinorRev="11">
<DataTypes/>
<AddOnInstructionDefinitions>
<AddOnInstructionDefinition Name="Pulser" Revision="1.0" ExecutePrescan="true" ExecutePostscan="false" ExecuteEnableInFalse="false">
<Parameters>
<Parameter Name="EnableIn" TagType="Base" DataType="BOOL" Usage="Input" Radix="Decimal" Required="false" Visible="false" ExternalAccess="Read Only"/>
<Parameter Name="EnableOut" TagType="Base" DataType="BOOL" Usage="Output" Radix="Decimal" Required="false" Visible="false" ExternalAccess="Read Only"/>
<Parameter Name="Go" TagType="Base" DataType="BOOL" Usage="Input" Radix="Decimal" Required="false" Visible="true" ExternalAccess="Read/Write"/>
<Parameter Name="StP" TagType="Base" DataType="BOOL" Usage="Input" Radix="Decimal" Required="false" Visible="true" ExternalAccess="Read/Write"/>
<Parameter Name="Q" TagType="Base" DataType="BOOL" Usage="Output" Radix="Decimal" Required="false" Visible="true" ExternalAccess="Read Only"/>
<Parameter Name="StOut" TagType="Alias" AliasFor="stA" Usage="Output" Radix="Decimal" Required="false" Visible="true" ExternalAccess="Read Only"/>
</Parameters>
<LocalTags>
<LocalTag Name="st" DataType="BOOL" Radix="Decimal" ExternalAccess="None"/>
<LocalTag Name="stA" DataType="BOOL" Radix="Decimal" ExternalAccess="None"/>
</LocalTags>
<Routines>
<Routine Name="Logic" Type="RLL">
<RLLContent>
<Rung Number="0" Type="N"><Text><![CDATA[@OSR@]]></Text></Rung>
</RLLContent>
</Routine>
@PRESCAN@
</Routines>
</AddOnInstructionDefinition>
</AddOnInstructionDefinitions>
<Tags/>
<Programs>
<Program Name="Main" TestEdits="false" MainRoutineName="MainRoutine" Disabled="false" UseAsFolder="false">
<Tags>
<Tag Name="P1" TagType="Base" DataType="Pulser" Constant="false" ExternalAccess="Read/Write"/>
</Tags>
<Routines>
<Routine Name="MainRoutine" Type="RLL">
<RLLContent>
<Rung Number="0" Type="N"><Text><![CDATA[Pulser(P1,0,0,0,0);]]></Text></Rung>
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
`

// m2: in an Add-On Instruction, a storage bit every caller can write (a
// parameter, or a local an Alias parameter names) keeps its text, and so
// does one the Prescan routine writes. A local nothing else names is
// carried.
func TestOneShotStorageInAnAOI(t *testing.T) {
	prescan := `<Routine Name="Prescan" Type="RLL"><RLLContent><Rung Number="0" Type="N"><Text><![CDATA[OTL(st);]]></Text></Rung></RLLContent></Routine>`
	for _, c := range []struct {
		name, osr, prescan string
		carried            bool
	}{
		{"a local", "XIC(Go)OSR(st,Q);", "", true},
		{"an input parameter", "XIC(Go)OSR(StP,Q);", "", false},
		{"a local an alias parameter names", "XIC(Go)OSR(stA,Q);", "", false},
		{"a local the Prescan routine writes", "XIC(Go)OSR(st,Q);", prescan, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			doc := strings.Replace(strings.Replace(pulserAOI, "@OSR@", c.osr, 1), "@PRESCAN@", c.prescan, 1)
			src := importAll(t, doc)
			verbatim := strings.Contains(src, "@logix verbatim text: '"+c.osr+"'")
			if c.carried == verbatim {
				t.Errorf("carried %v, want %v:\n%s", !verbatim, c.carried, src)
			}
		})
	}
}

// The writer names an edge's helper from the nautilus spelling of its
// contact, which a block member respells in Logix (+T1.Q is XIC(T1.DN)):
// the helper still folds back into the edge contact.
func TestEdgeHelperOnARespelledMember(t *testing.T) {
	src := "PROGRAM Main\nVAR_EXTERNAL\n    A : BOOL;\n    Y : BOOL;\n    G : BOOL;\nEND_VAR\nVAR\n    T1 : TON;\nEND_VAR\nLD\n  RUNG r0\n    G T1:TON(PT := T#1s)\n  RUNG r1\n    A +T1.Q ( Y )\nEND_LD\nEND_PROGRAM\n"
	out, diags, err := writer.Write(src, writer.Options{Controller: "Mini"})
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	if !strings.Contains(string(out), "XIC(T1.DN)OSR(") {
		t.Fatalf("want the helper on T1.DN:\n%s", writtenRungs(string(out)))
	}
	p := mustImport(t, out)
	got := string(p.Files["Main.ld"])
	if !strings.Contains(got, "A +T1.Q ( Y )") || strings.Contains(got, "rt_") {
		t.Errorf("want the edge contact back, no helper bits:\n%s", got)
	}
}

// A rung kept as Logix text that only reads a carried one-shot's storage
// bit is no second writer: an import's own output writes back.
func TestCarriedOneShotBesideAVerbatimReader(t *testing.T) {
	tags := []string{"a:BOOL", "pulse:BOOL", "p1:BOOL", "st:BOOL", "words:DINT[4]", "i:DINT"}
	rungs := []string{"XIC(a)OSR(st,pulse);", "XIC(st)OSR(words[i].0,p1);"}
	p := mustImport(t, miniL5X(tags, rungs...))
	src := string(p.Files["Main.ld"])
	if !strings.Contains(src, "@logix OSR st") || !strings.Contains(src, "@logix verbatim") {
		t.Fatalf("want one carried, one kept as text:\n%s", src)
	}
	out, diags, err := writer.Write(src, writer.Options{Controller: "Mini", Libs: libsOf(p)})
	if err != nil || len(diags) > 0 {
		t.Fatalf("write-back: %v %v", err, diags)
	}
	for _, r := range rungs {
		if !strings.Contains(string(out), "<![CDATA["+r+"]]>") {
			t.Errorf("written back without %s:\n%s", r, writtenRungs(string(out)))
		}
	}
}

// In a program of several routines a program tag is promoted (y is
// Main_y), and the writer names an edge on it from that name: a trailing
// ( N Main_y ) goes out as OSF(ft_r0_Main_y,y) and comes back as itself
// (the promoted name ends in the Logix one).
func TestWrittenEdgeCoilOnAPromotedTag(t *testing.T) {
	doc := string(miniL5X([]string{"a:BOOL", "z:BOOL"}, "XIC(a)OSF(ft_r0_Main_y,y);"))
	doc = strings.Replace(doc, "<Tags/>\n<Routines>", `<Tags><Tag Name="y" TagType="Base" DataType="BOOL" ExternalAccess="Read/Write"/><Tag Name="ft_r0_Main_y" TagType="Base" DataType="BOOL" ExternalAccess="Read/Write"/></Tags>`+"\n<Routines>", 1)
	p := mustImport(t, []byte(withRoutine([]byte(doc), strings.Replace(otherRLL, "%s", "XIC(a)OTE(z);", 1))))
	src := string(p.Files["Main_MainRoutine.ld"])
	if !strings.Contains(src, "a ( N Main_y )\n") || strings.Contains(src, "ft_r0") {
		t.Errorf("want the edge coil back, no storage coil:\n%s", src)
	}
}
