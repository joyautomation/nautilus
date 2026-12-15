package importer

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/writer"
	"github.com/joyautomation/nautilus/runtime"
)

// logixLimit is Logix's LIMIT: the band test when low <= high, and the
// test OUTSIDE the band when low > high.
func logixLimit(lo, t, hi int64) bool {
	if lo <= hi {
		return lo <= t && t <= hi
	}
	return t >= lo || t <= hi
}

// The imported form, run on the nautilus runtime, answers as Logix's LIMIT
// does for every ordering of the three: low == high, test on either bound,
// the wrap case, and a negative high (#1844).
func TestLimitImportRunsAsLogixLimit(t *testing.T) {
	doc := miniL5X([]string{"lo:DINT", "n:DINT", "hi:DINT", "b:BOOL"}, "LIMIT(lo,n,hi)OTE(b);")
	p := mustImport(t, doc)
	fsys := fstest.MapFS{}
	for name, raw := range p.Files {
		fsys[name] = &fstest.MapFile{Data: raw}
	}
	proj, err := project.Load(fsys, "")
	if err != nil {
		t.Fatal(err)
	}
	rt, err := runtime.New(proj.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	vals := []int64{-5, -1, 0, 3, 10}
	for _, lo := range vals {
		for _, hi := range vals {
			for _, n := range vals {
				for name, v := range map[string]int64{"lo": lo, "n": n, "hi": hi} {
					if err := rt.Tags().Force(name, v); err != nil {
						t.Fatal(err)
					}
				}
				rt.Scan()
				if e := rt.Stats().LastError; e != "" {
					t.Fatalf("scan: %s", e)
				}
				got, err := rt.Tags().ReadGlobal("b")
				if err != nil {
					t.Fatal(err)
				}
				if want := logixLimit(lo, n, hi); got.B != want {
					t.Fatalf("LIMIT(%d,%d,%d) = %v, Logix gives %v", lo, n, hi, got.B, want)
				}
			}
		}
	}
}

// A literal bound reads as the literal it is, whatever its radix: 16#FF
// above a high of 100 is the wrap case, not 16 below it.
func TestLimitRadixLiteralBound(t *testing.T) {
	p := mustImport(t, miniL5X([]string{"n:DINT", "b:BOOL"}, "LIMIT(16#FF,n,100)OTE(b);"))
	src := string(p.Files["Main.ld"])
	if !strings.Contains(src, "GT(16#FF, 100)") {
		t.Errorf("16#FF above 100 is not the wrap form:\n%s", src)
	}
	p = mustImport(t, miniL5X([]string{"n:DINT", "b:BOOL"}, "LIMIT(2#1,n,16#FF)OTE(b);"))
	if src := string(p.Files["Main.ld"]); !strings.Contains(src, "GE(n, 2#1) LE(n, 16#FF)") {
		t.Errorf("in-order radix bounds are not the pair:\n%s", src)
	}
}

// Each LIMIT the import gives, the writer gives back as spelled: variable
// bounds, a signed or radix literal, a literal wrap.
func TestLimitWritesBackAsSpelled(t *testing.T) {
	rungs := []string{
		"LIMIT(lo,n,16#FF)OTE(b);",
		"LIMIT(+5,n,hi)OTE(b);",
		"LIMIT(16#FF,n,100)OTE(b);",
		"LIMIT(lo,n,-1)OTE(b);",
		"LIMIT(lo,r,hi)OTE(b);",
	}
	p := mustImport(t, miniL5X([]string{"lo:DINT", "hi:DINT", "n:DINT", "r:REAL", "b:BOOL"}, rungs...))
	back := writeBackL5X(t, p)
	got := rungTexts(back, "Main", "MainRoutine")
	for i, want := range rungs {
		if got[i] != want {
			t.Errorf("rung %d written back as %s, want %s", i, got[i], want)
		}
	}
}

// Branches that are not the LIMIT shape stay branches: each near miss
// below differs from it by one thing, and none folds.
func TestLimitNearMissesAreNotFolded(t *testing.T) {
	const good = "[ LE(lo, hi) GE(n, lo) LE(n, hi) | GT(lo, hi) GE(n, lo) | GT(lo, hi) LE(n, hi) ]"
	p := mustImport(t, miniL5X([]string{"lo:DINT", "hi:DINT", "n:DINT", "x:DINT", "s:STRING", "b:BOOL"}, "LIMIT(lo,n,hi)OTE(b);"))
	src := string(p.Files["Main.ld"])
	if !strings.Contains(src, good) {
		t.Fatalf("the base shape is not there:\n%s", src)
	}
	cases := map[string]string{
		"wrong operand":      "[ LE(lo, hi) GE(n, lo) LE(n, hi) | GT(lo, hi) GE(n, lo) | GT(lo, hi) LE(x, hi) ]",
		"wrong low operand":  "[ LE(lo, hi) GE(n, lo) LE(n, hi) | GT(lo, x) GE(n, lo) | GT(lo, hi) LE(n, hi) ]",
		"negated contact":    "[ LE(lo, hi) GE(n, lo) LE(n, hi) | /GT(lo, hi) GE(n, lo) | GT(lo, hi) LE(n, hi) ]",
		"fourth leg":         "[ LE(lo, hi) GE(n, lo) LE(n, hi) | GT(lo, hi) GE(n, lo) | GT(lo, hi) LE(n, hi) | LE(n, hi) ]",
		"extra element":      "[ LE(lo, hi) GE(n, lo) LE(n, hi) | GT(lo, hi) GE(n, lo) LE(n, hi) | GT(lo, hi) LE(n, hi) ]",
		"short leg":          "[ LE(lo, hi) GE(n, lo) | GT(lo, hi) GE(n, lo) | GT(lo, hi) LE(n, hi) ]",
		"two legs":           "[ LE(lo, hi) GE(n, lo) LE(n, hi) | GT(lo, hi) GE(n, lo) ]",
		"swapped compare":    "[ LE(lo, hi) GE(n, lo) LE(n, hi) | GT(lo, hi) LE(n, lo) | GT(lo, hi) LE(n, hi) ]",
		"strings, not LIMIT": "[ LE(s, s) GE(s, s) LE(s, s) | GT(s, s) GE(s, s) | GT(s, s) LE(s, s) ]",
	}
	for name, bad := range cases {
		mut := strings.Replace(src, good, bad, 1)
		out, _, err := writer.Write(mut, writer.Options{Controller: "Mini", Libs: libsOf(p)})
		if err != nil {
			continue // refused outright: not folded either
		}
		back, _ := l5x.Parse(out)
		for _, r := range rungTexts(back, "Main", "MainRoutine") {
			if strings.Contains(r, "LIMIT(") {
				t.Errorf("%s: folded into %s", name, r)
			}
		}
	}
}

// The SIZE pragma folds only for a one-dimensional array of the length it
// names; a renamed array, a changed declaration, a scalar or a structure
// is refused, and so is a pragma that is not exactly the one written.
func TestSizePragmaRefusals(t *testing.T) {
	p := mustImport(t, miniL5X([]string{"a:BOOL", "n:DINT", "s:DINT[3]", "x:DINT", "r:Rec"}, "XIC(a)SIZE(s,0,n);"))
	doc := strings.Replace(string(miniL5X([]string{"a:BOOL", "n:DINT", "s:DINT[3]", "x:DINT", "r:Rec"}, "XIC(a)SIZE(s,0,n);")), "<DataTypes/>", recType, 1)
	p = mustImport(t, []byte(doc))
	src := string(p.Files["Main.ld"])
	if !strings.Contains(src, "(* @logix SIZE s *)") {
		t.Fatalf("no pragma:\n%s", src)
	}
	bad := map[string]string{
		"renamed to a scalar":    strings.Replace(src, "@logix SIZE s", "@logix SIZE x", 1),
		"renamed to a structure": strings.Replace(src, "@logix SIZE s", "@logix SIZE r", 1),
		"length changed":         strings.Replace(src, "n := 3 (*", "n := 4 (*", 1),
		"loose pragma":           strings.Replace(src, "(* @logix SIZE s *)", "(* was @logix SIZE s before *)", 1),
		"trailing words":         strings.Replace(src, "(* @logix SIZE s *)", "(* @logix SIZE s extra *)", 1),
		"declaration changed":    strings.Replace(src, "s : ARRAY [0..2] OF DINT", "s : ARRAY [0..3] OF DINT", 1),
	}
	for name, mut := range bad {
		if mut == src {
			t.Errorf("%s: the mutation did not apply", name)
			continue
		}
		_, diags, _ := writer.Write(mut, writer.Options{Controller: "Mini", Libs: libsOf(p)})
		found := false
		for _, d := range diags {
			found = found || strings.Contains(d.Message, "@logix SIZE") || strings.Contains(d.Message, "SIZE")
		}
		if !found {
			t.Errorf("%s: not refused: %v", name, diags)
		}
	}
}

// A negative literal in a compare is typed so the LD compiles, and typed
// to keep its value and its spelling: a fraction is a REAL whatever the
// other operand is, an integer takes the other operand's type when it
// fits and DINT when it does not (#1844).
func TestNegativeCompareLiterals(t *testing.T) {
	tags := []string{"n:DINT", "s:SINT", "i:INT", "r:REAL", "lo:DINT", "b:BOOL"}
	for rung, want := range map[string]string{
		"LEQ(n,-1.5)OTE(b);":       "LE(DINT_TO_REAL(n), REAL#-1.5)",
		"EQU(n,-1.5)OTE(b);":       "EQ(DINT_TO_REAL(n), REAL#-1.5)",
		"GEQ(-1.5,n)OTE(b);":       "GE(REAL#-1.5, DINT_TO_REAL(n))",
		"GEQ(s,-200)OTE(b);":       "GE(s, DINT#-200)",
		"GEQ(i,-40000)OTE(b);":     "GE(i, DINT#-40000)",
		"GEQ(s,-100)OTE(b);":       "GE(s, SINT#-100)",
		"GEQ(r,-1)OTE(b);":         "GE(r, REAL#-1)",
		"LIMIT(lo,n,-1.50)OTE(b);": "REAL#-1.50",
	} {
		p := mustImport(t, miniL5X(tags, rung))
		if src := string(p.Files["Main.ld"]); !strings.Contains(src, want) {
			t.Errorf("%s: want %q in\n%s", rung, want, src)
		}
	}
	for _, rung := range []string{"GEQ(n,-3000000000)OTE(b);", "GEQ(n,-16#10)OTE(b);"} {
		p := mustImport(t, miniL5X(tags, rung))
		found := false
		for _, nt := range p.Notes {
			found = found || strings.Contains(nt.String(), "literal")
		}
		if !found {
			t.Errorf("%s: not refused: %v", rung, p.Notes)
		}
	}
}

// Each of those loads and runs, and the literals write back as spelled.
func TestNegativeCompareLiteralsLoadAndWriteBack(t *testing.T) {
	rungs := []string{"GEQ(s,-200)OTE(b);", "GEQ(i,-40000)OTE(b);", "LEQ(n,-1.5)OTE(b);", "LIMIT(lo,r,-1)OTE(b);", "LIMIT(lo,n,-1.50)OTE(b);"}
	p := mustImport(t, miniL5X([]string{"n:DINT", "s:SINT", "i:INT", "r:REAL", "lo:DINT", "b:BOOL"}, rungs...))
	fsys := fstest.MapFS{}
	for name, raw := range p.Files {
		fsys[name] = &fstest.MapFile{Data: raw}
	}
	proj, err := project.Load(fsys, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.New(proj.Runtime); err != nil {
		t.Fatalf("does not load: %v", err)
	}
	got := rungTexts(writeBackL5X(t, p), "Main", "MainRoutine")
	want := []string{"GE(s,-200)OTE(b);", "GE(i,-40000)OTE(b);", "LE(n,-1.5)OTE(b);", "LIMIT(lo,r,-1)OTE(b);", "LIMIT(lo,n,-1.50)OTE(b);"}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("rung %d written back as %s, want %s", i, got[i], want[i])
		}
	}
}

// LIMIT over a timer's ACC or a counter's ACC still folds back.
func TestLimitOverTimerAndCounterMembers(t *testing.T) {
	rungs := []string{"LIMIT(lo,t1.ACC,hi)OTE(b);", "LIMIT(lo,c1.ACC,hi)OTE(b);", "LIMIT(lo,t1.PRE,hi)OTE(b);"}
	p := mustImport(t, miniL5X([]string{"lo:DINT", "hi:DINT", "t1:TIMER=1000", "c1:COUNTER=3", "b:BOOL"}, rungs...))
	got := rungTexts(writeBackL5X(t, p), "Main", "MainRoutine")
	for i := range rungs {
		if got[i] != rungs[i] {
			t.Errorf("rung %d written back as %s, want %s", i, got[i], rungs[i])
		}
	}
}
