package importer

import (
	"bytes"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/lang/ld"
	"github.com/joyautomation/nautilus/logix/pragma"
	"github.com/joyautomation/nautilus/logix/writer"
)

// parsed is one Logix rung with its term tree.
type parsed struct {
	rg    l5x.Rung
	at    int // its index in the routine
	terms []l5x.Term
	drop  bool // folded into another rung, or an empty or NOP rung (keep)
	// keep is the rung a dropped one still emits where it stood: an
	// empty or NOP rung, which nautilus carries as an empty RUNG.
	keep *outRung
	// cont is the rung this one continues: the writer splits a rung at a
	// TOF or CTU and heads the rest with XIC(inst.DN); nautilus continues
	// from the block's Q in the same rung.
	cont *parsed
	// refused is why the rung keeps its Logix text, known before anything
	// of it is lowered or folded (sharedONS).
	refused *refusal
}

// routine is the per-routine lowering state: the folds found in the
// pre-pass and the output.
type routine struct {
	// limits: the LIMITs the rung being lowered turned into compares, as
	// (shape, low, test, high); the rung's header names them (pragma.LimitMarker).
	limits [][4]string
	// oneShots: the OSRs and OSFs the rung being lowered carried as
	// ( P q ) ( st ); the rung's header names them (pragma.OneShotMarker).
	oneShots []pragma.OneShot
	// onsEdges: the ONSs of the rung being lowered that became edges, in
	// order, carried or not (carryONS).
	onsEdges []onsEdge
	// pulses: the instances of the one-shots of a whole condition the rung
	// being lowered became, declared once the rung is carried (carryPulse).
	pulses map[string]bool
	// onRung and allRung: the rung's own series being lowered (not a branch
	// leg's), and every instruction that runs on it (carryPulse).
	onRung, allRung []l5x.Term
	// enableLimits: the LIMITs of an enable helper's condition, by the call rung they land on.
	enableLimits map[int][][4]string
	// realExpr: the CPT being lowered computes in REAL (#782).
	realExpr bool
	// exprTypes: the operands a negative constant in the expression being
	// lowered takes its type from (constOperand).
	exprTypes []string
	im        *importer
	sc        *scope
	p         *pou
	src       *l5x.Routine
	rungs     []*parsed
	// edges maps a one-shot's output tag to the edge contact it folds to
	// (+Name / -Name); the helper rung itself is dropped.
	edges map[string]string
	// presetVar maps a block rung and the timer/counter instance it runs
	// (siteKey) to the variable a MOVE ahead of it fed its preset from;
	// the MOVE rung is dropped.
	presetVar map[string]string
	// resetCond maps a block rung and the counter it counts (siteKey) to
	// the condition of the RES rung that followed the count; the RES rung
	// is dropped.
	resetCond map[string]string
	// resetRung is the index of the folded RES rung, by the same key.
	resetRung map[string]int
	// presetLit maps a block rung and an instance it runs (siteKey) to
	// the literal a MOVE ahead of the rung set its preset to.
	presetLit map[string]int64
	// folded holds, by the index of the block rung that takes them, the
	// helper rungs the pre-pass folded into that rung's call: the MOVEs
	// that set a preset and the RES rungs bound to a reset pin. Each
	// counts as carried only through that rung: a block rung kept as
	// Logix text or skipped gives them back, and so does the end of the
	// routine for any no carried rung took (giveBack).
	folded map[int][]*parsed
	// counts: per instance (instKey), what the routine's rungs do with it
	// (countInstances).
	counts map[string]*instCounts
	// passed is the index of the rung the pre-pass is at: it has decided
	// which rungs ahead of it continue another (chained).
	passed int
	// at is the index of the source rung being lowered: the key, with the
	// instance, of the preset a MOVE ahead of it folded into its call.
	at int
	// edgeParts maps an edge of the rung being lowered (+x, ( P y )),
	// whose storage bit the export names as the writer does, to the rung
	// part of that name; helperParts maps the output bit of a writer's edge
	// helper the pre-pass folded to its storage's rung part. The rung's
	// header names the part when it is not the rung's own (edgeMarker).
	edgeParts   map[string]string
	helperParts map[string]string
	// enParts maps an Add-On Instruction call of the rung being lowered
	// whose en_ helper the pre-pass folded to the rung part of the
	// helper's name (pragma.EnRungOf): the header names it when it is not
	// the rung's own (enMarker).
	enParts map[string]string
	// timerReset maps a timer run by TON to the condition of a RES rung on
	// it: the dialect's TONR Reset pin.
	timerReset map[string]string
	// enable maps a rung index to the condition the writer put on an
	// en_ helper rung ahead of an Add-On Instruction call.
	enable map[int][]string
	// enFolded holds the en_ helpers the pre-pass folded into their
	// call's rung (writersEn), lower-cased: the call's operand for one is
	// the rung's power. Any other en_ tag is the program's own.
	enFolded map[string]bool
	// refs counts operand bases, for the preset fold.
	refs map[string]int
	// presetCalc maps a timer/counter instance whose PRE the logic writes
	// (MUL(sp,1000,t.PRE)) to the variable that carries it (#700): every
	// write and read of t.PRE goes to it, and the call binds it, so the
	// computed preset is what the block runs on. presetBad names an
	// instance whose written preset has no such form, with why.
	presetCalc map[string]string
	presetBad  map[string]string
	// presetMs maps a block rung and a timer it runs (siteKey) to the DINT
	// a MOVE ahead of the rung fed its preset from, when that DINT is also
	// used elsewhere (so it stays a DINT): the call binds PT := TO_TIME(v). It is how the writer writes
	// a computed preset back (#700).
	presetMs map[string]string
	// enableTerms are the en_ helper rung's conditions behind enable.
	enableTerms map[int][]l5x.Term
	// enableEdgeParts are the edge parts (edgeParts) the en_ helper rung's
	// conditions noted, by the index of the call's rung: its header names
	// them with the call's own edges.
	enableEdgeParts map[int]map[string]string
	// elems and instrIdx: where each element of the rung being lowered
	// came from, for splitSafe (splitguard.go).
	elems    map[string]elemSrc
	instrIdx map[*l5x.Instr]int
	// placed are the element texts split kept a coil in: a coil mid-rung,
	// or a branch with a coil in a leg (holdsCoil).
	placed map[string]bool
}

type refusal struct {
	reason, text string
}

func (r *refusal) Error() string { return r.reason + ": " + r.text }

func refuse(reason, format string, a ...any) *refusal {
	return &refusal{reason: reason, text: fmt.Sprintf(format, a...)}
}

var (
	numLit = regexp.MustCompile(`^[+-]?(\d+(\.\d*)?([eE][+-]?\d+)?|\d+#[0-9A-Fa-f_]+)$`)
	genEn  = regexp.MustCompile(`^en_[A-Za-z0-9_]+$`)
)

// lowerRoutine imports one ladder routine into p.
func (im *importer) lowerRoutine(sc *scope, r *l5x.Routine, p *pou) {
	rt := &routine{im: im, sc: sc, p: p, src: r, edges: map[string]string{}, presetVar: map[string]string{}, resetCond: map[string]string{}, resetRung: map[string]int{}, presetLit: map[string]int64{}, timerReset: map[string]string{}, enable: map[int][]string{}, refs: map[string]int{}}
	p.src, p.sc = r, sc
	for i, rg := range r.Rungs {
		pr := &parsed{rg: rg, at: i}
		terms, err := l5x.ParseRung(rg.Text)
		if err != nil {
			rt.skip(pr, "parse", rg.Text)
			pr.drop = true
		} else {
			pr.terms = terms
			walkTerms(terms, func(in *l5x.Instr) {
				for _, a := range in.Args {
					rt.refs[strings.ToLower(baseOf(a))]++
				}
			})
		}
		rt.rungs = append(rt.rungs, pr)
	}
	p.total = len(r.Rungs)
	rt.noteHeld()
	first := len(p.rungs)
	for i, pr := range rt.rungs {
		if pr.refused = rt.sharedONS(pr.terms); pr.refused == nil {
			pr.refused = im.refused[rungAt{r, i}]
		}
		if pr.refused == nil {
			pr.refused = rt.sharedRung(pr.terms)
		}
	}
	rt.counts = rt.countInstances()
	rt.prepass()
	if len(rt.sc.resetRES) > 0 {
		im.proj.note(rt.sc.owner, -1, "reset-res", "counters "+strings.Join(rt.sc.resetRES, ", ")+": reset with RES, which clears the count-up bit too, so on the controller an input still on at the reset counts once more, and in nautilus it does not; @logix reset: RES keeps RES on the way back")
	}
	if len(rt.sc.resetAfter) > 0 {
		im.proj.note(rt.sc.owner, -1, "reset-after", "timers "+strings.Join(rt.sc.resetAfter, ", ")+": reset by their own done bit right after the TON; the done bit is on for one scan in nautilus, which a tool outside this routine (an HMI, another task) reads where the controller never shows it (expected, not measured); @logix reset: after keeps the RES right after the TON on the way back")
	}
	rt.scanPresetWrites()
	for i, pr := range rt.rungs {
		if pr.drop {
			if pr.keep != nil {
				rt.p.rungs = append(rt.p.rungs, *pr.keep)
			}
			continue
		}
		rt.lower(i, pr)
	}
	// A helper no carried rung took is not carried either.
	for _, j := range slices.Sorted(maps.Keys(rt.folded)) {
		rt.giveBack(j, "the block rung it was folded into, rung "+fmt.Sprint(rt.rungs[j].rg.Number)+", is not carried")
	}
	rt.dropClashingEdgeRungs(first)
	rt.keptNames(first)
	p.complete = p.imported == p.total
	if f := im.forced[r]; f != nil && f.quiet {
		im.proj.Notes = append(im.proj.Notes, Note{Owner: sc.owner, Rung: -1, Reason: "self-check", Why: f.why, Text: f.text})
	}
	if f := im.forced[r]; f != nil && !f.quiet {
		p.complete, p.selfCheck = false, f.why
		p.header = append(p.header,
			fmt.Sprintf("Imported from %s by `naut logix import`: %d of %d rungs carried.", sc.owner, p.imported, p.total),
			"The import's self-check found that the Logix writer would not give it back",
			"as the controller has it ("+safeComment(f.why)+"); this program is NOT deployable",
			"until that is rewritten in nautilus.")
		im.proj.Notes = append(im.proj.Notes, Note{Owner: sc.owner, Rung: -1, Reason: "self-check", Why: f.why, Text: f.text})
	} else if !p.complete {
		p.header = append(p.header,
			fmt.Sprintf("Imported from %s by `naut logix import`: %d of %d rungs carried.", sc.owner, p.imported, p.total),
			"The rest are kept below as comments; this program is NOT deployable",
			"until they are rewritten in nautilus.")
	} else {
		p.header = append(p.header, fmt.Sprintf("Imported from %s by `naut logix import`.", sc.owner))
	}
	if p.verbatim > 0 {
		if p.verbatim == 1 {
			p.header = append(p.header,
				"1 of its rungs is kept as Logix text (@logix verbatim): the Logix writer sends it",
				"back unchanged, and nautilus does not run or simulate it.")
		} else {
			p.header = append(p.header,
				fmt.Sprintf("%d of its rungs are kept as Logix text (@logix verbatim): the Logix writer sends them", p.verbatim),
				"back unchanged, and nautilus does not run or simulate them.")
		}
	}
	im.proj.Routines++
	if p.complete {
		im.proj.Complete++
	}
	im.proj.Rungs += p.total
	im.proj.Imported += p.imported
	im.proj.Verbatim += p.verbatim
}

// keptNames sets the scope's named tags to the operands of the rungs the
// import kept, whatever they lowered to (a one-shot's storage bit folds
// into an edge, and no declaration names it): a tag only a refused rung
// names is not named, so declareUnused carries it (#1877). The lookups
// the lowering made do not count; a refused rung made some.
func (rt *routine) keptNames(first int) {
	n := map[string]int{}
	for k, c := range rt.refs {
		n[k] = c
	}
	for _, o := range rt.p.rungs[first:] {
		if o.Skipped == "" {
			continue
		}
		terms, err := l5x.ParseRung(o.Body)
		if err != nil {
			continue
		}
		walkTerms(terms, func(in *l5x.Instr) {
			for _, a := range in.Args {
				n[strings.ToLower(baseOf(a))]--
			}
		})
	}
	rt.sc.named = map[string]bool{}
	for k, c := range n {
		if c > 0 {
			rt.sc.named[k] = true
		}
	}
}

func baseOf(ref string) string {
	if i := strings.IndexAny(ref, ".["); i >= 0 {
		return ref[:i]
	}
	return ref
}

func (rt *routine) skip(pr *parsed, reason, text string) {
	rt.skipWhy(pr, reason, "", text)
}

func (rt *routine) skipWhy(pr *parsed, reason, why, text string) {
	header, lines := rungComment(pr.rg.Comment)
	if header != "" {
		lines = append(lines, header)
	}
	label := reason
	if why != "" {
		label = reason + ": " + why
	}
	rt.p.rungs = append(rt.p.rungs, outRung{Lines: lines, Skipped: label, Body: strings.TrimSpace(text)})
	rt.p.markSource(pr.at, false)
	rt.im.proj.Notes = append(rt.im.proj.Notes, Note{Owner: rt.sc.owner, Rung: pr.rg.Number, Reason: reason, Why: why, Text: strings.TrimSpace(text)})
}

// keepOrSkip keeps a rung the import cannot carry as its Logix text, a
// `@logix verbatim` rung the Logix writer sends back unchanged, when every
// name in it is a declared nautilus variable; otherwise it is skipped, a
// comment, as before, and the note says why it was not kept. A rung kept
// so is carried for the Logix round trip, never run by nautilus.
func (rt *routine) keepOrSkip(pr *parsed, reason, why string) {
	v, whyNot := rt.verbatim(pr, reason, why)
	if whyNot != "" {
		rt.skipNotKept(pr, reason, why, whyNot)
		return
	}
	rt.keepVerbatim(pr, v, reason, why, true)
}

// skipNotKept skips pr, a comment, its note saying why it was not kept
// as Logix text: said once when that is what refused it in the first
// place (a refused tag).
func (rt *routine) skipNotKept(pr *parsed, reason, why, whyNot string) {
	if whyNot != reason+": "+why && whyNot != why {
		if why != "" {
			why += "; "
		}
		why += "not kept as Logix text: " + whyNot
	}
	rt.skipWhy(pr, reason, why, pr.rg.Text)
}

// keepVerbatim emits pr as the verbatim rung v; count says whether it
// is newly carried (a helper the pre-pass folded already is).
func (rt *routine) keepVerbatim(pr *parsed, v ld.Verbatim, reason, why string, count bool) {
	rt.p.rungs = append(rt.p.rungs, outRung{Name: fmt.Sprintf("r%d", pr.rg.Number), Comment: v.Pragma()})
	rt.p.markSource(pr.at, true)
	if count {
		rt.p.imported++
	}
	rt.p.verbatim++
	rt.im.proj.Notes = append(rt.im.proj.Notes, Note{Owner: rt.sc.owner, Rung: pr.rg.Number, Reason: reason, Why: why, Text: v.Text, Kept: true})
}

// verbatim is the rung as Logix text, its operands the nautilus names of
// the tags it names, or why it cannot be kept so. Its text names each tag
// as nautilus does (a promoted program tag is <Program>_<Tag>), renamed
// with l5x.RenameIdents as the writer renames it back.
func (rt *routine) verbatim(pr *parsed, reason, why string) (ld.Verbatim, string) {
	text := strings.TrimSpace(pr.rg.Text)
	refs, found, not := rt.verbatimOperands(pr)
	if not != "" {
		return ld.Verbatim{}, not
	}
	rename := map[string]string{}
	operands := make([]string, len(found))
	for k, f := range found {
		if !rt.im.declareFound(rt.sc, rt.p, f, "") {
			return ld.Verbatim{}, refs.Tags[k] + " has no nautilus declaration"
		}
		operands[k] = f.name
		if !strings.EqualFold(f.name, refs.Tags[k]) {
			rename[strings.ToLower(refs.Tags[k])] = f.name
		}
	}
	if len(rename) > 0 {
		text = l5x.RenameIdents(text, rename, false)
	}
	label := reason
	if why != "" {
		label += ": " + why
	}
	return ld.Verbatim{Vendor: "logix", Text: text, Operands: operands, Comment: strings.TrimSpace(strings.ReplaceAll(pr.rg.Comment, "\r\n", "\n")), Reason: label}, ""
}

// verbatimOperands is the tags rung pr's text names and what each is, or
// why it cannot be kept as Logix text. It declares nothing: keepCallOrSkip
// asks it of a call and its helper before either is declared.
func (rt *routine) verbatimOperands(pr *parsed) (l5x.RungRefs, []*found, string) {
	refs, err := l5x.RungOperands(strings.TrimSpace(pr.rg.Text))
	if err != nil {
		return refs, nil, "its text does not parse"
	}
	if len(refs.Modules) > 0 {
		// A rack point named directly: a write nautilus's analysis of the
		// rung would not see (an import gives it an alias tag elsewhere).
		return refs, nil, "it names rack point " + refs.Modules[0]
	}
	found := make([]*found, len(refs.Tags))
	for k, base := range refs.Tags {
		f := rt.sc.lookup(base)
		switch {
		case f == nil:
			return refs, nil, "tag " + base + " is not in scope"
		case f.refused != nil:
			return refs, nil, f.refused.Error()
		case strings.EqualFold(f.dtype, "TIMER"), strings.EqualFold(f.dtype, "COUNTER"), strings.EqualFold(f.dtype, "MESSAGE"):
			// A timer, counter or MSG instance: its preset and state are
			// carried only by the rung that runs it, as a block call.
			return refs, nil, base + " is a " + f.dtype + " instance"
		case rt.im.sharedInstance(rt.sc, f):
			return refs, nil, rt.im.sharedRefusal(rt.sc, f).Error()
		case rt.im.globalAOI(rt.sc, f) != nil:
			// A kept rung reads its operands as values, which a tag
			// holding a block is not: `naut check` would refuse it.
			return refs, nil, base + " is a block held in a tag, which a rung kept as Logix text cannot name"
		}
		found[k] = f
	}
	return refs, found, ""
}

// ── the pre-pass: folding the writer's idioms back ──────────────────────────

func instrIs(t l5x.Term, mnemonics ...string) *l5x.Instr {
	if t.Instr == nil {
		return nil
	}
	for _, m := range mnemonics {
		if strings.EqualFold(t.Instr.Mnemonic, m) {
			return t.Instr
		}
	}
	return nil
}

