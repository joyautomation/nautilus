package writer

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
)

const cntLib = "FUNCTION_BLOCK Cnt\nVAR_INPUT IN : BOOL; LIM : DINT := 10; END_VAR\nVAR_OUTPUT N : DINT; END_VAR\nN := N + 1;\nEND_FUNCTION_BLOCK\n"

// A global block instance (a VAR_EXTERNAL of a block type, #1661) is a
// controller tag of the block's Logix type: an Add-On Instruction instance
// with its data from the manifest's init:, a TIMER or COUNTER whose preset
// comes from the rung.
func TestGlobalInstanceIsAControllerTag(t *testing.T) {
	src := "PROGRAM Main\nVAR_EXTERNAL Mix1 : Cnt; T1 : TON; Go : BOOL; END_VAR\nMix1(IN := Go);\nT1(IN := Go, PT := T#3s);\nEND_PROGRAM\n"
	opts := Options{Controller: "C", Libs: []string{cntLib}, Inits: map[string]any{"Mix1": map[string]any{"N": 4}}}
	full, diags, err := WriteProgram("main.st", src, opts)
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	f, err := l5x.Parse(full)
	if err != nil {
		t.Fatal(err)
	}
	ctrl := map[string]string{}
	for _, tg := range f.Controller.Tags {
		ctrl[tg.Name] = tg.DataType
	}
	if ctrl["Mix1"] != "Cnt" || ctrl["T1"] != "FBD_TIMER" {
		t.Errorf("controller tags = %v, want Mix1 Cnt and T1 FBD_TIMER", ctrl)
	}
	got := tagXML(string(full), "Mix1")
	for _, want := range []string{
		`<DataValueMember Name="LIM" DataType="DINT" Radix="Decimal" Value="10"/>`, // declared
		`<DataValueMember Name="N" DataType="DINT" Radix="Decimal" Value="4"/>`,    // init:
	} {
		if !strings.Contains(got, want) {
			t.Errorf("Mix1 =\n%s\nwant %s", got, want)
		}
	}

	for _, c := range []struct {
		name, src string
		inits     map[string]any
		rule      string
		want      string
	}{
		{"bad init: member", src, map[string]any{"Mix1": map[string]any{"prev": true}}, ruleInit, "Mix1: Cnt has no input or output prev"},
		{"init: not a map", src, map[string]any{"Mix1": 3}, ruleInit, "Mix1: init: 3 is not a map"},
		{"init: names a member twice", src, map[string]any{"Mix1": map[string]any{"LIM": 1, "lim": 2}}, ruleInit, "Mix1: init: LIM and lim name one member"},
		{"timer init:", src, map[string]any{"T1": map[string]any{"PT": "T#1s"}}, ruleInit, "T1: a TON instance takes no init:"},
		{"message", "PROGRAM Main\nVAR_EXTERNAL Rd : READ; END_VAR\nEND_PROGRAM\n", nil, ruleGlobalInstance, "Rd : READ is a global READ/WRITE instance"},
	} {
		_, diags, err := WriteProgram("main.st", c.src, Options{Controller: "C", Libs: []string{cntLib}, Inits: c.inits})
		if c.name == "message" {
			diags, err = CheckProgram("main.ld", "PROGRAM Main\nVAR_EXTERNAL Rd : READ; END_VAR\nLD\nEND_LD\nEND_PROGRAM\n")
		}
		if err != nil {
			t.Fatal(err)
		}
		if !hasDiag(diags, c.rule, c.want) {
			t.Errorf("%s: diags = %v, want %q", c.name, diags, c.want)
		}
	}
}

// target.logix.all-tags writes a manifest tag of a block type the
// program never names as the controller's instance too, with its data.
func TestAllTagsWritesAGlobalInstance(t *testing.T) {
	src := "PROGRAM Main\nVAR_EXTERNAL Go : BOOL; Out : BOOL; END_VAR\nOut := Go;\nEND_PROGRAM\n"
	opts := Options{Controller: "C", Libs: []string{cntLib}, AllTags: true,
		Tags:  map[string]string{"Go": "BOOL", "Out": "BOOL", "Spare": "Cnt"},
		Inits: map[string]any{"Spare": map[string]any{"LIM": 7}}}
	full, diags, err := WriteProgram("main.st", src, opts)
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	if got := tagXML(string(full), "Spare"); !strings.Contains(got, `<DataValueMember Name="LIM" DataType="DINT" Radix="Decimal" Value="7"/>`) {
		t.Errorf("Spare =\n%s", got)
	}
}

// An all-tags block instance whose init: it cannot carry is refused by
// name, never left out of the controller.
func TestAllTagsRefusesABadGlobalInstanceInit(t *testing.T) {
	src := "PROGRAM Main\nVAR_EXTERNAL Go : BOOL; Out : BOOL; END_VAR\nOut := Go;\nEND_PROGRAM\n"
	_, diags, err := WriteProgram("main.st", src, Options{Controller: "C", Libs: []string{cntLib}, AllTags: true,
		Tags:  map[string]string{"Go": "BOOL", "Out": "BOOL", "Spare": "Cnt"},
		Inits: map[string]any{"Spare": map[string]any{"Nope": 1}}})
	if err != nil {
		t.Fatal(err)
	}
	if !hasDiag(diags, ruleInit, "Spare: Cnt has no input or output Nope") {
		t.Errorf("diags = %v", diags)
	}
}
