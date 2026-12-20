package writer

import (
	"strings"
	"testing"
)

// A tag of the project that is a Logix program's own (Options.ProgramTags)
// is written as that program's tag, under its own name, in the rungs and
// in the ST text; it is not a controller tag.
func TestProgramTagsGoBackToTheProgram(t *testing.T) {
	opts := func() Options {
		return Options{Controller: "Mini", Program: "Line", Routine: "Ladder",
			Tags:        map[string]string{"Line_Shared": "DINT", "Line_Spare": "BOOL", "Run": "BOOL", "Lamp": "BOOL"},
			AllTags:     true,
			ProgramTags: map[string]ProgramTag{"line_shared": {"Line", "Shared"}, "line_spare": {"Line", "Spare"}}}
	}
	ld := `PROGRAM Line_Ladder
VAR_EXTERNAL Run : BOOL; Lamp : BOOL; Line_Shared : DINT; END_VAR
LD
  RUNG r1
    Run GT(Line_Shared, 3) ( Lamp )
END_LD
END_PROGRAM
`
	raw, diags, err := Write(ld, opts())
	if err != nil || len(diags) > 0 {
		t.Fatalf("write: %v %v", err, diags)
	}
	doc := string(raw)
	prog := doc[strings.Index(doc, `<Program Name="Line"`):]
	for _, want := range []string{`<Tag Name="Shared" `, `<Tag Name="Spare" `, `GT(Shared,3)`} {
		if !strings.Contains(prog, want) {
			t.Errorf("program Line lacks %s:\n%s", want, prog)
		}
	}
	if strings.Contains(doc, "Line_Shared") || strings.Contains(doc, "Line_Spare") {
		t.Errorf("a program tag is still written under its nautilus name:\n%s", doc)
	}

	st := `PROGRAM Line_Calc
VAR_EXTERNAL Line_Shared : DINT; END_VAR
(* Line_Shared counts *)
Line_Shared := Line_Shared + 1;
END_PROGRAM
`
	o := opts()
	o.Routine = "Calc"
	raw, diags, err = WriteST(st, o)
	if err != nil || len(diags) > 0 {
		t.Fatalf("write ST: %v %v", err, diags)
	}
	doc = string(raw)
	if !strings.Contains(doc, `Shared := Shared + 1;`) || strings.Contains(doc, `Line_Shared :=`) {
		t.Errorf("the ST routine should name the program tag Shared:\n%s", doc)
	}

	// A tag of another program: left out, and naming it is refused.
	o = opts()
	o.Program = "Other"
	_, diags, err = Write(ld, o)
	if err != nil {
		t.Fatal(err)
	}
	if len(diags) != 1 || diags[0].Rule != ruleProgramTag || !strings.Contains(diags[0].Message, "program Line's tag Shared") {
		t.Errorf("naming another program's tag should be refused by %s, got %v", ruleProgramTag, diags)
	}
}

