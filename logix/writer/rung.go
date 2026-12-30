package writer

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/ld"
	"github.com/joyautomation/nautilus/logix/pragma"
)

// Rung lowering: the ladder graph's elements to Logix neutral text.

// rungCtx carries one source rung's state: the helper rungs it needs
// before and after it, and the edge-instance counter that keeps generated
// names stable (the same scheme lang/ld uses for its implicit R_TRIGs).
type rungCtx struct {
	lw   *lowered
	r    ld.Rung
	seen map[string]int
	pre  []rungOut         // helper rungs that run before this one
	post []rungOut         // helper rungs that run after it (the copies)
	mid  map[int][]rungOut // a counter's reset, after the segment it ends
	// segments collects the rung texts a TOF split produces; the first is
	// the rung itself, each later one is headed by XIC(t.DN).
	segments []string
	// legHead is set while lowering the legs of a branch that takes power
	// from the rail: an edge at such a leg's head inlines as ONS.
	legHead bool
	// limitLeft: the LIMITs the header names that no fold has used yet.
	limitLeft limitBudget
	// rail is set while lowering a series whose end touches the right
	// rail: the rung's own series when it has no trailing coils, and the
	// legs of a branch that ends such a series. A block there ends the
	// rung (no done-bit contact after it), and a leg there must end in an
	// output instruction.
	rail bool
	// midWrites are the tags this rung's mid-rung coils write, in scan
	// order, as the Logix operand spells them.
	midWrites []midWrite
	// copies are the outputs the rungs in post copy (copyAfter).
	copies []outCopy
	// ons are the ONS storage bits the rung's header names (@logix ONS
	// x=st), each taken by the edge it belongs to (takeONS).
	ons []onsMark
	// pulsed: the series so far holds a one-shot of the rung's condition
	// (pulse.go): the power behind it is its pulse.
	pulsed bool
	// onsKind: the kind of edge (+, - or P) that took a marker, by tag
	onsKind map[string]string
}

// midWrite is one coil ahead of other elements or in a branch leg: the
// source reference, as the diagnostics name it, and the Logix operand.
type midWrite struct{ src, logix string }

// outCopy is one `Out => tag` of a call, copied on a rung after the call's.
type outCopy struct {
	inst, out, target string
	at                int // its rung in post
}

func (lw *lowered) rung(r ld.Rung, notes string) {
	// A rung kept as Logix text goes back as that text, unchanged, never
	// as the empty rung it looks like (verbatim.go).
	if r.Verbatim != nil {
		lw.verbatimRung(r, notes)
		return
	}
	// An empty rung is nautilus's comment rung. Logix spells it NOP():
	// Studio imports an empty rung (`;`) but fails it at verify, so NOP()
	// is the only form a controller takes. The rung's comment is all it
	// carries.
	if len(r.Elements) == 0 && len(r.Coils) == 0 {
		lw.rungs = append(lw.rungs, rungOut{Text: "NOP()", Comment: rungComment(notes, r.Comment), Source: r.Name, Line: r.Line})
		return
	}
	c := &rungCtx{lw: lw, r: r, seen: map[string]int{}, rail: len(r.Coils) == 0, ons: onsMarks(r.Comment)}
	text := c.series(r.Elements, true)
	coils := c.coils(r.Coils)
	c.checkHelpers()
	c.checkONS()
	// A rung with no coils and a block as its last element is legal in
	// both worlds; a bare continuation left by a TOF with nothing after
	// it would not be, and series never produces one.
	text += coils
	c.segments = append(c.segments, text)
	if !c.checkLate() {
		return
	}

	comment := rungComment(notes, r.Comment)
	// A ( RETURN ) is a TND, which ends the routine: the helpers that run
	// after the call (the output copies) go ahead of the segment that holds
	// it, or the controller would return before them. A counter splits its
	// rung, so its call, and the reset after it, is never in that last
	// segment.
	last := -1
	if len(c.post) > 0 && c.returns() {
		last = len(c.segments) - 1
	}
	lw.rungs = append(lw.rungs, c.pre...)
	for i, seg := range c.segments {
		if i == last {
			lw.rungs = append(lw.rungs, c.post...)
		}
		out := rungOut{Text: seg, Source: r.Name, Line: r.Line}
		if i == 0 {
			out.Comment = comment
		}
		lw.rungs = append(append(lw.rungs, out), c.mid[i]...)
	}
	if last < 0 {
		lw.rungs = append(lw.rungs, c.post...)
	}
}

// series lowers a run of condition elements. top is true for the rung's
// own series (where an edge at the head may inline as ONS and a TOF may
// split the rung) and false inside a branch leg.
func (c *rungCtx) series(elems []ld.Element, top bool) string {
	var parts []string
	skip := 0
	rail := c.rail
	endsIn := "" // an input instruction a folded branch leaves at the series' end
	for i, e := range elems {
		if skip > 0 {
			skip--
			continue
		}
		last := i == len(elems)-1
		// atRail: this element touches the right rail, with nothing after
		// it on the rung.
		atRail := last && rail
		switch e.Kind {
		case "contact":
			parts = append(parts, c.contact(e.Ref, e.Neg))
		case "fn":
			if isFirstScan(e.Fn, e.Args) {
				parts = append(parts, c.contact(firstScanFlag, e.Neg))
				continue
			}
			if i+1 < len(elems) {
				if t, ok := c.limitPair(e, elems[i+1]); ok {
					parts = append(parts, t)
					skip = 1
					if i+2 == len(elems) {
						endsIn = t
					}
					continue
				}
			}
			if t, ok := c.compare(e); ok {
				parts = append(parts, t)
			}
		case "edge":
			// At the rung's head, or at the head of a leg of a branch that
			// is itself at the head: the one-shot sees that contact alone.
			parts = append(parts, c.edge(e, top && i == 0 && len(c.segments) == 0 || !top && c.legHead && i == 0, top))
		case "branch":
			if t, ok := c.limitFold(e); ok {
				// A LIMIT compare is an input instruction: at the rail it
				// drives nothing, like the compares it folds.
				parts = append(parts, t)
				if last {
					endsIn = t
				}
				continue
			}
			inherited := c.legHead
			c.legHead = top && i == 0 && len(c.segments) == 0 || !top && inherited && i == 0
			c.rail = atRail
			var legs []string
			for _, leg := range e.Legs {
				legs = append(legs, c.series(leg, false))
			}
			c.legHead = inherited
			c.rail = rail
			parts = append(parts, "["+strings.Join(legs, " ,")+" ]")
		case "fb":
			if c.calledAgain(e) {
				continue
			}
			if isLocalTime(e.Type) {
				// The import's copy right after the call folds into the GSV;
				// when the instance is read elsewhere too, the call fills
				// it and the copy is element for element.
				if i+1 < len(elems) && elems[i+1].Kind == "assign" && strings.TrimSpace(e.Args) == "" {
					if dest, ok := localTimeCopy(e.Inst, elems[i+1].Text); ok {
						skip = 1
						if c.lw.clockFold[strings.ToLower(e.Inst)] {
							parts = append(parts, gsvLocalTime(dest))
							continue
						}
						c.lw.clockUsed[strings.ToLower(e.Inst)] = true
						parts = append(parts, gsvLocalTime(e.Inst+"[0]"))
						parts = append(parts, localTimeMoves(e.Inst, dest)...)
						continue
					}
				}
				c.lw.clockUsed[strings.ToLower(e.Inst)] = true
				parts = append(parts, gsvLocalTime(e.Inst+"[0]"))
				parts = append(parts, c.localTimeCopies(e)...)
				continue
			}
			if strings.EqualFold(e.Type, setClockType) {
				if t, ok := c.setClock(e); ok {
					parts = append(parts, t)
				}
				continue
			}
			if strings.EqualFold(e.Type, pulseType) && pulseMarked(c.r, e.Inst) {
				// An import's one-shot of the condition so far: an ONS on
				// the storage bit the header names (pulse.go).
				if t, ok := c.pulse(e, parts, top, atRail); ok {
					parts = append(parts, t)
					c.pulsed = true
				}
				continue
			}
			if c.lw.blockType(e.Type) == "" && c.lw.blockSourceExists(e.Type) {
				// A user block: an Add-On Instruction at the head of its
				// rung, the condition so far on a helper rung (aoi.go).
				if !top {
					c.lw.diag(ruleTOFPosition, c.r.Line, c.r.Name, "%s:%s inside a branch: Logix skips an Add-On Instruction whose rung-in is false; put the block on its own rung", e.Inst, e.Type)
					continue
				}
				if c.pulsed {
					c.lw.diag(ruleONSStorage, c.r.Line, c.r.Name, "%s:%s behind a one-shot of the rung's condition (%s) is not written; end this rung in ( P x ) and call the block on x on the next", e.Inst, e.Type, pulseType)
					continue
				}
				aoi, _ := c.lw.resolveAOI(e.Type, c.r.Line)
				midCoil := func() bool {
					if len(c.midWrites) == 0 {
						return false
					}
					// The call moves the rung's condition so far, the coil
					// with it, to a helper rung that sets its EnableIn
					// (aoi.go): a shape no controller has been measured on.
					c.lw.diag(ruleCoilPosition, c.r.Line, c.r.Name, "( %s ) is a coil mid-rung ahead of the Add-On Instruction call %s:%s, which the Logix writer does not write; "+
						"move the coil after the call, to the rung's right end, or to a rung of its own", c.midWrites[0].src, e.Inst, e.Type)
					return true
				}
				if (aoi == nil || !aoi.enableOut) && midCoil() {
					continue
				}
				t, cont, bare, ok := c.aoiCall(e, parts, top, atRail)
				if !ok || (!bare && midCoil()) {
					continue
				}
				if bare {
					parts = append(parts, t)
					continue
				}
				parts = []string{t}
				if cont != "" && !atRail {
					parts = append(parts, cont)
				}
				continue
			}
			t, cont, ok := c.block(e, top, atRail)
			if !ok {
				continue
			}
			parts = append(parts, t)
			if cont == "" {
				continue
			}
			if splitsRung(e.Type) {
				// The block ends this rung; what follows is a new rung
				// headed by its done bit.
				c.segments = append(c.segments, join(parts, top))
				parts = []string{cont}
				c.pulsed = false // power from here on is the done bit's
				continue
			}
			parts = append(parts, cont)
		case "assign":
			// Data instructions in series: each passes its rung-in on.
			texts, ok := c.assign(e)
			if ok {
				parts = append(parts, texts...)
			}
		case "coil":
			if t, ok := c.midCoil(e); ok {
				parts = append(parts, t)
			}
		}
	}
	if rail && len(elems) > 0 {
		// Logix verify wants every instruction at the right rail to be an
		// output instruction (RxCMP_E_AUDIT_OUTPUTS, measured): a rung, or
		// a leg there, that ends in a contact or a compare would not
		// build. For the rung's own series that is also the last segment
		// after a TOF or CTU split.
		if e := elems[len(elems)-1]; endsIn == "" && (e.Kind == "contact" || e.Kind == "edge" || e.Kind == "fn") {
			endsIn = elemText(e)
		}
		if endsIn != "" {
			what, fix := "a branch leg at the rung's right end", "end the leg with a coil, or drop it"
			if top {
				what, fix = "the rung", "end the rung with a coil, or drop the condition"
			}
			c.lw.diag(ruleRail, c.r.Line, c.r.Name, "%s ends in %s, which drives nothing: "+
				"Logix wants an output instruction at the right rail; %s", what, endsIn, fix)
		}
	}
	return join(parts, top)
}

