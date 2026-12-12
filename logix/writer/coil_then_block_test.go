package writer

import (
	"fmt"
	"strings"
	"testing"
)

func coilBlockProg(rung string) string {
	return "PROGRAM Main\nVAR_EXTERNAL\n  go : BOOL;\n  bad : BOOL;\n  x : ARRAY [0..6] OF DINT;\nEND_VAR\nVAR\n  t : TON;\n  sc : SET_CLOCK;\nEND_VAR\nLD\nRUNG r0\n" + rung + "\nEND_LD\nEND_PROGRAM\n"
}

// nautilus LD keeps coils at the rung's right end, so a coil ahead of a
// block is refused by name; it used to vanish from the written rung with no
// diagnostic (#1844). The editor download and the online session skip the
// pre-write check, so this refusal is their guard.
func TestCoilAheadOfABlockIsRefused(t *testing.T) {
	setclock := "sc:SET_CLOCK(YEAR := x[0], MONTH := x[1], DAY := x[2], HOUR := x[3], MINUTE := x[4], SECOND := x[5], MICROSECOND := x[6])"
	cases := map[string]string{
		"plain": "go ( bad ) t:TON(PT := T#1S)",
		"set":   "go ( S bad ) t:TON(PT := T#1S)",
		"reset": "go ( R bad ) t:TON(PT := T#1S)",
		"edge":  "go ( P bad ) t:TON(PT := T#1S)",
		"ssv":   "go ( bad ) " + setclock,
	}
	for name, rung := range cases {
		_, diags, err := Write(coilBlockProg(rung), Options{Controller: "Mini"})
		if err != nil {
			t.Errorf("%s: want diagnostics, got error %v", name, err)
			continue
		}
		got := fmt.Sprint(diags)
		if !strings.Contains(got, ruleCoilPosition) || !strings.Contains(got, "coils must sit at the rung's right end") {
			t.Errorf("%s: want rule %s and its text, got %v", name, ruleCoilPosition, diags)
		}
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
