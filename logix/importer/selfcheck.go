package importer

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/fbcatalog"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/diff"
	"github.com/joyautomation/nautilus/logix/writer"
)

// The import's self-check. Once every file is lowered and compiles, each
// ladder routine's file, a program's or an Add-On Instruction's, is written
// back through the Logix writer, and what it makes is compared with the
// routine's rungs in the export (writtenBack): each rung the import carried,
// in order, must come back as the same rungs by logix/diff's rung rules,
// with the respellings the import itself makes (respell) and the one split
// the writer is known to make (splitBack). A rung that comes back changed
// is refused, as a rung that does not compile is (net.go): the export is
// lowered again with it kept as Logix text, which the writer sends back
// unchanged, or, where it cannot be, as a comment, and the routine is not
// complete. The check runs at most selfCheckPasses times: what the last
// check found is refused all the same, and its routine is not complete.
// A routine the writer refuses or fails on is not complete either.
//
// ST and FBD routines are not checked.

const selfCheckPasses = 3

// finding is why the self-check marked a ladder routine not complete; text
// is what its note carries beyond that (a panic's value).
type finding struct {
	why, text string
	// final: lowering the routine again would not change what the writer
	// makes of it (the writer refuses it or fails, or the rung that comes
	// back changed is not ladder already). It is not checked again.
	final bool
	// quiet: a note only, the routine as complete as it was (a refusal
	// of declarations every write repeats; one of a block nothing uses,
	// whose definition the write sends as the controller has it).
	quiet bool
}

// The seam: what the Logix writer makes of a ladder routine's file, and of
// every ladder Add-On Instruction's in one pass. Variables, so a test can
// make the writer fail.
var (
	writeRoutine = writer.WrittenRungs
	writeBlocks  = writer.BlockRungs
)

// writerPanic is a panic of the writer, recovered at the seam.
type writerPanic struct{ v any }

func (e writerPanic) Error() string { return fmt.Sprintf("the writer panicked: %v", e.v) }

// guarded is write's result, a panic in it an error.
func guarded(write func() writer.BlockWrite) (w writer.BlockWrite) {
	defer func() {
		if v := recover(); v != nil {
			w = writer.BlockWrite{Err: writerPanic{v}}
		}
	}()
	return write()
}

// selfCheck writes every ladder file back and compares it with its
// routine: the rungs that come back changed, each refused, and the
// routines it marks not complete, each with why.
func (im *importer) selfCheck() (map[rungAt]*refusal, map[*l5x.Routine]*finding) {
	bad, found := map[rungAt]*refusal{}, map[*l5x.Routine]*finding{}
	set := im.librarySet()
	im.unusedBlocks = map[string]bool{}
	carried, _ := im.carriedDefinitions(im.selected)
	for _, d := range carried {
		if d.AOI {
			im.unusedBlocks[strings.ToLower(d.Name)] = true
		}
	}
	var blocks []*pou
	for _, l := range im.ladders {
		p := l.p
		if p.src == nil || im.forced[p.src] != nil && im.forced[p.src].final {
			continue
		}
		if p.kind == "FUNCTION_BLOCK" {
			blocks = append(blocks, p)
			continue
		}
		src := string(im.proj.Files[l.path])
		libs := sourcesOf(set.named(namesIn(fbcatalog.StripComments(src))))
		own := im.ownTags(p)
		w := guarded(func() writer.BlockWrite {
			rungs, diags, err := writeRoutine(src, "", p.sc.promoted, own, libs...)
			return writer.BlockWrite{Rungs: rungs, Diags: diags, Err: err}
		})
		im.judgeGuarded(p, w, bad, found)
	}
	if len(blocks) == 0 {
		return bad, found
	}
	libs := sourcesOf(set.all)
	names := make([]string, len(blocks))
	for i, p := range blocks {
		names[i] = p.name
	}
	var all map[string]writer.BlockWrite
	if w := guarded(func() writer.BlockWrite { all = writeBlocks(names, libs...); return writer.BlockWrite{} }); w.Err != nil {
		all = nil // a panic: each block is written alone, so it marks its own
	}
	for _, p := range blocks {
		w, ok := all[p.name]
		if !ok {
			w = guarded(func() writer.BlockWrite {
				rungs, diags, err := writeRoutine("", p.name, "", nil, libs...)
				return writer.BlockWrite{Rungs: rungs, Diags: diags, Err: err}
			})
		}
		im.judgeGuarded(p, w, bad, found)
	}
	return bad, found
}

// judge is judgeWritten; a variable, so a test can make the check fail.
var judge = (*importer).judgeWritten

// judgeGuarded is judge, a panic of the check's own code a finding that
// marks p alone, its value in the note: the check never breaks an import.
func (im *importer) judgeGuarded(p *pou, w writer.BlockWrite, bad map[rungAt]*refusal, found map[*l5x.Routine]*finding) {
	defer func() {
		v := recover()
		if v == nil {
			return
		}
		for r := range bad {
			if r.routine == p.src {
				delete(bad, r)
			}
		}
		found[p.src] = &finding{why: fmt.Sprintf("the self-check could not check this routine: %v", v), text: fmt.Sprintf("panic: %v", v), final: true}
	}()
	judge(im, p, w, bad, found)
}

