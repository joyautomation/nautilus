package importer

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/writer"
)

// An Add-On Instruction parameter's default comes across as its
// declaration's := value, and an instance carries a stored value only where
// it differs from that default. "Unset" and "explicitly 0" stay different
// all the way round: a stored 0 against a default of 27648 is `:= 0` on
// the instance and Data 0 when written back; a value the export does not
// store, or one equal to the default, leaves the instance at the default.

const gainAOI = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<RSLogix5000Content SchemaRevision="1.0" SoftwareRevision="38.01" TargetName="Tank" TargetType="Controller" ContainsContext="false" ExportDate="(pinned)">
<Controller Name="Tank" ProcessorType="1756-L85E" MajorRev="38" MinorRev="11">
<DataTypes/>
<AddOnInstructionDefinitions>
<AddOnInstructionDefinition Name="Gainer" Revision="1.0" ExecutePrescan="false" ExecutePostscan="false" ExecuteEnableInFalse="false">
<Parameters>
<Parameter Name="EnableIn" TagType="Base" DataType="BOOL" Usage="Input" Radix="Decimal" Required="false" Visible="false" ExternalAccess="Read Only"/>
<Parameter Name="EnableOut" TagType="Base" DataType="BOOL" Usage="Output" Radix="Decimal" Required="false" Visible="false" ExternalAccess="Read Only"/>
<Parameter Name="Gain" TagType="Base" DataType="DINT" Usage="Input" Radix="Decimal" Required="false" Visible="true" ExternalAccess="Read/Write">
<DefaultData Format="L5K"><![CDATA[27648]]></DefaultData>
<DefaultData Format="Decorated"><DataValue DataType="DINT" Radix="Decimal" Value="27648"/></DefaultData>
</Parameter>
<Parameter Name="Count" TagType="Base" DataType="DINT" Usage="Output" Radix="Decimal" Required="false" Visible="false" ExternalAccess="Read Only">
<DefaultData Format="L5K"><![CDATA[27648]]></DefaultData>
<DefaultData Format="Decorated"><DataValue DataType="DINT" Radix="Decimal" Value="27648"/></DefaultData>
</Parameter>
<Parameter Name="Q" TagType="Base" DataType="BOOL" Usage="Output" Radix="Decimal" Required="false" Visible="false" ExternalAccess="Read Only"/>
</Parameters>
<Routines>
<Routine Name="Logic" Type="RLL">
<RLLContent>
<Rung Number="0" Type="N">
<Text><![CDATA[OTL(Q);]]></Text>
</Rung>
</RLLContent>
</Routine>
</Routines>
</AddOnInstructionDefinition>
</AddOnInstructionDefinitions>
<Tags/>
<Programs>
<Program Name="Fill" TestEdits="false" MainRoutineName="Main" Disabled="false" UseAsFolder="false">
<Tags>
<Tag Name="Beat" TagType="Base" DataType="Gainer" Constant="false" ExternalAccess="Read/Write">
<Data Format="Decorated">
<Structure DataType="Gainer">
<DataValueMember Name="EnableIn" DataType="BOOL" Value="1"/>
<DataValueMember Name="EnableOut" DataType="BOOL" Value="0"/>
@GAIN@
@COUNT@
<DataValueMember Name="Q" DataType="BOOL" Value="0"/>
</Structure>
</Data>
</Tag>
</Tags>
<Routines>
<Routine Name="Main" Type="RLL">
<RLLContent>
<Rung Number="0" Type="N">
<Text><![CDATA[Gainer(Beat);]]></Text>
</Rung>
</RLLContent>
</Routine>
</Routines>
</Program>
<Program Name="Calc" TestEdits="false" MainRoutineName="Main" Disabled="false" UseAsFolder="false">
<Tags>
<Tag Name="Seen" TagType="Base" DataType="DINT" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="Beat2" TagType="Base" DataType="Gainer" Constant="false" ExternalAccess="Read/Write">
<Data Format="Decorated">
<Structure DataType="Gainer">
<DataValueMember Name="EnableIn" DataType="BOOL" Value="1"/>
<DataValueMember Name="EnableOut" DataType="BOOL" Value="0"/>
@GAIN@
@COUNT@
<DataValueMember Name="Q" DataType="BOOL" Value="0"/>
</Structure>
</Data>
</Tag>
</Tags>
<Routines>
<Routine Name="Main" Type="ST">
<STContent>
<Line Number="0"><![CDATA[Seen := Beat2.Count + Beat2.Gain;]]></Line>
</STContent>
</Routine>
</Routines>
</Program>
</Programs>
<Tasks>
<Task Name="MainTask" Type="CONTINUOUS" Priority="10" Watchdog="500">
<ScheduledPrograms>
<ScheduledProgram Name="Fill"/>
<ScheduledProgram Name="Calc"/>
</ScheduledPrograms>
</Task>
</Tasks>
</Controller>
</RSLogix5000Content>
`

// dataOf is the Value the written export gives member of the structure
// tag "tag", or "" when the structure has no such member.
func dataOf(doc, tag, member string) string {
	i := strings.Index(doc, `<Tag Name="`+tag+`"`)
	if i < 0 {
		return ""
	}
	rest := doc[i:]
	rest = rest[:strings.Index(rest, "</Tag>")]
	j := strings.Index(rest, `Name="`+member+`"`)
	if j < 0 {
		return ""
	}
	rest = rest[j:]
	k := strings.Index(rest, `Value="`)
	rest = rest[k+len(`Value="`):]
	return rest[:strings.Index(rest, `"`)]
}

