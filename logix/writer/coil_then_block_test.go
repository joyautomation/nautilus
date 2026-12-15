package writer

import (
	"fmt"
	"strings"
	"testing"
)

func coilBlockProg(rung string) string {
	return "PROGRAM Main\nVAR_EXTERNAL\n  go : BOOL;\n  bad : BOOL;\n  x : ARRAY [0..6] OF DINT;\nEND_VAR\nVAR\n  t : TON;\n  sc : SET_CLOCK;\nEND_VAR\nLD\nRUNG r0\n" + rung + "\nEND_LD\nEND_PROGRAM\n"
}

// A coil mid-rung or in a branch leg passes its power on in nautilus LD
// (decision #80), and the Logix writer writes it in place (it once
// vanished from the written rung, #1844, then was refused). Every way a
// ladder program reaches a controller lowers rungs through the same code:
// the whole project, an online rung or routine edit, the two-step
// download (skeleton, then the program), the code values the download
// plan compares, and a ladder FUNCTION_BLOCK (an Add-On Instruction). So
// each entry point writes the measured shapes (midrung_echo_test.go) and
// refuses, by name, the ones the writer cannot place.
func TestMidRungCoilAtEveryEntryPoint(t *testing.T) {
	setclock := "sc:SET_CLOCK(YEAR := x[0], MONTH := x[1], DAY := x[2], HOUR := x[3], MINUTE := x[4], SECOND := x[5], MICROSECOND := x[6])"
	written := map[string]string{
		"plain ahead of a block": "go ( bad ) t:TON(PT := T#1S)",
		"set ahead of a block":   "go ( S bad ) t:TON(PT := T#1S)",
		"reset ahead of a block": "go ( R bad ) t:TON(PT := T#1S)",
		"edge ahead of a block":  "go ( P bad ) t:TON(PT := T#1S)",
		"ahead of an SSV":        "go ( bad ) " + setclock,
		"ahead of a contact":     "go ( bad ) go ( bad )",
		"in a leg":               "[ go ( bad ) | bad ] ( go )",
		"in a nested leg":        "go [ [ go ( bad ) | bad ] go | bad ] ( go )",
		"output branch":          "go [ go ( bad ) | bad ( go ) ]",
	}
	refused := map[string]struct{ rung, rule, want string }{
		"helper reads the coil's tag":    {"go ( P bad ) +bad ( go )", ruleCoilPosition, "which the helper rung XIC(bad)OSR(rt_r0_bad_2,rt_r0_bad_2_Q) names"},
		"ahead of an AOI call":           {"go ( bad ) b:Blk(In := go)", ruleCoilPosition, "ahead of the Add-On Instruction call b:Blk"},
		"leg at the rail drives nothing": {"go ( bad ) [ go ( go ) | bad ]", ruleRail, "ends in bad, which drives nothing"},
	}
	block := `FUNCTION_BLOCK Blk
VAR_INPUT In : BOOL; END_VAR
VAR_OUTPUT Q : BOOL; M : BOOL; END_VAR
LD
  RUNG r0 In ( M ) In ( Q )
END_LD
END_FUNCTION_BLOCK
`
	blockCaller := "PROGRAM Main\nVAR_EXTERNAL go : BOOL; END_VAR\nVAR b : Blk; END_VAR\nLD\n  RUNG r0 go b:Blk()\nEND_LD\nEND_PROGRAM\n"
	prog := func(rung string) string {
		return strings.Replace(coilBlockProg(rung), "  sc : SET_CLOCK;\n", "  sc : SET_CLOCK;\n  b : Blk;\n", 1)
	}
	opts := Options{Controller: "Mini", Libs: []string{block}}
	entries := map[string]func(src string, o Options) ([]Diag, error){
		"Write":      func(s string, o Options) ([]Diag, error) { _, d, err := Write(s, o); return d, err },
		"Check":      func(s string, o Options) ([]Diag, error) { return Check(s, o.Libs...) },
		"WriteRungs": func(s string, o Options) ([]Diag, error) { _, d, err := WriteRungs(s, o); return d, err },
		"WriteRoutine": func(s string, o Options) ([]Diag, error) {
			_, d, err := WriteRoutine("p.ld", s, o)
			return d, err
		},
		"WriteSkeleton": func(s string, o Options) ([]Diag, error) {
			_, d, err := WriteSkeleton("p.ld", s, o)
			return d, err
		},
		"WriteProgramPartial": func(s string, o Options) ([]Diag, error) {
			_, d, err := WriteProgramPartial("p.ld", s, o)
			return d, err
		},
		"CodeValues": func(s string, o Options) ([]Diag, error) {
			_, err := CodeValues("p.ld", s, o)
			return nil, err
		},
	}
	for ename, entry := range entries {
		for rname, rung := range written {
			if diags, err := entry(prog(rung), opts); err != nil || len(diags) > 0 {
				t.Errorf("%s/%s: want it written, got diags %v err %v", ename, rname, diags, err)
			}
		}
		if diags, err := entry(blockCaller, opts); err != nil || len(diags) > 0 {
			t.Errorf("%s/in a ladder FUNCTION_BLOCK: want it written, got diags %v err %v", ename, diags, err)
		}
		for rname, r := range refused {
			diags, err := entry(prog(r.rung), opts)
			got := fmt.Sprint(diags)
			if err != nil {
				got += err.Error()
			}
			if !strings.Contains(got, r.rule) || !strings.Contains(got, r.want) {
				t.Errorf("%s/%s: want rule %s and %q, got diags %v err %v", ename, rname, r.rule, r.want, diags, err)
			}
		}
	}
	// What the whole-project write emits, rung for rung.
	for rung, want := range map[string]string{
		"go ( bad ) t:TON(PT := T#1S)":                "XIC(go)OTE(bad)TON(t,?,?);",
		"go ( P bad ) t:TON(PT := T#1S)":              "XIC(go)OSR(rt_r0_bad,bad)TON(t,?,?);",
		"go [ [ go ( bad ) | bad ] go | bad ] ( go )": "XIC(go)[[XIC(go) OTE(bad) ,XIC(bad) ] XIC(go) ,XIC(bad) ]OTE(go);",
		"go [ go ( bad ) | bad ( go ) ]":              "XIC(go)[XIC(go) OTE(bad) ,XIC(bad) OTE(go) ];",
	} {
		doc, diags, err := Write(prog(rung), opts)
		if err != nil || len(diags) > 0 {
			t.Fatalf("%s: %v %v", rung, err, diags)
		}
		if !strings.Contains(string(doc), want) {
			t.Errorf("%s: want %s in\n%s", rung, want, doc)
		}
	}
	doc, _, err := Write(blockCaller, opts)
	if err != nil || !strings.Contains(string(doc), "XIC(In)OTE(M)XIC(In)OTE(Q);") {
		t.Errorf("the block's rung is not written in place (%v):\n%s", err, doc)
	}
	// The trailing run is written as before.
	doc, diags, err := Write(coilBlockProg("go t:TON(PT := T#1S) ( bad ) ( S go )"), Options{Controller: "Mini"})
	if err != nil || len(diags) > 0 {
		t.Fatalf("trailing coils: %v %v", err, diags)
	}
	if !strings.Contains(string(doc), "[OTE(bad) ,OTL(go) ]") {
		t.Errorf("trailing coils not written as an output branch:\n%s", doc)
	}
}

