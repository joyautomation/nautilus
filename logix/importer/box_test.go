package importer

import (
	"regexp"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/writer"
)

// Every data box goes back as the instruction it was. What an assignment
// looks like does not say: ADD(a,b,d) and CPT(d,a + b) are the same
// `{ d := a + b }`, and so are CLR(n), CPT(n,0) and MOVE(0,n).
var boxTags = []string{"a:BOOL", "n:DINT", "m:DINT", "i:INT", "r:REAL", "q:REAL", "d:REAL", "t:TIMER", "c:COUNTER"}

// boxRungs are in the writer's own spelling (spaces around an operator).
var boxRungs = []string{
	"XIC(a)CPT(d,r + q);", "XIC(a)ADD(r,q,d);",
	"XIC(a)CPT(d,r - q);", "XIC(a)SUB(r,q,d);",
	"XIC(a)CPT(d,r * q);", "XIC(a)MUL(r,q,d);",
	"XIC(a)CPT(d,r / q);", "XIC(a)DIV(r,q,d);",
	"XIC(a)CPT(d,r);", "XIC(a)MOVE(r,d);",
	"XIC(a)CPT(d,2.0);", "XIC(a)MOVE(2.0,d);",
	"XIC(a)CPT(d,ABS(r));", "XIC(a)ABS(r,d);",
	"XIC(a)CPT(n,0);", "XIC(a)CLR(n);", "XIC(a)MOVE(0,n);",
	"XIC(a)CPT(d,0.0);", "XIC(a)CLR(d);", "XIC(a)MOVE(0.0,d);",
	"XIC(a)CPT(d,-r);", "XIC(a)NEG(r,d);",
	"XIC(a)CPT(n,m MOD 3);", "XIC(a)MOD(m,3,n);",
	// The conversion the box makes as it stores, or of an operand.
	"XIC(a)CPT(n,r * q);", "XIC(a)MUL(r,q,n);", "XIC(a)CPT(i,n);", "XIC(a)MOVE(n,i);", "XIC(a)NEG(n,i);", "XIC(a)MOD(n,m,i);",
	"XIC(a)CPT(d,n + r);", "XIC(a)ADD(n,r,d);", "XIC(a)CPT(d,n);", "XIC(a)NEG(n,d);",
	"XIC(a)CPT(n,t.ACC + 1);", "XIC(a)ADD(t.ACC,1,n);", "XIC(a)CPT(n,t.ACC);", "XIC(a)MOVE(t.ACC,n);", "XIC(a)NEG(t.ACC,n);", "XIC(a)MOD(t.ACC,m,n);",
	// More than one operation is a CPT and nothing else.
	"XIC(a)CPT(d,(r + q) + 1.0);", "XIC(a)CPT(n,(n MOD 3) + 1);", "XIC(a)CPT(d,SQR(r));", "XIC(a)CPT(d,r ** q);",
	// A branch, and more than one box in a row.
	"XIC(a)[CPT(d,r + q) ,ADD(r,q,d) ];", "XIC(a)CPT(d,r + q)CLR(n)ADD(r,q,d)NEG(m,n);",
}

func TestDataBoxesGoBackAsTheInstructionTheyWere(t *testing.T) {
	p := mustImport(t, miniL5X(boxTags, boxRungs...))
	src := string(p.Files["Main.ld"])
	if len(p.RoutineResults) != 1 || !p.RoutineResults[0].Complete {
		t.Fatalf("not every rung came across:\n%s", src)
	}
	got := rungTexts(writeBackL5X(t, p), "Main", "MainRoutine")
	if len(got) != len(boxRungs) {
		t.Fatalf("%d rungs written back, want %d", len(got), len(boxRungs))
	}
	for i, want := range boxRungs {
		if got[i] != want {
			t.Errorf("rung %d written back as %s, want %s", i, got[i], want)
		}
	}
}

// A preset a rung writes is a constant the writer spells itself; its box
// stays the one it was all the same.
func TestPresetBoxesGoBackAsTheInstructionTheyWere(t *testing.T) {
	rungs := []string{
		"XIC(a)CPT(t.PRE,5000);", "XIC(a)MOVE(5000,t.PRE);", "XIC(a)CLR(t.PRE);", "XIC(a)MOVE(0,t.PRE);",
		"XIC(a)CPT(c.PRE,5);", "XIC(a)MOVE(5,c.PRE);", "XIC(a)CLR(c.PRE);", "XIC(a)CPT(t.PRE,n);", "XIC(a)MOVE(n,t.PRE);",
		"XIC(a)TON(t,?,?);", "XIC(a)CTU(c,?,?);",
	}
	p := mustImport(t, miniL5X(boxTags, rungs...))
	for i, got := range rungTexts(writeBackL5X(t, p), "Main", "MainRoutine") {
		if got != rungs[i] {
			t.Errorf("rung %d written back as %s, want %s", i, got, rungs[i])
		}
	}
}

// The same for a timer and a counter no block of the project runs, whose
// preset is written as the member itself.
func TestPresetBoxesOfATimerNothingRuns(t *testing.T) {
	rungs := []string{
		"XIC(a)CPT(t.PRE,5000);", "XIC(a)MOVE(5000,t.PRE);", "XIC(a)CLR(t.PRE);", "XIC(a)MOVE(0,t.PRE);",
		"XIC(a)CPT(c.PRE,5);", "XIC(a)MOVE(5,c.PRE);", "XIC(a)CLR(c.PRE);", "XIC(a)CPT(t.PRE,n);", "XIC(a)MOVE(n,t.PRE);",
	}
	p := mustImport(t, miniL5X(boxTags, rungs...))
	for i, got := range rungTexts(writeBackL5X(t, p), "Main", "MainRoutine") {
		if got != rungs[i] {
			t.Errorf("rung %d written back as %s, want %s", i, got, rungs[i])
		}
	}
}

