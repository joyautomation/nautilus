package deploy

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/diff"
)

// The plan itself, where the commands (cmd/naut/logixonto_test.go) cannot
// reach: what it refuses to be asked, and the check of its own result.

const ontoUp = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<RSLogix5000Content SchemaRevision="1.0" SoftwareRevision="38.01" TargetName="C" TargetType="Controller" ContainsContext="false">
<Controller Use="Target" Name="C">
<Tags/>
<Programs>
<Program Name="P" TestEdits="false" MainRoutineName="Main" Disabled="false" UseAsFolder="false">
<Tags/>
<Routines>
<Routine Name="Main" Type="ST">
<STContent>
<Line Number="0">
<![CDATA[A := 1;]]>
</Line>
</STContent>
</Routine>
</Routines>
</Program>
</Programs>
</Controller>
</RSLogix5000Content>
`

func ontoIn(project string, base *Base) OntoInput {
	return OntoInput{Upload: []byte(ontoUp), Pieces: []diff.Piece{{XML: []byte(project)}}, Base: base}
}

func ontoBase(t *testing.T, controller, project string) *Base {
	t.Helper()
	b := NewBase()
	for _, d := range []string{controller, project} {
		sums, err := diff.Fingerprints([]byte(d))
		if err != nil {
			t.Fatal(err)
		}
		e := b.Routines["P/Main"]
		if e.Controller == "" {
			e.Controller = sums["p/main"].Sum
		}
		e.Project = sums["p/main"].Sum
		b.Routines["P/Main"] = e
	}
	return b
}

func TestPlanOntoRefusesAPartialUpload(t *testing.T) {
	in := ontoIn(ontoUp, nil)
	in.Upload = []byte(strings.Replace(ontoUp, `TargetType="Controller"`, `TargetType="Program"`, 1))
	if _, err := PlanOnto(in); err == nil || !strings.Contains(err.Error(), "not a whole project") {
		t.Errorf("a partial export was planned onto: %v", err)
	}
}

func TestOntoDocumentRefusesARefusedPlan(t *testing.T) {
	in := ontoIn(ontoUp, nil)
	in.Unrendered = map[string]string{"P/Main": "its import is incomplete"}
	p, err := PlanOnto(in)
	if err != nil {
		t.Fatal(err)
	}
	var refused *OntoRefusedError
	if doc, err := p.Document(); doc != nil || !errors.As(err, &refused) || !strings.Contains(err.Error(), "routine P/Main cannot be written: its import is incomplete") {
		t.Errorf("want the refusal and no document, got %v, %d bytes", err, len(doc))
	}
}

// The result is compared with the upload before anyone gets it: a routine
// that is not the project's, or a change the plan does not name, is no
// document.
func TestOntoDocumentChecksItsResult(t *testing.T) {
	ours := strings.Replace(ontoUp, "A := 1;", "A := 2;", 1)
	plan := func() *OntoPlan {
		t.Helper()
		p, err := PlanOnto(ontoIn(ours, ontoBase(t, ontoUp, ontoUp)))
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Replace) != 1 || len(p.Refusals) > 0 {
			t.Fatalf("want one routine to replace: %+v", p)
		}
		return p
	}
	if doc, err := plan().Document(); err != nil || string(doc) != ours {
		t.Fatalf("the plan as made: %v\n%s", err, doc)
	}
	p := plan()
	p.bodies["p/main"] = []byte(strings.Replace(string(p.bodies["p/main"]), "A := 2;", "A := 3;", 1))
	if doc, err := p.Document(); doc != nil || err == nil || !strings.Contains(err.Error(), "does not read as the project's") {
		t.Errorf("another routine passed as the project's: %v", err)
	}
	p = plan()
	p.bodies["p/main"] = append(p.bodies["p/main"], []byte("\n"+`<Routine Name="Stray" Type="ST"><STContent/></Routine>`)...)
	if doc, err := p.Document(); doc != nil || err == nil || !strings.Contains(err.Error(), "routine P/Stray") {
		t.Errorf("a change the plan does not name passed: %v", err)
	}
}

// A write that the controller does not hold is said when the next one sends
// the routine again, also for an edit of its text alone; and a tag two writes
// added is noted once.
func TestPlanOntoSaysTheLastWriteHeldIt(t *testing.T) {
	const note = "the last write held it too: if that was loaded, it was changed on the controller since"
	tagged := strings.Replace(ontoUp, "<Tags/>", `<Tags><Tag Name="Extra" TagType="Base" DataType="BOOL" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"><Data Format="L5K"><![CDATA[0]]></Data><Data Format="Decorated"><DataValue DataType="BOOL" Radix="Decimal" Value="0"/></Data></Tag></Tags>`, 1)
	for name, to := range map[string]string{"code": "A := 2;", "text alone": "A := 1; // as before"} {
		b := ontoBase(t, ontoUp, ontoUp)
		for n := range 2 {
			p, err := PlanOnto(ontoIn(strings.Replace(tagged, "A := 1;", to, 1), b))
			if err != nil || len(p.Replace) != 1 || len(p.Tags) != 1 || len(p.Refusals) > 0 {
				t.Fatalf("%s: want one routine and one tag to send: %+v, %v", name, p, err)
			}
			if said := strings.Contains(p.Replace[0].String(), note); said != (n == 1) {
				t.Errorf("%s: write %d says it: %v: %s", name, n+1, said, p.Replace[0])
			}
			p.RecordSent(b)
		}
		if !reflect.DeepEqual(b.SentTags, []string{"Extra"}) {
			t.Errorf("%s: the tags sent: %v", name, b.SentTags)
		}
	}
}

