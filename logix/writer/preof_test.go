package writer

import (
	"strings"
	"testing"
)

const preOfProg = `PROGRAM Main
VAR
  go    : BOOL;
  sp    : DINT;
  t     : TON;
  u     : TON;
  (* @logix pre-of: t *)
  t_PRE : DINT := 5000;
  late  : BOOL;
END_VAR
LD
  RUNG r0 (* the logic sets t's preset, then runs it *)
    go { t_PRE := sp * 1000 } t:TON(PT := TO_TIME(t_PRE)) ( late )
  RUNG r1 (* read it back *)
    GT(t_PRE, 20000) ( late )
END_LD
END_PROGRAM
`

// A variable marked @logix pre-of: t is t.PRE written back: no tag, no MOVE
// rung, every use spelled t.PRE, and the variable's value is the PRE in the
// tag's data (#700 fold-back).
func TestPreOfFoldsBack(t *testing.T) {
	o, diags, err := Write(preOfProg, Options{Controller: "C"})
	out := string(o)
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	for _, want := range []string{"MUL(sp,1000,t.PRE)TON(t,?,?)", "GT(t.PRE,20000)"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	for _, gone := range []string{"t_PRE", "MOVE("} {
		if strings.Contains(out, gone) {
			t.Errorf("%q written; the helper must fold back:\n%s", gone, out)
		}
	}
	if !strings.Contains(out, `<DataValueMember Name="PRE" DataType="DINT" Radix="Decimal" Value="5000"/>`) {
		t.Errorf("the variable's value is not t's PRE data:\n%s", out)
	}
}

// A pre-of variable feeding another block's preset has no exact form: refused
// by line, never written as a MOVE.
func TestPreOfOnAnotherBlockIsRefused(t *testing.T) {
	src := strings.Replace(preOfProg, "RUNG r1 (* read it back *)\n    GT(t_PRE, 20000) ( late )", "RUNG r1 (* another block on t's preset *)\n    go u:TON(PT := TO_TIME(t_PRE)) ( late )", 1)
	_, diags, _ := Write(src, Options{Controller: "C"})
	found := false
	for _, d := range diags {
		found = found || strings.Contains(d.Message, "stands for the .PRE of t")
	}
	if !found {
		t.Errorf("want a refusal naming t's .PRE; got %v", diags)
	}
}

// A pre-of variable that is not a DINT is refused.
func TestPreOfNeedsADint(t *testing.T) {
	src := strings.Replace(preOfProg, "t_PRE : DINT := 5000;", "t_PRE : REAL := 5000;", 1)
	_, diags, _ := Write(src, Options{Controller: "C"})
	if len(diags) == 0 {
		t.Errorf("a REAL pre-of variable was accepted")
	}
}
