package importer

import (
	"fmt"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/diff"
	"github.com/joyautomation/nautilus/logix/writer"
)

// Timers in Logix ST (sttimer.go): the writer's statements for a timer are
// folded back into nautilus's call and declared, so an export goes back as
// it was.

// timerWriteBack writes the source as an export, imports it, writes the
// import back, and returns the import with both documents.
func timerWriteBack(t *testing.T, src string, libs ...string) (p *Project, doc, out []byte) {
	t.Helper()
	opts := writer.Options{Controller: "Tank", ExportDate: "(pinned)", Libs: libs}
	doc, diags, err := writer.WriteProgram("Calc.st", src, opts)
	if err != nil || len(diags) > 0 {
		t.Fatalf("write: %v %v", err, diags)
	}
	p = mustImport(t, doc)
	for _, r := range p.RoutineResults {
		if !r.Complete {
			t.Fatalf("%s: import incomplete: %v", r.File, r.Reasons)
		}
	}
	var program string
	for _, r := range p.RoutineResults {
		if r.Language == "st" {
			program = string(p.Files[r.File])
		}
	}
	opts.Libs = libsOf(p)
	out, diags, err = writer.WriteProgram("Calc.st", program, opts)
	if err != nil || len(diags) > 0 {
		t.Fatalf("write-back: %v %v\n%s", err, diags, program)
	}
	return p, doc, out
}

// stText is every ST body of the export, program and blocks.
func stText(t *testing.T, doc []byte) string {
	t.Helper()
	f, err := l5x.Parse(doc)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, a := range f.Controller.AOIs {
		for _, r := range a.Routines {
			b.WriteString(r.Text + "\n")
		}
	}
	for _, pr := range f.Controller.Programs {
		for _, r := range pr.Routines {
			b.WriteString(r.Text + "\n")
		}
	}
	return b.String()
}

