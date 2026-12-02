package importer

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/plcopen"
	"github.com/joyautomation/nautilus/lang/st"
)

const fixtures = "../../lang/plcopen/testdata/"

func imp(t *testing.T, name string) *Project {
	t.Helper()
	f, err := plcopen.ParseFile(fixtures + name)
	if err != nil {
		t.Fatal(err)
	}
	p, err := Import(f, Options{Source: name})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func noteWith(p *Project, owner, reason, text string) bool {
	for _, n := range p.Notes {
		if n.Owner == owner && n.Reason == reason && strings.Contains(n.Text, text) {
			return true
		}
	}
	return false
}

func TestTypesFile(t *testing.T) {
	p := imp(t, "plain_st.xml")
	src := string(p.Files["lib/codesys_types.st"])
	if p.Types != 2 {
		t.Fatalf("types = %d:\n%s", p.Types, src)
	}
	for _, want := range []string{
		"TYPE Mode : (Off := 0, Auto := 1, Manual := 2);\nEND_TYPE",
		"TYPE Motor : STRUCT\n  Run : BOOL;\n  Speed : REAL := 0.0;\n  Hist : ARRAY[0..3] OF INT;\nEND_STRUCT;\nEND_TYPE",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("missing %q in:\n%s", want, src)
		}
	}
	// The file is real ST: it parses, which is what a compiler would say.
	if _, err := st.Parse(src); err != nil {
		t.Errorf("generated types do not parse: %v", err)
	}
}

func TestTypesBeyondTheBasics(t *testing.T) {
	p := imp(t, "graph_extras.xml")
	src := string(p.Files["lib/codesys_types.st"])
	for _, want := range []string{
		"TYPE Level : (Lo := 0, Hi := 1) INT;",
		"TYPE Pct : INT := 50;", // a subrange is its base type
		"TYPE Tag16 : STRING;",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("missing %q in:\n%s", want, src)
		}
	}
	if !noteWith(p, "Pct", "type", "subrange 0..100 is not enforced") {
		t.Errorf("no note about the dropped subrange bounds: %v", p.Notes)
	}
	if !noteWith(p, "Tag16", "type", "STRING length 16 is not enforced") {
		t.Errorf("no note about the dropped string length: %v", p.Notes)
	}
	if !noteWith(p, "Cfg.Gains", "init", "not a single literal") {
		t.Errorf("no note about the array member's initial value: %v", p.Notes)
	}
	if _, err := st.Parse(src); err != nil {
		t.Errorf("generated types do not parse: %v\n%s", err, src)
	}
}

func TestGlobalsBecomeTagsAndConstants(t *testing.T) {
	p := imp(t, "plain_st.xml")
	tags := string(p.Files["tags/codesys.yaml"])
	for _, want := range []string{
		"- { name: Level, role: state, type: INT, init: 0 }",
		"- { name: StartCmd, role: state, type: BOOL, init: false }",
	} {
		if !strings.Contains(tags, want) {
			t.Errorf("tag file lacks %q:\n%s", want, tags)
		}
	}
	if p.Tags != 2 || p.Constants != 1 {
		t.Errorf("counts: %d tags, %d constants", p.Tags, p.Constants)
	}
	c := string(p.Files["lib/codesys_constants.st"])
	if !strings.Contains(c, "VAR_GLOBAL CONSTANT\n  MaxSpeed : REAL := 1500.0;\nEND_VAR") {
		t.Errorf("constants file:\n%s", c)
	}
	if _, err := st.Parse(c); err != nil {
		t.Errorf("constants do not parse: %v", err)
	}
}

