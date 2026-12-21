package writer

import (
	"fmt"
	"slices"
	"strings"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/lang/ld"
	"github.com/joyautomation/nautilus/logix/pragma"
)

// The structural round trip (logix-authoring.md §5.2): source → writer →
// L5X → lang/l5x reader → ladder graph, compared with the source graph
// modulo the rewrites the package doc lists. The reader is corpus-tested
// against real exports, so a writer that produces text the reader cannot
// turn back into the source's shape has produced text Logix would not
// have — and this finds it with no Rockwell software in the loop.
//
// The comparator is deliberately a second implementation of the mapping:
// it walks the GRAPH and asks "is this what the rewrite says should be
// here?", while the writer builds TEXT. A spacing, paren or ordering bug
// in the writer shows up as a mismatch here; a shared wrong decision
// about Logix semantics does not, which is what the behavioural harness
// (§5.5) is for.

// RoundTrip writes src, reads the L5X back and compares. It returns the
// L5X, every mismatch found, and an error for a source that does not
// write at all (a rule fired, or it does not parse).
func RoundTrip(src string, opts Options) (doc []byte, problems []string, err error) {
	m, err := ld.Graph(src, opts.Libs...)
	if err != nil {
		return nil, nil, err
	}
	doc, diags, err := Write(src, opts)
	if err != nil {
		return nil, nil, err
	}
	if len(diags) > 0 {
		return nil, nil, fmt.Errorf("source does not write: %s", diags[0])
	}
	return roundTripDoc(m, doc, opts)
}

// roundTripDoc compares doc, an L5X the writer wrote for m, with m.
func roundTripDoc(m *ld.Model, doc []byte, opts Options) ([]byte, []string, error) {
	opts = opts.withDefaults(m.Name)
	f, err := l5x.Parse(doc)
	if err != nil {
		return doc, nil, fmt.Errorf("emitted L5X does not parse: %w", err)
	}
	got, err := l5x.Ladder(f, l5x.LadderOptions{Routine: opts.Program + "/" + opts.Routine})
	if err != nil {
		return doc, nil, fmt.Errorf("emitted L5X renders no ladder: %w", err)
	}
	c := &cmp{src: m, got: got.Rungs, types: map[string]string{}, opts: opts, file: f, clockTag: map[string]bool{}}
	for _, v := range m.Vars {
		c.types[strings.ToLower(v.Name)] = strings.ToUpper(strings.TrimSpace(v.Type))
	}
	notes := map[int]string{}
	for _, cm := range m.Comments {
		notes[cm.EndLine+1] = cm.Text
	}
	clocks := map[string]bool{}
	for k, t := range c.types {
		if t == localTimeType {
			clocks[k] = true
		}
	}
	c.clockFold = foldableClocks(m.Rungs, clocks, "")
	for _, r := range m.Rungs {
		c.rung(r, notes[r.Line])
	}
	if c.pos < len(c.got) {
		c.problemf("", "%d unexpected rung(s) after the last source rung; first: %+v", len(c.got)-c.pos, c.got[c.pos].Elements)
	}
	c.tags()
	return doc, c.problems, nil
}

type cmp struct {
	src      *ld.Model
	got      []ld.Rung
	pos      int // next got rung to consume
	types    map[string]string
	opts     Options
	file     *l5x.File
	problems []string

	// per source rung
	cur    []ld.Element // the got rung's condition elements being matched
	idx    int
	outs   []string // helper edge outputs, in element order
	resets []string // RES rungs expected after, as "ref|inst"
	seen   map[string]int
	// legHead mirrors the writer's: set while inside the legs of a branch
	// that takes power from the rail.
	legHead bool
	// clockTag: a LOCAL_TIME instance something reads as a tag (a call
	// that did not fold, a member read), so its DINT[7] must exist.
	clockTag  map[string]bool
	clockFold map[string]bool
	// limits: the LIMITs the rung's header names that no fold has used.
	limits limitBudget
	// ons: the ONS markers of the rung's header (@logix ONS x=st), taken
	// in the writer's order; headONS: the storage bits the head edges
	// took, by edge tag, for series to find.
	ons     []onsMark
	headONS map[string][]string
}

// takeONS mirrors the writer's: the storage bit the header names for the
// edge on ref, as the L5X spells it.
func (c *cmp) takeONS(ref string) (string, bool) {
	for i := range c.ons {
		if m := &c.ons[i]; !m.used && norm(m.Edge) == norm(ref) {
			m.used = true
			return c.logixRef(m.Storage), true
		}
	}
	return "", false
}

func (c *cmp) problemf(rung, format string, a ...any) {
	msg := fmt.Sprintf(format, a...)
	if rung != "" {
		msg = "rung " + rung + ": " + msg
	}
	c.problems = append(c.problems, msg)
}