func assertSameExport(t *testing.T, doc, out []byte) {
	t.Helper()
	if in, got := stText(t, doc), stText(t, out); in != got {
		t.Errorf("ST changed:\n--- in\n%s\n--- out\n%s", in, got)
	}
	rep, err := diff.CompareXML(doc, out, diff.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if rep.ExitCode() != 0 {
		var b strings.Builder
		rep.Write(&b, false)
		t.Errorf("diff is not clean:\n%s", b.String())
	}
}

func TestSTRoutineTimersGoBackUnchanged(t *testing.T) {
	p, doc, out := timerWriteBack(t, `PROGRAM Calc
VAR
    x : BOOL;
    r : BOOL;
    q : BOOL;
    d : DINT;
    e : DINT;
    t : TON;
    a : TONR;
    f : TOF;
END_VAR
t(IN := x, PT := T#2s);
t(PT := DINT_TO_TIME(d));
t(IN := x AND NOT r OR q);
t();
a(IN := x, PT := T#2s, Reset := r);
a(IN := x, PT := DINT_TO_TIME(d));
f(IN := x, PT := T#500ms);
f();
e := TIME_TO_DINT(t.ET);
d := TIME_TO_DINT(f.PT);
q := t.IN AND t.Q AND a.Q AND f.Q;
t.IN := q;
t(PT := T#4s);
t.IN := x;
t();
t(IN := x AND NOT t.Q, PT := T#1s);
IF x THEN
    // a comment above the call
    t(IN := q, PT := T#3s);
END_IF;
END_PROGRAM
`)
	assertSameExport(t, doc, out)
	// What nautilus reads: a literal preset, a TIME read as one, a TONR
	// left without a Reset where Logix's is 0, and the dialect it needs.
	text := string(p.Files["Calc.st"])
	for _, want := range []string{
		"t(IN := x, PT := T#2000ms);",
		"a(IN := x, PT := DINT_TO_TIME(d));",
		"e := TIME_TO_DINT(t.ET);",
		"d := TIME_TO_DINT(f.PT);",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
	if !strings.Contains(string(p.Files["nautilus.yaml"]), "dialect: logix") {
		t.Errorf("a TONR needs dialect: logix:\n%s", p.Files["nautilus.yaml"])
	}
}

func TestSTAOIBodyTimerGoesBackUnchanged(t *testing.T) {
	lib := `FUNCTION_BLOCK Delay
VAR_INPUT
    Go : BOOL;
END_VAR
VAR_OUTPUT
    Done : BOOL;
    Elapsed : DINT;
END_VAR
VAR
    t : TON;
    off : TOF;
END_VAR
t(IN := Go, PT := T#2s);
off(IN := t.Q, PT := T#1s);
Done := off.Q;
Elapsed := TIME_TO_DINT(t.ET);
END_FUNCTION_BLOCK
`
	p, doc, out := timerWriteBack(t, `PROGRAM Calc
VAR
    x : BOOL;
    q : BOOL;
    d : Delay;
END_VAR
d(Go := x);
q := d.Done;
END_PROGRAM
`, lib)
	if body := strings.Join(libsOf(p), "\n"); !strings.Contains(body, "t : TON;") || !strings.Contains(body, "off : TOF;") {
		t.Errorf("the block's timers are not declared:\n%s", body)
	}
	assertSameExport(t, doc, out)
}

// stTimerDoc is a one-program export with FBD_TIMER tags t and u, an array of
// them, and a timer whose tag holds a preset.
func stTimerDoc(body string) []byte {
	var lines strings.Builder
	for i, l := range strings.Split(body, "\n") {
		fmt.Fprintf(&lines, "<Line Number=\"%d\"><![CDATA[%s]]></Line>\n", i, l)
	}
	return []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<RSLogix5000Content SchemaRevision="1.0" SoftwareRevision="38.01" TargetName="Tank" TargetType="Controller" ContainsContext="false" ExportDate="(pinned)">
<Controller Name="Tank" ProcessorType="1756-L85E" MajorRev="38" MinorRev="11">
<Programs><Program Name="Line" MainRoutineName="Calc">
<Tags>
<Tag Name="t" TagType="Base" DataType="FBD_TIMER"/>
<Tag Name="u" TagType="Base" DataType="FBD_TIMER"/>
<Tag Name="many" TagType="Base" DataType="FBD_TIMER" Dimensions="2"/>
<Tag Name="held" TagType="Base" DataType="FBD_TIMER">
<Data Format="Decorated"><Structure DataType="FBD_TIMER">
<DataValueMember Name="PRE" DataType="DINT" Radix="Decimal" Value="4000"/>
</Structure></Data>
</Tag>
<Tag Name="on" TagType="Base" DataType="FBD_TIMER">
<Data Format="Decorated"><Structure DataType="FBD_TIMER">
<DataValueMember Name="TimerEnable" DataType="BOOL" Value="1"/>
</Structure></Data>
</Tag>
<Tag Name="x" TagType="Base" DataType="BOOL"/>
<Tag Name="y" TagType="Base" DataType="BOOL"/>
<Tag Name="n" TagType="Base" DataType="DINT"/>
</Tags>
<Routines><Routine Name="Calc" Type="ST"><STContent>
` + lines.String() + `</STContent></Routine></Routines>
</Program></Programs>
<Tasks><Task Name="MainTask" Type="CONTINUOUS" Priority="10" Watchdog="500">
<ScheduledPrograms><ScheduledProgram Name="Line"/></ScheduledPrograms></Task></Tasks>
</Controller></RSLogix5000Content>
`)
}

func TestSTTimerUsesWithNoNautilusFormAreRefused(t *testing.T) {
	const run = "t.TimerEnable := x;\nt.Reset := NOT (x);\nTONR(t);\n"
	for name, c := range map[string]struct{ body, want string }{
		"no Reset line":          {"t.TimerEnable := x;\nTONR(t);", "without `t.Reset"},
		"Reset of another kind":  {"t.TimerEnable := x;\nt.Reset := y;\nTONR(t);", "not `NOT (the input)`"},
		"Reset with more to it":  {"t.TimerEnable := x;\nt.Reset := NOT x AND y;\nTONR(t);", "or `NOT (the input) OR (the reset)`"},
		"more after the reset":   {"t.TimerEnable := x;\nt.Reset := NOT x OR y AND x;\nTONR(t);", "or `NOT (the input) OR (the reset)`"},
		"Reset of another input": {"t.TimerEnable := x;\nt.Reset := NOT (y);\nTONR(t);", "does not negate"},
		"Reset of another timer": {"t.Reset := NOT (u.TimerEnable);\nTONR(t);", "does not negate"},
		"a split group":          {"t.TimerEnable := x;\ny := x;\nt.Reset := NOT (x);\nTONR(t);", "does not negate"},
		"a stray write":          {run + "t.PRE := 5;", "written apart"},
		"TT":                     {run + "y := t.TT;", "t.TT has no nautilus form"},
		"a bit of ACC":           {run + "y := t.ACC.0;", "a bit of t.ACC"},
		"the whole timer":        {run + "u := t;", "other than through"},
		"a comment inside":       {"t.TimerEnable := x (* why *);\nt.Reset := NOT (x);\nTONR(t);", "a comment inside"},
		"two kinds":              {run + "TOFR(t);", "both as a TON and as a TOF"},
		"never run":              {"y := t.DN;", "run by no TONR or TOFR"},
		"an array":               {"TOFR(many[0]);", "array of timers"},
		"no operand after OR":    {"t.TimerEnable := x;\nt.Reset := NOT (x) OR ;\nTONR(t);", "or `NOT (the input) OR (the reset)`"},
		"no operand after NOT":   {"t.TimerEnable := x;\nt.Reset := NOT ;\nTONR(t);", "not `NOT (the input)`"},
		"a held enable":          {"TOFR(on);", "starts with IN off"},
		"a held enable read":     {"on.TimerEnable := on.TimerEnable OR x;\nTOFR(on);", "is read and its tag holds it set"},
		"a held preset":          {"TOFR(held);", "no PRE and its tag holds one"},
	} {
		t.Run(name, func(t *testing.T) {
			p := mustImport(t, stTimerDoc(c.body))
			r := p.RoutineResults[0]
			if why := timerRefusals(p); r.Complete || !strings.Contains(why, c.want) {
				t.Errorf("complete=%t, want a refusal with %q, got %q\n%s", r.Complete, c.want, why, p.Files[r.File])
			}
			last := c.body[strings.LastIndexByte(c.body, '\n')+1:]
			if !strings.Contains(string(p.Files[r.File]), last) {
				t.Errorf("a refused timer's text was rewritten:\n%s", p.Files[r.File])
			}
			if strings.Contains(string(p.Files[r.File]), " : TO") {
				t.Errorf("a refused timer was declared:\n%s", p.Files[r.File])
			}
		})
	}
}

// timerRefusals are the import's notes on the timers it would not fold.
func timerRefusals(p *Project) string {
	var out []string
	for _, n := range p.Notes {
		if n.Reason == "st-timer-refused" {
			out = append(out, n.Text)
		}
	}
	return strings.Join(out, "\n")
}

// A statement over two lines leaves as many lines as it had.
func TestSTTimerStatementOverTwoLines(t *testing.T) {
	p := mustImport(t, stTimerDoc("t.TimerEnable := x AND\ny;\nt.Reset := NOT (x AND y);\nTONR(t);\nn := 1;"))
	body := string(p.Files[p.RoutineResults[0].File])
	if want := "END_VAR\n\n\n\n\nt(IN := x AND y);\nn := 1;"; !strings.Contains(body, want) {
		t.Errorf("no %q in\n%q", want, body)
	}
}

// Logix written by hand in the shapes the writer uses, spelled more loosely.
func TestSTTimerShapesByHand(t *testing.T) {
	p := mustImport(t, stTimerDoc("t . PRE := n * 2;\nt.TimerEnable := (x);\nt.Reset := not x;\ntonr( t );\ny := t . DN; TOFR(u);"))
	r := p.RoutineResults[0]
	body := string(p.Files[r.File])
	// The call is on the TONR's line, so a message names the export's line.
	for _, want := range []string{"END_VAR\n\n\n\n\nt(IN := x, PT := DINT_TO_TIME(n * 2));\ny := t.Q; u();", "t : TON;", "u : TOF;"} {
		if why := timerRefusals(p); !r.Complete || why != "" || !strings.Contains(body, want) {
			t.Errorf("complete=%t %v, no %q in\n%s", r.Complete, why, want, body)
		}
	}
}

// A timer two routines name, or two programs, is one timer in Logix and
// would be two in nautilus. A lone routine's keeps one name.
func TestSTTimerSharedIsRefused(t *testing.T) {
	const run = "t.TimerEnable := x;\nt.Reset := NOT (x);\nTONR(t);\ny := t.DN;"
	routine := func(name, body string) string {
		var lines strings.Builder
		for i, l := range strings.Split(body, "\n") {
			fmt.Fprintf(&lines, "<Line Number=\"%d\"><![CDATA[%s]]></Line>\n", i, l)
		}
		return `<Routine Name="` + name + `" Type="ST"><STContent>` + lines.String() + `</STContent></Routine>`
	}
	doc := string(stTimerDoc("@A@"))
	start, end := strings.Index(doc, "<Routines>"), strings.Index(doc, "</Routines>")
	with := func(routines ...string) *Project {
		return mustImport(t, []byte(doc[:start]+"<Routines>"+strings.Join(routines, "")+doc[end:]))
	}
	p := with(routine("Calc", run), routine("Other", "TOFR(t);"))
	for _, r := range p.RoutineResults {
		if r.Complete {
			t.Errorf("%s: complete with a shared timer:\n%s", r.File, p.Files[r.File])
		}
	}
	// Split into two files, the program's tags are renamed; a timer only
	// one routine names is declared, called and read under one name.
	p = with(routine("Calc", run), routine("Other", "n := 1;"))
	r := p.RoutineResults[0]
	if body := string(p.Files[r.File]); !r.Complete || !strings.Contains(body, "t : TON;") || !strings.Contains(body, "t(IN := Line_x);") || !strings.Contains(body, " := t.Q;") {
		t.Errorf("complete=%t, want t declared, called and read:\n%s", r.Complete, body)
	}
}

// A block's parameter is the caller's timer, not the block's own.
func TestSTTimerParameterIsRefused(t *testing.T) {
	doc := string(stTimerDoc("n := 1;"))
	doc = strings.Replace(doc, "<Programs>", `<AddOnInstructionDefinitions><AddOnInstructionDefinition Name="Run">
<Parameters><Parameter Name="pt" TagType="Base" DataType="FBD_TIMER" Usage="InOut" Required="true"/></Parameters>
<Routines><Routine Name="Logic" Type="ST"><STContent><Line Number="0"><![CDATA[TOFR(pt);]]></Line></STContent></Routine></Routines>
</AddOnInstructionDefinition></AddOnInstructionDefinitions><Programs>`, 1)
	p := mustImport(t, []byte(doc))
	if why := timerRefusals(p); !strings.Contains(why, "a parameter of the block") {
		t.Errorf("want a refusal, got %q", why)
	}
}
