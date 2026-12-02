package importer

import (
	"fmt"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/plcopen"
)

func sfcDoc(body, extra string) string {
	return `<project xmlns="` + plcopen.Namespace + `" xmlns:xhtml="http://www.w3.org/1999/xhtml"><types><dataTypes/><pous>
<pou name="Q" pouType="program"><interface><localVars>
<variable name="Go"><type><BOOL/></type></variable><variable name="Abort"><type><BOOL/></type></variable>
<variable name="V1"><type><BOOL/></type></variable><variable name="V2"><type><BOOL/></type></variable><variable name="Lamp"><type><BOOL/></type></variable>
</localVars></interface>` + extra + `<body><SFC>` + body + `</SFC></body></pou></pous></types></project>`
}

func importSFC(t *testing.T, body, extra string) (*Project, string) {
	t.Helper()
	f, err := plcopen.Parse([]byte(sfcDoc(body, extra)))
	if err != nil {
		t.Fatal(err)
	}
	p, err := Import(f, Options{})
	if err != nil {
		t.Fatal(err)
	}
	return p, string(p.Files["Q.sfc"])
}

func sstep(id int, name string, initial bool, from ...int) string {
	in := ""
	for _, f := range from {
		in += fmt.Sprintf(`<connection refLocalId="%d"/>`, f)
	}
	return fmt.Sprintf(`<step localId="%d" name="%s" initialStep="%v"><position x="%d" y="%d"/><connectionPointIn>%s</connectionPointIn></step>`, id, name, initial, id, id, in)
}

func strans(id int, from []int, cond, attrs string) string {
	in := ""
	for _, f := range from {
		in += fmt.Sprintf(`<connection refLocalId="%d"/>`, f)
	}
	c := `<condition><inline name=""><ST><xhtml:p>` + cond + `</xhtml:p></ST></inline></condition>`
	return fmt.Sprintf(`<transition localId="%d" %s><position x="%d" y="%d"/><connectionPointIn>%s</connectionPointIn>%s</transition>`, id, attrs, id, id, in, c)
}

func TestSFCSelectionAndSimultaneousBranches(t *testing.T) {
	// Idle --(Abort, priority 2)--> Idle ; Idle --(Go, priority 1)--> (A, B) ; (A, B) --(done)--> Idle
	body := sstep(1, "Idle", true) +
		`<selectionDivergence localId="2"><position x="0" y="2"/><connectionPointIn><connection refLocalId="1"/></connectionPointIn></selectionDivergence>` +
		strans(3, []int{2}, "Abort", `priority="2"`) +
		strans(4, []int{2}, "Go", `priority="1"`) +
		`<jumpStep localId="5" targetName="Idle"><position x="0" y="5"/><connectionPointIn><connection refLocalId="3"/></connectionPointIn></jumpStep>` +
		`<simultaneousDivergence localId="6"><position x="0" y="6"/><connectionPointIn><connection refLocalId="4"/></connectionPointIn></simultaneousDivergence>` +
		sstep(7, "A", false, 6) + sstep(8, "B", false, 6) +
		`<simultaneousConvergence localId="9"><position x="0" y="9"/><connectionPointIn><connection refLocalId="7"/></connectionPointIn><connectionPointIn><connection refLocalId="8"/></connectionPointIn></simultaneousConvergence>` +
		strans(10, []int{9}, "V1 AND V2", `name="done"`) +
		`<jumpStep localId="11" targetName="Idle"><position x="0" y="11"/><connectionPointIn><connection refLocalId="10"/></connectionPointIn></jumpStep>`
	p, got := importSFC(t, body, "")
	// Priority 1 (Go) is declared before priority 2 (Abort), whatever the layout order.
	for _, want := range []string{
		"  TRANSITION t4 FROM Idle TO (A, B) := Go;\n  END_TRANSITION\n  TRANSITION t3 FROM Idle TO Idle := Abort;\n",
		"  TRANSITION done FROM (A, B) TO Idle := V1 AND V2;\n",
		"  INITIAL_STEP Idle:\n  END_STEP\n  STEP A:\n  END_STEP\n  STEP B:\n  END_STEP\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if p.Imported != 1 {
		t.Errorf("notes: %v", p.Notes)
	}
}

