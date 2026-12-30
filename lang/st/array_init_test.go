package st

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/ir"
)

func render(v ir.Value) string {
	join := func(vs []ir.Value) string {
		out := make([]string, len(vs))
		for i, e := range vs {
			out[i] = render(e)
		}
		return strings.Join(out, " ")
	}
	switch v.Kind {
	case ir.TypeArray:
		return "[" + join(v.Arr) + "]"
	case ir.TypeStruct:
		return "(" + join(v.Fld) + ")"
	case ir.TypeReal:
		return fmt.Sprintf("%.1f", v.F)
	case ir.TypeString:
		return v.S
	case ir.TypeBool:
		return fmt.Sprint(v.B)
	}
	return fmt.Sprint(v.I)
}

const arrayTypes = `TYPE
  P : STRUCT k : INT := 4; on : BOOL; END_STRUCT;
  H : STRUCT a : ARRAY[0..2] OF INT := [1, 2, 3]; END_STRUCT;
  Mode : (Idle, Run);
END_TYPE
`

// Each place a variable is declared starts at its `[...]` value.
func TestArrayInitialValues(t *testing.T) {
	for _, c := range []struct{ name, decl, want string }{
		{"full", "v : ARRAY[1..3] OF INT := [1, -2, 3];", "[1 -2 3]"},
		{"short", "v : ARRAY[1..3] OF INT := [1];", "[1 0 0]"},
		{"repeat", "v : ARRAY[1..5] OF INT := [3(7), 1];", "[7 7 7 1 0]"},
		{"repeat group", "v : ARRAY[1..5] OF INT := [2(1, 2), 9];", "[1 2 1 2 9]"},
		{"trailing comma", "v : ARRAY[1..2] OF INT := [1, 2,];", "[1 2]"},
		{"int to real", "v : ARRAY[1..2] OF REAL := [1, 2.5];", "[1.0 2.5]"},
		{"strings", "v : ARRAY[1..2] OF STRING := ['a', 'b'];", "[a b]"},
		{"enum", "v : ARRAY[1..2] OF Mode := [Run];", "[1 0]"},
		{"nested", "v : ARRAY[1..2] OF ARRAY[1..2] OF INT := [[1, 2], [3]];", "[[1 2] [3 0]]"},
		{"flat rows", "v : ARRAY[1..2, 1..3] OF INT := [1, 2, 3, 4];", "[[1 2 3] [4 0 0]]"},
		{"repeat over rows", "v : ARRAY[1..2, 1..2] OF INT := [1, 3(5)];", "[[1 5] [5 5]]"},
		{"nested rows", "v : ARRAY[1..2, 1..2] OF INT := [[1], [2, 3]];", "[[1 0] [2 3]]"},
		{"repeated row", "v : ARRAY[1..2, 1..2] OF INT := [2([8, 9])];", "[[8 9] [8 9]]"},
		{"structs keep defaults", "v : ARRAY[1..3] OF P := [(on := TRUE), (k := 9)];", "[(4 true) (9 false) (4 false)]"},
		{"repeated struct", "v : ARRAY[1..2] OF P := [2((k := 1))];", "[(1 false) (1 false)]"},
		{"member default", "v : H;", "([1 2 3])"},
		{"member override", "v : H := (a := [9]);", "([9 0 0])"},
	} {
		for _, sec := range []string{"VAR", "VAR_TEMP"} {
			prog := mustLowerArray(t, c.name, arrayTypes+"PROGRAM T\n"+sec+"\n"+c.decl+"\nEND_VAR\nEND_PROGRAM")
			if prog == nil {
				continue
			}
			v := prog.Slots[0].Init
			if v.Kind == ir.TypeVoid {
				v = ir.Zero(prog.Slots[0].Type)
			}
			if got := render(v); got != c.want {
				t.Errorf("%s in %s: %s, want %s", c.name, sec, got, c.want)
			}
		}
		// A block's instance starts there too; a function's frame takes
		// the same value or the lowering fails.
		block := mustLowerArray(t, c.name+" block", arrayTypes+"FUNCTION_BLOCK B\nVAR\n"+c.decl+"\nEND_VAR\nEND_FUNCTION_BLOCK\nPROGRAM T\nVAR b : B; END_VAR\nb();\nEND_PROGRAM")
		if block != nil {
			if got := render(ir.NewFBInstance(block.Slots[0].Type.FB).Slots[0]); got != c.want {
				t.Errorf("%s in a block: %s, want %s", c.name, got, c.want)
			}
		}
		mustLowerArray(t, c.name+" function", arrayTypes+"FUNCTION F : INT\nVAR\n"+c.decl+"\nEND_VAR\nF := 0;\nEND_FUNCTION\nPROGRAM T\nVAR n : INT; END_VAR\nn := F();\nEND_PROGRAM")
	}
}

