package deploy

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/diff"
)

const madePartial = `<RSLogix5000Content><Controller Name="C">
<Tags Use="Context">
<Tag Name="Extra" TagType="Base" DataType="DINT" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/>
</Tags>
<Programs Use="Context"><Program Use="Context" Name="Line">
<Tags Use="Context">
<Tag Name="Extra" TagType="Base" DataType="DINT" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/>
<Tag Name="Old" TagType="Base" DataType="DINT" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/>
</Tags>
</Program></Programs></Controller></RSLogix5000Content>`

const madeExtra = `<Tag Name="Extra" TagType="Base" DataType="DINT" Radix="Decimal" Constant="false" ExternalAccess="Read/Write">
<Data Format="Decorated">
<DataValue DataType="DINT" Radix="Decimal" Value="500"/>
</Data>
</Tag>`

// The tag the plan makes goes into the partial whole, in its program and
// nowhere else; a tag the plan makes and the partial lacks, or data on any
// other tag, sends nothing.
func TestSpliceMade(t *testing.T) {
	got, err := spliceMade([]byte(madePartial), map[string][]byte{"line/extra": []byte(madeExtra)})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), `<Program Use="Context" Name="Line">
<Tags Use="Context">
`+madeExtra+"\n<Tag Name=\"Old\"") || strings.Count(string(got), "<Data ") != 1 {
		t.Errorf("the program's Extra is not the plan's element:\n%s", got)
	}
	if _, err := spliceMade([]byte(madePartial), map[string][]byte{"line/other": []byte(madeExtra)}); err == nil || !strings.Contains(err.Error(), "the plan makes tag line.other, and the online edit does not name it: not sent, a download is needed") {
		t.Errorf("a made tag the partial lacks: %v", err)
	}
	if _, err := spliceMade([]byte(madePartial), map[string][]byte{"line/extra": []byte(strings.Split(madeExtra, "\n")[0] + "\n</Tag>")}); err == nil || !strings.Contains(err.Error(), "tag line.extra would be made without its data, so at 0: not sent, a download is needed") {
		t.Errorf("a made tag without data: %v", err)
	}
	// A rung of the partial that gives the timer another preset.
	bare := `<Tag Name="NewT" TagType="Base" DataType="TIMER" Constant="false" ExternalAccess="Read/Write"/>`
	if _, err := spliceMade(madeDoc(bare, "TON(NewT,600000,0);", ""), map[string][]byte{"p/newt": []byte(madeTimer("NewT", "60000", "0"))}); err == nil || !strings.Contains(err.Error(), "a rung gives it 600000 in its text") {
		t.Errorf("a preset in the rung's text: %v", err)
	}
	// An element that carries another tag along is refused by that tag's name.
	two := madeExtra + "\n" + strings.Replace(madeExtra, `Name="Extra"`, `Name="Old"`, 1)
	var de *OnlineDataError
	if _, err := spliceMade([]byte(madePartial), map[string][]byte{"line/extra": []byte(two)}); !errors.As(err, &de) || strings.Join(de.Tags, ",") != "Old" {
		t.Errorf("data on a tag the plan does not make: %v", err)
	}
}

// madeDoc is ontoUp with program P holding tag el and running routine body
// (an ST line, or a rung when it ends in ";" and starts with an instruction
// of ladder).
func madeDoc(el, rung, st string) []byte {
	routine := `<Routine Name="Main" Type="ST">` + "\n<STContent>\n<Line Number=\"0\">\n<![CDATA[" + st + "]]>\n</Line>\n</STContent>\n</Routine>"
	if strings.HasPrefix(st, "<Sheet") {
		routine = `<Routine Name="Main" Type="FBD">` + "\n<FBDContent SheetSize=\"Letter - 8.5 x 11 in\" SheetOrientation=\"Landscape\">\n" + st + "\n</FBDContent>\n</Routine>"
	}
	if rung != "" {
		routine = `<Routine Name="Main" Type="RLL">` + "\n<RLLContent>\n<Rung Number=\"0\" Type=\"N\">\n<Text>\n<![CDATA[" + rung + "]]>\n</Text>\n</Rung>\n</RLLContent>\n</Routine>"
	}
	return []byte(strings.NewReplacer("<Tags/>\n<Routines>", "<Tags>\n"+el+"\n</Tags>\n<Routines>",
		ontoUp[strings.Index(ontoUp, `<Routine Name`):strings.Index(ontoUp, "</Routines>")], routine+"\n").Replace(ontoUp))
}

