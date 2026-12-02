package importer

import (
	"fmt"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/plcopen"
)

// ldDoc wraps LD elements in a program with the variables a..z, Out1..Out3.
func graphDoc(lang, body string) string {
	return `<project xmlns="` + plcopen.Namespace + `" xmlns:xhtml="http://www.w3.org/1999/xhtml"><types><dataTypes/><pous>
<pou name="G" pouType="program"><interface><localVars>
<variable name="A"><type><BOOL/></type></variable><variable name="B"><type><BOOL/></type></variable><variable name="C"><type><BOOL/></type></variable>
<variable name="Y1"><type><BOOL/></type></variable><variable name="Y2"><type><BOOL/></type></variable><variable name="Y3"><type><BOOL/></type></variable>
<variable name="X"><type><REAL/></type></variable><variable name="Z"><type><REAL/></type></variable>
<variable name="T1"><type><derived name="TON"/></type></variable>
</localVars></interface><body><` + lang + `>` + body + `</` + lang + `></body></pou></pous></types></project>`
}

func importGraph(t *testing.T, lang, body string) (*Project, string) {
	t.Helper()
	f, err := plcopen.Parse([]byte(graphDoc(lang, body)))
	if err != nil {
		t.Fatal(err)
	}
	p, err := Import(f, Options{})
	if err != nil {
		t.Fatal(err)
	}
	ext := map[string]string{"LD": "G.ld", "FBD": "G.fbd"}[lang]
	return p, string(p.Files[ext])
}

func rail(id int) string {
	return fmt.Sprintf(`<leftPowerRail localId="%d"><position x="0" y="0"/><connectionPointOut/></leftPowerRail>`, id)
}

func contact(id, from int, v, attrs string, y int) string {
	return fmt.Sprintf(`<contact localId="%d" %s><position x="%d" y="%d"/><connectionPointIn><connection refLocalId="%d"/></connectionPointIn><variable>%s</variable></contact>`, id, attrs, id*10, y, from, v)
}

func coil(id int, froms []int, v, attrs string, y int) string {
	var cs string
	for _, f := range froms {
		cs += fmt.Sprintf(`<connection refLocalId="%d"/>`, f)
	}
	return fmt.Sprintf(`<coil localId="%d" %s><position x="500" y="%d"/><connectionPointIn>%s</connectionPointIn><variable>%s</variable></coil>`, id, attrs, y, cs, v)
}

func TestLadderSeriesParallelNegatedEdgeAndCoils(t *testing.T) {
	body := rail(1) +
		contact(2, 1, "A", `negated="false" edge="none"`, 0) + // A
		contact(3, 1, "B", `negated="true" edge="none"`, 20) + // /B in parallel with A
		contact(4, 1, "C", `edge="rising"`, 40) + // +C
		coil(5, []int{2, 3}, "Y1", `storage="none"`, 0) + // [ A | /B ] ( Y1 )
		coil(6, []int{4}, "Y2", `storage="set"`, 100) + // +C ( S Y2 )
		coil(7, []int{4}, "Y3", `storage="reset"`, 50) // +C ( R Y3 ), above the set coil by y
	p, got := importGraph(t, "LD", body)
	for _, want := range []string{
		"RUNG r1 (* imported from the export: the rung for Y1 *)\n    [ A | /B ] ( Y1 )\n",
		"RUNG r2 (* imported from the export: the rung for Y3 *)\n    +C ( R Y3 )\n",
		"RUNG r3 (* imported from the export: the rung for Y2 *)\n    +C ( S Y2 )\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if p.Imported != 1 {
		t.Errorf("notes: %v", p.Notes)
	}
}