func mustLowerArray(t *testing.T, name, src string) *ir.Program {
	t.Helper()
	prog, err := Parse(src)
	if err == nil {
		var p *ir.Program
		if p, err = Lower(prog); err == nil {
			return p
		}
	}
	t.Errorf("%s: %v", name, err)
	return nil
}

func TestArrayInitialValueRefused(t *testing.T) {
	for _, c := range []struct{ decl, want string }{
		{"v : ARRAY[1..2] OF INT := [1, 2, 3];", "more than the 2 elements"},
		{"v : ARRAY[1..2] OF INT := [3(0)];", "more than the 2 elements"},
		{"v : ARRAY[1..2] OF INT := [1000000000000(0)];", "more than the 2 elements"},
		{"v : ARRAY[1..4] OF INT := [9223372036854775807(1, 2)];", "more than the 4 elements"},
		{"v : ARRAY[1..2] OF INT := [0(1)];", "a repeat count is a whole number of 1 or more"},
		{"v : ARRAY[1..2] OF INT := [2()];", "unexpected token"},
		{"v : ARRAY[1..2] OF INT := [];", "unexpected token"},
		{"v : ARRAY[1..2] OF INT := [1, 40000];", "does not fit INT"},
		{"v : ARRAY[1..2] OF INT := [TRUE];", "cannot initialise"},
		{"v : ARRAY[1..2] OF REAL := ['a'];", "REAL"},
		{"v : ARRAY[1..2, 1..2] OF INT := [1, [2]];", "cannot initialise"},
		{"v : INT := [1];", "a [...] initial value is for an array"},
		{"v : ARRAY[1..2] OF TON := [(PT := T#1S)];", "array of function-block instances"},
	} {
		prog, err := Parse("PROGRAM T\nVAR\n" + c.decl + "\nEND_VAR\nEND_PROGRAM")
		if err == nil {
			_, err = Lower(prog)
		}
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.decl, err, c.want)
		}
	}
	prog, err := Parse("PROGRAM T\nVAR CONSTANT N : INT := 2; END_VAR\nVAR v : ARRAY[1..2] OF INT := [N(0)]; END_VAR\nEND_PROGRAM")
	if err == nil {
		_, err = Lower(prog)
	}
	if err == nil || !strings.Contains(err.Error(), "a repeat count is written as a number") {
		t.Errorf("a constant as a count: %v", err)
	}
}

// A function's frame starts at the value on every call.
func TestArrayInitialValueInAFunction(t *testing.T) {
	p := mustLowerArray(t, "function", "FUNCTION F : INT\nVAR v : ARRAY[1..2] OF INT := [4, 5]; END_VAR\nF := v[2];\nv[2] := 0;\nEND_FUNCTION\nPROGRAM T\nVAR n : INT; END_VAR\nn := F();\nEND_PROGRAM")
	if p == nil {
		return
	}
	frame := ir.NewFrame(p)
	for range 2 {
		if err := ir.Run(p, frame, nil); err != nil {
			t.Fatal(err)
		}
		if got := frame.Slots[0].I; got != 5 {
			t.Errorf("n = %d, want 5", got)
		}
	}
}