// An upload that holds exactly what the last write sent proves that it was
// loaded: from then on that is what the two have in common, and whatever the
// controller holds otherwise is a change made there.
func TestRecordSentTakesALoadedWrite(t *testing.T) {
	const extra = `<Tag Name="Extra" TagType="Base" DataType="BOOL" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"><Data Format="L5K"><![CDATA[0]]></Data><Data Format="Decorated"><DataValue DataType="BOOL" Radix="Decimal" Value="0"/></Data></Tag>`
	a := func(n string) string { return strings.Replace(ontoUp, "A := 1;", "A := "+n+";", 1) }
	withTag := func(s string) string { return strings.Replace(s, "<Tags/>", "<Tags>"+extra+"</Tags>", 1) }
	sum := func(doc string) string {
		s, err := diff.Fingerprints([]byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		return s["p/main"].Sum
	}
	plan := func(b *Base, upload, project string) *OntoPlan {
		t.Helper()
		p, err := PlanOnto(OntoInput{Upload: []byte(upload), Pieces: []diff.Piece{{XML: []byte(project)}}, Base: b})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	// first is a base after one write of "A := 2" and tag Extra, and its document.
	first := func() (*Base, string) {
		t.Helper()
		b := ontoBase(t, ontoUp, ontoUp)
		b.Had = &BaseNames{Routines: []string{"P/Main"}}
		p := plan(b, ontoUp, withTag(a("2")))
		doc, err := p.Document()
		if err != nil || !p.RecordSent(b) {
			t.Fatalf("the first write: %v", err)
		}
		return b, string(doc)
	}
	imported := sum(ontoUp)

	// Seen before it is loaded: nothing is proven.
	b, loaded := first()
	if p := plan(b, ontoUp, withTag(a("2"))); len(p.Replace) != 1 || !p.RecordSent(b) || b.Routines["P/Main"].Controller != imported || b.Routines["P/Main"].Sent == nil || len(b.SentTags) != 1 || len(b.Had.Tags) != 0 {
		t.Errorf("not loaded, and the base says it was: %+v", b)
	}

	// Seen loaded, with nothing to send.
	p := plan(b, loaded, withTag(a("2")))
	if !p.Empty() || len(p.Refusals) > 0 {
		t.Fatalf("want nothing to send: %+v", p)
	}
	if !p.RecordSent(b) {
		t.Error("the load is not told")
	}
	if e := b.Routines["P/Main"]; e != (BaseRoutine{Controller: sum(loaded), Project: sum(a("2"))}) || len(b.SentTags) != 0 || !reflect.DeepEqual(b.Had.Tags, []string{"Extra"}) {
		t.Errorf("the base after a load: %+v, tags sent %v, had %v", e, b.SentTags, b.Had.Tags)
	}
	if p.RecordSent(b) {
		t.Error("a second look at the same upload changed the base")
	}
	// Put back to the import's on the controller, the tag deleted.
	p = plan(b, ontoUp, withTag(a("2")))
	if !p.Empty() || len(p.Refusals) > 0 || len(p.NotSent) != 2 {
		t.Fatalf("want both named as the controller's change: %+v", p)
	}
	for _, it := range p.NotSent {
		if !strings.Contains(it.String(), "on the controller since the import") && !strings.Contains(it.String(), "gone from the controller since the import") {
			t.Errorf("%s", it)
		}
	}

	// Two writes, only the first loaded: the second is sent again.
	b, loaded = first()
	for n := range 2 {
		p := plan(b, loaded, withTag(a("3")))
		if len(p.Replace) != 1 || len(p.Refusals) > 0 {
			t.Fatalf("write %d onto the first: %+v", n+2, p)
		}
		p.RecordSent(b)
	}

	// Without the import's names the base keeps the note: it says nothing
	// of tags otherwise.
	b, loaded = first()
	b.Had = nil
	plan(b, loaded, withTag(a("2"))).RecordSent(b)
	if b.Had != nil || len(b.SentTags) != 1 {
		t.Errorf("had %v, sent %v", b.Had, b.SentTags)
	}

	// A verified online edit of one routine proves the rest the same way.
	b, loaded = first()
	b.Routines["P/Other"] = BaseRoutine{Controller: "c"}
	p = plan(b, loaded, withTag(a("2")))
	p.Settle(b, "P/Other", BaseRoutine{Controller: "d", Project: "e"})
	if e := b.Routines["P/Main"]; e.Controller != sum(loaded) || e.Sent != nil || b.Routines["P/Other"] != (BaseRoutine{Controller: "d", Project: "e"}) {
		t.Errorf("after an online edit beside it: %+v", b.Routines)
	}
}

// The comparison claims nothing about a routine with connectors, so nothing
// but its bytes can say that the result left it alone.
func TestOntoDocumentChecksWhatItCannotCompare(t *testing.T) {
	const conn = `<Routine Name="Conn" Type="FBD">
<FBDContent SheetSize="Letter - 8.5 x 11 in" SheetOrientation="Landscape">
<Sheet Number="1">
<IRef ID="0" X="80" Y="40" Operand="A" HideDesc="false"/>
<OCon ID="1" X="240" Y="40" Name="c1"/>
<ICon ID="2" X="80" Y="140" Name="c1"/>
<ORef ID="3" X="400" Y="140" Operand="B" HideDesc="false"/>
<Wire FromID="0" ToID="1"/>
<Wire FromID="2" ToID="3"/>
</Sheet>
</FBDContent>
</Routine>
`
	up := strings.Replace(ontoUp, "</Routines>", conn+"</Routines>", 1)
	ours := strings.Replace(up, "A := 1;", "A := 2;", 1)
	p, err := PlanOnto(OntoInput{Upload: []byte(up), Pieces: []diff.Piece{{XML: []byte(ours)}}, Base: ontoBase(t, up, up)})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Replace) != 1 || len(p.NotSent) != 1 || p.NotSent[0].Name != "routine P/Conn" {
		t.Fatalf("want P/Main sent and P/Conn named as not compared: %+v", p)
	}
	doc, err := p.Document()
	if err != nil || string(doc) != ours {
		t.Fatalf("the plan as made: %v\n%s", err, doc)
	}
	for name, c := range map[string][2]string{
		"another operand": {`Operand="B"`, `Operand="A"`},
		"a wire less":     {`<Wire FromID="2" ToID="3"/>` + "\n", ""},
		"emptied":         {conn[strings.Index(conn, "<IRef"):strings.Index(conn, "</Sheet>")], `<OCon ID="1" X="240" Y="40" Name="c1"/>` + "\n"},
		"gone":            {conn, ""},
	} {
		if strings.Count(ours, c[0]) != 1 {
			t.Fatalf("%s: the document holds %q %d times", name, c[0], strings.Count(ours, c[0]))
		}
		if err := p.check([]byte(strings.Replace(ours, c[0], c[1], 1))); err == nil || !strings.Contains(err.Error(), "routine p/conn is not sent, and is not as the controller has it") {
			t.Errorf("%s: passed as the controller's: %v", name, err)
		}
	}

	// Nor about source-protected code, and no plan changes a definition.
	const aoi = `<EncodedData EncodedType="AddOnInstructionDefinition" Name="Guard" Revision="1.0" EncryptionConfig="8">
0123456789
</EncodedData>
`
	box := func(s string) string {
		return strings.Replace(s, "<Tags/>", "<AddOnInstructionDefinitions>\n"+aoi+"</AddOnInstructionDefinitions>\n<Tags/>", 1)
	}
	p, err = PlanOnto(OntoInput{Upload: []byte(box(up)), Pieces: []diff.Piece{{XML: []byte(box(ours))}}, Base: ontoBase(t, up, up)})
	if err != nil {
		t.Fatal(err)
	}
	if doc, err := p.Document(); err != nil || string(doc) != box(ours) {
		t.Fatalf("beside protected code: %v\n%s", err, doc)
	}
	if err := p.check([]byte(strings.Replace(box(ours), "0123456789", "0123456780", 1))); err == nil || !strings.Contains(err.Error(), "AddOnInstructionDefinitions is not as the controller has it") {
		t.Errorf("another protected Add-On Instruction passed as the controller's: %v", err)
	}
}

// A routine that cannot be compared stays, with the reason of the side it is
// on; also one both sides read, when nothing says what runs first in it.
func TestPlanOntoSaysWhyItCannotCompare(t *testing.T) {
	fbd := func(second, more string) string {
		s := strings.Replace(ontoUp, `Type="ST"`, `Type="FBD"`, 1)
		a, b := strings.Index(s, "<STContent>"), strings.Index(s, "</STContent>\n")
		return s[:a] + `<FBDContent SheetSize="Letter - 8.5 x 11 in" SheetOrientation="Landscape">
<Sheet Number="1">
<ORef ID="0" X="400" Y="40" Operand="Level" HideDesc="false"/>
<ORef ID="1" X="400" Y="140" Operand="Level" HideDesc="false"/>
<Block Type="ADD" ID="2" X="80" Y="40" Operand="ADD_01" VisiblePins="SourceA SourceB Dest" HideDesc="false"/>
<Block Type="ADD" ID="3" X="80" Y="` + second + `" Operand="ADD_02" VisiblePins="SourceA SourceB Dest" HideDesc="false"/>
<Wire FromID="2" FromParam="Dest" ToID="0"/>
<Wire FromID="3" FromParam="Dest" ToID="1"/>
</Sheet>` + more + `
</FBDContent>
` + s[b+len("</STContent>\n"):]
	}
	plain, odd := fbd("140", ""), fbd("140", "\n<Extra/>")
	for _, c := range []struct{ name, upload, project, why string }{
		{"the project's", plain, odd, "holds a Extra element"},
		{"the controller's", odd, plain, "holds a Extra element"},
		{"neither's order", plain, fbd("10", ""), "the comparison claims nothing about it"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p, err := PlanOnto(OntoInput{Upload: []byte(c.upload), Pieces: []diff.Piece{{XML: []byte(c.project)}}, Base: ontoBase(t, plain, plain)})
			if err != nil {
				t.Fatal(err)
			}
			if !p.Empty() || len(p.Refusals) > 0 || len(p.NotSent) != 1 {
				t.Fatalf("want it named as not sent and nothing else: %+v", p)
			}
			it := p.NotSent[0]
			if it.Name != "routine P/Main" || !strings.HasPrefix(it.Details[0], "cannot be compared, so a change in the project is not sent either: ") || !strings.Contains(it.Details[0], c.why) {
				t.Errorf("%s, want %q first", it, c.why)
			}
		})
	}
}