// ownTags is the tags of the split program p's routine is one of that its
// rungs name (programTags), for the writer to give their names back.
func (im *importer) ownTags(p *pou) map[string]writer.ProgramTag {
	if p.sc.promoted == "" {
		return nil
	}
	rt := &routine{im: im, sc: p.sc}
	own := map[string]writer.ProgramTag{}
	for _, rg := range p.src.Rungs {
		maps.Copy(own, rt.programTags(rg.Text))
	}
	return own
}

// judgeWritten judges what the writer made of p, w: a failure, or a
// refusal of a rung, marks a complete routine not complete; a refusal of
// declarations alone the writer gives at every write: it is noted, and the
// rungs it made, if any, are judged. A rung that comes
// back changed is refused: kept as its Logix text, the routine as it was.
func (im *importer) judgeWritten(p *pou, w writer.BlockWrite, bad map[rungAt]*refusal, found map[*l5x.Routine]*finding) {
	why, text := "", ""
	switch {
	case w.Err != nil:
		why = "the writer could not write this routine: " + w.Err.Error()
		var pe writerPanic
		if errors.As(w.Err, &pe) {
			text = fmt.Sprintf("panic: %v", pe.v)
		}
	case len(w.Diags) > 0:
		d := w.Diags[0]
		for _, e := range w.Diags {
			if e.Rung != "" {
				d = e
				break
			}
		}
		switch {
		case blockOwn(d, p.name):
			return // the block's own trouble, as with a library that does not parse (net.go)
		case d.Rung == "" && len(w.Rungs) > 0:
			// a declaration's refusal, the writer's at every write: noted
			// (for a routine the import left incomplete, the header says
			// more), and the rungs it made are judged as ever
			if p.complete {
				found[p.src] = &finding{why: fmt.Sprintf("the writer refuses this routine's declarations at every write: %s [%s]; its rungs are checked", d.Message, d.Rule), quiet: true}
			}
		case d.Rung == "":
			// so, where the writer makes no rung until the declaration is
			// rewritten: nothing to judge, and the note says so
			if p.complete {
				found[p.src] = &finding{why: fmt.Sprintf("the writer refuses this routine's declarations at every write: %s [%s]; it makes no rungs of it until then, so its rungs are not checked", d.Message, d.Rule), final: true, quiet: true}
			}
			return
		default:
			why = fmt.Sprintf("the writer refuses this routine: %s [%s]", d.Message, d.Rule)
		}
	}
	if why != "" {
		switch {
		case p.complete && p.kind == "FUNCTION_BLOCK" && im.unusedBlocks[strings.ToLower(p.name)]:
			// nothing uses the block: a write sends its definition as the
			// controller has it, and refuses this source if it comes into use
			found[p.src] = &finding{why: why + "; nothing uses the block, so a write sends it as the controller has it, and its rungs are not checked", text: text, final: true, quiet: true}
		case p.complete: // one the import left incomplete the writer refuses anyway
			found[p.src] = &finding{why: why, text: text, final: true}
		}
		return
	}
	rt := &routine{im: im, sc: p.sc, src: p.src}
	var whole []string // what marks the routine: a rung the next lowering keeps no other way
	for _, b := range rt.writtenBack(p, w.Rungs) {
		r := rungAt{p.src, b.at}
		if _, notLadder := p.notLadder[b.at]; b.at < 0 || notLadder || im.refused[r] != nil {
			whole = append(whole, b.why)
			continue
		}
		bad[r] = refuse("self-check", "%s", b.why)
	}
	if len(whole) > 0 {
		found[p.src] = &finding{why: strings.Join(whole, "; "), final: true}
	}
}

// blockOwn reports a refusal of the writer's that is another block's own,
// not the routine's: logix/function-block naming a block other than name
// (block Pulser: FUNCTION_BLOCK Pulser: line 35: …).
func blockOwn(d writer.Diag, name string) bool {
	rest, ok := strings.CutPrefix(d.Message, "block ")
	if d.Rule != "logix/function-block" || !ok {
		return false
	}
	if i := strings.IndexAny(rest, ": "); i >= 0 {
		rest = rest[:i]
	}
	return !strings.EqualFold(rest, name)
}

// checkRung is a rung as the self-check compares it: respelled, its terms
// and its text.
type checkRung struct {
	at    int // the source rung's index; for a written rung, the source rung it came from, -1 for none
	terms []l5x.Term
	text  string // terms respelled (speller), as neutral text
	raw   string // a written rung's text as the writer wrote it
}

var sourceRungRe = regexp.MustCompile(`^r(\d+)`)

// blame is a source rung that does not come back as the export has it,
// and why; at is -1 when no source rung can be named (a routine with none
// the writer could write).
type blame struct {
	at  int
	why string
}

