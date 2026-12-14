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
// (decision #80); the Logix writer does not write one yet, so it is
// refused by name, never dropped from the written rung (it used to vanish,
// #1844). Every way a ladder program reaches a controller lowers rungs
// through the same guard: the whole project, an online rung or routine
// edit, the two-step download (skeleton, then the program), and the code
// values the download plan compares. A ladder FUNCTION_BLOCK (an Add-On
// Instruction) is lowered the same way.
func TestMidRungCoilIsRefusedAtEveryEntryPoint(t *testing.T) {
	setclock := "sc:SET_CLOCK(YEAR := x[0], MONTH := x[1], DAY := x[2], HOUR := x[3], MINUTE := x[4], SECOND := x[5], MICROSECOND := x[6])"
	rungs := map[string]string{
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
	block := `FUNCTION_BLOCK Blk
VAR_INPUT In : BOOL; END_VAR
VAR_OUTPUT Q : BOOL; M : BOOL; END_VAR
LD
  RUNG r0 In ( M ) In ( Q )
END_LD
END_FUNCTION_BLOCK
`
	blockCaller := "PROGRAM Main\nVAR_EXTERNAL go : BOOL; END_VAR\nVAR b : Blk; END_VAR\nLD\n  RUNG r0 go b:Blk()\nEND_LD\nEND_PROGRAM\n"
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
	refused := func(t *testing.T, what string, diags []Diag, err error) {
		t.Helper()
		got := fmt.Sprint(diags)
		if err != nil {
			got += err.Error()
		}
		if !strings.Contains(got, ruleCoilPosition) || !strings.Contains(got, "is a coil mid-rung") {
			t.Errorf("%s: want rule %s naming the coil, got diags %v err %v", what, ruleCoilPosition, diags, err)
		}
	}
	for ename, entry := range entries {
		for rname, rung := range rungs {
			diags, err := entry(coilBlockProg(rung), Options{Controller: "Mini"})
			refused(t, ename+"/"+rname, diags, err)
		}
		diags, err := entry(blockCaller, Options{Controller: "Mini", Libs: []string{block}})
		refused(t, ename+"/in a ladder FUNCTION_BLOCK", diags, err)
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