func (rt *routine) prepass() {
	for i, pr := range rt.rungs {
		rt.passed = i
		if pr.drop || pr.refused != nil {
			continue
		}
		terms := pr.terms
		// A MOVE onto a preset folds into a call only without a comment:
		// the call's rung has no place for it, so a commented one stays a
		// rung of its own, and the export gives the comment back on it. A
		// RES cannot stay a rung (a timer or counter instance is not kept
		// as Logix text): it folds, and resetNote says its comment is lost.
		commented := strings.TrimSpace(pr.rg.Comment) != ""
		if len(terms) == 0 {
			// An empty rung (`;`): an empty RUNG, nautilus's comment rung,
			// kept where it stood. The Logix writer spells it NOP(), the
			// only form Studio verifies; an export holding `;` did not
			// verify, so the diff reads that rung CHANGED.
			h, lines := rungComment(pr.rg.Comment)
			pr.keep = &outRung{Name: fmt.Sprintf("r%d", pr.rg.Number), Comment: h, Lines: lines}
			rt.im.proj.note(rt.sc.owner, -1, "empty-rung", fmt.Sprintf("rung %d is empty (;), which Studio does not verify: it is carried as an empty RUNG, which the Logix writer writes back as NOP()", pr.rg.Number))
			pr.drop = true
			rt.p.imported++
			continue
		}
		// XIC(x)OSR(st,q) / OSF: the writer's edge helper. q reads as +x
		// / -x. Only the helper the writer names (pragma.EdgeHelper), and
		// only where the fold loses nothing: nothing else names st, not
		// even a contact, and nothing else writes q. A one-shot on the
		// program's own tags is lowered like any rung, both its bits kept.
		if len(terms) == 2 {
			if x := instrIs(terms[0], "XIC"); x != nil && len(x.Args) == 1 {
				if os := instrIs(terms[1], "OSR", "OSF"); os != nil && len(os.Args) == 2 && rt.edgeHelper(os, x.Args[0]) &&
					rt.namedElsewhere(os, 0, nil, nil) == "" && rt.namedElsewhere(os, 1, []string{"XIC"}, nil) == "" && !rt.edgeWrittenAhead(i, os.Args[1], x.Args[0]) {
					sign := "+"
					if strings.EqualFold(os.Mnemonic, "OSF") {
						sign = "-"
					}
					rt.edges[strings.ToLower(os.Args[1])] = sign + x.Args[0]
					rt.edges["st:"+strings.ToLower(os.Args[0])] = ""
					if part, ok := rt.edgePart(os.Mnemonic, os.Args[0], x.Args[0]); ok {
						if rt.helperParts == nil {
							rt.helperParts = map[string]string{}
						}
						rt.helperParts[strings.ToLower(os.Args[1])] = part
					}
					pr.drop = true
					rt.p.imported++
					continue
				}
			}
		}
		// MOVE(500,inst.PRE) ahead of the block's rung: the writer's preset
		// for an element of a variable-indexed array. It is the literal
		// PT := / PV :=. Only there: the writer gives the literal preset of
		// any other instance back in the tag's data, not as a MOVE, so that
		// MOVE stays a rung that sets the instance's preset variable
		// (scanPresetWrites), which the writer gives back as it was.
		if len(terms) == 1 && !commented {
			if mv := instrIs(terms[0], "MOVE", "MOV"); mv != nil && len(mv.Args) == 2 && strings.HasSuffix(strings.ToUpper(mv.Args[1]), ".PRE") && numLit.MatchString(mv.Args[0]) {
				inst := mv.Args[1][:len(mv.Args[1])-4]
				if blk, j := rt.blockRungAfter(i, inst); blk != "" && rt.reasserted(inst) && rt.presetFoldable(i, j, inst, "") {
					var n int64
					fmt.Sscan(mv.Args[0], &n)
					rt.presetLit[siteKey(j, inst)] = n
					rt.foldInto(j, pr)
					pr.drop = true
					rt.p.imported++
					continue
				}
			}
		}
		// MOVE(v,inst.PRE) ahead of the block's rung: a variable preset.
		if len(terms) == 1 && !commented {
			if mv := instrIs(terms[0], "MOVE", "MOV"); mv != nil && len(mv.Args) == 2 && strings.HasSuffix(strings.ToUpper(mv.Args[1]), ".PRE") && isPlainRef(mv.Args[0]) {
				inst := mv.Args[1][:len(mv.Args[1])-4]
				if blk, j := rt.blockRungAfter(i, inst); blk != "" && rt.presetFoldable(i, j, inst, mv.Args[0]) {
					v := rt.sc.lookup(mv.Args[0])
					f := rt.sc.lookup(baseOf(inst))
					// The timer's or counter's own PRE in the export has no place once the
					// call takes PT or PV from a variable (the call's literal is
					// where the writer reads it): a nonzero one keeps the MOVE
					// a rung, and the pre-of variable carries the PRE.
					keepsPRE := f != nil && (strings.EqualFold(f.dtype, "TIMER") || strings.EqualFold(f.dtype, "COUNTER")) && presetOf(f, inst) != 0
					if v != nil && f != nil && v.tag != nil && v.dims == "" && !keepsPRE {
						vt := strings.ToUpper(v.dtype)
						ok := false
						switch strings.ToUpper(f.dtype) {
						case "TIMER":
							// The variable becomes a TIME: only when the
							// preset is all it feeds, and it is a program's
							// own tag: a controller tag stays a DINT, and an
							// Add-On Instruction has no TIME to write.
							ok = vt == "DINT" && !v.ext && !strings.HasPrefix(rt.sc.owner, "AOI:") && rt.refs[strings.ToLower(mv.Args[0])] == rt.presetMoves(mv.Args[0])
						case "COUNTER":
							ok = vt == "DINT" || vt == "INT" || vt == "SINT"
						}
						if ok && inst == baseOf(inst) {
							rt.presetVar[siteKey(j, inst)] = mv.Args[0]
							rt.foldInto(j, pr)
							pr.drop = true
							rt.p.imported++
							continue
						}
						// A DINT of milliseconds the logic also uses
						// elsewhere: it stays a DINT, and the timer
						// runs on it (#700).
						if strings.EqualFold(f.dtype, "TIMER") && vt == "DINT" && presetInst(inst, f) {
							if rt.presetMs == nil {
								rt.presetMs = map[string]string{}
							}
							rt.presetMs[siteKey(j, inst)] = mv.Args[0]
							rt.foldInto(j, pr)
							pr.drop = true
							rt.p.imported++
							continue
						}
					}
				}
			}
		}
		// <cond>RES(c) after the rung that counts c: the CTU's R pin.
		// A reset pin is one reset at one call, so only the one RES of an
		// instance one block rung runs folds: two resets would come back
		// as one, and one reset bound to two calls as two (resetOnce).
		// Or each count has a RES of its own right behind it, which binds
		// to that call (resetsPaired).
		// The writer's own reset, <cond>CLR(c.ACC)OTU(c.DN), which leaves
		// CU alone, folds the same; a RES keeps its form by the pragma
		// reset: RES on the counter. Where that pair does not fold, or a
		// RES of its declaration does (one declaration, one form), it is
		// the logic it was, never refused.
		if n := len(terms); n >= 2 {
			res, nc := resetIn(terms)
			clr := res != nil && res.Mnemonic == "CLR"
			if clr && rt.resBase(baseOf(res.Args[0])) {
				res = nil
			}
			refuseRes := func(why string) {
				if !clr {
					pr.refused = refuse("RES", "%s", why)
				}
			}
			if res != nil && len(res.Args) == 1 {
				c := strings.ToLower(res.Args[0])
				if f := rt.sc.lookup(baseOf(res.Args[0])); f != nil && strings.EqualFold(f.dtype, "COUNTER") && rt.countRungBefore(i, c) {
					if cond, ok := rt.boolCond(terms[:nc]); ok {
						if why := rt.resetOnce(res.Args[0]); why != "" && !rt.resetsPaired(res.Args[0]) {
							refuseRes(why)
							continue
						}
						j := rt.countRungAt(i, c)
						if j < 0 {
							continue // its CTU rung keeps its Logix text: so does the RES (lower)
						}
						if why := rt.resetAfter(j, i, res.Args[0]); why != "" {
							refuseRes(why)
							continue
						}
						if why := rt.resetReadsCount(j, i, res.Args[0], terms[:nc]); why != "" {
							refuseRes(why)
							continue
						}
						if base := baseOf(res.Args[0]); !clr && !slices.ContainsFunc(rt.sc.resetRES, func(b string) bool { return strings.EqualFold(b, base) }) {
							rt.sc.resetRES = append(rt.sc.resetRES, base)
						}
						rt.resetCond[siteKey(j, c)] = cond
						rt.resetRung[siteKey(j, c)] = i
						rt.resetNote(pr, res.Args[0])
						rt.foldInto(j, pr)
						pr.drop = true
						rt.p.imported++
						continue
					}
				}
				// <cond>RES(t) right ahead of the rung that runs t with
				// TON, where the writer puts it: the logix dialect's TONR,
				// Reset := cond, which resets at the call, ahead of the
				// timing. (A TON's rung-in dropping already resets it; RES
				// is the extra reset.) A RES after the TON stays: other
				// rungs read the timer between the two.
				if f := rt.sc.lookup(baseOf(res.Args[0])); f != nil && strings.EqualFold(f.dtype, "TIMER") && rt.timerRunBy(res.Args[0]) == "TON" {
					if cond, ok := rt.boolCond(terms[:n-1]); ok {
						why := rt.resetOnce(res.Args[0])
						after := false
						if why == "" && !rt.headsTON(i+1, res.Args[0]) {
							if why = rt.resetAway(i, res.Args[0]); rt.runsAt(rt.blockRung(res.Args[0]), "TON", res.Args[0]) && rt.blockRung(res.Args[0]) < i {
								why = rt.selfReset(i, f, res.Args[0], terms[:n-1], why)
								after = why == ""
							}
						}
						if j := rt.blockRung(res.Args[0]); why == "" && j > i {
							if rt.namedAhead(i, j, res.Args[0], res.Args[0], nil) {
								why = fmt.Sprintf("the rungs that run timer %s read it ahead of its TON, after this reset, where nautilus's Reset pin would reset it at the TON, after that read; give that read a tag set on a rung before this reset, here or by hand in nautilus", res.Args[0])
							}
							for _, in := range l5x.Instrs(terms[:n-1]) {
								for _, a := range in.Args {
									if why == "" && rt.namedAhead(i, j, res.Args[0], a, rt.stores) {
										why = fmt.Sprintf("the rungs that run timer %s write %s ahead of its TON, after this reset reads it, where nautilus's Reset pin would read it after that write", res.Args[0], a)
									}
								}
							}
						}
						if why != "" {
							pr.refused = refuse("RES", "%s", why)
							continue
						}
						if after {
							rt.sc.resetAfter = append(rt.sc.resetAfter, baseOf(res.Args[0]))
							for _, d := range rt.p.decls { // declared already, by an earlier rung
								if strings.EqualFold(d.Name, f.name) {
									d.Pragma = localPragma(rt.sc, f)
								}
							}
						}
						rt.timerReset[strings.ToLower(res.Args[0])] = cond
						rt.resetNote(pr, res.Args[0])
						rt.foldInto(rt.blockRung(res.Args[0]), pr)
						pr.drop = true
						rt.p.imported++
						continue
					}
				}
			}
		}
		// <cond>OTE(en_x) ahead of a call that takes en_x: the writer's
		// enable helper for an Add-On Instruction with a rung condition.
		// Only the writer's (writersEn): any other is a tag of the
		// program's, its coil rung and the call's operand kept as they are.
		if n := len(terms); n >= 2 && i+1 < len(rt.rungs) {
			if ote := instrIs(terms[n-1], "OTE"); ote != nil && len(ote.Args) == 1 && genEn.MatchString(ote.Args[0]) && rt.writersEn(i, ote.Args[0]) {
				next := rt.rungs[i+1]
				if len(next.terms) > 0 && next.terms[0].Instr != nil && rt.im.aois[strings.ToLower(next.terms[0].Instr.Mnemonic)] != nil {
					uses := false
					for _, a := range next.terms[0].Instr.Args {
						if strings.EqualFold(a, ote.Args[0]) {
							uses = true
						}
					}
					if uses {
						rt.limits = nil
						kept := rt.edgeParts
						rt.edgeParts = map[string]string{}
						cond, err := rt.series([][]l5x.Term{terms[:n-1]}, false, true)
						noted := rt.edgeParts
						rt.edgeParts = kept
						if err == nil {
							if len(noted) > 0 {
								if rt.enableEdgeParts == nil {
									rt.enableEdgeParts = map[int]map[string]string{}
								}
								rt.enableEdgeParts[i+1] = noted
							}
							rt.enable[i+1] = cond
							// a LIMIT in the helper's condition is named on the call's rung
							if rt.enableLimits == nil {
								rt.enableLimits = map[int][][4]string{}
							}
							rt.enableLimits[i+1] = rt.limits
							if rt.enableTerms == nil {
								rt.enableTerms = map[int][]l5x.Term{}
							}
							rt.enableTerms[i+1] = terms[:n-1]
							rt.edges["st:"+strings.ToLower(ote.Args[0])] = ""
							if rt.enFolded == nil {
								rt.enFolded = map[string]bool{}
							}
							rt.enFolded[strings.ToLower(ote.Args[0])] = true
							pr.drop = true
							rt.p.imported++
							continue
						}
					}
				}
			}
		}
		// XIC(inst.DN)… right after the rung a TOF or CTU ends: the
		// writer's continuation.
		if x := instrIs(terms[0], "XIC"); x != nil && len(x.Args) == 1 && strings.HasSuffix(strings.ToUpper(x.Args[0]), ".DN") && len(terms) > 1 {
			inst := x.Args[0][:len(x.Args[0])-3]
			for j := i - 1; j >= 0 && j >= i-2; j-- {
				prev := rt.rungs[j]
				if prev.drop && prev.keep == nil {
					continue // a helper folded away; an empty rung kept between would come back elsewhere
				}
				if n := len(prev.terms); n > 0 {
					if blk := instrIs(prev.terms[n-1], "TOF", "CTU"); blk != nil && len(blk.Args) > 0 && strings.EqualFold(blk.Args[0], inst) {
						pr.cont = prev
					}
				}
				break
			}
		}
		// NOP(): an empty RUNG, nautilus's comment rung, which the Logix
		// writer writes back as NOP(). Kept with or without a comment.
		if len(terms) == 1 && instrIs(terms[0], "NOP") != nil {
			h, lines := rungComment(pr.rg.Comment)
			pr.keep = &outRung{Name: fmt.Sprintf("r%d", pr.rg.Number), Comment: h, Lines: lines}
			pr.drop = true
			rt.p.imported++
		}
	}
	rt.passed = len(rt.rungs)
}

// resetNote says a RES rung that folds into its call has a comment the
// call's rung does not carry.
func (rt *routine) resetNote(pr *parsed, inst string) {
	if c := strings.TrimSpace(pr.rg.Comment); c != "" {
		rt.im.proj.note(rt.sc.owner, -1, "reset-comment", fmt.Sprintf("rung %d: the comment of the RES of %s, which folds into its call, is not carried (nautilus has no rung of its own for the reset); it read %q", pr.rg.Number, inst, c))
	}
}

// writersEn says h, the coil of rung i, is the enable helper the Logix
// writer makes for the call that starts rung i+1, and nothing else names
// it: its name has the writer's shape for the call's instance as the
// import names it (pragma.EnRungOf), the export names it nowhere but in
// the coil and the call's operand, in all of its scope (usesFor: the
// program's routines of every language, pending test edits, alias
// targets), and nothing in the routine jumps or turns a zone of rungs off,
// so the helper is written each scan right before the call reads it. Its
// tag is declared as the writer declares one (writersDecl) and its rung
// has no comment, which the writer never writes there: a fold would drop
// either. When in doubt it is not. A contact on it, even the one the
// writer continues a call with no BOOL output from, makes it a tag of the
// program's: the rung then comes back as it is, the contact a contact.
func (rt *routine) writersEn(i int, h string) bool {
	next := rt.rungs[i+1]
	if rt.src == nil || len(next.terms) == 0 || next.terms[0].Instr == nil {
		return false
	}
	call := next.terms[0].Instr
	if rt.im.aois[strings.ToLower(call.Mnemonic)] == nil || len(call.Args) == 0 {
		return false
	}
	if strings.TrimSpace(rt.rungs[i].rg.Comment) != "" {
		return false
	}
	if hf := rt.sc.lookup(h); hf == nil || hf.tag == nil || !writersDecl(hf.tag, rt.im.aois[strings.ToLower(hf.tag.Scope)] != nil) {
		return false
	}
	// the instance as nautilus will name it, which the writer names the
	// helper after: a moved or promoted one that changes name keeps the
	// helper a tag
	f := rt.sc.lookup(call.Args[0])
	if f == nil {
		return false
	}
	if _, ok := pragma.EnRungOf(h, rt.im.instanceName(f)); !ok {
		return false
	}
	for _, rg := range rt.src.Rungs {
		if jumpRe.MatchString(rg.Text) {
			return false
		}
	}
	// the coil and the call's operand (the caller has seen it there) are
	// two of them
	return rt.im.usesFor(rt.src)(h) == 2
}

// writersDecl says t is declared as the Logix writer declares a tag it
// makes (genTagMarked, which names the program always): a base BOOL of the
// program, read and written from outside, or a local of the block
// (inBlock), hidden from outside; not constant, with no description and no
// operand comment. A tag declared otherwise says something the project
// would not carry once its coil rung is folded. Its value is not looked
// at: an upload has the bit as the plant left it, and the helper is written
// each scan right before the call reads it.
func writersDecl(t *l5x.Tag, inBlock bool) bool {
	if t == nil || t.Scope == "" || t.Constant || t.Description != "" || len(t.Comments) > 0 || t.Dimensions != "" {
		return false
	}
	if !strings.EqualFold(t.DataType, "BOOL") || t.TagType != "" && !strings.EqualFold(t.TagType, "Base") {
		return false
	}
	access := "Read/Write"
	if inBlock {
		access = "None"
	}
	return t.ExternalAccess == "" || strings.EqualFold(t.ExternalAccess, access)
}

// enHelperFolded says a is an en_ helper the pre-pass folded (enFolded).
func (rt *routine) enHelperFolded(a string) bool {
	return rt.enFolded[strings.ToLower(strings.TrimSpace(a))]
}

func isPlainRef(s string) bool {
	return s != "" && !strings.ContainsAny(s, ".[:?") && !numLit.MatchString(s)
}

// presetMoves counts the MOVE rungs of v onto the preset of a plain timer
// that fold into the call of its block, as the pre-pass folds them: v
// becomes a TIME only when those are all it feeds.
func (rt *routine) presetMoves(v string) int {
	n := 0
	for k, pr := range rt.rungs {
		if len(pr.terms) != 1 {
			continue
		}
		mv := instrIs(pr.terms[0], "MOVE", "MOV")
		if mv == nil || len(mv.Args) != 2 || !strings.EqualFold(mv.Args[0], v) || !strings.HasSuffix(strings.ToUpper(mv.Args[1]), ".PRE") {
			continue
		}
		inst := mv.Args[1][:len(mv.Args[1])-4]
		if f := rt.sc.lookup(inst); f == nil || !strings.EqualFold(f.dtype, "TIMER") || inst != baseOf(inst) {
			continue
		}
		if blk, j := rt.blockRungAfter(k, inst); blk != "" && rt.presetFoldable(k, j, inst, v) {
			n++
		}
	}
	return n
}

// foldInto records that helper rung pr was folded into the call on block
// rung j.
func (rt *routine) foldInto(j int, pr *parsed) {
	if rt.folded == nil {
		rt.folded = map[int][]*parsed{}
	}
	rt.folded[j] = append(rt.folded[j], pr)
}

// giveBack gives back the helper rungs folded into block rung j, which is
// not carried as ladder: kept as Logix text or skipped, it carries no
// preset or reset, so they would vanish from the import.
func (rt *routine) giveBack(j int, why string) {
	for _, h := range rt.folded[j] {
		rt.p.imported--
		reason := "preset-move"
		if len(h.terms) > 0 && instrIs(h.terms[len(h.terms)-1], "RES") != nil {
			reason = "RES"
		}
		rt.keepOrSkip(h, reason, why)
	}
	delete(rt.folded, j)
}

// blockRungAfter finds the block instruction that owns inst in the next
// few rungs (the writer puts the MOVE directly ahead; a person may put a
// comment rung between), and the rung's index.
func (rt *routine) blockRungAfter(i int, inst string) (string, int) {
	for j := i + 1; j < len(rt.rungs) && j <= i+3; j++ {
		if rt.rungs[j].refused != nil {
			continue // kept as Logix text: it takes no preset from the MOVE
		}
		found := ""
		walkTerms(rt.rungs[j].terms, func(in *l5x.Instr) {
			if blockInstr[strings.ToUpper(in.Mnemonic)] && len(in.Args) > 0 && strings.EqualFold(in.Args[0], inst) {
				found = strings.ToUpper(in.Mnemonic)
			}
		})
		if found != "" {
			return found, j
		}
	}
	return "", -1
}

// instCounts is what a routine's rungs do with one timer or counter
// instance: the block instructions that run it, the RES that reset it, and
// the instructions that write its preset.
type instCounts struct{ blocks, resets, presets int }

// instKey names an instance as an operand writes it: lower case, without
// spaces.
func instKey(inst string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(inst), " ", ""))
}

// siteKey names the preset a MOVE folded into: the block rung that takes
// it and the instance.
func siteKey(j int, inst string) string { return fmt.Sprintf("%d:%s", j, instKey(inst)) }

func (rt *routine) countInstances() map[string]*instCounts {
	n := map[string]*instCounts{}
	at := func(inst string) *instCounts {
		k := instKey(inst)
		if n[k] == nil {
			n[k] = &instCounts{}
		}
		return n[k]
	}
	for _, pr := range rt.rungs {
		if res, _ := resetIn(pr.terms); res != nil && res.Mnemonic == "CLR" && !rt.resBase(baseOf(res.Args[0])) {
			at(res.Args[0]).resets++
		}
		walkTerms(pr.terms, func(in *l5x.Instr) {
			m := strings.ToUpper(in.Mnemonic)
			switch {
			case len(in.Args) == 0:
			case blockInstr[m]:
				at(in.Args[0]).blocks++
			case m == "RES":
				at(in.Args[0]).resets++
			case assignInstr[m]:
				if inst, ok := presetOperand(presetDest(in)); ok {
					at(inst).presets++
				}
			}
		})
	}
	return n
}

func (rt *routine) count(inst string) instCounts {
	if c := rt.counts[instKey(inst)]; c != nil {
		return *c
	}
	return instCounts{}
}

// resetOnce is why a RES on inst cannot be bound to the reset pin of its
// block's call, or "": it must be the one RES on inst, and one block rung
// must run inst.
func (rt *routine) resetOnce(inst string) string {
	c := rt.count(inst)
	switch {
	case c.resets > 1:
		return fmt.Sprintf("%d RES on %s in this routine (nautilus binds one reset to the call of its block)", c.resets, inst)
	case c.blocks > 1:
		return fmt.Sprintf("a reset of %s, which %d block instructions in this routine run (nautilus binds a reset to one call)", inst, c.blocks)
	}
	return ""
}