// ontoSub is ontoUp with a second routine and tags of both scopes.
func ontoSub(main string) string {
	s := strings.Replace(ontoUp, "A := 1;", main, 1)
	s = strings.Replace(s, "</Routine>\n</Routines>", `</Routine>
<Routine Name="Sub" Type="ST">
<STContent>
<Line Number="0">
<![CDATA[B := 1;]]>
</Line>
</STContent>
</Routine>
</Routines>`, 1)
	return s
}

// A routine is not sent with a call of one the controller deleted: the
// result would not load.
func TestPlanOntoRefusesACallOfAGoneRoutine(t *testing.T) {
	was := ontoSub("JSR(Sub);")
	base := NewBase()
	sums, err := diff.Fingerprints([]byte(was))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range sums {
		base.Routines[s.Name] = BaseRoutine{Controller: s.Sum, Project: s.Sum}
	}
	base.Had = &BaseNames{Routines: []string{"P/Main", "P/Sub"}}
	// The controller has neither the routine nor the call.
	up := strings.Replace(ontoUp, "A := 1;", "JSR(Sub);", 1)
	for main, refused := range map[string]bool{"JSR(Sub); A := 2;": true, "A := 2; (* Sub is gone *)": false, "A := 2;": false} {
		p, err := PlanOnto(OntoInput{Upload: []byte(up), Pieces: []diff.Piece{{XML: []byte(ontoSub(main))}}, Base: base})
		if err != nil {
			t.Fatal(err)
		}
		got := strings.Contains(strings.Join(p.Refusals, "\n"), "routine P/Main names routine P/Sub, which the controller does not have")
		// A comment does not call it.
		if got != refused || !refused && len(p.Refusals) > 0 {
			t.Errorf("%s: refusals %q, want the call refused: %v", main, p.Refusals, refused)
		}
	}
	// One the import did not carry whole is not in the comparison at all.
	p, err := PlanOnto(OntoInput{Upload: []byte(up), Pieces: []diff.Piece{{XML: []byte(strings.Replace(ontoUp, "A := 1;", "JSR(Sub); A := 2;", 1))}}, Base: base,
		Incomplete: map[string]Incomplete{"P/Sub": {Why: "a rung is missing"}}})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(p.Refusals, "\n"); !strings.Contains(got, "routine P/Main names routine P/Sub, which the controller does not have") {
		t.Errorf("a call of an incomplete routine the controller lacks: refusals %q", got)
	}
	// A plan for the one routine: the other is new in the project, and no
	// online edit adds it.
	base = NewBase()
	base.Routines["P/Main"] = BaseRoutine{Controller: sums["p/main"].Sum, Project: sums["p/main"].Sum}
	base.Had = &BaseNames{Routines: []string{"P/Main"}}
	p, err = PlanOnto(OntoInput{Upload: []byte(up), Pieces: []diff.Piece{{XML: []byte(ontoSub("JSR(Sub); A := 2;"))}}, Base: base, Only: "P/Main"})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(p.Refusals, "\n"); !strings.Contains(got, "routine P/Main names routine P/Sub") || len(p.Add) > 0 {
		t.Errorf("for P/Main alone: add %v, refusals %q", p.Add, got)
	}
	if len(p.NotSent) != 1 || p.NotSent[0].String() != "routine P/Sub: new in the project, and not on the controller; in the project, not in the upload" {
		t.Errorf("the new routine is not listed: %v", p.NotSent)
	}
}