// The SET_CLOCK fold needs to see its array: an undeclared one is refused by
// the fold itself, not by something earlier.
func TestSetClockFoldRefusesAnUndeclaredArray(t *testing.T) {
	src := coilBlockProg("sc:SET_CLOCK(YEAR := y[0], MONTH := y[1], DAY := y[2], HOUR := y[3], MINUTE := y[4], SECOND := y[5], MICROSECOND := y[6])")
	_, diags, err := Write(src, Options{Controller: "Mini"})
	if err != nil {
		t.Fatalf("want diagnostics, got error %v", err)
	}
	if got := fmt.Sprint(diags); !strings.Contains(got, "SET_CLOCK: y is not declared") {
		t.Errorf("want the fold's refusal, got %v", diags)
	}
}

// A SET_CLOCK inside a ladder Add-On Instruction, over the block's own local
// array (the shape an imported library block has), still folds to its SSV:
// the undeclared-array refusal must see the block's locals.
func TestSetClockInALadderBlockFoldsOverItsLocalArray(t *testing.T) {
	src := `FUNCTION_BLOCK Clk
VAR_INPUT Go : BOOL; END_VAR
VAR_OUTPUT Q : BOOL; END_VAR
VAR
  settime : ARRAY [0..6] OF DINT;
  setClock : SET_CLOCK;
END_VAR
LD
  RUNG r0
    Go setClock:SET_CLOCK(YEAR := settime[0], MONTH := settime[1], DAY := settime[2], HOUR := settime[3], MINUTE := settime[4], SECOND := settime[5], MICROSECOND := settime[6])
END_LD
END_FUNCTION_BLOCK
PROGRAM Main
VAR_EXTERNAL
  g : BOOL;
END_VAR
VAR c : Clk; END_VAR
LD
  RUNG r0
    g c:Clk()
END_LD
END_PROGRAM
`
	doc, diags, err := Write(src, Options{Controller: "C"})
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	if !strings.Contains(string(doc), "SSV(WallClockTime,,LocalDateTime,settime[0])") {
		t.Errorf("the block's SSV is missing from\n%s", doc)
	}
}