func (c *cmp) take(rung string) (ld.Rung, bool) {
	if c.pos >= len(c.got) {
		c.problemf(rung, "L5X ran out of rungs")
		return ld.Rung{}, false
	}
	r := c.got[c.pos]
	c.pos++
	return r, true
}

// logixRef is the operand spelling the rewrites call for, under the
// controller's names.
func (c *cmp) logixRef(ref string) string { return l5x.LogixNames(c.rewritten(ref), false) }

func (c *cmp) rewritten(ref string) string {
	base, rest := splitRef(ref)
	if rest == "" || rest[0] == '[' {
		return ref
	}
	if c.types[strings.ToLower(base)] == localTimeType {
		c.clockTag[strings.ToLower(base)] = true
		if k, ok := localTimeIndex[strings.ToUpper(rest[1:])]; ok {
			return fmt.Sprintf("%s[%d]", base, k)
		}
		return ref
	}
	st := blockTypes[c.types[strings.ToLower(base)]]
	if st == "" {
		return ref
	}
	if to, ok := memberRewrite[st][strings.ToUpper(rest[1:])]; ok {
		return base + "." + to
	}
	return ref
}

func (c *cmp) rung(r ld.Rung, notes string) {
	c.outs, c.resets, c.seen = nil, nil, map[string]int{}
	c.ons, c.headONS = onsMarks(r.Comment), map[string][]string{}
	c.limits = newLimitBudget(r.Comment)
	c.helpers(r, r.Elements, true)
	gr, ok := c.take(r.Name)
	if !ok {
		return
	}
	if want := rungComment(notes, r.Comment); gr.Comment != want {
		c.problemf(r.Name, "comment %q, want %q", gr.Comment, want)
	}
	c.cur, c.idx = gr.Elements, 0
	// A rung that ends in a branch of coil-only legs, `A [ ( X ) | ( Y ) ]`,
	// is written as Logix writes parallel outputs, `XIC(A)[OTE(X) ,OTE(Y) ]`,
	// and lang/l5x reads that back as the rung's trailing coils.
	body, zone := splitOutputBranches(r.Elements, r.Coils)
	coils := append(zone, r.Coils...)
	c.series(r, body, true, len(coils) == 0)
	if instr, edge, storage, ok := carriedOneShot(coils, r.Comment); ok {
		// ( P q ) ( st ) an import carried: OSR(st,q), an element and no coil
		want := c.logixRef(storage.Ref) + ", " + c.logixRef(edge.Ref)
		if g, ok := c.next(r); ok && (g.Kind != "fn" || g.Fn != instr || g.Args != want) {
			c.problemf(r.Name, "element %+v, want %s(%s) for ( %s %s ) ( %s )", g, instr, want, edge.Mode, edge.Ref, storage.Ref)
		}
		coils = nil
	} else if len(coils) == 1 && (coils[0].Mode == "P" || coils[0].Mode == "N") {
		coils = c.edgeCoil(r, coils[0])
	} else if hasEdgeCoil(coils) {
		coils = c.edgeLegs(r, coils)
	}
	if c.idx < len(c.cur) {
		c.problemf(r.Name, "%d unexpected element(s) at the end of the rung: %+v", len(c.cur)-c.idx, c.cur[c.idx:])
	}
	last := c.got[c.pos-1]
	if len(last.Coils) != len(coils) {
		c.problemf(r.Name, "%d coil(s), want %d", len(last.Coils), len(coils))
	} else {
		for i, sc := range coils {
			gc := last.Coils[i]
			if gc.Ref != c.logixRef(sc.Ref) || gc.Mode != sc.Mode {
				c.problemf(r.Name, "coil %d is %s%q, want %s%q", i, gc.Mode, gc.Ref, sc.Mode, c.logixRef(sc.Ref))
			}
		}
	}
	for _, rs := range c.resets {
		c.resetRung(r, rs)
	}
}

// resetRung matches the next rung against a counter's reset rs, "ref|inst":
// XIC(ref) and CLR(inst.ACC)OTU(inst.DN), or RES(inst) (reset: RES).
func (c *cmp) resetRung(r ld.Rung, rs string) {
	ref, inst, _ := strings.Cut(rs, "|")
	hr, ok := c.take(r.Name)
	if !ok {
		return
	}
	e, k := hr.Elements, hr.Coils
	res := len(e) == 2 && len(k) == 0 && e[1].Kind == "fn" && e[1].Fn == "RES" && e[1].Args == inst
	clr := len(e) == 2 && len(k) == 1 && e[1].Kind == "fn" && e[1].Fn == "CLR" && e[1].Args == inst+".ACC" && k[0].Mode == "R" && k[0].Ref == inst+".DN"
	if len(e) == 0 || e[0].Kind != "contact" || e[0].Ref != ref || e[0].Neg || !res && !clr {
		c.problemf(r.Name, "expected the reset rung XIC(%s)CLR(%s.ACC)OTU(%s.DN), got %+v / %+v", ref, inst, inst, e, k)
	}
}

