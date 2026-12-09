package writer

import (
	"strings"
	"testing"
)

// TestSTPresetFolds (#1817, #1814): what an ST program binds to a timer's
// PT or a counter's PV is folded as nautilus folds it. A constant is
// written as its value: never as Logix DINT arithmetic, which overflows
// where nautilus's 64 bits do not ((T#20d + T#20d) - T#30d). One no Logix
// PRE holds is refused by line: negative, past a DINT, a negative PV (not
// written yet). An expression that reads a variable stays the run time's.
func TestSTPresetFolds(t *testing.T) {
	const decls = "PROGRAM P\nVAR CONSTANT N : TIME := T#3s; END_VAR\nVAR t : TON; f : TOF; c : CTU; g : BOOL; d : TIME; i : DINT; ts : ARRAY [0..1] OF TON; END_VAR\n"
	for _, c := range []struct{ body, want string }{
		{"t(IN := g, PT := T#1s + T#500ms);", "t.PRE := 1500;"},
		{"t(IN := g, PT := (T#20d + T#20d) - T#30d);", "t.PRE := 864000000;"},
		{"t(IN := g, PT := N + T#1s);", "t.PRE := 4000;"},
		{"f(IN := g, PT := TO_TIME(250 * 4));", "f.PRE := 1000;"},
		{"t.PT := T#2s;", "t.PRE := 2000;"},
		{"c(CU := g, PV := 2 + 3);", "c.PRE := 5;"},
		{"c.PV := 10 * 3;", "c.PRE := 30;"},
		{"t(IN := g, PT := d);", "t.PRE := d;"},
		{"t(IN := g, PT := d - T#1s);", "t.PRE := (d - 1000);"},
		{"c(CU := g, PV := i);", "c.PRE := i;"},
		{"t(IN := g, PT := T#0s);", "t.PRE := 0;"},                       // the lower bound
		{"t(IN := g, PT := TIME#2147483647ms);", "t.PRE := 2147483647;"}, // the DINT bound
		{"c(CU := g, PV := 2147483647);", "c.PRE := 2147483647;"},
	} {
		doc, diags, err := WriteST(decls+c.body+"\nEND_PROGRAM\n", Options{Controller: "C"})
		if err != nil || len(diags) > 0 {
			t.Errorf("%s: %v %v", c.body, err, diags)
			continue
		}
		if !strings.Contains(string(doc), c.want) {
			t.Errorf("%s: no %q in\n%s", c.body, c.want, doc)
		}
	}
	neg := "negative, which a Logix timer preset cannot be"
	for _, c := range []struct{ body, want string }{
		{"t(IN := g, PT := T#1s - T#5s);", "t:TON: PT is -4000 ms, " + neg},
		{"t(IN := g, PT := T#0s - T#5s);", "t:TON: PT is -5000 ms, " + neg},
		{"t(IN := g, PT := TO_TIME(-5000));", "t:TON: PT is -5000 ms, " + neg},
		{"t(IN := g, PT := DINT_TO_TIME(-5000));", "t:TON: PT is -5000 ms, " + neg},
		{"f(IN := g, PT := -T#5s);", "f:TOF: PT is -5000 ms, " + neg},
		{"t.PT := -T#5s;", "t.PT: PT is -5000 ms, " + neg},
		{"ts[1].PT := T#1s - T#5s;", "ts[1].PT: PT is -4000 ms, " + neg},
		{"t(IN := g, PT := T#0s - T#1ms);", "t:TON: PT is -1 ms, " + neg},
		{"t(IN := g, PT := TIME#2147483647ms + T#1ms);", "t:TON: PT is 2147483648 ms, beyond the DINT of milliseconds"},
		{"t(IN := g, PT := T#20d + T#20d);", "t:TON: PT is 3456000000 ms, beyond the DINT of milliseconds"},
		{"t(IN := g, PT := T#5s * -1);", "t:TON: operator * on TIME and INT"}, // nautilus refuses it too
		{"c(CU := g, PV := 3000000000);", "c:CTU: PV is 3000000000, beyond the DINT a Logix counter preset holds"},
		{"c(CU := g, PV := -5);", "c:CTU: PV is -5: the Logix writer doesn't write a negative counter preset yet (#1814)"},
		{"c.PV := 1 - 6;", "c.PV: PV is -5: the Logix writer doesn't write a negative counter preset yet (#1814)"},
	} {
		doc, diags, err := WriteST(decls+c.body+"\nEND_PROGRAM\n", Options{Controller: "C"})
		if err != nil {
			t.Fatal(err)
		}
		if doc != nil {
			t.Errorf("%s: written:\n%s", c.body, doc)
		}
		wantDiag(t, c.body, diags, 4, c.want)
	}
}