// resetsPaired reports whether every count of counter c is a CTU rung
// with a RES of c of its own after it, where resetAfter has the writer put
// that rung's reset, and no other block or RES names c: each reset then
// binds to its own call, where the writer gives it back.
func (rt *routine) resetsPaired(c string) bool {
	n, paired := rt.count(c), map[int]bool{}
	for k := range rt.rungs {
		if !rt.resetOf(k, c) {
			continue
		}
		j := rt.countRungAt(k, c)
		if j < 0 || rt.resetAfter(j, k, c) != "" {
			return false
		}
		paired[j] = true
	}
	return n.resets == n.blocks && len(paired) == n.resets
}

// presetFoldable reports whether the MOVE onto inst.PRE on rung i can be
// the preset of the call on block rung j. The writer puts that MOVE right
// ahead of the rung the call is on, or of the rung that rung continues:
// only that rung, right ahead of j, and the reset of a TONR, which the
// writer puts after the MOVE, may stand between (even an empty rung would
// come back elsewhere). An
// element of an array run at a computed index has its preset set so ahead
// of each call. Any other instance keeps its preset from one call to the
// next on the controller: the MOVE folds only when it is the one write of
// the preset and j the one block rung on it; otherwise every write stays a
// rung, and the call runs on the variable they write (scanPresetWrites).
// Nor does it fold where the rungs ahead of the block write v, the MOVE's
// source (writtenAhead): the controller has set the preset before that
// write, and nautilus would read v after it.
func (rt *routine) presetFoldable(i, j int, inst, v string) bool {
	for k := i + 1; k < j; k++ {
		if !(k == j-1 && rt.contOf(j, k)) && !rt.resetOf(k, inst) {
			return false
		}
	}
	if v != "" && rt.namedAhead(i, j, inst, v, rt.stores) || rt.namedAhead(i, j, inst, inst+".PRE", nil) {
		return false
	}
	for h := j - 1; h >= j-2 && h >= 0; h-- {
		if h < i && rt.contOf(j, h) {
			return false // j continues a rung ahead of the MOVE: the writer puts the MOVE ahead of that rung
		}
	}
	if !rt.reasserted(inst) {
		c := rt.count(inst)
		return c.presets == 1 && c.blocks == 1
	}
	return true
}

// namedAhead reports that the rungs after rung i, up to the block of inst
// on rung j, name a tag operand names (l5x.NamesTag); with stores set, only
// a store into it counts. A rung the writer sets ahead of the block's rung
// reads before such a store, where nautilus reads at the block; and what
// that rung writes, a read there sees, where nautilus reads before the
// call. inst's own reset (resetOf) is not counted.
func (rt *routine) namedAhead(i, j int, inst, operand string, stores func(*l5x.Instr) []string) bool {
	var ins []*l5x.Instr
	for k := i + 1; k <= j && k < len(rt.rungs); k++ {
		if k < j && rt.resetOf(k, inst) {
			continue
		}
		for _, in := range l5x.Instrs(rt.rungs[k].terms) {
			if k == j && len(in.Args) > 0 && instKey(in.Args[0]) == instKey(inst) && !strings.EqualFold(in.Mnemonic, "RES") {
				break
			}
			ins = append(ins, in)
		}
	}
	return l5x.NamesTag(ins, operand, rt.aliasOf, stores) != nil
}

// edgeWrittenAhead reports that the rungs after edge helper rung i, up to
// the contact on its one-shot bit q, write x, the edge's contact: the
// controller has taken the edge before that write, where nautilus would
// take it at the contact, after (writtenAhead). The helper is then a rung
// of the program's own, both its bits kept.
func (rt *routine) edgeWrittenAhead(i int, q, x string) bool {
	var ins []*l5x.Instr
	for k := i + 1; k < len(rt.rungs) && k <= i+8; k++ {
		for _, in := range l5x.Instrs(rt.rungs[k].terms) {
			if len(in.Args) > 0 && strings.EqualFold(in.Args[0], q) {
				return l5x.NamesTag(ins, x, rt.aliasOf, rt.stores) != nil
			}
			ins = append(ins, in)
		}
	}
	return false
}

// stores are the operands in may store into (l5x.Written), for a call of
// an Add-On Instruction its instance and its Output and InOut operands
// (l5x.CallStores).
func (rt *routine) stores(in *l5x.Instr) []string {
	if a := rt.im.aois[strings.ToLower(in.Mnemonic)]; a != nil {
		var usages []string
		for _, p := range a.CallParams() {
			usages = append(usages, p.Usage)
		}
		return l5x.CallStores(in, usages)
	}
	return l5x.Written(in)
}

// resetOf reports whether rung k is a reset of inst (resetIn).
func (rt *routine) resetOf(k int, inst string) bool {
	res, _ := resetIn(rt.rungs[k].terms)
	return res != nil && len(res.Args) == 1 && instKey(res.Args[0]) == instKey(inst)
}

// resBase reports whether a rung of the routine resets base, or an
// element of it, with RES.
func (rt *routine) resBase(base string) bool {
	for _, pr := range rt.rungs {
		if res, _ := resetIn(pr.terms); res != nil && res.Mnemonic == "RES" && strings.EqualFold(baseOf(res.Args[0]), base) {
			return true
		}
	}
	return false
}

// resetIn is the reset rung t ends in, after its condition t[:n]: RES(x),
// or the writer's CLR(x.ACC)OTU(x.DN), which it gives as CLR(x).
func resetIn(t []l5x.Term) (res *l5x.Instr, n int) {
	if n = len(t) - 1; n < 1 {
		return nil, 0
	}
	if res = instrIs(t[n], "RES"); res != nil || n < 2 {
		return res, n
	}
	u, cl := instrIs(t[n], "OTU"), instrIs(t[n-1], "CLR")
	if u == nil || cl == nil || len(u.Args) != 1 || len(cl.Args) != 1 || !strings.HasSuffix(strings.ToUpper(cl.Args[0]), ".ACC") {
		return nil, 0
	}
	if x := cl.Args[0][:len(cl.Args[0])-4]; strings.EqualFold(u.Args[0], x+".DN") {
		return &l5x.Instr{Mnemonic: "CLR", Args: []string{x}}, n - 1
	}
	return nil, 0
}

// resetAfter is why the reset of counter c on rung i is not where the
// writer writes the reset of the CTU on rung j, or "": on the rung right
// after the CTU's, ahead of what continues it, and the CTU ends its rung
// (the writer splits off what follows it, after the reset).
func (rt *routine) resetAfter(j, i int, c string) string {
	if t := rt.rungs[j].terms; len(t) == 0 || instrIs(t[len(t)-1], "CTU") == nil {
		return fmt.Sprintf("the CTU of counter %s on rung %d is not the last instruction of its rung: nautilus would write the rest of that rung as a rung of its own, after the reset", c, rt.rungs[j].rg.Number)
	}
	if i != j+1 {
		return fmt.Sprintf("the reset of counter %s is not on the rung right after its CTU on rung %d, where nautilus would write it, ahead of the rungs that read the counter: they would see it at another point of the scan; move the reset there to import it", c, rt.rungs[j].rg.Number)
	}
	return ""
}

// resetReadsCount is why the reset of counter c on rung i, whose
// condition is cond, does not fold into the R pin of its CTU on rung j, or
// "": the condition reads what the CTU or the rungs between write (its own
// done bit), which the reset reads after the count, where R would read it
// at the call, before.
func (rt *routine) resetReadsCount(j, i int, c string, cond []l5x.Term) string {
	var ins []*l5x.Instr
	for k := j; k < i; k++ {
		for _, in := range l5x.Instrs(rt.rungs[k].terms) {
			if len(ins) > 0 || k > j || strings.EqualFold(in.Mnemonic, "CTU") && instKey(in.Args[0]) == instKey(c) {
				ins = append(ins, in)
			}
		}
	}
	for _, in := range l5x.Instrs(cond) {
		for _, a := range in.Args {
			if w := l5x.NamesTag(ins, a, rt.aliasOf, rt.stores); w != nil {
				return fmt.Sprintf("the reset of counter %s reads %s after %s writes it, where nautilus's R pin would read it at the CTU, before the count: the controller resets in the scan that writes it, nautilus a scan later; bind R := on the CTU by hand where a reset one scan later is right", c, a, w)
			}
		}
	}
	return ""
}

// headsTON reports whether rung h is the rung the writer writes the TON
// of t on: it runs the TON itself, and continues no rung, or the rung
// right after it continues h and runs the TON. The writer puts a TONR's
// reset rung right ahead of that rung.
func (rt *routine) headsTON(h int, t string) bool {
	if rt.runsAt(h, "TON", t) {
		return h < 2 || !rt.contOf(h, h-2)
	}
	return rt.runsAt(h+1, "TON", t) && rt.contOf(h+1, h)
}

// contOf reports whether rung j has the shape of the writer's continuation
// of rung h (XIC(inst.DN)… after the rung a TOF or CTU on inst ends), one
// that folds into h's call. The import folds one level: where h itself
// continues a rung ahead of it, h is folded into that rung's call and j
// stays a rung of its own, so h counts as a head of its own.
func (rt *routine) contOf(j, h int) bool {
	return rt.contShape(j, h) && !rt.chained(h)
}

// chained reports whether rung h continues a rung ahead of it: as the
// pre-pass found, for a rung it has passed; else by shape, as if a helper
// rung between were folded away (where the helper being asked about is
// that rung, folding it would make h a continuation).
func (rt *routine) chained(h int) bool {
	if h < rt.passed {
		return rt.rungs[h].cont != nil
	}
	return rt.contShape(h, h-1) || rt.contShape(h, h-2)
}

// contShape reports whether rung j reads the done bit of the TOF or CTU
// rung h ends with, as its first instruction.
func (rt *routine) contShape(j, h int) bool {
	if h < 0 || j >= len(rt.rungs) {
		return false
	}
	terms, prev := rt.rungs[j].terms, rt.rungs[h].terms
	if len(terms) < 2 || len(prev) == 0 {
		return false
	}
	x := instrIs(terms[0], "XIC")
	blk := instrIs(prev[len(prev)-1], "TOF", "CTU")
	return x != nil && blk != nil && len(x.Args) == 1 && len(blk.Args) > 0 && strings.EqualFold(x.Args[0], blk.Args[0]+".DN")
}

// blockRung is the index of the one rung that runs inst with a block
// instruction.
func (rt *routine) blockRung(inst string) int {
	for j, pr := range rt.rungs {
		found := false
		walkTerms(pr.terms, func(in *l5x.Instr) {
			found = found || blockInstr[strings.ToUpper(in.Mnemonic)] && len(in.Args) > 0 && instKey(in.Args[0]) == instKey(inst)
		})
		if found {
			return j
		}
	}
	return -1
}

// resetAway is why the RES of timer t on rung i, which is not right ahead
// of its TON, is not folded into a TONR: the writer puts the reset of a
// TONR on the rung right ahead of the timer's, so other rungs would see
// the timer at another point of the scan.
func (rt *routine) resetAway(i int, t string) string {
	for j, pr := range rt.rungs {
		if !rt.runsAt(j, "TON", t) {
			continue
		}
		if j < i {
			return fmt.Sprintf("the reset of timer %s comes after its TON on rung %d, and nautilus would write it ahead of that rung: other rungs would see the timer at another point of the scan", t, pr.rg.Number)
		}
		return fmt.Sprintf("the reset of timer %s is not on the rung right ahead of its TON on rung %d, and nautilus would write it there: other rungs would see the timer at another point of the scan", t, pr.rg.Number)
	}
	return fmt.Sprintf("the reset of timer %s, whose TON rung is not carried", t)
}

// reasserted reports whether inst is an element of an array of blocks the
// routine runs at a computed index (Ts[i]): the writer sets the preset of
// each call on such an array with a MOVE right ahead of it, the element's
// preset being shared by every call that may land on it.
func (rt *routine) reasserted(inst string) bool {
	base := baseOf(inst)
	if inst == base {
		return false
	}
	computed := false
	for _, pr := range rt.rungs {
		walkTerms(pr.terms, func(in *l5x.Instr) {
			if blockInstr[strings.ToUpper(in.Mnemonic)] && len(in.Args) > 0 && strings.EqualFold(baseOf(in.Args[0]), base) {
				f := rt.sc.lookup(base)
				computed = computed || f != nil && !presetInst(strings.ReplaceAll(in.Args[0], " ", ""), f)
			}
		})
	}
	return computed
}

// runsAt reports whether rung j runs inst with block instruction m.
func (rt *routine) runsAt(j int, m, inst string) bool {
	if j >= len(rt.rungs) || rt.rungs[j].refused != nil {
		return false
	}
	found := false
	walkTerms(rt.rungs[j].terms, func(in *l5x.Instr) {
		found = found || strings.EqualFold(in.Mnemonic, m) && len(in.Args) > 0 && instKey(in.Args[0]) == instKey(inst)
	})
	return found
}

// countRungAt is the index of the rung within the three before i that
// counts c with CTU (countRungBefore found it).
func (rt *routine) countRungAt(i int, c string) int {
	for j := i - 1; j >= 0 && j >= i-3; j-- {
		if rt.runsAt(j, "CTU", c) {
			return j
		}
	}
	return -1
}

// countRungBefore reports whether the CTU that counts c sits within the
// three rungs before i, with every rung between touching c (the writer's
// continuation and captures).
func (rt *routine) countRungBefore(i int, c string) bool {
	for j := i - 1; j >= 0 && j >= i-3; j-- {
		counts, touches := false, false
		walkTerms(rt.rungs[j].terms, func(in *l5x.Instr) {
			if strings.EqualFold(in.Mnemonic, "CTU") && len(in.Args) > 0 && strings.EqualFold(in.Args[0], c) {
				counts = true
			}
			for _, a := range in.Args {
				if strings.EqualFold(baseOf(a), c) {
					touches = true
				}
			}
		})
		if counts {
			return true
		}
		if !touches {
			return false
		}
	}
	return false
}

// boolCond renders a condition series as the pin expression a nautilus
// block takes: a tag, NOT(tag), AND(...) / OR(...) of those.
func (rt *routine) boolCond(terms []l5x.Term) (string, bool) {
	var parts []string
	for _, t := range terms {
		if t.Instr == nil {
			var legs []string
			for _, leg := range t.Legs {
				s, ok := rt.boolCond(leg)
				if !ok {
					return "", false
				}
				legs = append(legs, s)
			}
			if len(legs) == 1 {
				parts = append(parts, legs[0])
			} else {
				parts = append(parts, "OR("+strings.Join(legs, ", ")+")")
			}
			continue
		}
		in := t.Instr
		if len(in.Args) != 1 {
			return "", false
		}
		ref, err := rt.ref(in.Args[0], "")
		if err != nil {
			return "", false
		}
		switch strings.ToUpper(in.Mnemonic) {
		case "XIC":
			parts = append(parts, ref)
		case "XIO":
			parts = append(parts, "NOT("+ref+")")
		default:
			return "", false
		}
	}
	switch len(parts) {
	case 0:
		return "", false
	case 1:
		return parts[0], true
	}
	return "AND(" + strings.Join(parts, ", ") + ")", true
}

// ── lowering one rung ───────────────────────────────────────────────────────

// lower emits the nautilus rung(s) for pr, or skips it with a reason.
func (rt *routine) lower(i int, pr *parsed) {
	if pr.refused != nil {
		rt.keepCallOrSkip(i, pr, pr.refused.reason, pr.refused.text)
		return
	}
	rt.at = i
	rt.placed = nil
	rt.limits = rt.enableLimits[i]
	rt.oneShots, rt.onsEdges = nil, nil
	rt.edgeParts, rt.enParts = maps.Clone(rt.enableEdgeParts[i]), map[string]string{}
	if rt.edgeParts == nil {
		rt.edgeParts = map[string]string{}
	}
	rt.pulses = map[string]bool{}
	rt.onRung, rt.allRung = pr.terms, slices.Concat(rt.enableTerms[i], pr.terms)
	rt.elems, rt.instrIdx = map[string]elemSrc{}, map[*l5x.Instr]int{}
	// The en_ helper rung's conditions ran ahead of this rung.
	en := termInstrs(rt.enableTerms[i])
	for _, in := range en {
		rt.instrIdx[in] = -1
	}
	rt.noteElems(rt.enable[i], en)
	rt.indexInstrs(pr.terms)
	undo := rt.mark()
	bodies, err := rt.split(pr.terms, rt.enable[i])
	if err == nil {
		err = rt.splitSafe(bodies)
	}
	if err == nil && rt.pulsed() {
		err = rt.pulseBack(bodies, pr.rg.Text)
	}
	if err != nil {
		// What its lowering left behind goes first (#1883): kept as Logix
		// text, the rung carries no lowering of its own, and the roles
		// of the tags it names stay the ones the carried logic gives them
		// (the Logix writer reads no role; nautilus never runs the rung).
		undo()
		rt.keepCallOrSkip(i, pr, err.reason, err.text)
		return
	}
	if len(bodies) == 0 {
		rt.skip(pr, "empty", pr.rg.Text)
		return
	}
	// The block rung took the presets and resets folded into it.
	took := rt.folded[i]
	delete(rt.folded, i)
	foldedHere := map[int][]*parsed{i: took} // and the continuations', for setAhead
	header, lines := rungComment(pr.rg.Comment)
	// A continuation rung (XIC(inst.DN) after the block's rung) folds in:
	// its rest, on the block's rung, with power from Q.
	last, ran := i, pr.terms // the last rung folded in, and what they all run
	made := lowered{{[]rungAt{{rt.src, i}}, ladderOf(pr, bodies)}}
	apart := map[int]bool{} // continuations that did not fold in
	defer func() { rt.misplacedBy(i, took, apart) }()
	for j, next := range rt.rungs {
		if next.cont != pr || next.drop {
			continue
		}
		if len(bodies) != 1 {
			break
		}
		// XIC(c.DN)OTE(x) with the counter's RES between: the writer's
		// capture of `Q => x`, which it orders after the reset. Bind it
		// so the trip back lands in the same order.
		if len(next.terms) == 2 {
			if ote := instrIs(next.terms[1], "OTE"); ote != nil && len(ote.Args) == 1 {
				inst := strings.ToLower(next.terms[0].Instr.Args[0])
				inst = inst[:len(inst)-3]
				if k, folded := rt.resetRung[siteKey(i, inst)]; folded && k < j && k > i {
					if target, err := rt.ref(ote.Args[0], ""); err == nil {
						blk := bodies[0][len(bodies[0])-1]
						bodies[0][len(bodies[0])-1] = strings.TrimSuffix(blk, ")") + ", Q => " + target + ")"
						next.drop = true
						rt.p.imported++
						made = append(made, fold{[]rungAt{{rt.src, j}}, ladderOf(pr, bodies)})
						break
					}
				}
			}
		}
		// A continuation's comment has no place on the head rung: it
		// stays a rung of its own, with its comment.
		if strings.TrimSpace(next.rg.Comment) != "" {
			break
		}
		rt.indexInstrs(next.terms)
		undo := rt.mark()
		rt.at = j
		rt.onRung, rt.allRung = next.terms[1:], slices.Concat(rt.enableTerms[i], ran, next.terms)
		more, err := rt.split(next.terms[1:], bodies[0])
		if err == errSplit {
			// The block's rung keeps a coil in place, and the rest would
			// run it again: the continuation stays a rung of its own.
			undo()
			break
		}
		if err == nil {
			err = rt.splitSafe(more)
		}
		if err == nil && rt.pulsed() {
			err = rt.pulseBack(more, next.rg.Text)
		}
		if err != nil {
			undo()
			rt.giveBack(j, "the block rung it was folded into, rung "+fmt.Sprint(next.rg.Number)+", is not carried")
			rt.skipWhy(next, err.reason, err.text, next.rg.Text)
			next.drop = true
			apart[j] = true
			break
		}
		foldedHere[j] = rt.folded[j]
		delete(rt.folded, j)
		bodies = more
		made = append(made, fold{[]rungAt{{rt.src, j}}, ladderOf(pr, bodies)})
		if h, l := rungComment(next.rg.Comment); h != "" || len(l) > 0 {
			lines = append(lines, l...)
			if h != "" {
				lines = append(lines, h)
			}
		}
		next.drop = true
		rt.p.imported++
		last, ran = j, slices.Concat(ran, next.terms)
	}
	if len(bodies) == 1 {
		if n := rt.foldOutputCopies(last, ran, bodies[0], setAhead(foldedHere)); n > 0 {
			copies := fold{ladder: ladderOf(pr, bodies)}
			for j := last + 1; j <= last+n; j++ {
				copies.rungs = append(copies.rungs, rungAt{rt.src, j})
			}
			made = append(made, copies)
		}
	}
	rt.p.lowered = append(rt.p.lowered, made)
	for k, out := range ladderOf(pr, bodies) {
		body := bodies[k]
		if k == 0 {
			out.Comment, out.Lines = header, lines
		}
		marks, pulses := rt.markers(body)
		out.Comment = strings.TrimSpace(out.Comment + " " + marks)
		if m := rt.edgeMarker(body, out.Name); m != "" {
			out.Comment = strings.TrimSpace(out.Comment + " " + m)
		}
		if m := rt.enMarker(body, out.Name); m != "" {
			out.Comment = strings.TrimSpace(out.Comment + " " + m)
		}
		for _, d := range pulses {
			rt.p.declare(d)
			if rt.sc.routine != nil {
				if rt.im.pulses == nil {
					rt.im.pulses = map[scopedTag]bool{}
				}
				rt.im.pulses[scopedTag{rt.sc.routine.Owner, strings.ToLower(d.Name)}] = true
			}
		}
		rt.p.rungs = append(rt.p.rungs, out)
	}
	rt.p.imported++
}

