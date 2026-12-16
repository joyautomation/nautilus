package writer

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
)

const defsProgram = `PROGRAM Line
VAR Go : BOOL; Lamp : BOOL; END_VAR
LD
  RUNG r1 Go ( Lamp )
END_LD
END_PROGRAM
`

const defsProgramST = `PROGRAM Line
VAR Go : BOOL; Lamp : BOOL; END_VAR
Lamp := Go;
END_PROGRAM
`

const (
	spareType = "<DataType Name=\"Spare\" Family=\"NoFamily\" Class=\"User\">\r\n<Members>\r\n<Member Name=\"a\" DataType=\"DINT\" Dimension=\"0\" Radix=\"Decimal\" Hidden=\"false\" ExternalAccess=\"Read/Write\"/>\r\n</Members>\r\n</DataType>"
	spareAOI  = "<AddOnInstructionDefinition Name=\"Idle\" Revision=\"1.0\">\n<Parameters/>\n<LocalTags/>\n<Routines/>\n</AddOnInstructionDefinition>"
)

// Every write of a whole project puts the carried definitions back, once,
// in their sections, and each refuses what the caller refused.
func TestCarriedDefinitionsInEveryWholeWrite(t *testing.T) {
	carried := &Carried{File: "definitions.L5X", Definitions: []Definition{{Name: "Spare", XML: spareType}, {Name: "Idle", AOI: true, XML: spareAOI}}}
	writes := map[string]func(Options) ([]byte, []Diag, error){
		"ladder":   func(o Options) ([]byte, []Diag, error) { return Write(defsProgram, o) },
		"ST":       func(o Options) ([]byte, []Diag, error) { return WriteST(defsProgramST, o) },
		"skeleton": func(o Options) ([]byte, []Diag, error) { return WriteSkeleton("line.ld", defsProgram, o) },
	}
	for name, write := range writes {
		t.Run(name, func(t *testing.T) {
			doc, diags, err := write(Options{Definitions: carried})
			if err != nil || len(diags) > 0 {
				t.Fatalf("%v %v", err, diags)
			}
			f, err := l5x.Parse(doc)
			if err != nil {
				t.Fatal(err)
			}
			got := DefinitionsOf(f.Controller)
			if len(got) != 2 || got[0].XML != strings.ReplaceAll(spareType, "\r\n", "\n") || got[1].XML != spareAOI {
				t.Errorf("the definitions are not the ones given: %+v", got)
			}
			refused := *carried
			refused.Refused = []string{"Idle cannot go"}
			doc, diags, err = write(Options{Definitions: &refused})
			if doc != nil || err != nil || len(diags) != 1 || diags[0].Rule != DefinitionsRule || diags[0].Message != "Idle cannot go" {
				t.Errorf("a refused definition is written all the same: %v %v", diags, err)
			}
		})
	}
	// Not decided: refused, and said only when nothing else is.
	for src, want := range map[string]string{defsProgram: DefinitionsRule, strings.Replace(defsProgram, "VAR Go", "VAR T1 : TP; Go", 1): ""} {
		doc, diags, err := Write(src, Options{Definitions: &Carried{File: "definitions.L5X", Undecided: "other.ld: why"}})
		if want == "" {
			if len(diags) != 1 || diags[0].Rule == DefinitionsRule {
				t.Errorf("beside another fault: %v %v", diags, err)
			}
		} else if doc != nil || err != nil || len(diags) != 1 || diags[0].Rule != want || !strings.Contains(diags[0].Message, "other.ld: why") {
			t.Errorf("undecided is written: %v %v", diags, err)
		}
	}
	// A partial write leaves the controller's own: none, and no refusal.
	carried.Refused = []string{"Idle cannot go"}
	doc, diags, err := WriteRoutine("line.ld", defsProgram, Options{Definitions: carried})
	if err != nil || len(diags) > 0 || strings.Contains(string(doc), "Spare") || strings.Contains(string(doc), "Idle") {
		t.Errorf("a routine's write speaks of them: %v %v\n%s", err, diags, doc)
	}
}

