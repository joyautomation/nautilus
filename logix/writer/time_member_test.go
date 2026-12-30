package writer_test

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/importer"
	"github.com/joyautomation/nautilus/logix/writer"
)

// A TIME member of a STRUCT has no Logix type: it is a DINT of milliseconds,
// with its start value and init: in milliseconds, and every use the writer
// emits is in that unit.

const timeMemberLib = `TYPE
  Vlv : STRUCT
    Travel : TIME := T#10s;
    Steps  : ARRAY [0..2] OF TIME;
    Go     : BOOL;
  END_STRUCT;
END_TYPE
`

var timeMemberOpts = writer.Options{Controller: "C", Program: "Main", Routine: "Main", Libs: []string{timeMemberLib}}

const timeMemberLD = `PROGRAM Main
VAR v : Vlv; t : TON; u : TON; b : BOOL; n : DINT; END_VAR
LD
  RUNG a  v.Go t:TON(PT := v.Travel) ( b )
  RUNG a2 v.Go u:TON(PT := v.Steps[1]) ( b )
  RUNG c  GT(v.Travel, T#2s) ( b )
  RUNG d  { n := TIME_TO_DINT(v.Travel); }
  RUNG e  { v.Travel := T#5s; }
  RUNG f  { v.Travel := DINT_TO_TIME(n); }
  RUNG g  { v.Travel := v.Travel - T#500ms; }
END_LD
END_PROGRAM
`

const timeMemberST = `PROGRAM Main
VAR v : Vlv; t : TON; x : TIME; b : BOOL; n : DINT; END_VAR
x := v.Travel + T#1s;
x := v.Steps[1] - T#500ms;
b := v.Travel > T#0s;
b := v.Travel > 5;
n := TIME_TO_DINT(v.Travel);
v.Travel := DINT_TO_TIME(n);
t(IN := v.Go, PT := v.Travel);
b := t.ET >= v.Travel;
END_PROGRAM
`

var routineText = regexp.MustCompile(`<!\[CDATA\[(.*?)\]\]>`)

func texts(doc []byte, element string) []string {
	m := regexp.MustCompile(`(?s)<` + element + `>.*</` + element + `>`).FindString(string(doc))
	var out []string
	for _, c := range routineText.FindAllStringSubmatch(m, -1) {
		out = append(out, c[1])
	}
	return out
}

func memberData(t *testing.T, doc []byte) string {
	t.Helper()
	m := regexp.MustCompile(`(?s)<Tag Name="v" .*?</Tag>`).FindString(string(doc))
	if m == "" {
		t.Fatalf("no tag v in\n%s", doc)
	}
	return m
}

func wantLines(t *testing.T, got, want []string) {
	t.Helper()
	for _, w := range want {
		if !slices.Contains(got, w) {
			t.Errorf("no %q in %q", w, got)
		}
	}
}

func TestTimeMemberLadder(t *testing.T) {
	doc, diags, err := writer.Write(timeMemberLD, timeMemberOpts)
	if err != nil || len(diags) != 0 {
		t.Fatal(err, diags)
	}
	wantLines(t, texts(doc, "RLLContent"), []string{
		"MOVE(v.Travel,t.PRE);",
		"MOVE(v.Steps[1],u.PRE);",
		"GT(v.Travel,2000)OTE(b);",
		"MOVE(v.Travel,n);",
		"MOVE(5000,v.Travel);",
		"MOVE(n,v.Travel);",
		"SUB(v.Travel,500,v.Travel);",
	})
	for _, w := range []string{
		`Name="Travel" DataType="DINT" Radix="Decimal" Value="10000"`,
		`<Element Index="[2]" Value="0"/>`,
	} {
		if !strings.Contains(memberData(t, doc), w) {
			t.Errorf("no %s in\n%s", w, memberData(t, doc))
		}
	}
}

func TestTimeMemberST(t *testing.T) {
	doc, diags, err := writer.WriteST(timeMemberST, timeMemberOpts)
	if err != nil || len(diags) != 0 {
		t.Fatal(err, diags)
	}
	wantLines(t, texts(doc, "STContent"), []string{
		"x := (v.Travel + 1000);",
		"x := (v.Steps[1] - 500);",
		"b := (v.Travel > 0);",
		"b := v.Travel > 5;",
		"n := v.Travel;",
		"v.Travel := n;",
		"t.PRE := v.Travel;",
		"b := (t.ACC >= v.Travel);",
	})
}

