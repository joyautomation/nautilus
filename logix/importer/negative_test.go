package importer

import (
	"slices"
	"strings"
	"testing"
)

// A negative constant in a data box is a typed literal, which nautilus runs
// and the writer gives back as the number the controller has. The value is
// the one the controller computes: the box's result at DINT (or REAL), cut
// to the destination as it stores.
func TestNegativeConstantsRunAndWriteBack(t *testing.T) {
	tags := []string{"a:BOOL", "s:SINT", "s2:SINT", "i:INT", "n:DINT", "r:REAL", "t:TIMER=1000"}
	for _, c := range []struct {
		rungs string // all but the last set up its operands
		want  string // the last rung's ladder
		tag   string
		value float64
	}{
		{"MOVE(-1,n);", "{ n := DINT#-1 }", "n", -1},
		{"XIO(a)MOVE(-1,n);", "/a { n := DINT#-1 }", "n", -1},
		{"MOVE(-1,s);", "{ s := SINT#-1 }", "s", -1},
		{"MOVE(-200,s);", "{ s := DINT_TO_SINT(DINT#-200) }", "s", 56},
		{"MOVE(-70000,i);", "{ i := DINT_TO_INT(DINT#-70000) }", "i", -4464},
		{"MOVE(-1.5,r);", "{ r := REAL#-1.5 }", "r", -1.5},
		{"MOVE(-1.50,r);", "{ r := REAL#-1.50 }", "r", -1.5},
		{"MOVE(-5,r);", "{ r := REAL#-5 }", "r", -5},
		{"MOVE(-1.5,n);", "{ n := REAL_TO_DINT(REAL#-1.5) }", "n", -2},
		{"MOVE(-2.5E1,n);", "{ n := REAL_TO_DINT(REAL#-2.5E1) }", "n", -25},
		{"ADD(-1,n,n);", "{ n := DINT#-1 + n }", "n", -1},
		{"SUB(n,-1,n);", "{ n := n - DINT#-1 }", "n", 1},
		{"ADD(-5,-3,n);", "{ n := DINT#-5 + DINT#-3 }", "n", -8},
		{"ADD(-5,-3,r);", "{ r := REAL#-5 + REAL#-3 }", "r", -8},
		{"DIV(-7,2,r);", "{ r := REAL#-7 / 2 }", "r", -3.5},
		{"DIV(-7,2,n);", "{ n := DINT#-7 / 2 }", "n", -3},
		{"ADD(-5,t.ACC,n);", "{ n := DINT#-5 + TIME_TO_DINT(t.ET) }", "n", -5},
		{"ADD(-1.5,n,r);", "{ r := REAL#-1.5 + DINT_TO_REAL(n) }", "r", -1.5},
		{"MOVE(3,r);ADD(-5,r,n);", "{ n := REAL_TO_DINT(REAL#-5 + r) }", "n", -2},
		{"MOVE(100,s);MUL(s,-3,n);", "{ n := s * SINT#-3 }", "n", -300},
		{"MOVE(100,s);MUL(s,-3,s2);", "{ s2 := s * SINT#-3 }", "s2", -44},
		{"MOVE(100,s);ADD(-300,s,i);", "{ i := DINT_TO_INT(DINT#-300 + s) }", "i", -200},
		{"MOVE(100,s);ADD(-300,s,s2);", "{ s2 := DINT_TO_SINT(DINT#-300 + s) }", "s2", 56},
		{"MOVE(100,s);ADD(-300,s,r);", "{ r := DINT_TO_REAL(DINT#-300 + s) }", "r", -200},
		{"ABS(-5,n);", "{ n := ABS(DINT#-5) }", "n", 5},
		{"MOVE(9,n);MOD(n,-4,n);", "{ n := n MOD DINT#-4 (* @logix MOD *) }", "n", 1},
		{"CPT(n,-1);", "{ n := DINT#-1 (* @logix CPT *) }", "n", -1},
		{"CPT(s,-1);", "{ s := SINT#-1 (* @logix CPT *) }", "s", -1},
		{"CPT(r,-1.5 * 2);", "{ r := REAL#-1.5 * 2 (* @logix CPT *) }", "r", -3},
		{"MOVE(3,n);CPT(r,n * -2);", "{ r := DINT_TO_REAL(n * DINT#-2) (* @logix CPT *) }", "r", -6},
		{"MOVE(3,r);CPT(r,(r * -2) + n);", "{ r := r * REAL#-2 + DINT_TO_REAL(n) }", "r", -6},
		{"MOVE(3,r);CPT(r,(n + r) * -2);", "{ r := (DINT_TO_REAL(n) + r) * REAL#-2 }", "r", -6},
		{"CMP(n + 1 > -1)MOVE(7,n);", "GT(n + 1, DINT#-1) { n := 7 }", "n", 7},
		{"CMP(r + 1 > -1)MOVE(7,n);", "GT(r + 1, REAL#-1) { n := 7 }", "n", 7},
		{"LIMIT(-5,-1,5)MOVE(3,n);", "GE(DINT#-1, DINT#-5) LE(DINT#-1, 5) { n := 3 }", "n", 3},
		{"MOVE(-9,n);LIMIT(0,-1,n)MOVE(3,n);", "[ LE(0, n) GE(DINT#-1, 0) LE(DINT#-1, n) | GT(0, n) GE(DINT#-1, 0) | GT(0, n) LE(DINT#-1, n) ] { n := 3 }", "n", -9},
		{"MOVE(-9,r);LIMIT(r,-1.5,5)MOVE(3,n);", "[ LE(r, 5) GE(REAL#-1.5, r) LE(REAL#-1.5, 5) | GT(r, 5) GE(REAL#-1.5, r) | GT(r, 5) LE(REAL#-1.5, 5) ] { n := 3 }", "n", 3},
	} {
		t.Run(c.rungs, func(t *testing.T) {
			rungs := strings.SplitAfter(c.rungs, ";")
			rungs = rungs[:len(rungs)-1]
			pl := pulsePlace{"program", func(rungs ...string) []byte { return miniL5X(tags, rungs...) }, "Main.ld"}
			p := mustImport(t, pl.doc(rungs...))
			if src := string(p.Files[pl.file]); !strings.Contains(src, "    "+c.want+"\n") {
				t.Errorf("want the rung %s:\n%s", c.want, src)
			}
			v, err := runsClean(t, p).Tags().ReadGlobal(c.tag)
			if got := float64(v.I) + v.F; err != nil || got != c.value {
				t.Errorf("%s = %v (%v), want %v", c.tag, got, err, c.value)
			}
			if _, back, _ := pl.back(t, p); !slices.Equal(back, rungs) {
				t.Errorf("written back %v", back)
			}
		})
	}
}