func TestGlobalRetainPersistentAndCollisions(t *testing.T) {
	const doc = `<project xmlns="` + plcopen.Namespace + `"><types><dataTypes/><pous/></types><instances><configurations><configuration name="C"><resource name="R">
<globalVars name="GVL_A" retain="true"><variable name="Hours"><type><REAL/></type></variable><variable name="Same"><type><INT/></type><initialValue><simpleValue value="7"/></initialValue></variable></globalVars>
<globalVars name="GVL_B" persistent="true"><variable name="Count"><type><DINT/></type></variable><variable name="Same"><type><INT/></type></variable></globalVars>
<globalVars><variable name="Clock"><type><TIME/></type></variable><variable name="Hw" address="%IX0.0"><type><BOOL/></type></variable></globalVars>
</resource></configuration></configurations></instances></project>`
	f, err := plcopen.Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	p, err := Import(f, Options{})
	if err != nil {
		t.Fatal(err)
	}
	tags := string(p.Files["tags/codesys.yaml"])
	for _, want := range []string{
		"- { name: Hours, role: state, type: REAL, init: 0.0, retain: true }",
		"- { name: Count, role: state, type: DINT, init: 0, retain: true }",
		"- { name: Same, role: state, type: INT, init: 7, retain: true }",
		"- { name: GVL_B_Same, role: state, type: INT, init: 0, retain: true }",
		"- { name: Hw, role: state, type: BOOL, init: false }",
	} {
		if !strings.Contains(tags, want) {
			t.Errorf("tag file lacks %q:\n%s", want, tags)
		}
	}
	if !strings.Contains(tags, `- { name: Clock, role: state, type: TIME, init: "T#0s" }`) {
		t.Errorf("a TIME global is carried as a TIME tag:\n%s", tags)
	}
	if got := strings.Join(p.Retained, ","); got != "Count,GVL_B_Same,Hours,Same" {
		t.Errorf("retained = %q", got)
	}
	if !noteWith(p, "", "retain", "4 retained tags (Count, GVL_B_Same, Hours, Same) are only kept across a restart because nautilus.yaml has a retain: section (`retain: {}`); keep that line") {
		t.Errorf("the report does not tell the person a retain: section is needed: %v", p.Notes)
	}
	for _, want := range []struct{ owner, reason, text string }{
		{"Same", "rename", "imported as GVL_B_Same, and a program's GVL_B.Same becomes GVL_B_Same"},
		{"Count", "retain", "survives a program download"},
		{"Hw", "address", "%IX0.0 is not carried"},
	} {
		if !noteWith(p, want.owner, want.reason, want.text) {
			t.Errorf("no note %+v in %v", want, p.Notes)
		}
	}
}

func TestTasks(t *testing.T) {
	p := imp(t, "plain_st.xml")
	if len(p.Tasks) != 1 {
		t.Fatalf("tasks: %+v", p.Tasks)
	}
	tk := p.Tasks[0]
	if tk.Resource != "Res" || tk.Name != "Fast" || tk.Scan != "20ms" || len(tk.Instances) != 1 || tk.Instances[0].TypeName != "Main" {
		t.Errorf("task: %+v", tk)
	}
	if !noteWith(p, "Res/Fast", "task", "priority 1 is not carried") {
		t.Errorf("no priority note: %v", p.Notes)
	}
}

func TestTaskIntervalsAndRefusals(t *testing.T) {
	for lit, want := range map[string]string{
		"T#20ms": "20ms", "T#1s": "1s", "T#1s500ms": "1500ms", "TIME#2m": "120s", "t#100us": "100us",
		"T#1.5s": "1500ms", "T#1h": "3600s", "T#1_000ms": "1s",
	} {
		if got, ok := scanOf(lit); !ok || got != want {
			t.Errorf("scanOf(%q) = %q, %v; want %q", lit, got, ok, want)
		}
	}
	for _, lit := range []string{"", "20ms", "T#", "T#ms", "T#5x", "T#0s", "DT#2020-01-01"} {
		if got, ok := scanOf(lit); ok {
			t.Errorf("scanOf(%q) = %q, want a refusal", lit, got)
		}
	}
	const doc = `<project xmlns="` + plcopen.Namespace + `"><types><dataTypes/><pous/></types><instances><configurations><configuration name="C"><resource name="R">
<task name="Ev" single="Start"><pouInstance name="a" typeName="A"/></task>
<task name="Free"><pouInstance name="b" typeName="B"/></task>
<task name="Odd" interval="soon"><pouInstance name="c" typeName="C"/></task>
</resource></configuration></configurations></instances></project>`
	f, _ := plcopen.Parse([]byte(doc))
	p, _ := Import(f, Options{})
	if len(p.Tasks) != 0 {
		t.Errorf("unschedulable tasks were kept: %+v", p.Tasks)
	}
	for owner, text := range map[string]string{"R/Ev": "event task", "R/Free": "free-running", "R/Odd": "not a time literal"} {
		if !noteWith(p, owner, "task", text) {
			t.Errorf("no %q note for %s: %v", text, owner, p.Notes)
		}
	}
}