func dintTag(name, v string) string {
	return `<Tag Name="` + name + `" TagType="Base" DataType="DINT" Radix="Decimal" Constant="false" ExternalAccess="Read/Write">` + "\n" +
		`<Data Format="Decorated">` + "\n" + `<DataValue DataType="DINT" Radix="Decimal" Value="` + v + `"/>` + "\n</Data>\n</Tag>"
}

func madeTimer(name, pre, acc string) string {
	return `<Tag Name="` + name + `" TagType="Base" DataType="TIMER" Constant="false" ExternalAccess="Read/Write">` + "\n" +
		`<Data Format="Decorated">` + "\n" + `<Structure DataType="TIMER">` + "\n" +
		`<DataValueMember Name="PRE" DataType="DINT" Radix="Decimal" Value="` + pre + `"/>` + "\n" +
		`<DataValueMember Name="ACC" DataType="DINT" Radix="Decimal" Value="` + acc + `"/>` + "\n" +
		`<DataValueMember Name="DN" DataType="BOOL" Value="0"/>` + "\n</Structure>\n</Data>\n</Tag>"
}

// madeBlock is an FBD block's backing tag with the members given, and
// blockSheet a sheet that draws it, each pin named wired from an IRef.
func madeBlock(name, typ string, members ...string) string {
	out := `<Tag Name="` + name + `" TagType="Base" DataType="` + typ + `" Constant="false" ExternalAccess="Read/Write">` + "\n" +
		`<Data Format="Decorated">` + "\n" + `<Structure DataType="` + typ + `">` + "\n"
	for i := 0; i < len(members); i += 3 {
		out += `<DataValueMember Name="` + members[i] + `" DataType="` + members[i+1] + `" Value="` + members[i+2] + `"/>` + "\n"
	}
	return out + "</Structure>\n</Data>\n</Tag>"
}

func blockSheet(block, operand string, wired ...string) string {
	out := `<Sheet Number="1">` + "\n" + `<Block Type="` + block + `" ID="0" X="200" Y="100" Operand="` + operand + `" HideDesc="false"/>` + "\n"
	for i, pin := range wired {
		id := fmt.Sprint(i + 1)
		out += `<IRef ID="` + id + `" X="100" Y="100" Operand="B" HideDesc="false"/>` + "\n" + `<Wire FromID="` + id + `" ToID="0" ToParam="` + pin + `"/>` + "\n"
	}
	return out + "</Sheet>"
}