// TestLDPresetFolds (#1817, #1814): a ladder data box that sets a timer's
// PT or a counter's PV folds the same way (a MOVE of the value, not a SUB
// Logix computes), and a block's PV literal past a DINT or negative is
// refused, as a PT literal is (#1812).
func TestLDPresetFolds(t *testing.T) {
	const head = "PROGRAM P\nVAR Go : BOOL; Done : BOOL; t : TON; c : CTU; END_VAR\nLD\n  RUNG a  "
	doc, diags, err := Write(head+"{ t.PT := T#1s + T#500ms; c.PV := 2 * 3; }\nEND_LD\nEND_PROGRAM", Options{})
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	for _, want := range []string{"MOVE(1500,t.PRE)", "MOVE(6,c.PRE)"} {
		if !strings.Contains(string(doc), want) {
			t.Errorf("no %s in\n%s", want, doc)
		}
	}
	for _, c := range []struct{ rung, want string }{
		{"{ t.PT := T#1s - T#5s; }", "{ t.PT := T#1s - T#5s }: PT is -4000 ms, negative"},
		{"{ c.PV := 2 - 9; }", "{ c.PV := 2 - 9 }: PV is -7: the Logix writer doesn't write a negative counter preset yet (#1814)"},
		{"Go c:CTU(PV := 3000000000) ( Done )", "c:CTU: preset: PV is 3000000000, beyond the DINT"},
		{"Go c:CTU(PV := -3) ( Done )", "c:CTU: preset: PV is -3: the Logix writer doesn't write a negative counter preset yet (#1814)"},
	} {
		doc, diags, err := Write(head+c.rung+"\nEND_LD\nEND_PROGRAM", Options{})
		if err != nil {
			t.Fatal(err)
		}
		if doc != nil {
			t.Errorf("%s: written", c.rung)
		}
		wantDiag(t, c.rung, diags, 4, c.want)
	}
}

// TestBlockPresetFolds (#1817): inside a FUNCTION_BLOCK, the block's own
// constants fold into a timer's PT.
func TestBlockPresetFolds(t *testing.T) {
	lib := "FUNCTION_BLOCK Blk\nVAR CONSTANT K : TIME := T#2s; END_VAR\nVAR_INPUT go : BOOL; END_VAR\nVAR_OUTPUT Q : BOOL; END_VAR\nVAR t : TON; END_VAR\nt(IN := go, PT := K - T#5s);\nQ := t.Q;\nEND_FUNCTION_BLOCK\n"
	_, diags, err := WriteST("PROGRAM Main\nVAR b : Blk; END_VAR\nb();\nEND_PROGRAM\n", Options{Controller: "C", Libs: []string{lib}})
	if err != nil {
		t.Fatal(err)
	}
	wantDiag(t, "block PT := K - T#5s", diags, 6, "PT is -3000 ms, negative")
}

// TestSTArrayElementMembers (#1819): a member of an element of an array
// of timers or counters is renamed as a single instance's is (PT → PRE,
// Q → DN, ET and CV → ACC), never written with its IEC name, which the
// Logix structure does not have; an unknown one is refused by line.
func TestSTArrayElementMembers(t *testing.T) {
	const decls = "PROGRAM P\nVAR ts : ARRAY [0..1] OF TON; cs : ARRAY [0..1] OF CTU; i : DINT; x : BOOL; y : TIME; z : DINT; END_VAR\n"
	for _, c := range []struct{ body, want string }{
		{"ts[1].PT := T#2s;", "ts[1].PRE := 2000;"},
		{"ts[i].PT := T#2s;", "ts[i].PRE := 2000;"},
		{"x := ts[1].Q;", "x := ts[1].DN;"},
		{"y := ts[1].ET;", "y := ts[1].ACC;"},
		{"z := cs[0].CV;", "z := cs[0].ACC;"},
	} {
		doc, diags, err := WriteST(decls+c.body+"\nEND_PROGRAM\n", Options{Controller: "C"})
		if err != nil || len(diags) > 0 {
			t.Errorf("%s: %v %v", c.body, err, diags)
			continue
		}
		if !strings.Contains(string(doc), c.want) {
			t.Errorf("%s: no %q in\n%s", c.body, c.want, doc)
		}
	}
	_, diags, _ := WriteST(decls+"x := ts[1].XYZ;\nEND_PROGRAM\n", Options{Controller: "C"})
	wantDiag(t, "ts[1].XYZ", diags, 3, "TON has no XYZ member")
}

