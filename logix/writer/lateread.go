package writer

import (
	"fmt"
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
//     t as it was before the call, where nautilus has copied at the call,
//     and what stores into the output copied there, after the call, is
//     what the controller copies;
//   - a rung set ahead of the rung (a preset MOVE, a TONR's reset, an edge's
//     one-shot: rungOut.ahead) runs before the whole rung, so a write
//     earlier on the rung of what it reads, or a copy of it by a call
//     earlier on the rung, comes after it on the controller, where nautilus
//     reads it at its element; and what it writes, read earlier on the rung
//     than its element, is the new value there, where nautilus reads the
//     one before the call;
//   - a block's reset set after the rung (a CTU's R) reads its condition
//     after the call and what follows it, so what stores into that
//     condition there (the counter's own done bit) is read after the store,
//     where nautilus reads it at the call.
//
// It reports whether the rung passes.
func (c *rungCtx) checkLate() bool {
	ahead := false
	for _, h := range c.pre {
		ahead = ahead || h.ahead != ""
	}
	if len(c.post) == 0 && len(c.mid) == 0 && !ahead {
		return true
	}
	// every instruction of the rungs this rung becomes, in the order the
	// controller runs them, and the rung each sits on: pre, segments with
	// the counters' resets after them, post; resetOf: the reset rungs, by
	// the rung, and the counter each resets
	var seq []*l5x.Instr
	var rungOf []int
	resetOf := map[int]string{}
	var texts []string
	for _, h := range c.pre {
		texts = append(texts, h.Text)
	}
	for i, seg := range c.segments {
		texts = append(texts, seg)
		for _, m := range c.mid[i] {
			resetOf[len(texts)] = m.reset
			texts = append(texts, m.Text)
		}
	}
	nMain := len(texts)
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
	// callAt is where the call of inst runs: the last block instruction on
	// it (a call after the one that copies is refused, calledAgain), not a
	// COP, a coil or a reset that names the instance
	callAt := func(inst string) int {
		at := -1
		for k, in := range seq {
			if rungOf[k] < nMain && c.lw.isCall(in, inst) {
				at = k
			}
		}
		return at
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
		// and the reset of this block or of one called ahead of it is an
		// input of that call, which reads t before the copy in nautilus too
		var between, copied []*l5x.Instr
		for j := k + 1; j < len(seq); j++ {
			r := resetOf[rungOf[j]]
			switch {
			case rungOf[j] == nMain+cp.at:
				copied = append(copied, seq[j])
			case rungOf[j] > nMain+cp.at: // after the copy on both
			case copyRung[rungOf[j]] || r != "" && callAt(r) >= 0 && callAt(r) <= k:
			default:
				between = append(between, seq[j])
			}
		}
		if in := l5x.NamesTag(between, cp.target, c.lw.aliasOf, nil); in != nil {
			by := ""
			if a := c.lw.aliasOf(cp.target); a != "" {
				by = " (an alias of " + a + ")"
			}
			way := fmt.Sprintf("read %s.%s there, or %s on a rung after this one", cp.inst, cp.out, cp.target)
			if l5x.NamesTag([]*l5x.Instr{in}, cp.target, c.lw.aliasOf, c.lw.stores) != nil {
				way = fmt.Sprintf("write %s on a rung after this one", cp.target)
			}
			c.lw.diag(ruleRungOrder, c.r.Line, c.r.Name, "%s copies its %s to %s on a rung after this one, and %s, later on this rung, names %s%s: "+
				"the controller runs it with %s as it was before the call, nautilus with the call's new value; %s",
				cp.inst, cp.out, cp.target, in, cp.target, by, cp.target, way)
			return false
		}
		// what the copy reads of the block, stored into before the copy:
		// the controller copies that store, nautilus the call's value
		for _, in := range copied {
			for _, a := range in.Args {
				if b := l5x.OperandTags(a); len(b) == 0 || b[0] != strings.ToLower(cp.inst) || strings.HasSuffix(strings.ToLower(a), ".enablein") {
					continue
				}
				if w := l5x.NamesTag(between, a, c.lw.aliasOf, c.lw.stores); w != nil {
					c.lw.diag(ruleRungOrder, c.r.Line, c.r.Name, "%s copies its %s to %s on a rung after this one, and %s, later on this rung, writes %s: "+
						"the controller copies that write to %s, nautilus the call's value; write %s on a rung after this one",
						cp.inst, cp.out, cp.target, w, a, cp.target, a)
					return false
				}
			}
		}
	}
	// a block's reset set after the rung (cond RES(inst), a CTU's R) reads
	// its condition after the call and what follows it, nautilus at the
	// call: nothing in between may store what it reads, the call included.
	// The resets and the copies of the calls ahead of it are inputs nautilus
	// has given it too.
	for h := range texts {
		inst, ok := resetOf[h]
		k := callAt(inst)
		if !ok || k < 0 {
			continue
		}
		var between, cond []*l5x.Instr
		for j := k; j < len(seq) && rungOf[j] <= h; j++ {
			if r := resetOf[rungOf[j]]; rungOf[j] == h {
				cond = append(cond, seq[j])
			} else if !copyRung[rungOf[j]] && (r == "" || callAt(r) < 0 || callAt(r) >= k) {
				between = append(between, seq[j])
			}
		}
		for _, in := range cond {
			for _, a := range in.Args {
				if !l5x.PureRead(in) {
					break // the reset itself
				}
				if b, _ := splitRef(inst); strings.EqualFold(a, inst+".DN") && c.lw.hasResetAfter(b) {
					continue // a timer's own done bit: only its TON and this RES write it: checkResetReaders refuses any other write of the timer on the TON's rung, and any reader outside it
				}
				if w := l5x.NamesTag(between, a, c.lw.aliasOf, c.lw.stores); w != nil {
					alias := ""
					if b := c.lw.aliasOf(a); b != "" {
						alias = " (an alias of " + b + ")"
					}
					c.lw.diag(ruleRungOrder, c.r.Line, c.r.Name, "%s's reset runs on the rung %s, after this one, and reads %s%s, which %s writes at or after the call: "+
						"the controller resets on %s as that write leaves it, nautilus on %s as it was at the call; read it into a BOOL on a rung before this one and bind the reset to that BOOL",
						inst, texts[h], a, alias, w, a, a)
					return false
				}
			}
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
			case at < 0 && end >= 0 && rungOf[k] < nMain && (c.lw.isCall(in, pre.ahead) || strings.EqualFold(in.Mnemonic, "XIC") && strings.EqualFold(in.Args[0], pre.ahead)):
				at = k
			}
		}
		if at < 0 {
			continue
		}
		own := ""
		if b := l5x.OperandTags(pre.ahead); len(b) > 0 {
			own = b[0]
		}
		for _, in := range ins {
			for _, a := range in.Args {
				if b := l5x.OperandTags(a); len(b) == 0 || b[0] == own {
					continue
				}
				if w := l5x.NamesTag(seq[end:at], a, c.lw.aliasOf, c.lw.stores); w != nil {
					c.lw.diag(ruleRungOrder, c.r.Line, c.r.Name, "the rung %s runs ahead of this one and reads %s, which %s writes earlier on this rung: "+
						"the controller reads %s before that write, nautilus after it; set %s on a rung before this one",
						pre.Text, a, w, a, a)
					return false
				}
			}
		}
		for _, cp := range c.copies {
			if k := callAt(cp.inst); k >= 0 && k < at && l5x.NamesTag(ins, cp.target, c.lw.aliasOf, nil) != nil {
				c.lw.diag(ruleRungOrder, c.r.Line, c.r.Name, "the rung %s runs ahead of this one and reads %s, which %s copies from its %s earlier on this rung: "+
					"the controller reads %s before the call, nautilus after it; set %s on a rung before this one",
					pre.Text, cp.target, cp.inst, cp.out, cp.target, cp.target)
				return false
			}
		}
		// what it stores, read after it and ahead of where nautilus runs
		// it: the controller reads the new value there, nautilus the old
		// one (a rung set ahead for the same element is part of that set)
		var after []*l5x.Instr
		for k := end; k < at; k++ {
			if rungOf[k] >= len(c.pre) || c.pre[rungOf[k]].ahead != pre.ahead {
				after = append(after, seq[k])
			}
		}
		for _, in := range ins {
			for _, w := range c.lw.stores(in) {
				if r := l5x.NamesTag(after, w, c.lw.aliasOf, nil); r != nil {
					c.lw.diag(ruleRungOrder, c.r.Line, c.r.Name, "the rung %s runs ahead of this one and writes %s, which %s reads earlier on this rung than %s: "+
						"the controller reads %s as that rung leaves it, nautilus as it was before the call; make that read on a rung before this one, into a tag this rung reads",
						pre.Text, w, r, pre.ahead, w)
					return false
				}
			}
		}
	}
	return true
}

// isCall reports that in is a call of block instance inst: a timer's or a
// counter's instruction, or an Add-On Instruction's, on it.
func (lw *lowered) isCall(in *l5x.Instr, inst string) bool {
	if len(in.Args) == 0 || !strings.EqualFold(in.Args[0], inst) {
		return false
	}
	switch m := strings.ToUpper(in.Mnemonic); m {
	case "TON", "TOF", "CTU":
		return true
	}
	return lw.aois[strings.ToLower(in.Mnemonic)] != nil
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

// aliasOf is what the manifest binds alias b to, "" for a tag that is no
// alias.
func (lw *lowered) aliasOf(b string) string {
	a, _, _ := ir.Lookup(lw.opts.Aliases, b)
	return a
}