// edgeCoil consumes a rung's lone trailing edge coil: ( P X ) is written
// ONS(st)OTE(X), which reads back as an ONS element and the plain coil X;
// ( N X ) is OSF(st,X), an element and no coil. st is named after every
// edge and mid-rung edge coil ahead of it, as the writer names it. It
// returns the coils the rung then reads back as.
func (c *cmp) edgeCoil(r ld.Rung, ec ld.Element) []ld.Element {
	if ec.Mode == "P" {
		if st, ok := c.takeONS(ec.Ref); ok {
			// an import's <cond>ONS(st)OTE(X): the header's storage bit
			if g, ok := c.next(r); ok && (g.Kind != "fn" || g.Fn != "ONS" || g.Args != st) {
				c.problemf(r.Name, "element %+v, want ONS(%s) for ( P %s )", g, st, ec.Ref)
			}
			return []ld.Element{{Kind: "coil", Ref: ec.Ref}}
		}
	}
	kind, fn := "rt", "ONS"
	if ec.Mode == "N" {
		kind, fn = "ft", "OSF"
	}
	base := kind + "_" + sanitizeIdent(edgeRung(r)) + "_" + sanitizeIdent(ec.Ref)
	st := base
	if n := c.seen[strings.ToLower(base)]; n > 0 {
		st = fmt.Sprintf("%s_%d", base, n+1)
	}
	c.seen[strings.ToLower(base)]++
	want := st
	if ec.Mode == "N" {
		want = st + ", " + c.logixRef(ec.Ref)
	}
	if g, ok := c.next(r); ok && (g.Kind != "fn" || g.Fn != fn || g.Args != want) {
		c.problemf(r.Name, "element %+v, want %s(%s) for ( %s %s )", g, fn, want, ec.Mode, ec.Ref)
	}
	if ec.Mode == "N" {
		return nil
	}
	return []ld.Element{{Kind: "coil", Ref: ec.Ref}}
}

func hasEdgeCoil(coils []ld.Element) bool {
	for _, e := range coils {
		if e.Mode == "P" || e.Mode == "N" {
			return true
		}
	}
	return false
}

// edgeLegs consumes the output branch a rung with an edge coil among
// several trailing coils is written as: one leg per coil, in coil order,
// each a lone OTE/OTL/OTU or OSR/OSF element (lang/l5x does not read a
// branch with an edge leg back as coils). It returns no coils.
func (c *cmp) edgeLegs(r ld.Rung, coils []ld.Element) []ld.Element {
	g, ok := c.next(r)
	if !ok {
		return nil
	}
	if g.Kind != "branch" || len(g.Legs) != len(coils) {
		c.problemf(r.Name, "element %+v, want an output branch of %d legs", g, len(coils))
		return nil
	}
	for i, ec := range coils {
		fn, args := "OTE", c.logixRef(ec.Ref)
		switch ec.Mode {
		case "S":
			fn = "OTL"
		case "R":
			fn = "OTU"
		case "P", "N":
			kind := "rt"
			fn = "OSR"
			if ec.Mode == "N" {
				kind, fn = "ft", "OSF"
			}
			base := kind + "_" + sanitizeIdent(edgeRung(r)) + "_" + sanitizeIdent(ec.Ref)
			st := base
			if n := c.seen[strings.ToLower(base)]; n > 0 {
				st = fmt.Sprintf("%s_%d", base, n+1)
			}
			c.seen[strings.ToLower(base)]++
			args = st + ", " + args
		}
		leg := g.Legs[i]
		if len(leg) != 1 || leg[0].Kind != "fn" || leg[0].Fn != fn || leg[0].Args != args {
			c.problemf(r.Name, "output leg %d is %+v, want %s(%s)", i, leg, fn, args)
		}
	}
	return nil
}

// splitOutputBranches peels off the trailing branches whose every leg is
// one plain, set or reset coil: lang/l5x reads those as the rung's coil
// zone (splitCoils). An edge coil ahead in the trailing run is written
// with ONS, which ends the zone, so then nothing is peeled.
func splitOutputBranches(elems, trailing []ld.Element) (body, zone []ld.Element) {
	for _, t := range trailing {
		if t.Mode == "P" || t.Mode == "N" {
			return elems, nil
		}
	}
	i := len(elems)
	for i > 0 && isOutputBranch(elems[i-1]) {
		i--
	}
	for _, b := range elems[i:] {
		for _, leg := range b.Legs {
			zone = append(zone, leg[0])
		}
	}
	return elems[:i], zone
}

