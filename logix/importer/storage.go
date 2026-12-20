package importer

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/joyautomation/nautilus/lang/fbcatalog"
	"github.com/joyautomation/nautilus/lang/fbd"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/lang/ld"
	"github.com/joyautomation/nautilus/lang/st"
	"github.com/joyautomation/nautilus/logix/pragma"
	"github.com/joyautomation/nautilus/logix/writer"
)

// storage.go: whether a one-shot's storage bit is the one-shot's alone.
// Logix keeps a one-shot's edge memory in a tag any other logic can name;
// nautilus's edges keep their own.

// sharedONS refuses a rung with an ONS whose storage bit anything else
// names. Every form an ONS lowers to (+x, -x, ( P x )) keeps its edge
// memory in nautilus; the header names the bit for the Logix writer
// (carryONS), but nautilus never writes it: whatever reads it would follow
// a tag nothing writes, and whatever writes it would no longer hold the
// one-shot off. A contact counts, unlike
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
		if why == "" {
			why = rt.aliasedStorage(in.Args[0])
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

// aliasedStorage says why a storage bit of the controller's that an alias
// tag reaches is not the one-shot's alone, though no logic names the alias:
// naut check refuses the marker by the same rule, and an HMI may read it.
func (rt *routine) aliasedStorage(st string) string {
	if rt.sc.routine == nil || rt.im.aliases().at(rt.sc.routine.Owner, baseOf(st)).scope != "" {
		return ""
	}
	aliases := map[string]string{}
	for _, t := range rt.im.file.Controller.Tags {
		if target := strings.TrimSpace(t.AliasFor); target != "" {
			aliases[t.Name] = target
		}
	}
	return writer.AliasedStorage(aliases, st)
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
	own    map[scopedTag]bool
	links  map[scopedTag][]scopedTag
	target map[scopedTag]string // what an alias stands for, as it is written
}

func (im *importer) aliases() *aliasIndex {
	if im.aliasIdx != nil {
		return im.aliasIdx
	}
	x := &aliasIndex{own: map[scopedTag]bool{}, links: map[scopedTag][]scopedTag{}, target: map[scopedTag]string{}}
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
			x.target[a] = target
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

// aliasOf is what the alias this routine names b stands for (an Alias
// parameter's in an Add-On Instruction), "" for a tag that is none.
func (rt *routine) aliasOf(b string) string {
	if rt.sc.routine == nil {
		for _, p := range rt.sc.params {
			if strings.EqualFold(p.TagType, "Alias") && strings.EqualFold(p.Name, b) {
				return strings.TrimSpace(p.AliasFor)
			}
		}
		return ""
	}
	x := rt.im.aliases()
	return x.target[x.at(rt.sc.routine.Owner, b)]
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
			if !spansData[strings.ToUpper(in.Mnemonic)] && pragma.Apart(a, st) {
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
	// the scope of the tag a source-protected routine would have to name
	scope := ""
	if f := rt.sc.lookup(base); f != nil && f.tag != nil {
		scope = f.tag.Scope
	}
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
		// a source-protected routine names what it likes of its program
		// and of the controller
		if len(p.EncodedRoutines) > 0 && (scope == "" || strings.EqualFold(scope, p.Name)) {
			return why + "source-protected routine " + p.Name + "/" + p.EncodedRoutines[0].Name + ", which may name it"
		}
	}
	if len(rt.im.file.Controller.EncodedPrograms) > 0 && scope == "" {
		return why + "source-protected program " + rt.im.file.Controller.EncodedPrograms[0].Name + ", which may name it"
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

// splitONS is why a rung with an ONS in a branch leg, not right behind the
// one contact at the head of a leg the rail feeds, keeps its Logix text: in
// nautilus the pulse would need a tag of its own and a rung of its own, and
// the controller has neither.
const splitONS = "a one-shot inside a branch leg, behind more than the one contact at the head of a leg the rail feeds: nautilus would need a pulse tag and a second rung the controller does not have"

// rungsONS is why a rung whose one-shot of a whole condition is carried
// must stay one rung.
const rungsONS = "a one-shot mid-rung on a rung that nautilus would split around a timer, counter or message with logic after it: written back it would be more than the one rung the controller has"

// pulseType is the block an ONS of a whole condition becomes, the IEC
// rising edge: the rung's power drives its CLK and leaves from its Q.
const pulseType = "R_TRIG"

// carryPulse carries the ONS terms[i], which sees the power of the rung so
// far, as the edge block inst:R_TRIG(), its storage bit named in the header
// (@logix ONS inst=st), and returns inst. The writer writes the ONS back on
// the bit, and no tag for the instance. The instance is declared with the
// marker, when the whole rung is carried (lower). behind: something nautilus
// folded ahead of terms already stands on the rung.
//
// The rung is refused, and keeps its Logix text, where the writer would not
// give the same rung back, or nautilus's block would not do what the ONS
// does: in a branch leg, with nothing ahead that can stop the power or
// behind the first-scan bit (the prescan sets the storage bit, so Logix's
// never fires; nautilus's would, once),
// beside another one-shot, ahead of an Add-On Instruction call, or on a rung
// that the import or the writer spells another way (a NOP, a condition that
// drives nothing, coils in series at the rung's end).
func (rt *routine) carryPulse(ons *l5x.Instr, terms []l5x.Term, i int, behind bool) (string, *refusal) {
	if len(ons.Args) != 1 {
		return "", refuse("ONS", "not one operand")
	}
	if len(terms) != len(rt.onRung) || &terms[0] != &rt.onRung[0] {
		return "", refuse("ONS", "%s", splitONS)
	}
	if !behind && !rt.im.stopsPower(terms[:i]) {
		return "", refuse("ONS", "a one-shot with nothing ahead of it that can be false: it never fires on the controller, and nautilus's would on the first scan")
	}
	why := ""
	walkTerms(rt.allRung, func(in *l5x.Instr) {
		switch m := strings.ToUpper(in.Mnemonic); {
		case in == ons || why != "":
		case m == "ONS" || m == "OSR" || m == "OSF":
			why = "a one-shot mid-rung beside another one-shot (" + instrText(in) + ") on the same rung"
		}
	})
	walkTerms(terms[i+1:], func(in *l5x.Instr) {
		if why == "" && rt.im.aois[strings.ToLower(in.Mnemonic)] != nil {
			why = "a one-shot mid-rung ahead of a call of the Add-On Instruction " + in.Mnemonic
		}
	})
	walkTerms(terms[:i], func(in *l5x.Instr) {
		if why == "" && slices.ContainsFunc(in.Args, func(a string) bool { return strings.Contains(strings.ToUpper(a), "S:FS") }) {
			why = "a one-shot mid-rung behind the first-scan bit S:FS: the controller sets the storage bit before that scan, and nautilus's would fire on it"
		}
	})
	if why == "" && rt.endsInCondition([][]l5x.Term{terms}) {
		why = "a one-shot mid-rung on a rung that ends in a condition, which drives nothing"
	}
	if why != "" {
		return "", refuse("ONS", "%s", why)
	}
	st, err := rt.ref(ons.Args[0], "")
	if err != nil {
		return "", err
	}
	rt.markWritten(ons.Args[0])
	inst := rt.pulseName(st)
	rt.pulses[inst] = true
	rt.onsEdges = append(rt.onsEdges, onsEdge{edge: inst, kind: pulseType, carried: true})
	rt.oneShots = append(rt.oneShots, pragma.OneShot{Instr: "ONS", Storage: st, Edge: inst})
	return inst, nil
}

// pulsed reports whether the rung being lowered carries a one-shot of a
// whole condition.
func (rt *routine) pulsed() bool {
	return slices.ContainsFunc(rt.oneShots, func(s pragma.OneShot) bool { return rt.pulses[s.Edge] })
}

// pulseBack refuses a rung carrying a one-shot of a whole condition that the
// Logix writer would not give back as the controller has it, byte for byte:
// it was exact as Logix text. The writer itself is asked, with the rung alone
// in a POU of the declarations it names. One nautilus would not compile is
// refused too.
func (rt *routine) pulseBack(bodies [][]string, want string) *refusal {
	if len(bodies) != 1 {
		return refuse("ONS", "%s", rungsONS)
	}
	body := strings.Join(bodies[0], " ")
	marks, pulses := rt.markers(bodies[0])
	set := rt.im.librarySet()
	one, libs := set.alone(rt.p, outRung{Name: "r0", Body: body, Comment: marks})
	for _, d := range pulses {
		one.declare(d)
	}
	block := ""
	if one.kind == "FUNCTION_BLOCK" {
		block = one.name
	}
	got, err := writer.RungTexts(string(one.source("")), block, rt.sc.promoted, rt.programTags(want), sourcesOf(libs)...)
	if err != nil {
		return refuse("ONS", "a one-shot mid-rung on a rung the Logix writer refuses once it is ladder (%v)", err)
	}
	if !slices.Contains(got, strings.TrimSpace(want)) {
		return refuse("ONS", "a one-shot mid-rung on a rung the Logix writer would spell another way than the controller has it")
	}
	err = set.compiles(string(one.source("")), libs)
	if one.rungs = nil; err != nil && set.compiles(string(one.source("")), libs) == nil { // the rung's own, no library's
		return refuse("ONS", "a one-shot mid-rung on a rung nautilus does not run as ladder yet (%s)", compilerSays(err))
	}
	return nil
}

// programTags is the split program's own tags that the rung text names, by
// the names the project has for them, <Program>_<Tag>: the writer gives them
// their own back.
func (rt *routine) programTags(text string) map[string]writer.ProgramTag {
	refs, err := l5x.RungOperands(text)
	if rt.sc.promoted == "" || err != nil {
		return nil
	}
	own := map[string]writer.ProgramTag{}
	for _, base := range refs.Tags {
		if f := rt.sc.lookup(base); f != nil && f.tag != nil && f.tag.Scope != "" {
			own[strings.ToLower(f.name)] = writer.ProgramTag{Program: rt.sc.promoted, Name: f.tag.Name}
		}
	}
	return own
}

// srcPosRe and pouPosRe are an error's place in the source compiles made
// up: at its head, or after the name of the block it is in
// (FUNCTION_BLOCK Pulser: line 9: …).
var (
	srcPosRe = regexp.MustCompile(`^(?:[a-z]+: )?line \d+(?: col \d+)?: `)
	pouPosRe = regexp.MustCompile(`(\S): line \d+(?: col \d+)?: `)
)

// compiles is why nautilus would not run the ladder source src beside the
// library files it needs, nil when it would. naut check passes the rung
// as Logix text, and would fail it as ladder that does not compile. Only
// what a library declares counts: what is wrong in a block's body is the
// block's own.
func (s *librarySet) compiles(src string, libs []*library) error {
	text, err := ladderST(src, sourcesOf(libs))
	if err != nil {
		return err
	}
	ast, err := st.Parse(text + "\n")
	if err != nil {
		return err
	}
	own := ast.FBDecls // a block's own file is a library too
	if slices.Contains(namesIn(text), "tonr") {
		libs = append(slices.Clone(libs), tonrLib)
	}
	for _, l := range libs {
		d, err := s.declares(l)
		if err != nil {
			return libraryError{err}
		}
		ast.TypeDecls = append(ast.TypeDecls, d.TypeDecls...)
		for _, fb := range d.FBDecls {
			if slices.ContainsFunc(own, func(o *st.FunctionBlockDecl) bool { return strings.EqualFold(o.Name, fb.Name) }) {
				continue
			}
			ast.FBDecls = append(ast.FBDecls, &st.FunctionBlockDecl{Name: fb.Name, VarBlocks: fb.VarBlocks, Pos: fb.Pos})
		}
	}
	_, err = st.Lower(ast)
	return err
}

// tonrLib is what the logix dialect's TONR declares (internal/dialect, which
// this package does not import): no library file of the project has it.
var tonrLib = &library{src: `FUNCTION_BLOCK TONR
VAR_INPUT
    IN    : BOOL;
    PT    : TIME;
    Reset : BOOL;
END_VAR
VAR_OUTPUT
    Q  : BOOL;
    ET : TIME;
END_VAR
END_FUNCTION_BLOCK
`}

// libraryError is a library file that does not parse: nothing can be said of
// the source that needs it.
type libraryError struct{ error }

// declares is what library l declares, read once and kept.
func (s *librarySet) declares(l *library) (*st.Program, error) {
	if l == tonrLib {
		return st.Parse(l.src) // shared by every import: nothing is kept in it
	}
	if l.decls == nil && l.err == nil {
		s.proj.libTexts++
		l.decls, l.err = st.Parse(netBodyRe.ReplaceAllString(fbcatalog.StripComments(l.src), ""))
	}
	return l.decls, l.err
}

// netBodyRe is a ladder or function block diagram body in a source with no
// comments.
var netBodyRe = regexp.MustCompile(`(?ims)^[ \t]*(?:LD|FBD)[ \t]*$.*?^[ \t]*END_(?:LD|FBD)[ \t]*$`)

// alone is a POU of p's with the given rungs alone, the declarations they
// name, and the libraries those need.
func (s *librarySet) alone(p *pou, rungs ...outRung) (*pou, []*library) {
	one := &pou{kind: p.kind, name: p.name, rungs: rungs}
	uses, marks := "", ""
	for _, r := range rungs {
		uses += " " + r.Body
		marks += " " + r.Comment
	}
	named := namesIn(uses + marks)
	for _, d := range p.decls {
		if _, ok := slices.BinarySearch(named, strings.ToLower(d.Name)); ok {
			one.declare(*d)
			uses += " " + d.Type // what the libraries it needs are found by
		}
	}
	return one, s.named(namesIn(uses))
}

// ladderST is src as ST, for analysis only; a source with no ladder is
// returned as it is.
func ladderST(src string, libs []string) (string, error) {
	if !ld.HasBlock(src) {
		return src, nil
	}
	src, _ = ld.AnalysisSource(src)
	netlist, err := ld.Transpile(src, libs...)
	if err != nil {
		return "", err
	}
	return fbd.TranspileLadder(netlist)
}

// namesNear is every name a routine of sc's program or Add-On Instruction
// has or uses, lower-cased: a tag, but also a routine a JSR calls or a
// label. A rung kept as Logix text goes on naming those, and the writer
// refuses a one-shot's instance that such a rung names (namedBeside).
func (im *importer) namesNear(sc *scope) map[string]bool {
	owner, routines := sc.owner, []*l5x.Routine(nil)
	if sc.routine != nil {
		owner = sc.routine.Owner
	}
	if names, ok := im.near[owner]; ok {
		return names
	}
	for _, p := range im.file.Controller.Programs {
		if p.Name == owner {
			routines = p.Routines
		}
	}
	for _, a := range im.file.Controller.AOIs {
		if "AOI:"+a.Name == owner {
			routines = a.Routines
		}
	}
	names := map[string]bool{}
	for _, r := range routines {
		names[strings.ToLower(r.Name)] = true
		for _, n := range namesIn(im.textOf(r)) {
			names[n] = true
		}
	}
	if im.near == nil {
		im.near = map[string]map[string]bool{}
	}
	im.near[owner] = names
	return names
}

// pulseName is the instance of the one-shot on st: <st>_trig, with a number
// when the name is taken. It is made from the storage bit, not the rung, so a
// later import of the same program names it the same when rungs moved.
func (rt *routine) pulseName(st string) string {
	base := pragma.SanitizeIdent(st) + "_trig"
	used := rt.im.namesNear(rt.sc)
	taken := func(n string) bool {
		k := strings.ToLower(n)
		if used[k] || k == "r_trig" || k == "f_trig" {
			return true
		}
		if rt.sc.routine != nil && rt.im.pulses[scopedTag{rt.sc.routine.Owner, k}] {
			return true // another routine's file declares it
		}
		if rt.sc.lookup(n) != nil || rt.im.aois[k] != nil || strings.EqualFold(n, rt.p.name) ||
			slices.ContainsFunc(rt.im.file.Controller.DataTypes, func(d *l5x.DataType) bool { return strings.EqualFold(l5x.Ident(d.Name), n) }) {
			return true
		}
		for d := range rt.p.declIdx {
			if _, name, _ := strings.Cut(d, ":"); name == k {
				return true
			}
		}
		if rt.sc.promoted != "" {
			// the program's other tags, by the names the project gives them
			for _, t := range rt.sc.local {
				if rt.sc.promotes(t) && strings.EqualFold(l5x.Ident(rt.sc.promoted)+"_"+l5x.Ident(t.Name), n) {
					return true
				}
			}
		}
		return false
	}
	name := base
	for k := 2; taken(name); k++ {
		name = fmt.Sprintf("%s%d", base, k)
	}
	return name
}

// carryONS names the storage bit of an ONS the rung lowers to an edge (+x
// for XIC(x)ONS(st), -x for XIO(x)ONS(st)) or to the edge coil ( P y ) for
// <cond>ONS(st)OTE(y). The edge keeps its own memory in nautilus, so st
// would be dropped and the writer would name a storage tag of its own;
// the header names st instead (@logix ONS x=st), and the writer writes
// the ONS on it again. edge is the edge's tag or the coil's output, as
// the rung names it. sharedONS has already refused a bit anything else
// names. A bit with the name the writer gives the storage of an edge on
// edge or on one of the export's names (rt_<rung>_<x>) is the writer's
// own: it is dropped as before, and the writer names it again.
//
// kind is the edge's: + or - for an edge, P for the edge coil. The writer
// hands a tag's markers to its edges in order, so a rung with one-shots of
// two kinds on one tag, one of them carried, keeps its Logix text
// (onsKinds): a reorder of its legs would move a bit from a rising to a
// falling edge. The kind of a writer-named bit, which is dropped, counts
// too: the writer would give a marker to the first edge on the tag,
// whichever kind it is.
func (rt *routine) carryONS(ons *l5x.Instr, kind, edge string, names ...string) *refusal {
	if ons == nil || len(ons.Args) != 1 {
		return refuse("ONS", "not one operand")
	}
	carried := true
	for _, n := range append(names, edge) {
		if pragma.EdgeStorage("ONS", ons.Args[0], n) {
			carried = false
			break
		}
	}
	if !carried {
		elem := kind + edge
		if kind == "P" {
			elem = "( P " + edge + " )"
		}
		rt.noteEdgePart(elem, "ONS", ons.Args[0], append([]string{edge}, names...)...)
	}
	for _, e := range rt.onsEdges {
		if strings.EqualFold(e.edge, edge) && e.kind != kind && (carried || e.carried) {
			return refuse("ONS", "%s", onsKinds)
		}
	}
	if !carried {
		rt.onsEdges = append(rt.onsEdges, onsEdge{edge: edge, kind: kind})
		return nil
	}
	st, err := rt.ref(ons.Args[0], "")
	if err != nil {
		return err
	}
	rt.markWritten(ons.Args[0])
	rt.onsEdges = append(rt.onsEdges, onsEdge{edge: edge, kind: kind, carried: true})
	rt.oneShots = append(rt.oneShots, pragma.OneShot{Instr: "ONS", Storage: st, Edge: edge})
	return nil
}

// onsEdge is an ONS of the rung being lowered: its edge's tag (or the
// edge coil's output), its kind, and whether its storage bit is carried
// (named in the header) or the writer's own (dropped).
type onsEdge struct {
	edge, kind string
	carried    bool
}

// onsKinds is why a rung with one-shots of two kinds on one tag keeps its
// Logix text.
const onsKinds = "one-shots of two kinds on one tag (XIC and XIO, or an edge and an edge coil): their storage bits would be matched to their edges by order alone, and a reorder of the legs would swap them"

// onsIn reports whether a lowered rung body holds the edge an ONS became:
// +edge, -edge or ( P edge ), alone or in a branch, or the block
// edge:R_TRIG().
func onsIn(body []string, edge string) bool {
	re := regexp.MustCompile(`(?:^|[\s\[|])(?:[+-]` + regexp.QuoteMeta(edge) + `|\( P ` + regexp.QuoteMeta(edge) + ` \)|` + regexp.QuoteMeta(edge) + `:R_TRIG\(\))(?:$|[\s\]|])`)
	return slices.ContainsFunc(body, re.MatchString)
}

// edgePart is the rung part of st, a storage bit the writer names for an
// edge on x (pragma.EdgeRungOf). The writer names it from the nautilus
// spelling of x, so that one is tried first: a promoted tag (Main_y) holds
// the export's spelling (y) at its end.
func (rt *routine) edgePart(instr, st, x string) (string, bool) {
	if n, err := rt.ref(x, ""); err == nil {
		if part, ok := pragma.EdgeRungOf(instr, st, n); ok {
			return part, true
		}
	}
	return pragma.EdgeRungOf(instr, st, x)
}

// noteEdgePart records the rung part of the storage bit st of the edge
// elem, the writer's for an edge on one of refs.
func (rt *routine) noteEdgePart(elem, instr, st string, refs ...string) {
	for _, x := range refs {
		if part, ok := rt.edgePart(instr, st, x); ok {
			if rt.edgeParts == nil {
				rt.edgeParts = map[string]string{}
			}
			rt.edgeParts[elem] = part
			return
		}
	}
}

// noteHelperPart records part as the rung part of the edge elem, a
// writer's edge helper the pre-pass folded.
func (rt *routine) noteHelperPart(elem, part string) {
	if rt.edgeParts == nil {
		rt.edgeParts = map[string]string{}
	}
	rt.edgeParts[elem] = part
}

// edgeMarker is the header text naming the rung part of the storage bits
// of the edges in body, when the export's names have one part and it is
// not the rung's own name: the writer then names them as the export does.
// Two parts on one rung have no marker, and their names change.
func (rt *routine) edgeMarker(body []string, rung string) string {
	part := ""
	for elem, p := range rt.edgeParts {
		re := regexp.MustCompile(`(?:^|[\s\[|])` + regexp.QuoteMeta(elem) + `(?:$|[\s\]|])`)
		if !slices.ContainsFunc(body, re.MatchString) {
			continue
		}
		if part != "" && !strings.EqualFold(part, p) {
			return ""
		}
		part = p
		// one Logix edge lowered into two split rungs: the first takes
		// its name, the second is named after itself, as before
		delete(rt.edgeParts, elem)
	}
	if part == "" || strings.EqualFold(pragma.SanitizeIdent(part), pragma.SanitizeIdent(rung)) {
		return ""
	}
	return pragma.EdgeRungMarker(part)
}

// enMarker is the header text naming the rung part of the en_ helpers of
// the calls in body, when the export's names have one part and it is not
// the rung's own name: the writer then names them as the export does. A
// rung has one at most: only its first call folds a helper.
func (rt *routine) enMarker(body []string, rung string) string {
	part := ""
	for call, p := range rt.enParts {
		if slices.ContainsFunc(body, func(b string) bool { return strings.Contains(b, call) }) {
			part = p
		}
	}
	if part == "" || strings.EqualFold(pragma.SanitizeIdent(part), pragma.SanitizeIdent(rung)) {
		return ""
	}
	return pragma.EnRungMarker(part)
}

// dropClashingEdgeRungs takes the edge-rung marker off a rung of the
// routine (its rungs from first on) whose edge bits, named after the rung
// the marker names, would be named as another rung's are: the writer would
// refuse the routine. An export can name two edges that way (rt_r3_x_2 on
// rung 3, the one edge there, and rt_r3_x on rung 6), and the writer names
// a rung's lone edge on x rt_<rung>_x. Without its marker the rung's bits
// are named after the rung itself, and so change name, as before markers.
func (rt *routine) dropClashingEdgeRungs(first int) {
	for again := true; again; {
		again = false
		owner := map[string]int{}
	rungs:
		for k := first; k < len(rt.p.rungs); k++ {
			o := rt.p.rungs[k]
			if o.Skipped != "" {
				continue
			}
			part := pragma.EdgeRung(o.Comment)
			if part == "" {
				part = o.Name
			}
			for _, b := range edgeBits(o.Body, part, o.Comment) {
				j, ok := owner[b]
				if !ok {
					owner[b] = k
					continue
				}
				if j == k {
					continue
				}
				// the later rung gives its marker up first: the earlier
				// keeps the export's names
				for _, m := range []int{k, j} {
					if c := rt.p.rungs[m].Comment; pragma.EdgeRung(c) != "" {
						rt.p.rungs[m].Comment = stripEdgeRung(c)
						again = true
						break rungs
					}
				}
			}
		}
	}
}

// stripEdgeRung is a header comment without its edge-rung marker.
func stripEdgeRung(comment string) string {
	m := pragma.EdgeRungMarker(pragma.EdgeRung(comment))
	i := strings.Index(comment, m)
	if i < 0 {
		return comment
	}
	return strings.TrimSpace(strings.TrimSpace(comment[:i]) + " " + strings.TrimSpace(comment[i+len(m):]))
}

// edgeBits is the storage bits, and the output bits, the Logix writer may
// generate for the edges of a rung body (+x, -x, ( P x ), ( N x )) named
// after the rung part, lower case: rt_<part>_x, a repeat on one rung with
// _2, _3, and each one's _Q. An edge whose storage the header comment
// carries is left out: one per @logix ONS x=st (the writer takes each once,
// and refuses one left over), and an edge coil ( P q ) ( st ) whose st an
// @logix OSR (OSF for ( N q )) names. It may list more than the writer
// makes (a head ONS's _Q), never fewer.
func edgeBits(body, part, comment string) []string {
	ons := map[string]int{}
	pairs := map[string]bool{}
	for _, sh := range pragma.OneShots(comment) {
		if sh.Instr == "ONS" {
			ons[strings.ToLower(sh.Edge)]++
		} else {
			pairs[sh.Instr+" "+strings.ToLower(sh.Storage)] = true
		}
	}
	carried := func(ref string) bool {
		if k := strings.ToLower(ref); ons[k] > 0 {
			ons[k]--
			return true
		}
		return false
	}
	f := strings.Fields(body)
	seen := map[string]int{}
	var out []string
	add := func(kind, ref string) {
		base := strings.ToLower(kind + "_" + pragma.SanitizeIdent(part) + "_" + pragma.SanitizeIdent(ref))
		st := base
		if n := seen[base]; n > 0 {
			st = fmt.Sprintf("%s_%d", base, n+1)
		}
		seen[base]++
		out = append(out, st, st+"_q")
	}
	for i, tok := range f {
		switch {
		case len(tok) > 1 && (tok[0] == '+' || tok[0] == '-') && (tok[1] == '_' || unicode.IsLetter(rune(tok[1]))):
			if carried(tok[1:]) {
				continue
			}
			kind := "rt"
			if tok[0] == '-' {
				kind = "ft"
			}
			add(kind, tok[1:])
		case tok == "(" && i+3 < len(f) && (f[i+1] == "P" || f[i+1] == "N") && f[i+3] == ")":
			instr, kind := "OSR", "rt"
			if f[i+1] == "N" {
				instr, kind = "OSF", "ft"
			}
			if i+6 < len(f) && f[i+4] == "(" && f[i+6] == ")" && pairs[instr+" "+strings.ToLower(f[i+5])] {
				continue
			}
			if f[i+1] == "P" && carried(f[i+2]) {
				continue
			}
			add(kind, f[i+2])
		}
	}
	return out
}