// Putting a VAR_TEMP array back to its value costs no allocation.
func TestArrayTempResetDoesNotAllocate(t *testing.T) {
	p := mustLowerArray(t, "temp", arrayTypes+"PROGRAM T\nVAR_TEMP v : ARRAY[1..20] OF P := [20((k := 2))]; n : ARRAY[1..20] OF INT := [20(1)]; END_VAR\nv[1].k := 0;\nEND_PROGRAM")
	if p == nil {
		return
	}
	frame := ir.NewFrame(p)
	run := func() {
		if err := ir.Run(p, frame, nil); err != nil {
			t.Fatal(err)
		}
	}
	run()
	base := testing.AllocsPerRun(50, run)
	plain := mustLowerArray(t, "plain", arrayTypes+"PROGRAM T\nVAR_TEMP v : ARRAY[1..20] OF P; n : ARRAY[1..20] OF INT; END_VAR\nv[1].k := 0;\nEND_PROGRAM")
	pf := ir.NewFrame(plain)
	want := testing.AllocsPerRun(50, func() { _ = ir.Run(plain, pf, nil) })
	if base > want {
		t.Errorf("%v allocations a scan with initial values, %v without", base, want)
	}
	if got := render(frame.Slots[0].Arr[0]); got != "(0 false)" {
		t.Errorf("after a scan: %s", got)
	}
}

// Every scan reads a VAR_TEMP aggregate at its value, whatever the last
// scan wrote into it: elements, members, and arrays inside either.
func TestArrayTempStartsEveryScanAtItsValue(t *testing.T) {
	p := mustLowerArray(t, "temp", arrayTypes+`PROGRAM T
VAR a, b, c, d, e, f : INT; END_VAR
VAR_TEMP
  v : ARRAY[1..2] OF INT := [10, 20];
  s : ARRAY[1..2] OF P := [2((k := 2))];
  r : ARRAY[1..2] OF ARRAY[1..2] OF INT := [[5]];
  h : H;
  z : ARRAY[1..2] OF P;
END_VAR
a := v[2];
b := s[2].k;
c := r[1][1];
d := h.a[2];
e := z[2].k;
IF z[2].on THEN f := 1; ELSE f := 0; END_IF;
v[2] := 99;
s[2].k := 99;
r[1][1] := 99;
h.a[2] := 99;
z[2].k := 99;
z[2].on := TRUE;
END_PROGRAM`)
	if p == nil {
		return
	}
	frame := ir.NewFrame(p)
	for scan := 1; scan <= 3; scan++ {
		if err := ir.Run(p, frame, nil); err != nil {
			t.Fatal(err)
		}
		var got []int64
		for _, v := range frame.Slots[:6] {
			got = append(got, v.I)
		}
		if want := []int64{20, 2, 5, 3, 4, 0}; !slices.Equal(got, want) {
			t.Errorf("scan %d read %v, want %v", scan, got, want)
		}
	}
}

// A list of member lists waits for what it names: a TYPE declared later,
// and a block declared after the one whose variable it is.
func TestArrayInitialValueNamesLaterDeclarations(t *testing.T) {
	p := mustLowerArray(t, "later type", "TYPE\n H : STRUCT a : ARRAY[1..2] OF Q := [(k := 7)]; END_STRUCT;\n Q : STRUCT k : INT; END_STRUCT;\nEND_TYPE\nPROGRAM T\nVAR h : H; END_VAR\nEND_PROGRAM")
	if p != nil {
		if got := render(ir.Zero(p.Slots[0].Type)); got != "([(7) (0)])" {
			t.Errorf("later type: %s", got)
		}
	}
	p = mustLowerArray(t, "later block", "TYPE W : STRUCT c : C; END_STRUCT; END_TYPE\nFUNCTION_BLOCK Outer\nVAR w : ARRAY[1..1] OF W := [(c := (n := 3))]; END_VAR\nEND_FUNCTION_BLOCK\nFUNCTION_BLOCK C\nVAR_INPUT n : INT; END_VAR\nEND_FUNCTION_BLOCK\nPROGRAM T\nVAR o : Outer; END_VAR\no();\nEND_PROGRAM")
	if p != nil {
		w := ir.NewFBInstance(p.Slots[0].Type.FB).Slots[0]
		if got := w.Arr[0].Fld[0].FB.Slots[0].I; got != 3 {
			t.Errorf("later block: n = %d, want 3", got)
		}
	}
}
