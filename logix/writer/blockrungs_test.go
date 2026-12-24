package writer

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

// Every block written in one pass is what each written alone is, and a
// block the writer refuses has its own refusal: the other is still written.
func TestBlockRungsIsEachAlone(t *testing.T) {
	b, err := os.ReadFile("testdata/conformance/aoi/lib/motor.ld")
	if err != nil {
		t.Fatal(err)
	}
	motor := string(b)
	bad := `(* @logix created-date: "Sat Aug 22 00:00:00 2026" *)` + "\n" + strings.ReplaceAll(motor, "MotorStarter", "MotorStarter2")
	libs := []string{motor, bad}
	for _, order := range [][]string{{"MotorStarter", "MotorStarter2"}, {"MotorStarter2", "MotorStarter"}} {
		checkBlockRungs(t, order, libs)
	}
}

func checkBlockRungs(t *testing.T, order, libs []string) {
	t.Helper()
	got := BlockRungs(order, libs...)
	for _, name := range []string{"MotorStarter", "MotorStarter2"} {
		rungs, diags, err := WrittenRungs("", name, "", nil, libs...)
		want := BlockWrite{Rungs: rungs, Diags: diags, Err: err}
		if !reflect.DeepEqual(got[name], want) {
			t.Errorf("%s: one pass %+v, alone %+v", name, got[name], want)
		}
	}
	if len(got["MotorStarter"].Rungs) == 0 || len(got["MotorStarter"].Diags) > 0 {
		t.Errorf("MotorStarter not written: %+v", got["MotorStarter"])
	}
	if d := got["MotorStarter2"].Diags; len(d) == 0 || !strings.Contains(d[0].Message, "created-date") {
		t.Errorf("MotorStarter2 not refused for its date: %+v", got["MotorStarter2"])
	}
}

// A refusal of declarations alone (Diag.Rung "") comes with the rungs the
// writer made, so the importer's self-check still compares them: here a
// library block's string value, refused, and the program's rungs beside
// it. A block the writer cannot lower gives no rungs, alone or in one pass.
func TestWrittenRungsBesideADeclarationRefusal(t *testing.T) {
	block := "FUNCTION_BLOCK Rep\nVAR_INPUT a : BOOL; END_VAR\nVAR_OUTPUT y : BOOL; END_VAR\nVAR Buf : STRING := 'ab'; END_VAR\ny := a;\nEND_FUNCTION_BLOCK\n"
	prog := "PROGRAM P\nVAR_EXTERNAL\n  a : BOOL; y : BOOL;\nEND_VAR\nVAR\n  r : Rep;\nEND_VAR\nLD\n  RUNG r0 a ( y )\n  RUNG r1 r:Rep(a := a)\nEND_LD\nEND_PROGRAM\n"
	rungs, diags, err := WrittenRungs(prog, "", "", nil, block)
	if err != nil || len(diags) != 1 || diags[0].Rule != ruleInit || diags[0].Rung != "" {
		t.Fatalf("want the string's value refused: %v %v", err, diags)
	}
	if len(rungs) == 0 || rungs[0] != (WrittenRung{Text: "XIC(a)OTE(y)", Source: "r0", Line: 9}) {
		t.Errorf("rungs %v, want XIC(a)OTE(y) first", rungs)
	}
	lad := "FUNCTION_BLOCK Rep\nVAR_INPUT a : BOOL; END_VAR\nVAR_OUTPUT y : BOOL; END_VAR\nVAR Buf : STRING := 'ab'; END_VAR\nLD\n  RUNG r0 a ( y )\nEND_LD\nEND_FUNCTION_BLOCK\n"
	alone, diags, _ := WrittenRungs("", "Rep", "", nil, lad)
	one := BlockRungs([]string{"Rep"}, lad)["Rep"]
	if len(diags) == 0 || len(one.Diags) == 0 || alone != nil || one.Rungs != nil {
		t.Errorf("a block refused: alone %v %v, one pass %+v", alone, diags, one)
	}
}
