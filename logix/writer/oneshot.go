package writer

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/joyautomation/nautilus/lang/fbcatalog"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/lang/ld"
	"github.com/joyautomation/nautilus/logix/pragma"
)

// carriedOneShot reads a rung whose coils are an edge coil and the plain
// coil on the storage bit an import carried (pragma.OneShots):
// ( P q ) ( st ) is OSR(st,q), ( N q ) ( st ) is OSF(st,q). Both write st
// with the rung condition, and q TRUE for the one scan of its edge. The
// pair folds only when the rung's header names st for that instruction,
// and only as the rung's only coils, where the one-shot sees exactly the
// rung condition; any other ( P q ) ( st ) is written as the coils it is.
func carriedOneShot(coils []ld.Element, header string) (instr string, edge, storage ld.Element, ok bool) {
	if len(coils) != 2 || coils[1].Mode != "" || coils[1].Kind != "coil" || coils[0].Kind != "coil" {
		return "", ld.Element{}, ld.Element{}, false
	}
	switch coils[0].Mode {
	case "P":
		instr = "OSR"
	case "N":
		instr = "OSF"
	default:
		return "", ld.Element{}, ld.Element{}, false
	}
	if norm(coils[0].Ref) == norm(coils[1].Ref) {
		// ( P x ) ( x ): no one-shot has one bit for both
		return "", ld.Element{}, ld.Element{}, false
	}
	for _, s := range pragma.OneShots(header) {
		if s.Instr == instr && norm(s.Storage) == norm(coils[1].Ref) {
			return instr, coils[0], coils[1], true
		}
	}
	return "", ld.Element{}, ld.Element{}, false
}

func norm(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), "")) }

// secondWriter names another write of st in self's POU, "" for none: a
// coil (any mode) on st or on the tag or element it is in, an assignment
// to one, a block's output bound to one, a user block given one, or a
// rung kept as Logix text that names the tag. The import carried the
// one-shot only where nothing else wrote its storage bit; a write added
// since parts the two: Logix's one-shot reads st, nautilus's edge coil
// keeps its own memory. Another bit of the very element st is in (flags.1
// beside flags.0) is another bit.
func secondWriter(m *ld.Model, self ld.Rung, st string) string {
	ns := norm(st)
	root := refRoot(ns)
	writes := func(target string) bool {
		nt := norm(target)
		if refRoot(nt) != root {
			return false
		}
		it, is := strings.LastIndexByte(nt, '.'), strings.LastIndexByte(ns, '.')
		otherBit := it > 0 && is > 0 && nt != ns && nt[:it] == ns[:is] && !varIdx.MatchString(ns[:is])
		return !otherBit
	}
	for _, r := range m.Rungs {
		if r.POU != self.POU {
			continue
		}
		where := fmt.Sprintf("rung %s", r.Name)
		if r.Verbatim != nil {
			if verbatimWrites(r.Verbatim, root, writes) {
				return where + " (kept as Logix text)"
			}
			continue
		}
		own := r.Line == self.Line // the storage coil itself is one write
		var found string
		r.EachCoil(func(e ld.Element) {
			if found != "" || e.Ref == "" || !writes(e.Ref) {
				return
			}
			if own && e.Mode == "" && norm(e.Ref) == ns {
				own = false
				return
			}
			found = fmt.Sprintf("( %s )", strings.TrimSpace(e.Mode+" "+e.Ref))
		})
		var walk func([]ld.Element)
		walk = func(elems []ld.Element) {
			for _, e := range elems {
				if found != "" {
					return
				}
				switch e.Kind {
				case "assign":
					for _, a := range strings.Split(e.Text, ";") {
						if lhs, _, ok := strings.Cut(a, ":="); ok && writes(strings.TrimSpace(lhs)) {
							found = "the assignment " + strings.TrimSpace(a)
						}
					}
				case "fb":
					for _, o := range outBinding.FindAllStringSubmatch(e.Args, -1) {
						if writes(o[2]) {
							found = fmt.Sprintf("%s:%s's output %s => %s", e.Inst, e.Type, o[1], strings.TrimSpace(o[2]))
						}
					}
					if found == "" && !fbcatalog.IsStandard(e.Type) && regexp.MustCompile(`(?i)(^|[^a-z0-9_.])`+regexp.QuoteMeta(root)+`($|[^a-z0-9_])`).MatchString(e.Args) {
						found = fmt.Sprintf("%s:%s, which is given %s", e.Inst, e.Type, root)
					}
				}
				for _, leg := range e.Legs {
					walk(leg)
				}
			}
		}
		walk(r.Elements)
		if found != "" {
			return found + " on " + where
		}
	}
	return ""
}