// elemText names a condition element in a diagnostic.
func elemText(e ld.Element) string {
	switch e.Kind {
	case "contact":
		if e.Neg {
			return "/" + e.Ref
		}
		return e.Ref
	case "edge":
		if e.Mode == "N" {
			return "-" + e.Ref
		}
		return "+" + e.Ref
	case "fn":
		n := ""
		if e.Neg {
			n = "/"
		}
		return n + e.Fn + "(" + e.Args + ")"
	}
	return e.Kind
}

// localTimeCopies writes a LOCAL_TIME call's `PIN => target` bindings as a
// copy each, after the call's GSV in the same rung, as nautilus copies an
// output only when the call ran. A binding Logix has no copy for is refused.
func (c *rungCtx) localTimeCopies(e ld.Element) []string {
	outs, why := localTimeOuts(e.Args)
	if why != "" {
		c.lw.diag(ruleFBPin, c.r.Line, c.r.Name, "%s:LOCAL_TIME: %s", e.Inst, why)
		return nil
	}
	var texts []string
	for _, o := range outs {
		if why := c.localTimeTargetWhy(e.Inst, o); why != "" {
			c.lw.diag(ruleFBPin, c.r.Line, c.r.Name, "%s:LOCAL_TIME: %s => %s: %s", e.Inst, o.pin, o.target, why)
			continue
		}
		target, ok := c.ref(o.target)
		if !ok {
			continue
		}
		fn, args := localTimeOutCopy(e.Inst, o, target)
		texts = append(texts, fn+"("+strings.ReplaceAll(args, ", ", ",")+")")
	}
	return texts
}

// localTimeTargetWhy says why the output o cannot be copied to its target,
// "" when it can: the copy is accepted where the data box `{ target := out }`
// is, with the same meaning. The target is a tag reference (not a number or
// an expression, not the instance itself); the outputs are DINTs, which go
// into a DINT, a REAL or an LREAL and into nothing narrower. MILLISECOND is a division by 1000
// that Logix computes in REAL beside a REAL, so it takes an integer.
func (c *rungCtx) localTimeTargetWhy(inst string, o localTimeOut) string {
	if !localTimeTargetRe.MatchString(o.target) {
		return "the target is not a tag or a member or element of one"
	}
	if base, _ := splitRef(o.target); strings.EqualFold(base, inst) {
		return "the target is the clock's own tag"
	}
	if c.boolTarget(o.target) {
		return "the target is a BOOL, and the clock's output is a number"
	}
	e := parseSTExpr(o.target)
	if e == nil {
		return ""
	}
	typ := (&stWriter{lw: c.lw}).typeOf(e)
	switch {
	case typ == "" || typ == "DINT":
		return ""
	case isRealType(typ):
		if o.pin == "MILLISECOND" {
			return "Logix divides in " + typ + " beside a " + typ + " target and would keep the fraction; copy it to a DINT"
		}
		return ""
	}
	return "cannot assign DINT to " + typ + " implicitly; the clock's outputs are DINTs"
}

var localTimeTargetRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*|\[[^\[\]]+\])*$`)

// midCoil lowers a coil ahead of other elements or in a branch leg: it
// writes the power that reached it and passes that same power on
// (lang/ld). Logix's OTE, OTL and OTU do exactly that, and a later
// contact on the tag reads what the coil just wrote; an edge coil is OSR
// or OSF, which pass their rung-in on too, their output bit TRUE for the
// one scan of the edge. ONS would not do: it passes on the pulse. Each
// coil, in series ahead of contacts, compares, data instructions, timers
// and counters, and in legs, was run on a v38 controller against the
// nautilus scan (lang/ld/testdata/midrung_echo.json). Every entry point
// lowers rungs here.
func (c *rungCtx) midCoil(e ld.Element) (string, bool) {
	if e.Mode == "RETURN" {
		// lang/ld refuses it first: what follows would never run.
		c.lw.diag(ruleCoilPosition, c.r.Line, c.r.Name, "( RETURN ) must be the rung's last element")
		return "", false
	}
	ref, ok := c.bitRef(e.Ref)
	if !ok {
		return "", false
	}
	c.midWrites = append(c.midWrites, midWrite{src: strings.TrimSpace(e.Mode + " " + e.Ref), logix: ref})
	switch e.Mode {
	case "S":
		return "OTL(" + ref + ")", true
	case "R":
		return "OTU(" + ref + ")", true
	case "P", "N":
		kind, instr := "rt", "OSR"
		if e.Mode == "N" {
			kind, instr = "ft", "OSF"
		}
		st := c.edgeName(kind, e.Ref)
		c.genEdgeTag(st)
		return instr + "(" + st + "," + ref + ")", true
	}
	return "OTE(" + ref + ")", true
}

var identRe = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)

// operandBases are the tag names an instruction text names: identifiers
// that are not a mnemonic (followed by "(") or a member (after "." or
// inside a longer name).
func operandBases(text string) []string {
	var out []string
	for _, ix := range identRe.FindAllStringIndex(text, -1) {
		if ix[0] > 0 && strings.ContainsRune(".0123456789", rune(text[ix[0]-1])) {
			continue
		}
		if ix[1] < len(text) && text[ix[1]] == '(' {
			continue
		}
		out = append(out, text[ix[0]:ix[1]])
	}
	return out
}

// checkHelpers refuses a mid-rung coil whose tag a helper rung names. A
// helper runs before the rung (an edge contact's one-shot, a preset, a
// TONR reset) or after it (a counter reset, an output copy), not where its
// element sits: one that reads the coil's tag reads it before or after
// the coil writes it, and one that writes it moves that write. Measured:
// A ( P X ) +X ( Y ) reads X ahead of the coil, and Y never fires.
func (c *rungCtx) checkHelpers() {
	if len(c.midWrites) == 0 {
		return
	}
	named := map[string]string{}
	hs := append([]rungOut{}, c.pre...)
	for i := 0; i <= len(c.segments); i++ {
		hs = append(hs, c.mid[i]...)
	}
	for _, h := range append(hs, c.post...) {
		for _, b := range operandBases(h.Text) {
			if _, ok := named[strings.ToLower(b)]; !ok {
				named[strings.ToLower(b)] = h.Text
			}
		}
	}
	for _, w := range c.midWrites {
		base, _ := splitRef(w.logix)
		if h, ok := named[strings.ToLower(base)]; ok {
			c.lw.diag(ruleCoilPosition, c.r.Line, c.r.Name, "( %s ) is a coil mid-rung on %s, which the helper rung %s names: "+
				"the helper runs before or after the rung, not where its element sits, so it would read or write %s out of the rung's order; "+
				"move the coil to the rung's right end or to a rung of its own", w.src, base, h, base)
			return
		}
	}
}

// join spells a series the way the exporter does: concatenated on the
// rung itself, space-separated inside a branch leg.
func join(parts []string, top bool) string {
	if top {
		return strings.Join(parts, "")
	}
	return strings.Join(parts, " ")
}

func (c *rungCtx) coils(coils []ld.Element) string {
	if instr, edge, storage, ok := carriedOneShot(coils, c.r.Comment); ok {
		if w := secondWriter(c.lw.model, c.r, storage.Ref); w != "" {
			c.lw.diag(ruleCoilEdge, c.r.Line, c.r.Name, "( %s %s ) ( %s ) is the one-shot %s(%s,%s) an import carried (@logix %s %s), but %s also writes %s: "+
				"Logix's %s reads its storage bit and nautilus's edge coil keeps a memory of its own, so the controller would not run what nautilus runs; remove that write, or split the rung and drop the marker",
				edge.Mode, edge.Ref, storage.Ref, instr, storage.Ref, edge.Ref, instr, storage.Ref, w, storage.Ref, instr)
			return ""
		}
		q, ok1 := c.ref(edge.Ref)
		st, ok2 := c.ref(storage.Ref)
		if !ok1 || !ok2 {
			return ""
		}
		return instr + "(" + st + "," + q + ")"
	}
	var out []string
	var ends bool // a ( RETURN ): TND, written last so no output leg after it is cut off
	for _, e := range coils {
		if e.Mode == "RETURN" {
			ends = true
			continue
		}
		ref, ok := c.bitRef(e.Ref)
		if !ok {
			continue
		}
		switch e.Mode {
		case "":
			out = append(out, "OTE("+ref+")")
		case "S":
			out = append(out, "OTL("+ref+")")
		case "R":
			out = append(out, "OTU("+ref+")")
		case "P", "N":
			// An edge coil is a one-shot of the rung condition: the Logix
			// idiom <cond>ONS(st)OTE(x) for the rising edge, <cond>OSF(st,x)
			// for the falling one. Alone on its rung, so the one-shot sees
			// exactly the rung condition.
			if len(coils) != 1 {
				if why := edgeBesideRefusal(coils, e, len(c.r.Elements) > 0); why != "" {
					c.lw.diag(ruleCoilEdge, c.r.Line, c.r.Name, "( %s %s ): %s; split the rung", e.Mode, e.Ref, why)
					continue
				}
			}
			if len(coils) == 1 && e.Mode == "P" {
				// an import's <cond>ONS(st)OTE(x), its storage bit the header's
				if st, ok := c.takeONS("P", e.Ref); ok {
					out = append(out, "ONS("+st+")OTE("+ref+")")
					continue
				}
			}
			kind := "rt"
			if e.Mode == "N" {
				kind = "ft"
			}
			st := c.edgeName(kind, e.Ref)
			c.genEdgeTag(st)
			if len(coils) != 1 {
				// A leg of the output branch: OSR/OSF pass the rung condition
				// on and clear their bit when it is false, as the edge coil
				// does, and a branch leg sees exactly the rung condition
				// (measured on a v38 controller, testdata/midrung_echo.json
				// edge_* cases). ONS would pass the pulse on, so it is never
				// used here.
				if e.Mode == "P" {
					out = append(out, "OSR("+st+","+ref+")")
				} else {
					out = append(out, "OSF("+st+","+ref+")")
				}
			} else if e.Mode == "P" {
				out = append(out, "ONS("+st+")OTE("+ref+")")
			} else {
				out = append(out, "OSF("+st+","+ref+")")
			}
		}
	}
	if ends {
		out = append(out, "TND()")
	}
	switch len(out) {
	case 0:
		return ""
	case 1:
		return out[0]
	default:
		return "[" + strings.Join(out, " ,") + " ]"
	}
}

// edgeBesideRefusal says why an edge coil may not share its rung's right
// end with the other coils, or "" when it may. Measured on a controller:
// the edge coil beside plain, set and reset coils and other edge coils on
// other tags, behind a condition. Not measured, so refused: ( RETURN )
// beside it, a second coil there on its tag (spelled another way, or an
// element of the same array under a variable index), and the rung with no
// condition ahead of it (the first scan decides what that does, and the
// two disagree).
func edgeBesideRefusal(coils []ld.Element, edge ld.Element, conditioned bool) string {
	n := 0
	for _, o := range coils {
		if o.Mode == "RETURN" {
			return "an edge coil beside ( RETURN ) is not supported"
		}
		if pragma.SameElement(o.Ref, edge.Ref) {
			n++
		}
	}
	if n > 1 {
		return "the tag " + edge.Ref + " is written by more than one coil at this rung's right end"
	}
	if !conditioned {
		return "an edge coil beside other coils needs a condition ahead of it"
	}
	return ""
}

// bitRef is ref for a contact, a coil or a block's condition: the literal
// TRUE or FALSE, negated or not, is refused. Sent as the word, Logix would
// read a tag of that name (an import's True) where nautilus means the
// literal. An argument of a block call is not one of these (an Add-On
// Instruction's BOOL argument goes as 1 or 0), so ref does not look.
func (c *rungCtx) bitRef(ref string) (string, bool) {
	if t := strings.TrimSpace(ref); strings.EqualFold(t, "TRUE") || strings.EqualFold(t, "FALSE") {
		c.lw.diag(ruleOperand, c.r.Line, c.r.Name, "%s: the literal %s has no form as a contact or a coil in a Logix rung; leave a contact that is always true out, and a rung that never runs has no form here", ref, strings.ToUpper(t))
		return "", false
	}
	return c.ref(ref)
}

func (c *rungCtx) contact(ref string, neg bool) string {
	r, ok := c.bitRef(ref)
	if !ok {
		return ""
	}
	if neg {
		return "XIO(" + r + ")"
	}
	return "XIC(" + r + ")"
}

// memberRewrite maps IEC timer/counter members to the Logix structure's.
var memberRewrite = map[string]map[string]string{
	"TIMER":   {"Q": "DN", "ET": "ACC", "IN": "EN", "PT": "PRE"},
	"COUNTER": {"Q": "DN", "CV": "ACC", "CU": "CU", "PV": "PRE"},
	"MESSAGE": {"NDR": "DN", "DONE": "DN", "ERROR": "ER", "STATUS": "ERR"},
}

// ref rewrites an operand reference for Logix: timer and counter members
// are renamed, array indexes pass through, and an accessor into anything
// else is refused (no UDTs in v1).
func (c *rungCtx) ref(ref string) (string, bool) {
	base, rest := splitRef(ref)
	if a, ok := c.lw.preAliasOf(base); ok && rest == "" {
		return a.inst + ".PRE", true // a variable standing for a block's .PRE (preof.go)
	} else if ok {
		c.lw.diag(rulePreset, c.r.Line, c.r.Name, "%s: %s stands for the .PRE of %s; a member or element of it has no meaning", ref, a.name, a.inst)
		return "", false
	}
	if rest != "" {
		if n := c.lw.preAliasIn(rest); n != "" {
			c.lw.diag(rulePreset, c.r.Line, c.r.Name, "%s: %s stands for the .PRE of a block; it cannot index or select (the Logix writer has no tag for it)", ref, n)
			return "", false
		}
	}
	v, declared := c.lw.vars[strings.ToLower(base)]
	if !declared {
		// Not a variable: an enumeration member is its value (enum.go).
		if n, ok, ambiguous := c.lw.enumMember(ref); ok && rest == "" {
			return strconv.FormatInt(n, 10), true
		} else if ambiguous && rest == "" {
			c.lw.diag(ruleOperand, c.r.Line, c.r.Name, "%s: several enumerations have a member %s with different values; write Type#%s", ref, ref, ref)
			return "", false
		}
		return ref, true // undeclared: the compiler's diagnostic, not ours
	}
	typ := strings.ToUpper(strings.TrimSpace(v.Type))
	if strings.EqualFold(typ, "TIME") {
		c.lw.diag(ruleTime, c.r.Line, c.r.Name, "%s: a TIME variable can only feed a timer preset in the Logix target; compare or compute with a DINT of milliseconds", ref)
		return "", false
	}
	if strings.EqualFold(typ, setClockType) && strings.HasPrefix(rest, ".") {
		c.lw.diag(ruleMember, c.r.Line, c.r.Name, "%s: Logix's SSV has no error output; a program that reads SET_CLOCK's ERR cannot be written as an SSV", ref)
		return "", false
	}
	if isLocalTime(typ) && strings.HasPrefix(rest, ".") {
		return c.lw.localTimeMember(base, rest[1:], c.r.Line, c.r.Name)
	}
	if rest == "" || strings.HasPrefix(rest, "[") && !strings.Contains(rest, ".") {
		return ref, true
	}
	// Timers[2].Q — a member of an element of an array of blocks.
	if st := blockTypes[strings.ToUpper(elemType(v.Type))]; st != "" && strings.HasPrefix(rest, "[") && strings.HasPrefix(strings.ToUpper(strings.TrimSpace(v.Type)), "ARRAY") {
		i := strings.Index(rest, ".")
		if i < 0 {
			return ref, true
		}
		member := rest[i+1:]
		if to, ok := memberRewrite[st][strings.ToUpper(member)]; ok {
			return base + rest[:i] + "." + to, true
		}
		c.lw.diag(ruleMember, c.r.Line, c.r.Name, "%s: %s has no %s member the Logix %s carries; the readable members are %s", ref, elemType(v.Type), member, st, membersOf(st))
		return "", false
	}
	// Word.3 — a bit of an integer — is Logix's own spelling: verbatim.
	if base2, bit := splitBit(ref); bit != "" {
		if isIntType(typ) && (base2 == base || strings.HasPrefix(strings.TrimPrefix(base2, base), "[")) {
			return ref, true
		}
		if u, ok := c.lw.types[strings.ToLower(typ)]; ok && u != nil {
			// a bit of an integer member: check the member path without it
			path := strings.TrimPrefix(base2[len(base):], ".")
			if i := strings.Index(path, "."); strings.HasPrefix(base2[len(base):], "[") && i >= 0 {
				path = path[i+1:]
			}
			if _, msg := u.memberPath(path); msg != "" {
				c.lw.diag(ruleMember, c.r.Line, c.r.Name, "%s: %s", ref, msg)
				return "", false
			}
			return ref, true
		}
	}
	if st := blockTypes[typ]; st != "" {
		member := strings.TrimPrefix(rest, ".")
		if to, ok := memberRewrite[st][strings.ToUpper(member)]; ok {
			return base + "." + to, true
		}
		c.lw.diag(ruleMember, c.r.Line, c.r.Name, "%s: %s has no %s member the Logix %s carries; the readable members are %s", ref, v.Type, member, st, membersOf(st))
		return "", false
	}
	utyp := typ
	if strings.HasPrefix(typ, "ARRAY") && strings.HasPrefix(rest, "[") {
		utyp = strings.ToUpper(strings.TrimSpace(elemType(v.Type))) // Tags[i].Member
	}
	if u, ok := c.lw.types[strings.ToLower(utyp)]; ok && u != nil {
		path := strings.TrimPrefix(rest, ".")
		if strings.HasPrefix(rest, "[") {
			// an element of an array of structures: Tags[2].Member
			i := strings.Index(rest, ".")
			if i < 0 {
				return ref, true
			}
			path = rest[i+1:]
		}
		if _, msg := u.memberPath(path); msg != "" {
			c.lw.diag(ruleMember, c.r.Line, c.r.Name, "%s: %s", ref, msg)
			return "", false
		}
		return ref, true
	}
	if c.lw.blockType(typ) == "" && c.lw.blockSourceExists(typ) {
		// A user block's pin, read as Logix reads an Add-On Instruction's
		// parameter: inst.Out. The brownfield import writes outputs this
		// way, as the export had them.
		if a, ok := c.lw.resolveAOI(v.Type, c.r.Line); ok {
			member := strings.TrimPrefix(rest, ".")
			if p := a.param(member); p != nil && !strings.Contains(member, ".") && !strings.Contains(member, "[") {
				return base + "." + p.Name, true
			}
			c.lw.diag(ruleMember, c.r.Line, c.r.Name, "%s: %s has no parameter %s (parameters: %s)", ref, v.Type, member, a.paramNames(""))
			return "", false
		}
		return "", false
	}
	c.lw.diag(ruleMember, c.r.Line, c.r.Name, "%s: member access into a %s has no Logix shape; a structure's type must be a STRUCT declared in a library", ref, v.Type)
	return "", false
}

func membersOf(st string) string {
	switch st {
	case "TIMER":
		return "Q (DN), ET (ACC), IN (EN), PT (PRE)"
	case "MESSAGE":
		return "NDR or DONE (DN), ERROR (ER), STATUS (ERR); BUSY has no MESSAGE bit"
	default:
		return "Q (DN), CV (ACC), CU, PV (PRE)"
	}
}

// splitRef separates a reference's base identifier from its accessor
// chain: "t1.Q" → "t1", ".Q"; "Levels[2]" → "Levels", "[2]".
func splitRef(ref string) (string, string) {
	for i := 0; i < len(ref); i++ {
		if ref[i] == '.' || ref[i] == '[' {
			return ref[:i], ref[i:]
		}
	}
	return ref, ""
}

// compareComplement is the negated compare: /GT(a, b) is LE(a,b). NaN
// operands break the identity, which is a harness question (§5.5), not
// a writer one.
var compareComplement = map[string]string{"GT": "LE", "GE": "LT", "LT": "GE", "LE": "GT", "EQ": "NE", "NE": "EQ"}

// literalCompareAdvice says what to write for a compare (fn, with a negated
// element already turned round) that takes the BOOL literal lit beside the
// operand other. Only EQ and NE are a test of a BOOL, and the contact is the
// operand's own, negated when the compare asks for the other state.
func literalCompareAdvice(fn string, lit bool, other string) string {
	why := "a BOOL literal has no form in a Logix compare"
	if (fn != "EQ" && fn != "NE") || !isRef(other) || strings.EqualFold(other, "TRUE") || strings.EqualFold(other, "FALSE") {
		return why
	}
	if (fn == "EQ") == lit {
		return why + "; use a contact on " + other + " instead"
	}
	return why + "; use a negated contact on " + other + " instead"
}

func (c *rungCtx) compare(e ld.Element) (string, bool) {
	fn := strings.ToUpper(e.Fn)
	if _, ok := compareComplement[fn]; !ok {
		c.lw.diag(ruleFn, c.r.Line, c.r.Name, "%s(%s): only the compares GT GE LT LE EQ NE are function contacts in the Logix v1 subset", e.Fn, e.Args)
		return "", false
	}
	args := splitArgs(e.Args)
	if len(args) != 2 {
		c.lw.diag(ruleOperand, c.r.Line, c.r.Name, "%s(%s): a Logix compare takes exactly two operands", e.Fn, e.Args)
		return "", false
	}
	if e.Neg {
		fn = compareComplement[fn]
	}
	// DINT_TO_REAL(x) beside a REAL is x: Logix converts the integer side of
	// a compare itself, to REAL, as the conversion does. Beside anything
	// else it is not x (a compare of two integers is exact on Logix, the
	// conversion rounds to 32 bits), so there the export is refused.
	inner := make([]ld.Expr, len(args))
	for i, a := range args {
		if x, err := ld.ParseExpr(strings.TrimSpace(a)); err == nil {
			if call, ok := x.(*ld.Call); ok {
				if in, ok := intToRealOperand(call); ok {
					inner[i] = in
				}
			}
		}
	}
	for i := range args {
		if inner[i] == nil {
			continue
		}
		other := strings.TrimSpace(args[1-i])
		if inner[1-i] == nil {
			w := &stWriter{lw: c.lw}
			if o := parseSTExpr(other); o != nil && isRealType(w.typeOf(o)) {
				continue
			}
		}
		c.lw.diag(ruleConversion, c.r.Line, c.r.Name, "%s(%s): %s is converted to REAL, but the other side is not a REAL, and Logix compares integers exactly where the conversion rounds to 32 bits; compute the conversion into a REAL tag first", e.Fn, e.Args, strings.TrimSpace(args[i]))
		return "", false
	}
	var ops []string
	for i, a := range args {
		a = strings.TrimSpace(a)
		if inner[i] != nil {
			a = inner[i].IEC()
			args[i] = a
		}
		// A time literal beside a TIME member is its milliseconds, the
		// member's unit on Logix: a plain operand, not a CMP.
		if timeLitRe.MatchString(a) && c.timeMemberRef(strings.TrimSpace(args[1-i])) {
			if ms, ok := parseTime(a); ok {
				a = msText(ms)
			}
		}
		if !numRe.MatchString(a) && !typedNumRe.MatchString(a) && !isRef(a) {
			// An expression operand: the whole compare is a CMP.
			return c.cmpExpr(fn, args, e)
		}
		if strings.EqualFold(a, "TRUE") || strings.EqualFold(a, "FALSE") {
			// Sent as the word, Logix would read a tag of that name (an
			// import's True) where nautilus means the literal.
			c.lw.diag(ruleOperand, c.r.Line, c.r.Name, "%s(%s): %s", e.Fn, e.Args, literalCompareAdvice(fn, strings.EqualFold(a, "TRUE"), strings.TrimSpace(args[1-i])))
			return "", false
		}
		op, ok := c.operand(a, e)
		if !ok {
			return "", false
		}
		ops = append(ops, op)
	}
	return fn + "(" + strings.Join(ops, ",") + ")", true
}

// operand accepts a tag reference or a numeric literal. Logix compares do
// take expressions (CMP does), but a nautilus expression here would need
// the ST expression grammar lowered to Logix's, which is Phase D's ST
// routine work, not v1.
func (c *rungCtx) operand(a string, e ld.Element) (string, bool) {
	a = strings.TrimSpace(a)
	if numRe.MatchString(a) {
		return a, true
	}
	if m := typedNumRe.FindStringSubmatch(a); m != nil {
		return m[1], true // DINT#-1: the importer's spelling of a negative bound
	}
	if n, ok := c.lw.enumLiteral(a); ok {
		return strconv.FormatInt(n, 10), true // Mode#Run
	}
	if i := strings.Index(a, "#"); i > 0 {
		// INT#5, 16#FF: spell as decimal
		if n, ok := parseInt(a); ok && !strings.ContainsAny(a[:i], ".") && strings.ToUpper(a[:i]) != "T" && strings.ToUpper(a[:i]) != "TIME" {
			return strconv.FormatInt(n, 10), true
		}
	}
	if isRef(a) {
		return c.ref(a)
	}
	if timeLitRe.MatchString(a) {
		c.lw.diag(ruleOperand, c.r.Line, c.r.Name, "%s(%s): operand %q is a TIME literal; Logix has no time operand (a TIME input is a DINT of milliseconds that only a timer preset takes as a TIME). Where the input is a TIME, leave it out of the call and give the instance the value: `inst : Block := (Input := %s);`. An input that is not a TIME (a DINT) takes a number of milliseconds: write 1000, not T#1S", e.Fn, e.Args, a, a)
		return "", false
	}
	c.lw.diag(ruleOperand, c.r.Line, c.r.Name, "%s(%s): operand %q is an expression; Logix v1 compares take a tag or a numeric literal — compute it into a tag first", e.Fn, e.Args, a)
	return "", false
}

// timeLitRe is a TIME literal, T#0S or TIME#1500MS.
var timeLitRe = regexp.MustCompile(`^(?i:T|TIME)#`)

