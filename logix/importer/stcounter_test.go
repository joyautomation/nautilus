package importer

import (
	"strings"
	"testing"
)

// Counters in Logix ST (sttimer.go): the writer's statements for a CTU are
// folded back into nautilus's call and declared, so an export goes back as
// it was.

func TestSTRoutineCountersGoBackUnchanged(t *testing.T) {
	p, doc, out := timerWriteBack(t, `PROGRAM Calc
VAR
    x : BOOL;
    r : BOOL;
    q : BOOL;
    d : DINT;
    e : DINT;
    c : CTU;
    k : CTU;
    n : CTU;
    h : CTU;
END_VAR
c(CU := x, PV := 3, R := r);
c(CU := x AND NOT r OR q, PV := d, R := r AND q);
c(R := r);
c(CU := x, R := FALSE);
k(CU := x, PV := 10);
k(PV := d);
k();
k(CU := TRUE, Q => q, CV => e);
n.CU := x;
n(PV := 2);
q := c.Q AND k.CU AND n.Q;
e := c.CV + k.PV;
IF x THEN
    // a comment above the call
    h(CU := q, PV := 4, R := x);
END_IF;
END_PROGRAM
`)
	assertSameExport(t, doc, out)
	text := string(p.Files["Calc.st"])
	for _, want := range []string{
		"c : CTU;", "k : CTU;", "n : CTU;", "h : CTU;",
		"c(CU := x, PV := 3, R := r);",
		"c(R := r);",
		"c(CU := x, R := FALSE);",
		"k(CU := x, PV := 10);",
		"k();",
		"n.CU := x;",
		"e := (c.CV + k.PV);",
		"h(CU := q, PV := 4, R := x);",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
}

func TestSTAOIBodyCounterGoesBackUnchanged(t *testing.T) {
	lib := `FUNCTION_BLOCK Tally
VAR_INPUT
    Go : BOOL;
    Clr : BOOL;
END_VAR
VAR_OUTPUT
    Done : BOOL;
    Count : DINT;
END_VAR
VAR
    k : CTU;
    plain : CTU;
END_VAR
k(CU := Go, PV := 5, R := Clr);
plain(CU := k.Q, PV := 2);
Done := plain.Q;
Count := k.CV;
END_FUNCTION_BLOCK
`
	p, doc, out := timerWriteBack(t, `PROGRAM Calc
VAR
    x : BOOL;
    q : BOOL;
    d : Tally;
END_VAR
d(Go := x, Clr := q);
q := d.Done;
END_PROGRAM
`, lib)
	if body := strings.Join(libsOf(p), "\n"); !strings.Contains(body, "k : CTU;") || !strings.Contains(body, "plain : CTU;") {
		t.Errorf("the block's counters are not declared:\n%s", body)
	}
	assertSameExport(t, doc, out)
}

// stCounterDoc is stTimerDoc with FBD_COUNTER tag c, an array of
// them, and counters whose tags hold a preset, inputs and a count.
func stCounterDoc(body string) []byte {
	tag := func(name, member, typ, value string) string {
		return `<Tag Name="` + name + `" TagType="Base" DataType="FBD_COUNTER"><Data Format="Decorated"><Structure DataType="FBD_COUNTER">
<DataValueMember Name="` + member + `" DataType="` + typ + `" Value="` + value + `"/>
</Structure></Data></Tag>
`
	}
	tags := `<Tag Name="c" TagType="Base" DataType="FBD_COUNTER"/>
<Tag Name="some" TagType="Base" DataType="FBD_COUNTER" Dimensions="2"/>
` + tag("pre", "PRE", "DINT", "4") + tag("cue", "CUEnable", "BOOL", "1") + tag("res", "Reset", "BOOL", "1") +
		tag("cde", "CDEnable", "BOOL", "1") + tag("acc", "ACC", "DINT", "7")
	return []byte(strings.Replace(string(stTimerDoc(body)), "<Tags>\n", "<Tags>\n"+tags, 1))
}

// The writer's lines for c(CU := x, R := y).
const (
	ctuSave = "c.CDEnable := c.Reset AND c.CUEnable;\n"
	ctuUndo = "c.CDEnable := c.CDEnable AND c.CUEnable AND NOT c.Reset;\nIF c.CDEnable THEN\nc.CDEnable := 0;\nCTUD(c);\nc.CDEnable := 1;\nEND_IF;\n"
	ctuRun  = ctuSave + "c.CUEnable := x;\nc.Reset := y;\n" + ctuUndo + "CTUD(c);"
)

func TestSTCounterUsesWithNoNautilusFormAreRefused(t *testing.T) {
	for name, c := range map[string]struct{ body, want string }{
		"a bare reset":            {"c.Reset := y;\nCTUD(c);", "c.Reset is written apart"},
		"no save line":            {"c.CUEnable := x;\nc.Reset := y;\n" + ctuUndo + "CTUD(c);", "lacks `c.CDEnable"},
		"no reset line":           {ctuSave + "c.CUEnable := x;\n" + ctuUndo + "CTUD(c);", "no `c.Reset"},
		"undo with no call":       {strings.TrimSuffix(ctuRun, "\nCTUD(c);"), "c.CDEnable"},
		"a stray write":           {"CTUD(c);\nc.PRE := 5;", "written apart"},
		"CUEnable beside a reset": {ctuRun + "\nc.CUEnable := y;", "which a call resets"},
		"the CU bit":              {"CTUD(c);\ny := c.CU;", "c.CU has no nautilus form"},
		"OV":                      {"CTUD(c);\ny := c.OV;", "c.OV has no nautilus form"},
		"a bit of ACC":            {"CTUD(c);\ny := c.ACC.0;", "a bit of c.ACC"},
		"the whole counter":       {"CTUD(c);\nu := c;", "other than through CTUD"},
		"a comment inside":        {"c.CUEnable := x (* why *);\nCTUD(c);", "a comment inside"},
		"a comment in the undo":   {strings.Replace(ctuRun, "THEN", "THEN (* why *)", 1), "a comment inside"},
		"never run":               {"y := c.DN;", "run by no CTUD"},
		"a timer instruction":     {"TONR(c);", "other than through CTUD"},
		"an array":                {"CTUD(some[0]);", "array of counters"},
		"a held preset":           {"CTUD(pre);", "takes PV from its call"},
		"a held CU":               {"CTUD(cue);", "without writing CUEnable"},
		"a held reset":            {"CTUD(res);", "without writing Reset"},
		"a held CD":               {"CTUD(cde);", "without writing CDEnable"},
		"a held CU read":          {"cue.CUEnable := cue.CUEnable OR x;\nCTUD(cue);", "is read and its tag holds it set"},
	} {
		t.Run(name, func(t *testing.T) {
			p := mustImport(t, stCounterDoc(c.body))
			r := p.RoutineResults[0]
			if why := counterRefusals(p); r.Complete || !strings.Contains(why, c.want) {
				t.Errorf("complete=%t, want a refusal with %q, got %q\n%s", r.Complete, c.want, why, p.Files[r.File])
			}
			last := c.body[strings.LastIndexByte(c.body, '\n')+1:]
			if !strings.Contains(string(p.Files[r.File]), last) {
				t.Errorf("a refused counter's text was rewritten:\n%s", p.Files[r.File])
			}
			if strings.Contains(string(p.Files[r.File]), " : CTU") {
				t.Errorf("a refused counter was declared:\n%s", p.Files[r.File])
			}
		})
	}
}

func counterRefusals(p *Project) string {
	var out []string
	for _, n := range p.Notes {
		if n.Reason == "st-counter-refused" {
			out = append(out, n.Text)
		}
	}
	return strings.Join(out, "\n")
}

// Logix written by hand in the writer's shapes, spelled more loosely, and
// the call on the line of the export's CTUD.
func TestSTCounterShapesByHand(t *testing.T) {
	p := mustImport(t, stCounterDoc("c . PRE := n * 2;\n"+strings.ToLower(ctuSave)+"c.cuenable := (x);\nc.Reset := (y);\n"+ctuUndo+"ctud( c );\ny := c . DN;"))
	r := p.RoutineResults[0]
	body := string(p.Files[r.File])
	want := "END_VAR\n" + strings.Repeat("\n", 11) + "c(CU := x, PV := n * 2, R := y);\ny := c.Q;"
	if why := counterRefusals(p); !r.Complete || why != "" || !strings.Contains(body, want) || !strings.Contains(body, "c : CTU;") {
		t.Errorf("complete=%t %v, no %q in\n%q", r.Complete, why, want, body)
	}
}

// A count is state no call carries: said, as a COUNTER's on a rung is.
func TestSTCounterCountIsNoted(t *testing.T) {
	p := mustImport(t, stCounterDoc("CTUD(acc);"))
	var notes []string
	for _, n := range p.Notes {
		if n.Reason == "init" {
			notes = append(notes, n.Text)
		}
	}
	if r := p.RoutineResults[0]; !r.Complete || !strings.Contains(strings.Join(notes, "\n"), "acc (FBD_COUNTER): the export's ACC") {
		t.Errorf("complete=%t, want the ACC noted, got %q", r.Complete, notes)
	}
}

// A counter two routines name is one counter in Logix and would be two in
// nautilus.
func TestSTCounterSharedIsRefused(t *testing.T) {
	doc := string(stCounterDoc("CTUD(c);"))
	doc = strings.Replace(doc, "</Routines>", `<Routine Name="Other" Type="ST"><STContent><Line Number="0"><![CDATA[CTUD(c);]]></Line></STContent></Routine></Routines>`, 1)
	p := mustImport(t, []byte(doc))
	for _, r := range p.RoutineResults {
		if r.Complete {
			t.Errorf("%s: complete with a shared counter:\n%s", r.File, p.Files[r.File])
		}
	}
}

// A block's parameter is the caller's counter, not the block's own.
func TestSTCounterParameterIsRefused(t *testing.T) {
	doc := string(stCounterDoc("n := 1;"))
	doc = strings.Replace(doc, "<Programs>", `<AddOnInstructionDefinitions><AddOnInstructionDefinition Name="Run">
<Parameters><Parameter Name="pc" TagType="Base" DataType="FBD_COUNTER" Usage="InOut" Required="true"/></Parameters>
<Routines><Routine Name="Logic" Type="ST"><STContent><Line Number="0"><![CDATA[CTUD(pc);]]></Line></STContent></Routine></Routines>
</AddOnInstructionDefinition></AddOnInstructionDefinitions><Programs>`, 1)
	p := mustImport(t, []byte(doc))
	if why := counterRefusals(p); !strings.Contains(why, "a parameter of the block") {
		t.Errorf("want a refusal, got %q", why)
	}
}

// An upload holds what the last scan left in the tag. A call that writes
// those members is folded: the undo's own CTUD is not a second call.
func TestSTCounterHeldValuesTheCallWrites(t *testing.T) {
	for _, name := range []string{"pre", "cue", "res", "cde"} {
		body := strings.ReplaceAll("c.PRE := 4;\n"+ctuRun, "c.", name+".")
		body = strings.ReplaceAll(body, "CTUD(c)", "CTUD("+name+")")
		p := mustImport(t, stCounterDoc(body))
		r := p.RoutineResults[0]
		want := name + "(CU := x, PV := 4, R := y);"
		if why := counterRefusals(p); !r.Complete || why != "" || !strings.Contains(string(p.Files[r.File]), want) {
			t.Errorf("%s: complete=%t %v, no %q in\n%s", name, r.Complete, why, want, p.Files[r.File])
		}
	}
}

// An alias of a timer or counter is the same one: folding it under its own
// name would make two.
func TestSTBlockAliasIsRefused(t *testing.T) {
	for typ, body := range map[string]string{
		"FBD_COUNTER": "CTUD(c);\nCTUD(al);",
		"FBD_TIMER":   "TOFR(t);\nTOFR(al);",
	} {
		target := map[string]string{"FBD_COUNTER": "c", "FBD_TIMER": "t"}[typ]
		doc := strings.Replace(string(stCounterDoc(body)), "<Programs>",
			`<Tags><Tag Name="al" TagType="Alias" AliasFor="`+target+`"/><Tag Name="`+target+`" TagType="Base" DataType="`+typ+`"/></Tags><Programs>`, 1)
		// The routine's own c and t would shadow the controller's.
		doc = strings.Replace(doc, `<Tag Name="`+target+`" TagType="Base" DataType="`+typ+`"/>
`, "", 1)
		p := mustImport(t, []byte(doc))
		why := counterRefusals(p) + timerRefusals(p)
		if r := p.RoutineResults[0]; r.Complete || !strings.Contains(why, "al is an alias of "+target) {
			t.Errorf("%s: complete=%t, want the alias refused, got %q\n%s", typ, r.Complete, why, p.Files[r.File])
		}
	}
}

// Logix writes PRE before the input. Where one reads what the other writes,
// the call says PRE first too, and the export comes back the same.
func TestSTBlockPresetLeadsWhenTheInputReadsIt(t *testing.T) {
	p, doc, out := timerWriteBack(t, `PROGRAM Calc
VAR
    n : DINT;
    c : CTU;
    t : TON;
END_VAR
c(PV := n, CU := c.PV > c.CV);
t(PT := DINT_TO_TIME(n), IN := TIME_TO_DINT(t.PT) > 0);
END_PROGRAM
`)
	assertSameExport(t, doc, out)
	text := string(p.Files["Calc.st"])
	for _, want := range []string{"c(PV := n, CU := ", "t(PT := DINT_TO_TIME(n), IN := "} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
}

// The other way round, which only hand-written Logix says: a preset read
// from the input sees the last call's, as long as it leads.
func TestSTBlockPresetReadingTheInputLeads(t *testing.T) {
	p := mustImport(t, stCounterDoc("c.PRE := c.CUEnable;\nc.CUEnable := x;\nCTUD(c);"))
	r := p.RoutineResults[0]
	if body := string(p.Files[r.File]); !r.Complete || !strings.Contains(body, "c(PV := c.CU, CU := x);") {
		t.Errorf("complete=%t, want the preset first:\n%s", r.Complete, body)
	}
}
