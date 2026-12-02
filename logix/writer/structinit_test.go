package writer

import (
	"strings"
	"testing"
)

// A structured initializer (`t : TON := (PT := T#5S)`) has no Logix form
// in the ST writer yet: it is refused by name, never dropped so the tag
// starts at zero on the controller where nautilus starts it set.
func TestWriteSTRefusesStructuredInitializers(t *testing.T) {
	src := `PROGRAM P
VAR_EXTERNAL Go : BOOL; Done : BOOL; END_VAR
VAR t : TON := (PT := T#5S); END_VAR
t(IN := Go);
Done := t.Q;
END_PROGRAM`
	_, diags, err := WriteST(src, Options{Controller: "C"})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, d := range diags {
		if d.Rule == ruleInit && strings.Contains(d.Message, "t: a structured initial value") {
			found = true
		}
	}
	if !found {
		t.Errorf("diags = %v, want a logix/init refusal for t", diags)
	}
}

// Re-check of #1655 (S2): a structured initializer inside a FUNCTION_BLOCK
// (an AOI's local or parameter) is refused too, never dropped.
func TestWriteSTRefusesStructuredInitializersInABlock(t *testing.T) {
	lib := `FUNCTION_BLOCK Gate
VAR_INPUT Go : BOOL; END_VAR
VAR_OUTPUT Done : BOOL; END_VAR
VAR c : CTU := (PV := 2); END_VAR
c(CU := Go);
Done := c.Q;
END_FUNCTION_BLOCK`
	src := `PROGRAM P
VAR_EXTERNAL Go : BOOL; Done : BOOL; END_VAR
VAR g : Gate; END_VAR
g(Go := Go);
Done := g.Done;
END_PROGRAM`
	_, diags, err := WriteST(src, Options{Controller: "C", Libs: []string{lib}})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, d := range diags {
		if d.Rule == ruleInit && strings.Contains(d.Message, "block Gate: c: a structured initial value") {
			found = true
		}
	}
	if !found {
		t.Errorf("diags = %v, want a logix/init refusal for Gate's c", diags)
	}
}
