package writer

import (
	"strings"
	"testing"
)

// A block with a power pin and inputs of every scalar kind, each starting at
// a value that is not zero.
const unboundLib = `FUNCTION_BLOCK Hold
VAR_INPUT
  Run : BOOL;
  Auto : BOOL := TRUE;
  Count : DINT := 4;
  Level : REAL := 2.5;
  Wait : TIME := T#1500MS;
END_VAR
VAR_OUTPUT
  Q : BOOL;
  N : DINT;
END_VAR
Q := Run AND Auto;
N := Count;
END_FUNCTION_BLOCK
`

// An input a ladder call leaves out keeps its value in nautilus (IEC
// 61131-3), and Logix stores every operand of the call into its parameter
// on every scan. The operand is the instance's own parameter, never a 0
// the source does not say (#1977).
func TestUnboundInputKeepsItsValue(t *testing.T) {
	doc, diags, err := Write(`PROGRAM Main
VAR
  a : Hold;
  b : Hold := (Auto := FALSE, Count := 9, Level := 7.25, Wait := T#3S);
  c : Hold;
  Go : BOOL;
  Y : BOOL;
END_VAR
LD
  RUNG r_all (* every input left out, on the rail *)
    a:Hold() ( Y )
  RUNG r_cond (* under a condition, one input bound *)
    Go b:Hold(Level := 1.5) ( Y )
  RUNG r_zero (* a 0 and a FALSE the source says stay *)
    c:Hold(Auto := FALSE, Count := 0, Level := 0.0) ( Y )
END_LD
END_PROGRAM
`, Options{Controller: "C", Libs: []string{unboundLib}})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range diags {
		t.Error(d)
	}
	x := string(doc)
	for _, want := range []string{
		`Hold(a,1,a.Auto,a.Count,a.Level,a.Wait)`,
		`Hold(b,en_r_cond_b,b.Auto,b.Count,1.5,b.Wait)`,
		`Hold(c,1,0,0,0.0,c.Wait)`,
	} {
		if !strings.Contains(x, want) {
			t.Errorf("the L5X lacks %s", want)
		}
	}
	// What the operand stores back is the instance's initial value: the
	// parameter's, or the instance's own.
	for tag, want := range map[string][]string{
		"a": {`Name="Auto" DataType="BOOL" Value="1"`, `Name="Count" DataType="DINT" Radix="Decimal" Value="4"`, `Name="Level" DataType="REAL" Radix="Float" Value="2.5"`, `Name="Wait" DataType="DINT" Radix="Decimal" Value="1500"`},
		"b": {`Name="Auto" DataType="BOOL" Value="0"`, `Name="Count" DataType="DINT" Radix="Decimal" Value="9"`, `Name="Level" DataType="REAL" Radix="Float" Value="7.25"`, `Name="Wait" DataType="DINT" Radix="Decimal" Value="3000"`},
	} {
		_, el, ok := strings.Cut(x, `<Tag Name="`+tag+`" `)
		el, _, _ = strings.Cut(el, "</Tag>")
		for _, w := range want {
			if !ok || !strings.Contains(el, w) {
				t.Errorf("instance %s's data lacks %s", tag, w)
			}
		}
	}
}

// The same in a ladder block's body, which an Add-On Instruction's logic
// is; a declared EN takes the power, so every other BOOL is kept.
func TestUnboundInputInABlockBody(t *testing.T) {
	lib := `FUNCTION_BLOCK Gate
VAR_INPUT
  Arm : BOOL := TRUE;
  EN : BOOL;
  Count : DINT := 4;
END_VAR
VAR_OUTPUT
  Q : BOOL;
END_VAR
Q := EN AND Arm AND Count > 3;
END_FUNCTION_BLOCK
`
	outer := `FUNCTION_BLOCK Outer
VAR_INPUT
  In : BOOL;
END_VAR
VAR_OUTPUT
  Out : BOOL;
END_VAR
VAR
  g : Gate;
END_VAR
LD
  RUNG r (* the inner call leaves Arm and Count out *)
    In g:Gate() ( Out )
END_LD
END_FUNCTION_BLOCK
`
	doc, diags, err := Write(`PROGRAM Main
VAR
  o : Outer;
  Y : BOOL;
END_VAR
LD
  RUNG r (* runs the outer block *)
    o:Outer() ( Y )
END_LD
END_PROGRAM
`, Options{Controller: "C", Libs: []string{lib, outer}})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range diags {
		t.Error(d)
	}
	if want := `Gate(g,g.Arm,en_r_g,g.Count)`; !strings.Contains(string(doc), want) {
		t.Errorf("the L5X lacks %s", want)
	}
}
