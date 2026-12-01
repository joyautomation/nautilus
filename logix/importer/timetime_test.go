package importer

import (
	"strings"
	"testing"
)

// Arithmetic into a timer's TIME member converts through the type the
// arithmetic computes in: ADD(t.ACC, 1.5, t.ACC) is REAL, so REAL_TO_TIME;
// an integer sum stays DINT_TO_TIME (#1568: both said DINT_TO_TIME).
func TestTimerArithmeticConvertsThroughItsType(t *testing.T) {
	doc := miniL5X([]string{"t:TIMER=1000", "a:BOOL"},
		"XIC(a)ADD(t.ACC,1.5,t.ACC);",
		"XIC(a)ADD(t.ACC,2,t.ACC);",
	)
	p := mustImport(t, doc)
	src := string(p.Files["Main.ld"])
	if !strings.Contains(src, "REAL_TO_TIME(") {
		t.Errorf("ADD(t.ACC,1.5,t.ACC) is REAL arithmetic; want REAL_TO_TIME in\n%s", src)
	}
	if !strings.Contains(src, "DINT_TO_TIME(") {
		t.Errorf("ADD(t.ACC,2,t.ACC) is DINT arithmetic; want DINT_TO_TIME in\n%s", src)
	}
}