// The import marks only the box the writer would not pick itself.
func TestDataBoxMarkOnlyWhereTheShapeNamesAnother(t *testing.T) {
	for rung, want := range map[string]string{
		"CPT(d,r+q);": "{ d := r + q (* @logix CPT *) }", "ADD(r,q,d);": "{ d := r + q }",
		"CLR(n);": "{ n := 0 (* @logix CLR *) }", "MOVE(0,n);": "{ n := 0 }",
		"NEG(m,n);": "{ n := -m (* @logix NEG *) }", "CPT(n,-m);": "{ n := -m }",
		"MOD(m,3,n);": "{ n := m MOD 3 (* @logix MOD *) }", "CPT(n,m MOD 3);": "{ n := m MOD 3 }",
		"CPT(d,r+q+1.0);": "{ d := r + q + 1.0 }", "MUL(r,q,n);": "{ n := REAL_TO_DINT(r * q) }",
		// The writer gives SQR and XPY back as a CPT (named SQRT and EXPT
		// from Logix Designer v36 on): the self-check keeps the rung.
		"SQR(r,d);": "reason: 'self-check: rung 0 comes back as CPT(d,SQR(r))' *)", "XPY(r,q,d);": "reason: 'self-check: rung 0 comes back as CPT(d,r ** q)' *)",
	} {
		src := string(mustImport(t, miniL5X(boxTags, rung)).Files["Main.ld"])
		if !strings.Contains(src, want+"\n") {
			t.Errorf("%s: no %s in\n%s", rung, want, src)
		}
	}
}

// A project imported before there were marks holds none, and is written as
// it always was.
func TestDataBoxesWithoutMarksAreWrittenByShape(t *testing.T) {
	p := mustImport(t, miniL5X(boxTags, "CPT(d,r+q);", "CLR(n);", "NEG(m,n);", "MOD(m,3,n);"))
	src := regexp.MustCompile(` \(\* @logix [A-Z]+ \*\)`).ReplaceAllString(string(p.Files["Main.ld"]), "")
	wantBoxes(t, src, "ADD(r,q,d);", "MOVE(0,n);", "CPT(n,-m);", "CPT(n,m MOD 3);")
}

// An edit the marked box cannot state is written by its shape; one it can
// state keeps the box.
func TestDataBoxMarkAfterAnEdit(t *testing.T) {
	p := mustImport(t, miniL5X(boxTags, "CPT(d,r+q);", "CLR(n);", "NEG(m,n);", "MOD(m,3,n);", "CPT(d,r);", "CLR(m);", "NEG(n,m);", "MOD(n,5,i);"))
	src := string(p.Files["Main.ld"])
	for _, e := range [][2]string{
		{"d := r + q ", "d := r * 2.0 "}, {"{ n := 0 ", "{ n := 7 "}, {"n := -m ", "n := m + 1 "}, {"n := m MOD 3 ", "n := (m + 1) MOD 3 "},
		{"d := r ", "d := SQRT(r) "}, {"{ m := 0 ", "{ m := n "}, {"m := -n ", "m := -(n + 1) "}, {"n MOD 5) ", "n / 5) "},
	} {
		if strings.Count(src, e[0]+"(*") != 1 {
			t.Fatalf("%q is not there once:\n%s", e[0], src)
		}
		src = strings.Replace(src, e[0]+"(*", e[1]+"(*", 1)
	}
	wantBoxes(t, src, "CPT(d,r * 2.0);", "MOVE(7,n);", "ADD(m,1,n);", "CPT(n,(m + 1) MOD 3);", "CPT(d,SQR(r));", "MOVE(n,m);", "CPT(m,-(n + 1));", "DIV(n,5,i);")
}

// A MOD of two integers converted to REAL is no MOD box: Logix would compute
// it in integers. The mark does not get it past the refusal its CPT has.
func TestDataBoxMarkOnAConvertedMOD(t *testing.T) {
	src := string(mustImport(t, miniL5X(boxTags, "MOD(r,q,d);")).Files["Main.ld"])
	marked := "{ d := DINT_TO_REAL(n) MOD DINT_TO_REAL(m) (* @logix MOD *) }"
	edited := strings.Replace(src, "{ d := r MOD q (* @logix MOD *) }", marked, 1)
	if edited == src {
		t.Fatalf("no marked MOD in\n%s", src)
	}
	out, diags, err := writer.Write(edited, writer.Options{Controller: "Mini"})
	if err != nil || len(diags) != 1 || !strings.Contains(diags[0].Message, "the conversion to REAL in DINT_TO_REAL(n) is not beside a REAL") {
		t.Errorf("not refused by name: %v %v\n%s", err, diags, out)
	}
}

func wantBoxes(t *testing.T, src string, want ...string) {
	t.Helper()
	out, diags, err := writer.Write(src, writer.Options{Controller: "Mini"})
	if err != nil || len(diags) > 0 {
		t.Fatalf("writer: %v %v\n%s", err, diags, src)
	}
	got := rungTexts(mustParse(t, string(out)), "Main", "MainRoutine")
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("written:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}