// verbatimWrites reports whether a rung kept as Logix text may write the
// tag root through an operand writes accepts: an instruction other than a
// contact names it (the importer's own rule, importer storageShared). Its
// text names tags by their nautilus names. Text that names root and does
// not parse counts as a write.
func verbatimWrites(v *ld.Verbatim, root string, writes func(string) bool) bool {
	word := regexp.MustCompile(`(?i)(^|[^a-z0-9_.])` + regexp.QuoteMeta(root) + `($|[^a-z0-9_])`)
	if !word.MatchString(v.Text) {
		return false
	}
	terms, err := l5x.ParseRung(strings.TrimSuffix(strings.TrimSpace(v.Text), ";") + ";")
	if err != nil {
		return true
	}
	found := false
	var walk func([]l5x.Term)
	walk = func(ts []l5x.Term) {
		for _, tm := range ts {
			if in := tm.Instr; in != nil && !strings.EqualFold(in.Mnemonic, "XIC") && !strings.EqualFold(in.Mnemonic, "XIO") {
				for _, a := range in.Args {
					// an operand that is an expression may write any tag it names
					found = found || word.MatchString(a) && (!refOnly.MatchString(strings.TrimSpace(a)) || writes(a))
				}
			}
			for _, leg := range tm.Legs {
				walk(leg)
			}
		}
	}
	walk(terms)
	return found
}