// One definition is never in a project twice, whatever the caller decided.
func TestCarriedDefinitionTheWriterWrites(t *testing.T) {
	src := strings.Replace(defsProgram, "VAR Go", "VAR sp : Spare; Go", 1)
	doc, diags, err := Write(src, Options{
		Libs:        []string{"TYPE\n  Spare : STRUCT\n    a : DINT;\n  END_STRUCT;\nEND_TYPE\n"},
		Definitions: &Carried{File: "definitions.L5X", Definitions: []Definition{{Name: "SPARE", XML: spareType}}},
	})
	if err != nil || doc != nil || len(diags) != 1 || !strings.Contains(diags[0].Message, "SPARE would be written twice") {
		t.Errorf("%v %v", diags, err)
	}
}

// A definition the decision counted as written, and the text does not use:
// the text is not the one decided on, and the write would leave the
// definition out. Refused by name, in every whole-project write.
func TestCarriedDefinitionTheTextNoLongerUses(t *testing.T) {
	opts := Options{
		Libs:        []string{"TYPE\n  Spare : STRUCT\n    a : DINT;\n  END_STRUCT;\nEND_TYPE\n"},
		Definitions: &Carried{File: "definitions.L5X", Written: []string{"SPARE"}},
	}
	writes := map[string]func(string) ([]byte, []Diag, error){
		"whole":    func(src string) ([]byte, []Diag, error) { return Write(src, opts) },
		"skeleton": func(src string) ([]byte, []Diag, error) { return WriteSkeleton("line.ld", src, opts) },
	}
	for name, write := range writes {
		doc, diags, err := write(defsProgram)
		if err != nil || doc != nil || len(diags) != 1 || diags[0].Rule != DefinitionsRule || !strings.Contains(diags[0].Message, "SPARE would be left out: the project as saved uses it") {
			t.Errorf("%s: %v %v", name, diags, err)
		}
		if doc, diags, err := write(strings.Replace(defsProgram, "VAR Go", "VAR sp : Spare; Go", 1)); err != nil || doc == nil || len(diags) > 0 {
			t.Errorf("%s: the text that uses it is refused: %v %v", name, diags, err)
		}
	}
	doc, diags, err := WriteST(defsProgramST, opts)
	if err != nil || doc != nil || len(diags) != 1 || diags[0].Rule != DefinitionsRule {
		t.Errorf("ST: %v %v", diags, err)
	}
	// A program that does not lower says why, and nothing of what it uses.
	if _, diags, _ := Write(strings.Replace(defsProgram, "VAR Go", "VAR T1 : TP; Go", 1), opts); len(diags) != 1 || diags[0].Rule == DefinitionsRule {
		t.Errorf("beside another fault: %v", diags)
	}
	// One routine's write leaves the controller's own where they are.
	if _, diags, err := WriteRoutine("line.ld", defsProgram, opts); err != nil || len(diags) > 0 {
		t.Errorf("a routine's write is refused: %v %v", diags, err)
	}
}

// Source-protected instructions keep their place among the others, the ones
// at the end too, and say which types their readable part names.
func TestDefinitionsOfHasSourceProtectedOnesInPlace(t *testing.T) {
	open := func(n string) string {
		return `<AddOnInstructionDefinition Name="` + n + `"><Parameters/><LocalTags/><Routines/></AddOnInstructionDefinition>`
	}
	enc := func(n, in string) string {
		return `<EncodedData EncodedType="AddOnInstructionDefinition" Name="` + n + `">` + in + `</EncodedData>`
	}
	const param = `<Parameters><Parameter Name="P" DataType="Spare" Usage="InOut"/></Parameters>`
	defs, err := ParseDefinitions("d.L5X", []byte(`<RSLogix5000Content><Controller Name="C"><AddOnInstructionDefinitions>`+
		enc("E1", "QUJD")+open("A")+enc("E2", param)+enc("E3", "")+open("B")+enc("E4", "")+
		`</AddOnInstructionDefinitions></Controller></RSLogix5000Content>`))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, d := range defs {
		names = append(names, d.Name)
	}
	if got := strings.Join(names, " "); got != "E1 A E2 E3 B E4" {
		t.Fatalf("order %s", got)
	}
	if defs[0].XML != enc("E1", "QUJD") || !defs[0].AOI || len(defs[2].Uses) != 1 || defs[2].Uses[0] != "Spare" {
		t.Errorf("%+v", defs)
	}
}