func TestAOIParamDefaultAndInstanceInitRoundTrip(t *testing.T) {
	member := func(name, v string) string {
		if v == "" {
			return ""
		}
		return `<DataValueMember Name="` + name + `" DataType="DINT" Radix="Decimal" Value="` + v + `"/>`
	}
	for _, c := range []struct {
		name         string
		gain, cnt    string // the stored values ("" = the export stores none)
		ldDecl       string // ladder: the call has no operand for Gain, so both are carried
		stDecl       string // ST: both
		wantG, wantC string // written Data
	}{
		{"stored zero against 27648 stays an explicit zero", "0", "0", "Beat : Gainer := (Gain := 0, Count := 0);", "Beat2 : Gainer := (Gain := 0, Count := 0);", "0", "0"},
		{"stored equal to the default starts at the default", "27648", "27648", "Beat : Gainer;", "Beat2 : Gainer;", "27648", "27648"},
		{"a stored non-default value is carried", "100", "100", "Beat : Gainer := (Gain := 100, Count := 100);", "Beat2 : Gainer := (Gain := 100, Count := 100);", "100", "100"},
		{"nothing stored is unset: the default applies", "", "", "Beat : Gainer;", "Beat2 : Gainer;", "27648", "27648"},
	} {
		t.Run(c.name, func(t *testing.T) {
			doc := strings.NewReplacer("@GAIN@", member("Gain", c.gain), "@COUNT@", member("Count", c.cnt)).Replace(gainAOI)
			p := mustImport(t, []byte(doc))
			ld, st := string(p.Files["Fill.ld"]), string(p.Files["Calc.st"])
			if strings.Contains(ld, "NOT deployable") || strings.Contains(st, "NOT deployable") {
				t.Fatalf("incomplete import:\n%s\n%s", ld, st)
			}
			if !strings.Contains(ld, c.ldDecl) {
				t.Errorf("ladder: want %q in\n%s", c.ldDecl, ld)
			}
			if !strings.Contains(st, c.stDecl) {
				t.Errorf("ST: want %q in\n%s", c.stDecl, st)
			}
			var lib string
			for k, v := range p.Files {
				if strings.HasPrefix(k, "lib/") && strings.Contains(string(v), "FUNCTION_BLOCK Gainer") {
					lib = string(v)
				}
			}
			if !strings.Contains(lib, "Gain : DINT := 27648;") || !strings.Contains(lib, "Count : DINT := 27648;") {
				t.Errorf("the parameter defaults are not the declarations' :=\n%s", lib)
			}
			opts := writer.Options{Controller: "Tank", Libs: libsOf(p)}
			ldOut, diags, err := writer.Write(ld, opts)
			if err != nil || len(diags) > 0 {
				t.Fatalf("writer (ladder): %v %v", err, diags)
			}
			stOut, diags, err := writer.WriteProgram("Calc.st", st, opts)
			if err != nil || len(diags) > 0 {
				t.Fatalf("writer (ST): %v %v", err, diags)
			}
			for _, w := range []struct{ doc, tag, member, want string }{
				{string(ldOut), "Beat", "Count", c.wantC},
				{string(stOut), "Beat2", "Gain", c.wantG},
				{string(stOut), "Beat2", "Count", c.wantC},
			} {
				if got := dataOf(w.doc, w.tag, w.member); got != w.want {
					t.Errorf("written %s.%s = %q, want %q", w.tag, w.member, got, w.want)
				}
			}
			// The AOI definition keeps its default either way.
			doc2 := string(ldOut)
			if i := strings.Index(doc2, `<Parameter Name="Gain"`); i < 0 || !strings.Contains(doc2[i:i+strings.Index(doc2[i:], "</Parameter>")], `Value="27648"`) {
				t.Errorf("the written AOI lost the Gain default")
			}
		})
	}
}