// refOnly is an operand that is one reference: tag, member, bit, literal
// index.
var refOnly = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z0-9_]+|\[[0-9, ]+\])*$`)

// refRoot is a normalised reference's tag: flags of flags.0, words of
// words[1].0.
func refRoot(n string) string {
	if i := strings.IndexAny(n, ".["); i >= 0 {
		return n[:i]
	}
	return n
}

var (
	outBinding = regexp.MustCompile(`(\w+)\s*=>\s*([^,()]+)`)
	// varIdx is an index that is not a literal: [i], [n+1].
	varIdx = regexp.MustCompile(`\[[^\]]*[^0-9,\]][^\]]*\]`)
)

// onsMark is one ONS storage bit a rung's header names (@logix ONS x=st),
// and whether an edge of the rung took it.
type onsMark struct {
	pragma.OneShot
	used bool
}

// onsMarks are the ONS markers of a rung header, in order.
func onsMarks(header string) []onsMark {
	var out []onsMark
	for _, s := range pragma.OneShots(header) {
		if s.Instr == "ONS" {
			out = append(out, onsMark{OneShot: s})
		}
	}
	return out
}

// takeONS gives the edge on ref the storage bit the header names for it:
// the first marker keyed by ref no edge of the rung has taken yet, in the
// order the writer reaches the edges. ok is false when none is left, and
// the edge gets a storage tag of its own, as an edge with no marker does.
// Only an edge the writer writes as an ONS asks: +x / -x at the head of
// the rung or of a leg the rail feeds (kind + or -), and a lone trailing
// ( P y ) (kind P), and the block of a one-shot of the whole condition
// (kind R_TRIG, keyed by its instance, pulse.go). Every edge on a tag that has a marker is of one kind,
// whether a marker is left for it or not: the order alone hands the
// markers out, so with two kinds a reorder of the legs would move a bit
// from a rising to a falling edge.
func (c *rungCtx) takeONS(kind, ref string) (st string, ok bool) {
	var marks []*onsMark
	for i := range c.ons {
		if norm(c.ons[i].Edge) == norm(ref) {
			marks = append(marks, &c.ons[i])
		}
	}
	if len(marks) == 0 {
		return "", false
	}
	var m *onsMark
	for _, mk := range marks {
		if !mk.used {
			m = mk
			break
		}
	}
	if c.onsKind == nil {
		c.onsKind = map[string]string{}
	}
	if k, seen := c.onsKind[norm(ref)]; seen && k != kind {
		e, st := marks[0].Edge, marks[0].Storage
		if m != nil {
			m.used = true // refused here, not left over
			st = m.Storage
		}
		c.lw.diag(ruleONSStorage, c.r.Line, c.r.Name, "@logix ONS %s=%s: the edges on %s are of more than one kind on this rung (+%s, -%s or ( P %s )), and a marker names a storage bit for one of them; only their order says which bit is whose, so reordering the legs would give a rising edge's bit to a falling one: keep the edges of one kind on %s, or drop the markers", e, st, e, e, e, e, e)
		return "", true
	}
	c.onsKind[norm(ref)] = kind
	if m == nil {
		return "", false
	}
	m.used = true
	if why := c.onsStorageProblem(m.Storage); why != "" {
		c.lw.diag(ruleONSStorage, c.r.Line, c.r.Name, "@logix ONS %s=%s: %s", m.Edge, m.Storage, why)
		return "", true
	}
	st, ok = c.ref(m.Storage)
	if !ok {
		return "", true
	}
	return st, true
}

// checkONS refuses the ONS markers of the rung no edge took, and the ones
// that do not read as @logix ONS x=st: either would leave an edge with a
// storage tag the controller does not have, or the header with a note the
// writer does not follow.
func (c *rungCtx) checkONS() {
	for _, bad := range pragma.BadONSMarkers(c.r.Comment) {
		c.lw.diag(ruleONSStorage, c.r.Line, c.r.Name, "%q does not read as @logix ONS x=st (the edge's tag or the edge coil's output, =, the storage bit)", bad)
	}
	for _, m := range c.ons {
		if !m.used {
			c.lw.diag(ruleONSStorage, c.r.Line, c.r.Name, "@logix ONS %s=%s fits no edge on this rung: it names the storage bit of an edge +%s or -%s at the head of the rung or of a branch leg the rail feeds, of a lone edge coil ( P %s ) at the rung's end, or of a one-shot block %s:R_TRIG() on the rung, which are what the writer writes as an ONS; drop the marker, or put the edge back there",
				m.Edge, m.Storage, m.Edge, m.Edge, m.Edge, m.Edge)
		}
	}
}

// onsStorageProblem says why st cannot be the storage bit of a carried
// ONS, "" when it can. Logix's ONS reads and writes st; nautilus's edge
// keeps a memory of its own and never writes st. The two agree only while
// nothing else names st: a contact on it would read a bit nautilus never
// sets, and a write would hold the one-shot off on the controller alone.
func (c *rungCtx) onsStorageProblem(st string) string {
	if varIdx.MatchString(st) {
		return "a variable index picks the storage bit, and nautilus's edge has one memory for every element"
	}
	if !c.boolTarget(st) {
		return st + " is not a BOOL or a bit of an integer"
	}
	if why := paramStorage(c.lw.model.Vars, c.r.POU, st); why != "" {
		return why
	}
	if w := onsNamed(c.lw.model, c.r, st); w != "" {
		return w + " also names " + st + ": nautilus never writes an ONS's storage bit, so the controller and nautilus would part; give the one-shot a bit nothing else names, or drop the marker"
	}
	return ""
}

// paramStorage says why st's tag cannot hold a one-shot's state in pou
// ("" for a program, a block's own), "" when it can. A caller writes a
// block's parameters (an input, and an output it reads or wires), so in a
// block the storage bit is a VAR of the block; in a program, a parameter
// of the program is refused the same way.
func paramStorage(vars []ld.VarDecl, pou, st string) string {
	root := refRoot(norm(st))
	for _, v := range vars {
		if v.POU != pou || norm(v.Name) != root {
			continue
		}
		sec := strings.ToUpper(strings.Fields(v.Section + " VAR")[0])
		switch {
		case sec == "VAR":
			return ""
		case pou == "" && sec == "VAR_EXTERNAL":
			return ""
		}
		return st + " is a " + sec + " of " + map[bool]string{true: "the program", false: pou}[pou == ""] + ": a caller can write it, and nautilus's edge never would; the storage bit of a one-shot is a VAR of its own"
	}
	return "" // in a block, a name it does not declare is not a BOOL to it (boolTarget)
}

// onsNamed says where else in self's POU st is named, "" for nowhere: an
// operand of any element (a contact counts), a rung kept as Logix text,
// or another one-shot's marker in a header (two one-shots on one bit).
// Another bit or literal element of the same tag is other data
// (pragma.Apart). Only self's own POU is read: the storage bit of a
// carried ONS is the program's or the block's own.
func onsNamed(m *ld.Model, self ld.Rung, st string) string {
	names, root := namer(st), refRoot(norm(st))
	ownMarkers := 0
	for _, r := range m.Rungs {
		if r.POU != self.POU {
			continue
		}
		where := "rung " + r.Name
		for _, s := range oneShotsNaming(r.Comment, root) {
			if names(s.Storage) {
				if r.Line == self.Line && s.Instr == "ONS" && ownMarkers == 0 && norm(s.Storage) == norm(st) {
					ownMarkers++ // the marker being asked about
					continue
				}
				return "the one-shot marker @logix " + s.Instr + " on " + where
			}
		}
		if r.Verbatim != nil {
			if names(r.Verbatim.Text) {
				return where + " (kept as Logix text)"
			}
			continue
		}
		found := false
		var walk func([]ld.Element)
		walk = func(elems []ld.Element) {
			for _, e := range elems {
				found = found || names(e.Ref) || names(e.Args) || names(e.Text) || names(e.Inst)
				for _, leg := range e.Legs {
					walk(leg)
				}
			}
		}
		walk(r.Elements)
		r.EachCoil(func(e ld.Element) { found = found || names(e.Ref) })
		if found {
			return where
		}
	}
	return ""
}

// namer says whether operand text names st: a reference to st's tag that
// is not other data (another bit, another literal element).
func namer(st string) func(string) bool {
	root := refRoot(norm(st))
	var names func(text string) bool
	names = func(text string) bool {
		if !hasFold(text, root) {
			return false
		}
		for _, ix := range operandRe.FindAllStringIndex(text, -1) {
			if ix[0] > 0 && strings.ContainsRune(".0123456789_", rune(text[ix[0]-1])) {
				continue // a member, a bit or part of a longer name
			}
			if ix[1] < len(text) && text[ix[1]] == '(' {
				continue // an instruction or a function
			}
			tok := text[ix[0]:ix[1]]
			if refRoot(norm(tok)) == root && !pragma.Apart(tok, st) {
				return true
			}
			// an index reads the names in it: Arr[Shots] reads Shots
			for _, in := range indexRe.FindAllStringSubmatch(tok, -1) {
				if names(in[1]) {
					return true
				}
			}
		}
		return false
	}
	return names
}

// oneShotsNaming is pragma.OneShots of a header that holds name (in lower
// case) at all, none of one that does not.
func oneShotsNaming(header, name string) []pragma.OneShot {
	if !hasFold(header, name) {
		return nil
	}
	return pragma.OneShots(header)
}

// hasFold reports whether text holds name, given in lower case, in any case.
// Every one-shot of a program is looked for on every rung of it, and nearly
// no rung names it: this says so much sooner than a pattern does.
func hasFold(text, name string) bool {
	if name == "" {
		return true
	}
	for i := 0; i+len(name) <= len(text); i++ {
		c := text[i]
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c == name[0] && strings.EqualFold(text[i:i+len(name)], name) {
			return true
		}
	}
	return false
}

// indexRe is one index of a reference, its text inside the brackets.
var indexRe = regexp.MustCompile(`\[([^\[\]]*)\]`)

// operandRe is a reference in operand text: a name with its members, bits
// and literal or variable indexes.
var operandRe = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*(?:\s*\.\s*[A-Za-z0-9_]+|\s*\[[^\[\]]*\])*`)
