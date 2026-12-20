package writer

import (
	"strings"

	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/lang/l5x"
)

// checkLate refuses the rung where the rungs the writer adds around it
// would run part of it at another point of the scan than nautilus runs it
// (l5x.NamesTag, which the import asks too):
//
//   - an output copy (`Out => t`, copyAfter) runs after the whole rung, so
//     what runs after the call and names t (a contact or a compare on it, a
//     box, another call, a coil or the rungs a TOF or CTU continues on) sees
//     t as it was before the call, where nautilus has copied at the call;
//   - a rung set ahead of the rung (a preset MOVE, a TONR's reset, an edge's
//     one-shot: rungOut.ahead) runs before the whole rung, so a write
//     earlier on the rung of what it reads, or a copy of it by a call
//     earlier on the rung, comes after it on the controller, where nautilus
//     reads it at its element.
//
// It reports whether the rung passes.
func (c *rungCtx) checkLate() bool {
	ahead := false
	for _, h := range c.pre {
		ahead = ahead || h.ahead != ""
	}
	if len(c.copies) == 0 && !ahead {
		return true
	}
	// every instruction of the rungs this rung becomes, in the order the
	// controller runs them, and the rung each sits on: pre, segments, post
	var seq []*l5x.Instr
	var rungOf []int
	texts := make([]string, 0, len(c.pre)+len(c.segments)+len(c.post))
	for _, h := range c.pre {
		texts = append(texts, h.Text)
	}
	texts = append(texts, c.segments...)
	for _, h := range c.post {
		texts = append(texts, h.Text)
	}
	for k, txt := range texts {
		terms, err := l5x.ParseRung(txt + ";")
		if err != nil {
			c.lw.diag(ruleRungOrder, c.r.Line, c.r.Name, "cannot check the order of the rungs this rung becomes (%s: %v), which copy or set ahead what the rung names; report it, with the rung", txt, err)
			return false
		}
		for _, in := range l5x.Instrs(terms) {
			seq, rungOf = append(seq, in), append(rungOf, k)
		}
	}
	nMain := len(c.pre) + len(c.segments)
	// callAt is where the call of inst runs: its instruction ahead of the
	// copies, not a reset of it
	callAt := func(inst string) int {
		for k, in := range seq {
			if rungOf[k] < nMain && len(in.Args) > 0 && strings.EqualFold(in.Args[0], inst) && !strings.EqualFold(in.Mnemonic, "RES") {
				return k
			}
		}
		return -1
	}
	// ownReset: the post rungs that reset a block (cond RES(inst)), by
	// the instance, lower case
	ownReset := map[int]map[string]bool{}
	for k, in := range seq {
		if rungOf[k] >= nMain && strings.EqualFold(in.Mnemonic, "RES") && len(in.Args) == 1 && (k+1 == len(seq) || rungOf[k+1] != rungOf[k]) {
			ownReset[rungOf[k]] = map[string]bool{strings.ToLower(in.Args[0]): true}
		}
	}
	copyRung := map[int]bool{}
	for _, cp := range c.copies {
		copyRung[nMain+cp.at] = true
	}
	for _, cp := range c.copies {
		k := callAt(cp.inst)
		if k < 0 {
			continue
		}
		// what runs between the call and its copy; the other copy rungs
		// keep the calls' order, so a second copy to t still lands last,
		// and the block's own reset is an input of the call, which reads
		// t before the copy in nautilus too
		var between []*l5x.Instr
		for j := k + 1; j < len(seq) && rungOf[j] != nMain+cp.at; j++ {
			if !copyRung[rungOf[j]] && !ownReset[rungOf[j]][strings.ToLower(cp.inst)] {
				between = append(between, seq[j])
			}
		}
		if in := l5x.NamesTag(between, cp.target, c.lw.sameTag, nil); in != nil {
			c.lw.diag(ruleRungOrder, c.r.Line, c.r.Name, "%s copies its %s to %s on a rung after this one, and %s, later on this rung, names %s: "+
				"the controller runs it with %s as it was before the call, nautilus with the call's new value; read %s.%s there, or %s on a rung after this one",
				cp.inst, cp.out, cp.target, in, cp.target, cp.target, cp.inst, cp.out, cp.target)
			return false
		}
	}
	for h, pre := range c.pre {
		if pre.ahead == "" {
			continue
		}
		// where nautilus runs it: the instruction after it that it serves,
		// the block's own (TON(t3,...)) or the contact on the edge's bit
		// (XIC(rt_r_B_Q)), on the rung or on a rung set ahead after it (an
		// enable helper)
		var ins []*l5x.Instr
		at, end := -1, -1
		for k, in := range seq {
			switch {
			case rungOf[k] == h:
				ins, end = append(ins, in), k+1
			case at < 0 && end >= 0 && rungOf[k] < nMain && len(in.Args) > 0 && strings.EqualFold(in.Args[0], pre.ahead) && !strings.EqualFold(in.Mnemonic, "RES"):
				at = k
			}
		}
		if at < 0 {
			continue
		}
		own := map[string]bool{}
		for _, t := range l5x.OperandTags(pre.ahead) {
			own[t] = true
		}
		for _, in := range ins {
			for _, a := range in.Args {
				for _, v := range l5x.OperandTags(a) {
					if own[v] {
						continue
					}
					if w := l5x.NamesTag(seq[end:at], v, c.lw.sameTag, c.lw.stores); w != nil {
						c.lw.diag(ruleRungOrder, c.r.Line, c.r.Name, "the rung %s runs ahead of this one and reads %s, which %s writes earlier on this rung: "+
							"the controller reads %s before that write, nautilus after it; set %s on a rung before this one",
							pre.Text, a, w, a, a)
						return false
					}
				}
			}
		}
		for _, cp := range c.copies {
			if k := callAt(cp.inst); k >= 0 && k < at && l5x.NamesTag(ins, cp.target, c.lw.sameTag, nil) != nil {
				c.lw.diag(ruleRungOrder, c.r.Line, c.r.Name, "the rung %s runs ahead of this one and reads %s, which %s copies from its %s earlier on this rung: "+
					"the controller reads %s before the call, nautilus after it; set %s on a rung before this one",
					pre.Text, cp.target, cp.inst, cp.out, cp.target, cp.target)
				return false
			}
		}
	}
	return true
}

// stores are the operands in may store into (l5x.Written), for a call of
// a block its instance and its Output and InOut operands (l5x.CallStores).
func (lw *lowered) stores(in *l5x.Instr) []string {
	if a := lw.aois[strings.ToLower(in.Mnemonic)]; a != nil {
		var usages []string
		for _, p := range a.Params {
			if p.isRequired() {
				usages = append(usages, p.Usage)
			}
		}
		return l5x.CallStores(in, usages)
	}
	return l5x.Written(in)
}

// sameTag gives the names one controller tag has, lower case: b, the tag
// an alias of that name stands for (an alias of an alias followed), and
// every alias of the same tag (the manifest's alias bindings).
func (lw *lowered) sameTag(b string) []string {
	resolve := func(n string) string {
		for range 8 {
			a, _, ok := ir.Lookup(lw.opts.Aliases, n)
			if !ok {
				break
			}
			if tags := l5x.OperandTags(a); len(tags) > 0 {
				n = tags[0]
			}
		}
		return strings.ToLower(n)
	}
	root := resolve(b)
	out := []string{strings.ToLower(b), root}
	for name := range lw.opts.Aliases {
		if resolve(name) == root {
			out = append(out, strings.ToLower(name))
		}
	}
	return out
}