// typedNumRe is a number-typed literal, DINT#-1 or REAL#-1.5.
var typedNumRe = regexp.MustCompile(`^(?i:(?:S|L)?INT|DINT|REAL|LREAL)#([+-]?\d+(\.\d*)?([eE][+-]?\d+)?)$`)

func isRef(s string) bool {
	if s == "" || !(s[0] == '_' || s[0] >= 'A' && s[0] <= 'Z' || s[0] >= 'a' && s[0] <= 'z') {
		return false
	}
	depth := 0
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case ch == '[':
			depth++
		case ch == ']':
			depth--
		case ch == '.' || ch == '_' || ch >= '0' && ch <= '9' || ch >= 'A' && ch <= 'Z' || ch >= 'a' && ch <= 'z':
		case ch == ' ' && depth > 0:
		default:
			return false
		}
	}
	return depth == 0
}

// splitArgs splits an argument list on top-level commas.
func splitArgs(args string) []string {
	var out []string
	depth := 0
	start := 0
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case '(', '[':
			depth++
		case ')', ']':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, strings.TrimSpace(args[start:i]))
				start = i + 1
			}
		}
	}
	if s := strings.TrimSpace(args[start:]); s != "" || len(out) > 0 {
		out = append(out, s)
	}
	return out
}

// ── edges ───────────────────────────────────────────────────────────────────