// The FBD path: the fixture's Scaler gains an unwired input Trim with a
// default of 27648, declared after the outputs (usage Input, Output,
// Input: the sections re-open).
func TestAOIParamDefaultFBDRoundTrip(t *testing.T) {
	const trimParam = `<Parameter Name="Trim" TagType="Base" DataType="DINT" Usage="Input" Radix="Decimal" Required="false" Visible="true" ExternalAccess="Read/Write"><DefaultData Format="Decorated"><DataValue DataType="DINT" Radix="Decimal" Value="27648"/></DefaultData></Parameter>
</Parameters>`
	base := string(edit(t, string(fbdFixture(t)),
		"</Parameters>", trimParam,
		`<DataValueMember Name="Fault" DataType="BOOL" Value="0"/>`,
		`<DataValueMember Name="Fault" DataType="BOOL" Value="0"/>
<DataValueMember Name="Trim" DataType="DINT" Radix="Decimal" Value="27648"/>`))
	decl := func(src string) string {
		for _, l := range strings.Split(src, "\n") {
			if strings.Contains(l, "LevelScale : Scaler") {
				return strings.TrimSpace(strings.SplitN(l, ";", 2)[0])
			}
		}
		t.Fatalf("no LevelScale declaration:\n%s", src)
		return ""
	}
	stored := `<DataValueMember Name="Trim" DataType="DINT" Radix="Decimal" Value="27648"/>`
	for _, c := range []struct {
		name, member, wantDecl, wantData string
	}{
		{"zero against default", `<DataValueMember Name="Trim" DataType="DINT" Radix="Decimal" Value="0"/>`, "LevelScale : Scaler := (Trim := 0)", "0"},
		{"equal to default", stored, "LevelScale : Scaler", "27648"},
		{"not stored", "", "LevelScale : Scaler", "27648"},
	} {
		t.Run(c.name, func(t *testing.T) {
			doc := string(edit(t, base, stored+"\n", c.member+"\n"))
			p := mustImport(t, []byte(doc))
			src := string(p.Files["Line_Logic.fbd"])
			if got := decl(src); got != c.wantDecl {
				t.Errorf("declaration %q, want %q", got, c.wantDecl)
			}
			var lib string
			for k, v := range p.Files {
				if strings.HasPrefix(k, "lib/") && strings.Contains(string(v), "FUNCTION_BLOCK Scaler") {
					lib = string(v)
				}
			}
			if !strings.Contains(lib, "Trim : DINT := 27648;") ||
				strings.Index(lib, "VAR_OUTPUT") > strings.LastIndex(lib, "VAR_INPUT") {
				t.Errorf("parameters are not in definition order with their defaults:\n%s", lib)
			}
			out, diags, err := writer.WriteRoutine("Line_Logic.fbd", src, writer.Options{Controller: "Tank", Libs: libsOf(p)})
			if err != nil {
				t.Fatalf("writer: %v %v", err, diags)
			}
			if got := dataOf(string(out), "LevelScale", "Trim"); got != c.wantData {
				t.Errorf("written Trim = %q, want %q", got, c.wantData)
			}
			d := string(out)
			i := strings.Index(d, `<Tag Name="LevelScale"`)
			if i < 0 {
				t.Fatalf("written export has no LevelScale tag")
			}
			d = d[i:]
			last := -1
			for _, m := range []string{"Raw", "RawMax", "EUMax", "Value", "Fault", "Trim"} {
				j := strings.Index(d, `Name="`+m+`"`)
				if j < last {
					t.Errorf("member %s is out of definition order", m)
				}
				last = j
			}
		})
	}
}