// writtenBack compares the rungs the writer made of p, written, with the
// routine's rungs the import did not keep as comments, in order: every
// source rung that does not come back the same, and why. Each source rung
// comes back as one written rung that is the same, or as the writer's
// split of it (peelBack). After one that comes back changed, the
// comparison goes on past what the writer made of it, so one check finds
// every such rung and the pass limit bounds only what keeping one changes
// in another; after one the writer writes elsewhere, it stops there.
func (rt *routine) writtenBack(p *pou, written []writer.WrittenRung) []blame {
	sp := rt.newSpeller(p.src)
	byNumber := map[int]int{}
	var src []checkRung
	for i, rg := range p.src.Rungs {
		byNumber[rg.Number] = i
		if kept, ok := p.notLadder[i]; ok && !kept {
			continue // a comment: the writer writes nothing for it
		}
		terms, err := l5x.ParseRung(rg.Text)
		if err != nil {
			continue // kept as a comment ("parse")
		}
		src = append(src, newCheckRung(i, sp.respell(terms)))
	}
	out := make([]checkRung, len(written))
	for k, w := range written {
		at := -1
		if m := sourceRungRe.FindStringSubmatch(w.Source); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil {
				if i, ok := byNumber[n]; ok {
					at = i
				}
			}
		}
		terms, err := l5x.ParseRung(w.Text + ";")
		if err != nil {
			out[k] = checkRung{at: at, text: w.Text, raw: w.Text}
			continue
		}
		out[k] = newCheckRung(at, sp.respell(terms))
		out[k].raw = w.Text
	}
	number := func(i int) int { return p.src.Rungs[i].Number }
	var blames []blame
	blamed := map[int]bool{}
	add := func(at int, why string) {
		blamed[at] = true
		blames = append(blames, blame{at, why})
	}
	s, w := 0, 0
	for s < len(src) && w < len(out) {
		if at := out[w].at; at >= 0 && blamed[at] {
			w++ // the writer's form of a rung already found, written elsewhere
			continue
		}
		if sameRung(src[s].text, out[w].text) {
			s, w = s+1, w+1
			continue
		}
		if k := rt.peelBack(src[s].terms, out[w:]); k > 0 {
			s, w = s+1, w+k
			continue
		}
		here := src[s].at
		switch at := out[w].at; {
		case at >= 0 && at != here:
			// the writer writes another rung where this one stood: this one
			// is written elsewhere, or not at all, and what follows may hold
			// it, so nothing past it is judged until it is kept (the next check)
			add(here, fmt.Sprintf("rung %d does not come back where it stood: the Logix writer writes rung %d there, as %s", number(here), number(at), out[w].raw))
			return blames
		case at < 0:
			add(here, fmt.Sprintf("rung %d comes back as %s", number(here), out[w].raw))
			w++
		default:
			add(here, fmt.Sprintf("rung %d comes back as %s", number(here), out[w].raw))
			for w < len(out) && out[w].at == here {
				w++ // the rest of what the writer made of it
			}
		}
		s++
	}
	for ; s < len(src); s++ {
		if !blamed[src[s].at] {
			add(src[s].at, fmt.Sprintf("rung %d does not come back from the Logix writer", number(src[s].at)))
		}
	}
	for ; w < len(out); w++ {
		at := out[w].at
		if at >= 0 && blamed[at] {
			continue
		}
		if at < 0 && len(src) > 0 {
			at = src[len(src)-1].at
		}
		blames = append(blames, blame{at, fmt.Sprintf("the Logix writer writes %s after the last rung", out[w].raw)})
		break
	}
	return blames
}

func newCheckRung(at int, terms []l5x.Term) checkRung {
	return checkRung{at: at, terms: terms, text: termsText(terms)}
}

// sameRung: the two texts are SAME or EQUIVALENT-TEXT by logix/diff's rung
// rules.
func sameRung(a, b string) bool {
	v, _ := diff.CompareRungText(a, b)
	return v < diff.Changed
}

// termsText is terms as neutral text, with no ';'; an empty rung is NOP(),
// as the writer writes it.
func termsText(terms []l5x.Term) string {
	if len(terms) == 0 {
		return "NOP()"
	}
	var b strings.Builder
	var write func([]l5x.Term)
	write = func(ts []l5x.Term) {
		for _, t := range ts {
			if !t.Branch() {
				b.WriteString(t.Instr.String())
				continue
			}
			b.WriteString("[")
			for i, leg := range t.Legs {
				if i > 0 {
					b.WriteString(",")
				}
				write(leg)
			}
			b.WriteString("]")
		}
	}
	write(terms)
	return b.String()
}

// speller makes the import's own respellings of a routine's rungs, which
// change no behaviour, the one way on both sides (respell):
//   - a legacy mnemonic its newer name (legacyName);
//   - a timer's or counter's preset and accumulator in its instruction
//     "?" (the import carries them as the tag's values: TON(t,10000,0) comes
//     back TON(t,?,?));
//   - XIC(t.TT) the two contacts XIC(t.EN)XIO(t.DN), and XIO(t.TT) the
//     branch [XIO(t.EN),XIC(t.DN)], for a timer in tt: TT is EN and not DN
//     for a TON or an RTO, not for a TOF, and not for a timer a rung writes
//     the bits of itself (ttUnsafe);
//   - CMP of one comparison of two plain operands of one type, or of a tag
//     and a literal of its kind, the compare instruction: CMP(n >= 10) is
//     GE(n,10);
//   - a whole one-dimension array as a COP's or CPS's source or destination
//     its element 0, where the copy starts;
//   - an en_ helper of enHelpers, and on the written side one the writer
//     made (no name of the export's), "en_?": the writer names the helper
//     after its own rung;
//   - a rack point the logic names directly the alias tag the import made
//     for it, whose target is exactly that rack point;
//   - at the end of the rung, what only reads (XIC, XIO, a compare of plain
//     operands, AFI, NOP) with nothing after it, left out; a branch there
//     without its legs that only read, and with one leg left, that leg in
//     series: each leg gets the rung's power, and nothing reads what the
//     branch passes on.
type speller struct {
	tt      map[string]bool
	en      map[string]bool             // en_ helpers written under the writer's name (enHelpers)
	uses    func(string) int            // how often the export names a name (usesFor): an en_ name it never names is the writer's
	typeOf  func(operand string) string // nautilus type, "" when not known
	oneDim  func(tag string) bool
	ioAlias map[string]string // rack point -> its alias tag
}