// edgeName is lang/ld's implicit-instance name for an edge: kind, rung,
// reference, with a counter for repeats of the same triple in one rung.
// The rung is the one the header names for its edges, if any (edgeRung).
func (c *rungCtx) edgeName(kind, ref string) string {
	base := kind + "_" + sanitizeIdent(edgeRung(c.r)) + "_" + sanitizeIdent(ref)
	key := strings.ToLower(base)
	n := c.seen[key]
	c.seen[key] = n + 1
	if n == 0 {
		return base
	}
	return fmt.Sprintf("%s_%d", base, n+1)
}

func sanitizeIdent(s string) string { return pragma.SanitizeIdent(s) }

// genEdgeTag declares the storage (or output) bit of one of the rung's
// edges, named after the rung its header's edge-rung marker names, if any.
func (c *rungCtx) genEdgeTag(name string) {
	marker := ""
	if n := pragma.EdgeRung(c.r.Comment); n != "" {
		marker = pragma.EdgeRungMarker(n)
	}
	c.lw.genTagMarked(name, c.r.Line, c.r.Name, marker)
}

// enRung is the rung name the enable helpers of r's calls take: the one
// its header names (an import's, pragma.EnRung), else its own.
func enRung(r ld.Rung) string {
	if n := pragma.EnRung(r.Comment); n != "" {
		return n
	}
	return r.Name
}

// edgeRung is the rung name the storage bits of r's edges take: the one its
// header names (an import's, pragma.EdgeRung), else its own.
func edgeRung(r ld.Rung) string {
	if n := pragma.EdgeRung(r.Comment); n != "" {
		return n
	}
	return r.Name
}

// edge lowers +Name / -Name. At the head of the rung a rising edge is the
// Logix idiom XIC(Name)ONS(storage): ONS acts on the rung-in condition,
// which there is Name alone. Anywhere else the rung-in condition includes
// whatever precedes the edge, so the one-shot moves to its own rung —
// XIC(Name)OSR(storage,out) — and the rung reads XIC(out). OSF's storage
// bit holds the previous rung-in, initially 0, so a falling edge does not
// fire on the first scan, exactly as nautilus's F_TRIG does not.
func (c *rungCtx) edge(e ld.Element, head, top bool) string {
	ref, ok := c.bitRef(e.Ref)
	if !ok {
		return ""
	}
	if head {
		// An import's ONS: its storage bit is the header's
		// (@logix ONS x=st), and -x is XIO(x)ONS(st), which on the
		// first scan after Run agrees with nautilus's falling edge
		// (prescan sets st; measured on a v38 controller).
		kind := "+"
		if e.Mode == "N" {
			kind = "-"
		}
		if st, ok := c.takeONS(kind, e.Ref); ok {
			contact := "XIC("
			if e.Mode == "N" {
				contact = "XIO("
			}
			// spelled as the export spells it: in a branch leg, the
			// instructions are apart by a space (join)
			sep := ""
			if !top {
				sep = " "
			}
			return contact + ref + ")" + sep + "ONS(" + st + ")"
		}
	}
	if e.Mode == "P" && head {
		st := c.edgeName("rt", e.Ref)
		c.genEdgeTag(st)
		return "XIC(" + ref + ")ONS(" + st + ")"
	}
	kind, instr := "rt", "OSR"
	if e.Mode == "N" {
		kind, instr = "ft", "OSF"
	}
	st := c.edgeName(kind, e.Ref)
	out := st + "_Q"
	c.genEdgeTag(st)
	c.genEdgeTag(out)
	c.pre = append(c.pre, rungOut{Text: "XIC(" + ref + ")" + instr + "(" + st + "," + out + ")", Source: c.r.Name, Line: c.r.Line, ahead: out})
	return "XIC(" + out + ")"
}

