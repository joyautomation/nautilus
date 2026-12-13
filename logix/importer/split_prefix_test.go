package importer

import (
	"strings"
	"testing"
)

// A rung split at a mid-rung output starts each rung it becomes with the
// condition ahead of the split again. Logix evaluated it once, so the
// split is made only when evaluating it again is the same (#1881): the
// prefix only reads, and nothing ahead of the next rung writes what it
// reads. Otherwise the rung is refused, never run twice.
func TestSplitPrefixEvaluatedAgainRefused(t *testing.T) {
	tags := []string{"a:BOOL", "b:BOOL", "f:BOOL", "x:BOOL", "n:DINT", "m:DINT", "w:DINT", "t:TIMER=1500"}
	for rung, want := range map[string]string{
		// a box ahead of the split would run once per rung: n += 2
		"ADD(n,1,n)OTL(f)MOVE(66,m);": "{ n := n + 1 }, which writes or keeps state",
		// a one-shot's edge would be taken once per rung
		"XIC(a)ONS(s1)OTE(x)MOVE(1,m);": "writes or keeps state",
		// a timer would be timed once per rung
		"XIC(a)TON(t,?,?)XIC(t.DN)OTE(x)MOVE(1,m);": "writes or keeps state",
		// the prefix only reads, but the split's coil writes what it reads
		"XIO(f)OTE(f)MOVE(1,m);": "a OTE ahead of the rest of the rung writes f",
		// a member, bit or element counts as its base tag
		"XIC(w.3)OTE(w.4)MOVE(1,m);": "writes w,",
		// a seal-in coil read through XIO is not the seal-in: the prefix
		// is not monotone in it
		"[XIC(a) ,XIO(x) ]OTE(x)MOVE(1,m);": "a OTE ahead of the rest of the rung writes x",
	} {
		p := mustImport(t, miniL5X(tags, rung))
		src := string(p.Files["Main.ld"])
		if !strings.Contains(src, "// not imported (split-prefix") || !strings.Contains(src, want) {
			t.Errorf("%s: want it refused naming %q:\n%s", rung, want, src)
		}
	}
}

// The splits that evaluate the same prefix again to the same value stay:
// a pure prefix nothing ahead writes, a write that comes after the rung
// that reads it again, and a one-shot whose pulse tag carries the edge.
func TestSplitPrefixPureStillSplits(t *testing.T) {
	tags := []string{"a:BOOL", "b:BOOL", "x:BOOL", "m:DINT", "Start:BOOL", "Run:BOOL", "Stop:BOOL", "t:TIMER=1500", "DN:BOOL"}
	for rung, want := range map[string][]string{
		"XIC(a)OTE(x)MOVE(1,m);":              {"RUNG r0\n    a ( x )", "RUNG r0b\n    a { m := 1 }"},
		"XIC(a)OTE(x)XIC(b)OTE(a);":           {"RUNG r0\n    a ( x )", "RUNG r0b\n    a b ( a )"},
		"XIC(a)XIC(b)ONS(s1)OTE(x)MOVE(1,m);": {"RUNG r0b\n", "RUNG r0c\n"},
		// a member name is not the tag of that name
		"XIC(t.DN)OTE(DN)MOVE(1,m);": {"RUNG r0\n    t.Q ( DN )", "RUNG r0b\n    t.Q { m := 1 }"},
		// the seal-in: OTE(Run) sets Run to the prefix's own value, and a
		// prefix that reads Run only through XIC reads that value again
		"[XIC(Start) ,XIC(Run) ]XIO(Stop)[OTE(Run) ,TON(t,?,?) ];": {"RUNG r0\n    [ Start | Run ] /Stop ( Run )", "RUNG r0b\n    [ Start | Run ] /Stop t:TON("},
		"[XIC(Start) ,XIC(Run) ]XIO(Stop)OTE(Run)MOVE(1,m);":       {"RUNG r0\n    [ Start | Run ] /Stop ( Run )", "RUNG r0b\n    [ Start | Run ] /Stop { m := 1 }"},
	} {
		p := mustImport(t, miniL5X(tags, rung))
		src := string(p.Files["Main.ld"])
		if strings.Contains(src, "// not imported") {
			t.Errorf("%s: refused:\n%s", rung, src)
			continue
		}
		for _, w := range want {
			if !strings.Contains(src, w) {
				t.Errorf("%s: want %q:\n%s", rung, w, src)
			}
		}
	}
}