// What a routine names: its operands (an FBD JSR's, SBR's and RET's
// parameters too), not its comments, a member, a number's digits or another
// program's tag.
func TestNamesOfARoutine(t *testing.T) {
	got := names([]byte(`<Routine Name="R" Type="RLL"><Description>Desc</Description><Rung><Comment>Note</Comment><Text><![CDATA[XIC(Run.Done)EQU(Arr[Idx].X,16#beef)OTE(\Other.Lamp)MOV(Local:1:I.Data,Dst);]]></Text></Rung>` +
		`<IRef Operand="Ref"/><X Argument="Arg"/><JSR Routine="Sub" In="InA" Ret="RetA"/><SBR Ret="RetB"/><RET In="InB"/><TextBox><Text>Box</Text></TextBox></Routine>`))
	for _, n := range []string{"run", "arr", "idx", "dst", "ref", "arg", "sub", "ina", "reta", "retb", "inb"} {
		if !got[n] {
			t.Errorf("%s is not among %v", n, got)
		}
	}
	for _, n := range []string{"done", "x", "beef", "lamp", "other", "data", "local", "desc", "note", "box", "r"} {
		if got[n] {
			t.Errorf("%s is taken for a tag", n)
		}
	}
}

const ontoTag = `<Tag Name="%" TagType="Base" DataType="DINT" Radix="Decimal" Constant="false" ExternalAccess="Read/Write">
<Data Format="L5K">
<![CDATA[1]]>
</Data>
<Data Format="Decorated">
<DataValue DataType="DINT" Radix="Decimal" Value="1"/>
</Data>
</Tag>`