func TestSFCSelectionConvergenceBecomesOneTransitionPerSource(t *testing.T) {
	// A --tA--> conv ; B --tB--> conv ; conv -> End
	body := sstep(1, "A", true) + sstep(2, "B", false) +
		strans(3, []int{1}, "Go", `name="tA"`) + strans(4, []int{2}, "Abort", `name="tB"`) +
		`<selectionConvergence localId="5"><position x="0" y="5"/><connectionPointIn><connection refLocalId="3"/></connectionPointIn><connectionPointIn><connection refLocalId="4"/></connectionPointIn></selectionConvergence>` +
		sstep(6, "End", false, 5)
	_, got := importSFC(t, body, "")
	for _, want := range []string{"TRANSITION tA FROM A TO End := Go;", "TRANSITION tB FROM B TO End := Abort;"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	// A transition fed by a convergence of two steps is one per alternative.
	body = sstep(1, "A", true) + sstep(2, "B", false) +
		`<selectionConvergence localId="3"><position x="0" y="3"/><connectionPointIn><connection refLocalId="1"/></connectionPointIn><connectionPointIn><connection refLocalId="2"/></connectionPointIn></selectionConvergence>` +
		strans(4, []int{3}, "Go", `name="out"`) + sstep(5, "C", false, 4)
	_, got = importSFC(t, body, "")
	for _, want := range []string{"TRANSITION out FROM A TO C := Go;", "TRANSITION out_2 FROM B TO C := Go;"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}

func TestSFCActionsQualifiersReferencesAndInlineBodies(t *testing.T) {
	body := sstep(1, "Idle", true) + strans(2, []int{1}, "Go", "") + sstep(3, "Run", false, 2) +
		`<actionBlock localId="4"><position x="9" y="3"/><connectionPointIn><connection refLocalId="3"/></connectionPointIn>
<action qualifier="N"><reference name="Lamp"/></action>
<action qualifier="D" duration="T#3s"><reference name="Pump"/></action>
<action qualifier="P1"><inline name=""><ST><xhtml:p>V2 := TRUE;</xhtml:p></ST></inline></action>
</actionBlock>` +
		strans(5, []int{3}, "Abort", "") + `<jumpStep localId="6" targetName="Idle"><position x="0" y="6"/><connectionPointIn><connection refLocalId="5"/></connectionPointIn></jumpStep>`
	extra := `<actions><action name="Pump"><body><ST><xhtml:p>V1 := Run.X;</xhtml:p></body></action><action name="Unused"><body><ST><xhtml:p>;</xhtml:p></ST></body></action></actions>`
	extra = strings.Replace(extra, "</xhtml:p></body>", "</xhtml:p></ST></body>", 1)
	p, got := importSFC(t, body, extra)
	for _, want := range []string{
		"  STEP Run:\n    N Lamp;\n    D Pump(T#3s);\n    P1 Run_act1;\n  END_STEP\n",
		"  ACTION Pump:\n    V1 := Run.X;\n  END_ACTION\n",
		"  ACTION Run_act1:\n    V2 := TRUE;\n  END_ACTION\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "ACTION Unused") || !noteWith(p, "Q", "pou", "the action Unused is not used by any step") {
		t.Errorf("unused action:\n%s\n%v", got, p.Notes)
	}
}

func TestSFCNamedTransitionBodiesAndRefusals(t *testing.T) {
	named := sstep(1, "Idle", true) +
		`<transition localId="2"><position x="2" y="2"/><connectionPointIn><connection refLocalId="1"/></connectionPointIn><condition><reference name="Ready"/></condition></transition>` +
		sstep(3, "Run", false, 2)
	trans := `<transitions><transition name="Ready"><body><ST><xhtml:p>Go AND NOT Abort;</xhtml:p></ST></body></transition></transitions>`
	_, got := importSFC(t, named, trans)
	if !strings.Contains(got, "TRANSITION t2 FROM Idle TO Run := Go AND NOT Abort;") {
		t.Errorf("named transition body:\n%s", got)
	}

	for name, c := range map[string]struct{ body, want string }{
		"macro step":                  {sstep(1, "Idle", true) + `<macroStep localId="2" name="M"><position x="1" y="1"/></macroStep>`, "a macro step (M) is not supported"},
		"no initial step":             {sstep(1, "A", false), "exactly one initial step; this has 0"},
		"two initial steps":           {sstep(1, "A", true) + sstep(2, "B", true), "exactly one initial step; this has 2"},
		"graphical condition":         {sstep(1, "A", true) + `<transition localId="2"><position x="1" y="1"/><connectionPointIn><connection refLocalId="1"/></connectionPointIn><condition><connectionPointIn><connection refLocalId="9"/></connectionPointIn></condition></transition>` + sstep(3, "B", false, 2), "drawn as a ladder or FBD"},
		"ladder condition":            {sstep(1, "A", true) + `<transition localId="2"><position x="1" y="1"/><connectionPointIn><connection refLocalId="1"/></connectionPointIn><condition><inline name=""><LD/></inline></condition></transition>` + sstep(3, "B", false, 2), "a transition condition written in LD"},
		"leads nowhere":               {sstep(1, "A", true) + strans(2, []int{1}, "Go", ""), "transition 2 leads to no step"},
		"bad qualifier":               {sstep(1, "A", true) + `<actionBlock localId="2"><position x="1" y="1"/><connectionPointIn><connection refLocalId="1"/></connectionPointIn><action qualifier="XX"><reference name="Lamp"/></action></actionBlock>`, `the action qualifier "XX" is not supported`},
		"timed without time":          {sstep(1, "A", true) + `<actionBlock localId="2"><position x="1" y="1"/><connectionPointIn><connection refLocalId="1"/></connectionPointIn><action qualifier="D"><reference name="Lamp"/></action></actionBlock>`, "the timed qualifier D on Lamp has no duration"},
		"action block off a non-step": {sstep(1, "A", true) + `<actionBlock localId="2"><position x="1" y="1"/><connectionPointIn><connection refLocalId="9"/></connectionPointIn></actionBlock>`, "which is not a step"},
		"sim convergence of alternatives": {sstep(1, "A", true) + sstep(2, "B", false) + sstep(3, "C", false) +
			`<selectionConvergence localId="4"><position x="0" y="4"/><connectionPointIn><connection refLocalId="1"/></connectionPointIn><connectionPointIn><connection refLocalId="2"/></connectionPointIn></selectionConvergence>` +
			`<simultaneousConvergence localId="5"><position x="0" y="5"/><connectionPointIn><connection refLocalId="4"/></connectionPointIn><connectionPointIn><connection refLocalId="3"/></connectionPointIn></simultaneousConvergence>` +
			strans(6, []int{5}, "Go", "") + sstep(7, "D", false, 6), "a simultaneous convergence of alternatives is not supported"},
		"duplicate step": {sstep(1, "A", true) + sstep(2, "a", false), "two steps are named a"},
	} {
		t.Run(name, func(t *testing.T) {
			p, _ := importSFC(t, c.body, "")
			if p.Imported != 0 || !noteWith(p, "Q", "pou", c.want) {
				t.Errorf("imported %d; notes %v; want %q", p.Imported, p.Notes, c.want)
			}
		})
	}
}
