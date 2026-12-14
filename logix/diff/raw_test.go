package diff

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
)

type sections struct{ udts, modules, aois, tags, programs, tasks string }

func (s sections) xml() []byte {
	tasks := s.tasks
	if tasks == "" {
		tasks = `<Task Name="T" Type="PERIODIC" Rate="10" Priority="10" Watchdog="500" InhibitTask="false" DisableUpdateOutputs="false"><ScheduledPrograms><ScheduledProgram Name="P"/></ScheduledPrograms></Task>`
	}
	programs := s.programs
	if programs == "" {
		programs = prog1("")
	}
	return []byte(`<RSLogix5000Content SchemaRevision="1.0" SoftwareRevision="36.00" TargetName="C" TargetType="Controller" ContainsContext="false" ExportDate="Mon">
<Controller Name="C" ProcessorType="1756-L85E" MajorRev="36" MinorRev="11">
<DataTypes>` + s.udts + `</DataTypes>
<Modules>` + s.modules + `</Modules>
<AddOnInstructionDefinitions>` + s.aois + `</AddOnInstructionDefinitions>
<Tags>` + s.tags + `</Tags>
<Programs>` + programs + `</Programs>
<Tasks>` + tasks + `</Tasks>
</Controller></RSLogix5000Content>`)
}

// prog1 is a program P with one ladder routine; attrs go on the Program.
func prog1(attrs string) string {
	return `<Program Name="P" MainRoutineName="R" ` + attrs + `><Tags/><Routines><Routine Name="R" Type="RLL"><RLLContent>` +
		`<Rung Number="0" Type="N"><Text>XIC(a)OTE(b);</Text></Rung></RLLContent></Routine></Routines></Program>`
}

func progWith(routine string) string {
	return `<Program Name="P" MainRoutineName="R"><Tags/><Routines>` + routine + `</Routines></Program>`
}