func TestLadderSeriesChainAndBareRail(t *testing.T) {
	body := rail(1) + contact(2, 1, "A", `edge="none"`, 0) + contact(3, 2, "B", `edge="falling"`, 0) +
		coil(4, []int{3}, "Y1", `storage="none"`, 0) + coil(5, []int{1}, "Y2", `storage="none"`, 20)
	_, got := importGraph(t, "LD", body)
	for _, want := range []string{"    A -B ( Y1 )\n", "    ( Y2 )\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}

func TestLadderRefusals(t *testing.T) {
	for name, c := range map[string]struct{ body, want string }{
		"negated coil":     {rail(1) + coil(2, []int{1}, "Y1", `negated="true" storage="none"`, 0), "a negated coil (Y1)"},
		"negated edge":     {rail(1) + contact(2, 1, "A", `negated="true" edge="rising"`, 0) + coil(3, []int{2}, "Y1", `storage="none"`, 0), "a negated rising-edge contact"},
		"block in a rung":  {rail(1) + `<block localId="2" typeName="TON" instanceName="T1"><position x="1" y="1"/></block>` + coil(3, []int{1}, "Y1", `storage="none"`, 0), "a function block or function in a ladder rung (TON)"},
		"jump":             {rail(1) + `<jump localId="2" label="L"><position x="1" y="1"/></jump>` + coil(3, []int{1}, "Y1", `storage="none"`, 0), "jump in a ladder is not supported"},
		"no coil":          {rail(1) + contact(2, 1, "A", `edge="none"`, 0), "a ladder with no coil"},
		"floating contact": {rail(1) + `<contact localId="2" edge="none"><position x="1" y="1"/><variable>A</variable></contact>` + coil(3, []int{2}, "Y1", `storage="none"`, 0), "is connected to nothing"},
		"dangling":         {rail(1) + coil(3, []int{99}, "Y1", `storage="none"`, 0), "element 99, which is not in the body"},
	} {
		t.Run(name, func(t *testing.T) {
			p, _ := importGraph(t, "LD", c.body)
			if p.Imported != 0 || !noteWith(p, "G", "pou", c.want) {
				t.Errorf("imported %d; notes %v; want %q", p.Imported, p.Notes, c.want)
			}
		})
	}
}

func inVar(id int, e string) string {
	return fmt.Sprintf(`<inVariable localId="%d"><position x="0" y="%d"/><connectionPointOut><expression>%s</expression></connectionPointOut><expression>%s</expression></inVariable>`, id, id, e, e)
}

func outVar(id, from int, pin, e string, y int) string {
	return fmt.Sprintf(`<outVariable localId="%d"><position x="300" y="%d"/><connectionPointIn><connection refLocalId="%d" formalParameter="%s"/></connectionPointIn><expression>%s</expression></outVariable>`, id, y, from, pin, e)
}

func TestFBDFunctionsInstancesAndNegation(t *testing.T) {
	body := inVar(1, "A") + inVar(2, "B") + inVar(3, "X") +
		// AND(A, NOT B) -> Y1
		`<block localId="4" typeName="AND"><position x="50" y="1"/><inputVariables>
<variable formalParameter="IN1"><connectionPointIn><connection refLocalId="1"/></connectionPointIn></variable>
<variable formalParameter="IN2" negated="true"><connectionPointIn><connection refLocalId="2"/></connectionPointIn></variable>
</inputVariables><inOutVariables/><outputVariables><variable formalParameter="OUT"><connectionPointOut><expression/></connectionPointOut></variable></outputVariables></block>` +
		outVar(5, 4, "OUT", "Y1", 10) +
		// ADD(X, 1.5 on the pin) -> Z, with a literal wired on the pin
		`<block localId="6" typeName="ADD"><position x="50" y="2"/><inputVariables>
<variable formalParameter="IN1"><connectionPointIn><connection refLocalId="3"/></connectionPointIn></variable>
<variable formalParameter="IN2"><connectionPointIn><expression>1.5</expression></connectionPointIn></variable>
</inputVariables><inOutVariables/><outputVariables><variable formalParameter="OUT"><connectionPointOut><expression/></connectionPointOut></variable></outputVariables></block>` +
		outVar(7, 6, "OUT", "Z", 20) +
		// T1 instance declared in the interface; Q read twice
		`<block localId="8" typeName="TON" instanceName="T1"><position x="50" y="3"/><inputVariables>
<variable formalParameter="IN"><connectionPointIn><connection refLocalId="1"/></connectionPointIn></variable>
<variable formalParameter="PT"><connectionPointIn><expression>T#1s</expression></connectionPointIn></variable>
</inputVariables><inOutVariables/><outputVariables><variable formalParameter="Q"><connectionPointOut><expression/></connectionPointOut></variable><variable formalParameter="ET"><connectionPointOut><expression/></connectionPointOut></variable></outputVariables></block>` +
		outVar(9, 8, "Q", "Y2", 30) + outVar(10, 8, "ET", "Z", 40)
	p, got := importGraph(t, "FBD", body)
	for _, want := range []string{
		"  T1(IN := A, PT := T#1s)\n",
		"  Y1 := AND(A, NOT(B))\n",
		"  Z := ADD(X, 1.5)\n",
		"  Y2 := T1.Q\n",
		"  Z := T1.ET\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if p.Imported != 1 {
		t.Errorf("notes: %v", p.Notes)
	}
}

func TestFBDOrderAndConnectors(t *testing.T) {
	body := inVar(1, "A") +
		`<connector localId="2" name="K"><position x="1" y="1"/><connectionPointIn><connection refLocalId="1"/></connectionPointIn></connector>` +
		`<continuation localId="3" name="K"><position x="1" y="2"/><connectionPointOut/></continuation>` +
		`<outVariable localId="4" executionOrderId="2"><position x="1" y="5"/><connectionPointIn><connection refLocalId="3"/></connectionPointIn><expression>Y1</expression></outVariable>` +
		`<outVariable localId="5" executionOrderId="1"><position x="1" y="9"/><connectionPointIn><connection refLocalId="1"/></connectionPointIn><expression>Y2</expression></outVariable>`
	_, got := importGraph(t, "FBD", body)
	if !strings.Contains(got, "  Y2 := A\n  Y1 := A\n") {
		t.Errorf("executionOrderId and connector not honoured:\n%s", got)
	}
}

func TestFBDRefusals(t *testing.T) {
	out := func(from int) string { return outVar(9, from, "OUT", "Y1", 1) }
	for name, c := range map[string]struct{ body, want string }{
		"in/out variable":                {`<inOutVariable localId="1"><position x="0" y="0"/><connectionPointIn><connection refLocalId="2"/></connectionPointIn><expression>A</expression></inOutVariable>`, "an in/out variable (A)"},
		"edge pin":                       {`<block localId="1" typeName="TON" instanceName="T1"><position x="0" y="0"/><inputVariables><variable formalParameter="IN" edge="rising"><connectionPointIn><expression>A</expression></connectionPointIn></variable></inputVariables><inOutVariables/><outputVariables/></block>`, "an edge-detecting pin"},
		"unknown instance type":          {`<block localId="1" typeName="Mystery" instanceName="M"><position x="0" y="0"/><inputVariables/><inOutVariables/><outputVariables/></block>`, "the function block Mystery"},
		"unconnected output":             {`<outVariable localId="1"><position x="0" y="0"/><expression>Y1</expression></outVariable>`, "an output variable (Y1) is connected to nothing"},
		"continuation without connector": {`<continuation localId="1" name="K"><position x="0" y="0"/><connectionPointOut/></continuation>` + out(1), "the continuation \"K\" has no connector"},
		"two-output function":            {`<block localId="1" typeName="SPLIT"><position x="0" y="0"/><inputVariables/><inOutVariables/><outputVariables><variable formalParameter="A"/><variable formalParameter="B"/></outputVariables></block>` + out(1), "more than one output"},
		"writes nothing":                 {inVar(1, "A"), "a diagram that writes nothing"},
	} {
		t.Run(name, func(t *testing.T) {
			p, _ := importGraph(t, "FBD", c.body)
			if p.Imported != 0 || !noteWith(p, "G", "pou", c.want) {
				t.Errorf("imported %d; notes %v; want %q", p.Imported, p.Notes, c.want)
			}
		})
	}
}

func TestGraphicalFunctionIsRefused(t *testing.T) {
	const doc = `<project xmlns="` + plcopen.Namespace + `"><types><dataTypes/><pous><pou name="F" pouType="function"><interface><returnType><BOOL/></returnType></interface><body><LD/></body></pou></pous></types></project>`
	f, _ := plcopen.Parse([]byte(doc))
	p, _ := Import(f, Options{})
	if !noteWith(p, "F", "pou", "a function with a LD body is not supported") {
		t.Errorf("notes: %v", p.Notes)
	}
}

func TestProgramsInNoTaskGetADefaultScan(t *testing.T) {
	p, _ := importGraph(t, "LD", rail(1)+coil(2, []int{1}, "Y1", `storage="none"`, 0))
	m := string(p.Files["nautilus.yaml"])
	if !strings.Contains(m, "tasks:\n  - program: G.ld\n    scan: 100ms\n") || !noteWith(p, "", "task", "no tasks found in the export; all programs scheduled at 100 ms: check before running") {
		t.Errorf("manifest:\n%s\nnotes: %v", m, p.Notes)
	}
}

// An instance the interface does not declare is declared by its first call.
func TestFBDInstanceNotDeclaredInTheInterface(t *testing.T) {
	body := inVar(1, "A") + `<block localId="2" typeName="TON" instanceName="Undeclared"><position x="1" y="1"/><inputVariables>
<variable formalParameter="IN"><connectionPointIn><connection refLocalId="1"/></connectionPointIn></variable>
<variable formalParameter="PT"><connectionPointIn><expression>T#1s</expression></connectionPointIn></variable></inputVariables><inOutVariables/>
<outputVariables><variable formalParameter="Q"><connectionPointOut><expression/></connectionPointOut></variable></outputVariables></block>` +
		outVar(3, 2, "Q", "Y1", 5)
	_, got := importGraph(t, "FBD", body)
	if !strings.Contains(got, "  Undeclared : TON(IN := A, PT := T#1s)\n") {
		t.Errorf("missing the declaring call in:\n%s", got)
	}
}

func TestLadderEdgeCoilsAndTheirRefusals(t *testing.T) {
	body := rail(1) + coil(2, []int{1}, "Y1", `storage="none" edge="rising"`, 0) + coil(3, []int{1}, "Y2", `edge="falling"`, 10)
	_, got := importGraph(t, "LD", body)
	for _, want := range []string{"( P Y1 )", "( N Y2 )"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	p, _ := importGraph(t, "LD", rail(1)+coil(2, []int{1}, "Y1", `storage="set" edge="rising"`, 0))
	if !noteWith(p, "G", "pou", `a coil (Y1) with storage "set" and edge "rising" is not supported`) {
		t.Errorf("set+edge coil not refused: %v", p.Notes)
	}
}

func TestLadderContactsMustBeVariables(t *testing.T) {
	p, _ := importGraph(t, "LD", rail(1)+contact(2, 1, "A AND B", `negated="true" edge="none"`, 0)+coil(3, []int{2}, "Y1", `storage="none"`, 0))
	if p.Imported != 0 || !noteWith(p, "G", "pou", `a contact: "A AND B" is an expression, not a variable`) {
		t.Errorf("imported %d; %v", p.Imported, p.Notes)
	}
	// Members and elements are variables.
	_, got := importGraph(t, "LD", rail(1)+contact(2, 1, "T1.Q", `edge="none"`, 0)+contact(3, 2, "Arr[2]", `edge="none"`, 0)+coil(4, []int{3}, "Y1", `storage="none"`, 0))
	if !strings.Contains(got, "T1.Q Arr[2] ( Y1 )") {
		t.Errorf("accessors:\n%s", got)
	}
}

func TestLadderParallelsOfDifferentDepth(t *testing.T) {
	// A B in series, in parallel with A alone: [ A B | A ].
	body := rail(1) + contact(2, 1, "A", `edge="none"`, 0) + contact(3, 2, "B", `edge="none"`, 0) +
		coil(4, []int{3, 2}, "Y1", `storage="none"`, 0)
	_, got := importGraph(t, "LD", body)
	if !strings.Contains(got, "[ A B | A ] ( Y1 )") {
		t.Errorf("different-depth parallel:\n%s", got)
	}
	// Nested: [ A | [ B | C ] ] flattens to its three legs' order.
	body = rail(1) + contact(2, 1, "A", `edge="none"`, 0) + contact(3, 1, "B", `edge="none"`, 10) + contact(4, 1, "C", `edge="none"`, 20) +
		contact(5, 3, "A", `edge="none"`, 10) + coil(6, []int{2, 5, 4}, "Y1", `storage="none"`, 0)
	_, got = importGraph(t, "LD", body)
	if !strings.Contains(got, "[ A | B A | C ] ( Y1 )") {
		t.Errorf("legs:\n%s", got)
	}
}

func TestFBDNegationOnVariablesAndPins(t *testing.T) {
	// inVariable negated, a negated output pin of a function and of a block.
	body := `<inVariable localId="1" negated="true"><position x="0" y="0"/><connectionPointOut><expression>A</expression></connectionPointOut><expression>A</expression></inVariable>` +
		outVar(2, 1, "", "Y1", 1) +
		`<block localId="3" typeName="GT"><position x="1" y="2"/><inputVariables><variable formalParameter="IN1"><connectionPointIn><expression>X</expression></connectionPointIn></variable><variable formalParameter="IN2"><connectionPointIn><expression>1.0</expression></connectionPointIn></variable></inputVariables><inOutVariables/><outputVariables><variable formalParameter="OUT" negated="true"><connectionPointOut><expression/></connectionPointOut></variable></outputVariables></block>` +
		outVar(4, 3, "OUT", "Y2", 2) +
		`<block localId="5" typeName="TON" instanceName="T1"><position x="1" y="3"/><inputVariables><variable formalParameter="IN"><connectionPointIn><expression>A</expression></connectionPointIn></variable></inputVariables><inOutVariables/><outputVariables><variable formalParameter="Q" negated="true"><connectionPointOut><expression/></connectionPointOut></variable></outputVariables></block>` +
		outVar(6, 5, "Q", "Y3", 3)
	_, got := importGraph(t, "FBD", body)
	for _, want := range []string{"Y1 := NOT(A)", "Y2 := NOT(GT(X, 1.0))", "Y3 := NOT(T1.Q)"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}

func TestFBDRefusalsFoundInReview(t *testing.T) {
	fn := func(unwired string) string {
		return `<inVariable localId="1"><position x="0" y="0"/><connectionPointOut><expression>X</expression></connectionPointOut><expression>X</expression></inVariable>` +
			`<block localId="2" typeName="LIMIT"><position x="1" y="1"/><inputVariables>` + unwired + `<variable formalParameter="IN"><connectionPointIn><connection refLocalId="1"/></connectionPointIn></variable><variable formalParameter="MX"><connectionPointIn><expression>9.0</expression></connectionPointIn></variable></inputVariables><inOutVariables/><outputVariables><variable formalParameter="OUT"><connectionPointOut><expression/></connectionPointOut></variable></outputVariables></block>` +
			outVar(3, 2, "OUT", "Z", 1)
	}
	for name, c := range map[string]struct{ body, want string }{
		"unwired function pin":  {fn(`<variable formalParameter="MN"/>`), "the function LIMIT has an unwired input (MN)"},
		"operator expression":   {inVar(1, "X * 2.0 + Z") + outVar(2, 1, "", "Z", 1), "the operator expression"},
		"negated outVariable":   {inVar(1, "A") + `<outVariable localId="2" negated="true"><position x="1" y="1"/><connectionPointIn><connection refLocalId="1"/></connectionPointIn><expression>Y1</expression></outVariable>`, "a negated or latching output variable"},
		"latching outVariable":  {inVar(1, "A") + `<outVariable localId="2" storage="set"><position x="1" y="1"/><connectionPointIn><connection refLocalId="1"/></connectionPointIn><expression>Y1</expression></outVariable>`, "a negated or latching output variable"},
		"output not a variable": {inVar(1, "A") + outVar(2, 1, "", "Y1 + 1", 1), "an output variable: \"Y1 + 1\" is an expression"},
	} {
		t.Run(name, func(t *testing.T) {
			p, _ := importGraph(t, "FBD", c.body)
			if p.Imported != 0 || !noteWith(p, "G", "pou", c.want) {
				t.Errorf("imported %d; notes %v; want %q", p.Imported, p.Notes, c.want)
			}
		})
	}
}

func TestFBDUnreadFunctionIsNoted(t *testing.T) {
	body := inVar(1, "A") + outVar(2, 1, "", "Y1", 1) +
		`<block localId="3" typeName="NOT"><position x="1" y="9"/><inputVariables><variable formalParameter="IN"><connectionPointIn><connection refLocalId="1"/></connectionPointIn></variable></inputVariables><inOutVariables/><outputVariables><variable formalParameter="OUT"><connectionPointOut><expression/></connectionPointOut></variable></outputVariables></block>`
	p, _ := importGraph(t, "FBD", body)
	if !noteWith(p, "G", "pou", "the function NOT at element 3 is not read by anything") {
		t.Errorf("notes: %v", p.Notes)
	}
	// A function something reads is not reported, wherever it sits in the file.
	p, _ = importGraph(t, "FBD", `<block localId="3" typeName="NOT"><position x="1" y="9"/><inputVariables><variable formalParameter="IN"><connectionPointIn><connection refLocalId="1"/></connectionPointIn></variable></inputVariables><inOutVariables/><outputVariables><variable formalParameter="OUT"><connectionPointOut><expression/></connectionPointOut></variable></outputVariables></block>`+inVar(1, "A")+outVar(2, 3, "OUT", "Y1", 1))
	for _, n := range p.Notes {
		if strings.Contains(n.Text, "not read by anything") {
			t.Errorf("a read function was reported: %v", n)
		}
	}
}

// An export with tasks that leaves a program out of them keeps it
// unscheduled, as CODESYS ran it: running logic the original never ran is a
// behaviour change on a plant.
func TestProgramNotInAnyTaskStaysUnscheduledWhenTheExportHasTasks(t *testing.T) {
	const doc = `<project xmlns="` + plcopen.Namespace + `" xmlns:xhtml="http://www.w3.org/1999/xhtml"><types><dataTypes/><pous>
<pou name="A" pouType="program"><interface/><body><ST><xhtml:p>;</xhtml:p></ST></body></pou></pous></types>
<instances><configurations><configuration name="C"><resource name="R"><task name="Ev" single="Go"><pouInstance name="a" typeName="Elsewhere"/></task></resource></configuration></configurations></instances></project>`
	f, err := plcopen.Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	p, _ := Import(f, Options{})
	m := string(p.Files["nautilus.yaml"])
	if strings.Contains(m, "100ms") || strings.Contains(m, "A.st") || !strings.Contains(m, "tasks: []") {
		t.Errorf("a program no task runs was scheduled:\n%s", m)
	}
	if noteWith(p, "", "task", "all programs scheduled at 100 ms") || !noteWith(p, "A", "task", "no task runs this program") {
		t.Errorf("notes: %v", p.Notes)
	}
}

// CODESYS may keep its tasks in vendor data. An export with no <task> but with
// such data has UNKNOWN tasks: nothing gets the default scan.
func TestTasksInVendorDataAreUnknownNotAbsent(t *testing.T) {
	for name, where := range map[string]string{
		"resource":      `<resource name="R"><addData><data name="u:tasks"><Tasks/></data></addData></resource>`,
		"configuration": `<resource name="R"/><addData><data name="u:tasks"><Tasks/></data></addData>`,
	} {
		t.Run(name, func(t *testing.T) {
			doc := `<project xmlns="` + plcopen.Namespace + `" xmlns:xhtml="http://www.w3.org/1999/xhtml"><types><dataTypes/><pous>
<pou name="A" pouType="program"><interface/><body><ST><xhtml:p>;</xhtml:p></ST></body></pou></pous></types>
<instances><configurations><configuration name="C">` + where + `</configuration></configurations></instances></project>`
			f, err := plcopen.Parse([]byte(doc))
			if err != nil {
				t.Fatal(err)
			}
			p, _ := Import(f, Options{})
			m := string(p.Files["nautilus.yaml"])
			if strings.Contains(m, "100ms") || !strings.Contains(m, "tasks: []") {
				t.Errorf("a program was scheduled though the tasks are unknown:\n%s", m)
			}
			if !noteWith(p, "", "task", "the export's task configuration is in vendor data this import does not read yet; add tasks by hand (see #713)") ||
				noteWith(p, "", "task", "all programs scheduled at 100 ms") {
				t.Errorf("notes: %v", p.Notes)
			}
		})
	}
}