// misplacedBy records, for the next lowering to refuse, the helper rungs
// whose place assumed that a rung continuing block rung i folds into it,
// when it did not and stays a rung of its own (apart: it failed): one
// folded into that continuation from ahead of rung i, which the writer
// would put ahead of the continuation, after rung i; and a counter's RES
// that rung i took from after the continuation, which the writer would put
// right after rung i, ahead of it.
func (rt *routine) misplacedBy(i int, took []*parsed, apart map[int]bool) {
	pr := rt.rungs[i]
	at := map[*parsed]int{}
	for k, r := range rt.rungs {
		at[r] = k
	}
	for j, next := range rt.rungs {
		if next.cont != pr || next.drop && !apart[j] {
			continue
		}
		for _, h := range rt.folded[j] {
			if at[h] < i {
				rt.misplace(h, at[h], fmt.Sprintf("its block rung, rung %d, continues rung %d but stays a rung of its own, so nautilus would write it after rung %d, not ahead of it", next.rg.Number, pr.rg.Number, pr.rg.Number))
			}
		}
		for _, h := range took {
			if at[h] > j {
				rt.misplace(h, at[h], fmt.Sprintf("rung %d, which continues the CTU on rung %d, stays a rung of its own, so nautilus would write the reset ahead of it, right after rung %d", next.rg.Number, pr.rg.Number, pr.rg.Number))
			}
		}
	}
}

func (rt *routine) misplace(h *parsed, k int, why string) {
	if rt.im.misplaced == nil {
		rt.im.misplaced = map[rungAt]*refusal{}
	}
	reason := "preset-move"
	if len(h.terms) > 0 && instrIs(h.terms[len(h.terms)-1], "RES") != nil {
		reason = "RES"
	}
	rt.im.misplaced[rungAt{rt.src, k}] = refuse(reason, "%s", why)
}

// ladderOf is the rungs the bodies pr became are, named for it.
func ladderOf(pr *parsed, bodies [][]string) []outRung {
	var out []outRung
	for k, body := range bodies {
		name := fmt.Sprintf("r%d", pr.rg.Number)
		if k > 0 {
			name += string(rune('a' + k))
		}
		out = append(out, outRung{Name: name, Body: strings.Join(body, " ")})
	}
	return out
}

// markers is the @logix markers of the rung body, and the declarations of
// the instances its one-shots became (carryPulse).
func (rt *routine) markers(body []string) (marks string, pulses []decl) {
	var shots []pragma.OneShot
	for _, sh := range rt.oneShots {
		if sh.Instr == "ONS" && onsIn(body, sh.Edge) || sh.Instr != "ONS" && slices.Contains(body, "( "+sh.Storage+" )") {
			shots = append(shots, sh)
			if rt.pulses[sh.Edge] {
				pulses = append(pulses, decl{Name: sh.Edge, Type: pulseType, Section: "VAR", Comment: l5x.NoteOneShot + sh.Storage + ": nautilus keeps its edge here, and the controller has no tag for it"})
			}
		}
	}
	return strings.TrimSpace(pragma.LimitMarker(rt.limits) + " " + pragma.OneShotMarker(shots)), pulses
}

// foldOutputCopies binds `Out => tag` on the calls in body for the rungs
// right after rung i that the writer wrote for such a binding
// (l5x.OutputCopy), in the writer's order, so the trip back gives the same
// rungs. terms is what the body was lowered from. Only the form that holds
// its target is the writer's for certain: a plain copy is folded where a
// holding one comes after it, and is a rung of its own anywhere else, as it
// was. A copy whose target is named on the rung after the call stays too:
// the controller copies after the rung, and nautilus at the call. So does one
// after a TND, which skips it. It returns how many rungs it folded.
func (rt *routine) foldOutputCopies(i int, terms []l5x.Term, body []string, ahead map[string][]*l5x.Instr) int {
	if slices.ContainsFunc(termInstrs(terms), func(in *l5x.Instr) bool { return strings.EqualFold(in.Mnemonic, "TND") }) {
		return 0
	}
	binds, sure, at := []func(){}, 0, 0
	for _, next := range rt.rungs[i+1:] {
		if next.drop || next.refused != nil || strings.TrimSpace(next.rg.Comment) != "" {
			break
		}
		k, held, bind := rt.outputCopy(at, terms, body, next.terms, ahead)
		if bind == nil {
			break
		}
		at = k
		binds = append(binds, func() { bind(); next.drop = true; rt.p.imported++ })
		if held {
			sure = len(binds)
		}
	}
	for _, bind := range binds[:sure] {
		bind()
	}
	return sure
}

// setAhead are the instructions of the rungs the pre-pass folded into the
// blocks of a rung and its continuations (folded, by the block rung), by
// the block's instance (instKey): the preset MOVEs and timer resets the
// writer sets ahead of the block's rung, and a counter's reset, which comes
// after it and reads what the copies wrote anyway (in doubt, it counts).
func setAhead(folded map[int][]*parsed) map[string][]*l5x.Instr {
	out := map[string][]*l5x.Instr{}
	for _, hs := range folded {
		for _, h := range hs {
			if len(h.terms) == 0 || h.terms[len(h.terms)-1].Instr == nil {
				continue
			}
			last := h.terms[len(h.terms)-1].Instr
			inst := ""
			switch {
			case strings.EqualFold(last.Mnemonic, "RES") && len(last.Args) == 1:
				inst = last.Args[0]
			case len(last.Args) == 2 && strings.HasSuffix(strings.ToUpper(last.Args[1]), ".PRE"):
				inst = last.Args[1][:len(last.Args[1])-4]
			default:
				continue
			}
			out[instKey(inst)] = append(out[instKey(inst)], l5x.Instrs(h.terms)...)
		}
	}
	return out
}

// outputCopy finds the call in terms[from:] that rung copy copies an output
// of, whether that copy holds its target, and what binds it (nil for none).
// ahead (setAhead) holds what the writer sets ahead of the rung for a block:
// a copy one of them reads for a block after the call stays a rung, since
// the controller reads the target there before the call.
func (rt *routine) outputCopy(from int, terms []l5x.Term, body []string, copy []l5x.Term, ahead map[string][]*l5x.Instr) (at int, held bool, bind func()) {
	for k := from; k < len(terms); k++ {
		in := terms[k].Instr
		if in == nil || len(in.Args) == 0 {
			continue
		}
		a, f := rt.im.aois[strings.ToLower(in.Mnemonic)], rt.sc.lookup(in.Args[0])
		if a == nil || f == nil {
			continue
		}
		held := aoiEnableOut(a) && rt.im.stopsPower(terms[:k])
		out, target, ok := l5x.ReadOutputCopy(a, in.Args[0], copy, held)
		if !ok || rt.copiedLate(terms[k+1:], in, out, target) || rt.readAhead(terms[k+1:], ahead, target) {
			continue
		}
		ref, err := rt.ref(target, "")
		for e := len(body) - 1; err == nil && e >= 0; e-- {
			if head, isCall := strings.CutSuffix(body[e], ")"); isCall && strings.HasPrefix(head, f.name+":") {
				return k, held, func() {
					head = strings.TrimSuffix(body[e], ")")
					if !strings.HasSuffix(head, "(") {
						head += ", "
					}
					body[e] = head + l5x.Ident(out) + " => " + ref + ")"
					rt.markWritten(target)
				}
			}
		}
	}
	return 0, false, nil
}

// readAhead reports that a rung the writer sets ahead of an element in
// after names target: a preset or reset of a block (ahead, by the block's
// instance), or the one-shot of an edge the pre-pass folded (rt.edges),
// which reads its contact there.
func (rt *routine) readAhead(after []l5x.Term, ahead map[string][]*l5x.Instr, target string) bool {
	for _, in := range l5x.Instrs(after) {
		if len(in.Args) == 0 {
			continue
		}
		if blockInstr[strings.ToUpper(in.Mnemonic)] && l5x.NamesTag(ahead[instKey(in.Args[0])], target, rt.aliasOf, nil) != nil {
			return true
		}
		if e := rt.edges[strings.ToLower(in.Args[0])]; e != "" && l5x.NamesTag([]*l5x.Instr{{Mnemonic: "XIC", Args: []string{e[1:]}}}, target, rt.aliasOf, nil) != nil {
			return true
		}
	}
	return false
}

// copiedLate reports that a copy made after the rung is not one made at the
// call: what follows the call on the rung names the target by any road
// (l5x.NamesTag), stores into the output it copies, or calls the same
// instance again.
func (rt *routine) copiedLate(after []l5x.Term, call *l5x.Instr, out, target string) bool {
	ins := l5x.Instrs(after)
	return l5x.NamesTag(ins, target, rt.aliasOf, nil) != nil || l5x.NamesTag(ins, call.Args[0]+"."+out, rt.aliasOf, rt.stores) != nil ||
		slices.ContainsFunc(ins, func(in *l5x.Instr) bool {
			return strings.EqualFold(in.Mnemonic, call.Mnemonic) && len(in.Args) > 0 && strings.EqualFold(in.Args[0], call.Args[0])
		})
}

// keepCallOrSkip is keepOrSkip for rung i, which may be an Add-On
// Instruction call the pre-pass folded its en_ helper rung into. Kept as
// Logix text, the call takes its helper with it, also as Logix text, ahead
// of it where it stood: the helper drives the call's enable. When either
// cannot be kept so, both are comments (skipHelper), as before.
func (rt *routine) keepCallOrSkip(i int, pr *parsed, reason, why string) {
	rt.giveBack(i, "the block rung it was folded into, rung "+fmt.Sprint(pr.rg.Number)+", is kept as Logix text or skipped")
	if _, ok := rt.enable[i]; !ok || i == 0 {
		rt.keepOrSkip(pr, reason, why)
		return
	}
	h := rt.rungs[i-1]
	hwhy := fmt.Sprintf("the Add-On Instruction call it enables, rung %d, is kept as Logix text", pr.rg.Number)
	// Both are asked first, declaring nothing: a helper that could be kept
	// declares no tag (its en_ BOOL) for a call that cannot.
	_, _, hNot := rt.verbatimOperands(h)
	_, _, vNot := rt.verbatimOperands(pr)
	var hv, v ld.Verbatim
	if hNot == "" && vNot == "" {
		hv, hNot = rt.verbatim(h, "enable-helper", hwhy)
		v, vNot = rt.verbatim(pr, reason, why)
	}
	if hNot != "" || vNot != "" {
		rt.skipHelper(i, pr)
		if vNot == "" {
			vNot = "its enable helper, rung " + fmt.Sprint(h.rg.Number) + ", cannot be: " + hNot
		}
		rt.skipNotKept(pr, reason, why, vNot)
		return
	}
	// The helper was counted carried when the pre-pass folded it.
	rt.keepVerbatim(h, hv, "enable-helper", hwhy, false)
	rt.keepVerbatim(pr, v, reason, why, true)
}

// skipHelper: the en_ helper rung folded into the call rung i is not
// carried when that call rung is not; it is kept as a comment ahead of it.
func (rt *routine) skipHelper(i int, pr *parsed) {
	if _, ok := rt.enable[i]; !ok || i == 0 {
		return
	}
	h := rt.rungs[i-1]
	rt.p.imported--
	rt.skipWhy(h, "enable-helper", fmt.Sprintf("the Add-On Instruction call it enables, rung %d, is not carried", pr.rg.Number), h.rg.Text)
}

var coilMode = map[string]string{"OTE": "", "OTL": "S", "OTU": "R", "TND": "RETURN"}

// errSplit: lowering a rung with its coils in place met something that
// still needs the rung split (a block whose rung-in passes on, a timer
// hoisted out of a branch, a coil the Logix writer does not write where
// it sits): the rung is lowered again the way it was before coils passed
// their power on, one rung per output leg.
var errSplit = &refusal{reason: "split", text: "a coil in place needs the rung split"}

// split lowers a rung's top-level series into nautilus rungs. A coil
// mid-rung, or in a branch leg, writes the power that reached it and
// passes that power on, in Logix and in nautilus alike (lang/ld), so it
// stays where it is: XIC(A)OTE(X)XIC(B)OTE(Y) is the one rung
// A ( X ) B ( Y ). When the rung still splits around something else (see
// errSplit), every output leg is a rung of its own, as before.
//
// A rung with an OSR or OSF lowers as it did before, the one-shot's
// output leg ( P q ) ( st ) a rung of its own; where the rung was kept as
// its Logix text, it still is. (Keeping it in place mid-rung is not done
// yet: the writer folds the pair back only as a rung's trailing coils.)
func (rt *routine) split(terms []l5x.Term, prefix []string) ([][]string, *refusal) {
	if !holdsEdgeCoil(terms) {
		restore := rt.attempt()
		out, err := rt.splitIn(terms, prefix, true)
		if err == nil && !rt.inPlaceOK(out) {
			err = errSplit
		}
		if err != errSplit {
			return out, err
		}
		restore()
	}
	out, err := rt.splitIn(terms, prefix, false)
	if err == nil && !rt.inPlaceOK(out) {
		// A coil the prefix keeps in place (a continuation folding onto
		// its block's rung) the writer would not write there: the caller
		// keeps the rungs apart.
		return nil, errSplit
	}
	return out, err
}

// writerEdge reports whether an OSR/OSF is the writer's own edge coil: a
// storage bit named as the writer names it for the output bit, that
// nothing else names, not even a contact. It comes back as the edge coil,
// and the writer names the bit again.
func (rt *routine) writerEdge(in *l5x.Instr) bool {
	return len(in.Args) == 2 && pragma.EdgeStorage(in.Mnemonic, in.Args[0], in.Args[1]) &&
		rt.refs[strings.ToLower(in.Args[0])] == 1 && rt.namedElsewhere(in, 0, nil, nil) == ""
}

// edgeOutputLegs reads the output branch the Logix writer gives a rung
// whose trailing coils include an edge coil, [OSR(st,x) ,OTE(y) ]: every
// leg one OTE/OTL/OTU or the writer's own OSR/OSF, at least one of the
// latter, no tag written twice. It comes back as the rung's trailing
// coils, ( P x ) ( y ), in leg order. ok is false, and nothing is noted,
// for any other branch: a one-shot whose storage bit a person named (or
// anything else names) is carried as its own rung, as before.
func (rt *routine) edgeOutputLegs(legs [][]l5x.Term, ahead bool) (coils []string, ok bool) {
	if !ahead {
		// nothing ahead of the branch: the one-shot has no condition (the
		// writer refuses it, and a lone one keeps its Logix text)
		return nil, false
	}
	var ins []*l5x.Instr
	edge := false
	var seen []string
	for _, leg := range legs {
		if len(leg) != 1 || leg[0].Instr == nil {
			return nil, false
		}
		in := leg[0].Instr
		var ref string
		switch strings.ToUpper(in.Mnemonic) {
		case "OTE", "OTL", "OTU":
			if len(in.Args) != 1 {
				return nil, false
			}
			ref = in.Args[0]
		case "OSR", "OSF":
			if !rt.writerEdge(in) {
				return nil, false
			}
			ref = in.Args[1]
			edge = true
		default:
			return nil, false
		}
		// a tag written twice, under another spelling or an alias, stays
		// split as on main
		for _, o := range seen {
			if pragma.SameElement(o, ref) || slices.Contains(rt.aliasNames(baseOf(o)), strings.ToLower(baseOf(ref))) {
				return nil, false
			}
		}
		seen = append(seen, ref)
		ins = append(ins, in)
	}
	if !edge {
		return nil, false
	}
	for _, in := range ins {
		if m := strings.ToUpper(in.Mnemonic); m == "OSR" || m == "OSF" {
			q, err := rt.ref(in.Args[1], "")
			if err != nil {
				return nil, false
			}
			rt.markWritten(in.Args[1])
			rt.edges["st:"+strings.ToLower(in.Args[0])] = ""
			mode := "P"
			if m == "OSF" {
				mode = "N"
			}
			rt.noteEdgePart("( "+mode+" "+q+" )", in.Mnemonic, in.Args[0], in.Args[1])
			coils = append(coils, "( "+mode+" "+q+" )")
			continue
		}
		c, err := rt.coil(in)
		if err != nil {
			return nil, false
		}
		coils = append(coils, c)
	}
	return coils, true
}

// holdsEdgeCoil reports whether an OSR or OSF sits anywhere in terms.
func holdsEdgeCoil(terms []l5x.Term) bool {
	found := false
	walkTerms(terms, func(in *l5x.Instr) {
		if m := strings.ToUpper(in.Mnemonic); m == "OSR" || m == "OSF" {
			found = true
		}
	})
	return found
}

// attempt notes what lowering changes beyond the rungs it returns and
// returns what undoes it, for a lowering tried and then done again.
func (rt *routine) attempt() (restore func()) {
	undo := rt.mark()
	limits, shots, onsEdges := len(rt.limits), len(rt.oneShots), len(rt.onsEdges)
	elems := make(map[string]elemSrc, len(rt.elems))
	for t, src := range rt.elems {
		elems[t] = maps.Clone(src)
	}
	placed := maps.Clone(rt.placed)
	return func() {
		undo()
		rt.limits = rt.limits[:limits]
		rt.oneShots = rt.oneShots[:shots]
		rt.onsEdges = rt.onsEdges[:onsEdges]
		rt.elems = elems
		rt.placed = placed
	}
}

// holdsCoil reports whether any of parts holds a coil: run again on a
// rung of its own, the coil would write a second time.
func (rt *routine) holdsCoil(parts []string) bool {
	for _, p := range parts {
		if strings.HasPrefix(p, "( ") || rt.placed[p] {
			return true
		}
	}
	return false
}

var placedCoilRe = regexp.MustCompile(`\( (?:[SRPN] )?([A-Za-z_][A-Za-z0-9_]*)`)

// inPlaceOK checks the rungs a lowering with coils in place made against
// what the Logix writer writes back (logix/writer midCoil, checkHelpers):
//   - an edge coil among the rung's trailing coils must be the only one
//     (logix/coil-edge);
//   - a tag a coil mid-rung writes must not be named by an edge contact or
//     a block's binding: the writer gives those helper rungs, run before
//     or after the rung, not where the element sits;
//   - nor, after an Add-On Instruction call, by anything ahead of the
//     call: the writer moves that onto the en_ helper rung that sets the
//     call's EnableIn.
func (rt *routine) inPlaceOK(bodies [][]string) bool {
	for _, b := range bodies {
		if !slices.ContainsFunc(b, func(e string) bool { return rt.placed[e] }) {
			continue
		}
		call := rt.aoiCallAt(b)
		k := len(b)
		edge := false
		for k > 0 && strings.HasPrefix(b[k-1], "( ") {
			k--
			edge = edge || strings.HasPrefix(b[k], "( P ") || strings.HasPrefix(b[k], "( N ")
		}
		if edge && len(b)-k > 1 {
			return false
		}
		for x, e := range b[:k] {
			if !rt.placed[e] && !strings.HasPrefix(e, "( ") {
				continue
			}
			for _, m := range placedCoilRe.FindAllStringSubmatch(e, -1) {
				if helperNames(b, m[1]) || (call >= 0 && x > call && names(b[:call], m[1])) {
					return false
				}
			}
		}
	}
	return true
}

// aoiENO reports a call of an Add-On Instruction whose power leaves on its
// ENO (aoiEnableOut).
func (im *importer) aoiENO(name string) bool {
	a := im.aois[strings.ToLower(name)]
	return a != nil && aoiEnableOut(a)
}

// blockCallRe finds a block call's instance, inst:TYPE(.
var blockCallRe = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_.\[\]]*:[A-Za-z_][A-Za-z0-9_]*\(`)

// aoiCallRe finds a block call at the head of an element: inst:TYPE(.
var aoiCallRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.\[\]]*:([A-Za-z_][A-Za-z0-9_]*)\(`)