// ── blocks ──────────────────────────────────────────────────────────────────

// splitsRung reports whether a block's done bit can be true while its
// rung-in is false. A Logix timer or counter passes its rung-in through,
// so power that nautilus takes from the block's Q has to be read as
// XIC(inst.DN). For a TON that can stay inline — DN is only ever true
// while the rung-in is — but a TOF's DN is true during the off delay and
// a CTU's DN stays true at the preset with no pulse present, so for those
// the rest of the rung moves to a continuation rung headed by the bit.
func splitsRung(typ string) bool {
	switch strings.ToUpper(typ) {
	case "TOF", "CTU":
		return true
	}
	return false
}

// block lowers a timer or counter. It returns the instruction text and the
// contact that carries power onward (XIC(inst.DN)), empty when the block
// is the rung's last element and nothing follows it.
func (c *rungCtx) block(e ld.Element, top, isLast bool) (text, cont string, ok bool) {
	typ := strings.ToUpper(e.Type)
	st := blockTypes[typ]
	if st == "" {
		alt := "the v1 blocks are TON, TOF and CTU (and TONR with dialect: logix)"
		switch typ {
		case "TP", "CTD", "CTUD":
			alt = "its IEC semantics have no equivalent Logix instruction; " + alt
		case "R_TRIG":
			alt = pulseAlt(e.Inst)
		case "F_TRIG":
			alt = "write the edge as +Name / -Name"
		case "SR", "RS":
			alt = "write the latch as ( S X ) and ( R X ) coils"
		}
		c.lw.diag(ruleFB, c.r.Line, c.r.Name, "%s:%s: not in the Logix v1 subset; %s", e.Inst, e.Type, alt)
		return "", "", false
	}
	instBase, instIdx := splitRef(e.Inst)
	if v, declared := c.lw.vars[strings.ToLower(instBase)]; !declared || !strings.EqualFold(elemType(v.Type), typ) || (instIdx != "" && !strings.HasPrefix(strings.ToUpper(strings.TrimSpace(v.Type)), "ARRAY")) {
		// The compiler reports an undeclared or mistyped instance; the
		// writer only needs to know it cannot type the tag.
		return "", "", false
	}
	if st == "MESSAGE" {
		// READ / WRITE: an MSG, which passes its rung-in on (msg.go).
		text, ok := c.message(e, typ)
		return text, "", ok
	}
	if splitsRung(typ) && !top {
		c.lw.diag(ruleTOFPosition, c.r.Line, c.r.Name, "%s:%s inside a branch: a Logix %s passes its rung-in through, and its done bit can be true while the rung-in is false; put it on its own rung and use %s.Q as a contact", e.Inst, typ, typ, e.Inst)
		return "", "", false
	}
	var preset, reset string
	var captures [][3]string // output copies, after the reset: pin, target, rung
	for _, a := range splitArgs(e.Args) {
		pin, val, isOut, ok := splitBinding(a)
		if !ok {
			c.lw.diag(ruleFBPin, c.r.Line, c.r.Name, "%s:%s(%s): cannot read the binding %q", e.Inst, e.Type, e.Args, a)
			return "", "", false
		}
		up := strings.ToUpper(pin)
		switch {
		case isOut:
			// An output capture is a copy after the block runs: a BOOL
			// output latches into its tag with OTE, a count or time
			// moves into a DINT.
			member, ok := memberRewrite[st][up]
			if !ok {
				c.lw.diag(ruleFBPin, c.r.Line, c.r.Name, "%s:%s: output %s has no Logix member; the readable members are %s", e.Inst, e.Type, pin, membersOf(st))
				return "", "", false
			}
			target, ok := c.ref(val)
			if !ok {
				return "", "", false
			}
			if up == "Q" {
				captures = append(captures, [3]string{pin, target, "XIC(" + e.Inst + "." + member + ")OTE(" + target + ")"})
			} else {
				captures = append(captures, [3]string{pin, target, "MOVE(" + e.Inst + "." + member + "," + target + ")"})
			}
		case up == "PT" && st == "TIMER", up == "PV" && st == "COUNTER":
			preset = val
		case up == "R" && st == "COUNTER":
			reset = val
		case up == "RESET" && typ == "TONR":
			reset = val
		case up == "IN" || up == "CU":
			c.lw.diag(ruleFBPin, c.r.Line, c.r.Name, "%s:%s: the rung's power drives %s; don't bind it", e.Inst, e.Type, pin)
			return "", "", false
		default:
			c.lw.diag(ruleFBPin, c.r.Line, c.r.Name, "%s:%s: pin %s has no Logix mapping in v1 (timers take PT, TONR also Reset; counters take PV and R)", e.Inst, e.Type, pin)
			return "", "", false
		}
	}
	if preset == "" {
		pin := "PT"
		if st == "COUNTER" {
			pin = "PV"
		}
		c.lw.diag(rulePreset, c.r.Line, c.r.Name, "%s:%s: Logix needs the preset in the %s tag; bind %s := a literal or a variable", e.Inst, e.Type, st, pin)
		return "", "", false
	}
	if !c.preset(e, st, preset) {
		return "", "", false
	}
	if reset != "" {
		cond, ok := c.boolCond(reset, e)
		if !ok {
			return "", "", false
		}
		base, _ := splitRef(e.Inst)
		if typ == "TONR" && c.lw.hasResetAfter(base) {
			// @logix reset: after, an import's XIC(t.DN)RES(t) right after
			// the TON's rung: only the timer's own done bit resets it.
			if !strings.EqualFold(cond, "XIC("+e.Inst+".DN)") {
				c.lw.diag(ruleResetAfter, c.r.Line, c.r.Name, "%s: @logix reset: after resets a timer by its own done bit, Reset := %s.Q; this Reset is %s: bind that, or delete the mark (then the RES goes ahead of the TON, nautilus's own order)", e.Inst, e.Inst, cond)
				return "", "", false
			}
			c.lw.resetRES[strings.ToLower(base)] = -1
			if c.mid == nil {
				c.mid = map[int][]rungOut{}
			}
			c.mid[len(c.segments)] = append(c.mid[len(c.segments)], rungOut{Text: cond + "RES(" + e.Inst + ")", Source: c.r.Name, Line: c.r.Line, reset: e.Inst})
		} else if typ == "TONR" {
			// The dialect's resettable timer: Reset clears the timer at the
			// call, so the RES rung runs ahead of the timer's rung — the
			// Logix free-running-pulse shape, XIC(t.DN)RES(t) then TON(t).
			c.pre = append(c.pre, rungOut{Text: cond + "RES(" + e.Inst + ")", Source: c.r.Name, Line: c.r.Line, ahead: e.Inst})
		} else {
			// Right after the count, so a reset in the same scan as a count
			// edge wins (R is dominant in the IEC block) and what continues
			// the rung reads the counter as reset. Not RES, which clears CU
			// too, so an input still on would count once more; unless the
			// pragma keeps an imported RES.
			text := cond + "CLR(" + e.Inst + ".ACC)OTU(" + e.Inst + ".DN)"
			if base, _ := splitRef(e.Inst); c.lw.hasResetRES(base) {
				text = cond + "RES(" + e.Inst + ")"
				c.lw.resetRES[strings.ToLower(base)] = -1
			}
			if c.mid == nil {
				c.mid = map[int][]rungOut{}
			}
			c.mid[len(c.segments)] = append(c.mid[len(c.segments)], rungOut{Text: text, Source: c.r.Name, Line: c.r.Line, reset: e.Inst})
		}
	}
	// Captures copy the block's state as the IEC call leaves it: after
	// the reset has had its say.
	for _, cp := range captures {
		if !c.copyAfter(e, cp[0], cp[1], cp[2]) {
			return "", "", false
		}
	}
	instr := typ
	if typ == "TONR" {
		instr = "TON"
	}
	text = instr + "(" + e.Inst + ",?,?)"
	if !isLast {
		cont = "XIC(" + e.Inst + ".DN)"
	}
	return text, cont, true
}

