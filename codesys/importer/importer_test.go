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
		"- { name: Level, role: state, init: 0 }",
		"- { name: StartCmd, role: state, init: false }",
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
		"- { name: Hours, role: state, init: 0.0, retain: true }",
		"- { name: Count, role: state, init: 0, retain: true }",
		"- { name: Same, role: state, init: 7, retain: true }",
		"- { name: GVL_B_Same, role: state, init: 0, retain: true }",
		"- { name: Hw, role: state, init: false }",
	} {
		if !strings.Contains(tags, want) {
			t.Errorf("tag file lacks %q:\n%s", want, tags)
		}
	}
	if strings.Contains(tags, "Clock") {
		t.Errorf("a TIME global was written though it is not carried:\n%s", tags)
	}
	if got := strings.Join(p.Retained, ","); got != "Count,GVL_B_Same,Hours,Same" {
		t.Errorf("retained = %q", got)
	}
	for _, want := range []struct{ owner, reason, text string }{
		{"Same", "rename", "imported as GVL_B_Same, and a program's GVL_B.Same becomes GVL_B_Same"},
		{"Count", "retain", "survives a program download"},
		{"Clock", "type", "not carried yet"},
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
	if len(p.Files) != 0 {
		t.Errorf("an export with no types or globals wrote files: %v", p.Files)
	}
	if got := strings.Join(p.Reasons(), ";"); got != "addData (1)" {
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