// TestLDPresetLocalShadows (#1822 review): a ladder POU's local is a
// variable, never the library constant of its name, as in nautilus: a
// preset that reads it is the run time's (ADD, not a folded MOVE). The
// POU's own declarations still let a library constant fold, beside a
// VAR_EXTERNAL tag.
func TestLDPresetLocalShadows(t *testing.T) {
	lib := "VAR_GLOBAL CONSTANT Delay : DINT := 1; Wait : TIME := T#1s; Step : TIME := T#2s; END_VAR\n"
	src := "PROGRAM P\nVAR Go : BOOL; Done : BOOL; Delay : DINT := 9; Wait : TIME := T#9s; c : CTU; t : TON; t2 : TON; END_VAR\nVAR_EXTERNAL Lvl : REAL; END_VAR\nLD\n" +
		"  RUNG a { c.PV := Delay + 1; t.PT := Step + T#500ms; }\n  RUNG b Go t2:TON(PT := Wait) ( Done )\nEND_LD\nEND_PROGRAM"
	doc, diags, err := Write(src, Options{Libs: []string{lib}})
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	for _, want := range []string{"ADD(Delay,1,c.PRE)", "MOVE(Wait,t2.PRE)", "MOVE(2500,t.PRE)"} {
		if !strings.Contains(string(doc), want) {
			t.Errorf("no %s in\n%s", want, doc)
		}
	}
	if strings.Contains(string(doc), "MOVE(2,c.PRE)") {
		t.Errorf("the local Delay was folded as the library's constant:\n%s", doc)
	}
	// A TIME local in a data box is the run time's, refused as before; it
	// is never the library's T#1s.
	doc, _, err = Write("PROGRAM P\nVAR Wait : TIME := T#9s; t : TON; END_VAR\nLD\n  RUNG a { t.PT := Wait; }\nEND_LD\nEND_PROGRAM", Options{Libs: []string{lib}})
	if err != nil {
		t.Fatal(err)
	}
	if doc != nil {
		t.Errorf("written:\n%s", doc)
	}
	// A ladder FUNCTION_BLOCK's VAR_INPUT shadows it too.
	lb := "FUNCTION_BLOCK LB\nVAR_INPUT go : BOOL; Delay : DINT; END_VAR\nVAR_OUTPUT q : BOOL; END_VAR\nVAR c : CTU; END_VAR\nLD\n  RUNG a { c.PV := Delay + 1; }\n  RUNG b go c:CTU(PV := 5) ( q )\nEND_LD\nEND_FUNCTION_BLOCK\n"
	doc, diags, err = Write("PROGRAM P\nVAR g : BOOL; b : LB; END_VAR\nLD\n  RUNG a g b:LB(Delay := 3) ( g )\nEND_LD\nEND_PROGRAM", Options{Libs: []string{lib, lb}})
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	if !strings.Contains(string(doc), "ADD(Delay,1,c.PRE)") || strings.Contains(string(doc), "MOVE(2,c.PRE)") {
		t.Errorf("block: the input Delay was not the run time's:\n%s", doc)
	}
}

// TestPresetREALRefused (#1822 review): a constant that folds to a REAL
// is no TIME or integer; nautilus refuses it, and so does the writer,
// rather than write a negative or fractional PRE.
func TestPresetREALRefused(t *testing.T) {
	const decls = "PROGRAM P\nVAR t : TON; c : CTU; g : BOOL; END_VAR\n"
	for _, c := range []struct{ body, want string }{
		{"t(IN := g, PT := T#1s * -2.5);", "t:TON: PT is a REAL constant; nautilus doesn't pass a REAL as TIME"},
		{"c(CU := g, PV := -5.5);", "c:CTU: PV is a REAL constant; nautilus doesn't pass a REAL as an integer"},
		{"c.PV := 2.5;", "c.PV: PV is a REAL constant"},
	} {
		doc, diags, err := WriteST(decls+c.body+"\nEND_PROGRAM\n", Options{Controller: "C"})
		if err != nil {
			t.Fatal(err)
		}
		if doc != nil {
			t.Errorf("%s: written:\n%s", c.body, doc)
		}
		wantDiag(t, c.body, diags, 3, c.want)
	}
	const head = "PROGRAM P\nVAR t : TON; c : CTU; END_VAR\nLD\n  RUNG a  "
	for _, c := range []struct{ rung, want string }{
		{"{ c.PV := -5.5; }", "{ c.PV := -5.5 }: PV is a REAL constant"},
		{"{ t.PT := T#1s * -2.5; }", "PT is a REAL constant"},
	} {
		doc, diags, err := Write(head+c.rung+"\nEND_LD\nEND_PROGRAM", Options{})
		if err != nil {
			t.Fatal(err)
		}
		if doc != nil {
			t.Errorf("%s: written", c.rung)
		}
		wantDiag(t, c.rung, diags, 4, c.want)
	}
}