// aoiCallAt is the index of the first Add-On Instruction call in body, or
// -1.
func (rt *routine) aoiCallAt(body []string) int {
	for i, e := range body {
		if m := aoiCallRe.FindStringSubmatch(e); m != nil && rt.im.aois[strings.ToLower(m[1])] != nil {
			return i
		}
	}
	return -1
}

// tagWordRe finds tag as an operand (with an edge contact's sign), not
// as a member or part of a longer name.
func tagWordRe(tag string) *regexp.Regexp {
	return regexp.MustCompile(`(^|[^A-Za-z0-9_.])([+-]?)` + regexp.QuoteMeta(tag) + `\b`)
}

// names reports whether an element of body names tag.
func names(body []string, tag string) bool {
	word := tagWordRe(tag)
	return slices.ContainsFunc(body, word.MatchString)
}

// helperNames reports whether an element of body names tag in an edge
// contact (+tag, -tag) or inside a block call.
func helperNames(body []string, tag string) bool {
	word := tagWordRe(tag)
	for _, e := range body {
		for _, m := range word.FindAllStringSubmatchIndex(e, -1) {
			if m[5] > m[4] { // a sign: an edge contact
				return true
			}
			if insideBlockCall(e, m[4]) {
				return true
			}
		}
	}
	return false
}

// insideBlockCall reports whether position at of e is inside the
// parentheses of a block call.
func insideBlockCall(e string, at int) bool {
	for _, loc := range blockCallRe.FindAllStringIndex(e, -1) {
		if loc[1] > at {
			break
		}
		depth := 1
		for j := loc[1]; j < len(e) && depth > 0; j++ {
			switch e[j] {
			case '(':
				depth++
			case ')':
				depth--
			}
			if j >= at && depth > 0 {
				return true
			}
		}
	}
	return false
}

// splitIn is split's walk of the rung's top-level series, emitting a
// nautilus rung per output leg that cannot stay in place (with inPlace
// false, every one: a coil mid-rung, a block whose rung-in passes
// through, a branch of output legs). The condition so far is the prefix
// every leg shares — which is what Logix's 2-D wiring means and the text
// form cannot say in one rung.
func (rt *routine) splitIn(terms []l5x.Term, prefix []string, inPlace bool) ([][]string, *refusal) {
	var out [][]string
	// after: block rungs that run after the rung's own output (#778).
	var after [][]string
	parts := append([]string(nil), prefix...)
	// dirty: conditions added since the last output leg was emitted. A
	// rung that ends dirty has conditions driving nothing.
	dirty := false
	// cur: the Logix instructions the element being placed comes from
	// (splitguard.go).
	var cur []*l5x.Instr
	// pending: a coil kept in place since the last output leg was
	// emitted; lastOut is where parts ended after it.
	pending, lastOut := false, 0
	// calledBare: an Add-On Instruction call with no XIC of its output
	// after it. Logix passes the call's EnableOut on, where nautilus
	// continues from the block's output, so no coil is kept after it.
	calledBare := false
	emit := func(elems []string) {
		rt.noteElems(elems[len(parts):], cur)
		out = append(out, append([]string(nil), elems...))
		dirty, pending = false, false
	}
	add := func(elems ...string) {
		rt.noteElems(elems, cur)
		parts = append(parts, elems...)
		dirty = true
	}
	// place keeps a coil, or a branch with a coil in a leg, where it is:
	// it passes its power on.
	place := func(elems ...string) {
		rt.noteElems(elems, cur)
		if rt.placed == nil {
			rt.placed = map[string]bool{}
		}
		for _, e := range elems {
			rt.placed[e] = true
		}
		parts = append(parts, elems...)
		dirty, pending, lastOut = false, true, len(parts)
	}
	// fork is every place that gives an output leg a rung of its own and
	// goes on with parts: a coil in parts would run again there.
	fork := func() *refusal {
		if rt.holdsCoil(parts) {
			return errSplit
		}
		return nil
	}
	for i := 0; i < len(terms); i++ {
		t := terms[i]
		last := i == len(terms)-1
		cur = termInstrs(terms[i : i+1])
		if t.Instr == nil {
			if last {
				if s, ok := rt.edgeOutputLegs(t.Legs, len(parts) > 0); ok {
					emit(append(append([]string(nil), parts...), s...))
					return out, nil
				}
			}
			kind := rt.branchKind(t)
			if inPlace && !calledBare && !(kind == "coils" && last) && legsHoldCoil(t.Legs) && !(last && rt.endsInCondition(t.Legs)) {
				// The branch stays whole, its coils in their legs: each
				// passes its power on, so the branch passes on what its
				// legs do. A branch of coil-only legs at the rung's end
				// stays the rung's trailing coils, as below.
				restore := rt.attempt()
				s, err := rt.seriesCoils(t.Legs, len(parts) == 0)
				if err != nil {
					restore() // the split below lowers the branch again
				} else {
					if last {
						place(s...)
						emit(parts)
						return out, nil
					}
					place(s...)
					continue
				}
			}
			switch kind {
			case "coils":
				var coils []string
				for _, leg := range t.Legs {
					c, err := rt.coil(leg[0].Instr)
					if err != nil {
						return nil, err
					}
					coils = append(coils, c)
				}
				if !last {
					if err := fork(); err != nil {
						return nil, err
					}
				}
				emit(append(append([]string(nil), parts...), coils...))
				if last {
					return out, nil
				}
				continue
			case "outputs", "mixed":
				if err := fork(); err != nil {
					return nil, err
				}
				// A leg that ends in coils is a rung of its own: prefix +
				// the leg. Its coils pass power on in Logix, so the branch
				// still carries the leg's conditions for what follows.
				// Each such rung re-reads the prefix, which Logix read
				// once: a leg that writes what the prefix reads, with a
				// rung after it, is refused (#778).
				writers := t.Legs
				if last {
					writers = t.Legs[:len(t.Legs)-1]
				}
				if w := conditionWrites(terms[:i], writers); w != "" {
					return nil, refuse("branch-order", "a leg writes %s, which the rung's condition ahead of the branch reads; Logix read it once, before the legs ran, and the rungs the branch becomes would each read it again; split the rung", w)
				}
				var condLegs [][]l5x.Term
				for _, leg := range t.Legs {
					if k := firstCoil(leg); k >= 0 {
						legOut, err := rt.split(leg, parts)
						if err != nil {
							return nil, err
						}
						out = append(out, legOut...)
						condLegs = append(condLegs, leg[:k])
					} else if last && !rt.legPassive(leg) {
						// The branch ends the rung, so nothing reads its
						// condition after it; a leg that does something
						// (a timer, a message, a data box, an SSV) is a rung of
						// its own, in its place; one nautilus has no form for
						// refuses the rung there. It used to be dropped.
						legOut, err := rt.split(leg, parts)
						if err != nil {
							return nil, err
						}
						out = append(out, legOut...)
					} else {
						condLegs = append(condLegs, leg)
					}
				}
				if last {
					return out, nil
				}
				legs, hoisted, err := rt.hoistBlocks(condLegs, parts)
				if err != nil {
					return nil, err
				}
				out = append(out, hoisted...)
				if allEmpty(legs) {
					continue
				}
				s, err := rt.series(legs, true, len(parts) == 0)
				if err != nil {
					return nil, err
				}
				cur = legInstrs(legs) // the condition legs alone: the output legs are rungs now
				add(s...)
				continue
			}
			// A timer or counter inside a leg passes its rung-in on in
			// Logix, so it is its own output leg: prefix + the leg's
			// conditions before it + the block, on a rung of its own;
			// the leg keeps its conditions and loses the block.
			legs, hoisted, err := rt.hoistBlocks(t.Legs, parts)
			if err != nil {
				return nil, err
			}
			if len(hoisted) > 0 {
				if err := fork(); err != nil {
					return nil, err
				}
			}
			// Logix runs the legs top to bottom. The block rungs go ahead
			// of the rung that keeps the legs' data boxes, which is right
			// when the boxes come after the blocks. When every box comes
			// first and the branch ends the rung, the blocks go after it,
			// so a box reading a block's state reads it before the block
			// runs, as on the controller (#778). Boxes on both sides of
			// a block fit neither order, so that rung is refused.
			if len(hoisted) > 0 {
				switch branchOrder(t.Legs) {
				case "both":
					return nil, refuse("branch-order", "data boxes both before and after a timer, counter or message in one branch; Logix runs the legs top to bottom, which one nautilus rung cannot; split the branch into rungs in that order")
				case "before":
					if !last {
						break
					}
					if w := conditionWrites(terms[:i], t.Legs); w != "" {
						return nil, refuse("branch-order", "a leg writes %s, which the rung's condition ahead of the branch reads; Logix read it before the legs ran, and the timer or counter's own rung would read it after; split the rung", w)
					}
					var ahead [][]string
					for _, h := range hoisted {
						if strings.HasPrefix(h[len(h)-1], "( P ") {
							ahead = append(ahead, h) // a pulse the legs read
						} else {
							after = append(after, h)
						}
					}
					hoisted = ahead
				}
			}
			out = append(out, hoisted...)
			if allEmpty(legs) {
				continue // the branch was blocks alone; they are rungs now
			}
			s, err := rt.series(legs, true, len(parts) == 0)
			if err != nil {
				return nil, err
			}
			cur = legInstrs(legs) // what stays in the legs: the blocks are rungs now
			add(s...)
			continue
		}
		in := t.Instr
		m := strings.ToUpper(in.Mnemonic)
		switch {
		case m == "XIC" || m == "XIO":
			if len(in.Args) != 1 {
				return nil, refuse(m, "%d operands", len(in.Args))
			}
			if !last && len(parts) == 0 {
				// A compound condition's one-shot is the ONS case below.
				if ons := instrIs(terms[i+1], "ONS"); ons != nil {
					ref, err := rt.ref(in.Args[0], "")
					if err != nil {
						return nil, err
					}
					sign := "+"
					if m == "XIO" {
						sign = "-"
					}
					// the writer's ( P y ) at the end is XIC(x)ONS(rt_<rung>_y)OTE(y)
					names := []string{in.Args[0]}
					if i+3 == len(terms) {
						if ote := instrIs(terms[i+2], "OTE"); ote != nil && len(ote.Args) == 1 {
							names = append(names, ote.Args[0])
						}
					}
					if err := rt.carryONS(ons, sign, ref, names...); err != nil {
						return nil, err
					}
					cur = termInstrs(terms[i : i+2]) // an edge: the one-shot's state
					add(sign + ref)
					i++
					continue
				}
			}
			c, err := rt.contact(in)
			if err != nil {
				return nil, err
			}
			add(c...)
		case m == "ONS":
			// A one-shot of the condition so far. Driving one OTE, it is
			// the rising-edge coil ( P x ), its storage bit named in the
			// header (carryONS). Driving anything else, it is the edge
			// block on the rung's power, inst:R_TRIG() (carryPulse).
			if len(parts) == 0 {
				return nil, refuse("ONS", "a one-shot with nothing ahead of it")
			}
			if i+2 == len(terms) {
				if ote := instrIs(terms[i+1], "OTE"); ote != nil && len(ote.Args) == 1 {
					ref, err := rt.ref(ote.Args[0], "")
					if err != nil {
						return nil, err
					}
					if err := rt.carryONS(in, "P", ref, ote.Args[0]); err != nil {
						return nil, err
					}
					rt.markWritten(ote.Args[0])
					cur = termInstrs(terms[i : i+2]) // the one-shot and the OTE it drives
					emit(append(parts, "( P "+ref+" )"))
					return out, nil
				}
			}
			if i+1 == len(terms) {
				return nil, refuse("ONS", "a one-shot at the rung's end drives nothing")
			}
			inst, err := rt.carryPulse(in, terms, i, len(prefix) > 0)
			if err != nil {
				return nil, err
			}
			add(inst + ":" + pulseType + "()")
		case m == "OSR" || m == "OSF":
			// OSR(st,q): q is TRUE one scan when the rung-in rises; the
			// rung-in passes on, and st holds it. That is the ( P q )
			// coil, then the coil ( st ), as an output leg; OSF is
			// ( N q ). The header names st (pragma.OneShotMarker), so
			// the writer gives the pair back as the OSR.
			if len(in.Args) != 2 {
				return nil, refuse(m, "%d operands", len(in.Args))
			}
			if len(parts) == 0 {
				return nil, refuse(m, "a one-shot with nothing ahead of it")
			}
			q, err := rt.ref(in.Args[1], "")
			if err != nil {
				return nil, err
			}
			rt.markWritten(in.Args[1])
			// The writer's own edge coil (( N X ) at a rung's end,
			// ( P X ) mid-rung): a storage bit named as the writer names
			// it for X, that nothing else names, not even a contact. It
			// comes back as the edge coil; the writer names the bit again.
			var coils []string
			if rt.writerEdge(in) {
				rt.edges["st:"+strings.ToLower(in.Args[0])] = ""
				mode := "P"
				if m == "OSF" {
					mode = "N"
				}
				rt.noteEdgePart("( "+mode+" "+q+" )", in.Mnemonic, in.Args[0], in.Args[1])
			} else {
				if why := rt.storageShared(in); why != "" {
					return nil, refuse(m, "%s", why)
				}
				st, err := rt.ref(in.Args[0], "")
				if err != nil {
					return nil, err
				}
				rt.markWritten(in.Args[0])
				rt.oneShots = append(rt.oneShots, pragma.OneShot{Instr: m, Storage: st})
				coils = []string{"( " + st + " )"}
			}
			mode := "P"
			if m == "OSF" {
				mode = "N"
			}
			if !last {
				if err := fork(); err != nil {
					return nil, err
				}
			}
			emit(append(append(append([]string(nil), parts...), "( "+mode+" "+q+" )"), coils...))
			if last {
				return out, nil
			}
		case compareFn[m] != "":
			s, err := rt.compare(in)
			if err != nil {
				return nil, err
			}
			add(s)
		case m == "MSG":
			// READ/WRITE: power is REQ and passes through (msg.go).
			text, err := rt.msgBlock(in)
			if err != nil {
				return nil, err
			}
			add(text)
			if last {
				emit(parts)
				return out, nil
			}
		case blockInstr[m]:
			text, err := rt.block(in)
			if err != nil {
				return nil, err
			}
			if last {
				add(text)
				emit(parts)
				return out, nil
			}
			// A TON's done bit is the rung-in delayed: XIC(t.DN) right
			// after it is the writer's inline continuation, and power
			// flows on from Q. Anything else after a block gets the
			// rung-in: the block ends an output leg.
			if m == "TON" {
				if nx := instrIs(terms[i+1], "XIC"); nx != nil && len(nx.Args) == 1 && strings.EqualFold(nx.Args[0], in.Args[0]+".DN") {
					add(text)
					i++
					continue
				}
			}
			if err := fork(); err != nil {
				return nil, err
			}
			emit(append(append([]string(nil), parts...), text))
		case coilMode[m] != "" || m == "OTE":
			c, err := rt.coil(in)
			if err != nil {
				return nil, err
			}
			if last {
				emit(append(parts, c))
				return out, nil
			}
			// Coils in series at the tail: all of them are this rung's.
			j := i + 1
			coils := []string{c}
			for ; j < len(terms); j++ {
				nx := terms[j].Instr
				if nx == nil || (coilMode[strings.ToUpper(nx.Mnemonic)] == "" && strings.ToUpper(nx.Mnemonic) != "OTE") {
					break
				}
				cc, err := rt.coil(nx)
				if err != nil {
					return nil, err
				}
				coils = append(coils, cc)
			}
			for k, nx := range terms[i:j] {
				if nx.Instr != nil && strings.EqualFold(nx.Instr.Mnemonic, "TND") && (k != j-i-1 || j != len(terms)) {
					return nil, refuse("TND", "an output or logic after a TND in the same rung; nautilus's ( RETURN ) is the rung's last element")
				}
			}
			cur = termInstrs(terms[i:j]) // every coil of the run writes
			if j == len(terms) {
				emit(append(parts, coils...))
				return out, nil
			}
			i = j - 1
			if inPlace && !calledBare {
				// Mid-rung: the coils pass their power on.
				place(coils...)
				continue
			}
			// Mid-rung: an output leg of its own; power continues.
			if err := fork(); err != nil {
				return nil, err
			}
			emit(append(append([]string(nil), parts...), coils...))
		case rt.im.aois[strings.ToLower(in.Mnemonic)] != nil:
			// The Logix writer moves the condition ahead of a call, a coil
			// with it, to the rung that sets the call's EnableIn.
			eno := rt.im.aoiENO(in.Mnemonic)
			if rt.holdsCoil(parts) && !eno {
				return nil, errSplit
			}
			text, powerOut, powerBound, err := rt.aoiCall(in)
			if err != nil {
				return nil, err
			}
			if !eno && !slices.ContainsFunc(in.Args, rt.enHelperFolded) &&
				(slices.ContainsFunc(prefix, func(p string) bool { return !strings.HasPrefix(p, "{ ") }) || slices.ContainsFunc(termInstrs(terms[:i]), rt.im.stops)) {
				// Logix skips the call while the condition is false; a BOOL
				// operand 1 is not the condition, and nautilus would give the
				// input that. The writer's own shape passes an en_ tag. A
				// condition in one leg of a branch is enough: the writer has
				// no pin for the branch's power.
				return nil, refuse("AOI", "%s is called behind a condition (or another call's output), and without an ENO nautilus cannot skip the call while it is false", in.Mnemonic)
			}
			if rt.holdsCoil(parts) && powerBound {
				// The writer moves the condition and the coil to a helper
				// rung that sets the call's power pin.
				return nil, errSplit
			}
			add(text)
			if last {
				emit(parts)
				return out, nil
			}
			if !last && !rt.im.aoiENO(in.Mnemonic) {
				// The writer's continuation: XIC(inst.<out>). (Its XIC(en_x)
				// for a call with no BOOL output names the helper, which is
				// then a tag of the program's, and the contact a contact.)
				calledBare = true
				if nx := instrIs(terms[i+1], "XIC"); nx != nil && len(nx.Args) == 1 {
					a := nx.Args[0]
					if powerOut != "" && strings.EqualFold(a, in.Args[0]+"."+powerOut) {
						calledBare = false
						i++
					}
				}
			}
		case m == "NOP":
			// A NOP among other instructions carries nothing.
		case m == "RES":
			if len(in.Args) == 1 {
				if f := rt.sc.lookup(baseOf(in.Args[0])); f != nil && strings.EqualFold(f.dtype, "TIMER") {
					return nil, refuse("RES", "a timer reset that is not on its own rung right ahead of its TON in the same routine (nautilus binds the reset to the TON's call)")
				}
			}
			return nil, refuse("RES", "a reset away from its counter's rung (nautilus binds R := on the CTU)")
		case m == "AFI":
			return nil, refuse("AFI", "always-false instruction")
		case m == "GSV":
			if len(parts) != 0 {
				return nil, refuse("GSV", "a GSV under a condition: LOCAL_TIME sits on the rail")
			}
			texts, err := rt.gsv(in)
			if err != nil {
				return nil, err
			}
			add(texts...)
			if last {
				emit(parts)
				return out, nil
			}
		case assignInstr[m]:
			text, err := rt.dataInstr(in)
			if err != nil {
				return nil, err
			}
			// A box passes its rung-in on; alone at the rung's end it is
			// the rung's output.
			add(text)
			if last {
				emit(parts)
				return out, nil
			}
		case m == "LIMIT":
			texts, err := rt.limitInstr(in)
			if err != nil {
				return nil, err
			}
			add(texts...)
		case m == "COP" || m == "CPS":
			text, err := rt.copyInstr(in)
			if err != nil {
				return nil, err
			}
			add(text)
			if last {
				emit(parts)
				return out, nil
			}
		case m == "SSV":
			// SSV(WallClockTime,,LocalDateTime,x): SET_CLOCK, powered by
			// the rung-in; power passes on (ssv.go).
			text, err := rt.ssvClock(in)
			if err != nil {
				return nil, err
			}
			add(text)
			if last {
				emit(parts)
				return out, nil
			}
		case dataOp[m]:
			return nil, refuse(m, "a data operation with no assignment form")
		default:
			return nil, noForm(in)
		}
	}
	if pending {
		// The rung ends with the coils kept in place, or with data boxes
		// after them; conditions after the last coil would drive nothing
		// (lang/ld refuses them), and the split drops them.
		if dirty && !containsBox(parts[lastOut:]) {
			return nil, errSplit
		}
		emit(parts)
		return append(out, after...), nil
	}
	if dirty {
		// Data boxes are outputs: a rung (or a branch) of MOVEs alone is
		// complete as it stands.
		if containsBox(parts) {
			emit(parts)
		} else if len(out) == 0 {
			// Conditions with no output: Logix allows it; nautilus does not.
			return nil, refuse("no-output", "a rung with conditions and no coil or block")
		}
	}
	// Conditions left after the last output leg (a timer hoisted out of a
	// branch, a coil mid-rung with a trailing contact) drive nothing in
	// Logix either; they are dropped.
	return append(out, after...), nil
}

