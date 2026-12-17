package importer

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// storage.go: whether a one-shot's storage bit is the one-shot's alone.
// Logix keeps a one-shot's edge memory in a tag any other logic can name;
// nautilus's edges keep their own.

// sharedONS refuses a rung with an ONS whose storage bit anything else
// names. Every form an ONS lowers to (+x, ( P x ), a pulse tag) drops the
// bit: whatever reads it would follow a tag nothing writes, and whatever
// writes it would no longer hold the one-shot off. A contact counts, unlike
// for an OSR, whose bit stays (storageShared). It is asked of the whole
// rung, ahead of the pre-pass: an ONS is lowered, folded into the next rung
// or dropped with a leg that drives nothing in several places.
func (rt *routine) sharedONS(terms []l5x.Term) *refusal {
	var ref *refusal
	walkTerms(terms, func(in *l5x.Instr) {
		if ref != nil || !strings.EqualFold(in.Mnemonic, "ONS") || len(in.Args) != 1 {
			return
		}
		why := indexedStorage(in)
		if why == "" {
			why = rt.ioStorage(in.Args[0])
		}
		if why == "" {
			why = rt.namedElsewhere(in, 0, nil, nil)
		}
		if why != "" {
			ref = refuse("ONS", "%s", why)
		}
	})
	return ref
}

// indexedStorage says why a storage bit a variable index picks has no
// nautilus form: Logix keeps one edge memory per element, and an index that
// moves picks another.
func indexedStorage(self *l5x.Instr) string {
	if st := self.Args[0]; varIndex.MatchString(st) {
		return fmt.Sprintf("a variable index picks its storage bit %s, and nautilus's edge coil has one edge memory for every element", st)
	}
	return ""
}

// ioStorage says why a storage bit that is an I/O point, by name or through
// an alias, cannot be dropped: the module sees it.
func (rt *routine) ioStorage(st string) string {
	io := strings.Contains(st, ":")
	if r := rt.sc.routine; r != nil && !io {
		for _, t := range rt.im.aliases().reach(r.Owner, baseOf(st)) {
			io = io || strings.Contains(t.name, ":")
		}
	}
	if io {
		return "its storage bit " + st + " is an I/O point"
	}
	return ""
}

// scopedTag is a tag by the scope that declares it ("" the controller) and
// its name, both lower-cased: two programs' tags may share a name.
type scopedTag struct{ scope, name string }

// aliasIndex is the export's program tags and its alias links, both ways.
type aliasIndex struct {
	own   map[scopedTag]bool
	links map[scopedTag][]scopedTag
}

func (im *importer) aliases() *aliasIndex {
	if im.aliasIdx != nil {
		return im.aliasIdx
	}
	x := &aliasIndex{own: map[scopedTag]bool{}, links: map[scopedTag][]scopedTag{}}
	c := im.file.Controller
	for _, p := range c.Programs {
		for _, tg := range p.Tags {
			x.own[scopedTag{strings.ToLower(p.Name), strings.ToLower(tg.Name)}] = true
		}
	}
	link := func(program string, tg *l5x.Tag) {
		if target := strings.TrimSpace(tg.AliasFor); target != "" {
			a, b := x.at(program, tg.Name), x.at(program, baseOf(target))
			x.links[a] = append(x.links[a], b)
			x.links[b] = append(x.links[b], a)
		}
	}
	for _, tg := range c.Tags {
		link("", tg)
	}
	for _, p := range c.Programs {
		for _, tg := range p.Tags {
			link(p.Name, tg)
		}
	}
	im.aliasIdx = x
	return x
}

// at is the tag a name in a program is: the program's own, else the
// controller's.
func (x *aliasIndex) at(program, name string) scopedTag {
	t := scopedTag{strings.ToLower(program), strings.ToLower(name)}
	if !x.own[t] {
		t.scope = ""
	}
	return t
}

