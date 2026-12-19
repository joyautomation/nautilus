package writer

import (
	"strings"
	"testing"
)

// What sends a block that is here without a local tag of the controller's is
// refused by name, in each language and whether or not definitions are kept;
// what sends one routine is not, and neither is a render nobody sends.
func TestBlockWithoutALocalOfTheControllers(t *testing.T) {
	const (
		plain  = "FUNCTION_BLOCK Wrap\nVAR_INPUT X : BOOL; END_VAR\nVAR_OUTPUT D : BOOL; END_VAR\nLD\n  RUNG a\n    X ( D )\nEND_LD\nEND_FUNCTION_BLOCK\n"
		outer  = "FUNCTION_BLOCK Outer\nVAR_INPUT X : BOOL; END_VAR\nVAR_OUTPUT D : BOOL; END_VAR\nVAR w : Wrap; END_VAR\nLD\n  RUNG a\n    w:Wrap(X := X) w.D ( D )\nEND_LD\nEND_FUNCTION_BLOCK\n"
		ext    = "VAR_EXTERNAL Run : BOOL; Lamp : BOOL; END_VAR\nVAR w1 : Wrap; END_VAR\n"
		ladder = "PROGRAM Main\n" + ext + "LD\n  RUNG a\n    w1:Wrap(X := Run) w1.D ( Lamp )\nEND_LD\nEND_PROGRAM\n"
		text   = "PROGRAM Main\n" + ext + "w1(X := Run);\nLamp := w1.D;\nEND_PROGRAM\n"
		sheet  = "PROGRAM Main\n" + ext + "FBD\n  NETWORK\n  w1(X := Run)\n  Lamp := w1.D\nEND_FBD\nEND_PROGRAM\n"
	)
	marked := `(* @logix not-carried: "H : Sealed1" *)` + "\n" + plain
	type write func(Options) ([]byte, []Diag, error)
	whole := map[string]write{
		"ladder":   func(o Options) ([]byte, []Diag, error) { return Write(ladder, o) },
		"ST":       func(o Options) ([]byte, []Diag, error) { return WriteST(text, o) },
		"skeleton": func(o Options) ([]byte, []Diag, error) { return WriteSkeleton("program.ld", ladder, o) },
		"a block built on it": func(o Options) ([]byte, []Diag, error) {
			return Write(strings.ReplaceAll(ladder, "Wrap", "Outer"), o)
		},
	}
	for name, w := range whole {
		for _, kept := range []*Carried{nil, {File: "definitions.L5X", Written: []string{"Wrap"}}} {
			doc, diags, err := w(Options{Libs: []string{marked, outer}, Definitions: kept})
			if err != nil || doc != nil || len(diags) != 1 || diags[0].Rule != ruleDefinitions || !strings.Contains(diags[0].Message, "Wrap is here without its local tag(s) H : Sealed1") {
				t.Errorf("%s: %v %v", name, diags, err)
			}
		}
		doc, diags, err := w(Options{Libs: []string{marked, outer}, NeverSentWhole: true})
		if err != nil || len(diags) != 0 || !strings.Contains(string(doc), `<AddOnInstructionDefinition Name="Wrap"`) {
			t.Errorf("%s, never sent: %v %v", name, diags, err)
		}
		if want, _, _ := w(Options{Libs: []string{plain, outer}}); string(doc) != string(want) {
			t.Errorf("%s: the pragma is in the document", name)
		}
	}
	// The same for a block whose body is ST.
	body := "FUNCTION_BLOCK Wrap\nVAR_INPUT X : BOOL; END_VAR\nVAR_OUTPUT D : BOOL; END_VAR\nD := X;\nEND_FUNCTION_BLOCK\n"
	if doc, diags, _ := Write(ladder, Options{Libs: []string{body}}); len(diags) != 0 || doc == nil {
		t.Fatalf("an ST block: %v", diags)
	}
	if doc, diags, _ := Write(ladder, Options{Libs: []string{`(* @logix not-carried: "H : Sealed1" *)` + "\n" + body}}); doc != nil || len(diags) != 1 || !strings.Contains(diags[0].Message, "H : Sealed1") {
		t.Errorf("an ST block without H: %v", diags)
	}
	for name, w := range map[string]write{
		"rungs":       func(o Options) ([]byte, []Diag, error) { return WriteRungs(ladder, o) },
		"ST routine":  func(o Options) ([]byte, []Diag, error) { return WriteRoutine("program.st", text, o) },
		"FBD routine": func(o Options) ([]byte, []Diag, error) { return WriteRoutine("program.fbd", sheet, o) },
		"FBD online": func(o Options) ([]byte, []Diag, error) {
			doc, _, diags, err := WriteFBDOnline(sheet, o)
			return doc, diags, err
		},
	} {
		doc, diags, err := w(Options{Libs: []string{marked}, ProgramTags: map[string]ProgramTag{}})
		if err != nil || len(diags) != 0 || !strings.Contains(string(doc), "w1") || strings.Contains(string(doc), "<AddOnInstructionDefinition ") {
			t.Errorf("%s: %v %v\n%s", name, diags, err, doc)
		}
	}
}