// A deleted tag counts where it is seen: a controller tag from every program
// that has none of that name, a program's from its own, and an alias needs
// its tag too.
func TestPlanOntoGoneTags(t *testing.T) {
	tag := func(n string) string { return strings.Replace(ontoTag, "%", n, 1) }
	doc := func(ctrlTags, progTags, main string) string {
		s := strings.Replace(ontoUp, "A := 1;", main, 1)
		s = strings.Replace(s, "<Tags/>\n<Programs>", "<Tags>\n"+ctrlTags+"\n</Tags>\n<Programs>", 1)
		return strings.Replace(s, "<Tags/>\n<Routines>", "<Tags>\n"+progTags+"\n</Tags>\n<Routines>", 1)
	}
	alias := `<Tag Name="Al" TagType="Alias" Radix="Decimal" AliasFor="G.1" ExternalAccess="Read/Write"/>`
	for _, c := range []struct {
		name, upload, project string
		had                   []string
		says                  string // "" for no refusal
	}{
		{"a controller tag", doc("", "", "A := 1;"), doc(tag("G"), "", "A := G;"), []string{"G"}, "routine P/Main uses tag G, which is gone"},
		{"a program tag", doc("", "", "A := 1;"), doc("", tag("G"), "A := G;"), []string{"P.G"}, "routine P/Main uses tag P.G, which is gone"},
		{"one the program has itself", doc("", tag("G"), "A := 1;"), doc(tag("G"), tag("G"), "A := G;"), []string{"G", "P.G"}, ""},
		{"not used", doc("", "", "A := 1;"), doc(tag("G"), "", "A := 2;"), []string{"G"}, ""},
		{"an alias", doc("", "", "A := 1;"), doc(tag("G")+"\n"+alias, "", "A := 1;"), []string{"G"}, "tag Al (an alias) uses tag G, which is gone"},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := ontoBase(t, ontoUp, ontoUp)
			b.Had = &BaseNames{Routines: []string{"P/Main"}, Tags: c.had}
			p, err := PlanOnto(OntoInput{Upload: []byte(c.upload), Pieces: []diff.Piece{{XML: []byte(c.project)}}, Base: b})
			if err != nil {
				t.Fatal(err)
			}
			all := strings.Join(p.Refusals, "\n")
			if c.says == "" && all != "" || !strings.Contains(all, c.says) {
				t.Errorf("refusals %q, want %q", all, c.says)
			}
			named := false
			for _, it := range p.NotSent {
				named = named || it.Name == "tag "+c.had[0]
			}
			if !named {
				t.Errorf("the deleted tag is not named: %v", p.NotSent)
			}
		})
	}
}