func isOutputBranch(e ld.Element) bool {
	if e.Kind != "branch" || len(e.Legs) == 0 {
		return false
	}
	for _, leg := range e.Legs {
		if len(leg) != 1 || leg[0].Kind != "coil" || (leg[0].Mode != "" && leg[0].Mode != "S" && leg[0].Mode != "R") {
			return false
		}
	}
	return true
}

// helpers consumes the helper rungs a source rung puts before itself, in
// element order: an OSR/OSF rung per edge away from the head, a MOVE rung
// per variable preset. It also notes the RES rungs expected after.
func (c *cmp) helpers(r ld.Rung, elems []ld.Element, top bool) {
	for i, e := range elems {
		switch e.Kind {
		case "branch":
			inherited := c.legHead
			c.legHead = top && i == 0 || !top && inherited && i == 0
			for _, leg := range e.Legs {
				c.helpers(r, leg, false)
			}
			c.legHead = inherited
		case "edge":
			head := top && i == 0 || !top && c.legHead && i == 0
			if head {
				if st, ok := c.takeONS(e.Ref); ok {
					// XIC(x)ONS(st) / XIO(x)ONS(st) in place: no helper, no name
					c.headONS[norm(e.Ref)] = append(c.headONS[norm(e.Ref)], st)
					continue
				}
			}
			if e.Mode == "P" && head {
				c.seen[strings.ToLower("rt_"+sanitizeIdent(edgeRung(r))+"_"+sanitizeIdent(e.Ref))]++
				continue
			}
			kind, instr := "rt", "OSR"
			if e.Mode == "N" {
				kind, instr = "ft", "OSF"
			}
			base := kind + "_" + sanitizeIdent(edgeRung(r)) + "_" + sanitizeIdent(e.Ref)
			n := c.seen[strings.ToLower(base)]
			c.seen[strings.ToLower(base)]++
			st := base
			if n > 0 {
				st = fmt.Sprintf("%s_%d", base, n+1)
			}
			out := st + "_Q"
			c.outs = append(c.outs, out)
			hr, ok := c.take(r.Name)
			if !ok {
				return
			}
			want := fmt.Sprintf("%s, %s", st, out)
			if len(hr.Elements) != 2 || len(hr.Coils) != 0 ||
				hr.Elements[0].Kind != "contact" || hr.Elements[0].Ref != c.logixRef(e.Ref) || hr.Elements[0].Neg ||
				hr.Elements[1].Kind != "fn" || hr.Elements[1].Fn != instr || hr.Elements[1].Args != want {
				c.problemf(r.Name, "expected the edge helper XIC(%s)%s(%s), got %+v / %+v", e.Ref, instr, want, hr.Elements, hr.Coils)
			}
		case "fb":
			for _, a := range splitArgs(e.Args) {
				pin, val, isOut, ok := splitBinding(a)
				if !ok || isOut {
					continue
				}
				switch strings.ToUpper(pin) {
				case "PT", "PV":
					if isRef(val) {
						hr, ok := c.take(r.Name)
						if !ok {
							return
						}
						want := c.logixRef(val) + ", " + l5x.LogixName(e.Inst) + ".PRE"
						if len(hr.Elements) != 1 || len(hr.Coils) != 0 || hr.Elements[0].Kind != "fn" || hr.Elements[0].Fn != "MOVE" || hr.Elements[0].Args != want {
							c.problemf(r.Name, "expected the preset helper MOVE(%s), got %+v / %+v", want, hr.Elements, hr.Coils)
						}
					}
				case "R":
					c.resets = append(c.resets, c.logixRef(val)+"|"+l5x.LogixName(e.Inst))
				case "RESET":
					// TONR: the RES rung runs ahead of the timer's rung,
					// or right after it (reset: after).
					if n := len(c.got) - c.pos; n > 0 {
						nx := c.got[c.pos].Elements
						if m := len(nx); m == 0 || nx[m-1].Fn != "RES" || nx[m-1].Args != l5x.LogixName(e.Inst) {
							c.resets = append(c.resets, c.logixRef(val)+"|"+l5x.LogixName(e.Inst))
							continue
						}
					}
					hr, ok := c.take(r.Name)
					if !ok {
						return
					}
					n := len(hr.Elements)
					if n == 0 || hr.Elements[n-1].Kind != "fn" || hr.Elements[n-1].Fn != "RES" || hr.Elements[n-1].Args != l5x.LogixName(e.Inst) {
						c.problemf(r.Name, "expected the reset rung …RES(%s) ahead of the TONR, got %+v", e.Inst, hr.Elements)
					}
				}
			}
		}
	}
}