// legacyName is the instructions the import gives another Logix name to:
// the writer writes the newer one back.
var legacyName = map[string]string{"MOV": "MOVE", "EQU": "EQ", "NEQ": "NE", "LES": "LT", "LEQ": "LE", "GRT": "GT", "GEQ": "GE"}

var (
	// cmpRe is a CMP of one comparison: two operands and the operator.
	cmpRe     = regexp.MustCompile(`^\s*(\S+?)\s*(>=|<=|<>|=|>|<)\s*(\S+?)\s*$`)
	cmpName   = map[string]string{">=": "GE", "<=": "LE", "<>": "NE", "=": "EQ", ">": "GT", "<": "LT"}
	plainRe   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\[[0-9]+\])?(\.[A-Za-z_][A-Za-z0-9_]*(\[[0-9]+\])?|\.[0-9]+)*$`)
	integerRe = regexp.MustCompile(`^[+-]?[0-9]+$`)
	realRe    = regexp.MustCompile(`^[+-]?[0-9]+\.[0-9]*([eE][+-]?[0-9]+)?$`)
)

var integerType = map[string]bool{"SINT": true, "INT": true, "DINT": true, "LINT": true, "USINT": true, "UINT": true, "UDINT": true, "ULINT": true}

func isRealType(t string) bool { return t == "REAL" || t == "LREAL" }

// cmp is CMP's expression as the compare instruction the import made of
// it, nil when it is not one comparison of that kind.
func (sp *speller) cmp(expr string) *l5x.Instr {
	e := strings.TrimSpace(expr)
	for strings.HasPrefix(e, "(") && strings.HasSuffix(e, ")") && balanced(e[1:len(e)-1]) {
		e = strings.TrimSpace(e[1 : len(e)-1])
	}
	m := cmpRe.FindStringSubmatch(e)
	if m == nil || sp.typeOf == nil || !sp.sameKind(m[1], m[3]) {
		return nil
	}
	return &l5x.Instr{Mnemonic: cmpName[m[2]], Args: []string{m[1], m[3]}}
}

// balanced reports text whose parentheses all close within it.
func balanced(s string) bool {
	depth := 0
	for _, c := range s {
		switch c {
		case '(':
			depth++
		case ')':
			if depth--; depth < 0 {
				return false
			}
		}
	}
	return depth == 0
}

// sameKind: a and b are two plain tags of one integer or REAL type, or a
// tag and a literal of its kind (an integer with an integer, a REAL with a
// REAL or an integer).
func (sp *speller) sameKind(a, b string) bool {
	lit := func(s string) string {
		switch {
		case integerRe.MatchString(s):
			return "integer"
		case realRe.MatchString(s):
			return "real"
		}
		return ""
	}
	la, lb := lit(a), lit(b)
	switch {
	case la == "" && lb == "":
		if !plainRe.MatchString(a) || !plainRe.MatchString(b) {
			return false
		}
		ta, tb := sp.typeOf(a), sp.typeOf(b)
		return ta != "" && ta == tb && (integerType[ta] || isRealType(ta))
	case la != "" && lb != "":
		return false
	}
	tag, l := a, lb
	if la != "" {
		tag, l = b, la
	}
	if !plainRe.MatchString(tag) {
		return false
	}
	t := sp.typeOf(tag)
	return integerType[t] && l == "integer" || isRealType(t)
}

// pureReadElem reports an instruction that only reads, for the end of a
// rung: XIC, XIO, a compare of plain operands or literals, AFI, NOP.
func pureReadElem(in *l5x.Instr) bool {
	switch strings.ToUpper(in.Mnemonic) {
	case "XIC", "XIO", "AFI", "NOP":
		return true
	case "EQ", "NE", "LT", "LE", "GT", "GE", "LIMIT", "LIM":
		for _, a := range in.Args {
			a = strings.TrimSpace(a)
			if !plainRe.MatchString(a) && !integerRe.MatchString(a) && !realRe.MatchString(a) {
				return false
			}
		}
		return true
	}
	return false
}

// readsOnly reports terms that only read (pureReadElem), an empty leg too.
func readsOnly(terms []l5x.Term) bool {
	for _, t := range terms {
		if t.Branch() {
			for _, leg := range t.Legs {
				if !readsOnly(leg) {
					return false
				}
			}
		} else if !pureReadElem(t.Instr) {
			return false
		}
	}
	return true
}

// respell is terms with the speller's respellings.
func (sp *speller) respell(terms []l5x.Term) []l5x.Term {
	var walk func([]l5x.Term) []l5x.Term
	walk = func(ts []l5x.Term) []l5x.Term {
		var out []l5x.Term
		for _, t := range ts {
			if t.Branch() {
				legs := make([][]l5x.Term, len(t.Legs))
				for i, leg := range t.Legs {
					legs[i] = walk(leg)
				}
				out = append(out, l5x.Term{Legs: legs})
				continue
			}
			in := &l5x.Instr{Mnemonic: strings.ToUpper(t.Instr.Mnemonic), Args: slices.Clone(t.Instr.Args)}
			if n, ok := legacyName[in.Mnemonic]; ok {
				in.Mnemonic = n
			}
			for i, a := range in.Args {
				a = strings.TrimSpace(a)
				if x, ok := sp.ioAlias[a]; ok {
					in.Args[i] = x
				}
				if sp.en != nil && genEn.MatchString(a) && (sp.en[strings.ToLower(a)] || sp.uses(a) == 0) {
					in.Args[i] = "en_?"
				}
			}
			switch in.Mnemonic {
			case "TON", "TOF", "RTO", "CTU", "CTD":
				if len(in.Args) == 3 {
					in.Args[1], in.Args[2] = "?", "?"
				}
			case "CMP":
				if len(in.Args) == 1 {
					if c := sp.cmp(in.Args[0]); c != nil {
						in = c
					}
				}
			case "COP", "CPS":
				for i := 0; i < 2 && i < len(in.Args); i++ {
					if a := strings.TrimSpace(in.Args[i]); sp.oneDim != nil && sp.oneDim(a) {
						in.Args[i] = a + "[0]"
					}
				}
			case "XIC", "XIO":
				if len(in.Args) == 1 {
					a := strings.TrimSpace(in.Args[0])
					if base, ok := strings.CutSuffix(strings.ToUpper(a), ".TT"); ok && sp.tt[strings.ToLower(baseOf(base))] {
						t := a[:len(base)]
						en := l5x.Term{Instr: &l5x.Instr{Mnemonic: "XIC", Args: []string{t + ".EN"}}}
						dn := l5x.Term{Instr: &l5x.Instr{Mnemonic: "XIO", Args: []string{t + ".DN"}}}
						if in.Mnemonic == "XIC" {
							out = append(out, en, dn)
						} else {
							en.Instr.Mnemonic, dn.Instr.Mnemonic = "XIO", "XIC"
							out = append(out, l5x.Term{Legs: [][]l5x.Term{{en}, {dn}}})
						}
						continue
					}
				}
			}
			out = append(out, l5x.Term{Instr: in})
		}
		return out
	}
	return trimTail(walk(terms))
}

// newSpeller is the speller of r, the routine rt lowered.
func (rt *routine) newSpeller(r *l5x.Routine) *speller {
	sp := &speller{tt: ttTimers(r, rt.im.ttUnsafe()), ioAlias: map[string]string{}, en: rt.enHelpers(r), uses: rt.im.usesFor(r)}
	for name, operand := range rt.im.ioAliases {
		sp.ioAlias[operand] = name
	}
	if rt.sc != nil {
		sp.typeOf = rt.operandType
		sp.oneDim = func(tag string) bool {
			if !plainRe.MatchString(tag) || strings.ContainsAny(tag, ".[") {
				return false
			}
			f := rt.sc.lookup(tag)
			return f != nil && f.dims != "" && !strings.ContainsAny(f.dims, ", ")
		}
	}
	return sp
}

// enHelpers are the en_ helpers of r the self-check lets the writer name
// anew, lower-cased: a rung C OTE(h) right ahead of a rung whose first
// instruction is an Add-On Instruction's call that takes h, where nothing
// else in the export names h (the rung and the call are its only two
// mentions in its scope: usesFor) and nothing in r jumps or turns a zone of rungs off,
// so the helper is written each scan right before the call reads it. The
// writer writes the helper for the call under its own name for the rung;
// one with any other use keeps its name, and the rung is marked. (An HMI
// reading the old name cannot be seen from the export.)
func (rt *routine) enHelpers(r *l5x.Routine) map[string]bool {
	var terms [][]l5x.Term
	for _, rg := range r.Rungs {
		t, _ := l5x.ParseRung(rg.Text)
		terms = append(terms, t)
		if jumpRe.MatchString(rg.Text) {
			return nil
		}
	}
	uses := rt.im.usesFor(r)
	out := map[string]bool{}
	for i := 0; i+1 < len(terms); i++ {
		t, next := terms[i], terms[i+1]
		if len(t) < 2 || len(next) == 0 {
			continue
		}
		ote := instrIs(t[len(t)-1], "OTE")
		if ote == nil || len(ote.Args) != 1 || !genEn.MatchString(ote.Args[0]) {
			continue
		}
		call := next[0].Instr
		if call == nil || rt.im.aois[strings.ToLower(call.Mnemonic)] == nil {
			continue
		}
		h := strings.ToLower(ote.Args[0])
		takes := 0
		for _, a := range call.Args {
			if strings.EqualFold(strings.TrimSpace(a), h) {
				takes++
			}
		}
		if takes == 1 && uses(h) == 2 {
			out[h] = true
		}
	}
	return out
}

// nameCounts are the names the export's logic names, lower-cased, by
// scope: each program's (its routines' rungs and text, FBD and SFC XML
// included, and its tags' alias targets), each Add-On Instruction's, and
// the controller tags' alias targets.
type nameCounts struct {
	prog     map[*l5x.Program]map[string]int
	progTags map[*l5x.Program]map[string]bool
	aoi      map[*l5x.AddOnInstruction]map[string]int
	ctrl     map[string]int
	ofProg   map[*l5x.Routine]*l5x.Program
	ofAOI    map[*l5x.Routine]*l5x.AddOnInstruction
}

// nameUses counts the export's names once (nameCounts).
func (im *importer) nameUses() *nameCounts {
	if im.nameUse != nil {
		return im.nameUse
	}
	n := &nameCounts{prog: map[*l5x.Program]map[string]int{}, progTags: map[*l5x.Program]map[string]bool{}, aoi: map[*l5x.AddOnInstruction]map[string]int{},
		ctrl: map[string]int{}, ofProg: map[*l5x.Routine]*l5x.Program{}, ofAOI: map[*l5x.Routine]*l5x.AddOnInstruction{}}
	im.nameUse = n
	count := func(into map[string]int, text string) {
		for _, id := range nameRe.FindAllString(text, -1) {
			into[strings.ToLower(id)]++
		}
	}
	routines := func(into map[string]int, rs []*l5x.Routine) {
		for _, r := range rs {
			for _, rg := range r.Rungs {
				count(into, rg.Text)
			}
			count(into, r.Text)
			if r.Type != "RLL" && r.Type != "ST" { // FBD, SFC: their XML names them
				count(into, string(r.Raw))
			}
		}
	}
	c := im.file.Controller
	if c == nil {
		return n
	}
	for _, t := range c.Tags {
		count(n.ctrl, t.AliasFor)
	}
	for _, p := range c.Programs {
		into, own := map[string]int{}, map[string]bool{}
		for _, t := range p.Tags {
			own[strings.ToLower(t.Name)] = true
			count(into, t.AliasFor)
		}
		routines(into, p.Routines)
		for _, r := range p.Routines {
			n.ofProg[r] = p
		}
		n.prog[p], n.progTags[p] = into, own
	}
	for _, a := range c.AOIs {
		into := map[string]int{}
		for _, t := range a.LocalTags {
			count(into, t.AliasFor)
		}
		routines(into, a.Routines)
		for _, r := range a.Routines {
			n.ofAOI[r] = a
		}
		n.aoi[a] = into
	}
	return n
}

// usesFor is how many times the export names h as routine r sees it: in
// r's Add-On Instruction, for one of its routines; in r's program, for a
// tag of that program; otherwise as the controller's tag, in every program
// that has no tag of its own so named, and every Add-On Instruction.
func (im *importer) usesFor(r *l5x.Routine) func(h string) int {
	n := im.nameUses()
	return func(h string) int {
		h = strings.ToLower(h)
		if a := n.ofAOI[r]; a != nil {
			return n.aoi[a][h]
		}
		if p := n.ofProg[r]; p != nil && n.progTags[p][h] {
			return n.prog[p][h]
		}
		uses := n.ctrl[h]
		for p, c := range n.prog {
			if !n.progTags[p][h] {
				uses += c[h]
			}
		}
		for _, c := range n.aoi {
			uses += c[h]
		}
		return uses
	}
}

// jumpRe is an instruction that skips rungs or ends the routine early.
var jumpRe = regexp.MustCompile(`\b(JMP|LBL|MCR|TND|RET)\(`)

// nameRe is a name in logic or an alias's target.
var nameRe = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)

// ttTimers are the timers the routine runs with a TON or an RTO that are
// not in unsafe (ttUnsafe), lower-cased: their TT is EN and not DN.
func ttTimers(r *l5x.Routine, unsafe map[string]bool) map[string]bool {
	run := map[string]bool{}
	for _, rg := range r.Rungs {
		terms, err := l5x.ParseRung(rg.Text)
		if err != nil {
			continue
		}
		walkTerms(terms, func(in *l5x.Instr) {
			if len(in.Args) == 0 {
				return
			}
			base := strings.ToLower(baseOf(strings.TrimSpace(in.Args[0])))
			if m := strings.ToUpper(in.Mnemonic); (m == "TON" || m == "RTO") && !unsafe[base] {
				run[base] = true
			}
		})
	}
	return run
}

// ttUnsafe are the timers whose TT the import's lowering (EN and not DN)
// may not hold for, lower-cased: one a TOF runs anywhere in the export, in
// a program's ladder or an Add-On Instruction's; one whose EN, TT or DN,
// or the whole timer, a rung writes itself (a coil, a box's destination, a
// one-shot's bit), also through an alias; and one whose status bits or
// whole self a structured text, function block diagram or chart names at
// all (a read is not told from a write there).
func (im *importer) ttUnsafe() map[string]bool {
	if im.ttBad != nil {
		return im.ttBad
	}
	im.ttBad = map[string]bool{}
	ctrlAlias := map[string]string{}
	c := im.file.Controller
	if c != nil {
		for _, t := range c.Tags {
			if a := strings.TrimSpace(t.AliasFor); a != "" {
				ctrlAlias[strings.ToLower(t.Name)] = a
			}
		}
	}
	mark := func(d string, alias map[string]string) {
		d = strings.TrimSpace(d)
		for range 8 { // an alias of an alias
			base := baseOf(d)
			a, ok := alias[strings.ToLower(base)]
			if !ok {
				a, ok = ctrlAlias[strings.ToLower(base)]
			}
			if !ok {
				break
			}
			d = a + d[len(base):]
		}
		if t := timerOf(d); t != "" {
			im.ttBad[t] = true
		}
	}
	visit := func(r *l5x.Routine, alias map[string]string) {
		if r.Type != "RLL" {
			text := r.Text
			if r.Type != "ST" {
				text = string(r.Raw)
			}
			for _, m := range namedRe.FindAllString(text, -1) {
				mark(m, alias)
			}
			return
		}
		for _, rg := range r.Rungs {
			terms, err := l5x.ParseRung(rg.Text)
			if err != nil {
				continue
			}
			walkTerms(terms, func(in *l5x.Instr) {
				m := strings.ToUpper(in.Mnemonic)
				var dests []string
				switch {
				case m == "TOF" && len(in.Args) > 0:
					im.ttBad[strings.ToLower(baseOf(strings.TrimSpace(in.Args[0])))] = true
				case boxDest(in) != "":
					dests = append(dests, boxDest(in))
				case (isCoil(in) || m == "ONS") && len(in.Args) == 1:
					dests = append(dests, in.Args[0])
				case (m == "OSR" || m == "OSF") && len(in.Args) == 2:
					dests = append(dests, in.Args...)
				case m == "FLL" && len(in.Args) > 1:
					dests = append(dests, in.Args[1])
				}
				for _, d := range dests {
					mark(d, alias)
				}
			})
		}
	}
	if c != nil {
		for _, p := range c.Programs {
			alias := map[string]string{}
			for _, t := range p.Tags {
				if a := strings.TrimSpace(t.AliasFor); a != "" {
					alias[strings.ToLower(t.Name)] = a
				}
			}
			for _, r := range p.Routines {
				visit(r, alias)
			}
		}
		for _, a := range c.AOIs {
			for _, r := range a.Routines {
				visit(r, nil)
			}
		}
	}
	return im.ttBad
}

// namedRe is a tag a text names, with its index and one member: t, t[i],
// t.DN.
var namedRe = regexp.MustCompile(`[A-Za-z_]\w*(?:\[[^\]]*\])?(?:\.[A-Za-z_]\w*)?`)

// timerOf is the tag a write onto d may be a timer's bits of, lower-cased:
// t for t, t[i], t.EN, t.TT or t.DN; "" for any other member.
func timerOf(d string) string {
	d = strings.TrimSpace(d)
	base := baseOf(d)
	rest := strings.ToUpper(d[len(base):])
	if i := strings.LastIndexByte(rest, ']'); strings.HasPrefix(rest, "[") && i >= 0 {
		rest = rest[i+1:]
	}
	switch rest {
	case "", ".EN", ".TT", ".DN":
		return strings.ToLower(base)
	}
	return ""
}

// passOn are the instructions that hand the rung condition on unchanged:
// a rung may be written with one taken out ahead of it (peelBack). Never an
// Add-On Instruction's call (its EnableOut may differ), a one-shot or a
// compare.
var passOn = map[string]bool{
	"OTE": true, "OTL": true, "OTU": true, "TON": true, "TOF": true, "RTO": true, "CTU": true, "CTD": true, "RES": true,
	"MOVE": true, "COP": true, "CPS": true, "FLL": true, "CLR": true, "CPT": true,
	"ADD": true, "SUB": true, "MUL": true, "DIV": true, "MOD": true, "NEG": true, "ABS": true, "SQR": true, "SQRT": true,
	"AND": true, "OR": true, "XOR": true, "NOT": true, "BAND": true, "BOR": true, "BXOR": true, "BNOT": true, "BTD": true, "SWPB": true,
}

// flow are the instructions that run other logic or change what runs
// next: never taken out of their place.
var flow = map[string]bool{"JSR": true, "JXR": true, "SFR": true, "SFP": true, "FOR": true, "BRK": true, "RET": true, "JMP": true, "LBL": true, "TND": true, "MCR": true, "UID": true, "UIE": true, "EVENT": true, "EOT": true}

// peel is one run of instructions that pass the condition on, taken out of
// a rung: path is the conditions on the way to it, rest the rung without
// it, ahead every instruction before it in the rung.
type peel struct {
	run, path, rest []l5x.Term
	ahead           []*l5x.Instr
	seal            bool // the rest re-reads the whole path (peels)
}

// peels calls emit with every peel of series: each run of instructions in
// passOn one after the other in it, or in a leg of a branch in it, and at
// its end (tail: nothing after it reads what it passes on, as at the end
// of the rung) a run that ends in any instruction. path and ahead are what
// comes before series in the rung; top says series is the rung itself.
// seal says the path re-read by the rest of the rung is the run's whole
// path (sealIn): true for the rung, and in a leg only for a run at the
// leg's head in a leg the same holds for.
func peels(series, path []l5x.Term, ahead []*l5x.Instr, top, tail, seal bool, emit func(peel)) {
	for i, t := range series {
		before := slices.Concat(path, series[:i])
		sealHere := seal && (top || i == 0)
		if t.Branch() {
			for li, leg := range t.Legs {
				legAhead := slices.Concat(ahead, termInstrs(series[:i]), legInstrs(t.Legs[:li]))
				peels(leg, before, legAhead, false, tail && i == len(series)-1, sealHere, func(p peel) {
					legs := slices.Clone(t.Legs)
					legs[li] = p.rest
					p.rest = slices.Concat(series[:i], []l5x.Term{{Legs: legs}}, series[i+1:])
					emit(p)
				})
			}
			continue
		}
		for j := i; j < len(series) && !series[j].Branch(); j++ {
			last := tail && j == len(series)-1
			m := strings.ToUpper(series[j].Instr.Mnemonic)
			if flow[m] || !passOn[m] && !last {
				break
			}
			emit(peel{
				run:   series[i : j+1],
				path:  before,
				rest:  slices.Concat(series[:i], series[j+1:]),
				ahead: slices.Concat(ahead, termInstrs(series[:i])),
				seal:  sealHere,
			})
		}
	}
}

// peelBack is how many of written, from the first, the writer made of the
// source rung s by taking runs out ahead of it one by one, 0 for none.
// Written rung 1 is the conditions on the path to a run of instructions
// that pass the condition on unchanged (passOn), plus the run; the next
// written rungs are the source rung without it, so again (a rung split at
// a coil or a block: XIC(a)OTE(x)TON(t) as XIC(a)OTE(x), XIC(a)TON(t);
// each leg of a branch of outputs: C [L1, L2]; a block hoisted out of a
// condition branch). At the end of the rung, or of a leg of a branch there,
// nothing reads what the run passes on, so it may end in any instruction
// (C [OSR(s,x), OTE(y)] as C OSR(s,x), C OTE(y)). The run now runs ahead
// of everything else in the rung
// and the path is read twice: that is the same when the path only reads,
// the run writes nothing an instruction ahead of it reads, and nothing
// ahead of it writes what the run reads or writes; but for a seal-in, C
// OTE(X) with X a whole tag the path reads only through XIC(X) and
// nothing else ahead reads: read again, the path gives the value X was
// just given. So only where the rest of the rung reads the whole path
// again: the rung's own series ahead of the run, and in a branch's leg
// nothing ahead of the run in the leg. The path is read first, too: what
// is ahead of the run but not on its path (an earlier leg) writes nothing
// it reads. The written rungs are all written for one source rung.
func (rt *routine) peelBack(s []l5x.Term, written []checkRung) int {
	if len(written) == 0 || written[0].at < 0 {
		return 0
	}
	n := 1
	for n < len(written) && written[n].at == written[0].at {
		n++
	}
	return rt.peelInto(s, written[:n])
}

func (rt *routine) peelInto(s []l5x.Term, written []checkRung) int {
	if len(written) == 0 {
		return 0
	}
	if sameRung(termsText(s), written[0].text) {
		return 1
	}
	got := 0
	peels(s, nil, nil, true, true, true, func(p peel) {
		if got > 0 || !rt.peelSafe(p) || !sameRung(termsText(slices.Concat(p.path, p.run)), written[0].text) {
			return
		}
		rest := trimTail(p.rest)
		if len(rest) == 0 {
			got = 1
			return
		}
		if k := rt.peelInto(rest, written[1:]); k > 0 {
			got = k + 1
		}
	})
	return got
}

// edgeIns are the one-shots: each writes only its storage bit and output,
// which instrWrites names.
var edgeIns = map[string]bool{"ONS": true, "OSR": true, "OSF": true}

// statusRe is an operand that names an arithmetic status flag (S:V, S:Z,
// S:N, S:C, S:MINOR), which an instruction sets without naming it. Not
// another status name: the first-scan flag S:FS no instruction sets, so a
// path may read it twice.
var statusRe = regexp.MustCompile(`(?i)(^|[^\w:])S:(V|Z|N|C|MINOR)\b`)

// peelSafe: the path only reads, and the run and what is ahead of it touch
// nothing of each other's (peelBack); nothing ahead of it in an earlier leg
// is a flow instruction or one the rule does not know, and neither the
// path nor the run names a status flag.
func (rt *routine) peelSafe(p peel) bool {
	pathIns := termInstrs(p.path)
	for _, in := range pathIns {
		if !pureRead(in) {
			return false
		}
	}
	runIns := termInstrs(p.run)
	for _, in := range append(slices.Clone(pathIns), runIns...) {
		for _, a := range in.Args {
			if statusRe.MatchString(a) {
				return false // a status flag (S:V) another instruction sets without naming it
			}
		}
	}
	writes, touches := map[string]bool{}, map[string]bool{}
	for _, in := range runIns {
		for _, b := range rt.instrWrites(in) {
			writes[b], touches[b] = true, true
		}
		for _, b := range rt.instrReads(in) {
			touches[b] = true
		}
	}
	seal := ""
	if p.seal && len(runIns) == 1 && strings.EqualFold(runIns[0].Mnemonic, "OTE") && len(runIns[0].Args) == 1 && !strings.ContainsAny(runIns[0].Args[0], ".[") {
		seal = rt.aliasBase(strings.TrimSpace(runIns[0].Args[0]))
	}
	onPath := map[*l5x.Instr]bool{}
	pathReads := map[string]bool{}
	for _, in := range pathIns {
		onPath[in] = true
		for _, b := range rt.instrReads(in) {
			pathReads[b] = true
		}
	}
	for _, a := range p.ahead {
		if m := strings.ToUpper(a.Mnemonic); !onPath[a] && !pureRead(a) && !passOn[m] && !edgeIns[m] {
			return false // ahead of it in an earlier leg: one the rule does not know (a flow instruction among them)
		}
		for _, b := range rt.instrWrites(a) {
			// what is ahead of the run but not on its path runs after the
			// path's first read, too
			if touches[b] || pathReads[b] && !onPath[a] {
				return false
			}
		}
		for _, b := range rt.instrReads(a) {
			if !writes[b] {
				continue
			}
			if b == seal && onPath[a] && !contains(rt.notXIC(a), b) {
				continue // the seal-in's XIC(X)
			}
			return false
		}
	}
	return true
}

// trimTail is terms without what only reads at their end (speller).
func trimTail(out []l5x.Term) []l5x.Term {
	out = slices.Clone(out)
	for n := len(out); n > 0; n = len(out) {
		last := out[n-1]
		if !last.Branch() {
			if !pureReadElem(last.Instr) {
				break
			}
			out = out[:n-1]
			continue
		}
		var legs [][]l5x.Term
		for _, leg := range last.Legs {
			if !readsOnly(leg) {
				legs = append(legs, leg)
			}
		}
		if len(legs) > 1 {
			out[n-1] = l5x.Term{Legs: legs}
			break
		}
		out = out[:n-1]
		if len(legs) == 1 {
			out = append(out, legs[0]...)
		}
	}
	return out
}