// A program's deleted tag is no other program's: that one's routine, with a
// controller tag of the same name, goes.
func TestPlanOntoGoneTagOfAnotherProgram(t *testing.T) {
	tag := strings.Replace(ontoTag, "%", "G", 1)
	doc := func(progTags, other string) string {
		s := strings.Replace(ontoUp, "<Tags/>\n<Programs>", "<Tags>\n"+tag+"\n</Tags>\n<Programs>", 1)
		a, b := strings.Index(s, "<Program Name"), strings.Index(s, "</Programs>")
		q := strings.Replace(strings.Replace(s[a:b], `Name="P"`, `Name="Q"`, 1), "A := 1;", other, 1)
		pg := strings.Replace(s[a:b], "<Tags/>", "<Tags>"+progTags+"</Tags>", 1)
		return s[:a] + pg + q + s[b:]
	}
	was := doc(tag, "A := 1;")
	sums, err := diff.Fingerprints([]byte(was))
	if err != nil {
		t.Fatal(err)
	}
	b := NewBase()
	for _, s := range sums {
		b.Routines[s.Name] = BaseRoutine{Controller: s.Sum, Project: s.Sum}
	}
	b.Had = &BaseNames{Routines: []string{"P/Main", "Q/Main"}, Tags: []string{"G", "P.G"}}
	p, err := PlanOnto(OntoInput{Upload: []byte(doc("", "A := 1;")), Pieces: []diff.Piece{{XML: []byte(doc(tag, "A := G;"))}}, Base: b})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Refusals) > 0 || len(p.Replace) != 1 || p.Replace[0].Name != "Q/Main" || len(p.NotSent) != 1 || p.NotSent[0].Name != "tag P.G" {
		t.Errorf("want Q/Main sent and tag P.G named: %+v", p)
	}
}

