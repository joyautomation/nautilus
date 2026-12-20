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
// lowered again with it kept as Logix text or as a comment, and the routine
// is not complete. The check runs at most selfCheckPasses times; whatever
// the last check found is refused all the same, and not checked again.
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
		im.judgeWritten(p, w, bad, found)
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
		im.judgeWritten(p, w, bad, found)
	}
	return bad, found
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

// judgeWritten judges what the writer made of p, w: a refusal or a failure
// marks a complete routine not complete; a rung that comes back changed is
// refused, and marks the routine.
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
		why = fmt.Sprintf("the writer refuses this routine: %s [%s]", d.Message, d.Rule)
	}
	if why != "" {
		if p.complete { // one the import left incomplete the writer refuses anyway
			found[p.src] = &finding{why: why, text: text, final: true}
		}
		return
	}
	rt := &routine{im: im, sc: p.sc, src: p.src}
	at, why := rt.writtenBack(p, w.Rungs)
	if why == "" {
		return
	}
	r := rungAt{p.src, at}
	if _, notLadder := p.notLadder[at]; notLadder || im.refused[r] != nil {
		found[p.src] = &finding{why: why, final: true}
		return
	}
	bad[r] = refuse("self-check", "%s", why)
	found[p.src] = &finding{why: why}
}

// checkRung is a rung as the self-check compares it: respelled, its terms
// and its text.
type checkRung struct {
	at    int // the source rung's index; for a written rung, the source rung it came from, -1 for none
	terms []l5x.Term
	text  string
}

var sourceRungRe = regexp.MustCompile(`^r(\d+)`)

// writtenBack compares the rungs the writer made of p, written, with the
// routine's rungs the import did not keep as comments, in order. It is the
// index of the source rung to refuse and why, or "" when they say the same.
// Each source rung comes back as one written rung that is the same, or as
// the writer's split of it (splitBack).
func (rt *routine) writtenBack(p *pou, written []writer.WrittenRung) (int, string) {
	timers := ttTimers(p.src, rt.im.tofTimers())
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
		src = append(src, newCheckRung(i, respell(terms, timers)))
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
			out[k] = checkRung{at: at, text: w.Text}
			continue
		}
		out[k] = newCheckRung(at, respell(terms, timers))
	}
	s, w := 0, 0
	for s < len(src) && w < len(out) {
		if sameRung(src[s].text, out[w].text) {
			s, w = s+1, w+1
			continue
		}
		if k := rt.splitBack(src[s], out[w:]); k > 0 {
			s, w = s+1, w+k
			continue
		}
		break
	}
	number := func(i int) int { return p.src.Rungs[i].Number }
	switch {
	case s == len(src) && w == len(out):
		return -1, ""
	case w == len(out):
		return src[s].at, fmt.Sprintf("rung %d does not come back from the Logix writer", number(src[s].at))
	case s == len(src):
		at := out[w].at
		if at < 0 {
			at = src[len(src)-1].at
		}
		return at, fmt.Sprintf("the Logix writer writes %s after the last rung", out[w].text)
	}
	at := out[w].at
	if at < 0 {
		at = src[s].at
	}
	return at, fmt.Sprintf("rung %d comes back as %s", number(src[s].at), out[w].text)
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

// legacyName is the instructions the import gives another Logix name to:
// the writer writes the newer one back.
var legacyName = map[string]string{"MOV": "MOVE", "EQU": "EQ", "NEQ": "NE", "LES": "LT", "LEQ": "LE", "GRT": "GT", "GEQ": "GE"}

// respell is terms with the import's own respellings, which change no
// behaviour, made the one way on both sides:
//   - a legacy mnemonic its newer name (legacyName);
//   - a timer's or counter's preset and accumulator in its instruction
//     "?" (the import carries them as the tag's values: TON(t,10000,0) comes
//     back TON(t,?,?));
//   - XIC(t.TT) the two contacts XIC(t.EN)XIO(t.DN), and XIO(t.TT) the
//     branch [XIO(t.EN),XIC(t.DN)], for a timer in timers (TT is EN and not
//     DN for a TON or an RTO; not for a TOF, whose TT is left as it is);
//   - a branch at the end of the rung without its empty legs, and with one
//     leg left, that leg in series: each leg gets the rung's power, and
//     nothing reads what the branch passes on.
func respell(terms []l5x.Term, timers map[string]bool) []l5x.Term {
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
			switch in.Mnemonic {
			case "TON", "TOF", "RTO", "CTU", "CTD":
				if len(in.Args) == 3 {
					in.Args[1], in.Args[2] = "?", "?"
				}
			case "XIC", "XIO":
				if len(in.Args) == 1 {
					a := strings.TrimSpace(in.Args[0])
					if base, ok := strings.CutSuffix(strings.ToUpper(a), ".TT"); ok && timers[strings.ToLower(baseOf(base))] {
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
	out := walk(terms)
	if n := len(out); n > 0 && out[n-1].Branch() {
		var legs [][]l5x.Term
		for _, leg := range out[n-1].Legs {
			if len(leg) > 0 {
				legs = append(legs, leg)
			}
		}
		switch len(legs) {
		case 0:
			out = out[:n-1]
		case 1:
			out = append(out[:n-1], legs[0]...)
		default:
			out[n-1] = l5x.Term{Legs: legs}
		}
	}
	return out
}

// ttTimers are the timers the routine runs with a TON or an RTO and that
// no TOF runs (tof, the export's), lower-cased: their TT is EN and not DN.
func ttTimers(r *l5x.Routine, tof map[string]bool) map[string]bool {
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
			if m := strings.ToUpper(in.Mnemonic); (m == "TON" || m == "RTO") && !tof[base] {
				run[base] = true
			}
		})
	}
	return run
}

