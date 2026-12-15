package importer

import (
	"regexp"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// A Logix rung with an output in the middle that nautilus cannot keep
// where it is (a timer whose rung-in passes on, a compound one-shot, and a
// coil on a rung that splits anyway: split) becomes more than one
// nautilus rung, run one after the other. Logix evaluated each instruction of the rung once, in text order;
// the rungs it becomes may evaluate one again (the condition ahead of the
// split starts every rung, a branch's condition legs come back folded into
// one element), or after an instruction that came later in Logix. That is
// the same only when it is provably the same (#1881). Every element split
// places records the Logix instructions it came from (noteElems), by
// instruction, never by its text; for each rung after the first,
// splitSafe takes the instructions earlier rungs ran:
//
//	(a) an instruction this rung evaluates again only reads (XIC, XIO, a
//	    compare, LIMIT): nothing that writes or keeps state (a box, a
//	    one-shot, a timer, a call);
//	(b) no earlier rung wrote a tag such an instruction reads with an
//	    instruction that came after it in Logix (one that came before it
//	    Logix read after as well), matched by base tag (T, T.3 and T[i]
//	    are T; an alias is its target). One write after it is the same,
//	    as sealIns proves: an OTE(X) whose own rung is
//	    the shared condition and the coil alone sets X to the condition's
//	    value P, and a condition that reads X only through XIC of X
//	    itself is monotone in X, so it reads P again (the seal-in,
//	    [XIC(Start) ,XIC(Run) ]XIO(Stop)[OTE(Run) ,TON(t,?,?) ]);
//	(c) an instruction this rung evaluates for the first time reads no
//	    tag an earlier rung wrote with an instruction that came after it
//	    in Logix (Logix read it before that write, the rung after it),
//	    and writes no tag an earlier rung read with an instruction that
//	    came after it (Logix read it after the write, the rung before).
//
// An element whose instructions are not known refuses the rung. Otherwise
// the rung is refused with its reason, as any rung nautilus cannot carry.

// elemSrc is the Logix instructions one nautilus rung element came from.
type elemSrc map[*l5x.Instr]bool

// pureRead reports an instruction that only reads: a contact, a compare
// or a LIMIT test.
func pureRead(in *l5x.Instr) bool {
	m := strings.ToUpper(in.Mnemonic)
	return m == "XIC" || m == "XIO" || compareFn[m] != "" || m == "LIMIT"
}

var splitIdentRe = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_:]*`)

// operandBases are the base tags an operand text names, lower case: each
// identifier in it but a member name after a dot (T.3, T[i].Q and T are
// T; an index tag i counts too), an alias tag being the base of what it
// aliases.
func (rt *routine) operandBases(arg string) []string {
	var out []string
	for _, at := range splitIdentRe.FindAllStringIndex(arg, -1) {
		if at[0] > 0 && arg[at[0]-1] == '.' {
			continue
		}
		out = append(out, rt.aliasBase(arg[at[0]:at[1]]))
	}
	return out
}

// aliasBase is base, lower case, or the base tag an alias tag of that name
// stands for (followed through an alias of an alias).
func (rt *routine) aliasBase(base string) string {
	for range 8 {
		if rt.sc == nil {
			break
		}
		f := rt.sc.lookup(base)
		if f == nil || f.tag == nil || strings.TrimSpace(f.tag.AliasFor) == "" {
			break
		}
		base = baseOf(strings.TrimSpace(f.tag.AliasFor))
	}
	return strings.ToLower(base)
}

// instrReads are the base tags an instruction reads: a pure read's
// operands; for anything else every operand it names (what it writes
// too, so a write moved past another write of the same tag is seen).
func (rt *routine) instrReads(in *l5x.Instr) []string {
	var out []string
	for _, a := range in.Args {
		out = append(out, rt.operandBases(a)...)
	}
	return out
}

// instrWrites are the base tags an instruction may write: a coil's
// operand, a box's destination, and for anything else that is not a pure
// read every operand it names.
func (rt *routine) instrWrites(in *l5x.Instr) []string {
	if pureRead(in) {
		return nil
	}
	if isCoil(in) && len(in.Args) == 1 {
		return rt.operandBases(in.Args[0])
	}
	if d := boxDest(in); d != "" {
		return rt.operandBases(d)
	}
	return rt.instrReads(in)
}

// notXIC are the tags a pure read reads other than through XIC of the
// whole tag (XIO, a compare, a member or element): a condition holding it
// is not monotone in them.
func (rt *routine) notXIC(in *l5x.Instr) []string {
	var out []string
	for _, a := range in.Args {
		if !strings.EqualFold(in.Mnemonic, "XIC") || strings.ContainsAny(a, ".[") {
			out = append(out, rt.operandBases(a)...)
		}
	}
	return out
}

// termInstrs are the instructions of terms, branches included, in text order.
func termInstrs(terms []l5x.Term) []*l5x.Instr {
	var out []*l5x.Instr
	walkTerms(terms, func(in *l5x.Instr) { out = append(out, in) })
	return out
}

// noteElems records that each of texts came from ins (an element placed
// twice from different instructions came from both).
func (rt *routine) noteElems(texts []string, ins []*l5x.Instr) {
	for _, t := range texts {
		src, ok := rt.elems[t]
		if !ok {
			src = elemSrc{}
			rt.elems[t] = src
		}
		for _, in := range ins {
			src[in] = true
		}
	}
}

// indexInstrs numbers terms' instructions in text order, after any
// already numbered (a continuation rung follows its block's rung).
func (rt *routine) indexInstrs(terms []l5x.Term) {
	for _, in := range termInstrs(terms) {
		rt.instrIdx[in] = len(rt.instrIdx)
	}
}

// synthRead is an XIC of a tag the import made (a one-shot's pulse tag),
// placed where the instruction that made it stands in Logix.
func (rt *routine) synthRead(tag string, at *l5x.Instr) *l5x.Instr {
	in := &l5x.Instr{Mnemonic: "XIC", Args: []string{tag}}
	rt.instrIdx[in] = rt.instrIdx[at]
	return in
}

func instrText(in *l5x.Instr) string {
	return in.Mnemonic + "(" + strings.Join(in.Args, ",") + ")"
}

// sortedInstrs is set in Logix text order.
func (rt *routine) sortedInstrs(set map[*l5x.Instr]bool) []*l5x.Instr {
	out := make([]*l5x.Instr, 0, len(set))
	for in := range set {
		out = append(out, in)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if rt.instrIdx[a] != rt.instrIdx[b] {
			return rt.instrIdx[a] < rt.instrIdx[b]
		}
		return instrText(a) < instrText(b)
	})
	return out
}

// splitSafe checks the rungs one Logix rung became, in the order they run:
// rules (a), (b) and (c) above.
func (rt *routine) splitSafe(bodies [][]string) *refusal {
	if len(bodies) < 2 {
		return nil
	}
	ids := make([]map[*l5x.Instr]bool, len(bodies))
	for j, body := range bodies {
		ids[j] = map[*l5x.Instr]bool{}
		for _, e := range body {
			src, ok := rt.elems[e]
			if !ok {
				return refuse("split-prefix", "the rung becomes %d rungs, and the import cannot tell which Logix instructions %s in them came from, so not whether they run as Logix ran them", len(bodies), e)
			}
			for in := range src {
				ids[j][in] = true
			}
		}
	}
	ran := map[*l5x.Instr]bool{} // what the earlier rungs ran
	for j := range bodies {
		if j > 0 {
			sealed := rt.sealIns(bodies[:j], ids[:j], bodies[j], ids[j])
			writers := rt.sortedInstrs(ran)
			for _, in := range rt.sortedInstrs(ids[j]) {
				again := ran[in]
				if again && !pureRead(in) {
					return refuse("split-prefix", "the condition ahead of a mid-rung output holds %s, which writes or keeps state; the rungs it becomes would each run it again, where Logix ran it once", instrText(in))
				}
				for _, r := range rt.instrReads(in) {
					for _, w := range writers {
						if !contains(rt.instrWrites(w), r) {
							continue
						}
						switch {
						case again && sealed[w][in]:
						case again && rt.instrIdx[w] < rt.instrIdx[in]:
							// Logix read it after this write as well.
						case again:
							return refuse("split-prefix", "a %s ahead of the rest of the rung writes %s, which the condition ahead of the mid-rung output reads; Logix read it once, before the write, and the next rung it becomes would read it again, after", w.Mnemonic, r)
						case rt.instrIdx[w] > rt.instrIdx[in]:
							return refuse("split-order", "%s reads %s, which a %s after it in the rung writes; Logix read it before the write, and the rungs the rung becomes would run the %s first", instrText(in), r, w.Mnemonic, w.Mnemonic)
						}
					}
				}
				if again {
					continue
				}
				// (c) the other way round: what it writes, an earlier rung
				// read with an instruction after it in Logix.
				for _, wr := range rt.instrWrites(in) {
					for _, e := range writers {
						if rt.instrIdx[e] > rt.instrIdx[in] && contains(rt.instrReads(e), wr) {
							return refuse("split-order", "%s writes %s, which %s after it in the rung reads; Logix wrote it first, and the rungs the rung becomes would run the %s first", instrText(in), wr, instrText(e), e.Mnemonic)
						}
					}
				}
			}
		}
		for in := range ids[j] {
			ran[in] = true
		}
	}
	return nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// sealIns are the seal-in coils among the earlier rungs, each with the
// instructions of the rung being checked whose reads of its tag it does
// not change. An earlier rung is a seal-in when it is the first n elements
// of this rung, from the same instructions, and ( X ) alone after them,
// X a whole tag those n elements read only through XIC(X). Reading them
// again after it gives the same: their condition P is monotone in X,
// P = P(0) OR (X AND P(1)) with P(0) ⇒ P(1), so after X := P, P true
// stays true and P false stays false. An XIO(X), a compare or a member of
// X breaks that; an edge on X is not a pure read, refused before this.
func (rt *routine) sealIns(earlier [][]string, earlierIDs []map[*l5x.Instr]bool, body []string, bodyIDs map[*l5x.Instr]bool) map[*l5x.Instr]map[*l5x.Instr]bool {
	out := map[*l5x.Instr]map[*l5x.Instr]bool{}
	for k, b := range earlier {
		n := len(b) - 1
		if n < 1 || n >= len(body) {
			continue
		}
		prefix := map[*l5x.Instr]bool{}
		same := true
		for i := 0; i < n && same; i++ {
			same = b[i] == body[i]
			for in := range rt.elems[b[i]] {
				prefix[in] = true
			}
		}
		coil := b[n]
		if !same || !strings.HasPrefix(coil, "( ") || !strings.HasSuffix(coil, " )") {
			continue
		}
		x := strings.TrimSpace(coil[2 : len(coil)-2])
		if x == "" || strings.ContainsAny(x, " .[") {
			continue
		}
		// The coil's own instruction: an OTE of x, the one instruction the
		// earlier rung holds beyond the shared condition.
		var ote *l5x.Instr
		for in := range earlierIDs[k] {
			if prefix[in] {
				continue
			}
			if ote != nil || !strings.EqualFold(in.Mnemonic, "OTE") || len(in.Args) != 1 || !strings.EqualFold(strings.TrimSpace(in.Args[0]), x) {
				ote = nil
				break
			}
			ote = in
		}
		if ote == nil {
			continue
		}
		key := rt.aliasBase(x)
		monotone := true
		for in := range prefix {
			if !bodyIDs[in] || !pureRead(in) || contains(rt.notXIC(in), key) {
				monotone = false
				break
			}
		}
		if monotone {
			out[ote] = prefix
		}
	}
	return out
}

// legInstrs are the instructions of a branch's legs, in text order.
func legInstrs(legs [][]l5x.Term) []*l5x.Instr {
	var out []*l5x.Instr
	for _, leg := range legs {
		out = append(out, termInstrs(leg)...)
	}
	return out
}