// The base reads back as it was written, every part of it, and a name two
// entries spell says nothing.
func TestBaseRoundTrip(t *testing.T) {
	b := NewBase()
	b.Routines["P/Main"] = BaseRoutine{Controller: "c1", Project: "p1", Sent: &SentRoutine{"c2", "p2"}}
	b.Routines["P/New"] = BaseRoutine{Sent: &SentRoutine{"c3", "p3"}}
	b.Settings["P.T1.PRE"] = "5000"
	for _, add := range []func(){
		func() {},
		func() { b.Differing = map[string]BaseItem{"task Main": {"c", "p"}} },
		func() { b.SentTags = []string{"G"} },
		func() { b.Differing, b.SentTags = nil, nil },
		func() { b.SentTags = []string{"G", "P.Spare"} },
		func() { b.SentSettings["P.T1.PRE"] = "7000" },
		func() { b.SentTags = nil },
		func() { b.Differing = map[string]BaseItem{"task Main": {"c", "p"}, "tag P.T1": {"c4", "p4"}} },
		func() { b.Had = &BaseNames{Routines: []string{"P/Main"}, Tags: []string{}} },
		func() { b.SentTags = []string{"G"} },
		func() { b.Differing = map[string]BaseItem{} },
	} {
		add()
		dir := t.TempDir()
		if err := b.Write(dir); err != nil {
			t.Fatal(err)
		}
		got, err := ReadBase(dir)
		if err != nil || !reflect.DeepEqual(got, b) {
			t.Errorf("read back (%v):\n%+v\nwant\n%+v", err, got, b)
		}
	}
	// Put in place whole: another name of the old file still reads as it did.
	dir := t.TempDir()
	path, old := filepath.Join(dir, BaseName), filepath.Join(dir, "old")
	if err := NewBase().Write(dir); err != nil {
		t.Fatal(err)
	}
	was, _ := os.ReadFile(path)
	if err := os.Link(path, old); err == nil {
		if err := b.Write(dir); err != nil {
			t.Fatal(err)
		}
		left, _ := os.ReadDir(dir)
		if raw, _ := os.ReadFile(old); string(raw) != string(was) || len(left) != 2 {
			t.Errorf("the base was written in place, or something is left beside it (%v):\n%s", left, raw)
		}
	}
	if e, ok := b.since("p/main", "c2"); !ok || e != (SentRoutine{"c2", "p2"}) {
		t.Errorf("the controller holds what was sent: %v %v", e, ok)
	}
	if e, ok := b.since("p/main", "c9"); !ok || e != (SentRoutine{"c1", "p1"}) {
		t.Errorf("the controller holds neither: %v %v", e, ok)
	}
	if _, ok := b.since("P/New", "c9"); ok {
		t.Error("a routine only a write sent has no import to be judged by")
	}
	b.Routines["p/MAIN"] = BaseRoutine{Controller: "other"}
	if e, ok := b.since("P/Main", ""); !ok || e.Controller != "c1" {
		t.Errorf("the entry spelled so: %v %v", e, ok)
	}
	if _, ok := b.since("p/main", ""); ok {
		t.Error("two entries for one name, and one of them was taken")
	}
}

