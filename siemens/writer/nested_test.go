package writer

import (
	"fmt"
	"strings"
	"testing"
)

// nestLEFT is n LEFTs around a STRING: n calls deep.
func nestLEFT(n int, inner string) string {
	for range n {
		inner = "LEFT(IN := " + inner + ", L := 5)"
	}
	return inner
}

// #1374: no statement the writer writes nests calls past TIA's 7, however
// deep the program does. Up to 7 is written as it is.
func TestNestedCallsAreHoistedPastSeven(t *testing.T) {
	for _, n := range []int{7, 8, 9, 14} {
		body := fmt.Sprintf("Msg := %s;\n", nestLEFT(n, "Msg"))
		src, diags, _ := writeMain(t, body)
		if len(diags) > 0 {
			t.Fatalf("n=%d: %v", n, diags)
		}
		for _, l := range strings.Split(src, "\n") {
			if d := textCallDepth(l); d > maxCallNest {
				t.Errorf("n=%d: depth %d in %q", n, d, l)
			}
		}
		temps := strings.Count(src, "naut_nc")
		if (n <= maxCallNest) != (temps == 0) {
			t.Errorf("n=%d: %d mentions of naut_nc", n, temps)
		}
	}
}

// The temps are assigned innermost first, ahead of the statement.
func TestNestedCallsKeepEvaluationOrder(t *testing.T) {
	body := fmt.Sprintf("Msg := CONCAT(%s, %s);\n", nestLEFT(8, "'a'"), nestLEFT(8, "'b'"))
	src, diags, _ := writeMain(t, body)
	if len(diags) > 0 {
		t.Fatal(diags)
	}
	a, b := strings.Index(src, "'a'"), strings.Index(src, "'b'")
	if a < 0 || b < 0 || a > b {
		t.Fatalf("the first operand must be computed before the second:\n%s", src)
	}
	if !strings.Contains(src, "naut_nc1 :=") || !strings.Contains(src, "naut_nc2 :=") {
		t.Fatalf("temps missing:\n%s", src)
	}
}

// An ELSIF condition is evaluated only when the ones before are FALSE:
// its temps go in the ELSE.
func TestNestedCallsInElsif(t *testing.T) {
	body := fmt.Sprintf("IF Go THEN Msg := 'x'; ELSIF LEN(%s) > 1 THEN Msg := 'y'; END_IF;\n", nestLEFT(8, "Msg"))
	src, diags, _ := writeMain(t, body)
	if len(diags) > 0 {
		t.Fatal(diags)
	}
	i, j := strings.Index(src, "ELSE"), strings.Index(src, "naut_nc1 :=")
	if i < 0 || j < i {
		t.Fatalf("the hoist must be inside the ELSE:\n%s", src)
	}
}

// On the right of AND the call may not run on TIA: refused by line.
func TestNestedCallsUnderAndAreRefused(t *testing.T) {
	body := fmt.Sprintf("Go := Go AND LEN(%s) > 1;\n", nestLEFT(8, "Msg"))
	_, diags, _ := writeMain(t, body)
	if len(diags) == 0 || !strings.Contains(diags[0].Message, "right of AND") || !strings.Contains(diags[0].Message, "into a variable first") {
		t.Fatalf("diags = %v", diags)
	}
	// On the left it runs every time: hoisted.
	body = fmt.Sprintf("Go := LEN(%s) > 1 AND Go;\n", nestLEFT(8, "Msg"))
	if _, diags, _ := writeMain(t, body); len(diags) > 0 {
		t.Fatal(diags)
	}
}
