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

func preOfHas(diags []Diag, want string) bool {
	for _, d := range diags {
		if strings.Contains(d.Message, want) {
			return true
		}
	}
	return false
}

// The preset is in the tag's data, so it is no code value: the program
// decides nothing the data holds (a deploy would otherwise ask for a
// download whenever the live PRE moved).
func TestPreOfIsNoCodeValue(t *testing.T) {
	cv, err := CodeValues("p.ld", preOfProg, Options{Controller: "C"})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cv {
		if c.Tag == "t" {
			t.Errorf("t is a code value: %+v", c)
		}
	}
}

// A pre-of variable folds only while a box of its instance takes it as the
// preset; and the instance must be a declared timer or counter, one
// variable each. Everything else is refused by line, never written wrong.
func TestPreOfRefusals(t *testing.T) {
	rep := func(old, new string) string { return strings.Replace(preOfProg, old, new, 1) }
	cases := []struct{ name, src, want string }{
		{"box edited to a literal", rep("TO_TIME(t_PRE)", "T#3S"), "no box of t takes"},
		{"box edited to TO_TIME(ms)", rep("TO_TIME(t_PRE)", "TO_TIME(sp)"), "no box of t takes"},
		{"no such instance", rep("pre-of: t *", "pre-of: nosuch *"), "not a declared timer or counter"},
		{"a DINT", rep("pre-of: t *", "pre-of: sp *"), "not a declared timer or counter"},
		{"an array without an index", rep("t     : TON;", "t     : ARRAY[0..3] OF TON;"), "is an array"},
		{"an index out of bounds", rep("pre-of: t *", "pre-of: t[9] *"), "has no element"},
		{"two variables, one instance", rep("late  : BOOL;", "late  : BOOL;\n  (* @logix pre-of: t *)\n  t_P2  : DINT := 1;"), "already stands for"},
		{"a member of it", rep("GT(t_PRE, 20000)", "t_PRE.0"), "stands for the .PRE"},
		{"an index by it", strings.Replace(rep("GT(t_PRE, 20000)", "go { sp := arr[t_PRE] }"), "late  : BOOL;", "late  : BOOL;\n  arr   : ARRAY[0..9] OF DINT;", 1), "cannot index"},
		{"a non-integer init", rep(":= 5000;", ":= 5.5;"), "not an integer literal"},
	}
	for _, c := range cases {
		_, diags, _ := Write(c.src, Options{Controller: "C"})
		if !preOfHas(diags, c.want) {
			t.Errorf("%s: want a refusal %q; got %v", c.name, c.want, diags)
		}
	}
}

// An ST program takes no pre-of variable.
func TestPreOfInSTIsRefused(t *testing.T) {
	src := `PROGRAM Main
VAR
  t : TON;
  (* @logix pre-of: t *)
  t_PRE : DINT := 5000;
END_VAR
t(IN := TRUE, PT := TO_TIME(t_PRE));
END_PROGRAM
`
	_, diags, _ := WriteProgram("p.st", src, Options{Controller: "C"})
	if !preOfHas(diags, "ladder program") {
		t.Errorf("got %v", diags)
	}
}

// An element at a literal index: the variable's value is that element's PRE
// data, and the instance is written in its declared spelling.
func TestPreOfOnAnArrayElement(t *testing.T) {
	src := strings.Replace(strings.Replace(preOfProg, "t     : TON;", "Ts    : ARRAY[0..3] OF TON;", 1), "t_PRE", "e_PRE", -1)
	src = strings.NewReplacer("pre-of: t *", "pre-of: ts[2] *", "t:TON(", "Ts[2]:TON(", "TO_TIME(e_PRE)", "TO_TIME(e_PRE)", "MUL(sp,1000", "MUL(sp,1000").Replace(src)
	o, diags, err := Write(src, Options{Controller: "C"})
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	out := string(o)
	if !strings.Contains(out, "Ts[2].PRE") {
		t.Errorf("not spelled as declared:\n%s", out)
	}
	if !strings.Contains(out, `Index="[2]"`) || !strings.Contains(out, `Value="5000"`) {
		t.Errorf("element 2's PRE data is not 5000:\n%s", out)
	}
}

const preOfBlock = `FUNCTION_BLOCK Blk
VAR_INPUT go : BOOL; sp : DINT; END_VAR
VAR_OUTPUT q : BOOL; END_VAR
VAR
  t : TON;
  (* @logix pre-of: t *)
  t_PRE : DINT := 5000;
END_VAR
LD
  RUNG r0
    go { t_PRE := sp * 1000 } t:TON(PT := TO_TIME(t_PRE)) ( q )
END_LD
END_FUNCTION_BLOCK
`

const preOfCaller = `PROGRAM Main
VAR
  g : BOOL;
  x : DINT;
  o : BOOL;
  b : Blk;
END_VAR
LD
  RUNG r0
    b:Blk(go := g, sp := x, q => o)
END_LD
END_PROGRAM
`

// Inside an Add-On Instruction the same rules hold: the fold-back works, and
// a stale pragma (no box takes the variable) is refused.
func TestPreOfInAnAddOnInstruction(t *testing.T) {
	_, diags, err := Write(preOfCaller, Options{Controller: "C", Libs: []string{preOfBlock}})
	if err != nil || len(diags) > 0 {
		t.Fatalf("fold-back in a block: %v %v", err, diags)
	}
	stale := strings.Replace(preOfBlock, "TO_TIME(t_PRE)", "T#3S", 1)
	_, diags, _ = Write(preOfCaller, Options{Controller: "C", Libs: []string{stale}})
	if !preOfHas(diags, "no box of t takes") {
		t.Errorf("a stale pragma in a block: %v", diags)
	}
}

// Any box of the instance takes the variable: a second box on another
// preset would move the PRE the variable stands for.
func TestPreOfSecondBoxIsRefused(t *testing.T) {
	for _, second := range []string{"TO_TIME(sp)", "T#3S"} {
		src := strings.Replace(preOfProg, "GT(t_PRE, 20000) ( late )", "go t:TON(PT := "+second+") ( late )", 1)
		_, diags, _ := Write(src, Options{Controller: "C"})
		if !preOfHas(diags, "every box of it takes t_PRE") {
			t.Errorf("second box PT := %s: %v", second, diags)
		}
	}
	// Another element of an array is another block.
	ok := strings.NewReplacer("t     : TON;", "Ts    : ARRAY[0..3] OF TON;", "pre-of: t *", "pre-of: Ts[2] *", "t:TON(", "Ts[2]:TON(", "t_PRE", "e_PRE", "GT(e_PRE, 20000) ( late )", "go Ts[1]:TON(PT := T#3S) ( late )").Replace(preOfProg)
	if _, diags, _ := Write(ok, Options{Controller: "C"}); len(diags) > 0 {
		t.Errorf("a box of another element: %v", diags)
	}
}

// An index out of bounds on a real array is refused.
func TestPreOfIndexOutOfBounds(t *testing.T) {
	src := strings.NewReplacer("t     : TON;", "Ts    : ARRAY[0..3] OF TON;", "pre-of: t *", "pre-of: Ts[9] *", "t:TON(", "Ts[9]:TON(").Replace(preOfProg)
	_, diags, _ := Write(src, Options{Controller: "C"})
	if !preOfHas(diags, "has no element") {
		t.Errorf("Ts[9] on ARRAY[0..3]: %v", diags)
	}
}