func TestRenameIdentsTouchesOnlyTagNames(t *testing.T) {
	rn := map[string]string{"line_shared": "Shared"}
	for _, c := range []struct {
		in, want string
		st       bool
	}{
		{"GT(Line_Shared,3)OTE(Lamp)", "GT(Shared,3)OTE(Lamp)", false},
		{"MOV(LINE_SHARED[2].x,y)", "MOV(Shared[2].x,y)", false},
		{"MOV(a.Line_Shared,b)", "MOV(a.Line_Shared,b)", false}, // a member keeps its name
		{"MOV(Line_SharedX,b)", "MOV(Line_SharedX,b)", false},   // another name
		{"x := Line_Shared; (* Line_Shared *) s := 'Line_Shared';", "x := Shared; (* Line_Shared *) s := 'Line_Shared';", true},
		{"x := Line_Shared; // Line_Shared", "x := Shared; // Line_Shared", true},
		{"x := 16#Line_Shared;", "x := 16#Line_Shared;", true}, // inside a number, never a name
	} {
		if got := renameIdents(c.in, rn, c.st); got != c.want {
			t.Errorf("renameIdents(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// A routine that names both a program tag (Line_Shared, given back as
// Shared) and a controller tag already called Shared is refused: the two
// would become one tag. A controller tag Shared it does not name is fine.
func TestProgramTagRefusesANamedControllerTagOfItsName(t *testing.T) {
	opts := Options{Controller: "Mini", Program: "Line", Routine: "Ladder", AllTags: true,
		Tags:        map[string]string{"Line_Shared": "DINT", "Shared": "DINT", "Run": "BOOL", "Lamp": "BOOL"},
		ProgramTags: map[string]ProgramTag{"line_shared": {"Line", "Shared"}}}
	both := `PROGRAM Line_Ladder
VAR_EXTERNAL Run : BOOL; Lamp : BOOL; Line_Shared : DINT; Shared : DINT; END_VAR
LD
  RUNG r1
    Run GT(Line_Shared, Shared) ( Lamp )
END_LD
END_PROGRAM
`
	_, diags, err := Write(both, opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(diags) != 1 || diags[0].Rule != ruleProgramTag || !strings.Contains(diags[0].Message, "controller tag Shared and Line_Shared") {
		t.Errorf("want one %s refusal naming both, got %v", ruleProgramTag, diags)
	}
	one := strings.Replace(strings.Replace(both, "GT(Line_Shared, Shared)", "GT(Line_Shared, 3)", 1), " Shared : DINT;", "", 1)
	if _, diags, err := Write(one, opts); err != nil || len(diags) != 0 {
		t.Errorf("a controller tag the routine does not name is no clash: %v %v", err, diags)
	}
}

// An FBD routine given the project's marks (Options.ProgramTags, no
// Upload) writes a marked tag as the program's, with the project's value,
// description and attributes; an unmarked <Program>_<Tag> the project has
// as a tag stays a controller tag; one it does not have is refused.
func TestFBDProgramTagsComeFromTheProject(t *testing.T) {
	src := `PROGRAM Line_Logic
VAR_EXTERNAL
  Flag : BOOL;
  Line_Spare : BOOL;
  Line_Ctl : BOOL;
END_VAR
FBD
  NETWORK
  Flag := AND(Line_Spare, Line_Ctl)
END_FBD
END_PROGRAM
`
	opts := Options{Controller: "Mini", Program: "Line", Routine: "Logic",
		Tags:        map[string]string{"Flag": "BOOL", "Line_Spare": "BOOL", "Line_Ctl": "BOOL"},
		Inits:       map[string]any{"Line_Spare": true},
		Descs:       map[string]string{"Line_Spare": "Spare input"},
		LogixAttrs:  map[string]TagAttrs{"Line_Spare": {ExternalAccess: "Read Only"}},
		ProgramTags: map[string]ProgramTag{"line_spare": {"Line", "Spare"}}}
	raw, diags, err := WriteRoutine("program.fbd", src, opts)
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	doc := string(raw)
	for _, want := range []string{
		`<Tag Name="Spare" TagType="Base" DataType="BOOL" Radix="Decimal" Constant="false" ExternalAccess="Read Only">`,
		"<![CDATA[Spare input]]>", `Value="1"`, `Operand="Spare"`,
		`<Tag Name="Line_Ctl" TagType="Base" DataType="BOOL"`,
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("want %s:\n%s", want, doc)
			return
		}
	}
	at := strings.Index(doc, `<Programs Use="Context">`)
	if at < 0 || !strings.Contains(doc[at:], `<Tag Name="Spare"`) || strings.Contains(doc[:at], `<Tag Name="Spare"`) {
		t.Errorf("Spare should be the program's tag only:\n%s", doc)
	}
	delete(opts.Tags, "Line_Ctl")
	_, diags, err = WriteRoutine("program.fbd", src, opts)
	if err != nil || len(diags) != 1 || diags[0].Rule != ruleProgramTag || !strings.Contains(diags[0].Message, "Line_Ctl") || !strings.Contains(diags[0].Message, "not recorded") {
		t.Errorf("an unrecorded <Program>_<Tag> should be refused by name, got %v %v", err, diags)
	}
}

// An FBD routine given the project's marks writes a marked program tag whose
// start values are an array's or a structure's with the code the ladder and
// ST writer uses, under the program's own name: in the program, with the
// values, not at controller scope. The deploy's plan (WriteFBDOnline) takes
// the same declarations, and what the code cannot write is refused by tag
// name, never written as zero.
func TestFBDProgramTagsWithStartValuesAreWrittenAsTheLadderWritesThem(t *testing.T) {
	const lib = "TYPE Hist : STRUCT Vals : ARRAY [0..2] OF DINT; Lvl : REAL; END_STRUCT END_TYPE\n"
	src := `PROGRAM Line_Logic
VAR_EXTERNAL
  Flag : BOOL;
  Line_H : Hist;
  Line_Vs : ARRAY [0..2] OF DINT;
END_VAR
FBD
  NETWORK
  Flag := GT(Line_H.Lvl, DINT_TO_REAL(Line_Vs[1]))
END_FBD
END_PROGRAM
`
	opts := func() Options {
		return Options{Controller: "Mini", Program: "Line", Routine: "Logic", Libs: []string{lib},
			Tags:        map[string]string{"Flag": "BOOL", "Line_H": "Hist", "Line_Vs": "ARRAY [0..2] OF DINT"},
			Inits:       map[string]any{"Line_H": map[string]any{"Vals": []any{11, 0, 0}, "Lvl": 2.5}, "Line_Vs": []any{0, 7}},
			ProgramTags: map[string]ProgramTag{"line_h": {"Line", "H"}, "line_vs": {"Line", "Vs"}}}
	}
	raw, diags, err := WriteRoutine("program.fbd", src, opts())
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	doc := string(raw)
	at := strings.Index(doc, `<Programs Use="Context">`)
	if at < 0 {
		t.Fatalf("no program:\n%s", doc)
	}
	for _, want := range []string{`<Tag Name="H" TagType="Base" DataType="Hist"`, `Name="Vals"`, `Value="11"`, `Value="2.5"`,
		`<Tag Name="Vs" TagType="Base" DataType="DINT" Dimensions="3"`, `<Element Index="[1]" Value="7"/>`, `Operand="Vs[1]"`, `Operand="H.Lvl"`} {
		if !strings.Contains(doc[at:], want) {
			t.Errorf("the program lacks %s:\n%s", want, doc)
		}
	}
	if strings.Contains(doc[:at], `Name="H"`) || strings.Contains(doc, "Line_H") || strings.Contains(doc, "Line_Vs") {
		t.Errorf("the tags are not the program's under their own names:\n%s", doc)
	}
	// The deploy's plan reads the same declarations.
	if _, _, diags, err := WriteFBDOnline(src, opts()); err != nil || len(diags) > 0 {
		t.Errorf("online: %v %v", err, diags)
	}
	// A start value the writer cannot write is refused, naming the tag.
	for name, init := range map[string]any{
		"Line_Vs": []any{1, 2, 3, 4},
		"Line_H":  map[string]any{"Vals": "x"},
	} {
		o := opts()
		o.Inits = map[string]any{name: init}
		for what, write := range map[string]func() ([]Diag, error){
			"write":  func() ([]Diag, error) { _, d, e := WriteRoutine("program.fbd", src, o); return d, e },
			"online": func() ([]Diag, error) { _, _, d, e := WriteFBDOnline(src, o); return d, e },
		} {
			d, err := write()
			if err != nil || len(d) == 0 || !strings.Contains(d[0].Message, name) {
				t.Errorf("%s of %s with %v: want a refusal naming it, got %v %v", what, name, init, d, err)
			}
		}
	}
}

// A marked program tag with start values keeps the project's attributes on
// both paths: the write (description, access, radix, constant) and the
// deploy's online partial (the shape and the attributes, no value).
func TestFBDProgramTagWithStartValuesKeepsItsAttributesOnBothPaths(t *testing.T) {
	src := `PROGRAM Line_Logic
VAR_EXTERNAL
  Flag : BOOL;
  Line_Vs : ARRAY [0..2] OF DINT;
END_VAR
FBD
  NETWORK
  Flag := GT(DINT_TO_REAL(Line_Vs[1]), 3.0)
END_FBD
END_PROGRAM
`
	opts := Options{Controller: "Mini", Program: "Line", Routine: "Logic",
		Tags:        map[string]string{"Flag": "BOOL", "Line_Vs": "ARRAY [0..2] OF DINT"},
		Inits:       map[string]any{"Line_Vs": []any{0, 7}},
		Descs:       map[string]string{"Line_Vs": "Setpoints"},
		LogixAttrs:  map[string]TagAttrs{"Line_Vs": {ExternalAccess: "None", Radix: "Hex", Constant: true}},
		ProgramTags: map[string]ProgramTag{"line_vs": {"Line", "Vs"}}}
	raw, diags, err := WriteRoutine("program.fbd", src, opts)
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	for _, want := range []string{`<Tag Name="Vs" TagType="Base" DataType="DINT" Dimensions="3" Radix="Hex" Constant="true" ExternalAccess="None">`, "<![CDATA[Setpoints]]>"} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("write lacks %s:\n%s", want, raw)
		}
	}
	online, _, diags, err := WriteFBDOnline(src, opts)
	if err != nil || len(diags) > 0 {
		t.Fatalf("online: %v %v", err, diags)
	}
	if want := `<Tag Name="Vs" TagType="Base" DataType="DINT" Dimensions="3" Radix="Hex" Constant="true" ExternalAccess="None"/>`; !strings.Contains(string(online), want) {
		t.Errorf("online lacks %s:\n%s", want, online)
	}
}