// hoistable are the instructions hoistBlocks gives a rung of their own.
var hoistable = map[string]bool{"TON": true, "TOF": true, "CTU": true, "MSG": true}

// stopsPower reports that terms can stop the rung's power (l5x.StopsPower).
func (im *importer) stopsPower(terms []l5x.Term) bool { return l5x.StopsPower(terms, im.callStops) }

// stops is stopsPower of one instruction.
func (im *importer) stops(in *l5x.Instr) bool { return im.stopsPower([]l5x.Term{{Instr: in}}) }

// callStops answers for a call of an Add-On Instruction (l5x.StopsPower). It
// passes power on when nautilus continues from no output of the block (it
// has no ENO and no BOOL output) and its logic does not name EnableOut, which
// Logix continues from.
func (im *importer) callStops(in *l5x.Instr) (stops, isCall bool) {
	a := im.aois[strings.ToLower(in.Mnemonic)]
	if a == nil {
		return false, false
	}
	return aoiEnableOut(a) || slices.ContainsFunc(a.Parameters, func(p l5x.Parameter) bool {
		return p.Usage == "Output" && strings.EqualFold(p.DataType, "BOOL") && !strings.EqualFold(p.Name, "EnableOut")
	}) || slices.ContainsFunc(a.Routines, func(r *l5x.Routine) bool {
		return bytes.Contains(bytes.ToLower(r.Raw), []byte("enableout"))
	}), true
}

// isBox reports a data box: an instruction that writes an operand
// (assignInstr, and the copies).
func isBox(m string) bool { return assignInstr[m] || m == "COP" || m == "CPS" }

// branchOrder says where a branch's data boxes sit against its timers,
// counters and messages, in Logix's order (leg by leg, top to bottom):
// "before" (every box ahead of the first block), "both" (boxes on both
// sides of one), or "" (no boxes, or every box after the blocks).
func branchOrder(legs [][]l5x.Term) string {
	block, boxBefore, boxAfter := false, false, false
	for _, leg := range legs {
		walkTerms(leg, func(in *l5x.Instr) {
			m := strings.ToUpper(in.Mnemonic)
			switch {
			case hoistable[m]:
				block = true
			case isBox(m):
				if block {
					boxAfter = true
				} else {
					boxBefore = true
				}
			}
		})
	}
	switch {
	case !block:
		return ""
	case boxBefore && boxAfter:
		return "both"
	case boxBefore:
		return "before"
	}
	return ""
}

// conditionWrites names a tag a leg writes (a data box's destination, or
// a coil's) that the rung's condition ahead of the branch reads; "" when
// none. Logix read that condition once, before the legs ran; a block
// hoisted after the boxes re-reads it on its own rung, after they ran.
// (A later leg's own conditions are read after the earlier legs in Logix
// too, so they are not a hazard.)
//
// One write is harmless: a leg that is nothing but OTE(X) sets X to the
// prefix's own value P, and when the prefix reads X only through XIC
// (normally open) it is monotone in X, so reading it again gives P again
// (f = f(0) OR (X AND f(1)), and f(0) implies f(1)). That is the seal-in
// beside a timer, [XIC(Start) ,XIC(Run) XIO(Stop)][OTE(Run) ,TON(t)].
func conditionWrites(before []l5x.Term, legs [][]l5x.Term) string {
	reads, negated := map[string]bool{}, map[string]bool{}
	walkTerms(before, func(in *l5x.Instr) {
		m := strings.ToUpper(in.Mnemonic)
		if m == "XIC" || m == "XIO" || compareFn[m] != "" || m == "CMP" || m == "LIM" {
			for _, a := range in.Args {
				k := strings.ToLower(baseOf(strings.TrimSpace(a)))
				reads[k] = true
				if m != "XIC" {
					negated[k] = true
				}
			}
		}
	})
	var hit string
	for _, leg := range legs {
		plainCoil := len(leg) == 1 && leg[0].Instr != nil && strings.EqualFold(leg[0].Instr.Mnemonic, "OTE")
		walkTerms(leg, func(in *l5x.Instr) {
			d := boxDest(in)
			if d == "" && isCoil(in) && len(in.Args) == 1 {
				d = strings.TrimSpace(in.Args[0])
			}
			k := strings.ToLower(baseOf(d))
			if plainCoil && !negated[k] && !strings.ContainsAny(d, ".[") {
				return // X := P, read back only through XIC: P again
			}
			if d != "" && hit == "" && reads[k] {
				hit = d
			}
		})
	}
	return hit
}

// boxDest is the operand a data box writes, or "".
func boxDest(in *l5x.Instr) string { return l5x.BoxDest(in) }

// assignInstr are the data instructions with an assignment form.
var assignInstr = map[string]bool{"MOVE": true, "MOV": true, "ADD": true, "SUB": true, "MUL": true, "DIV": true, "MOD": true, "NEG": true, "ABS": true, "SQR": true, "XPY": true, "CPT": true, "CLR": true, "SIZE": true}

var dataOp = map[string]bool{"COP": true, "CPS": true, "FLL": true, "BTD": true, "LIMIT": true, "AND": true, "OR": true, "XOR": true, "NOT": true, "TRN": true, "SWPB": true, "DTOS": true, "STOD": true, "RTOS": true, "STOR": true, "CONCAT": true, "SIZE": true, "FAL": true, "FSC": true, "AVE": true, "SRT": true, "STD": true}

// branchKind classifies a branch: "coils" (every leg one coil), "outputs"
// (every leg ends in coils), "mixed", or "" for a condition branch.
func (rt *routine) branchKind(t l5x.Term) string {
	coils, outputs, conds := 0, 0, 0
	for _, leg := range t.Legs {
		switch {
		case len(leg) == 1 && leg[0].Instr != nil && isCoil(leg[0].Instr):
			coils++
		case len(leg) > 0 && leg[len(leg)-1].Instr != nil && isCoil(leg[len(leg)-1].Instr):
			outputs++
		default:
			conds++
		}
	}
	switch {
	case coils == len(t.Legs):
		return "coils"
	case coils+outputs == len(t.Legs):
		return "outputs"
	case coils+outputs > 0:
		return "mixed"
	}
	return ""
}

func isCoil(in *l5x.Instr) bool {
	_, ok := coilMode[strings.ToUpper(in.Mnemonic)]
	return ok
}

// series lowers branch legs into one `[ a | b ]` element (with nested
// branches inside legs), or a leg's own series when branch is false.
// atHead says the branch takes power from the rail, so a one-shot at a
// leg's head sees that leg's first contact alone and is +Name.
func (rt *routine) series(legs [][]l5x.Term, branch, atHead bool) ([]string, *refusal) {
	return rt.seriesOpt(legs, branch, atHead, false)
}

// seriesCoils lowers a branch whose legs hold coils (OTE, OTL, OTU) as
// one `[ a ( X ) | b ]` element: a coil in a leg writes the power that
// reached it and passes that power on, as in Logix. A nested branch keeps
// its shape, coils and all. (A rung with an OSR or OSF never gets here:
// split.)
func (rt *routine) seriesCoils(legs [][]l5x.Term, atHead bool) ([]string, *refusal) {
	return rt.seriesOpt(legs, true, atHead, true)
}

// legsHoldCoil reports whether a coil sits anywhere in legs.
func legsHoldCoil(legs [][]l5x.Term) bool {
	found := false
	for _, leg := range legs {
		walkTerms(leg, func(in *l5x.Instr) {
			if isCoil(in) {
				found = true
			}
		})
	}
	return found
}

func (rt *routine) seriesOpt(legs [][]l5x.Term, branch, atHead, coils bool) ([]string, *refusal) {
	var legTexts []string
	for _, leg := range legs {
		var parts []string
		for i := 0; i < len(leg); i++ {
			t := leg[i]
			if t.Instr == nil {
				if k := rt.branchKind(t); k != "" && !coils {
					return nil, refuse("branch", "coils inside a branch leg")
				}
				s, err := rt.seriesOpt(t.Legs, true, atHead && len(parts) == 0, coils)
				if err != nil {
					return nil, err
				}
				parts = append(parts, s...)
				continue
			}
			in := t.Instr
			m := strings.ToUpper(in.Mnemonic)
			switch {
			case m == "XIC" || m == "XIO":
				if i+1 < len(leg) && instrIs(leg[i+1], "ONS") != nil {
					if !atHead || len(parts) != 0 || len(in.Args) != 1 {
						return nil, refuse("ONS", "a one-shot of a compound condition inside a branch leg")
					}
					ref, err := rt.ref(in.Args[0], "")
					if err != nil {
						return nil, err
					}
					sign := "+"
					if m == "XIO" {
						sign = "-"
					}
					if err := rt.carryONS(instrIs(leg[i+1], "ONS"), sign, ref, in.Args[0]); err != nil {
						return nil, err
					}
					parts = append(parts, sign+ref)
					i++
					continue
				}
				c, err := rt.contact(in)
				if err != nil {
					return nil, err
				}
				parts = append(parts, c...)
			case compareFn[m] != "":
				s, err := rt.compare(in)
				if err != nil {
					return nil, err
				}
				parts = append(parts, s)
			case m == "TON":
				text, err := rt.block(in)
				if err != nil {
					return nil, err
				}
				if nx := i + 1; nx < len(leg) {
					if x := instrIs(leg[nx], "XIC"); x != nil && len(x.Args) == 1 && strings.EqualFold(x.Args[0], in.Args[0]+".DN") {
						parts = append(parts, text)
						i++
						continue
					}
				}
				return nil, refuse("TON", "a timer inside a branch leg passes its rung-in through in Logix; nautilus continues from Q")
			case m == "MSG":
				text, err := rt.msgBlock(in)
				if err != nil {
					return nil, err
				}
				parts = append(parts, text)
			case blockInstr[m]:
				return nil, refuse(m, "a %s inside a branch leg", m)
			case coils && isCoil(in) && m != "TND":
				c, err := rt.coil(in)
				if err != nil {
					return nil, err
				}
				parts = append(parts, c)
			case isCoil(in):
				return nil, refuse("branch", "a coil inside a branch leg with logic after it")
			case m == "ONS":
				return nil, refuse("ONS", "a one-shot inside a branch leg")
			case assignInstr[m]:
				text, err := rt.dataInstr(in)
				if err != nil {
					return nil, err
				}
				parts = append(parts, text)
			case m == "LIMIT":
				texts, err := rt.limitInstr(in)
				if err != nil {
					return nil, err
				}
				parts = append(parts, texts...)
			case m == "COP" || m == "CPS":
				text, err := rt.copyInstr(in)
				if err != nil {
					return nil, err
				}
				parts = append(parts, text)
			case dataOp[m]:
				return nil, refuse(m, "a data operation with no assignment form")
			default:
				return nil, noForm(in)
			}
		}
		legTexts = append(legTexts, strings.Join(parts, " "))
	}
	if !branch {
		return legTexts, nil
	}
	return []string{"[ " + strings.Join(legTexts, " | ") + " ]"}, nil
}

// contact lowers XIC/XIO. It returns elements, plural, because a timer's
// TT bit has no IEC member: TT is EN AND NOT DN, so XIC(t.TT) is the two
// contacts t.IN /t.Q and XIO(t.TT) the branch [ /t.IN | t.Q ].
func (rt *routine) contact(in *l5x.Instr) ([]string, *refusal) {
	if len(in.Args) != 1 {
		return nil, refuse(strings.ToUpper(in.Mnemonic), "%d operands", len(in.Args))
	}
	a := in.Args[0]
	neg := strings.EqualFold(in.Mnemonic, "XIO")
	if strings.EqualFold(a, "S:FS") {
		// The first-scan flag is the runtime's FIRST_SCAN().
		if neg {
			return []string{"/FIRST_SCAN()"}, nil
		}
		return []string{"FIRST_SCAN()"}, nil
	}
	if e, ok := rt.edges[strings.ToLower(a)]; ok && e != "" {
		if neg {
			return nil, refuse("edge", "XIO of a one-shot output")
		}
		ref, err := rt.ref(e[1:], "")
		if err != nil {
			return nil, err
		}
		if part, ok := rt.helperParts[strings.ToLower(a)]; ok {
			rt.noteHelperPart(e[:1]+ref, part)
		}
		return []string{e[:1] + ref}, nil
	}
	if strings.HasSuffix(strings.ToUpper(a), ".TT") {
		base := a[:len(a)-3]
		if f := rt.sc.lookup(baseOf(base)); f != nil && strings.EqualFold(f.dtype, "TIMER") {
			ref, err := rt.ref(base, "")
			if err != nil {
				return nil, err
			}
			if neg {
				return []string{"[ /" + ref + ".IN | " + ref + ".Q ]"}, nil
			}
			return []string{ref + ".IN", "/" + ref + ".Q"}, nil
		}
	}
	ref, err := rt.ref(a, "")
	if err != nil {
		return nil, err
	}
	if neg {
		return []string{"/" + ref}, nil
	}
	return []string{ref}, nil
}

func (rt *routine) coil(in *l5x.Instr) (string, *refusal) {
	if strings.EqualFold(in.Mnemonic, "TND") {
		// TND ends the routine it is in (an Add-On Instruction's logic, a JSR'd
		// routine, a main routine: checked on an Echo controller, #1844); each
		// of those is its own program or block in nautilus, where ( RETURN )
		// ends exactly that.
		if len(in.Args) != 0 {
			return "", refuse("TND", "%d operands", len(in.Args))
		}
		return "( RETURN )", nil
	}
	if len(in.Args) != 1 {
		return "", refuse(strings.ToUpper(in.Mnemonic), "%d operands", len(in.Args))
	}
	ref, err := rt.ref(in.Args[0], "")
	if err != nil {
		return "", err
	}
	rt.markWritten(in.Args[0])
	mode := coilMode[strings.ToUpper(in.Mnemonic)]
	if mode == "" {
		return "( " + ref + " )", nil
	}
	return "( " + mode + " " + ref + " )", nil
}

func (rt *routine) markWritten(operand string) {
	if rt.im.written == nil {
		rt.im.written = map[string]bool{}
	}
	if strings.Contains(operand, ":") && !strings.HasPrefix(strings.ToUpper(operand), "S:") {
		// a rack point: the alias tag the import made for it
		if name, err := rt.ioAlias(operand); err == nil {
			rt.im.written[strings.ToLower(name)] = true
		}
		return
	}
	if f := rt.sc.lookup(baseOf(operand)); f != nil && f.ext && rt.sc.ctrl != nil && f.tag != nil {
		rt.im.written[strings.ToLower(f.name)] = true
	}
}

var compareFn = map[string]string{"EQ": "EQ", "EQU": "EQ", "NE": "NE", "NEQ": "NE", "GT": "GT", "GRT": "GT", "GE": "GE", "GEQ": "GE", "LT": "LT", "LES": "LT", "LE": "LE", "LEQ": "LE", "CMP": "CMP"}

var cmpOp = map[string]string{"=": "EQ", "<>": "NE", "<": "LT", "<=": "LE", ">": "GT", ">=": "GE"}

func (rt *routine) compare(in *l5x.Instr) (string, *refusal) {
	fn := compareFn[strings.ToUpper(in.Mnemonic)]
	if fn == "CMP" {
		return rt.cmpInstr(in)
	}
	if len(in.Args) != 2 {
		return "", refuse(strings.ToUpper(in.Mnemonic), "%d operands", len(in.Args))
	}
	var ops []string
	for i, a := range in.Args {
		if numLit.MatchString(a) {
			lit, err := cmpLit(a, rt.operandType(in.Args[1-i]))
			if err != nil {
				return "", err
			}
			ops = append(ops, rt.compareOperand(a, lit, in.Args[1-i]))
			continue
		}
		ref, err := rt.ref(a, "")
		if err != nil {
			return "", err
		}
		ops = append(ops, rt.compareOperand(a, ref, in.Args[1-i]))
	}
	return fn + "(" + strings.Join(ops, ", ") + ")", nil
}

var timerMember = map[string]string{"DN": "Q", "ACC": "ET", "PRE": "PT", "EN": "IN"}
var counterMember = map[string]string{"DN": "Q", "ACC": "CV", "PRE": "PV", "CU": "CU"}

// ref rewrites one operand reference: the base through the identifier
// mapping and the scope, timer and counter members to their IEC names,
// struct members and indexes verbatim. blockType is the instruction
// driving a TIMER/COUNTER base, or "" for a read.
func (rt *routine) ref(a string, blockType string) (string, *refusal) {
	if a == "?" || a == "" {
		return "", refuse("operand", "an unset operand")
	}
	if strings.HasPrefix(strings.ToUpper(a), "S:") {
		// A controller status flag read as a value: S:N/Z/V/C (and S:FS
		// anywhere but a contact, which is FIRST_SCAN()) have no nautilus
		// form, so the rung is refused by name.
		return "", refuse("status", "the controller status flag %s", a)
	}
	if strings.Contains(a, ":") {
		// A rack point named directly: Local:1:I.Data.3. The import gives
		// it an alias tag (the manifest's alias:), and the program names
		// the tag, as a Logix program with alias tags would.
		name, err := rt.ioAlias(a)
		if err != nil {
			return "", err
		}
		return name, nil
	}
	base := baseOf(a)
	rest := a[len(base):]
	f := rt.sc.lookup(base)
	if f == nil {
		return "", refuse("undefined", "tag %s is not in scope", base)
	}
	if f.refused != nil {
		return "", f.refused
	}
	up := strings.ToUpper(f.dtype)
	if up == "MESSAGE" {
		return rt.msgRef(f, rest, blockType)
	}
	if up == "TIMER" || up == "COUNTER" {
		// An element of an array of timers: Timers[2] is the instance,
		// Timers[2].DN its member; the array is declared once.
		index := ""
		if f.dims != "" {
			if !strings.HasPrefix(rest, "[") {
				return "", refuse("array", "a whole array of %s as an operand", up)
			}
			j := strings.IndexByte(rest, ']')
			if j < 0 {
				return "", refuse("operand", "unclosed index")
			}
			index, rest = rest[:j+1], rest[j+1:]
			inner := strings.TrimSpace(index[1 : len(index)-1])
			if strings.Contains(inner, ",") {
				return "", refuse("array", "a multi-dimensional array of %s", up)
			}
			if !numLit.MatchString(inner) {
				g := rt.sc.lookup(inner)
				if g == nil {
					return "", refuse("undefined", "index tag %s is not in scope", inner)
				}
				if g.refused != nil {
					return "", g.refused
				}
				if !rt.im.declareFound(rt.sc, rt.p, g, "") {
					return "", refuse("type", "%s has no nautilus declaration", inner)
				}
				index = "[" + g.name + "]"
			}
		}
		if rt.im.sharedInstance(rt.sc, f) {
			return "", rt.im.sharedRefusal(rt.sc, f)
		}
		if owner, ok := rt.sc.blockOwner[strings.ToLower(f.name)]; ok && blockType == "" && rt.sc.ctrl != nil {
			if !strings.EqualFold(rt.sc.owner, rt.ownerProgram()+"/"+owner) {
				return "", refuse("shared-block", "%s is run by routine %s; a block instance belongs to one nautilus program", f.name, owner)
			}
		}
		if blockType != "" && rest != "" {
			return "", refuse("operand", "%s: a block instance with a member", a)
		}
		if !rt.im.declareFound(rt.sc, rt.p, f, blockType) {
			return "", refuse("block-type", "%s is driven by two different instructions", f.name)
		}
		if rest == "" {
			return f.name + index, nil
		}
		if !strings.HasPrefix(rest, ".") {
			return "", refuse("member", "%s on a %s", rest, up)
		}
		if strings.EqualFold(rest, ".PRE") {
			if v, ok := rt.presetCalc[strings.ToLower(f.name+strings.ReplaceAll(index, " ", ""))]; ok {
				return v, nil
			}
		}
		table := timerMember
		if up == "COUNTER" {
			table = counterMember
		}
		m, ok := table[strings.ToUpper(rest[1:])]
		if !ok {
			return "", refuse("member", "%s.%s has no IEC member", f.name, rest[1:])
		}
		return f.name + index + "." + m, nil
	}
	if blockType != "" {
		return "", refuse("block-type", "%s is a %s, not a timer or counter", f.name, f.dtype)
	}
	if rt.im.sharedInstance(rt.sc, f) {
		return "", rt.im.sharedRefusal(rt.sc, f)
	}
	if !rt.im.declareFound(rt.sc, rt.p, f, "") {
		return "", refuse("type", "%s: %s", f.name, typeMissing(f.dtype))
	}
	if m := rt.stringMember(a); m != "" {
		return "", refuse("string", "%s: a string's %s has no form outside ST yet (#1842)", a, m)
	}
	if strings.EqualFold(rest, ".EnableIn") && rt.im.aois[strings.ToLower(f.dtype)] != nil {
		return "", refuse("AOI", "%s is the rung-in of the last call of %s, which a nautilus block has no member for", a, base)
	}
	out, err := rt.accessors(rest)
	if err != nil {
		return "", err
	}
	return f.name + out, nil
}