// What the controller reads of a tag the edit made, after it: one no logic
// writes holds what was sent, or the edit is in doubt; one a routine writes
// is said and not compared, but for a preset no logic writes.
func TestMadeValues(t *testing.T) {
	for name, c := range map[string]struct {
		tag, sent, read, rung, st string
		said, bad                 string
	}{
		"held":                  {tag: "P.NewD", sent: dintTag("NewD", "500"), read: dintTag("NewD", "500"), st: "B := NewD;", said: "tag P.NewD, made by this edit, holds 500, as sent"},
		"moved":                 {tag: "P.NewD", sent: dintTag("NewD", "500"), read: dintTag("NewD", "0"), st: "B := NewD;", bad: "tag P.NewD, made by this edit, does not hold what was sent, and no routine writes it: 500 → 0"},
		"written":               {tag: "P.NewD", sent: dintTag("NewD", "500"), read: dintTag("NewD", "3"), st: "NewD := 3;", said: "tag P.NewD, made by this edit: sent 500, reads 3; not compared, routine P/Main writes it"},
		"a timer that runs":     {tag: "P.NewT", sent: madeTimer("NewT", "60000", "0"), read: madeTimer("NewT", "60000", "77"), rung: "TON(NewT,?,?);", said: "tag P.NewT, made by this edit: sent PRE 60000, reads ACC 77, PRE 60000; not compared, routine P/Main writes it"},
		"a preset dropped":      {tag: "P.NewT", sent: madeTimer("NewT", "60000", "0"), read: madeTimer("NewT", "0", "77"), rung: "TON(NewT,?,?);", said: "tag P.NewT, made by this edit: sent PRE 60000, reads ACC 77; not compared, routine P/Main writes it", bad: "tag P.NewT, made by this edit: PRE 60000 → 0 (sent → read), and no logic writes its preset"},
		"a preset written":      {tag: "P.NewT", sent: madeTimer("NewT", "60000", "0"), read: madeTimer("NewT", "5", "0"), st: "NewT.PRE := 5; TONR(NewT);", said: "tag P.NewT, made by this edit: sent PRE 60000, reads PRE 5; not compared, routine P/Main writes it"},
		"another type":          {tag: "P.NewD", sent: dintTag("NewD", "500"), read: strings.Replace(dintTag("NewD", "500"), `"DINT"`, `"REAL"`, 2), st: "B := NewD;", bad: "tag P.NewD, made by this edit, is REAL on the controller and was sent as DINT: it was there already"},
		"another type, written": {tag: "P.NewD", sent: dintTag("NewD", "500"), read: strings.Replace(dintTag("NewD", "500"), `"DINT"`, `"REAL"`, 2), st: "NewD := 3;", bad: "tag P.NewD, made by this edit, is REAL on the controller and was sent as DINT: it was there already"},
		"a block's setting held": {tag: "P.NewM", sent: madeBlock("NewM", "FBD_MATH", "SourceA", "REAL", "0.0", "SourceB", "REAL", "5.0"), read: madeBlock("NewM", "FBD_MATH", "SourceA", "REAL", "7.0", "SourceB", "REAL", "5.0"), st: blockSheet("ADD", "NewM", "SourceA"),
			said: "tag P.NewM, made by this edit: sent SourceB 5, reads SourceA 7, SourceB 5; not compared, routine P/Main writes it|tag P.NewM, made by this edit: SourceA not compared, a wire drives it"},
		"a block's setting dropped": {tag: "P.NewM", sent: madeBlock("NewM", "FBD_MATH", "SourceA", "REAL", "0.0", "SourceB", "REAL", "5.0"), read: madeBlock("NewM", "FBD_MATH", "SourceA", "REAL", "0.0", "SourceB", "REAL", "0.0"), st: blockSheet("ADD", "NewM", "SourceA"),
			said: "tag P.NewM, made by this edit: sent SourceB 5, reads every member 0; not compared, routine P/Main writes it|tag P.NewM, made by this edit: SourceA not compared, a wire drives it", bad: "tag P.NewM, made by this edit: SourceB 5 → 0 (sent → read), and no wire drives it"},
		"a block's setting wired": {tag: "P.NewM", sent: madeBlock("NewM", "FBD_MATH", "SourceA", "REAL", "0.0", "SourceB", "REAL", "5.0"), read: madeBlock("NewM", "FBD_MATH", "SourceA", "REAL", "0.0", "SourceB", "REAL", "0.0"), st: blockSheet("ADD", "NewM", "SourceA", "SourceB"),
			said: "tag P.NewM, made by this edit: sent SourceB 5, reads every member 0; not compared, routine P/Main writes it|tag P.NewM, made by this edit: SourceA not compared, a wire drives it|tag P.NewM, made by this edit: SourceB not compared, a wire drives it"},
		"a block's preset dropped": {tag: "P.NewT", sent: madeBlock("NewT", "FBD_TIMER", "TimerEnable", "BOOL", "0", "PRE", "DINT", "60000"), read: madeBlock("NewT", "FBD_TIMER", "TimerEnable", "BOOL", "0", "PRE", "DINT", "0"), st: blockSheet("TONR", "NewT", "TimerEnable"),
			said: "tag P.NewT, made by this edit: sent PRE 60000, reads every member 0; not compared, routine P/Main writes it|tag P.NewT, made by this edit: TimerEnable not compared, a wire drives it", bad: "tag P.NewT, made by this edit: PRE 60000 → 0 (sent → read), and no wire drives it"},
		"a block's preset wired": {tag: "P.NewT", sent: madeBlock("NewT", "FBD_TIMER", "TimerEnable", "BOOL", "0", "PRE", "DINT", "60000"), read: madeBlock("NewT", "FBD_TIMER", "TimerEnable", "BOOL", "0", "PRE", "DINT", "0"), st: blockSheet("TONR", "NewT", "TimerEnable", "PRE"),
			said: "tag P.NewT, made by this edit: sent PRE 60000, reads every member 0; not compared, routine P/Main writes it|tag P.NewT, made by this edit: PRE not compared, a wire drives it|tag P.NewT, made by this edit: TimerEnable not compared, a wire drives it"},
		"gone after the edit": {tag: "P.NewD", sent: dintTag("NewD", "500"), read: dintTag("Other", "500"), st: "B := NewD;", bad: "tag P.NewD, made by this edit: naut reads no value of it in what was sent or in what the controller holds"},
	} {
		t.Run(name, func(t *testing.T) {
			p := &OntoPlan{Tags: []OntoItem{{Name: c.tag}}}
			said, bad, err := p.madeValues(madeDoc(c.sent, c.rung, c.st), madeDoc(c.read, c.rung, c.st))
			if err != nil {
				t.Fatal(err)
			}
			if strings.Join(said, "|") != c.said || strings.Join(bad, "|") != c.bad {
				t.Errorf("said %q, bad %q\nwant %q, %q", said, bad, c.said, c.bad)
			}
		})
	}
}