func TestNothingIsSilent(t *testing.T) {
	p := imp(t, "unknown_adddata.xml")
	if !noteWith(p, "", "addData", "3 vendor addData blocks") {
		t.Errorf("vendor content not reported: %v", p.Notes)
	}
	// The one POU carries a method in addData: it is refused, not silently
	// imported without its method.
	if !noteWith(p, "Fb1", "pou", "object-oriented ST") {
		t.Errorf("a POU with methods in addData was not refused: %v", p.Notes)
	}
	if len(p.Files) != 1 || p.Files["nautilus.yaml"] == nil || p.Imported != 0 || p.POUs != 1 {
		t.Errorf("files %v, imported %d of %d", p.Files, p.Imported, p.POUs)
	}
	if got := strings.Join(p.Reasons(), ";"); got != "addData (1);pou (1)" {
		t.Errorf("reasons = %q", got)
	}
}

func TestPointerTypeIsRefusedByName(t *testing.T) {
	const doc = `<project xmlns="` + plcopen.Namespace + `"><types><dataTypes><dataType name="P"><baseType><pointer><baseType><INT/></baseType></pointer></baseType></dataType></dataTypes><pous/></types></project>`
	f, _ := plcopen.Parse([]byte(doc))
	p, _ := Import(f, Options{})
	if !noteWith(p, "P", "type", "POINTER type is not supported yet (#713)") || p.Types != 0 {
		t.Errorf("notes: %v, types %d", p.Notes, p.Types)
	}
}

func TestWStringIsRefusedByName(t *testing.T) {
	const doc = `<project xmlns="` + plcopen.Namespace + `"><types><dataTypes><dataType name="W"><baseType><wstring/></baseType></dataType></dataTypes><pous/></types></project>`
	f, _ := plcopen.Parse([]byte(doc))
	p, _ := Import(f, Options{})
	if !noteWith(p, "W", "type", "WSTRING is not supported") || p.Types != 0 {
		t.Errorf("notes: %v, types %d", p.Notes, p.Types)
	}
}