// wantLimit matches the one LIMIT a named pair or branch folds into.
func (c *cmp) wantLimit(r ld.Rung, ops [3]string) {
	g, ok := c.next(r)
	if !ok {
		return
	}
	want := c.logixRef(ops[0]) + ", " + c.logixRef(ops[1]) + ", " + c.logixRef(ops[2])
	if g.Kind != "fn" || g.Fn != "LIMIT" || g.Args != want {
		c.problemf(r.Name, "element %+v, want LIMIT(%s)", g, want)
	}
}

func (c *cmp) next(r ld.Rung) (ld.Element, bool) {
	if c.idx >= len(c.cur) {
		c.problemf(r.Name, "L5X rung ends early; source still has elements")
		return ld.Element{}, false
	}
	e := c.cur[c.idx]
	c.idx++
	return e, true
}

// series matches one source series against the got elements under the
// cursor. noCoils tells whether the series ends at the right rail: the
// rung's own on a rung with no coils after it, a leg of a branch that
// ends such a series (a block that is the very last thing there carries
// no DN contact).
func (c *cmp) series(r ld.Rung, elems []ld.Element, top, noCoils bool) {
	skip := 0
	for i, e := range elems {
		if skip > 0 {
			skip--
			continue
		}
		last := i == len(elems)-1
		switch e.Kind {
		case "contact":
			g, ok := c.next(r)
			if !ok {
				return
			}
			if g.Kind != "contact" || g.Ref != c.logixRef(e.Ref) || g.Neg != e.Neg {
				c.problemf(r.Name, "element %+v, want contact %q neg=%v", g, c.logixRef(e.Ref), e.Neg)
			}
		case "fn":
			if i+1 < len(elems) {
				if ops, ok := pairShape(e, elems[i+1]); ok && c.limits.take("pair", ops) {
					c.wantLimit(r, ops)
					skip = 1
					continue
				}
			}
			g, ok := c.next(r)
			if !ok {
				return
			}
			if isFirstScan(e.Fn, e.Args) {
				if g.Kind != "contact" || g.Ref != firstScanFlag || g.Neg != e.Neg {
					c.problemf(r.Name, "element %+v, want contact %s neg=%v", g, firstScanFlag, e.Neg)
				}
				continue
			}
			fn := strings.ToUpper(e.Fn)
			if e.Neg {
				fn = compareComplement[fn]
			}
			expr := false
			var args []string
			for _, a := range splitArgs(e.Args) {
				a = strings.TrimSpace(a)
				if !numRe.MatchString(a) && !isRef(a) {
					expr = true
				}
				args = append(args, c.logixRef(a))
			}
			if expr {
				if g.Kind != "fn" || g.Fn != "CMP" || !strings.Contains(g.Args, cmpOp[fn]) {
					c.problemf(r.Name, "element %+v, want CMP(… %s …)", g, cmpOp[fn])
				}
				continue
			}
			want := strings.Join(args, ", ")
			if g.Kind != "fn" || g.Fn != fn || g.Args != want {
				c.problemf(r.Name, "element %+v, want %s(%s)", g, fn, want)
			}
		case "edge":
			if q := c.headONS[norm(e.Ref)]; len(q) > 0 && (top && i == 0 && c.idx == 0 && c.pos > 0 || !top && c.legHead && i == 0) {
				c.headONS[norm(e.Ref)] = q[1:]
				g1, ok := c.next(r)
				if !ok {
					return
				}
				g2, ok := c.next(r)
				if !ok {
					return
				}
				if g1.Kind != "contact" || g1.Ref != c.logixRef(e.Ref) || g1.Neg != (e.Mode == "N") || g2.Kind != "fn" || g2.Fn != "ONS" || g2.Args != q[0] {
					c.problemf(r.Name, "elements %+v %+v, want the carried one-shot on %s%s, ONS(%s)", g1, g2, e.Mode, e.Ref, q[0])
				}
				continue
			}
			if e.Mode == "P" && (top && i == 0 && c.idx == 0 && c.pos > 0 || !top && c.legHead && i == 0) {
				g1, ok := c.next(r)
				if !ok {
					return
				}
				g2, ok := c.next(r)
				if !ok {
					return
				}
				st := "rt_" + sanitizeIdent(edgeRung(r)) + "_" + sanitizeIdent(e.Ref)
				if g1.Kind != "contact" || g1.Ref != c.logixRef(e.Ref) || g1.Neg || g2.Kind != "fn" || g2.Fn != "ONS" || g2.Args != st {
					c.problemf(r.Name, "elements %+v %+v, want XIC(%s)ONS(%s)", g1, g2, e.Ref, st)
				}
				continue
			}
			if len(c.outs) == 0 {
				c.problemf(r.Name, "edge %s%s has no helper output to read", e.Mode, e.Ref)
				return
			}
			out := c.outs[0]
			c.outs = c.outs[1:]
			g, ok := c.next(r)
			if !ok {
				return
			}
			if g.Kind != "contact" || g.Ref != out || g.Neg {
				c.problemf(r.Name, "element %+v, want the edge output XIC(%s)", g, out)
			}
		case "coil":
			// A coil mid-rung or in a leg: OTE / OTL / OTU in place, an
			// edge coil OSR / OSF on its storage bit, named in walk order
			// as the writer names it.
			g, ok := c.next(r)
			if !ok {
				return
			}
			fn, want := map[string]string{"": "OTE", "S": "OTL", "R": "OTU"}[e.Mode], c.logixRef(e.Ref)
			if e.Mode == "P" || e.Mode == "N" {
				kind := "rt"
				fn = "OSR"
				if e.Mode == "N" {
					kind, fn = "ft", "OSF"
				}
				base := kind + "_" + sanitizeIdent(edgeRung(r)) + "_" + sanitizeIdent(e.Ref)
				st := base
				if n := c.seen[strings.ToLower(base)]; n > 0 {
					st = fmt.Sprintf("%s_%d", base, n+1)
				}
				c.seen[strings.ToLower(base)]++
				want = st + ", " + want
			}
			if g.Kind != "fn" || g.Fn != fn || g.Args != want {
				c.problemf(r.Name, "element %+v, want %s(%s)", g, fn, want)
			}
		case "assign":
			as, err := ld.ParseAssignments(e.Text)
			if err != nil {
				c.problemf(r.Name, "assignment %q: %v", e.Text, err)
				continue
			}
			// A marked copy run (copy.go) is one COP/CPS for all of it.
			runs := copyRuns(as)
			for i := 0; i < len(as); i++ {
				a := as[i]
				if run, ok := runs[i]; ok {
					i = run.end
				}
				g, ok := c.next(r)
				if !ok {
					return
				}
				target := c.logixRef(a.Target)
				if g.Kind != "fn" || !assigns(a, g.Fn) || !containsOperand(g.Args, target) {
					c.problemf(r.Name, "element %+v, want a data instruction writing %s", g, target)
				}
			}
		case "branch":
			if ops, ok := branchShape(e); ok && c.limits.take("branch", ops) {
				c.wantLimit(r, ops)
				continue
			}
			g, ok := c.next(r)
			if !ok {
				return
			}
			if g.Kind != "branch" || len(g.Legs) != len(e.Legs) {
				c.problemf(r.Name, "element %+v, want a branch of %d legs", g, len(e.Legs))
				continue
			}
			saved, savedIdx := c.cur, c.idx
			inherited := c.legHead
			c.legHead = top && i == 0 && savedIdx == 1 && c.pos > 0 || !top && inherited && i == 0
			for li, leg := range e.Legs {
				c.cur, c.idx = g.Legs[li], 0
				c.series(r, leg, false, last && noCoils)
				if c.idx < len(c.cur) {
					c.problemf(r.Name, "branch leg %d has %d extra element(s)", li, len(c.cur)-c.idx)
				}
			}
			c.legHead = inherited
			c.cur, c.idx = saved, savedIdx
		case "fb":
			g, ok := c.next(r)
			if !ok {
				return
			}
			typ := strings.ToUpper(e.Type)
			if typ == pulseType {
				// an import's one-shot: an ONS on the header's storage bit
				if st, ok := c.takeONS(e.Inst); !ok || g.Kind != "fn" || g.Fn != "ONS" || g.Args != st {
					c.problemf(r.Name, "element %+v, want ONS(%s) for %s:%s", g, st, e.Inst, e.Type)
				}
				continue
			}
			if typ == setClockType {
				if src, why := setClockSource(e.Args); why != "" {
					c.problemf(r.Name, "SET_CLOCK %s: %s", e.Inst, why)
				} else if want := "WallClockTime, , LocalDateTime, " + src; g.Kind != "fn" || g.Fn != "SSV" || g.Args != want {
					c.problemf(r.Name, "element %+v, want SSV(%s)", g, want)
				}
				continue
			}
			if typ == localTimeType {
				dest, copyTo := e.Inst+"[0]", ""
				if i+1 < len(elems) && elems[i+1].Kind == "assign" {
					if d, ok := localTimeCopy(e.Inst, elems[i+1].Text); ok {
						skip = 1
						if c.clockFold[strings.ToLower(e.Inst)] {
							dest = d
						} else {
							copyTo = d
						}
					}
				}
				if dest == e.Inst+"[0]" {
					c.clockTag[strings.ToLower(e.Inst)] = true
				}
				if want := "WallClockTime, , LocalDateTime, " + dest; g.Kind != "fn" || g.Fn != "GSV" || g.Args != want {
					c.problemf(r.Name, "element %+v, want GSV(%s)", g, want)
				}
				// The writer refused a call whose bindings do not read, so
				// the ones that remain are copied in order.
				outs, _ := localTimeOuts(e.Args)
				for _, o := range outs {
					mv, ok := c.next(r)
					if !ok {
						return
					}
					fn, args := localTimeOutCopy(e.Inst, o, c.logixRef(o.target))
					if mv.Kind != "fn" || mv.Fn != fn || mv.Args != args {
						c.problemf(r.Name, "element %+v, want %s(%s)", mv, fn, args)
					}
				}
				if copyTo != "" {
					m := localTimeElemRe.FindStringSubmatch(copyTo)
					k := atoi(m[2])
					for j := 0; j < 7; j++ {
						mv, ok := c.next(r)
						if !ok {
							return
						}
						if want := fmt.Sprintf("%s[%d], %s[%d]", e.Inst, j, m[1], k+j); mv.Kind != "fn" || mv.Fn != "MOVE" || mv.Args != want {
							c.problemf(r.Name, "element %+v, want MOVE(%s)", mv, want)
						}
					}
				}
				continue
			}
			if typ == "TONR" {
				typ = "TON"
			}
			if g.Kind != "fb" || g.Inst != l5x.LogixName(e.Inst) || g.Type != typ || g.Args != "?, ?" {
				c.problemf(r.Name, "element %+v, want %s(%s,?,?)", g, typ, l5x.LogixName(e.Inst))
			}
			if last && noCoils {
				continue
			}
			if splitsRung(typ) {
				// The rung must end here and the next one open with DN.
				if c.idx < len(c.cur) {
					c.problemf(r.Name, "a %s should end its rung; %d element(s) follow", typ, len(c.cur)-c.idx)
				}
				if len(c.got[c.pos-1].Coils) != 0 {
					c.problemf(r.Name, "a %s's rung should carry no coils", typ)
				}
				// a counter's reset rung comes right after its rung
				for i, rs := range c.resets {
					if strings.HasSuffix(rs, "|"+l5x.LogixName(e.Inst)) {
						c.resetRung(r, rs)
						c.resets = append(c.resets[:i], c.resets[i+1:]...)
						break
					}
				}
				nr, ok := c.take(r.Name)
				if !ok {
					return
				}
				if nr.Comment != "" {
					c.problemf(r.Name, "continuation rung carries a comment %q", nr.Comment)
				}
				c.cur, c.idx = nr.Elements, 0
			}
			d, ok := c.next(r)
			if !ok {
				return
			}
			if dn := l5x.LogixName(e.Inst) + ".DN"; d.Kind != "contact" || d.Ref != dn || d.Neg {
				c.problemf(r.Name, "element %+v after %s, want XIC(%s)", d, e.Inst, dn)
			}
		}
	}
}

