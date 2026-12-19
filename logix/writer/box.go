package writer

import "github.com/joyautomation/nautilus/lang/ld"

// The instruction an assignment was. `{ d := a + b }` is an ADD by its
// shape, and Logix writes the same value as CPT(d,a+b) too. The import
// marks the assignment with the instruction the controller had where the
// shape names another one (logix/importer/data.go, boxMark):
//
//	{ d := a + b (* @logix CPT *) }    CPT(d,a + b)
//	{ n := 0 (* @logix CLR *) }        CLR(n)
//	{ d := -a (* @logix NEG *) }       NEG(a,d)
//	{ n := a MOD 3 (* @logix MOD *) }  MOD(a,3,n)
//
// The mark says only which box, never what it computes. Once an edit has
// made the value one the marked box cannot state, the shape decides, as it
// does with no mark.

// MarkedMnemonics are the instructions the writer gives back only where an
// import's mark names them. They are the controller's own, so no export of
// the corpus has to have them (CorpusVocabulary).
var MarkedMnemonics = []string{"CLR", "NEG", "MOD"}

// markedBox is the box a's mark names, when it states a's value; ok is
// false for no mark, or a value it does not state.
func (c *rungCtx) markedBox(a ld.Assignment, target string) (string, bool) {
	switch {
	case a.Pragma("logix CPT"):
		e, bad := c.logixExpr(a.Value)
		if bad != "" {
			return "", false // refused as any CPT of it is
		}
		return "CPT(" + target + "," + stripOuter(e) + ")", true
	case a.Pragma("logix CLR"):
		if l, ok := a.Value.(*ld.Lit); ok && (l.Text == "0" || l.Text == "0.0") {
			return "CLR(" + target + ")", true
		}
	case a.Pragma("logix NEG"):
		if u, ok := a.Value.(*ld.Unary); ok && u.Op == "-" {
			if x, ok := c.simple(u.X); ok {
				return "NEG(" + x + "," + target + ")", true
			}
		}
	case a.Pragma("logix MOD"):
		if b, ok := a.Value.(*ld.Binary); ok && b.Op == "MOD" && c.convBeside(b.L, b.R) == "" {
			l, ok1 := c.simple(b.L)
			r, ok2 := c.simple(b.R)
			if ok1 && ok2 {
				return "MOD(" + l + "," + r + "," + target + ")", true
			}
		}
	}
	return "", false
}

// markedPreset is markedBox for a constant written into a preset, which the
// writer spells as the value nautilus runs with (presetConst). Only a
// plain literal keeps its box: a constant expression is written folded.
func (c *rungCtx) markedPreset(a ld.Assignment, value, target string) (string, bool) {
	if _, ok := a.Value.(*ld.Lit); !ok {
		return "", false
	}
	a.Value = &ld.Lit{Text: value}
	return c.markedBox(a, target)
}