// boolCond renders a BOOL pin value as rung condition text: a plain tag,
// a negated tag, or AND(...) / OR(...) / NOT(...) of those — the shapes a
// ladder author writes on a pin. Anything else is a rule: compute it
// into a tag first.
func (c *rungCtx) boolCond(expr string, e ld.Element) (string, bool) {
	expr = strings.TrimSpace(expr)
	up := strings.ToUpper(expr)
	switch {
	case strings.HasPrefix(up, "NOT ") || strings.HasPrefix(up, "NOT("):
		inner := strings.TrimSpace(expr[3:])
		inner = strings.TrimSuffix(strings.TrimPrefix(inner, "("), ")")
		if isRef(inner) {
			ref, ok := c.bitRef(inner)
			if !ok {
				return "", false
			}
			return "XIO(" + ref + ")", true
		}
	case strings.HasPrefix(up, "AND(") || strings.HasPrefix(up, "OR("):
		open := strings.Index(expr, "(")
		args := splitArgs(expr[open+1 : len(expr)-1])
		var parts []string
		for _, a := range args {
			t, ok := c.boolCond(a, e)
			if !ok {
				return "", false
			}
			parts = append(parts, t)
		}
		if strings.HasPrefix(up, "AND(") {
			return strings.Join(parts, ""), true
		}
		return "[" + strings.Join(parts, " ,") + " ]", true
	case isRef(expr):
		ref, ok := c.bitRef(expr)
		if !ok {
			return "", false
		}
		return "XIC(" + ref + ")", true
	}
	c.lw.diag(ruleReset, c.r.Line, c.r.Name, "%s:%s: %q must be a BOOL tag, NOT tag, or AND/OR of those; compute anything else into a tag first", e.Inst, e.Type, expr)
	return "", false
}

// preset records a block's preset: a literal lands in the tag's PRE; a
// variable gets a MOVE helper rung before this one, so the structure's
// PRE always holds the variable's current value.
func (c *rungCtx) preset(e ld.Element, st, val string) bool {
	instBase, instIdx := splitRef(e.Inst)
	tag := c.lw.findTag(instBase)
	if tag == nil {
		return false
	}
	if !c.otherBoxesAgree(e, st, val, instBase, instIdx) {
		return true
	}
	// An element of an array of blocks: a literal index gets its preset
	// in the tag's data; a computed index takes a MOVE ahead of the rung.
	// When some call indexes the array with a variable, that MOVE can land
	// on any element and is sticky on the controller, so a literal-index
	// call re-asserts its own preset with a MOVE as well — while keeping it
	// in the tag's data, which is the element's preset until then.
	idx, literalIdx := -1, false
	if instIdx != "" {
		inner := strings.TrimSuffix(strings.TrimPrefix(instIdx, "["), "]")
		if n, ok := parseInt(inner); ok {
			idx, literalIdx = int(n), true
		}
	}
	lit, isLit := int64(0), false
	if st == "TIMER" {
		lit, isLit = parseTime(val)
	} else {
		lit, isLit = parseInt(val)
	}
	if isLit && st == "COUNTER" {
		if why := presetRangeWhy(st, lit); why != "" {
			c.lw.diag(rulePreset, c.r.Line, c.r.Name, "%s:%s: preset: %s", e.Inst, e.Type, why)
			return false
		}
	}
	moved := !isLit || instIdx != "" && (!literalIdx || c.lw.computedIdx[strings.ToLower(instBase)])
	if !c.onePreset(e, preKey(instBase, literalIdx, idx), val, lit, isLit && !moved) {
		return false
	}
	if tag.Timer != nil && tag.Timer.HasPT && !(isLit && instIdx == "" && lit == tag.Timer.PT) {
		// The manifest's init: gave this timer a PT, and the rung sets the
		// preset to something else (or from a variable): two presets for
		// one timer. Refuse rather than let the later one win silently.
		c.lw.diag(rulePreset, c.r.Line, c.r.Name, "%s:%s: preset %q differs from the init: PT of %s (%d ms); drop one of them", e.Inst, e.Type, val, instBase, tag.Timer.PT)
		return false
	}
	if isLit {
		switch {
		case instIdx == "":
			tag.Preset, tag.PresetLit = lit, true
		case literalIdx:
			if tag.Presets == nil {
				tag.Presets = map[int]int64{}
			}
			tag.Presets[idx] = lit
			if c.lw.computedIdx[strings.ToLower(instBase)] {
				c.lw.notePreMove(instBase)
				c.pre = append(c.pre, rungOut{Text: "MOVE(" + strconv.FormatInt(lit, 10) + "," + e.Inst + ".PRE)", Source: c.r.Name, Line: c.r.Line, ahead: e.Inst})
			}
		default:
			c.lw.notePreMove(instBase)
			c.pre = append(c.pre, rungOut{Text: "MOVE(" + strconv.FormatInt(lit, 10) + "," + e.Inst + ".PRE)", Source: c.r.Name, Line: c.r.Line, ahead: e.Inst})
		}
		return true
	}
	if c.foldedPre(e, instBase, instIdx, literalIdx, idx, st, val) {
		return true
	}
	if isRef(val) && !strings.ContainsAny(val, ".[") {
		if v, ok := c.lw.vars[strings.ToLower(val)]; ok {
			typ := strings.ToUpper(strings.TrimSpace(v.Type))
			if st == "TIMER" && typ == "TIME" || st == "COUNTER" && (typ == "SINT" || typ == "INT" || typ == "DINT") {
				c.lw.notePreMove(preKey(instBase, literalIdx, idx))
				c.pre = append(c.pre, rungOut{Text: "MOVE(" + val + "," + e.Inst + ".PRE)", Source: c.r.Name, Line: c.r.Line, ahead: e.Inst})
				return true
			}
		}
	}
	// A TIME member of a structure (or an element of its array): its DINT of
	// milliseconds is the preset.
	if st == "TIMER" && c.timeMemberRef(val) {
		ref, ok := c.ref(val)
		if ok {
			c.lw.notePreMove(preKey(instBase, literalIdx, idx))
			c.pre = append(c.pre, rungOut{Text: "MOVE(" + ref + "," + e.Inst + ".PRE)", Source: c.r.Name, Line: c.r.Line, ahead: e.Inst})
		}
		return ok
	}
	// TO_TIME(ms): a DINT of milliseconds feeds the timer, as .PRE is one
	// in Logix (a preset the logic computes, #700).
	if st == "TIMER" {
		if v, ok := toTimeOfVar(val); ok {
			if d, ok := c.lw.vars[strings.ToLower(v)]; ok {
				if typ := strings.ToUpper(strings.TrimSpace(d.Type)); typ == "SINT" || typ == "INT" || typ == "DINT" {
					c.lw.notePreMove(preKey(instBase, literalIdx, idx))
					c.pre = append(c.pre, rungOut{Text: "MOVE(" + v + "," + e.Inst + ".PRE)", Source: c.r.Name, Line: c.r.Line, ahead: e.Inst})
					return true
				}
			}
		}
	}
	want := "a TIME literal (T#10S), a TIME variable or TO_TIME(<integer variable of milliseconds>)"
	if st == "COUNTER" {
		want = "an integer literal or a SINT/INT/DINT variable"
	}
	if why := timeWhy(val); st == "TIMER" && why != "" {
		c.lw.diag(rulePreset, c.r.Line, c.r.Name, "%s:%s: preset: %s", e.Inst, e.Type, why)
		return false
	}
	c.lw.diag(rulePreset, c.r.Line, c.r.Name, "%s:%s: preset %q must be %s", e.Inst, e.Type, val, want)
	return false
}