// tags checks that every declared variable landed as a tag of the right
// type, scope and preset, and that nothing else did except the generated
// edge tags the rungs reference.
func (c *cmp) tags() {
	byScope := map[string]map[string]*l5x.Tag{}
	for _, t := range c.file.Controller.Tags {
		add(byScope, "", t)
	}
	for _, p := range c.file.Controller.Programs {
		for _, t := range p.Tags {
			add(byScope, p.Name, t)
		}
	}
	presets := c.presets()
	expected := map[string]bool{}
	for _, v := range c.src.Vars {
		scope := ""
		if strings.EqualFold(v.Section, "VAR") {
			scope = c.opts.Program
		}
		name := l5x.LogixName(v.Name)
		expected[scope+"/"+name] = true
		t := byScope[scope][name]
		if strings.EqualFold(strings.TrimSpace(v.Type), pulseType) {
			if t != nil {
				c.problemf("", "R_TRIG %s has a tag; its call is an ONS on the storage bit the header names", v.Name)
			}
			continue
		}
		if strings.EqualFold(strings.TrimSpace(v.Type), setClockType) {
			if t != nil {
				c.problemf("", "SET_CLOCK %s has a tag; every call is an SSV", v.Name)
			}
			continue
		}
		if isLocalTime(v.Type) {
			switch {
			case t == nil && c.clockTag[strings.ToLower(v.Name)]:
				c.problemf("", "LOCAL_TIME %s is read as a tag but has none", v.Name)
			case t != nil && (t.DataType != "DINT" || t.Dimensions != "7"):
				c.problemf("", "tag %s is %s[%s], want DINT[7]", v.Name, t.DataType, t.Dimensions)
			}
			continue
		}
		if t == nil {
			c.problemf("", "variable %s (%s) has no %s tag", v.Name, v.Section, scopeName(scope))
			continue
		}
		typ := strings.ToUpper(strings.TrimSpace(v.Type))
		want := scalarTypes[typ]
		if want == "" {
			want = blockTypes[typ]
		}
		if want == "" && t.DataType != "" && strings.EqualFold(t.DataType, strings.TrimSpace(v.Type)) {
			want = t.DataType // a user-defined type, by its declared name
		}
		if typ == "TIME" {
			want = "DINT"
		}
		if m := arrayRe.FindStringSubmatch(strings.TrimSpace(v.Type)); m != nil {
			want = scalarTypes[strings.ToUpper(m[4])]
			if t.Dimensions != fmt.Sprint(atoi(m[2])+1) {
				c.problemf("", "tag %s has Dimensions=%q, want %d", v.Name, t.Dimensions, atoi(m[2])+1)
			}
		}
		if t.DataType != want {
			c.problemf("", "tag %s is %s, want %s", v.Name, t.DataType, want)
		}
		if pre, ok := presets[strings.ToLower(v.Name)]; ok {
			s, _ := t.Value.(map[string]any)
			got, _ := s["PRE"].(int64)
			if got != pre {
				c.problemf("", "tag %s PRE=%d, want %d", v.Name, got, pre)
			}
		}
	}
	for scope, tags := range byScope {
		for name := range tags {
			if expected[scope+"/"+name] {
				continue
			}
			if scope == c.opts.Program && pragma.GeneratedEdgeTag(name) && tags[name].DataType == "BOOL" {
				continue
			}
			if scope == "" && name == c.opts.Side.Heartbeat {
				continue
			}
			c.problemf("", "unexpected %s tag %s", scopeName(scope), name)
		}
	}
}