// reach is the tag name is in program and every tag that reaches the same
// data through aliases: an alias of it, the tag it is an alias of, and so
// on both ways (an alias of a bit or an element counts as one of the
// tag's).
func (x *aliasIndex) reach(program, name string) []scopedTag {
	out := []scopedTag{x.at(program, name)}
	for k := 0; k < len(out); k++ {
		for _, n := range x.links[out[k]] {
			if !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
	}
	return out
}

// namesIn is how program's logic can name any of tags: its own tags and the
// controller's by name (not one the program's own tag hides), a program's
// tag from anywhere as \Program.Tag.
func (x *aliasIndex) namesIn(program string, tags []scopedTag) []string {
	var out []string
	for _, t := range tags {
		if x.at(program, t.name) == t {
			out = append(out, t.name)
		}
		if t.scope != "" {
			out = append(out, `\`+t.scope+"."+t.name)
		}
	}
	return out
}

// paramNames is base and every name in this Add-On Instruction that reaches
// the same tag through its Alias parameters, lower-cased.
func (rt *routine) paramNames(base string) []string {
	out := []string{strings.ToLower(base)}
	for k := 0; k < len(out); k++ {
		for _, p := range rt.sc.params {
			if !strings.EqualFold(p.TagType, "Alias") {
				continue
			}
			a, b := strings.ToLower(p.Name), strings.ToLower(baseOf(strings.TrimSpace(p.AliasFor)))
			for _, l := range [][2]string{{a, b}, {b, a}} {
				if l[0] == out[k] && l[1] != "" && !slices.Contains(out, l[1]) {
					out = append(out, l[1])
				}
			}
		}
	}
	return out
}

// aliasNames is every name this routine can give the tag base, an alias of
// it or the tag it is an alias of, lower-cased.
func (rt *routine) aliasNames(base string) []string {
	if rt.sc.routine == nil {
		return rt.paramNames(base)
	}
	x, program := rt.im.aliases(), rt.sc.routine.Owner
	return x.namesIn(program, x.reach(program, base))
}

// tagNames finds any of a set of tags in logic text. Empty finds nothing.
type tagNames struct {
	names []string
	word  *regexp.Regexp
}

func newTagNames(names []string) tagNames {
	quoted := make([]string, len(names))
	for k, n := range names {
		quoted[k] = regexp.QuoteMeta(n)
	}
	return tagNames{names, regexp.MustCompile(`(?i)(?:^|[^a-z0-9_.])(?:` + strings.Join(quoted, "|") + `)(?:$|[^a-z0-9_])`)}
}

func (n tagNames) in(s string) bool { return len(n.names) > 0 && n.word.MatchString(s) }

// inLower is in for a whole routine's lower-cased text: most routines name
// none of the tags, and a plain search says so much sooner.
func (n tagNames) inLower(s string) bool {
	return slices.ContainsFunc(n.names, func(t string) bool { return strings.Contains(s, t) }) && n.in(s)
}

// refStep is one step of a reference after its tag: a member or bit, or an
// element's index.
type refStep struct {
	text  string
	index bool
}

var refStepRe = regexp.MustCompile(`^\s*(?:\.\s*([A-Za-z0-9_]+)|\[([^\[\]]*)\])\s*`)

// refSteps splits a reference (words[1].0) into its tag, lower-cased, and
// steps. ok is false for an expression, or for anything it does not read
// (a nested index, an indirect bit .[i]).
func refSteps(ref string) (base string, steps []refStep, ok bool) {
	ref = strings.ToLower(strings.TrimSpace(ref))
	base = strings.TrimSpace(baseOf(ref))
	if !identOnly.MatchString(base) {
		return "", nil, false
	}
	for rest := ref[len(baseOf(ref)):]; rest != ""; {
		m := refStepRe.FindStringSubmatch(rest)
		if m == nil {
			return "", nil, false
		}
		steps = append(steps, refStep{m[1] + m[2], m[1] == ""})
		rest = rest[len(m[0]):]
	}
	return base, steps, true
}

var identOnly = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

// apart reports whether references a and st are sure to be different data of
// one tag: where they part, two members or bits (flags.1 beside flags.0),
// or two elements whose literal indexes differ (ons[1] beside ons[0]). Not
// so when one holds the other, or past an index that may be st's.
func apart(a, st string) bool {
	ba, sa, oka := refSteps(a)
	bs, ss, oks := refSteps(st)
	if !oka || !oks || ba != bs {
		return false
	}
	for k := 0; k < len(sa) && k < len(ss); k++ {
		if sa[k].index != ss[k].index {
			return false
		}
		if sa[k].index {
			if literalsDiffer(sa[k].text, ss[k].text) {
				return true
			}
			if sa[k].text != ss[k].text {
				return false
			}
			continue
		}
		x, errx := strconv.Atoi(sa[k].text)
		y, erry := strconv.Atoi(ss[k].text)
		if errx == nil && erry == nil {
			if x != y {
				return true
			}
		} else if sa[k].text != ss[k].text {
			return true
		}
	}
	return false
}

// literalsDiffer: two index lists of one length with, at one position, two
// decimal literals of different value.
func literalsDiffer(a, b string) bool {
	la, lb := strings.Split(a, ","), strings.Split(b, ",")
	if len(la) != len(lb) {
		return false
	}
	for k := range la {
		x, errx := strconv.Atoi(strings.TrimSpace(la[k]))
		y, erry := strconv.Atoi(strings.TrimSpace(lb[k]))
		if errx == nil && erry == nil && x != y {
			return true
		}
	}
	return false
}

// spansData are instructions that read or write more than the element their
// operand names (a length, a file, a whole message), and may run on into a
// structure's next member: no other element or member is sure to be apart.
var spansData = map[string]bool{
	"COP": true, "CPS": true, "FLL": true, "FAL": true, "FSC": true, "AVE": true, "STD": true, "SRT": true,
	"BSL": true, "BSR": true, "FFL": true, "FFU": true, "LFL": true, "LFU": true, "SQI": true, "SQO": true, "SQL": true,
	"DDT": true, "FBC": true, "GSV": true, "SSV": true, "MSG": true,
}

// contactsRead: a contact only reads the bit it names.
var contactsRead = []string{"XIC", "XIO"}

// namedElsewhere says why the operand self.Args[arg] of a one-shot is not
// the one-shot's alone: an Add-On Instruction parameter names it, or
// another instruction or a MESSAGE tag does, under its own name or an
// alias's, in this routine or another that can see it. Only reads, the
// instructions that name it without counting, here in this routine and in
// the others: a carried bit stays readable (XIC, XIO); a dropped one does
// not (none), and the helper's output only by the contacts the fold turns
// into the edge (XIC, this routine). Other data of the same tag is not it
// (apart). "" when nothing else names it.
func (rt *routine) namedElsewhere(self *l5x.Instr, arg int, readsHere, readsOther []string) string {
	st := self.Args[arg]
	base := baseOf(st)
	why := fmt.Sprintf("its %s bit %s is also named by ", map[int]string{0: "storage", 1: "output"}[arg], st)
	if strings.HasPrefix(st, `\`) {
		return fmt.Sprintf("its %s bit %s is another program's parameter", map[int]string{0: "storage", 1: "output"}[arg], st)
	}
	// nameIn: another instruction's operand that is st, or the tag st is
	// a bit or member of, or an alias of either, or an expression naming
	// one. A contact only reads it.
	nameIn := func(in *l5x.Instr, names tagNames, reads []string) bool {
		if slices.ContainsFunc(reads, func(r string) bool { return strings.EqualFold(in.Mnemonic, r) }) {
			return false
		}
		for k, a := range in.Args {
			if in == self && k == arg || !names.in(a) {
				continue
			}
			if i := strings.IndexByte(a, '['); i >= 0 && names.in(a[i:]) {
				return true // an index reads it
			}
			if !spansData[strings.ToUpper(in.Mnemonic)] && apart(a, st) {
				continue
			}
			return true
		}
		return false
	}
	// hit is where a rung names st, "" for nowhere.
	hit := func(rg l5x.Rung, terms []l5x.Term, parsed bool, names tagNames, reads []string) string {
		if !parsed {
			return fmt.Sprintf("rung %d, which does not parse", rg.Number)
		}
		var in *l5x.Instr
		walkTerms(terms, func(i *l5x.Instr) {
			if in == nil && nameIn(i, names, reads) {
				in = i
			}
		})
		if in != nil {
			return fmt.Sprintf("%s on rung %d", strings.ToUpper(in.Mnemonic), rg.Number)
		}
		return ""
	}
	here := func(names tagNames) string {
		for _, pr := range rt.rungs {
			if !names.in(pr.rg.Text) {
				continue
			}
			if where := hit(pr.rg, pr.terms, pr.terms != nil, names, readsHere); where != "" {
				return where
			}
		}
		return ""
	}
	other := func(r *l5x.Routine, names tagNames) string {
		if names.in(string(r.TestEditsRaw)) {
			return fmt.Sprintf("the pending edits of routine %s (%s)", r.Name, r.Type)
		}
		if !names.inLower(rt.im.textOf(r)) {
			return ""
		}
		if !strings.EqualFold(r.Type, "RLL") {
			return fmt.Sprintf("routine %s (%s)", r.Name, r.Type)
		}
		for _, rg := range r.Rungs {
			if !names.in(rg.Text) {
				continue
			}
			terms, err := l5x.ParseRung(rg.Text)
			if where := hit(rg, terms, err == nil, names, readsOther); where != "" {
				return where + " of routine " + r.Name
			}
		}
		return ""
	}

	if rt.sc.routine == nil {
		// An Add-On Instruction's local: its own routines see it (Prescan,
		// EnableInFalse, Postscan beside Logic), and its parameters.
		list := rt.paramNames(base)
		for _, n := range list {
			if p, ok := rt.sc.params[n]; ok {
				return why + "the parameter " + p.Name + ", which every caller can write"
			}
		}
		names := newTagNames(list)
		if where := here(names); where != "" {
			return why + where
		}
		for _, a := range rt.im.file.Controller.AOIs {
			if "AOI:"+a.Name != rt.sc.owner {
				continue
			}
			for _, r := range a.Routines {
				if strings.EqualFold(r.Name, "Logic") {
					continue
				}
				if where := other(r, names); where != "" {
					return why + where
				}
			}
		}
		return ""
	}

	x := rt.im.aliases()
	tags := x.reach(rt.sc.routine.Owner, base)
	if where := here(newTagNames(rt.aliasNames(base))); where != "" {
		return why + where
	}
	// message: a MESSAGE tag's parameters name the data it sends or fills.
	message := func(list []*l5x.Tag, names tagNames) string {
		for _, tg := range list {
			if tg.Message == nil {
				// An array of MESSAGE or a UDT with a MESSAGE member: its
				// parameters are not read, so nothing says what they name.
				if rt.im.holdsMessage(tg.DataType, 0) {
					return "the message tag " + tg.Name + ", whose parameters are not read"
				}
				continue
			}
			// Only LocalElement: RemoteElement is the far device's tag.
			for _, a := range tg.Message {
				if a.Name.Local == "LocalElement" && names.in(a.Value) {
					return "the message " + tg.Name
				}
			}
		}
		return ""
	}
	if where := message(rt.im.file.Controller.Tags, newTagNames(x.namesIn("", tags))); where != "" {
		return why + where
	}
	for _, p := range rt.im.file.Controller.Programs {
		names := newTagNames(x.namesIn(p.Name, tags))
		if len(names.names) == 0 {
			continue
		}
		for _, r := range p.Routines {
			if r == rt.sc.routine {
				continue
			}
			if where := other(r, names); where != "" {
				if !strings.EqualFold(p.Name, rt.sc.routine.Owner) {
					where += " in program " + p.Name
				}
				return why + where
			}
		}
		if where := message(p.Tags, names); where != "" {
			return why + where
		}
	}
	return ""
}

// holdsMessage: data type dt is MESSAGE, or a user type with a member that
// is (down a few levels).
func (im *importer) holdsMessage(dt string, depth int) bool {
	if strings.EqualFold(dt, "MESSAGE") {
		return true
	}
	if depth > 4 {
		return false
	}
	for _, d := range im.file.Controller.DataTypes {
		if strings.EqualFold(d.Name, dt) {
			for _, m := range d.Members {
				if im.holdsMessage(m.DataType, depth+1) {
					return true
				}
			}
		}
	}
	return false
}