// A controller-scoped AOI instance no program declares is a global
// instance: the tag file types it and its init: carries what differs from
// the parameters' defaults (a stored 0 against 27648 is an explicit 0).
func TestControllerAOIInstanceIsTypedWithItsInit(t *testing.T) {
	doc := strings.NewReplacer("@GAIN@", "", "@COUNT@", "").Replace(gainAOI)
	doc = string(edit(t, doc, "<Tags/>", `<Tags>
<Tag Name="Spare" TagType="Base" DataType="Gainer" Constant="false" ExternalAccess="Read/Write">
<Data Format="Decorated">
<Structure DataType="Gainer">
<DataValueMember Name="EnableIn" DataType="BOOL" Value="1"/>
<DataValueMember Name="EnableOut" DataType="BOOL" Value="0"/>
<DataValueMember Name="Gain" DataType="DINT" Radix="Decimal" Value="100"/>
<DataValueMember Name="Count" DataType="DINT" Radix="Decimal" Value="0"/>
<DataValueMember Name="Q" DataType="BOOL" Value="0"/>
</Structure>
</Data>
</Tag>
</Tags>`))
	p := mustImport(t, []byte(doc))
	y := string(p.Files["tags/logix.yaml"])
	i := strings.Index(y, "name: Spare")
	if i < 0 {
		t.Fatalf("no Spare tag:\n%s", y)
	}
	line := y[i : i+strings.Index(y[i:], "\n")]
	for _, want := range []string{"role: state", "type: Gainer", "Gain: 100", "Count: 0"} {
		if !strings.Contains(line, want) {
			t.Errorf("Spare entry %q lacks %q", line, want)
		}
	}
}

// A controller-scoped instance a rung calls is the program's declaration:
// the tag file does not also type it (one typed instance, not two), and
// a controller instance nothing calls stays typed with an init: only when
// something differs from the defaults (no `init: {}`).
func TestCalledControllerAOIInstanceIsNotTypedTwice(t *testing.T) {
	spare := func(gain, count string) string {
		return `<Tags>
<Tag Name="Spare" TagType="Base" DataType="Gainer" Constant="false" ExternalAccess="Read/Write">
<Data Format="Decorated">
<Structure DataType="Gainer">
<DataValueMember Name="EnableIn" DataType="BOOL" Value="1"/>
<DataValueMember Name="EnableOut" DataType="BOOL" Value="0"/>
<DataValueMember Name="Gain" DataType="DINT" Radix="Decimal" Value="` + gain + `"/>
<DataValueMember Name="Count" DataType="DINT" Radix="Decimal" Value="` + count + `"/>
<DataValueMember Name="Q" DataType="BOOL" Value="0"/>
</Structure>
</Data>
</Tag>
</Tags>`
	}
	base := strings.NewReplacer("@GAIN@", "", "@COUNT@", "").Replace(gainAOI)
	called := string(edit(t, base, "<Tags/>", spare("100", "0"), "Gainer(Beat);", "Gainer(Spare);"))
	p := mustImport(t, []byte(called))
	// One declaration: the program's, moved back to controller scope on
	// write-back; no tag-file entry beside it.
	if y := string(p.Files["tags/logix.yaml"]); strings.Contains(y, "name: Spare") {
		t.Errorf("a called instance is also in the tag file:\n%s", y)
	}
	if m := string(p.Files["nautilus.yaml"]); !strings.Contains(m, "controller-scoped:") || !strings.Contains(m, "Spare") {
		t.Errorf("manifest does not list Spare as controller-scoped:\n%s", m)
	}
	if ld := string(p.Files["Fill.ld"]); !strings.Contains(ld, "Spare : Gainer := (Gain := 100, Count := 0);") {
		t.Errorf("the program does not declare the instance it calls:\n%s", ld)
	}
	out, diags, err := writer.Write(string(p.Files["Fill.ld"]), writer.Options{Controller: "Tank", Libs: libsOf(p), ControllerScoped: []string{"Spare"}})
	if err != nil || len(diags) > 0 {
		t.Fatalf("writer: %v %v", err, diags)
	}
	back, err := l5x.Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	inCtrl, inProg := false, false
	for _, tg := range back.Controller.Tags {
		inCtrl = inCtrl || tg.Name == "Spare"
	}
	for _, pg := range back.Controller.Programs {
		for _, tg := range pg.Tags {
			inProg = inProg || tg.Name == "Spare"
		}
	}
	if !inCtrl || inProg {
		t.Errorf("Spare written back controller-scoped %v, program-scoped %v; want controller only", inCtrl, inProg)
	}
	// Nothing differs from the defaults: typed, with no init:.
	plain := string(edit(t, base, "<Tags/>", spare("27648", "27648")))
	y := string(mustImport(t, []byte(plain)).Files["tags/logix.yaml"])
	i := strings.Index(y, "name: Spare")
	if i < 0 {
		t.Fatalf("no Spare tag:\n%s", y)
	}
	if line := y[i : i+strings.Index(y[i:], "\n")]; strings.Contains(line, "init") || !strings.Contains(line, "type: Gainer") {
		t.Errorf("Spare entry %q: want typed with no init:", line)
	}
}