// presets reads the literal presets the source binds, per instance.
func (c *cmp) presets() map[string]int64 {
	out := map[string]int64{}
	var walk func([]ld.Element)
	walk = func(elems []ld.Element) {
		for _, e := range elems {
			switch e.Kind {
			case "branch":
				for _, leg := range e.Legs {
					walk(leg)
				}
			case "fb":
				for _, a := range splitArgs(e.Args) {
					pin, val, isOut, ok := splitBinding(a)
					if !ok || isOut {
						continue
					}
					switch strings.ToUpper(pin) {
					case "PT":
						if ms, ok := parseTime(val); ok {
							out[strings.ToLower(e.Inst)] = ms
						}
					case "PV":
						if n, ok := parseInt(val); ok {
							out[strings.ToLower(e.Inst)] = n
						}
					}
				}
			}
		}
	}
	for _, r := range c.src.Rungs {
		walk(r.Elements)
	}
	return out
}

func add(m map[string]map[string]*l5x.Tag, scope string, t *l5x.Tag) {
	if m[scope] == nil {
		m[scope] = map[string]*l5x.Tag{}
	}
	m[scope][t.Name] = t
}

func scopeName(scope string) string {
	if scope == "" {
		return "controller"
	}
	return "program"
}

func atoi(s string) int {
	n := 0
	fmt.Sscanf(s, "%d", &n)
	return n
}