// TestPresetFoldMoreShapes (#1822 review): the fold on an array element
// in a data box and an ST member, a TONR and a TOF, a PV just past a
// DINT's low end, and a constant PT in an ST block that is written.
func TestPresetFoldMoreShapes(t *testing.T) {
	const decls = "PROGRAM P\nVAR g : BOOL; i : DINT; r : TONR; f : TOF; c : CTU; cs : ARRAY [0..1] OF CTU; ts : ARRAY [0..1] OF TON; END_VAR\n"
	for _, c := range []struct{ body, want string }{
		{"r(IN := g, PT := T#1s + T#1s);", "r.PRE := 2000;"},
		{"f.PT := T#1s + T#1s;", "f.PRE := 2000;"},
		{"cs[i].PV := 2 * 3;", "cs[i].PRE := 6;"},
	} {
		doc, diags, err := WriteST(decls+c.body+"\nEND_PROGRAM\n", Options{Controller: "C"})
		if err != nil || len(diags) > 0 {
			t.Errorf("%s: %v %v", c.body, err, diags)
			continue
		}
		if !strings.Contains(string(doc), c.want) {
			t.Errorf("%s: no %q in\n%s", c.body, c.want, doc)
		}
	}
	_, diags, err := WriteST(decls+"c(CU := g, PV := -2147483649);\nEND_PROGRAM\n", Options{Controller: "C"})
	if err != nil {
		t.Fatal(err)
	}
	wantDiag(t, "PV := -2147483649", diags, 3, "c:CTU: PV is -2147483649, beyond the DINT a Logix counter preset holds")
	_, diags, err = WriteST(decls+"ts[1].PT := T#1s - T#5s;\nEND_PROGRAM\n", Options{Controller: "C"})
	if err != nil {
		t.Fatal(err)
	}
	wantDiag(t, "ts[1].PT", diags, 3, "ts[1].PT: PT is -4000 ms, negative")

	doc, diags, err := Write("PROGRAM P\nVAR i : DINT; ts : ARRAY [0..1] OF TON; END_VAR\nLD\n  RUNG a { ts[i].PT := T#1s + T#1s; }\nEND_LD\nEND_PROGRAM", Options{})
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	if !strings.Contains(string(doc), "MOVE(2000,ts[i].PRE)") {
		t.Errorf("no MOVE(2000,ts[i].PRE) in\n%s", doc)
	}

	lib := "FUNCTION_BLOCK Blk\nVAR CONSTANT K : TIME := T#2s; END_VAR\nVAR_INPUT go : BOOL; END_VAR\nVAR_OUTPUT Q : BOOL; END_VAR\nVAR t : TON; END_VAR\nt(IN := go, PT := K + T#1s);\nQ := t.Q;\nEND_FUNCTION_BLOCK\n"
	doc, diags, err = WriteST("PROGRAM Main\nVAR b : Blk; END_VAR\nb();\nEND_PROGRAM\n", Options{Controller: "C", Libs: []string{lib}})
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	if !strings.Contains(string(doc), "t.PRE := 3000;") {
		t.Errorf("block: no t.PRE := 3000; in\n%s", doc)
	}
}

// TestPresetManifestTagShadows (#1822 re-check): a manifest tag a
// PROGRAM names undeclared is an implicit global that wins over a
// library constant of its name, as in nautilus: a preset that reads it is
// the run time's, in ST and in ladder.
func TestPresetManifestTagShadows(t *testing.T) {
	lib := "VAR_GLOBAL CONSTANT Delay : DINT := 1; Step : DINT := 2; END_VAR\n"
	opts := Options{Controller: "C", Libs: []string{lib}, Tags: map[string]string{"Delay": "DINT"}}
	doc, diags, err := WriteST("PROGRAM P\nVAR c : CTU; d : CTU; g : BOOL; END_VAR\nc(CU := g, PV := Delay + 1);\nd(CU := g, PV := Step + 1);\nEND_PROGRAM\n", opts)
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	for _, want := range []string{"c.PRE := (Delay + 1);", "d.PRE := 3;"} {
		if !strings.Contains(string(doc), want) {
			t.Errorf("ST: no %q in\n%s", want, doc)
		}
	}
	doc, diags, err = Write("PROGRAM P\nVAR c : CTU; d : CTU; END_VAR\nLD\n  RUNG a { c.PV := Delay + 1; d.PV := Step + 1; }\nEND_LD\nEND_PROGRAM", opts)
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	for _, want := range []string{"ADD(Delay,1,c.PRE)", "MOVE(3,d.PRE)"} {
		if !strings.Contains(string(doc), want) {
			t.Errorf("LD: no %s in\n%s", want, doc)
		}
	}
}
