package writer

import (
	"fmt"
	"strings"
	"testing"
)

const codeLD = `PROGRAM Main
VAR_EXTERNAL Go : BOOL; X : DINT; Y : BOOL; Dly : TIME; END_VAR
VAR
    lit   : TON;
    zero  : TON;
    cnt   : CTU;
    byVar : TON;
    arr   : ARRAY [0..2] OF TON;
    dyn   : ARRAY [0..1] OF TON;
    rd    : READ;
END_VAR
LD
  RUNG r0
    Go lit:TON(PT := T#2S) ( Y )
  RUNG r1
    Go zero:TON(PT := T#0S) ( Y )
  RUNG r2
    Go cnt:CTU(PV := 3) ( Y )
  RUNG r3
    Go byVar:TON(PT := Dly) ( Y )
  RUNG r4
    Go arr[2]:TON(PT := T#500MS) ( Y )
  RUNG r5
    Go dyn[X]:TON(PT := T#1S) ( Y )
  RUNG r6
    Go dyn[0]:TON(PT := T#3S) ( Y )
  RUNG r7
    Go rd:READ(ID := 'LINE2', VAR_1 := 'Remote', RD_1 := X) ( Y )
END_LD
END_PROGRAM
`

// The code values a ladder program puts in tag data: literal presets (a
// zero one too) and a READ's parameters; never a preset a MOVE sets.
func TestCodeValues(t *testing.T) {
	got, err := CodeValues("p.ld", codeLD, Options{Controller: "C", Channels: line2})
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, v := range got {
		lines = append(lines, fmt.Sprintf("%s %s%s.%s=%s", v.Kind, v.Tag, v.Element, v.Member, v.Value))
	}
	want := []string{
		"TIMER lit.PRE=2000",
		"TIMER zero.PRE=0",
		"COUNTER cnt.PRE=3",
		"TIMER arr[2].PRE=500",
		"MESSAGE rd.MessageType=CIP Data Table Read",
		"MESSAGE rd.RemoteElement=Remote",
		"MESSAGE rd.RequestedLength=1",
		"MESSAGE rd.ConnectedFlag=2",
		"MESSAGE rd.ConnectionPath=2, 192.0.2.12",
		"MESSAGE rd.LocalElement=X",
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Errorf("code values:\n%s\nwant:\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
	for _, v := range got {
		if v.Tag == "byVar" || v.Tag == "dyn" {
			t.Errorf("%s: a preset a MOVE sets is in the logic, not a code value", v.Tag)
		}
	}
}

// Structured Text writes a block's preset in the routine's text: no code
// value.
func TestCodeValuesST(t *testing.T) {
	src := "PROGRAM Main\nVAR_EXTERNAL Go : BOOL; Y : BOOL; END_VAR\nVAR t : TON; END_VAR\nt(IN := Go, PT := T#2S);\nY := t.Q;\nEND_PROGRAM\n"
	got, err := CodeValues("p.st", src, Options{Controller: "C"})
	if err != nil || len(got) != 0 {
		t.Errorf("ST code values = %v, %v; want none", got, err)
	}
}

// A block whose preset a MOVE writes (a variable, on two rungs) is the
// logic's: not a code value. (A literal on one call and a variable on
// another is refused: TestOnePresetPerBlock.)
func TestCodeValuesSkipABlockAMoveWrites(t *testing.T) {
	src := "PROGRAM Main\nVAR_EXTERNAL Go : BOOL; Y : BOOL; Dly : TIME; END_VAR\nVAR d : TON; e : TON; END_VAR\nLD\n  RUNG r0\n    Go d:TON(PT := Dly) ( Y )\n  RUNG r1\n    Go d:TON(PT := Dly) ( Y )\n  RUNG r2\n    Go e:TON(PT := T#1S) ( Y )\nEND_LD\nEND_PROGRAM\n"
	got, err := CodeValues("p.ld", src, Options{Controller: "C"})
	if err != nil || len(got) != 1 || got[0].Tag != "e" {
		t.Errorf("code values = %+v, %v; want e's preset only", got, err)
	}
}

// A literal preset in a ladder FUNCTION_BLOCK's body lives in the Add-On
// Instruction's definition (a local's DefaultData): a code value, named
// by the block.
func TestCodeValuesInABlockBody(t *testing.T) {
	src := `FUNCTION_BLOCK Delay
VAR_INPUT Go : BOOL; END_VAR
VAR_OUTPUT Q : BOOL; END_VAR
VAR t1 : TON; END_VAR
LD
  RUNG r0
    Go t1:TON(PT := T#5S) ( Q )
END_LD
END_FUNCTION_BLOCK

PROGRAM Main
VAR_EXTERNAL A : BOOL; B : BOOL; END_VAR
VAR dly : Delay; END_VAR
LD
  RUNG r0
    dly:Delay(Go := A, Q => B)
END_LD
END_PROGRAM
`
	got, err := CodeValues("p.ld", src, Options{Controller: "C"})
	if err != nil || len(got) != 1 || got[0].AOI != "Delay" || got[0].Tag != "t1" || got[0].Value != "5000" {
		t.Errorf("code values = %+v, %v; want Delay's local t1 at 5000", got, err)
	}
}

// A variable preset on one element of an array is that element's MOVE;
// the other elements' literal presets stay code values (the #1697
// re-check's case; a literal beside it on the same element is refused now).
func TestCodeValuesSkipOnlyTheMovedElement(t *testing.T) {
	src := "PROGRAM Main\nVAR_EXTERNAL Go : BOOL; Y : BOOL; Dly : TIME; END_VAR\nVAR arr : ARRAY [0..2] OF TON; END_VAR\nLD\n  RUNG r0\n    Go arr[1]:TON(PT := T#2S) ( Y )\n  RUNG r1\n    Go arr[2]:TON(PT := Dly) ( Y )\n  RUNG r3\n    Go arr[0]:TON(PT := Dly) ( Y )\nEND_LD\nEND_PROGRAM\n"
	got, err := CodeValues("p.ld", src, Options{Controller: "C"})
	if err != nil || len(got) != 1 || got[0].Tag != "arr" || got[0].Element != "[1]" || got[0].Value != "2000" {
		t.Errorf("code values = %+v, %v; want arr[1] at 2000 only", got, err)
	}
}