// roundTripAgainst runs the comparator over a document supplied by the
// caller instead of one freshly written — the test that proves the
// comparator can fail.
func roundTripAgainst(src string, opts Options, doc []byte) ([]byte, []string, error) {
	m, err := ld.Graph(src, opts.Libs...)
	if err != nil {
		return nil, nil, err
	}
	opts = opts.withDefaults(m.Name)
	f, err := l5x.Parse(doc)
	if err != nil {
		return doc, nil, err
	}
	got, err := l5x.Ladder(f, l5x.LadderOptions{Routine: opts.Program + "/" + opts.Routine})
	if err != nil {
		return doc, nil, err
	}
	c := &cmp{src: m, got: got.Rungs, types: map[string]string{}, opts: opts, file: f, clockTag: map[string]bool{}}
	for _, v := range m.Vars {
		c.types[strings.ToLower(v.Name)] = strings.ToUpper(strings.TrimSpace(v.Type))
	}
	notes := map[int]string{}
	for _, cm := range m.Comments {
		notes[cm.EndLine+1] = cm.Text
	}
	for _, r := range m.Rungs {
		c.rung(r, notes[r.Line])
	}
	c.tags()
	return doc, c.problems, nil
}

var dataInstr = map[string]bool{"MOVE": true, "ADD": true, "SUB": true, "MUL": true, "DIV": true, "ABS": true, "CPT": true, "COP": true, "CPS": true}

// assigns reports whether fn is an instruction the writer may write a as:
// one it picks by itself, or the one an import's mark on a names
// (MarkedMnemonics).
func assigns(a ld.Assignment, fn string) bool {
	return dataInstr[fn] || slices.Contains(MarkedMnemonics, fn) && a.Pragma("logix "+fn)
}

// containsOperand reports whether a comma-separated operand list names
// target as one operand.
func containsOperand(args, target string) bool {
	for _, a := range strings.Split(args, ",") {
		if strings.TrimSpace(a) == target {
			return true
		}
	}
	return false
}
