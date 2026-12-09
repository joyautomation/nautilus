package st

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/ir"
)

// #1820: a FUNCTION_BLOCK's VAR_INPUT/VAR_OUTPUT initializer names a VAR
// CONSTANT declared ahead of it; the slots stay in AllSlots order and the
// block runs with its members in the right places.
func TestFBInitializerNamesConstantAhead(t *testing.T) {
	src := `
FUNCTION_BLOCK Blk
VAR a : DINT := 100; END_VAR
VAR CONSTANT K : DINT := 3; END_VAR
VAR_INPUT p : DINT := K * 2; END_VAR
VAR_OUTPUT q : DINT := K + 1; END_VAR
VAR_INPUT r : DINT := 5; END_VAR
VAR b : DINT := K; END_VAR
q := q + p + r + a + b;
END_FUNCTION_BLOCK
PROGRAM P
VAR_EXTERNAL O : DINT; P1 : DINT; END_VAR
VAR x : Blk; END_VAR
x(r := 10);
O := x.q;
P1 := x.p;
END_PROGRAM`
	prog, err := Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	low, err := Lower(prog)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, def := range low.UserFBs {
		if def.Name == "Blk" {
			for _, s := range def.AllSlots() {
				names = append(names, s.Name)
			}
			for i, s := range def.Body.Slots {
				if i < len(names) && s.Name != names[i] {
					t.Errorf("body slot %d is %s, AllSlots has %s", i, s.Name, names[i])
				}
			}
		}
	}
	if got := strings.Join(names, ","); got != "p,r,q,a,K,b" {
		t.Errorf("slots = %s, want p,r,q,a,K,b", got)
	}
	h, _, _ := scanN(t, src, 1, map[string]ir.Value{"O": ir.IntVal(0), "P1": ir.IntVal(0)})
	// q = 4 + p 6 + r 10 + a 100 + b 3 = 123
	if h.globals["O"].I != 123 || h.globals["P1"].I != 6 {
		t.Errorf("O=%d P1=%d, want 123 and 6", h.globals["O"].I, h.globals["P1"].I)
	}
}

// #1820: IEC lets a declaration name only a constant declared ahead of it.
func TestFBInitializerConstantDeclaredAfterRefused(t *testing.T) {
	prog, err := Parse(`
FUNCTION_BLOCK Blk
VAR_INPUT p : DINT := K * 2; END_VAR
VAR CONSTANT K : DINT := 3; END_VAR
END_FUNCTION_BLOCK
`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Lower(prog); err == nil || !strings.Contains(err.Error(), `"K"`) {
		t.Fatalf("want undeclared K, got %v", err)
	}
}