// A manifest init: seeds a TIME member the way the runtime does
// (lang/ir/seed.go): a duration, with or without T#, or milliseconds.
func TestTimeMemberInit(t *testing.T) {
	src := `PROGRAM Main
VAR_EXTERNAL v : Vlv; END_VAR
LD
  RUNG a  v.Go ( v.Go )
END_LD
END_PROGRAM
`
	for _, c := range []struct {
		init any
		want string
	}{
		{"T#90s", "90000"}, {"1m30s", "90000"}, {90, "90"}, {float64(1500000), "1500000"},
	} {
		o := timeMemberOpts
		o.Inits = map[string]any{"v": map[string]any{"travel": c.init, "Steps": []any{c.init}}}
		doc, diags, err := writer.Write(src, o)
		if err != nil || len(diags) != 0 {
			t.Fatal(c.init, err, diags)
		}
		for _, w := range []string{`Name="Travel" DataType="DINT" Radix="Decimal" Value="` + c.want + `"`, `<Element Index="[0]" Value="` + c.want + `"/>`} {
			if !strings.Contains(memberData(t, doc), w) {
				t.Errorf("init %v: no %s in\n%s", c.init, w, memberData(t, doc))
			}
		}
	}
	for _, bad := range []any{"T#-5s", "T#30d", "T#1500us", -1, 2.5, true, "soon"} {
		for _, init := range []map[string]any{{"Travel": bad}, {"Steps": []any{bad}}} {
			o := timeMemberOpts
			o.Inits = map[string]any{"v": init}
			_, diags, _ := writer.Write(src, o)
			if !slices.ContainsFunc(diags, func(d writer.Diag) bool { return strings.Contains(d.Message, "a TIME member carries") }) {
				t.Errorf("init %v: %v", init, diags)
			}
		}
	}
}

// A declared start value a DINT of milliseconds cannot hold is refused.
func TestTimeMemberDeclaredRange(t *testing.T) {
	inner := "Inner : STRUCT A : TIME := T#1s; END_STRUCT; "
	for _, decl := range []string{
		"A : TIME := T#30d;", "A : TIME := -T#5s;",
		// an outer type's override of a nested member
		"In : Inner := (A := T#30d);", "In : Inner := (A := -T#5s);",
	} {
		lib := "TYPE " + inner + "Vlv : STRUCT " + decl + " Go : BOOL; END_STRUCT; END_TYPE\n"
		o := timeMemberOpts
		o.Libs = []string{lib}
		_, diags, _ := writer.Write("PROGRAM Main\nVAR v : Vlv; END_VAR\nLD\n  RUNG a  v.Go ( v.Go )\nEND_LD\nEND_PROGRAM\n", o)
		if !slices.ContainsFunc(diags, func(d writer.Diag) bool { return strings.Contains(d.Message, "about 24.8 days") }) {
			t.Errorf("%s: %v", decl, diags)
		}
	}
}