// otherBoxesAgree: a block whose PRE a pre-of variable stands for takes no
// other preset from any of its boxes (a second box on PT := T#3S or
// TO_TIME(ms) would move the PRE the variable stands for, which nautilus
// does not see). False, with a refusal, when e is such a box.
func (c *rungCtx) otherBoxesAgree(e ld.Element, st, val, instBase, instIdx string) bool {
	name := strings.TrimSpace(val)
	if st == "TIMER" {
		if v, ok := toTimeOfVar(name); ok {
			name = v
		}
	}
	for _, key := range c.lw.preOfKeys() {
		a := c.lw.preOf[key]
		base, rest := splitRef(a.inst)
		if !strings.EqualFold(base, instBase) || strings.EqualFold(a.name, name) {
			continue
		}
		_, boxLit := parseInt(strings.TrimSuffix(strings.TrimPrefix(instIdx, "["), "]"))
		_, aliasLit := parseInt(strings.TrimSuffix(strings.TrimPrefix(rest, "["), "]"))
		if instIdx != "" && rest != "" && boxLit && aliasLit && !strings.EqualFold(instIdx, rest) {
			continue // another element
		}
		c.lw.diag(rulePreset, c.r.Line, c.r.Name, "%s:%s: preset %q, but %s stands for the .PRE of %s (@logix pre-of, line %d); every box of it takes %s as its preset", e.Inst, e.Type, val, a.name, a.inst, a.line, a.name)
		return false
	}
	return true
}

// onePreset refuses a call of a timer or counter (or one element) whose
// preset is not the one an earlier call gives it. Logix has one PRE: a
// literal lives in the tag's data and a MOVE ahead of a rung sticks, so every
// call runs on the last one set, where nautilus gives each call its own.
// fixed is a literal no MOVE carries; two MOVEs each set their own.
func (c *rungCtx) onePreset(e ld.Element, key, val string, lit int64, fixed bool) bool {
	if c.lw.presetCalls == nil {
		c.lw.presetCalls = map[string]presetCall{}
	}
	k := strings.ToLower(key)
	was, seen := c.lw.presetCalls[k]
	if !seen {
		c.lw.presetCalls[k] = presetCall{key, val, lit, fixed, c.r.Name, c.r.Line}
		return true
	}
	if !was.fixed && !fixed || was.fixed && fixed && was.lit == lit {
		return true
	}
	two := ""
	if was.fixed != fixed {
		two = " (a literal and a tag count as two presets, even when the tag holds the literal's value)"
	}
	c.lw.diag(rulePreset, c.r.Line, c.r.Name, "%s:%s: rung %s (line %d) gives %s preset %s, and this rung gives it preset %s: Logix keeps one preset for both calls, so one of them would run on the other's%s. Give both calls one preset, or use a block for each", e.Inst, e.Type, was.rung, was.line, was.key, was.val, val, two)
	return false
}

// presetCall is the first call's preset of a block, for onePreset.
type presetCall struct {
	key   string // as the first call spells it
	val   string
	lit   int64
	fixed bool
	rung  string
	line  int
}

// notePreMove records that a MOVE in the logic writes a block's preset:
// its PRE is the logic's, never a code value (CodeValues). The key is the
// block's name for a whole tag or every element of an array (a computed
// index can land anywhere), "name[3]" for one element a literal index
// names.
func (lw *lowered) notePreMove(key string) {
	if lw.movedPre == nil {
		lw.movedPre = map[string]bool{}
	}
	lw.movedPre[strings.ToLower(key)] = true
}

// preKey is notePreMove's key for a call: the element for a literal
// index, else the whole block.
func preKey(base string, literalIdx bool, idx int) string {
	if literalIdx {
		return fmt.Sprintf("%s[%d]", base, idx)
	}
	return base
}

// scanPresets finds the variables that feed a preset, before declarations
// are typed: a TIME variable is legal only in that role.
func (lw *lowered) scanPresets(elems []ld.Element) {
	for _, e := range elems {
		switch e.Kind {
		case "branch":
			for _, leg := range e.Legs {
				lw.scanPresets(leg)
			}
		case "fb":
			if base, idx := splitRef(e.Inst); idx != "" {
				inner := strings.TrimSuffix(strings.TrimPrefix(idx, "["), "]")
				if _, lit := parseInt(inner); !lit {
					lw.computedIdx[strings.ToLower(base)] = true
				}
			}
			for _, a := range splitArgs(e.Args) {
				pin, val, isOut, ok := splitBinding(a)
				if !ok || isOut {
					continue
				}
				if up := strings.ToUpper(pin); up == "PT" || up == "PV" {
					if isRef(val) {
						lw.presetVars[strings.ToLower(val)] = true
					}
				}
			}
		}
	}
}

func (lw *lowered) findTag(name string) *tagDef {
	for i := range lw.ctrlTags {
		if strings.EqualFold(lw.ctrlTags[i].Name, name) {
			return &lw.ctrlTags[i]
		}
	}
	for i := range lw.progTags {
		if strings.EqualFold(lw.progTags[i].Name, name) {
			return &lw.progTags[i]
		}
	}
	return nil
}

// userBlock reports whether a name is a user FUNCTION_BLOCK the model's
// catalog or a library declares.
func (lw *lowered) userBlock(typ string) bool {
	for _, t := range lw.model.FBTypes {
		if t.User && strings.EqualFold(t.Name, typ) {
			return true
		}
	}
	return lw.libs().fbs[strings.ToLower(typ)]
}

// userFunction reports whether a name is a user FUNCTION a library declares.
func (lw *lowered) userFunction(name string) bool {
	return lw.libs().fns[strings.ToLower(name)]
}

// splitBinding reads `PIN := value` or `PIN => target`.
func splitBinding(a string) (pin, val string, isOut, ok bool) {
	for _, sep := range []string{":=", "=>"} {
		if i := strings.Index(a, sep); i > 0 {
			pin = strings.TrimSpace(a[:i])
			val = strings.TrimSpace(a[i+len(sep):])
			return pin, val, sep == "=>", pin != "" && val != ""
		}
	}
	return "", "", false, false
}

// splitBit separates a trailing bit index: "Word.3" → "Word", "3";
// "P.Status.12" → "P.Status", "12". Anything else → ref, "".
func splitBit(ref string) (string, string) {
	i := strings.LastIndex(ref, ".")
	if i < 0 || i == len(ref)-1 {
		return ref, ""
	}
	for _, c := range ref[i+1:] {
		if c < '0' || c > '9' {
			return ref, ""
		}
	}
	return ref[:i], ref[i+1:]
}

func isIntType(typ string) bool {
	up := strings.ToUpper(strings.TrimSpace(typ))
	if i := strings.LastIndex(up, " OF "); strings.HasPrefix(up, "ARRAY") && i >= 0 {
		up = strings.TrimSpace(up[i+4:])
	}
	switch up {
	case "SINT", "INT", "DINT", "LINT", "USINT", "UINT", "UDINT", "ULINT":
		return true
	}
	return false
}

// elemType strips an ARRAY [..] OF wrapper: "ARRAY [0..3] OF TON" → "TON".
func elemType(typ string) string {
	up := strings.TrimSpace(typ)
	if i := strings.LastIndex(strings.ToUpper(up), " OF "); strings.HasPrefix(strings.ToUpper(up), "ARRAY") && i >= 0 {
		return strings.TrimSpace(up[i+4:])
	}
	return up
}

// toTimeOfVar reads TO_TIME(v) or DINT_TO_TIME(v) (INT_TO_TIME, SINT_TO_TIME)
// of a plain variable v.
func toTimeOfVar(val string) (string, bool) {
	val = strings.TrimSpace(val)
	open := strings.IndexByte(val, '(')
	if open < 0 || !strings.HasSuffix(val, ")") {
		return "", false
	}
	switch strings.ToUpper(strings.TrimSpace(val[:open])) {
	case "TO_TIME", "DINT_TO_TIME", "INT_TO_TIME", "SINT_TO_TIME":
	default:
		return "", false
	}
	v := strings.TrimSpace(val[open+1 : len(val)-1])
	if !isRef(v) || strings.ContainsAny(v, ".[") {
		return "", false
	}
	return v, true
}

// timeMemberRef reports a path to a TIME member (or an element of a TIME
// array member) of a STRUCT: a DINT of milliseconds on Logix.
func (c *rungCtx) timeMemberRef(ref string) bool {
	if !isRef(ref) || !strings.Contains(ref, ".") {
		return false
	}
	base, _ := splitRef(ref)
	v, ok := c.lw.vars[strings.ToLower(base)]
	if !ok || c.lw.rawTypes[strings.ToLower(elemType(v.Type))] == nil {
		return false // a timer's ET and PT are TIME too, and have their own paths
	}
	w := &stWriter{lw: c.lw}
	x := parseSTExpr(ref)
	return x != nil && w.typeOf(x) == "TIME"
}

// returns reports whether the rung ends in a ( RETURN ).
func (c *rungCtx) returns() bool {
	ret := false
	c.r.EachCoil(func(e ld.Element) { ret = ret || e.Mode == "RETURN" })
	return ret
}