// tofTimers are the timers a TOF runs anywhere in the export, in a
// program's ladder or an Add-On Instruction's, lower-cased.
func (im *importer) tofTimers() map[string]bool {
	if im.tofRun != nil {
		return im.tofRun
	}
	im.tofRun = map[string]bool{}
	visit := func(r *l5x.Routine) {
		if r.Type != "RLL" {
			return
		}
		for _, rg := range r.Rungs {
			terms, err := l5x.ParseRung(rg.Text)
			if err != nil {
				continue
			}
			walkTerms(terms, func(in *l5x.Instr) {
				if strings.EqualFold(in.Mnemonic, "TOF") && len(in.Args) > 0 {
					im.tofRun[strings.ToLower(baseOf(strings.TrimSpace(in.Args[0])))] = true
				}
			})
		}
	}
	if c := im.file.Controller; c != nil {
		for _, p := range c.Programs {
			for _, r := range p.Routines {
				visit(r)
			}
		}
		for _, a := range c.AOIs {
			for _, r := range a.Routines {
				visit(r)
			}
		}
	}
	return im.tofRun
}

// splitBack is how many of written, from the first, are the writer's split
// of the source rung s, 0 when they are not. The one split known is a rung
// whose last element is a branch, C [L1, …, Ln]: it comes back as rungs
// C L1, C L2, … (or C [L1, L2] for legs taken together), in order, all
// written for the same rung. Logix ran C once, the rungs run it again each:
// that is the same only when no rung before the last writes anything C
// reads (an ONS or OSR in C does; a coil C reads, a box's destination, an
// instruction the import does not know, an Add-On Instruction's call and a
// JSR may), but for a seal-in, C OTE(X) with X a whole tag C reads only
// through XIC(X): C read again gives the value X was just given.
func (rt *routine) splitBack(s checkRung, written []checkRung) int {
	n := len(s.terms)
	if n == 0 || !s.terms[n-1].Branch() || len(s.terms[n-1].Legs) < 2 || len(written) < 2 || written[0].at < 0 {
		return 0
	}
	cond, legs := s.terms[:n-1], s.terms[n-1].Legs
	j := 0
	for li := 0; li < len(legs); {
		if j >= len(written) || written[j].at != written[0].at {
			return 0
		}
		took := 0
		for g := 1; li+g <= len(legs) && !(li == 0 && g == len(legs)); g++ {
			part := l5x.Term{Legs: legs[li : li+g]}
			want := append(slices.Clone(cond), part)
			if g == 1 {
				want = append(slices.Clone(cond), legs[li]...)
			}
			if sameRung(termsText(want), written[j].text) {
				took = g
				break
			}
		}
		if took == 0 {
			return 0
		}
		li += took
		j++
	}
	reads := map[string]bool{}
	notXIC := map[string]bool{}
	for _, in := range termInstrs(cond) {
		for _, b := range rt.instrReads(in) {
			reads[b] = true
		}
		for _, b := range rt.notXIC(in) {
			notXIC[b] = true
		}
	}
	for _, w := range written[:j-1] {
		ins := termInstrs(w.terms)
		for k, in := range ins {
			switch strings.ToUpper(in.Mnemonic) {
			case "JSR", "JXR", "SFR", "EVENT", "FOR":
				return 0 // may write anything
			}
			if k == len(ins)-1 && len(w.terms) == len(cond)+1 && w.terms[len(cond)].Instr == in && rt.sealIn(in, notXIC) {
				continue
			}
			for _, b := range rt.instrWrites(in) {
				if reads[b] {
					return 0
				}
			}
		}
	}
	return j
}

// sealIn reports in, the last element of a split rung C OTE(X), as a
// seal-in: X a whole tag that C reads, if at all, only through XIC(X).
func (rt *routine) sealIn(in *l5x.Instr, notXIC map[string]bool) bool {
	if !strings.EqualFold(in.Mnemonic, "OTE") || len(in.Args) != 1 || strings.ContainsAny(in.Args[0], ".[") {
		return false
	}
	return !notXIC[rt.aliasBase(strings.TrimSpace(in.Args[0]))]
}