// The note of an edit that did not go comes out as it went in: an entry it
// made is gone, an older note is back, and what another command has written
// since stays.
func TestNoteSentTakesItsNoteBack(t *testing.T) {
	const name = "P/Main"
	ours := strings.Replace(ontoUp, "A := 1;", "A := 2;", 1)
	older := &SentRoutine{Controller: "c", Project: "p"}
	for what, start := range map[string]func(*Base){
		"no entry":      func(b *Base) { delete(b.Routines, name) },
		"no note":       func(*Base) {},
		"an older note": func(b *Base) { e := b.Routines[name]; e.Sent = older; b.Routines[name] = e },
	} {
		for _, another := range []bool{false, true} {
			b := ontoBase(t, ontoUp, ontoUp)
			start(b)
			in := ontoIn(ours, b)
			in.Overwrite = []string{name}
			p, err := PlanOnto(in)
			if err != nil || len(p.Replace) != 1 {
				t.Fatalf("%s: %+v, %v", what, p, err)
			}
			was, known := b.Routines[name]
			undo := p.NoteSent(b)
			if e := b.Routines[name]; e.Sent == nil || *e.Sent == *older {
				t.Fatalf("%s: no note: %+v", what, e)
			}
			if another {
				was, known = BaseRoutine{Controller: "x", Project: "y", Sent: &SentRoutine{Controller: "z", Project: "y"}}, true
				b.Routines[name] = was
			}
			undo(b)
			if e, ok := b.Routines[name]; ok != known || !reflect.DeepEqual(e, was) {
				t.Errorf("%s, changed by another command %v: %+v (%v), want %+v (%v)", what, another, e, ok, was, known)
			}
		}
	}
}

// An older note the controller holds is settled by the next edit, gone or not.
func TestNoteSentSettlesWhatWasLoaded(t *testing.T) {
	const name = "P/Main"
	b := ontoBase(t, ontoUp, ontoUp)
	held := b.Routines[name].Controller
	b.Routines[name] = BaseRoutine{Controller: "before", Project: "before", Sent: &SentRoutine{Controller: held, Project: held}}
	p, err := PlanOnto(ontoIn(strings.Replace(ontoUp, "A := 1;", "A := 2;", 1), b))
	if err != nil || len(p.Replace) != 1 {
		t.Fatalf("%+v, %v", p, err)
	}
	p.NoteSent(b)(b)
	if e := b.Routines[name]; !reflect.DeepEqual(e, BaseRoutine{Controller: held, Project: held}) {
		t.Errorf("after an edit that did not go: %+v", e)
	}
}

// An online plan leaves the one note it would not act on by itself: the
// project is back at the version from before it. A write --onto takes every
// note in that the controller holds.
func TestTakeLoadedLeavesANoteTheProjectWentBackOn(t *testing.T) {
	const name = "P/Main"
	held := ontoBase(t, ontoUp, ontoUp).Routines[name].Controller
	older := strings.Replace(ontoUp, "A := 1;", "A := 2;", 1)
	was := ontoBase(t, older, older).Routines[name].Controller
	for what, c := range map[string]struct {
		online  bool
		project string // what the base had of the project before the note
		sent    string
		took    bool
	}{
		"back, online":                   {true, was, held, false},
		"back, write --onto":             {false, was, held, true},
		"a third version, online":        {true, "third", held, true},
		"nothing known before, online":   {true, "", held, true},
		"the note says the same, online": {true, was, was, true},
	} {
		b := NewBase()
		b.Routines[name] = BaseRoutine{Controller: "before", Project: c.project, Sent: &SentRoutine{Controller: held, Project: c.sent}}
		in := ontoIn(older, b)
		in.Online = c.online
		p, err := PlanOnto(in)
		if err != nil {
			t.Fatal(err)
		}
		if took := p.TakeLoaded(b); took != c.took || (b.Routines[name].Sent == nil) != c.took {
			t.Errorf("%s: took %v, %+v", what, took, b.Routines[name])
		}
	}
}

// Two references to one tag are two drawings: each takes its own.
func TestKeepDrawingOfTwoReferencesToOneTag(t *testing.T) {
	refs := func(a, b, c string) string {
		return `<FBDContent><Sheet Number="1"><IRef ID="0" Operand="Run" HideDesc="` + a + `"/><IRef ID="1" Operand="Run" HideDesc="` + b + `"/><IRef ID="2" Operand="Stop" HideDesc="` + c + `"/></Sheet></FBDContent>`
	}
	if got, want := string(keepDrawing([]byte(refs("true", "false", "true")), []byte(refs("false", "false", "false")))), refs("true", "false", "true"); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}