// Behind a one-shot of a whole condition, and in an Add-On Instruction, a
// negative constant is the same.
func TestNegativeConstantBehindAOneShot(t *testing.T) {
	const rung = "XIC(a)XIC(b)ONS(st)MOVE(-1,n);"
	for _, pl := range pulsePlaces {
		p := mustImport(t, pl.doc(rung))
		if src := string(p.Files[pl.file]); !strings.Contains(src, "a b st_trig:R_TRIG() { n := DINT#-1 }") {
			t.Errorf("%s:\n%s", pl.name, src)
		}
		runsClean(t, p)
		if _, back, _ := pl.back(t, p); !slices.Equal(back, []string{rung}) {
			t.Errorf("%s: written back %v", pl.name, back)
		}
	}
}

// Logix and nautilus negate after **, so a negative base is in parentheses
// on the controller and one literal here: -2 ** 2 is -4, and XPY(-2,2) is 4.
func TestNegativeBaseOfAPower(t *testing.T) {
	for _, c := range []struct {
		rung, want, back string
		value            float64
	}{
		{"MOVE(2,i);CPT(r,(-2) ** i);", "{ r := REAL#-2 ** i }", "CPT(r,(-2) ** i);", 4},
		{"CPT(r,(-2) ** 2);", "{ r := REAL#-2 ** 2 }", "CPT(r,(-2) ** 2);", 4},
		{"CPT(r,-2 ** 2);", "{ r := -2 ** 2 }", "CPT(r,-(2 ** 2));", -4},
		{"MOVE(-3,r);CPT(r,(-r) ** 2);", "{ r := (-r) ** 2 }", "CPT(r,(-r) ** 2);", 9},
	} {
		rungs := strings.SplitAfter(c.rung, ";")
		rungs = rungs[:len(rungs)-1]
		pl := pulsePlace{"program", func(rungs ...string) []byte { return miniL5X([]string{"i:INT", "r:REAL"}, rungs...) }, "Main.ld"}
		p := mustImport(t, pl.doc(rungs...))
		if src := string(p.Files[pl.file]); !strings.Contains(src, "    "+c.want+"\n") {
			t.Errorf("%s: want the rung %s:\n%s", c.rung, c.want, src)
			continue
		}
		if v, err := runsClean(t, p).Tags().ReadGlobal("r"); err != nil || v.F != c.value {
			t.Errorf("%s: r = %v (%v), want %v", c.rung, v.F, err, c.value)
		}
		if _, back, _ := pl.back(t, p); back[len(back)-1] != c.back {
			t.Errorf("%s: written back %v, want %s", c.rung, back, c.back)
		}
	}
	// An XPY, as a box or in a CPT, the writer gives back as the CPT's
	// **: the import's self-check keeps the rung as its Logix text.
	for _, rung := range []string{"XPY(-2,2,r);", "XPY(-2,i,r);", "XPY(2,-1,r);", "CPT(r,XPY(-2,2));"} {
		pl := pulsePlace{"program", func(rungs ...string) []byte { return miniL5X([]string{"i:INT", "r:REAL"}, rungs...) }, "Main.ld"}
		p := mustImport(t, pl.doc(rung))
		if src := string(p.Files[pl.file]); !strings.Contains(src, "@logix verbatim text: '"+rung+"'") || !strings.Contains(src, "reason: 'self-check: rung 0 comes back as CPT(") {
			t.Errorf("%s: want the rung kept by the self-check:\n%s", rung, src)
			continue
		}
		if _, back, _ := pl.back(t, p); back[len(back)-1] != rung {
			t.Errorf("%s: written back %v", rung, back)
		}
	}
}