func (rt *routine) ownerProgram() string {
	if i := strings.Index(rt.sc.owner, "/"); i >= 0 {
		return rt.sc.owner[:i]
	}
	return rt.sc.owner
}

// accessors rewrites a member/index chain: .Name through the identifier
// mapping, [i] verbatim with an identifier index mapped, .3 refused.
func (rt *routine) accessors(rest string) (string, *refusal) {
	var b strings.Builder
	for rest != "" {
		switch rest[0] {
		case '.':
			j := 1
			for j < len(rest) && rest[j] != '.' && rest[j] != '[' {
				j++
			}
			name := rest[1:j]
			if name == "" {
				return "", refuse("operand", "an empty member")
			}
			if name[0] >= '0' && name[0] <= '9' {
				// Word.3: a bit of an integer, the same spelling in nautilus.
				b.WriteString("." + name)
				rest = rest[j:]
				continue
			}
			b.WriteString("." + l5x.Ident(name))
			rest = rest[j:]
		case '[':
			j := strings.IndexByte(rest, ']')
			if j < 0 {
				return "", refuse("operand", "unclosed index")
			}
			idx := strings.TrimSpace(rest[1:j])
			if strings.Contains(idx, ",") {
				return "", refuse("array", "a multi-dimensional index")
			}
			if !numLit.MatchString(idx) {
				if !isPlainRef(idx) {
					return "", refuse("operand", "an index expression %s", idx)
				}
				f := rt.sc.lookup(idx)
				if f == nil {
					return "", refuse("undefined", "index tag %s is not in scope", idx)
				}
				if f.refused != nil {
					return "", f.refused
				}
				if !rt.im.declareFound(rt.sc, rt.p, f, "") {
					return "", refuse("type", "%s: %s", f.name, typeMissing(f.dtype))
				}
				idx = f.name
			}
			b.WriteString("[" + idx + "]")
			rest = rest[j+1:]
		default:
			return "", refuse("operand", "unreadable reference tail %q", rest)
		}
	}
	return b.String(), nil
}

// block lowers TON/TOF/CTU(inst,?,?) to the nautilus call with its preset
// (and a folded reset) bound.
func (rt *routine) block(in *l5x.Instr) (string, *refusal) {
	m := strings.ToUpper(in.Mnemonic)
	if m == "RTO" || m == "CTD" {
		return "", refuse(m, "no IEC block with these semantics in the subset")
	}
	if len(in.Args) < 1 {
		return "", refuse(m, "no instance operand")
	}
	inst := in.Args[0]
	declType := m
	if _, ok := rt.timerReset[strings.ToLower(inst)]; ok && m == "TON" {
		declType = "TONR"
	}
	name, err := rt.ref(inst, declType)
	if err != nil {
		return "", err
	}
	f := rt.sc.lookup(baseOf(inst))
	var binds []string
	resetBind := ""
	site := siteKey(rt.at, inst)
	pv, hasVar := rt.presetVar[site]
	calc, hasCalc := rt.presetCalcOf(inst)
	switch m {
	case "TON", "TOF":
		if !strings.EqualFold(f.dtype, "TIMER") {
			return "", refuse("block-type", "%s is a %s, not a TIMER", inst, f.dtype)
		}
		if cond, ok := rt.timerReset[strings.ToLower(inst)]; ok && m == "TON" {
			m = "TONR"
			rt.im.usesDialect = true
			resetBind = "Reset := " + cond
		}
		if hasCalc {
			binds = append(binds, "PT := TO_TIME("+calc+")")
		} else if ms, ok := rt.presetMs[site]; ok {
			v := rt.sc.lookup(ms)
			if !rt.im.declareFound(rt.sc, rt.p, v, "") {
				return "", refuse("type", "%s has no nautilus declaration", ms)
			}
			binds = append(binds, "PT := TO_TIME("+v.name+")")
		} else if hasVar {
			v := rt.sc.lookup(pv)
			rt.p.declare(decl{Name: v.name, Type: "TIME", Section: rt.sectionOf(v), Comment: l5x.NotePresetTime})
			binds = append(binds, "PT := "+v.name)
		} else if lit, ok := rt.presetLit[site]; ok {
			binds = append(binds, "PT := "+timeLit(lit))
		} else if why := rt.unsetPreset(strings.ToUpper(in.Mnemonic), inst, presetOf(f, inst)); why != nil {
			return "", why
		} else {
			binds = append(binds, "PT := "+timeLit(presetOf(f, inst)))
		}
	case "CTU":
		if !strings.EqualFold(f.dtype, "COUNTER") {
			return "", refuse("block-type", "%s is a %s, not a COUNTER", inst, f.dtype)
		}
		if hasCalc {
			binds = append(binds, "PV := "+calc)
		} else if hasVar {
			v := rt.sc.lookup(pv)
			if !rt.im.declareFound(rt.sc, rt.p, v, "") {
				return "", refuse("type", "%s has no nautilus declaration", pv)
			}
			binds = append(binds, "PV := "+v.name)
		} else if lit, ok := rt.presetLit[site]; ok {
			binds = append(binds, fmt.Sprintf("PV := %d", lit))
		} else if why := rt.unsetPreset(strings.ToUpper(in.Mnemonic), inst, presetOf(f, inst)); why != nil {
			return "", why
		} else {
			binds = append(binds, fmt.Sprintf("PV := %d", presetOf(f, inst)))
		}
		if cond, ok := rt.resetCond[site]; ok {
			binds = append(binds, "R := "+cond)
		}
	}
	if resetBind != "" {
		binds = append(binds, resetBind)
	}
	return name + ":" + m + "(" + strings.Join(binds, ", ") + ")", nil
}

// unsetPreset refuses a call on an element of an array the routine runs at
// a computed index (Ts[i], or Ts[3] beside a Ts[i]) that no MOVE right
// ahead of it gives a preset. In Logix such a block runs on whatever the
// element's .PRE holds, which other calls on the array may have set; a
// nautilus call binds its preset, and the writer sets it with a MOVE onto
// .PRE right ahead of the call, which would overwrite that preset.
func (rt *routine) unsetPreset(m, inst string, pre int64) *refusal {
	if !rt.reasserted(inst) {
		return nil
	}
	n := rt.rungs[rt.at].rg.Number
	return refuse("preset", "%s(%s) on rung %d runs on the preset its element holds, with no MOVE onto %s.PRE right ahead of it; nautilus binds a preset at each call, so the write would add MOVE(%d,%s.PRE) ahead of it, overwriting the preset the logic left there", m, inst, n, inst, pre, inst)
}

func (rt *routine) sectionOf(f *found) string {
	if f.ext {
		return "VAR_EXTERNAL"
	}
	return "VAR"
}

// presetOf reads PRE from a TIMER/COUNTER tag's decorated value — the
// element's, for an instance that is an element of an array (a literal
// index; a computed index has no single preset and reads 0).
func presetOf(f *found, inst string) int64 {
	if f == nil || f.tag == nil {
		return 0
	}
	v := f.tag.Value
	if arr, ok := v.([]any); ok {
		_, rest := baseOf(inst), inst[len(baseOf(inst)):]
		var idx int
		if n, err := fmt.Sscanf(rest, "[%d]", &idx); err != nil || n != 1 || idx < 0 || idx >= len(arr) {
			return 0
		}
		v = arr[idx]
	}
	if m, ok := v.(map[string]any); ok {
		switch p := m["PRE"].(type) {
		case int64:
			return p
		case float64:
			return int64(p)
		}
	}
	return 0
}

func timeLit(ms int64) string {
	switch {
	case ms == 0:
		return "T#0S"
	case ms%60000 == 0:
		return fmt.Sprintf("T#%dM", ms/60000)
	case ms%1000 == 0:
		return fmt.Sprintf("T#%dS", ms/1000)
	}
	return fmt.Sprintf("T#%dMS", ms)
}

// noteHeld fills the scope's held: the inputs each Add-On Instruction
// instance's calls pass the instance's own parameter for.
func (rt *routine) noteHeld() {
	rt.sc.held = map[string]map[string]bool{}
	for _, pr := range rt.rungs {
		walkTerms(pr.terms, func(in *l5x.Instr) {
			a := rt.im.aois[strings.ToLower(in.Mnemonic)]
			if a == nil || len(in.Args) < 2 {
				return
			}
			inst := strings.ToLower(in.Args[0])
			for i := range a.Parameters {
				p := &a.Parameters[i]
				if p.Usage != "Input" || !slices.ContainsFunc(in.Args[1:], func(v string) bool { return ownParam(v, inst, p) }) {
					continue
				}
				if rt.sc.held[inst] == nil {
					rt.sc.held[inst] = map[string]bool{}
				}
				rt.sc.held[inst][strings.ToLower(p.Name)] = true
			}
		})
	}
}

// ownParam says operand v is the instance's own parameter p: the call
// stores the parameter back unchanged. It is how the writer spells an
// input the nautilus call leaves out (#1977).
func ownParam(v, inst string, p *l5x.Parameter) bool {
	return strings.EqualFold(v, inst+"."+p.Name)
}

// aoiCall lowers Block(inst,in1,…) to inst:Block(P := in1, …). The
// operands are the definition's CallParams; a Required Output comes back as
// Q => tag. An input with no operand (not Required), or whose operand is
// the instance's own parameter (ownParam), is left out, as long as the
// rung's power still lands where it did. Returns the name of the output the
// writer continues power from.
func (rt *routine) aoiCall(in *l5x.Instr) (text, powerOut string, powerBound bool, err *refusal) {
	a := rt.im.aois[strings.ToLower(in.Mnemonic)]
	if writer.IsPIDTwin(a) {
		return "", "", false, refuse("AOI", "%s is nautilus's PID, which is written in ST programs only", a.Name)
	}
	if len(in.Args) < 1 {
		return "", "", false, refuse("AOI", "%s: no instance operand", a.Name)
	}
	inst := in.Args[0]
	f := rt.sc.lookup(inst)
	if f == nil {
		return "", "", false, refuse("undefined", "tag %s is not in scope", inst)
	}
	if f.refused != nil {
		return "", "", false, f.refused
	}
	if rt.im.sharedInstance(rt.sc, f) {
		return "", "", false, rt.im.sharedRefusal(rt.sc, f)
	}
	if !strings.EqualFold(f.dtype, a.Name) {
		return "", "", false, refuse("AOI", "%s is a %s, not a %s", inst, f.dtype, a.Name)
	}
	own := rt.im.promotedLocal(f)
	if own {
		f.name = l5x.Ident(f.tag.Name) // the file's own instance, as declareFound has it
	}
	global := rt.im.globalAOI(rt.sc, f) != nil
	d := decl{Name: f.name, Type: l5x.Ident(a.Name), Section: "VAR"}
	rt.im.describe(rt.sc.owner, &d, descOf(f))
	if f.ext && f.tag != nil && !own && !global {
		rt.im.aoiDeclared[strings.ToLower(f.tag.Name)] = true
	}
	if f.ext && rt.sc.ctrl != nil && !own && !global {
		// A controller-scoped instance a call declares is the program's
		// in nautilus and written back at controller scope, as
		// declareFound does (#371): one declaration, no tag-file entry.
		d.Comment = strings.TrimSpace(movedComment + d.Comment)
		rt.im.movedInstance(f)
	}
	if f.tag != nil {
		// Carried: what the call leaves at its stored value (the Outputs,
		// an input it has no operand for, and one bound to the instance's
		// own parameter).
		d.Init = aoiInstanceInit(a, f.tag.Value, rt.im, rt.sc.held[strings.ToLower(inst)])
	}
	if global {
		rt.im.declareGlobal(rt.p, f, d.Type)
	} else {
		rt.p.declare(d)
	}
	params := a.CallParams()
	for _, p := range params {
		if _, ok := rt.im.typeText(p.DataType, dimText(p.Dimension)); !ok && moduleDefined(p.DataType) {
			return "", "", false, refuse("type", "%s(%s): parameter %s: %s; %s", a.Name, strings.Join(in.Args, ","), p.Name, typeMissing(p.DataType), moduleAdvice)
		}
	}
	if len(in.Args)-1 != len(params) {
		return "", "", false, refuse("AOI", "%s(%s): %d operands for %d parameters", a.Name, strings.Join(in.Args, ","), len(in.Args)-1, len(params))
	}
	hasEN := false
	for i := range a.Parameters {
		if p := &a.Parameters[i]; isPowerEN(p) {
			if hasEN = true; !p.Required {
				return "", "", false, refuse("AOI", "%s: EN is not Required, so the call leaves it alone, and in nautilus the rung's power drives it", a.Name)
			}
		}
	}
	var binds []string
	enPart := ""
	ops := in.Args[1:]
	for i := range a.Parameters {
		p := &a.Parameters[i]
		v := inst + "." + p.Name // the instance's own value: no operand
		if slices.Contains(params, p) {
			v, ops = ops[0], ops[1:]
		} else if p.Usage != "Input" || strings.EqualFold(p.Name, "EnableIn") {
			continue
		}
		if p.Usage == "Output" {
			ref, err := rt.ref(v, "")
			if err != nil {
				return "", "", false, err
			}
			rt.markWritten(v)
			binds = append(binds, l5x.Ident(p.Name)+" => "+ref)
			continue
		}
		switch {
		case p.Usage == "Input" && ownParam(v, inst, p) &&
			(!strings.EqualFold(p.DataType, "BOOL") || (hasEN && !isPowerEN(p)) || (!hasEN && powerBound)):
			// The call keeps the parameter's value: an unbound input. A
			// BOOL left out where the rung's power would land on it (no EN,
			// and no BOOL before it takes the power) stays bound.
			continue
		case v == "1" && p.Usage == "Input" && strings.EqualFold(p.DataType, "BOOL") && rt.im.aoiENO(a.Name):
			// Power is the rung's, as the block's execution control, so a
			// BOOL input bound to 1 is just that input.
			binds = append(binds, l5x.Ident(p.Name)+" := TRUE")
			continue
		case v == "1" && p.Usage == "Input" && strings.EqualFold(p.DataType, "BOOL") && !powerBound:
			// The writer's power pin: unbound, the rail drives it.
			powerBound = true
			continue
		case rt.enHelperFolded(v) && p.Usage == "Input" && strings.EqualFold(p.DataType, "BOOL") && !powerBound:
			// The writer names the helper after the rung and the
			// instance as nautilus has it.
			enPart, _ = pragma.EnRungOf(v, f.name)
			powerBound = true
			continue
		case v == "0" && p.Usage == "Input" && strings.EqualFold(p.DataType, "BOOL"):
			binds = append(binds, l5x.Ident(p.Name)+" := FALSE")
			continue
		case numLit.MatchString(v):
			binds = append(binds, l5x.Ident(p.Name)+" := "+v)
			continue
		}
		ref, err := rt.ref(v, "")
		if err != nil {
			return "", "", false, err
		}
		binds = append(binds, l5x.Ident(p.Name)+" := "+ref)
	}
	for _, p := range a.Parameters {
		if p.Usage == "Output" && strings.EqualFold(p.DataType, "BOOL") && !strings.EqualFold(p.Name, "EnableOut") {
			powerOut = p.Name
			break
		}
	}
	text = f.name + ":" + l5x.Ident(a.Name) + "(" + strings.Join(binds, ", ") + ")"
	if enPart != "" {
		if rt.enParts == nil {
			rt.enParts = map[string]string{}
		}
		rt.enParts[text] = enPart
	}
	return text, powerOut, powerBound, nil
}

// isPowerEN says p is the EN input a rung's power lands on when the block
// declares one.
func isPowerEN(p *l5x.Parameter) bool {
	return p.Usage == "Input" && strings.EqualFold(p.DataType, "BOOL") && strings.EqualFold(p.Name, "EN")
}

// mark notes what lowering a rung changes beyond its own text, and
// returns what undoes it for a rung that is then refused: the tags it
// marked written (an output role). A refused rung is a comment, and its
// lowering leaves none behind.
func (rt *routine) mark() (undo func()) {
	written := maps.Clone(rt.im.written)
	return func() {
		rt.im.written = written
	}
}

// hoistBlocks moves TON/TOF/CTU instructions out of branch legs onto rungs
// of their own: prefix + the leg's conditions ahead of the block + the
// block. A following XIC(inst.DN) in the leg stays, as the contact it is.
// Nested branches are handled the same way, their prefix being the outer
// leg's conditions so far.
func (rt *routine) hoistBlocks(legs [][]l5x.Term, prefix []string) ([][]l5x.Term, [][]string, *refusal) {
	var hoisted [][]string
	outLegs := make([][]l5x.Term, 0, len(legs))
	for _, leg := range legs {
		var kept []l5x.Term
		var condSoFar []string
		for _, t := range leg {
			if t.Instr == nil {
				if legHeadONS(kept) && hasHoistable(t.Legs) {
					return nil, nil, refuse("ONS", "%s", hoistONS)
				}
				inner, h, err := rt.hoistBlocks(t.Legs, append(append([]string(nil), prefix...), condSoFar...))
				if err != nil {
					return nil, nil, err
				}
				hoisted = append(hoisted, h...)
				kept = append(kept, l5x.Term{Legs: inner})
				// the branch's own condition text joins condSoFar
				s, err := rt.series(inner, true, false)
				if err != nil {
					return nil, nil, err
				}
				rt.noteElems(s, legInstrs(inner))
				condSoFar = append(condSoFar, s...)
				continue
			}
			m := strings.ToUpper(t.Instr.Mnemonic)
			if hoistable[m] {
				if legHeadONS(kept) {
					return nil, nil, refuse("ONS", "%s", hoistONS)
				}
				var text string
				var err *refusal
				if m == "MSG" {
					text, err = rt.msgBlock(t.Instr)
				} else {
					text, err = rt.block(t.Instr)
				}
				if err != nil {
					return nil, nil, err
				}
				rt.noteElems([]string{text}, []*l5x.Instr{t.Instr})
				body := append(append(append([]string(nil), prefix...), condSoFar...), text)
				hoisted = append(hoisted, body)
				continue
			}
			if m == "ONS" {
				// A one-shot of the leg's condition so far (with the
				// prefix it inherits). At the head of a rail-fed leg
				// after one contact it stays for series() as +x; else
				// the rung keeps its Logix text (splitONS).
				if len(prefix) == 0 && len(kept) == 1 && kept[0].Instr != nil && instrIs(kept[0], "XIC", "XIO") != nil {
					kept = append(kept, t)
					continue
				}
				return nil, nil, refuse("ONS", "%s", splitONS)
			}
			kept = append(kept, t)
			switch {
			case m == "XIC" || m == "XIO":
				c, err := rt.contact(t.Instr)
				if err != nil {
					return nil, nil, err
				}
				rt.noteElems(c, []*l5x.Instr{t.Instr})
				condSoFar = append(condSoFar, c...)
			case compareFn[m] != "":
				c, err := rt.compare(t.Instr)
				if err != nil {
					return nil, nil, err
				}
				rt.noteElems([]string{c}, []*l5x.Instr{t.Instr})
				condSoFar = append(condSoFar, c)
			default:
				// a data box or anything else passes power; it does not
				// change the condition
			}
		}
		outLegs = append(outLegs, kept)
	}
	return outLegs, hoisted, nil
}

// hoistONS is why a leg whose head is a one-shot keeps the rung's Logix
// text when a block behind it would be hoisted to a rung of its own: the
// hoisted rung would run the block on the leg's condition, not on its
// one-scan pulse.
const hoistONS = "a timer, counter or message behind a one-shot at the head of a branch leg: nautilus would move it to a rung of its own, where it would run on the condition and not on the one-shot's pulse"

// legHeadONS says whether a leg so far holds the one-shot kept at its head.
func legHeadONS(kept []l5x.Term) bool {
	return slices.ContainsFunc(kept, func(t l5x.Term) bool { return instrIs(t, "ONS") != nil })
}

// hasHoistable says whether legs hold, at any depth, a block hoistBlocks
// moves to a rung of its own.
func hasHoistable(legs [][]l5x.Term) bool {
	found := false
	for _, leg := range legs {
		walkTerms(leg, func(in *l5x.Instr) { found = found || hoistable[strings.ToUpper(in.Mnemonic)] })
	}
	return found
}