func parseDoc(t *testing.T, globals, types string) *Project {
	t.Helper()
	doc := `<project xmlns="` + plcopen.Namespace + `"><types><dataTypes>` + types + `</dataTypes><pous/></types><instances><configurations><configuration name="C"><resource name="R">` +
		globals + `</resource></configuration></configurations></instances></project>`
	f, err := plcopen.Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	p, err := Import(f, Options{})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestTagsOfTypesTheExportDoesNotDeclareAreRefused(t *testing.T) {
	p := parseDoc(t, `<globalVars>
<variable name="Timer"><type><derived name="TON"/></type></variable>
<variable name="Lib"><type><derived name="LibStruct"/></type></variable>
<variable name="Ptr"><type><derived name="Gone"/></type></variable>
<variable name="Ok"><type><derived name="Good"/></type></variable>
</globalVars>`, `<dataType name="Good"><baseType><struct><variable name="a"><type><INT/></type></variable></struct></baseType></dataType>
<dataType name="UsesUses"><baseType><struct><variable name="u"><type><derived name="Uses"/></type></variable></struct></baseType></dataType>
<dataType name="Uses"><baseType><struct><variable name="g"><type><derived name="Gone"/></type></variable></struct></baseType></dataType>
<dataType name="Gone"><baseType><pointer><baseType><INT/></baseType></pointer></baseType></dataType>`)
	tags := string(p.Files["tags/codesys.yaml"])
	if !strings.Contains(tags, "name: Ok, role: state, type: Good") {
		t.Errorf("a tag of a declared type was lost:\n%s", tags)
	}
	for _, bad := range []string{"Timer", "Lib", "Ptr"} {
		if strings.Contains(tags, "name: "+bad+",") {
			t.Errorf("%s was written though its type cannot load:\n%s", bad, tags)
		}
	}
	for _, w := range []struct{ owner, text string }{
		{"Timer", "TON is not a type the export declares"},
		{"Lib", "LibStruct is not a type the export declares"},
		{"Ptr", "Gone was not imported"},
		{"Gone", "POINTER type is not supported yet"},
		{"Uses.g", "Gone was not imported"},
		{"UsesUses.u", "Uses was not imported"},
	} {
		if !noteWith(p, w.owner, "type", w.text) {
			t.Errorf("no note %q for %s: %v", w.text, w.owner, p.Notes)
		}
	}
	src := string(p.Files["lib/codesys_types.st"])
	if strings.Contains(src, "Uses") || strings.Contains(src, "Gone") || !strings.Contains(src, "TYPE Good") {
		t.Errorf("types file:\n%s", src)
	}
}

func TestStringsAndIntegerLiterals(t *testing.T) {
	p := parseDoc(t, `<globalVars>
<variable name="Name"><type><string/></type><initialValue><simpleValue value="'it$'s $41'"/></initialValue></variable>
<variable name="Hex"><type><INT/></type><initialValue><simpleValue value="16#FF"/></initialValue></variable>
<variable name="Typed"><type><DINT/></type><initialValue><simpleValue value="DINT#-5"/></initialValue></variable>
<variable name="Bin"><type><BYTE/></type><initialValue><simpleValue value="2#1010_0001"/></initialValue></variable>
<variable name="Pi"><type><REAL/></type><initialValue><simpleValue value="REAL#3.5"/></initialValue></variable>
<variable name="Wait"><type><TIME/></type><initialValue><simpleValue value="T#1s500ms"/></initialValue></variable>
<variable name="Bad"><type><INT/></type><initialValue><simpleValue value="SomeConst"/></initialValue></variable>
</globalVars>
<globalVars constant="true"><variable name="Greeting"><type><string/></type><initialValue><simpleValue value="hello"/></initialValue></variable></globalVars>`,
		`<dataType name="Msg"><baseType><string/></baseType><initialValue><simpleValue value="it's"/></initialValue></dataType>`)
	tags := string(p.Files["tags/codesys.yaml"])
	for _, want := range []string{
		`name: Name, role: state, type: STRING, init: "it's A"`,
		"name: Hex, role: state, type: INT, init: 255",
		"name: Typed, role: state, type: DINT, init: -5",
		"name: Bin, role: state, type: BYTE, init: 161",
		"name: Pi, role: state, type: REAL, init: 3.5",
		`name: Wait, role: state, type: TIME, init: "T#1s500ms"`,
		"name: Bad, role: state, type: INT, init: 0",
	} {
		if !strings.Contains(tags, want) {
			t.Errorf("tag file lacks %q:\n%s", want, tags)
		}
	}
	if !noteWith(p, "Bad", "init", "SomeConst") {
		t.Errorf("an init that is not a literal is not reported: %v", p.Notes)
	}
	c := string(p.Files["lib/codesys_constants.st"])
	if !strings.Contains(c, "Greeting : STRING := 'hello';") {
		t.Errorf("an unquoted string constant must be quoted:\n%s", c)
	}
	ty := string(p.Files["lib/codesys_types.st"])
	if !strings.Contains(ty, "TYPE Msg : STRING := 'it$'s';") {
		t.Errorf("a string type init is quoted and escaped:\n%s", ty)
	}
	if _, err := st.Parse(ty); err != nil {
		t.Errorf("types do not parse: %v", err)
	}
}

func TestRenamedTagNeverCollidesWithAnotherTag(t *testing.T) {
	p := parseDoc(t, `<globalVars><variable name="B_X"><type><INT/></type></variable></globalVars>
<globalVars name="A"><variable name="X"><type><INT/></type></variable></globalVars>
<globalVars name="B"><variable name="X"><type><INT/></type></variable></globalVars>
<globalVars><variable name="X"><type><INT/></type></variable></globalVars>`, "")
	tags := string(p.Files["tags/codesys.yaml"])
	if tags == "" {
		t.Fatalf("the tag file was dropped; notes: %v", p.Notes)
	}
	// B_X taken first, X from A, B's X renamed past the taken B_X, and a
	// later plain X reported rather than written twice.
	for _, want := range []string{"name: B_X,", "name: X,", "name: B_X_2,"} {
		if !strings.Contains(tags, want) {
			t.Errorf("tag file lacks %q:\n%s", want, tags)
		}
	}
	if p.Tags != 3 || !noteWith(p, "X", "rename", "declared twice") {
		t.Errorf("tags = %d, notes %v", p.Tags, p.Notes)
	}
}

func TestScanOfMoreCases(t *testing.T) {
	for lit, want := range map[string]string{"T#1d": "86400s", "T#1.5ms": "1500us", "t#20MS": "20ms"} {
		if got, ok := scanOf(lit); !ok || got != want {
			t.Errorf("scanOf(%q) = %q, %v; want %q", lit, got, ok, want)
		}
	}
	if got, ok := scanOf("T#-5s"); ok {
		t.Errorf("a negative interval was read as %q", got)
	}
}

func TestUnquoteStringEscapes(t *testing.T) {
	for in, want := range map[string]string{
		`'a$$b'`: "a$b", `'$'q$''`: "'q'", `'x$Ly'`: "x\ny", `'$T|'`: "\t|", `'$7F'`: "\x7f", `'plain'`: "plain", `bare`: "bare", `'$z'`: "$z",
	} {
		if got := unquoteString(in); got != want {
			t.Errorf("unquoteString(%s) = %q, want %q", in, got, want)
		}
	}
}

func TestNoRetainNoteWithoutRetainedTags(t *testing.T) {
	p := imp(t, "plain_st.xml")
	for _, n := range p.Notes {
		if n.Reason == "retain" {
			t.Errorf("a project with no retained globals was told to add a retain: section: %v", n)
		}
	}
}

func TestSTPOUsBecomeFiles(t *testing.T) {
	p := imp(t, "plain_st.xml")
	if p.POUs != 3 || p.Imported != 3 {
		t.Fatalf("%d of %d POUs imported: %v", p.Imported, p.POUs, p.Notes)
	}
	main := string(p.Files["Main.st"])
	for _, want := range []string{
		"PROGRAM Main\nVAR\n  M : Motor;\n  P : Pulse;\n  Cur : Mode;\nEND_VAR\n",
		"VAR RETAIN\n  Total : DINT;\nEND_VAR\n",
		"P(Enable := StartCmd);",
		"END_PROGRAM\n",
	} {
		if !strings.Contains(main, want) {
			t.Errorf("Main.st lacks %q:\n%s", want, main)
		}
	}
	if strings.Contains(main, "MaxSpeed :") {
		t.Errorf("a global constant was declared again in the program (naut check: duplicate constant):\n%s", main)
	}
	if fn := string(p.Files["lib/Scale.st"]); !strings.Contains(fn, "FUNCTION Scale : REAL\nVAR_INPUT\n  Raw : INT;\n  Span : REAL;\nEND_VAR\n") {
		t.Errorf("Scale.st:\n%s", fn)
	}
	if fb := string(p.Files["lib/Pulse.st"]); !strings.Contains(fb, "FUNCTION_BLOCK Pulse\nVAR_INPUT\n  Enable : BOOL;\nEND_VAR\nVAR_OUTPUT\n  Q : BOOL;\nEND_VAR\nVAR\n  T1 : TON;\n  Count : DINT := 0;\nEND_VAR\n") {
		t.Errorf("Pulse.st:\n%s", fb)
	}
	m := string(p.Files["nautilus.yaml"])
	for _, want := range []string{"name: plainst\n", "tasks:\n  - program: Main.st\n    scan: 20ms\n", "tag-files: [tags/codesys.yaml]\n", "retain: {}\n"} {
		if !strings.Contains(m, want) {
			t.Errorf("manifest lacks %q:\n%s", want, m)
		}
	}
	for _, f := range []string{"Main.st", "lib/Scale.st", "lib/Pulse.st"} {
		if _, err := st.Parse(string(p.Files[f])); err != nil {
			t.Errorf("%s does not parse: %v", f, err)
		}
	}
}

func TestSFCPOUBecomesAFile(t *testing.T) {
	p := imp(t, "plain_graphical.xml")
	if p.Imported != 3 || p.POUs != 3 {
		t.Errorf("imported %d of %d: %v", p.Imported, p.POUs, p.Notes)
	}
	want := "SFC\n  INITIAL_STEP Idle:\n  END_STEP\n  STEP Open:\n    N OpenValve;\n  END_STEP\n" +
		"  TRANSITION t2 FROM Idle TO Open := Go;\n  END_TRANSITION\n" +
		"  TRANSITION t5 FROM Open TO Idle := Open.T >= T#3s;\n  END_TRANSITION\n" +
		"  ACTION OpenValve:\n    Valve := TRUE;\n  END_ACTION\nEND_SFC\n"
	if got := string(p.Files["Seq.sfc"]); !strings.Contains(got, want) {
		t.Errorf("Seq.sfc:\n%s", got)
	}
	for _, n := range p.Notes {
		if strings.Contains(n.Text, "action(s) are not imported") || strings.Contains(n.Text, "named transition(s) are not imported") {
			t.Errorf("an SFC's actions are imported, not dropped: %v", n)
		}
	}
}

func TestQualifiedGlobalsAreRewritten(t *testing.T) {
	const doc = `<project xmlns="` + plcopen.Namespace + `" xmlns:xhtml="http://www.w3.org/1999/xhtml"><types><dataTypes/><pous>
<pou name="P" pouType="program"><interface><localVars><variable name="x"><type><INT/></type></variable></localVars></interface>
<body><ST><xhtml:p><![CDATA[x := GVL_A.Speed + gvl_b.Speed; (* GVL_A.Speed stays *) y := 'GVL_A.Speed'; x := MyGVL_A.Speed; GVL_A.Nope := 1; x := m.GVL_A.Speed;]]></xhtml:p></ST></body></pou></pous></types>
<instances><configurations><configuration name="C"><resource name="R">
<globalVars name="GVL_A"><variable name="Speed"><type><INT/></type></variable></globalVars>
<globalVars name="GVL_B"><variable name="Speed"><type><INT/></type></variable></globalVars>
</resource></configuration></configurations></instances></project>`
	f, err := plcopen.Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	p, _ := Import(f, Options{})
	got := string(p.Files["P.st"])
	for _, want := range []string{"x := Speed + GVL_B_Speed;", "(* GVL_A.Speed stays *)", "'GVL_A.Speed'", "MyGVL_A.Speed", "GVL_A.Nope := 1;", "x := m.GVL_A.Speed;"} {
		if !strings.Contains(got, want) {
			t.Errorf("P.st lacks %q:\n%s", want, got)
		}
	}
}

func TestSchedulingEdgeCases(t *testing.T) {
	const doc = `<project xmlns="` + plcopen.Namespace + `" xmlns:xhtml="http://www.w3.org/1999/xhtml"><types><dataTypes/><pous>
<pou name="A" pouType="program"><interface/><body><ST><xhtml:p>;</xhtml:p></ST></body></pou>
<pou name="B" pouType="program"><interface/><body><ST><xhtml:p>;</xhtml:p></ST></body></pou>
<pou name="Lad" pouType="program"><interface/><body><LD/></body></pou>
</pous></types><instances><configurations><configuration name="C"><resource name="R">
<task name="T" interval="T#10ms"><pouInstance name="a1" typeName="A"/><pouInstance name="a2" typeName="A"/><pouInstance name="l" typeName="Lad"/></task>
</resource></configuration></configurations></instances></project>`
	f, err := plcopen.Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	p, _ := Import(f, Options{Name: "demo"})
	m := string(p.Files["nautilus.yaml"])
	if !strings.Contains(m, "name: demo\ntasks:\n  - program: A.st\n    scan: 10ms\n") || strings.Contains(m, "B.st") || strings.Contains(m, "Lad") {
		t.Errorf("manifest:\n%s", m)
	}
	for _, w := range []struct{ owner, text string }{
		{"R/T", "a second instance of the program A is not carried"},
		{"R/T", "the program Lad is not imported, so it is not scheduled"},
		{"B", "no task runs this program"},
	} {
		if !noteWith(p, w.owner, "task", w.text) {
			t.Errorf("no note %q for %s: %v", w.text, w.owner, p.Notes)
		}
	}
}

func pouDoc(t *testing.T, types, pous, globals string) *Project {
	t.Helper()
	doc := `<project xmlns="` + plcopen.Namespace + `" xmlns:xhtml="http://www.w3.org/1999/xhtml"><types><dataTypes>` + types + `</dataTypes><pous>` + pous + `</pous></types><instances><configurations><configuration name="C"><resource name="R">` + globals + `</resource></configuration></configurations></instances></project>`
	f, err := plcopen.Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	p, err := Import(f, Options{})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func stPOU(name, kind, iface, body string) string {
	return `<pou name="` + name + `" pouType="` + kind + `"><interface>` + iface + `</interface><body><ST><xhtml:p><![CDATA[` + body + `]]></xhtml:p></ST></body></pou>`
}

func TestEnumInitIsWrittenTypeHashMember(t *testing.T) {
	p := pouDoc(t, `<dataType name="Mode"><baseType><enum><values><value name="Off"/><value name="On"/></values></enum></baseType></dataType>`,
		stPOU("Main", "program", `<localVars><variable name="m"><type><derived name="Mode"/></type><initialValue><simpleValue value="Mode.On"/></initialValue></variable></localVars>`, ";"), "")
	if got := string(p.Files["Main.st"]); !strings.Contains(got, "m : Mode := Mode#On;") {
		t.Errorf("Main.st:\n%s", got)
	}
}

func TestPOUsUsingAFunctionBlockThatIsNotImportedAreRefused(t *testing.T) {
	p := pouDoc(t, "",
		stPOU("Good", "functionBlock", "", ";")+
			`<pou name="Ld" pouType="functionBlock"><interface/><body><LD/></body></pou>`+
			stPOU("UsesLd", "functionBlock", `<localVars><variable name="l"><type><derived name="Ld"/></type></variable></localVars>`, ";")+
			stPOU("UsesUsesLd", "program", `<localVars><variable name="u"><type><derived name="UsesLd"/></type></variable><variable name="g"><type><derived name="Good"/></type></variable></localVars>`, ";"), "")
	if p.Imported != 1 || p.Files["lib/Good.st"] == nil {
		t.Errorf("imported %d: %v", p.Imported, p.Notes)
	}
	for _, w := range []struct{ owner, text string }{
		{"UsesLd.l", "Ld is a function block that is not imported"},
		{"UsesUsesLd.u", "UsesLd is a function block that is not imported"},
	} {
		if !noteWith(p, w.owner, "type", w.text) {
			t.Errorf("no note %q for %s: %v", w.text, w.owner, p.Notes)
		}
	}
}

func TestFileNamesNeverClobber(t *testing.T) {
	p := pouDoc(t, "",
		stPOU("Fb1", "program", "", ";")+stPOU("fb1", "program", "", ";")+stPOU("zed", "program", "", ";")+stPOU("Zed", "program", "", ";")+
			stPOU("codesys_types", "function", `<returnType><INT/></returnType>`, "codesys_types := 1;")+
			stPOU("CON", "program", "", ";"), "")
	for _, want := range []string{"Fb1.st", "fb1_2.st", "zed.st", "Zed_2.st", "lib/codesys_types_2.st", "CON_2.st"} {
		if p.Files[want] == nil {
			t.Errorf("no %s in %v", want, keys(p.Files))
		}
	}
	if p.Files["lib/codesys_types.st"] != nil {
		t.Errorf("a function overwrote the generated types file")
	}
	if p.Imported != 6 || !noteWith(p, "fb1", "rename", "written as fb1_2.st") {
		t.Errorf("imported %d: %v", p.Imported, p.Notes)
	}
}

func keys(m map[string][]byte) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestManifestNameIsSanitised(t *testing.T) {
	f, _ := plcopen.Parse([]byte(`<project xmlns="` + plcopen.Namespace + `"><contentHeader name="My Plant: 1&#10;evil: 1"/><types><dataTypes/><pous/></types></project>`))
	for _, name := range []string{"", "x\nevil: 1\ntasks: []"} {
		p, _ := Import(f, Options{Name: name})
		m := string(p.Files["nautilus.yaml"])
		if strings.Contains(m, "evil: 1") || strings.Count(m, "\ntasks:") != 1 {
			t.Errorf("name %q injected into the manifest:\n%s", name, m)
		}
	}
}

func TestNoSilentDropsInAPOU(t *testing.T) {
	const pou = `<pou name="P" pouType="function"><interface><localVars><variable name="v"><type><INT/></type><addData><data name="u:x"/></addData></variable></localVars></interface>
<actions><action name="A"><body><ST><xhtml:p>;</xhtml:p></ST></body></action></actions>
<body><ST><xhtml:p>P := 1;</xhtml:p></ST></body><documentation><xhtml:p>Does a *) thing</xhtml:p></documentation></pou>`
	p := pouDoc(t, "", pou, "")
	for _, w := range []struct{ reason, text string }{
		{"type", "no return type in the export; it returns BOOL"},
		{"pou", "1 action(s) are not imported"},
		{"addData", "1 vendor addData blocks on its variables"},
	} {
		if !noteWith(p, "P", w.reason, w.text) {
			t.Errorf("no %s note %q: %v", w.reason, w.text, p.Notes)
		}
	}
	if got := string(p.Files["lib/P.st"]); !strings.Contains(got, "(* Does a * ) thing *)") {
		t.Errorf("documentation not carried as a comment:\n%s", got)
	}
}

func TestRewriterEdgeCases(t *testing.T) {
	q := map[string]string{"g.x": "x", "rec.f": "f"}
	for _, c := range []struct {
		in, want string
		locals   map[string]bool
	}{
		{"a := G.x;", "a := x;", nil},
		{"(* a (* b *) 'don't *) a := G.x;", "(* a (* b *) 'don't *) a := x;", nil},
		{`s := "G.x"; a := G.x;`, `s := "G.x"; a := x;`, nil},
		{"a := Rec.f + G.x;", "a := Rec.f + x;", map[string]bool{"rec": true}},
		{"a := G.x2; b := G.x;", "a := G.x2; b := x;", nil},
		{"a := 2G.x;", "a := 2G.x;", nil},
		{"m := Mode.On; n := mode.Off;", "m := Mode#On; n := mode#Off;", nil},
		{"m := Mode.On;", "m := Mode.On;", map[string]bool{"mode": true}},
	} {
		if got := rewriteQualified(c.in, q, map[string]bool{"mode": true}, c.locals); got != c.want {
			t.Errorf("rewrite(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