// A made tag's plan line says its value, and for a one-shot's storage bit
// what its first scan does.
func TestMadeLine(t *testing.T) {
	for name, c := range map[string]struct {
		tag  *l5x.Tag
		body string
		want string
	}{
		"a DINT":           {&l5x.Tag{Name: "N", DataType: "DINT", Value: int64(500)}, "MOV(N,B);", "made by this edit, := 500"},
		"no value":         {&l5x.Tag{Name: "N", DataType: "DINT"}, "", "made by this edit, := its type's default"},
		"a timer":          {&l5x.Tag{Name: "T", DataType: "TIMER", Value: map[string]any{"PRE": int64(60000), "ACC": int64(0), "DN": false}}, "TON(T,?,?);", "made by this edit, := PRE 60000"},
		"a zero timer":     {&l5x.Tag{Name: "T", DataType: "TIMER", Value: map[string]any{"PRE": int64(0)}}, "", "made by this edit, := every member 0"},
		"a one-shot's bit": {&l5x.Tag{Name: "St", DataType: "BOOL", Value: false}, "XIC(A)ONS(st)OTE(B);", "made by this edit, := 0|starts at 0: if its condition holds on the first scan, the edge fires"},
		"an OSR's bit":     {&l5x.Tag{Name: "St", DataType: "BOOL", Value: false}, "XIC(A)OSR(St,B);", "made by this edit, := 0|starts at 0: if its condition holds on the first scan, the edge fires"},
		"an OSR's output":  {&l5x.Tag{Name: "Q", DataType: "BOOL", Value: false}, "XIC(A)OSR(St,Q);", "made by this edit, := 0"},
		"another's bit":    {&l5x.Tag{Name: "St", DataType: "BOOL", Value: false}, "XIC(A)ONS(Store)OTE(B);", "made by this edit, := 0"},
	} {
		if got := strings.Join(madeLine(c.tag, []byte(c.body)), "|"); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// A timer or counter the edit makes goes with one preset: a rung's literal
// one wins over the data on the controller, so another one sends nothing.
func TestPresetsAgree(t *testing.T) {
	for name, c := range map[string]struct{ el, rung, err string }{
		"from the data":     {madeTimer("NewT", "60000", "0"), "TON(NewT,?,?);", ""},
		"the same in both":  {madeTimer("NewT", "60000", "0"), "XIC(B)TON(NewT,60000,0);", ""},
		"another in text":   {madeTimer("NewT", "60000", "0"), "XIC(B)TON(newt, 600000, 0);", "tag P.NewT is made with PRE 60000, and a rung gives it 600000 in its text: not sent; give the rung the same preset, or download"},
		"a counter":         {strings.ReplaceAll(madeTimer("NewC", "100", "0"), "TIMER", "COUNTER"), "CTU(NewC,5,0);", "tag P.NewC is made with PRE 100, and a rung gives it 5 in its text: not sent; give the rung the same preset, or download"},
		"a tag there, bare": {`<Tag Name="NewT" TagType="Base" DataType="TIMER" Constant="false" ExternalAccess="Read/Write"/>`, "TON(NewT,600000,0);", ""},
	} {
		err := presetsAgree(madeDoc(c.el, c.rung, ""))
		if got := fmt.Sprint(err); c.err == "" && err != nil || c.err != "" && got != c.err {
			t.Errorf("%s: %v, want %q", name, err, c.err)
		}
	}
}

// Of the new tags a routine sent online names, the edit makes only a base
// tag of its own program, not an array or constant: every other one stays
// NOT sent with why.
func TestPlanOntoOnlineNewTag(t *testing.T) {
	const progQ = "<Program Name=\"Q\" TestEdits=\"false\" MainRoutineName=\"Main\" Disabled=\"false\" UseAsFolder=\"false\">\n<Tags/>\n<Routines/>\n</Program>\n</Programs>"
	newTag := `<Tag Name="New" TagType="Base" DataType="DINT" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/>` + "\n"
	for name, c := range map[string]struct {
		piece func(up string) string
		item  string
		why   string // "" when made
	}{
		"made":      {func(string) string { return hidingDoc(newTag, "B := New;", "") }, "P.New", ""},
		"not named": {func(string) string { return hidingDoc(newTag, "B := 2;", "") }, "P.New", "not on the controller"},
		"a constant": {func(string) string {
			return hidingDoc(strings.Replace(newTag, `Constant="false"`, `Constant="true"`, 1), "B := New;", "")
		}, "P.New", "it is a constant"},
		"an alias": {func(string) string { return hidingDoc(aliasTag("New", "B", ""), "B := New;", "") }, "P.New", "it is an alias, produced or consumed tag"},
		"an array": {func(string) string {
			return hidingDoc(strings.Replace(newTag, `DataType="DINT"`, `DataType="DINT" Dimensions="2"`, 1), "B := New[0];", "")
		}, "P.New", "it is an array"},
		"not measured": {func(string) string { return hidingDoc(strings.Replace(newTag, "DINT", "INT", 1), "B := New;", "") }, "P.New", "a new INT tag in an ST routine is not measured"},
		"a controller tag": {func(string) string {
			return strings.Replace(hidingDoc("", "B := New;", ""), "<Tags>\n", "<Tags>\n"+newTag, 1)
		}, "New", "an online edit makes no controller tag"},
		"another program's": {func(string) string {
			return strings.Replace(hidingDoc("", "B := New;", ""), "<Tags/>\n<Routines/>", "<Tags>\n"+newTag+"</Tags>\n<Routines/>", 1)
		}, "Q.New", "not on the controller"},
	} {
		t.Run(name, func(t *testing.T) {
			up := hidingDoc("", "B := 1;", "")
			piece := c.piece(up)
			if name == "another program's" {
				up = strings.Replace(up, "</Programs>", progQ, 1)
				piece = strings.Replace(strings.Replace(piece, "</Programs>", progQ, 1), "<Tags/>\n<Routines/>", "<Tags>\n"+newTag+"</Tags>\n<Routines/>", 1)
			}
			in := OntoInput{Upload: []byte(up), Base: NewBase(), Only: "P/Main", Online: true, OnlineNew: map[string]bool{"DINT/ST": true}}
			in.Pieces = []diff.Piece{{XML: []byte(piece)}}
			sums, err := diff.Fingerprints([]byte(up))
			if err != nil {
				t.Fatal(err)
			}
			in.Base.Had = &BaseNames{}
			in.Base.Routines["P/Main"] = BaseRoutine{Controller: sums["p/main"].Sum, Project: sums["p/main"].Sum}
			p, err := PlanOnto(in)
			if err != nil {
				t.Fatal(err)
			}
			made := slices.ContainsFunc(p.Tags, func(it OntoItem) bool { return it.Name == c.item })
			var why string
			for _, it := range p.NotSent {
				if it.Name == "tag "+c.item {
					why = it.String()
				}
			}
			if len(p.Replace) != 1 || len(p.Refusals) > 0 || made != (c.why == "") || c.why != "" && !strings.Contains(why, c.why) {
				t.Errorf("sends %v, makes %v; not sent %v; refused %q; want %s: %q", p.Replace, p.Tags, p.NotSent, p.Refusals, c.item, c.why)
			}
		})
	}
}
