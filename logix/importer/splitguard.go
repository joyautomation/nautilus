package importer

import (
	"regexp"
	"strings"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// A Logix rung with an output in the middle (a coil, a timer, a one-shot:
// power passes on) becomes more than one nautilus rung, and each of them
// starts with the condition ahead of the split again. Logix evaluated that
// prefix once; nautilus evaluates it once per rung. That is the same only
// when evaluating it again is provably the same (#1881):
//
//	(a) the prefix holds only pure reads (XIC, XIO, compares): nothing that
//	    writes or keeps state (a box, a one-shot, a timer, a call); and
//	(b) nothing that ran ahead of the rung that re-reads it (from the
//	    start of the Logix rung through the split's outputs) writes a tag
//	    the prefix reads, matched by base tag (T, T.3 and T[i] are T).
//	    One write is the same, as conditionWrites proves: an OTE(X) whose
//	    own rung is the prefix and the coil alone sets X to the prefix's
//	    value P, and a prefix that reads X only through XIC of X itself is
//	    monotone in X, so it reads P again (the seal-in,
//	    [XIC(Start) ,XIC(Run) ]XIO(Stop)[OTE(Run) ,TON(t,?,?) ]).
//
// Otherwise the rung is refused with its reason, as any rung nautilus
// cannot carry. split notes where each element it places came from
// (noteElems); splitSafe checks the rungs it made.

// elemSrc is what one nautilus rung element came from.
type elemSrc struct {
	idx   int      // the latest Logix instruction it came from, in rung text order (-1: ahead of the rung)
	pure  bool     // every instruction it came from only reads
	reads []string // base tags those instructions read (lower case), when pure
	// notXIC are the reads that are not XIC of a whole tag (XIO, a
	// compare, a member or element): the prefix is not monotone in them.
	notXIC []string
}

// pureRead reports an instruction that only reads: a contact or a compare.
func pureRead(in *l5x.Instr) bool {
	m := strings.ToUpper(in.Mnemonic)
	return m == "XIC" || m == "XIO" || compareFn[m] != "" || m == "LIM"
}

var splitIdentRe = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_:]*`)

// operandBases are the base tags an operand text names, lower case: each
// identifier in it but a member name after a dot (T.3, T[i].Q and T are
// T; an index tag i counts too).
func operandBases(arg string) []string {
	var out []string
	for _, at := range splitIdentRe.FindAllStringIndex(arg, -1) {
		if at[0] > 0 && arg[at[0]-1] == '.' {
			continue
		}
		out = append(out, strings.ToLower(arg[at[0]:at[1]]))
	}
	return out
}

// instrWrites are the base tags an instruction may write: a coil's
// operand, a box's destination, and for anything else that is not a pure
// read every operand it names.
func instrWrites(in *l5x.Instr) []string {
	if pureRead(in) {
		return nil
	}
	if isCoil(in) && len(in.Args) == 1 {
		return operandBases(in.Args[0])
	}
	if d := boxDest(in); d != "" {
		return operandBases(d)
	}
	var out []string
	for _, a := range in.Args {
		out = append(out, operandBases(a)...)
	}
	return out
}

// termInstrs are the instructions of terms, branches included, in text order.
func termInstrs(terms []l5x.Term) []*l5x.Instr {
	var out []*l5x.Instr
	walkTerms(terms, func(in *l5x.Instr) { out = append(out, in) })
	return out
}

// noteElems records that texts came from ins.
func (rt *routine) noteElems(texts []string, ins []*l5x.Instr) {
	src := elemSrc{idx: -1, pure: true}
	for _, in := range ins {
		if i, ok := rt.instrIdx[in]; ok && i > src.idx {
			src.idx = i
		}
		if !pureRead(in) {
			src.pure = false
			continue
		}
		for _, a := range in.Args {
			bases := operandBases(a)
			src.reads = append(src.reads, bases...)
			if !strings.EqualFold(in.Mnemonic, "XIC") || strings.ContainsAny(a, ".[") {
				src.notXIC = append(src.notXIC, bases...)
			}
		}
	}
	for _, t := range texts {
		rt.noteElem(t, src)
	}
}

// noteElem records one element's source; an element seen twice keeps the
// later position, pure only if both are, and both reads.
func (rt *routine) noteElem(text string, src elemSrc) {
	if old, ok := rt.elems[text]; ok {
		if old.idx > src.idx {
			src.idx = old.idx
		}
		src.pure = src.pure && old.pure
		src.reads = append(append([]string(nil), old.reads...), src.reads...)
		src.notXIC = append(append([]string(nil), old.notXIC...), src.notXIC...)
	}
	rt.elems[text] = src
}

// indexInstrs numbers terms' instructions in text order, after any
// already numbered (a continuation rung follows its block's rung).
func (rt *routine) indexInstrs(terms []l5x.Term) {
	for _, in := range termInstrs(terms) {
		rt.instrIdx[in] = len(rt.instrIdx)
	}
}

// splitSafe checks the rungs one Logix rung became: an element a rung
// repeats from an earlier one is evaluated again, so it must be a pure
// read (a) of tags nothing ahead of that rung wrote (b). all are the Logix
// instructions the rungs came from.
func (rt *routine) splitSafe(bodies [][]string, all []*l5x.Instr) *refusal {
	seen := map[string]bool{}
	ran := -1 // the latest Logix instruction the earlier rungs hold
	for j, body := range bodies {
		var again []string // the elements this rung evaluates again
		for _, e := range body {
			if j > 0 && seen[e] {
				again = append(again, e)
			}
		}
		if len(again) > 0 {
			var reads []string
			notXIC := map[string]bool{}
			for _, e := range again {
				src, ok := rt.elems[e]
				if !ok || !src.pure {
					return refuse("split-prefix", "the condition ahead of a mid-rung output holds %s, which writes or keeps state; the rungs it becomes would each run it again, where Logix ran it once", e)
				}
				reads = append(reads, src.reads...)
				for _, r := range src.notXIC {
					notXIC[r] = true
				}
			}
			sealed := sealIns(bodies[:j], again, notXIC)
			written := map[string]string{}
			for _, in := range all {
				if rt.instrIdx[in] > ran {
					continue
				}
				if strings.EqualFold(in.Mnemonic, "OTE") && len(in.Args) == 1 && sealed[strings.ToLower(strings.TrimSpace(in.Args[0]))] {
					continue
				}
				for _, w := range instrWrites(in) {
					if _, dup := written[w]; !dup {
						written[w] = in.Mnemonic
					}
				}
			}
			for _, r := range reads {
				if m, hit := written[r]; hit {
					return refuse("split-prefix", "a %s ahead of the rest of the rung writes %s, which the condition ahead of the mid-rung output reads; Logix read it once, before the write, and the next rung it becomes would read it again, after", m, r)
				}
			}
		}
		for _, e := range body {
			seen[e] = true
			src, ok := rt.elems[e]
			if !ok {
				ran = len(rt.instrIdx) // unknown: take it that the whole rung ran
			} else if src.idx > ran {
				ran = src.idx
			}
		}
	}
	return nil
}

// sealIns are the tags X an earlier rung sets to the prefix's own value:
// it is the prefix and ( X ) alone, X a whole tag the prefix reads only
// through XIC(X). Reading the prefix again after it gives the prefix
// again: P is monotone in X, P = P(0) OR (X AND P(1)) with P(0) ⇒ P(1), so
// after X := P, P true stays true and P false stays false. An XIO(X), a
// compare or a member of X (notXIC) breaks that; an edge on X is not a
// pure read, refused before this.
func sealIns(earlier [][]string, prefix []string, notXIC map[string]bool) map[string]bool {
	out := map[string]bool{}
	for _, b := range earlier {
		if len(b) != len(prefix)+1 {
			continue
		}
		same := true
		for k, e := range prefix {
			same = same && b[k] == e
		}
		coil := b[len(b)-1]
		if !same || !strings.HasPrefix(coil, "( ") || !strings.HasSuffix(coil, " )") {
			continue
		}
		x := strings.TrimSpace(coil[2 : len(coil)-2])
		if x == "" || strings.ContainsAny(x, " .[") || notXIC[strings.ToLower(x)] {
			continue
		}
		out[strings.ToLower(x)] = true
	}
	return out
}