// A ladder block from a library, called from an ST program: the block body
// is still ladder, so its SET_CLOCK still folds (it was refused at the
// declaration because the ST caller's flag leaked into the block's scope).
func TestSetClockInALadderBlockCalledFromST(t *testing.T) {
	lib := `FUNCTION_BLOCK Clk
VAR_INPUT Go : BOOL; END_VAR
VAR
  settime : ARRAY [0..6] OF DINT;
  setClock : SET_CLOCK;
END_VAR
LD
  RUNG r0
    Go setClock:SET_CLOCK(YEAR := settime[0], MONTH := settime[1], DAY := settime[2], HOUR := settime[3], MINUTE := settime[4], SECOND := settime[5], MICROSECOND := settime[6])
END_LD
END_FUNCTION_BLOCK
`
	src := `PROGRAM Main
VAR_EXTERNAL
  g : BOOL;
END_VAR
VAR c : Clk; END_VAR
c(Go := g);
END_PROGRAM
`
	doc, diags, err := WriteProgram("p.st", src, Options{Controller: "C", Libs: []string{lib}})
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	if !strings.Contains(string(doc), "SSV(WallClockTime,,LocalDateTime,settime[0])") {
		t.Errorf("the block's SSV is missing from\n%s", doc)
	}
}

// A coil ahead of an Add-On Instruction call whose power leaves on its
// EnableOut is refused when the call also takes the rung's power on a
// pin of its own (it is not a bare call): the condition so far, coil
// included, would move onto the helper rung that sets the pin, a shape no
// controller has been measured on. A bare call (no free BOOL input) sets
// no helper, and the coil stays in place.
func TestCoilAheadOfAnEnableOutCallWithAPowerPin(t *testing.T) {
	lib := func(inputs string) string {
		return "FUNCTION_BLOCK Blk\nVAR_INPUT " + inputs + " END_VAR\nVAR_OUTPUT\n  (* @logix enable-out: true *)\n  ENO : BOOL;\n  Q : BOOL;\nEND_VAR\nLD\n  RUNG p ( ENO )\nEND_LD\nEND_FUNCTION_BLOCK\n"
	}
	prog := "PROGRAM Main\nVAR_EXTERNAL go : BOOL; bad : BOOL; END_VAR\nVAR b : Blk; END_VAR\nLD\n  RUNG r0 go ( bad ) b:Blk()\nEND_LD\nEND_PROGRAM\n"
	_, diags, err := Write(prog, Options{Controller: "C", Libs: []string{lib("Go : BOOL;")}})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, d := range diags {
		found = found || d.Rule == ruleCoilPosition && strings.Contains(d.Message, "ahead of the Add-On Instruction call b:Blk")
	}
	if !found {
		t.Errorf("want the coil-position refusal for a call with a power pin, got %v", diags)
	}
	if _, diags, err = Write(prog, Options{Controller: "C", Libs: []string{lib("")}}); err != nil || len(diags) > 0 {
		t.Errorf("a bare call, coil ahead: %v %v", diags, err)
	}
}