// legPassive reports whether a leg with no coil only tests: contacts,
// compares, a LIMIT, an ONS, an AFI or a NOP. (OSR and OSF write an output
// bit, so they go through split.) Anything else in it does
// something, or is something nautilus has no form for, and a leg ending the
// rung must then be imported (or refuse the rung) rather than be dropped.
func (rt *routine) legPassive(leg []l5x.Term) bool {
	passive := true
	walkTerms(leg, func(in *l5x.Instr) {
		switch m := strings.ToUpper(in.Mnemonic); {
		case m == "XIC", m == "XIO", m == "ONS", m == "NOP", m == "AFI", m == "LIMIT", compareFn[m] != "":
		default:
			passive = false
		}
	})
	return passive
}

// endsInCondition reports whether a leg of legs, or of a branch that ends
// one, ends in a condition: at the rung's right end it drives nothing
// (logix/rail), and the split drops it.
func (rt *routine) endsInCondition(legs [][]l5x.Term) bool {
	for _, leg := range legs {
		if len(leg) == 0 {
			continue
		}
		last := leg[len(leg)-1]
		if last.Instr == nil {
			if rt.endsInCondition(last.Legs) {
				return true
			}
		} else if rt.legPassive(leg[len(leg)-1:]) {
			return true
		}
	}
	return false
}

// firstCoil is the index of the first coil in a leg, or -1.
func firstCoil(leg []l5x.Term) int {
	for i, t := range leg {
		if t.Instr != nil && isCoil(t.Instr) {
			return i
		}
	}
	return -1
}

func allEmpty(legs [][]l5x.Term) bool {
	for _, leg := range legs {
		if len(leg) > 0 {
			return false
		}
	}
	return true
}

func containsBox(parts []string) bool {
	for _, p := range parts {
		if strings.Contains(p, "{ ") {
			return true
		}
	}
	return false
}

// hiddenTag is whether a source-protected routine may name the tag (hidden):
// what the readable routines say of it is not all there is.
func (rt *routine) hiddenTag(name string) bool {
	if f := rt.sc.lookup(name); f != nil && f.tag != nil {
		return rt.im.hidden(f.tag.Scope)
	}
	return rt.im.hidden("")
}

// timerRunBy reports which instruction runs a timer in this routine
// ("TON", "TOF", "RTO"), or "" when none does.
func (rt *routine) timerRunBy(inst string) string {
	found := ""
	for _, pr := range rt.rungs {
		walkTerms(pr.terms, func(in *l5x.Instr) {
			m := strings.ToUpper(in.Mnemonic)
			if (m == "TON" || m == "TOF" || m == "RTO") && len(in.Args) > 0 && strings.EqualFold(in.Args[0], inst) && found == "" {
				found = m
			}
		})
	}
	return found
}

// ioAlias gives a rack point a tag: Local:1:I.Data.3 → Local_1_I_Data_3,
// recorded for the tag file with its alias. The names are chosen once for
// the whole export (planIO), so a point has the same name in any order of
// the rungs and in a one-routine import of the same export.
func (rt *routine) ioAlias(operand string) (string, *refusal) {
	im := rt.im
	if im.ioAliases == nil {
		im.ioAliases = map[string]string{}
	}
	im.planIO()
	key := strings.ToLower(strings.TrimSpace(operand))
	name, ok := im.ioNames[key]
	if !ok {
		// an operand the plan did not read (not a term of a ladder rung):
		// the first name free of everything the plan holds
		im.ioPoints[key] = operand
		im.assignIO([]string{key})
		name = im.ioNames[key]
	}
	im.ioAliases[name] = im.ioPoints[key]
	rt.p.declare(decl{Name: name, Type: ioType(operand), Section: "VAR_EXTERNAL"})
	return name, nil
}

// ioPlainName is the name a rack point would have with nothing in its way.
func ioPlainName(operand string) string {
	return l5x.Ident(strings.NewReplacer(":", "_", ".", "_", "[", "_", "]", "").Replace(operand))
}

// programLogic is the routines of a program that become logic: the ones
// importProgram lowers, a main routine that only calls the others left out.
func programLogic(prog *l5x.Program) []*l5x.Routine {
	var logic []*l5x.Routine
	for _, r := range prog.Routines {
		if r.Type == "FBD" && strings.EqualFold(r.Name, prog.MainRoutineName) {
			if body, err := l5x.ParseFBD(r); err == nil && isDispatcher(body, prog.Routines) {
				continue
			}
		}
		if r.Type == "RLL" || r.Type == "ST" || r.Type == "FBD" {
			logic = append(logic, r)
		}
	}
	return logic
}

// planIO reads every rung of the whole export once: the rack points the
// ladders name (compared without case, the first spelling in sorted order
// is the point's operand) and the programs whose routines name each, then
// chooses every point's alias name before any is given out (assignIO).
// Only a ladder routine of a program names a rack point; an Add-On
// Instruction's routine cannot (its operands are its parameters and
// locals), so a block's locals and parameters never meet an alias.
func (im *importer) planIO() {
	if im.ioNames != nil {
		return
	}
	im.ioNames = map[string]string{}
	im.ioPoints = map[string]string{}
	im.ioGiven = map[string]bool{}
	im.ioProgs = map[string]map[string]bool{}
	if im.file == nil || im.file.Controller == nil {
		return
	}
	for _, prog := range im.file.Controller.Programs {
		for _, r := range programLogic(prog) {
			if r.Type != "RLL" {
				continue
			}
			for _, rg := range r.Rungs {
				terms, err := l5x.ParseRung(rg.Text)
				if err != nil {
					continue
				}
				walkTerms(terms, func(in *l5x.Instr) {
					for _, a := range in.Args {
						a = strings.TrimSpace(a)
						if !strings.Contains(a, ":") || strings.HasPrefix(strings.ToUpper(a), "S:") {
							continue
						}
						k := strings.ToLower(a)
						if prev, ok := im.ioPoints[k]; !ok || a < prev {
							im.ioPoints[k] = a
						}
						if im.ioProgs[k] == nil {
							im.ioProgs[k] = map[string]bool{}
						}
						im.ioProgs[k][prog.Name] = true
					}
				})
			}
		}
	}
	keys := make([]string, 0, len(im.ioPoints))
	for k := range im.ioPoints {
		keys = append(keys, k)
	}
	im.assignIO(keys)
}

// assignIO names the points, in sorted order of their operands. A tag of
// the export that is an alias of the point under its plain name or the
// plain name and _n is the alias (the lowest such one): naut's own write
// adds exactly that, so the next import takes it back. Then a point whose
// plain name is free keeps it, and the others take the first _2, _3 ...
// free of every tag, every point's plain name and every name given. A
// name's use is limited to what can see it: a controller tag, a promoted
// program tag (<Program>_<Tag>), and a tag of a program of one routine
// only where that routine names the point.
func (im *importer) assignIO(keys []string) {
	sort.Strings(keys)
	for _, k := range keys {
		if im.ioNames[k] != "" {
			continue
		}
		plain := strings.ToLower(ioPlainName(im.ioPoints[k]))
		best, bestN := "", 0
		for _, t := range im.ctrl {
			if strings.ToLower(strings.TrimSpace(t.AliasFor)) != k {
				continue
			}
			n := 1
			low := strings.ToLower(l5x.Ident(t.Name))
			if low != plain {
				rest, ok := strings.CutPrefix(low, plain+"_")
				var err error
				if n, err = strconv.Atoi(rest); !ok || err != nil || n < 2 || strconv.Itoa(n) != rest {
					continue
				}
			}
			if im.ioGiven[low] {
				continue
			}
			if best == "" || n < bestN {
				best, bestN = l5x.Ident(t.Name), n
			}
		}
		if best != "" {
			im.ioNames[k] = best
			im.ioGiven[strings.ToLower(best)] = true
			if im.ioClaimed == nil {
				im.ioClaimed = map[string]bool{}
			}
			im.ioClaimed[strings.ToLower(best)] = true
		}
	}
	plains := map[string]bool{}
	for k := range im.ioPoints {
		plains[strings.ToLower(ioPlainName(im.ioPoints[k]))] = true
	}
	// a plain name goes to one point: the first of those that share it
	var later []string
	for _, k := range keys {
		if im.ioNames[k] != "" {
			continue
		}
		plain := ioPlainName(im.ioPoints[k])
		if im.ioTaken(plain, k) || im.ioGiven[strings.ToLower(plain)] {
			later = append(later, k)
			continue
		}
		im.ioNames[k] = plain
		im.ioGiven[strings.ToLower(plain)] = true
	}
	for _, k := range later {
		plain := ioPlainName(im.ioPoints[k])
		name := plain
		for n := 2; im.ioTaken(name, k) || im.ioGiven[strings.ToLower(name)] || plains[strings.ToLower(name)]; n++ {
			name = fmt.Sprintf("%s_%d", plain, n)
		}
		im.ioNames[k] = name
		im.ioGiven[strings.ToLower(name)] = true
		im.proj.note("", -1, "io-alias-renamed", fmt.Sprintf("rack point %s would be the tag %s, which is another tag's name in the export or another rack point's, so the alias is %s; the tag keeps its name", im.ioPoints[k], plain, name))
	}
}

// ioTaken says a name is one the point (by key) cannot have: a controller
// tag, a name a program of several routines gives its tags (promoted), or a
// tag of a program of one routine whose routine names the point.
func (im *importer) ioTaken(name, key string) bool {
	low := strings.ToLower(l5x.Ident(name))
	if _, ok := im.ctrl[low]; ok {
		return true
	}
	if im.file == nil || im.file.Controller == nil {
		return false
	}
	for _, prog := range im.file.Controller.Programs {
		multi := len(programLogic(prog)) > 1
		for _, t := range prog.Tags {
			switch {
			case multi:
				if strings.ToLower(l5x.Ident(prog.Name)+"_"+l5x.Ident(t.Name)) == low {
					return true
				}
			case im.ioProgs[key][prog.Name]:
				if strings.ToLower(l5x.Ident(t.Name)) == low {
					return true
				}
			}
		}
	}
	return false
}

// ioType guesses a rack point's type from its address: a trailing bit
// index is a BOOL, anything else a DINT (an analog channel, a status
// word). The alias tag takes its real type from the module on the
// controller; the guess only has to type-check the program.
func ioType(operand string) string {
	if _, bit := splitBitOperand(operand); bit {
		return "BOOL"
	}
	return "DINT"
}

func splitBitOperand(operand string) (string, bool) {
	i := strings.LastIndex(operand, ".")
	if i < 0 || i == len(operand)-1 {
		return operand, false
	}
	for _, c := range operand[i+1:] {
		if c < '0' || c > '9' {
			return operand, false
		}
	}
	return operand[:i], true
}

// gsv imports GSV(WallClockTime,,LocalDateTime,dest[k]), the controller's
// calendar into seven DINTs, as the runtime's LOCAL_TIME: a call of the
// POU's clock instance, then one assignment copying its outputs into the
// same seven elements (microseconds being MILLISECOND * 1000). The writer
// folds that pair back into the one GSV. Other GSV classes and attributes
// have no nautilus form.
func (rt *routine) gsv(in *l5x.Instr) ([]string, *refusal) {
	if len(in.Args) != 4 || !strings.EqualFold(strings.TrimSpace(in.Args[0]), "WallClockTime") ||
		!strings.EqualFold(strings.TrimSpace(in.Args[2]), "LocalDateTime") {
		return nil, refuse("GSV", "GSV(%s): only WallClockTime LocalDateTime has a nautilus form (LOCAL_TIME)", strings.Join(in.Args, ","))
	}
	m := gsvDestRe.FindStringSubmatch(strings.TrimSpace(in.Args[3]))
	if m == nil {
		return nil, refuse("GSV", "the destination %s is not an array element", in.Args[3])
	}
	dest, err := rt.ref(m[1], "")
	if err != nil {
		return nil, err
	}
	rt.markWritten(m[1])
	k, _ := strconv.Atoi(m[2])
	clk := rt.clockInstance()
	outs := []string{"YEAR", "MONTH", "DAY", "HOUR", "MINUTE", "SECOND", "MILLISECOND * 1000"}
	stmts := make([]string, len(outs))
	for i, o := range outs {
		stmts[i] = fmt.Sprintf("%s[%d] := %s.%s", dest, k+i, clk, o)
	}
	return []string{clk + ":LOCAL_TIME()", "{ " + strings.Join(stmts, "; ") + " }"}, nil
}

var gsvDestRe = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_:.]*)\[(\d+)\]$`)

// clockInstance is the POU's LOCAL_TIME instance, declared on first use;
// every GSV of the wall clock calls the same one.
func (rt *routine) clockInstance() string {
	name := "wallClock"
	for n := 2; rt.sc.lookup(name) != nil; n++ {
		name = fmt.Sprintf("wallClock%d", n)
	}
	rt.p.declare(decl{Name: name, Type: "LOCAL_TIME", Section: "VAR", Comment: l5x.NoteWallClock})
	return name
}

// noForm is the refusal for an instruction nautilus has no form for, naming
// what it would have done where that is knowable: an SSV writes a
// controller object's attribute, which no nautilus program does.
func noForm(in *l5x.Instr) *refusal {
	m := strings.ToUpper(in.Mnemonic)
	if m == "SSV" && len(in.Args) == 4 {
		inst := strings.TrimSpace(in.Args[1])
		if inst == "" {
			inst = "none"
		}
		return refuse(m, "no nautilus form: sets attribute %s of the controller object %s (instance %s) from %s, and a nautilus program does not write controller objects", strings.TrimSpace(in.Args[2]), strings.TrimSpace(in.Args[0]), inst, strings.TrimSpace(in.Args[3]))
	}
	return refuse(m, "no nautilus form")
}

// varIndex is an index that is not a literal: [i], [n+1].
var varIndex = regexp.MustCompile(`\[[^\]]*[^0-9,\]][^\]]*\]`)

// edgeHelper reports whether os, after XIC(x), has the names of the
// writer's edge helper for x (pragma.EdgeHelper). The writer names it from
// the nautilus spelling of x, which a member can differ from (+T1.Q is
// XIC(T1.DN)), so either spelling matches.
func (rt *routine) edgeHelper(os *l5x.Instr, x string) bool {
	osf := strings.EqualFold(os.Mnemonic, "OSF")
	if pragma.EdgeHelper(osf, os.Args[0], os.Args[1], x) {
		return true
	}
	if !pragma.GeneratedEdgeTag(os.Args[0]) {
		return false
	}
	n, err := rt.ref(x, "")
	return err == nil && pragma.EdgeHelper(osf, os.Args[0], os.Args[1], n)
}

// storageShared says why an OSR or OSF's storage bit cannot be carried as
// the coil ( st ): a variable index picks it, it is an Add-On
// Instruction's parameter (every caller writes it), or an instruction other
// than a contact names it (another coil, a MOV or CLR of it or of the tag
// it is a bit of, a second one-shot), under its own name or an alias's,
// here or in another routine that can see it, or a routine that is not
// ladder names it at all. Logix's one-shot reads st, where nautilus's edge
// coil keeps an edge memory of its own, so a second writer would part
// them: the rung keeps its Logix text. "" when st is the one-shot's alone.
func (rt *routine) storageShared(self *l5x.Instr) string {
	if why := indexedStorage(self); why != "" {
		return why
	}
	return rt.namedElsewhere(self, 0, contactsRead, contactsRead)
}

// endsRoutine reports whether rung k has a TND, a nautilus ( RETURN ), at
// any depth: as its last term, or in a branch's leg (the writer writes
// `( Y ) ( RETURN )` after a counter's done bit as XIC(c.DN)[OTE(Y) ,TND() ]).
func (rt *routine) endsRoutine(k int) bool {
	return slices.ContainsFunc(termInstrs(rt.rungs[k].terms), func(in *l5x.Instr) bool { return strings.EqualFold(in.Mnemonic, "TND") })
}

// selfReset is why the RES on rung i of timer t, after its TON, is not the
// one shape nautilus gives back under @logix reset: after, or "" (away is
// the plain reason for any other). The controller resets t at that RES, in
// scan n, and nautilus at the TON call of scan n+1: only t's own done bit,
// which nothing else writes, reads the same at both; and only rungs between
// the TON and the RES see the done bit where the controller shows it.
func (rt *routine) selfReset(i int, f *found, t string, cond []l5x.Term, away string) string {
	if len(cond) != 1 {
		return away
	}
	if x := instrIs(cond[0], "XIC"); x == nil || len(x.Args) != 1 || instKey(x.Args[0]) != instKey(t)+".dn" {
		return away
	}
	j := rt.blockRung(t)
	if f.dims != "" || strings.Contains(t, "[") {
		return fmt.Sprintf("timer %s is an element of an array, which nautilus does not reset after the TON", t)
	}
	if i != j+1 {
		return fmt.Sprintf("the reset of timer %s is not on the rung right after its TON on rung %d, where nautilus would write it", t, rt.rungs[j].rg.Number)
	}
	k := -1
	for n, tm := range rt.rungs[j].terms {
		if in := instrIs(tm, "TON"); in != nil && len(in.Args) > 0 && instKey(in.Args[0]) == instKey(t) {
			k = n
		}
	}
	names := append(rt.aliasNames(baseOf(t)), strings.ToLower(baseOf(t))) // an alias of it is a reader too
	slices.Sort(names)
	names = slices.Compact(names)
	named := func(ins []*l5x.Instr, pure bool) bool {
		for _, in := range ins {
			for _, a := range in.Args {
				if slices.Contains(names, strings.ToLower(baseOf(a))) && !(pure && l5x.PureRead(in)) {
					return true
				}
			}
		}
		return false
	}
	if k < 0 || named(l5x.Instrs(rt.rungs[j].terms[:k]), false) || named(l5x.Instrs(rt.rungs[j].terms[k+1:]), true) {
		return fmt.Sprintf("a rung reads or writes timer %s ahead of its TON on rung %d, in a branch leg, or by more than a read after it, where the controller shows its done bit only between the TON and the RES", t, rt.rungs[j].rg.Number)
	}
	all := 0
	for _, n := range names {
		all += rt.refs[n]
	}
	if all != rt.refsIn(i, names)+rt.refsIn(j, names) {
		return fmt.Sprintf("a rung other than the TON's and its reset reads timer %s, which the controller shows reset there and nautilus not yet", t)
	}
	if rt.sc.routine != nil {
		return rt.namedAway(f, baseOf(t), t)
	}
	return ""
}

// namedAway is why another routine, or a source-protected one that may
// name timer t, makes it no timer to reset after its TON, or "".
func (rt *routine) namedAway(f *found, base, t string) string {
	x := rt.im.aliases()
	tags := x.reach(rt.sc.routine.Owner, base)
	scope := ""
	if f.tag != nil {
		scope = f.tag.Scope
	}
	// A MESSAGE writes its LocalElement, a read as well as a write: it may
	// name t, whichever type it is.
	if scope == "" {
		if m := rt.messageNaming(rt.im.file.Controller.Tags, newTagNames(x.namesIn("", tags))); m != "" {
			return fmt.Sprintf("the message %s may name timer %s", m, t)
		}
	}
	for _, p := range rt.im.file.Controller.Programs {
		if scope != "" && !strings.EqualFold(p.Name, scope) {
			continue
		}
		names := newTagNames(x.namesIn(p.Name, tags))
		for _, r := range p.Routines {
			if r != rt.sc.routine && names.inLower(rt.im.textOf(r)) {
				return fmt.Sprintf("routine %s/%s names timer %s too", p.Name, r.Name, t)
			}
		}
		if m := rt.messageNaming(p.Tags, names); m != "" {
			return fmt.Sprintf("the message %s may name timer %s", m, t)
		}
		if len(p.EncodedRoutines) > 0 {
			return fmt.Sprintf("source-protected routine %s/%s may name timer %s", p.Name, p.EncodedRoutines[0].Name, t)
		}
	}
	if len(rt.im.file.Controller.EncodedPrograms) > 0 && scope == "" {
		return fmt.Sprintf("source-protected program %s may name timer %s", rt.im.file.Controller.EncodedPrograms[0].Name, t)
	}
	return ""
}

// messageNaming is the first MESSAGE tag of list whose LocalElement names
// one of names (or that may: an array of MESSAGE, a UDT with a MESSAGE
// member), or "".
func (rt *routine) messageNaming(list []*l5x.Tag, names tagNames) string {
	for _, tg := range list {
		if tg.Message == nil {
			if rt.im.holdsMessage(tg.DataType, 0) {
				return tg.Name
			}
			continue
		}
		for _, a := range tg.Message {
			// a CIP Generic message has no LocalElement: it reads its
			// SourceTag and writes its reply to its DestinationTag
			switch a.Name.Local {
			case "LocalElement", "DestinationTag", "SourceTag":
				if names.in(a.Value) {
					return tg.Name
				}
			}
		}
	}
	return ""
}

// refsIn is how many operands of rung j name one of names.
func (rt *routine) refsIn(j int, names []string) int {
	n := 0
	walkTerms(rt.rungs[j].terms, func(in *l5x.Instr) {
		for _, a := range in.Args {
			if slices.Contains(names, strings.ToLower(baseOf(a))) {
				n++
			}
		}
	})
	return n
}
