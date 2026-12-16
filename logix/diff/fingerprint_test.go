package diff

import (
	"strings"
	"testing"
)

const fpDoc = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<RSLogix5000Content SchemaRevision="1.0" SoftwareRevision="38.01" TargetName="C" TargetType="Controller" ContainsContext="false" ExportDate="Mon Dec 01 10:00:00 2026">
<Controller Use="Target" Name="C" ProcessorType="1756-L85E" MajorRev="38" MinorRev="11">
<DataTypes/><Modules/><AddOnInstructionDefinitions/>
<Tags>
<Tag Name="Tune" TagType="Base" DataType="DINT" Radix="Decimal" Constant="false" ExternalAccess="Read/Write">
<Data Format="L5K">
<![CDATA[5]]>
</Data>
<Data Format="Decorated">
<DataValue DataType="DINT" Radix="Decimal" Value="5"/>
</Data>
</Tag>
</Tags>
<Programs>
<Program Name="P" TestEdits="false" MainRoutineName="Main" Disabled="false" UseAsFolder="false">
<Tags/>
<Routines>
<Routine Name="Main" Type="RLL">
<Description>
<![CDATA[starts the line]]>
</Description>
<RLLContent>
<Rung Number="0" Type="N">
<Comment>
<![CDATA[first rung]]>
</Comment>
<Text>
<![CDATA[XIC(Run)[XIC(A),XIC(B)]CPT(Tune,A1+16#0f)OTE(Lamp);]]>
</Text>
</Rung>
<Rung Number="1" Type="N">
<Text>
<![CDATA[JSR(Calc,0);]]>
</Text>
</Rung>
</RLLContent>
</Routine>
<Routine Name="Calc" Type="ST">
<STContent>
<Line Number="0">
<![CDATA[IF Tune > 1000 THEN // too high]]>
</Line>
<Line Number="1">
<![CDATA[  Tune := 0;]]>
</Line>
<Line Number="2">
<![CDATA[END_IF;]]>
</Line>
</STContent>
</Routine>
<Routine Name="Draw" Type="FBD">
<FBDContent SheetSize="Letter - 8.5 x 11 in" SheetOrientation="Landscape">
<Sheet Number="1">
<IRef ID="0" X="100" Y="100" Operand="Tune" HideDesc="false"/>
<ORef ID="1" X="300" Y="100" Operand="Level" HideDesc="false"/>
<Wire FromID="0" ToID="1"/>
<TextBox ID="2" X="80" Y="300" Width="0">
<Text>
<![CDATA[a note]]>
</Text>
</TextBox>
</Sheet>
</FBDContent>
</Routine>
<Routine Name="Calls" Type="FBD">
<FBDContent SheetSize="Letter - 8.5 x 11 in" SheetOrientation="Landscape">
<Sheet Number="1">
<JSR ID="0" X="80" Y="40" Routine="Calc"/>
<JSR ID="1" X="300" Y="40" Routine="Draw"/>
</Sheet>
</FBDContent>
</Routine>
</Routines>
</Program>
</Programs>
<Tasks/>
</Controller>
</RSLogix5000Content>
`

func fpOf(t *testing.T, doc string) map[string]RoutineSum {
	t.Helper()
	m, err := Fingerprints([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

type fpEdit struct{ name, routine, from, to string }

func (e fpEdit) apply(t *testing.T) string {
	t.Helper()
	if !strings.Contains(fpDoc, e.from) {
		t.Fatalf("the document lacks %q", e.from)
	}
	return strings.Replace(fpDoc, e.from, e.to, 1)
}

// What a re-export, another Studio version or another hand in the XML may
// respell leaves every fingerprint as it was, and the comparison never
// reads CHANGED for equal fingerprints.
func TestFingerprintIgnoresRespelling(t *testing.T) {
	want := fpOf(t, fpDoc)
	if len(want) != 4 {
		t.Fatalf("%d routines, want 4: %v", len(want), want)
	}
	for k, s := range want {
		if s.Sum == "" || s.Why != "" {
			t.Errorf("%s has no fingerprint: %s", k, s.Why)
		}
	}
	docs := map[string]string{"CRLF": strings.ReplaceAll(fpDoc, "\n", "\r\n"), "a BOM": "\xef\xbb\xbf" + fpDoc}
	for _, e := range []fpEdit{
		{name: "another export date", from: "Mon Dec 01 10:00:00 2026", to: "Tue Dec 02 11:00:00 2026"},
		{name: "another Studio", from: `SoftwareRevision="38.01"`, to: `SoftwareRevision="39.00"`},
		{name: "spaces in a rung", from: "XIC(Run)[XIC(A),XIC(B)]", to: "XIC( Run ) [ XIC(A) , XIC(B) ]"},
		{name: "a name's case in a rung", from: "OTE(Lamp)", to: "ote(LAMP)"},
		{name: "spaces in an expression", from: "A1+16#0f", to: "A1 + 16#0F"},
		{name: "a routine's name in another case", from: `<Routine Name="Calc"`, to: `<Routine Name="CALC"`},
		{name: "the attributes' order", from: `<Routine Name="Calc" Type="ST">`, to: `<Routine Type="ST" Name="Calc">`},
		{name: "a partial export's Use", from: `<Routine Name="Calc" Type="ST">`, to: `<Routine Use="Target" Name="Calc" Type="ST">`},
		{name: "indentation in ST", from: "  Tune := 0;", to: "\tTune   :=  0 ;"},
		{name: "a keyword's case in ST", from: "END_IF;", to: "end_if;"},
		{name: "an FBD element moved", from: `ID="0" X="100" Y="100"`, to: `ID="0" X="140" Y="220"`},
		{name: "a tag's value", from: `Value="5"`, to: `Value="77"`},
	} {
		docs[e.name] = e.apply(t)
	}
	renumbered := strings.NewReplacer(`<IRef ID="0"`, `<IRef ID="7"`, `FromID="0"`, `FromID="7"`).Replace(fpDoc)
	docs["FBD renumbered"] = renumbered
	for name, doc := range docs {
		got := fpOf(t, doc)
		for k := range want {
			if got[k].Sum != want[k].Sum {
				t.Errorf("%s: the fingerprint of %s changed", name, k)
			}
		}
		rep, err := CompareXML([]byte(fpDoc), []byte(doc), Options{IgnoreValues: true})
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range rep.Items {
			if it.Kind == "routine" && it.Verdict >= Changed {
				t.Errorf("%s: equal fingerprints, and the comparison says %s %s: %v", name, it.Name, it.Verdict, it.Details)
			}
		}
	}
}

// A touch of any kind changes the routine's fingerprint and no other's:
// the code, and also what the comparison calls EQUIVALENT-TEXT.
func TestFingerprintSeesEveryEdit(t *testing.T) {
	want := fpOf(t, fpDoc)
	for _, e := range []fpEdit{
		{"a contact", "p/main", "XIC(Run)", "XIO(Run)"},
		{"an operand", "p/main", "OTE(Lamp)", "OTE(Lamp2)"},
		{"the branch", "p/main", "[XIC(A),XIC(B)]", "XIC(A)XIC(B)"},
		{"where the branch starts", "p/main", "XIC(Run)[XIC(A),XIC(B)]", "[XIC(Run)XIC(A),XIC(B)]"},
		{"a leg joined to another", "p/main", "[XIC(A),XIC(B)]", "[XIC(A)XIC(B)]"},
		{"an FBD reference on its own", "p/draw", `<TextBox ID="2"`, `<IRef ID="9" X="20" Y="20" Operand="Level" HideDesc="false"/><TextBox ID="2"`},
		{"the legs' order", "p/main", "[XIC(A),XIC(B)]", "[XIC(B),XIC(A)]"},
		{"a constant", "p/main", "16#0f", "16#0e"},
		{"a constant's radix", "p/main", "16#0f", "15"},
		{"a rung comment", "p/main", "first rung", "first rung, do not touch"},
		{"a rung comment's place", "p/main", "<Comment>\n<![CDATA[first rung]]>\n</Comment>\n<Text>\n<![CDATA[XIC(Run)[XIC(A),XIC(B)]CPT(Tune,A1+16#0f)OTE(Lamp);]]>\n</Text>\n</Rung>\n<Rung Number=\"1\" Type=\"N\">\n",
			"<Text>\n<![CDATA[XIC(Run)[XIC(A),XIC(B)]CPT(Tune,A1+16#0f)OTE(Lamp);]]>\n</Text>\n</Rung>\n<Rung Number=\"1\" Type=\"N\">\n<Comment>\n<![CDATA[first rung]]>\n</Comment>\n"},
		{"the routine's description", "p/main", "starts the line", "stops the line"},
		{"a rung gone", "p/main", "<Rung Number=\"1\" Type=\"N\">\n<Text>\n<![CDATA[JSR(Calc,0);]]>\n</Text>\n</Rung>\n", ""},
		{"an attribute nobody knows", "p/main", `<Routine Name="Main" Type="RLL">`, `<Routine Name="Main" Type="RLL" Brand="New">`},
		{"an ST number", "p/calc", "1000", "1001"},
		{"an ST operator", "p/calc", "&gt;", ""},
		{"an ST comment", "p/calc", "too high", "too low"},
		{"an ST name", "p/calc", "Tune := 0", "Tune2 := 0"},
		{"an FBD operand", "p/draw", `Operand="Level"`, `Operand="Level2"`},
		{"an FBD wire", "p/draw", `<Wire FromID="0" ToID="1"/>`, ""},
		{"an FBD note", "p/draw", "a note", "another note"},
		{"the calls' order", "p/calls", `X="80" Y="40" Routine="Calc"`, `X="480" Y="40" Routine="Calc"`},
		{"a call", "p/calls", `<JSR ID="1" X="300" Y="40" Routine="Draw"/>`, ""},
	} {
		if e.name == "an ST operator" {
			e.from, e.to = "Tune > 1000", "Tune < 1000"
		}
		got := fpOf(t, e.apply(t))
		for k := range want {
			if changed := got[k].Sum != want[k].Sum; changed != (k == e.routine) {
				t.Errorf("%s: %s changed=%v", e.name, k, changed)
			}
			if got[k].Sum == "" {
				t.Errorf("%s: %s lost its fingerprint: %s", e.name, k, got[k].Why)
			}
		}
	}
}

// The order of calls beside other elements, where no drawing is kept.
func TestFingerprintSeesTheCallOrderBesideARef(t *testing.T) {
	ref := strings.Replace(fpDoc, `<JSR ID="0"`, `<IRef ID="8" X="20" Y="300" Operand="Tune" HideDesc="false"/><JSR ID="0"`, 1)
	swapped := strings.Replace(ref, `X="80" Y="40" Routine="Calc"`, `X="480" Y="40" Routine="Calc"`, 1)
	nudged := strings.Replace(ref, `X="80" Y="40" Routine="Calc"`, `X="90" Y="40" Routine="Calc"`, 1)
	a, b, c := fpOf(t, ref)["p/calls"], fpOf(t, swapped)["p/calls"], fpOf(t, nudged)["p/calls"]
	if a.Sum == "" || a.Sum == b.Sum || a.Sum != c.Sum {
		t.Errorf("want the order to count and the place not: %v, swapped %v, nudged %v", a, b, c)
	}
}

// Two blocks no wire orders, naming one tag: which runs first is the
// drawing's to say, so moving one is a change.
func TestFingerprintCountsTheDrawingWhereOrderIsNotProvable(t *testing.T) {
	two := strings.Replace(fpDoc, `<JSR ID="0" X="80" Y="40" Routine="Calc"/>
<JSR ID="1" X="300" Y="40" Routine="Draw"/>`, `<ORef ID="0" X="400" Y="40" Operand="Level" HideDesc="false"/>
<ORef ID="1" X="400" Y="140" Operand="Level" HideDesc="false"/>
<Block Type="ADD" ID="2" X="80" Y="40" Operand="ADD_01" VisiblePins="SourceA SourceB Dest" HideDesc="false"/>
<Block Type="ADD" ID="3" X="80" Y="140" Operand="ADD_02" VisiblePins="SourceA SourceB Dest" HideDesc="false"/>
<Wire FromID="2" FromParam="Dest" ToID="0"/>
<Wire FromID="3" FromParam="Dest" ToID="1"/>`, 1)
	if two == fpDoc {
		t.Fatal("not replaced")
	}
	moved := strings.Replace(two, `ID="3" X="80" Y="140"`, `ID="3" X="80" Y="10"`, 1)
	a, b := fpOf(t, two)["p/calls"], fpOf(t, moved)["p/calls"]
	if a.Sum == "" || a.Sum == b.Sum {
		t.Errorf("moving one of two unordered writers should change the fingerprint: %v %v", a, b)
	}
}

// Nothing is claimed about a routine the comparison cannot read.
func TestFingerprintRefusesWhatItCannotRead(t *testing.T) {
	for _, c := range []struct{ e, why string }{
		{"XIC(Run)\x00[XIC(Run)", "not understood"},
		{"<Rung Number=\"1\" Type=\"N\">\x00<Rung Number=\"1\" Type=\"I\">", "online-edit"},
		{"<RLLContent>\x00<RLLContent OnlineEditType=\"Pending\">", "online-edit"},
		{`<Routine Name="Main" Type="RLL">` + "\x00" + `<Routine Name="Main" Type="SFC">`, "does not match its body"},
	} {
		from, to, _ := strings.Cut(c.e, "\x00")
		got := fpOf(t, fpEdit{from: from, to: to}.apply(t))["p/main"]
		if got.Sum != "" || !strings.Contains(got.Why, c.why) {
			t.Errorf("%s: want no fingerprint and %q, got %+v", to, c.why, got)
		}
	}
	doc := strings.Replace(fpDoc, "</Routines>\n</Program>", `<EncodedData EncodedType="Routine" Name="Secret" Type="RLL" EncryptionConfig="1">x</EncodedData>`+"\n</Routines>\n</Program>", 1)
	aoi := strings.Replace(fpDoc, "<AddOnInstructionDefinitions/>", "<AddOnInstructionDefinitions>\n<AddOnInstructionDefinition Name=\"A\" Revision=\"1.0\">\n<Routines>\n<Routine Name=\"Logic\" Type=\"RLL\">\n<RLLContent OnlineEditType=\"Pending\">\n</RLLContent>\n</Routine>\n</Routines>\n</AddOnInstructionDefinition>\n</AddOnInstructionDefinitions>", 1)
	if got := fpOf(t, aoi); len(got) != 4 {
		t.Errorf("an Add-On Instruction's routine is among the programs': %v", got)
	}
	if got := fpOf(t, strings.Replace(fpDoc, `<Routine Name="Calc"`, `<Routine Name="MAIN"`, 1))["p/main"]; got.Sum != "" || !strings.Contains(got.Why, "two routines") {
		t.Errorf("two routines of one name: %+v", got)
	}
	if got := fpOf(t, doc)["p/secret"]; got.Sum != "" || !strings.Contains(got.Why, "source-protected") {
		t.Errorf("source-protected: %+v", got)
	}
}

// IgnoreValues takes out tag values and nothing else.
func TestIgnoreValues(t *testing.T) {
	live := strings.NewReplacer("<![CDATA[5]]>", "<![CDATA[9]]>", `Value="5"`, `Value="9"`).Replace(fpDoc)
	tag := func(doc string, ignore bool) Item {
		rep, err := CompareXML([]byte(fpDoc), []byte(doc), Options{IgnoreValues: ignore})
		if err != nil {
			t.Fatal(err)
		}
		return verdictOf(t, rep, "tag", "Tune")
	}
	want(t, tag(live, false), Changed)
	want(t, tag(live, true), Same)
	want(t, tag(strings.Replace(live, `Radix="Decimal" Constant`, `Radix="Hex" Constant`, 1), true), Changed)
	msg := func(elem string) string {
		return strings.Replace(fpDoc, "<Tags>\n", "<Tags>\n<Tag Name=\"M\" TagType=\"Base\" DataType=\"MESSAGE\" ExternalAccess=\"Read/Write\">\n<Data Format=\"Message\">\n<MessageParameters MessageType=\"CIP Data Table Read\" RemoteElement=\""+elem+"\"/>\n</Data>\n</Tag>\n", 1)
	}
	rep, err := CompareXML([]byte(msg("A")), []byte(msg("B")), Options{IgnoreValues: true})
	if err != nil {
		t.Fatal(err)
	}
	want(t, verdictOf(t, rep, "tag", "M"), Changed)
	if rep, err = CompareRenders([]byte(fpDoc), []Piece{{XML: []byte(live)}}, Options{IgnoreValues: true}); err != nil {
		t.Fatal(err)
	}
	want(t, verdictOf(t, rep, "tag", "Tune"), Same)
}

// Each item says which side holds it.
func TestItemSides(t *testing.T) {
	up := strings.Replace(fpDoc, "</Routines>\n</Program>", `<EncodedData EncodedType="Routine" Name="Secret" Type="RLL" EncryptionConfig="1">x</EncodedData>`+"\n</Routines>\n</Program>", 1)
	up = strings.Replace(up, "<![CDATA[JSR(Calc,0);]]>", "<![CDATA[NOP();]]>", 1)
	pr := strings.Replace(strings.Replace(fpDoc, `<Routine Name="Calc"`, `<Routine Name="Calc2"`, 1), `Name="Tune" TagType`, `Name="Tune2" TagType`, 1)
	rep, err := CompareXML([]byte(up), []byte(pr), Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		kind, name  string
		up, project bool
	}{
		{"routine", "P/Main", true, true}, {"routine", "P/Calc", true, false}, {"routine", "P/Calc2", false, true},
		{"routine", "P/Secret", true, false}, {"tag", "Tune", true, false}, {"tag", "Tune2", false, true},
	} {
		if it := verdictOf(t, rep, c.kind, c.name); it.InUpload != c.up || it.InProject != c.project {
			t.Errorf("%s %s: in the upload %v, in the project %v, want %v, %v", c.kind, c.name, it.InUpload, it.InProject, c.up, c.project)
		}
	}
}