// Import of what was written changes nothing on the way back: the import
// cannot know a DINT member was TIME, so it stays a DINT in the project,
// and the same rungs and tag data are written again.
func TestTimeMemberRoundTrip(t *testing.T) {
	src := strings.Replace(timeMemberLD, "VAR v : Vlv; ", "VAR_EXTERNAL v : Vlv; END_VAR\nVAR ", 1)
	o := timeMemberOpts
	doc, diags, err := writer.Write(src, o)
	if err != nil || len(diags) != 0 {
		t.Fatal(err, diags)
	}
	f, err := l5x.Parse(doc)
	if err != nil {
		t.Fatal(err)
	}
	p, err := importer.Import(f, importer.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var tags []struct {
		Name string
		Init any
	}
	if err := yaml.Unmarshal(p.Files["tags/logix.yaml"], &tags); err != nil {
		t.Fatal(err)
	}
	o.Inits = map[string]any{}
	for _, tag := range tags {
		o.Inits[tag.Name] = tag.Init
	}
	o.Libs = []string{string(p.Files["lib/logix_types.st"])}
	prog := string(p.Files["Main.ld"])
	out, diags, err := writer.Write(prog, o)
	if err != nil || len(diags) != 0 {
		t.Fatalf("%v %v\n%s", err, diags, prog)
	}
	if was, now := texts(doc, "RLLContent"), texts(out, "RLLContent"); !slices.Equal(was, now) {
		t.Errorf("rungs changed:\n%q\n%q\n%s", was, now, prog)
	}
	if was, now := memberData(t, doc), memberData(t, out); was != now {
		t.Errorf("tag changed:\n%s\n%s", was, now)
	}
}

// The Valve equipment template's shape: a block that takes the STRUCT by
// reference, keeps a TIME local from a member, and feeds its timers from it.
func TestTimeMemberInABlock(t *testing.T) {
	lib := `TYPE Vlv : STRUCT Travel : TIME := T#10s; Cmd : BOOL; Fail : BOOL; END_STRUCT; END_TYPE
FUNCTION_BLOCK Ctl
VAR_IN_OUT v : Vlv; END_VAR
VAR tmr : TON; limit : TIME; END_VAR
IF v.Travel > T#0s THEN
    limit := v.Travel;
ELSE
    limit := T#10s;
END_IF;
tmr(IN := v.Cmd, PT := limit);
v.Fail := tmr.Q;
END_FUNCTION_BLOCK
`
	doc, diags, err := writer.WriteST("PROGRAM Main\nVAR v : Vlv; c : Ctl; END_VAR\nc(v := v);\nEND_PROGRAM\n",
		writer.Options{Controller: "C", Libs: []string{lib}})
	if err != nil || len(diags) != 0 {
		t.Fatal(err, diags)
	}
	for _, w := range []string{"limit := v.Travel;", "tmr.PRE := limit;", "limit := 10000;", `Name="Travel" DataType="DINT"`} {
		if !strings.Contains(string(doc), w) {
			t.Errorf("no %q in\n%s", w, doc)
		}
	}
}

// The ST form round trips too: the import declares the member DINT, and
// the project it makes writes the same types, tags and routine again.
func TestTimeMemberRoundTripST(t *testing.T) {
	// Without the timer lines: the import of an ST routine declares no timer
	// for its TONR, TIME member or not.
	body, _, _ := strings.Cut(timeMemberST, "t(IN :=")
	src := strings.Replace(body+"END_PROGRAM\n", "VAR v : Vlv; t : TON; ", "VAR_EXTERNAL v : Vlv; END_VAR\nVAR ", 1)
	o := timeMemberOpts
	doc, diags, err := writer.WriteST(src, o)
	if err != nil || len(diags) != 0 {
		t.Fatal(err, diags)
	}
	f, err := l5x.Parse(doc)
	if err != nil {
		t.Fatal(err)
	}
	p, err := importer.Import(f, importer.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var tags []struct {
		Name string
		Init any
	}
	if err := yaml.Unmarshal(p.Files["tags/logix.yaml"], &tags); err != nil {
		t.Fatal(err)
	}
	o.Inits = map[string]any{}
	for _, tag := range tags {
		o.Inits[tag.Name] = tag.Init
	}
	o.Libs = []string{string(p.Files["lib/logix_types.st"])}
	prog := string(p.Files["Main.st"])
	out, diags, err := writer.WriteST(prog, o)
	if err != nil || len(diags) != 0 {
		t.Fatalf("%v %v\n%s", err, diags, prog)
	}
	for _, section := range []string{"DataTypes", "Tags", "STContent"} {
		re := regexp.MustCompile(`(?s)<` + section + `>.*?</` + section + `>`)
		was, now := re.FindAllString(string(doc), -1), re.FindAllString(string(out), -1)
		if len(was) == 0 || !slices.Equal(was, now) {
			t.Errorf("%s changed:\n%s\n%s\n%s", section, was, now, prog)
		}
	}
}

// In an FBD routine a TIME member wires to a timer's preset and compares
// with a number of milliseconds; a T# literal in a compare is refused, as
// beside a TIME variable.
func TestTimeMemberFBD(t *testing.T) {
	write := func(body string) ([]byte, []writer.Diag) {
		doc, diags, err := writer.WriteRoutine("m.fbd", "PROGRAM Main\nVAR v : Vlv; t : TON; b : BOOL; END_VAR\nFBD\n"+body+"\nEND_FBD\nEND_PROGRAM\n", timeMemberOpts)
		if err != nil {
			t.Fatal(err)
		}
		return doc, diags
	}
	doc, diags := write("  t(IN := v.Go, PT := v.Travel)\n  b := GT(v.Travel, 2000)")
	if len(diags) != 0 {
		t.Fatal(diags)
	}
	for _, w := range []string{`Operand="v.Travel"`, `ToParam="PRE"`, `Name="SourceB" DataType="REAL" Value="2000.0"`} {
		if !strings.Contains(string(doc), w) {
			t.Errorf("no %s in\n%s", w, doc)
		}
	}
	_, diags = write("  b := GT(v.Travel, T#2s)")
	if !slices.ContainsFunc(diags, func(d writer.Diag) bool { return strings.Contains(d.Message, "compare milliseconds") }) {
		t.Errorf("GT(v.Travel, T#2s): %v", diags)
	}
}