func cmpXML(t *testing.T, up, pr sections) *Report {
	t.Helper()
	r, err := CompareXML(up.xml(), pr.xml(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestBackstopSameWhenIdentical(t *testing.T) {
	r := cmpXML(t, sections{}, sections{})
	if r.ExitCode() != 0 {
		t.Fatalf("exit %d: %+v", r.ExitCode(), r.Items)
	}
}

// What lang/l5x never reads must still not read SAME (fail closed): each
// difference below is invisible to the structured pass.
func TestBackstopCatchesWhatTheModelDoesNotRead(t *testing.T) {
	task := func(attrs string) string {
		return `<Task Name="T" Type="PERIODIC" Rate="10" ` + attrs + `><ScheduledPrograms><ScheduledProgram Name="P"/></ScheduledPrograms></Task>`
	}
	tag := func(attrs, data string) string {
		return `<Tag Name="X" TagType="Base" DataType="DINT" ` + attrs + `>` + data + `</Tag>`
	}
	udt := func(mattrs string) string {
		return `<DataType Name="U" Family="NoFamily" Class="User"><Members><Member Name="m" DataType="DINT" Dimension="0" Radix="Decimal" Hidden="false" ` + mattrs + `/></Members></DataType>`
	}
	aoi := func(pattrs, extra string) string {
		return `<AddOnInstructionDefinition Name="A" Revision="1.0" ` + extra + `><Parameters><Parameter Name="p" TagType="Base" DataType="DINT" Usage="Input" ` + pattrs + `/></Parameters></AddOnInstructionDefinition>`
	}
	mod := func(extra string) string {
		return `<Module Name="M" CatalogNumber="1756-IB16" Vendor="1" ProductType="7" ProductCode="1" Major="3" Minor="1" ParentModule="Local" ParentModPortId="1" Inhibited="false"><Ports><Port Id="1" Address="2" Type="ICP" Upstream="true"/></Ports>` + extra + `</Module>`
	}
	cases := []struct {
		name, kind, item string
		up, pr           sections
	}{
		{"task priority", "task", "T", sections{tasks: task(`Priority="1"`)}, sections{tasks: task(`Priority="2"`)}},
		{"task watchdog", "task", "T", sections{tasks: task(`Watchdog="500"`)}, sections{tasks: task(`Watchdog="600"`)}},
		{"task inhibit", "task", "T", sections{tasks: task(`InhibitTask="false"`)}, sections{tasks: task(`InhibitTask="true"`)}},
		{"task update outputs", "task", "T", sections{tasks: task(`DisableUpdateOutputs="false"`)}, sections{tasks: task(`DisableUpdateOutputs="true"`)}},
		{"program fault routine", "program", "P", sections{programs: prog1(`FaultRoutineName="F1"`)}, sections{programs: prog1(`FaultRoutineName="F2"`)}},
		{"program class", "program", "P", sections{programs: prog1(`Class="Standard"`)}, sections{programs: prog1(`Class="Safety"`)}},
		{"tag usage", "tag", "X", sections{tags: tag(`Usage="Local"`, "")}, sections{tags: tag(`Usage="Public"`, "")}},
		{"tag class", "tag", "X", sections{tags: tag(`Class="Standard"`, "")}, sections{tags: tag(`Class="Safety"`, "")}},
		{"tag L5K value", "tag", "X", sections{tags: tag("", `<Data Format="L5K"><![CDATA[5]]></Data>`)}, sections{tags: tag("", `<Data Format="L5K"><![CDATA[6]]></Data>`)}},
		{"tag force data", "tag", "X", sections{tags: tag("", `<ForceData/>`)}, sections{tags: tag("", "")}},
		{"udt member external access", "udt", "U", sections{udts: udt(`ExternalAccess="Read/Write"`)}, sections{udts: udt(`ExternalAccess="None"`)}},
		{"aoi param external access", "aoi", "A", sections{aois: aoi(`ExternalAccess="Read/Write"`, "")}, sections{aois: aoi(`ExternalAccess="None"`, "")}},
		{"aoi param constant", "aoi", "A", sections{aois: aoi(`Constant="false"`, "")}, sections{aois: aoi(`Constant="true"`, "")}},
		{"aoi prescan", "aoi", "A", sections{aois: aoi("", `ExecutePrescan="false"`)}, sections{aois: aoi("", `ExecutePrescan="true"`)}},
		{"aoi L5K default", "aoi", "A", sections{aois: strings.Replace(aoi("", ""), `Usage="Input" />`, `Usage="Input"><DefaultData Format="L5K"><![CDATA[5]]></DefaultData></Parameter>`, 1)},
			sections{aois: strings.Replace(aoi("", ""), `Usage="Input" />`, `Usage="Input"><DefaultData Format="L5K"><![CDATA[6]]></DefaultData></Parameter>`, 1)}},
		{"module RPI", "module", "M", sections{modules: mod(`<Communications><Connections><Connection Name="Data" RPI="20000"/></Connections></Communications>`)},
			sections{modules: mod(`<Communications><Connections><Connection Name="Data" RPI="5000"/></Connections></Communications>`)}},
		{"module ekey", "module", "M", sections{modules: strings.Replace(mod(""), `<Ports>`, `<EKey State="ExactMatch"/><Ports>`, 1)}, sections{modules: strings.Replace(mod(""), `<Ports>`, `<EKey State="Disabled"/><Ports>`, 1)}},
		{"module config tag", "module", "M", sections{modules: mod(`<Communications><ConfigTag ConfigSize="4"><Data Format="L5K"><![CDATA[1]]></Data></ConfigTag></Communications>`)},
			sections{modules: mod(`<Communications><ConfigTag ConfigSize="4"><Data Format="L5K"><![CDATA[2]]></Data></ConfigTag></Communications>`)}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := cmpXML(t, c.up, c.up); got.ExitCode() != 0 {
				t.Fatalf("identical documents are not SAME: %+v", got.Items)
			}
			r := cmpXML(t, c.up, c.pr)
			it := verdictOf(t, r, c.kind, c.item)
			want(t, it, Changed)
			if !strings.Contains(strings.Join(it.Details, " "), "does not examine") {
				t.Fatalf("the reason must say what happened: %v", it.Details)
			}
			if r.ExitCode() != ExitChanged {
				t.Fatalf("exit %d, want 1", r.ExitCode())
			}
		})
	}
}

// Descriptions and comments stay EQUIVALENT-TEXT, not CHANGED, under the backstop.
func TestBackstopLeavesDescriptionsAndCommentsAlone(t *testing.T) {
	rung := func(comment, text string) string {
		return progWith(`<Routine Name="R" Type="RLL"><Description><![CDATA[` + comment + `]]></Description><RLLContent>` +
			`<Rung Number="0" Type="N"><Comment><![CDATA[` + comment + `]]></Comment><Text><![CDATA[` + text + `]]></Text></Rung></RLLContent></Routine>`)
	}
	r := cmpXML(t, sections{programs: rung("one", "XIC(a)OTE(b);")}, sections{programs: rung("two", "xic( a ) OTE(b);")})
	want(t, verdictOf(t, r, "routine", "P/R"), EquivalentText)
	if r.ExitCode() != 0 {
		t.Fatalf("exit %d", r.ExitCode())
	}
}

// An upload with online edits pending says nothing about what is running:
// REFUSED, with that as the reason, never read as the last body in the file.
func TestOnlineEditsAreRefused(t *testing.T) {
	st := func(typ, line string) string {
		return `<STContent OnlineEditType="` + typ + `"><Line Number="0"><![CDATA[` + line + `]]></Line></STContent>`
	}
	pending := progWith(`<Routine Name="R" Type="ST">` + st("Original", "x := 1;") + st("Pending", "x := 2;") + `</Routine>`)
	plain := progWith(`<Routine Name="R" Type="ST"><STContent><Line Number="0"><![CDATA[x := 2;]]></Line></STContent></Routine>`)
	r := cmpXML(t, sections{programs: pending}, sections{programs: plain})
	it := verdictOf(t, r, "routine", "P/R")
	want(t, it, Refused)
	if !strings.Contains(strings.Join(it.Details, " "), "online-edit") || r.ExitCode() != ExitRefused {
		t.Fatalf("%v exit %d", it.Details, r.ExitCode())
	}
	// A rung in an edit zone too.
	zone := progWith(`<Routine Name="R" Type="RLL"><RLLContent><Rung Number="0" Type="I"><Text>XIC(a)OTE(b);</Text></Rung></RLLContent></Routine>`)
	want(t, verdictOf(t, cmpXML(t, sections{programs: zone}, sections{}), "routine", "P/R"), Refused)
}

func TestSourceProtectedIsRefused(t *testing.T) {
	prot := `<Program Name="P" MainRoutineName="R"><Tags/><Routines><EncodedData Name="R" Type="RLL" EncodedType="Routine">AAAA</EncodedData></Routines></Program>`
	r := cmpXML(t, sections{programs: prot}, sections{})
	it := verdictOf(t, r, "routine", "P/R")
	want(t, it, Refused)
	if r.ExitCode() != ExitRefused {
		t.Fatalf("exit %d", r.ExitCode())
	}
}

func TestFBDDifferenceIsNeverSame(t *testing.T) {
	fbd := func(arg string) string {
		return progWith(`<Routine Name="R" Type="FBD"><FBDContent><Sheet Number="1"><AddOnInstruction Name="B" Operand="i" ID="0"><InOutParameter Name="io" Argument="` + arg + `"/></AddOnInstruction></Sheet></FBDContent></Routine>`)
	}
	want(t, verdictOf(t, cmpXML(t, sections{programs: fbd("tagA")}, sections{programs: fbd("tagB")}), "routine", "P/R"), Changed)
	uf, _ := l5x.Parse(sections{programs: fbd("tagA")}.xml())
	pf, _ := l5x.Parse(sections{programs: fbd("tagB")}.xml())
	want(t, verdictOf(t, compareFiles(uf, pf, Options{}), "routine", "P/R"), Changed) // structured pass alone
	want(t, verdictOf(t, cmpXML(t, sections{programs: fbd("tagA")}, sections{programs: fbd("tagA")}), "routine", "P/R"), Same)
}

func TestEmptyRefuseReasonStillRefuses(t *testing.T) {
	r := compareFiles(file(prog(rll("XIC(a)OTE(b);"))), file(prog(rll("XIC(a)OTE(b);"))),
		Options{Refuse: map[string]string{"routine Main/R": ""}})
	it := verdictOf(t, r, "routine", "Main/R")
	want(t, it, Refused)
	if len(it.Details) == 0 || it.Details[0] == "" {
		t.Fatalf("a refusal must say why: %v", it.Details)
	}
}

// Whitespace inside an operand is a separator between names, not noise.
func TestOperandWhitespaceBetweenWordsIsKept(t *testing.T) {
	want(t, routineVerdict(t, rll("CMP(NOT a);"), rll("CMP(NOTa);")), Changed)
	want(t, routineVerdict(t, rll("CMP(a AND b);"), rll("CMP(aANDb);")), Changed)
	want(t, routineVerdict(t, rll("CMP(a + b);"), rll("CMP(a+b);")), EquivalentText)
}

// The structured comparison's own fields, each pinned by a case that must
// go CHANGED (these go red if that field's comparison is removed).
func TestDeclarationFieldsAreCompared(t *testing.T) {
	udt := func(m string) string {
		return `<DataType Name="U" Family="NoFamily" Class="User"><Members>` + m + `</Members></DataType>`
	}
	mem := func(attrs string) string {
		return `<Member Name="m" DataType="DINT" Dimension="0" Radix="Decimal" Hidden="false" ` + attrs + `/>`
	}
	tagA := func(attrs string) string { return `<Tag Name="X" TagType="Base" DataType="DINT" ` + attrs + `/>` }
	cases := []struct {
		name, kind, item string
		up, pr           sections
	}{
		{"task rate", "task", "T", sections{tasks: `<Task Name="T" Type="PERIODIC" Rate="10"/>`}, sections{tasks: `<Task Name="T" Type="PERIODIC" Rate="20"/>`}},
		{"task type", "task", "T", sections{tasks: `<Task Name="T" Type="PERIODIC" Rate="10"/>`}, sections{tasks: `<Task Name="T" Type="CONTINUOUS" Rate="10"/>`}},
		{"task programs", "task", "T", sections{tasks: `<Task Name="T" Type="CONTINUOUS"><ScheduledPrograms><ScheduledProgram Name="P"/></ScheduledPrograms></Task>`},
			sections{tasks: `<Task Name="T" Type="CONTINUOUS"><ScheduledPrograms><ScheduledProgram Name="Q"/></ScheduledPrograms></Task>`}},
		{"program main routine", "program", "P", sections{programs: strings.Replace(prog1(""), `MainRoutineName="R"`, `MainRoutineName="R"`, 1)}, sections{programs: strings.Replace(prog1(""), `MainRoutineName="R"`, `MainRoutineName="Z"`, 1)}},
		{"program disabled", "program", "P", sections{programs: prog1(`Disabled="false"`)}, sections{programs: prog1(`Disabled="true"`)}},
		{"tag data type", "tag", "X", sections{tags: tagA("")}, sections{tags: strings.Replace(tagA(""), "DINT", "INT", 1)}},
		{"tag dimensions", "tag", "X", sections{tags: tagA(`Dimensions="3"`)}, sections{tags: tagA(`Dimensions="4"`)}},
		{"tag constant", "tag", "X", sections{tags: tagA(`Constant="false"`)}, sections{tags: tagA(`Constant="true"`)}},
		{"tag external access", "tag", "X", sections{tags: tagA(`ExternalAccess="Read/Write"`)}, sections{tags: tagA(`ExternalAccess="None"`)}},
		{"udt member type", "udt-member", "U.m", sections{udts: udt(mem(""))}, sections{udts: udt(strings.Replace(mem(""), "DINT", "INT", 1))}},
		{"udt member dimension", "udt-member", "U.m", sections{udts: udt(mem(""))}, sections{udts: udt(strings.Replace(mem(""), `Dimension="0"`, `Dimension="2"`, 1))}},
		{"udt member order", "udt", "U", sections{udts: udt(mem("") + strings.Replace(mem(""), `Name="m"`, `Name="n"`, 1))}, sections{udts: udt(strings.Replace(mem(""), `Name="m"`, `Name="n"`, 1) + mem(""))}},
		{"aoi param usage", "aoi-param", "A.p", sections{aois: aoiP(`Usage="Input"`)}, sections{aois: aoiP(`Usage="Output"`)}},
		{"aoi param default", "aoi-param", "A.p", sections{aois: aoiD("5")}, sections{aois: aoiD("6")}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			it := verdictOf(t, cmpXML(t, c.up, c.pr), c.kind, c.item)
			want(t, it, Changed)
			// And on the structured pass alone, so the backstop cannot be
			// what makes this red.
			uf, _ := l5x.Parse(c.up.xml())
			pf, _ := l5x.Parse(c.pr.xml())
			want(t, verdictOf(t, compareFiles(uf, pf, Options{}), c.kind, c.item), Changed)
		})
	}
}

func aoiP(attrs string) string {
	return `<AddOnInstructionDefinition Name="A" Revision="1.0"><Parameters><Parameter Name="p" TagType="Base" DataType="DINT" ` + attrs + `/></Parameters></AddOnInstructionDefinition>`
}

func aoiD(v string) string {
	return `<AddOnInstructionDefinition Name="A" Revision="1.0"><Parameters><Parameter Name="p" TagType="Base" DataType="DINT" Usage="Input"><DefaultData Format="Decorated"><DataValue DataType="DINT" Radix="Decimal" Value="` + v + `"/></DefaultData></Parameter></Parameters></AddOnInstructionDefinition>`
}

// A source-protected AOI is as unreadable as a routine: REFUSED, whether
// the upload only has it or both sides do with different bytes.
func TestSourceProtectedAOIIsRefused(t *testing.T) {
	enc := func(b string) string {
		return `<EncodedData Name="A" EncodedType="AddOnInstructionDefinition">` + b + `</EncodedData>`
	}
	for _, pr := range []sections{{}, {aois: enc("BBBB")}} {
		r := cmpXML(t, sections{aois: enc("AAAA")}, pr)
		want(t, verdictOf(t, r, "aoi", "A"), Refused)
		if r.ExitCode() != ExitRefused {
			t.Fatalf("exit %d", r.ExitCode())
		}
	}
}

// An AOI's local tag is an item like any tag: an unread difference in it is CHANGED.
func TestAOILocalTagIsBackstopped(t *testing.T) {
	aoi := func(v string) string {
		return `<AddOnInstructionDefinition Name="A" Revision="1.0"><LocalTags><LocalTag Name="L" DataType="DINT"><Data Format="L5K"><![CDATA[` + v + `]]></Data></LocalTag></LocalTags></AddOnInstructionDefinition>`
	}
	r := cmpXML(t, sections{aois: aoi("5")}, sections{aois: aoi("6")})
	it := verdictOf(t, r, "tag", "AOI:A.L")
	want(t, it, Changed)
	want(t, verdictOf(t, cmpXML(t, sections{aois: aoi("5")}, sections{aois: aoi("5")}), "tag", "AOI:A.L"), Same)
}

// An item the raw pass has no canonical form for must not read SAME.
func TestMissingCanonicalFormFailsClosed(t *testing.T) {
	up, pr := &rawItems{canon: map[string]string{}}, &rawItems{canon: map[string]string{}}
	c := &cmp{items: []Item{{Kind: "gizmo", Name: "G", Verdict: Same}}}
	c.backstop(up, pr)
	want(t, c.items[0], Changed)
	if !strings.Contains(strings.Join(c.items[0].Details, " "), "not examined") {
		t.Fatalf("%v", c.items[0].Details)
	}
}

// The SDK ignores Required and Visible on an Add-On Instruction's EnableIn
// and EnableOut, and the writer does not send them: an upload that states
// them is the same definition. On any other parameter they matter.
func TestSystemParameterRequiredVisibleIsNotADifference(t *testing.T) {
	aoi := func(sysAttrs, pAttrs string) string {
		return `<AddOnInstructionDefinition Name="A" Revision="1.0"><Parameters>` +
			`<Parameter Name="EnableIn" TagType="Base" DataType="BOOL" Usage="Input" Radix="Decimal" ` + sysAttrs + ` ExternalAccess="Read Only"/>` +
			`<Parameter Name="p" TagType="Base" DataType="DINT" Usage="Input" ` + pAttrs + `/></Parameters></AddOnInstructionDefinition>`
	}
	up := sections{aois: aoi(`Required="false" Visible="false"`, `Required="true"`)}
	r := cmpXML(t, up, sections{aois: aoi(``, `Required="true"`)})
	want(t, verdictOf(t, r, "aoi", "A"), Same)
	r = cmpXML(t, up, sections{aois: aoi(``, `Required="false"`)})
	want(t, verdictOf(t, r, "aoi", "A"), Changed)
	// Only the values Logix writes: false on both. True stays a difference.
	for _, odd := range []string{`Required="true" Visible="false"`, `Required="false" Visible="true"`} {
		r = cmpXML(t, sections{aois: aoi(odd, `Required="true"`)}, sections{aois: aoi(``, `Required="true"`)})
		want(t, verdictOf(t, r, "aoi", "A"), Changed)
	}
}
