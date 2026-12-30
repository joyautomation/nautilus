package writer

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/fbcatalog"
	"github.com/joyautomation/nautilus/lang/fbd"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/lang/lint"
	"github.com/joyautomation/nautilus/lang/st"
	"github.com/joyautomation/nautilus/logix/fbdmap"
	"github.com/joyautomation/nautilus/logix/pragma"
)

// The FBD writer: a nautilus .fbd program as a Logix FBD routine. Each
// network is a sheet; a variable read is an IRef, a coil an ORef, a
// function a Block named for its wire (the wire is the block's backing
// tag), an instance call a Block or an AddOnInstruction on the
// instance's tag, a wire read in a later network an OCon/ICon pair, a
// read of an output before its block runs a FeedbackWire, and a NOT on a
// line a BNOT. logix/fbdmap is the table both ways, so an imported
// routine writes back as the blocks it came from. Positions come from
// the (* @layout relative *) block, which the import fills with Studio's
// own; an element with none is placed by its column in the diagram.
//
// A block's stored setting (an unwired pin's value: a TONR's PRE, a
// BAND's stored In1) lives in its backing tag's Data, where Studio keeps
// it: an instance initializer (`t : TON := (PT := T#5S)`) and a pure
// block's literal input go there, never onto the pin as a literal, which
// would override an operator's tuning every scan. A literal the
// (* @literal-refs *) block lists is the exception: an IRef Studio drew
// (the import writes the list).

const (
	ruleFBD = "logix/fbd" // an FBD element with no Logix FBD form
)

// fbdKinds is Studio's element order on a sheet: it refuses another.
var fbdKinds = []string{"IRef", "ORef", "ICon", "OCon", "Block", "AddOnInstruction"}

type fbdEl struct {
	kind     string // IRef ORef ICon OCon Block AddOnInstruction
	id       int
	x, y     int
	placed   bool
	layer    int
	operand  string // IRef/ORef operand; Block/AOI backing tag
	typ      string // Block instruction
	name     string // ICon/OCon connector; AOI definition
	visible  map[string]bool
	pinOrder []string // the instruction's pins in Studio's order, for VisiblePins
}

type fbdLine struct {
	from      *fbdEl
	fromParam string
	to        *fbdEl
	toParam   string
	feedback  bool
}

type fbdPage struct {
	number int
	desc   string
	els    []*fbdEl
	lines  []fbdLine
	chips  map[string]*fbdEl // IRef/ICon by label@position, for fan-out
	bnots  map[string]*fbdEl // BNOT by wire name or source
}

// fbdTag is a context tag: a backing tag carries its Data.
type fbdTag struct {
	name, dataType string
	scope          string // "" controller
	data           []fbdMember
	aoi            []aoiMember // an Add-On Instruction instance's (aoidata.go)
	value          string      // a scalar's initial value, Logix-spelled ("" none)
	dim            int         // an array's element count (0 a scalar)
	// set is what the source's initializer (or a global instance's
	// manifest init:) states, member by member: the stored settings an
	// online edit cannot change (WriteFBDOnline).
	set []fbdSetting
	// own is set for a program tag the project marks (Options.ProgramTags).
	own *fbdOwn
	// desc is the description the program's own declaration gives the tag
	// (its trailing comment, declDescriptions); a marked tag's is the
	// project's (own).
	desc string
	// def is the ladder and ST writer's definition of a program tag with
	// an array's or a structure's start values (declareOwnedData).
	def *tagDef
}

// fbdSetting is one stored setting the source states: the backing tag's
// or Add-On Instruction parameter's member, the name the source gives it,
// and its value in the Decorated spelling.
// fbdOwn is what the project says about a program tag the import named
// <Program>_<Tag> (Options.ProgramTags): its description and Logix
// attributes (progtags.go).
type fbdOwn struct {
	desc  string
	attrs TagAttrs
}

type fbdSetting struct {
	member, pin, value string
	time               bool // the source's value is a TIME (milliseconds in the data)
	call               bool // a literal on the call's pin, not an initializer's
}

type fbdMember struct{ name, typ, value string }

// backingMembers is each backing type's Decorated members with Studio's
// new-tag values (from v38 exports).
var backingMembers = map[string][]fbdMember{
	"FBD_COMPARE":     {{"EnableIn", "BOOL", "1"}, {"SourceA", "REAL", "0.0"}, {"SourceB", "REAL", "0.0"}, {"EnableOut", "BOOL", "1"}, {"Dest", "BOOL", "0"}},
	"FBD_MATH":        {{"EnableIn", "BOOL", "1"}, {"SourceA", "REAL", "0.0"}, {"SourceB", "REAL", "0.0"}, {"EnableOut", "BOOL", "1"}, {"Dest", "REAL", "0.0"}},
	"SELECT":          {{"EnableIn", "BOOL", "1"}, {"In1", "REAL", "0.0"}, {"In2", "REAL", "0.0"}, {"SelectorIn", "BOOL", "0"}, {"EnableOut", "BOOL", "1"}, {"Out", "REAL", "0.0"}},
	"FBD_BOOLEAN_AND": boolMembers(8, "1"),
	"FBD_BOOLEAN_OR":  boolMembers(8, "0"),
	"FBD_BOOLEAN_XOR": boolMembers(2, "0"),
	"FBD_BOOLEAN_NOT": {{"EnableIn", "BOOL", "1"}, {"In", "BOOL", "0"}, {"EnableOut", "BOOL", "1"}, {"Out", "BOOL", "1"}},
	"FBD_ONESHOT":     {{"EnableIn", "BOOL", "1"}, {"InputBit", "BOOL", "0"}, {"EnableOut", "BOOL", "1"}, {"OutputBit", "BOOL", "0"}},
	"DOMINANT_SET":    {{"EnableIn", "BOOL", "1"}, {"Set", "BOOL", "0"}, {"Reset", "BOOL", "0"}, {"EnableOut", "BOOL", "1"}, {"Out", "BOOL", "0"}, {"OutNot", "BOOL", "1"}},
	"DOMINANT_RESET":  {{"EnableIn", "BOOL", "1"}, {"Set", "BOOL", "0"}, {"Reset", "BOOL", "0"}, {"EnableOut", "BOOL", "1"}, {"Out", "BOOL", "0"}, {"OutNot", "BOOL", "1"}},
	"FBD_TIMER":       {{"EnableIn", "BOOL", "1"}, {"TimerEnable", "BOOL", "0"}, {"PRE", "DINT", "0"}, {"Reset", "BOOL", "0"}, {"EnableOut", "BOOL", "1"}, {"ACC", "DINT", "0"}, {"EN", "BOOL", "0"}, {"TT", "BOOL", "0"}, {"DN", "BOOL", "0"}},
}

func boolMembers(n int, in string) []fbdMember {
	out := []fbdMember{{"EnableIn", "BOOL", "1"}}
	for i := 1; i <= n; i++ {
		out = append(out, fbdMember{"In" + strconv.Itoa(i), "BOOL", in})
	}
	return append(out, fbdMember{"EnableOut", "BOOL", "1"}, fbdMember{"Out", "BOOL", "0"})
}

// defaultVisible is the pins Studio shows on a new block; a wired pin is
// always shown too (Studio drops a wire to a hidden pin).
var defaultVisible = map[string][]string{
	"BAND": {"In1", "In2", "Out"}, "BOR": {"In1", "In2", "Out"}, "BXOR": {"In1", "In2", "Out"}, "BNOT": {"In", "Out"},
	"EQ": {"SourceA", "SourceB", "Dest"}, "NE": {"SourceA", "SourceB", "Dest"}, "GT": {"SourceA", "SourceB", "Dest"},
	"GE": {"SourceA", "SourceB", "Dest"}, "LT": {"SourceA", "SourceB", "Dest"}, "LE": {"SourceA", "SourceB", "Dest"},
	"ADD": {"SourceA", "SourceB", "Dest"}, "SUB": {"SourceA", "SourceB", "Dest"}, "MUL": {"SourceA", "SourceB", "Dest"}, "DIV": {"SourceA", "SourceB", "Dest"},
	"SEL": {"In1", "In2", "SelectorIn", "Out"}, "OSRI": {"InputBit", "OutputBit"}, "OSFI": {"InputBit", "OutputBit"},
	"SETD": {"Set", "Reset", "Out"}, "RESD": {"Set", "Reset", "Out"}, "TONR": {"TimerEnable", "PRE", "Reset", "DN"},
}

var convRe = regexp.MustCompile(`^(?:[A-Z]+_)?TO_[A-Z]+$`)

// fbdWriter holds one program's lowering.
type fbdWriter struct {
	prag      map[int]pragma.Found    // @logix pragmas by declaration line
	progAttrs map[string]pragma.Found // a program tag's pragma, by lower-case name
	cs        *constScope             // presetScope, built once
	src       string
	m         *fbd.Model
	opts      Options
	nodes     map[string]*fbd.Node
	in        map[string][]*fbd.Edge // edges into a node
	vars      map[string]fbd.VarDecl // by lower-case name
	wires     map[string]fbd.Wire    // by name
	pages     []*fbdPage
	pageOf    map[int]*fbdPage // network number -> page
	els       map[string]*fbdEl
	tags      map[string]*fbdTag // by lower-case name
	tagOrder  []string
	names     map[string]bool // lower-case names taken, for generated tags
	diags     []Diag
	warns     []Diag                    // written on purpose, not as nautilus would (Options.Warn)
	icons     map[string]bool           // wires read in another network
	fbTypes   map[string]fbcatalog.Type // the blocks in scope, by upper-case name
	ownUsed   map[string]bool           // the (* @own-boxes *) entries a read was drawn from
	ownNot    map[string]string         // entries whose read rides a NOT wire another block drew first
	allows    []lint.TargetAllow        // the @allow pragmas that switch a Logix warning off
	promoted  map[string]string         // lower-case promoted name → program tag (promoted.go)
}

func (w *fbdWriter) diag(line int, format string, a ...any) {
	w.diagRule(ruleFBD, line, format, a...)
}

// warn records what the writer writes on purpose but not as nautilus would,
// for check and the editor (CheckProgramWarnings) and a write's Options.Warn.
func (w *fbdWriter) warn(rule string, line int, format string, a ...any) {
	if w.opts.Quiet[rule] || allowed(w.allows, rule, line) {
		return
	}
	d := Diag{Rule: rule, Line: line, Message: fmt.Sprintf(format, a...)}
	w.warns = append(w.warns, d)
	if w.opts.Warn != nil {
		w.opts.Warn(tagged(rule, d.Message))
	}
}

func (w *fbdWriter) diagRule(rule string, line int, format string, a ...any) {
	d := Diag{Rule: rule, Line: line, Message: fmt.Sprintf(format, a...)}
	for _, p := range w.diags {
		if p == d {
			return
		}
	}
	w.diags = append(w.diags, d)
}

// lowerFBD turns a .fbd program into sheets and the tags they name.
func lowerFBD(src string, opts Options) (*fbdWriter, error) {
	m, err := fbd.GraphWithLibs(src, opts.Libs)
	if err != nil {
		return nil, err
	}
	if m.Name == "" || m.Block {
		return nil, fmt.Errorf("logix writer: an FBD routine is a PROGRAM's body; this source declares none")
	}
	opts = opts.withDefaults(m.Name)
	w := &fbdWriter{src: src, m: m, opts: opts, nodes: map[string]*fbd.Node{}, in: map[string][]*fbd.Edge{},
		vars: map[string]fbd.VarDecl{}, wires: map[string]fbd.Wire{}, pageOf: map[int]*fbdPage{},
		els: map[string]*fbdEl{}, tags: map[string]*fbdTag{}, names: map[string]bool{}, icons: map[string]bool{}, ownUsed: map[string]bool{}, ownNot: map[string]string{}}
	var notes []Diag
	w.allows, notes = logixAllows(src)
	for _, d := range notes {
		w.warns = append(w.warns, d)
		if w.opts.Warn != nil {
			w.opts.Warn(tagged(d.Rule, d.Message))
		}
	}
	// @logix on the program's own VARs: read in declare().
	fs, perrs := pragma.Scan(src)
	for _, e := range perrs {
		w.diagRule(rulePragma, e.Line, "%s", e.Msg)
	}
	w.prag = pragma.ByLine(fs)
	for _, n := range m.Nodes {
		w.nodes[n.ID] = n
	}
	for _, e := range m.Edges {
		w.in[e.To] = append(w.in[e.To], e)
	}
	for _, v := range m.Vars {
		w.vars[strings.ToLower(v.Name)] = v
		w.names[strings.ToLower(v.Name)] = true
	}
	for _, wi := range m.Wires {
		w.wires[wi.Name] = wi
		if v, clash := w.vars[strings.ToLower(wi.Name)]; clash {
			w.diag(v.Line, "wire %s has the name of the %s %s: in Logix a block's wire is its backing tag, so rename the wire", wi.Name, v.Section, v.Name)
		}
		w.names[strings.ToLower(wi.Name)] = true
	}
	w.fbTypes = map[string]fbcatalog.Type{}
	enableOut := enableOutBlocks(opts.Libs)
	for _, t := range m.FBTypes {
		if enableOut[strings.ToUpper(t.Name)] {
			t.Pins = slices.DeleteFunc(slices.Clone(t.Pins), func(p fbcatalog.Pin) bool { return strings.EqualFold(p.Name, "ENO") })
		}
		w.fbTypes[strings.ToUpper(t.Name)] = t
	}
	w.refuseEnableOut(enableOut)
	w.refuseMerged(src)
	for _, is := range m.OwnBoxIssues {
		w.diag(is.Line, "(* @own-boxes *): %s, so the box it keeps could not be drawn where Studio drew it. Write each entry as r:<place> x,y, once", is.Text)
	}
	w.refuseUnwritable()
	w.pagesFromNetworks()
	w.declare()
	w.checkConstantWrites()
	if err := w.mapPromoted(); err != nil {
		return nil, err
	}
	w.place()
	w.connect()
	w.refuseUnplacedOwnBoxes(src)
	w.connectors()
	return w, nil
}

// refuseMerged refuses a routine whose import drew some of Studio's
// wires on another element's box (the importer's `(* @logix-merged`
// line, RoutineResult.LayoutMerged): writing it would not give Studio's
// drawing. The logic is not in question, and the message says so, naming
// what the line lists. Deleting the line writes the routine with
// nautilus's drawing, an explicit edit the message offers, except for a
// tag written through two ORefs: the program writes it in two statements,
// which no Logix FBD routine can hold, so that refusal stands.
func (w *fbdWriter) refuseMerged(src string) {
	for i, line := range strings.Split(src, "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), "(* @logix-merged")
		if !ok {
			continue
		}
		what := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(rest), "*)"))
		if j := strings.Index(what, ". The logic is the same"); j >= 0 {
			what = what[:j]
		}
		if _, list, ok := strings.Cut(what, ": "); ok {
			what = list // past the count
		}
		var orefs, lost []string
		for _, item := range strings.Split(what, "; ") {
			switch {
			case strings.HasPrefix(item, "ORef "):
				orefs = append(orefs, item)
			case strings.HasSuffix(item, " is read by nothing"):
				lost = append(lost, item+", so it is dropped")
			case strings.HasSuffix(item, " has no box of its own here"), strings.HasSuffix(item, " at more than one place"):
				// The read stays, from a box of its tag's elsewhere.
				lost = append(lost, item+", so it is drawn at a new position")
			default:
				lost = append(lost, item)
			}
		}
		if len(orefs) > 0 {
			w.diag(i+1, "%s was imported from Logix with a tag written through two ORefs in one network (%s). The logic is the same, and nothing in the import is wrong. But nautilus has one coil per tag in a network, and the program writes that tag in two statements, which a Logix FBD routine cannot hold, so %s cannot be written back, with the (* @logix-merged *) line or without it", w.m.Name, strings.Join(orefs, "; "), w.m.Name)
			return
		}
		w.diag(i+1, "%s was imported from Logix with part of Studio's drawing merged. The logic is the same, and nothing in the program or the import is wrong. But nautilus draws one box per tag in a network, so writing %s back would change Studio's drawing: %s. To write it with nautilus's drawing, delete the (* @logix-merged *) line", w.m.Name, w.m.Name, strings.Join(lost, "; "))
		return
	}
}

// refuseUnwritable names what the program does that a Logix FBD routine
// has no form for: an output binding, an instance called twice, a tag
// written by two statements.
func (w *fbdWriter) refuseUnwritable() {
	for _, b := range w.m.Binds {
		if b.Pin == "ENO" {
			w.diag(b.Line, "ENO => %s: a Logix FBD block has no ENO to bind; write the result into logic that needs it", b.Target)
			continue
		}
		w.diag(b.Line, "%s(%s => %s): Logix FBD has no output binding; read the pin after the call instead (%s := %s.%s)", b.From, b.Pin, b.Target, b.Target, b.From, b.Pin)
	}
	insts := make([]string, 0, len(w.m.Calls))
	for inst := range w.m.Calls {
		insts = append(insts, inst)
	}
	sort.Strings(insts)
	for _, inst := range insts {
		if n := w.m.Calls[inst]; n > 1 {
			w.diag(w.vars[strings.ToLower(inst)].Line, "%s is called %d times: a Logix FBD instance is one block, run once a scan; call it once, or declare an instance per call", inst, n)
		}
	}
	for _, n := range w.m.Nodes {
		if n.Kind == "coil" && len(w.in[n.ID]) > 1 {
			w.diag(n.Line, "%s is written by %d statements: Logix FBD runs its ORefs in an order nautilus does not pin; write it once (combine the conditions)", n.Label, len(w.in[n.ID]))
		}
	}
}

func (w *fbdWriter) pagesFromNetworks() {
	if len(w.m.Networks) == 0 {
		p := &fbdPage{number: 1, chips: map[string]*fbdEl{}, bnots: map[string]*fbdEl{}}
		w.pages, w.pageOf[0] = []*fbdPage{p}, p
		return
	}
	for _, n := range w.m.Networks {
		p := &fbdPage{number: n.Number, desc: n.Title, chips: map[string]*fbdEl{}, bnots: map[string]*fbdEl{}}
		w.pages = append(w.pages, p)
		w.pageOf[n.Number] = p
	}
}

func (w *fbdWriter) page(net int) *fbdPage {
	if p, ok := w.pageOf[net]; ok {
		return p
	}
	return w.pages[0]
}

// declare makes the context tags: the header's variables, each
// instance's backing tag with its initializer as Data.
func (w *fbdWriter) declare() {
	var owneds []*ownTag
	defer func() { w.ownedDeclared(owneds); w.declDescriptions() }()
	controller := map[string]bool{}
	for _, n := range w.opts.ControllerScoped {
		controller[strings.ToLower(n)] = true
		// The list is the project's (an import's one target: entries of
		// every program), so a name this program does not declare is
		// another program's; one it declares other than VAR is stale.
		if v, ok := w.vars[strings.ToLower(n)]; ok && !strings.EqualFold(v.Section, "VAR") {
			w.diagRule(ruleVarSection, v.Line, "target.logix.controller-scoped names %s, which is %s, not a VAR: only a program variable moves to controller scope; remove the entry", n, v.Section)
		}
	}
	for _, v := range w.m.Vars {
		w.refuseLogixName(v)
		typ := strings.ToUpper(strings.TrimSpace(v.Type))
		scope := w.opts.Program
		if pf, has := w.prag[v.Line]; has && pf.Kind == "tag" {
			if strings.EqualFold(v.Section, "VAR") && controller[strings.ToLower(v.Name)] {
				w.diagRule(rulePragma, pf.Line, "%s: a controller-scoped tag takes its Logix attributes from the tag file's logix: key, not from a @logix pragma on a VAR (one source per tag); move the attributes there", v.Name)
			} else {
				chk := &lowered{}
				if chk.checkPragmaFor(pf, v.Type, "tag "+v.Name, false, true, "external-access", "radix", "constant") {
					if w.progAttrs == nil {
						w.progAttrs = map[string]pragma.Found{}
					}
					w.progAttrs[strings.ToLower(v.Name)] = pf
				}
				for _, d := range chk.diags {
					w.diagRule(d.Rule, d.Line, "%s", d.Message)
				}
			}
		}
		var owned *ownTag
		switch strings.ToUpper(v.Section) {
		case "VAR_EXTERNAL":
			scope = ""
			var refused bool
			if owned, refused = w.projectProgramTag(v); refused {
				continue
			} else if owned != nil {
				scope = w.opts.Program
			}
		case "VAR":
			if controller[strings.ToLower(v.Name)] {
				scope = ""
			}
		default:
			w.diag(v.Line, "%s %s: only VAR (program tags) and VAR_EXTERNAL (controller tags) have a Logix home", v.Section, v.Name)
			continue
		}
		if logix, d, ok := fbdmap.ForIEC(fbType(typ)); ok && d.Stateful {
			t := w.addTag(v.Name, fbdmap.Backing[logix], scope)
			t.data, t.set = w.instanceData(v, logix, d)
			continue
		}
		if t, known := w.fbTypes[typ]; known && !t.User {
			if isPIDType(typ) {
				w.diagRule(ruleType, v.Line, "%s: the Logix writer does not write a PID in an FBD program yet; call it from an ST program", v.Name)
			} else {
				w.diagRule(ruleType, v.Line, "%s: Logix FBD has no %s block; the instances it runs are %s", v.Name, typ, strings.Join(writableFBs(), ", "))
			}
			continue
		}
		init := strings.TrimSpace(v.Init)
		if owned != nil && owned.data {
			owneds = append(owneds, owned)
			w.declareOwnedData(v, owned)
			continue
		}
		if owned != nil {
			init = owned.init
			owneds = append(owneds, owned)
		}
		if m := arrayRe.FindStringSubmatch(strings.TrimSpace(v.Type)); m != nil {
			w.declareArray(v, m, scope, init)
			continue
		}
		switch {
		case scalarTypes[typ] != "":
			t := w.addTag(v.Name, scalarTypes[typ], scope)
			if init != "" {
				val, ok := literal(typ, init)
				if !ok {
					w.diagRule(ruleInit, v.Line, "%s: initial value %q is not a literal the Logix tag can carry", v.Name, init)
					continue
				}
				t.value = val
			}
		case typ == "TIME":
			t := w.addTag(v.Name, "DINT", scope)
			if init != "" {
				ms, ok := parseTime(init)
				if why := timeWhy(init); !ok && why != "" {
					w.diagRule(ruleInit, v.Line, "%s: %s", v.Name, why)
					continue
				}
				if !ok {
					w.diagRule(ruleInit, v.Line, "%s: initial value %q is not a TIME literal (T#10S, T#1h30m, T#500ms)", v.Name, init)
					continue
				}
				t.value = strconv.FormatInt(ms, 10)
			}
		default:
			if ft, known := w.fbTypes[typ]; known && ft.User {
				// An Add-On Instruction instance the controller has the
				// definition of: its data from its initializer (the import
				// keeps the instance's configuration there), the rest at
				// the declared values. Studio takes a context tag's Data
				// only for a tag it creates; an existing one keeps the
				// plant's values (aoidata.go).
				a, err := catalogAOI(ft)
				var data []aoiMember
				if err == nil {
					data, err = instanceInit(a, v.Name, init, scope == "" && strings.EqualFold(v.Section, "VAR_EXTERNAL"), w.opts.Inits)
				}
				if err != nil {
					w.diagRule(ruleInit, v.Line, "%s: %v", v.Name, err)
					continue
				}
				t := w.addTag(v.Name, strings.TrimSpace(v.Type), scope)
				t.aoi = data
				t.set = aoiSettings(data, init, scope == "" && strings.EqualFold(v.Section, "VAR_EXTERNAL"), v.Name, w.opts.Inits)
				continue
			}
			// A structure: the controller has its type; a context tag
			// names it without Data (Studio takes that).
			if init != "" && (strings.EqualFold(typ, "STRING") || strings.HasPrefix(init, "'")) {
				w.diagRule(ruleInit, v.Line, "%s: a string's initial value is not written in an FBD program yet (#1842); give it its value in a ladder or ST program, or in the tag file's init:", v.Name)
				continue
			}
			if init != "" {
				w.diagRule(ruleInit, v.Line, "%s: no FUNCTION_BLOCK %s is in scope to write this initializer for (an Add-On Instruction's is in a library); a structure's initial values come from the manifest (init: {member: value}), not the declaration", v.Name, strings.TrimSpace(v.Type))
				continue
			}
			w.addTag(v.Name, strings.TrimSpace(v.Type), scope)
		}
	}
}

// refuseLogixName refuses a tag or a type whose name is no name on the
// controller, as the ladder and ST writer does (logixnames.go).
func (w *fbdWriter) refuseLogixName(v fbd.VarDecl) {
	name := v.Name
	if pt, ok := w.opts.ProgramTags[strings.ToLower(name)]; ok {
		name = pt.Name
	}
	if word, ok := l5x.OperatorName(name); ok {
		w.diagRule(ruleName, v.Line, "%s", operatorWhy(v.Name, word))
	} else if was := l5x.LogixName(name); l5x.ReservedWord(was) {
		w.diagRule(ruleName, v.Line, "%s", reservedWhy(v.Name, strings.ToUpper(was)))
	}
	typ := strings.TrimSpace(v.Type)
	if m := arrayRe.FindStringSubmatch(typ); m != nil {
		typ = m[4]
	}
	if why := typeNameWhy(typ); why != "" {
		w.diagRule(ruleName, v.Line, "%s: type %s", v.Name, why)
	}
}

// fbType is the Logix-written form of an instance type: the dialect's
// TONR (a TON with a Reset) is the same TONR.
func fbType(typ string) string {
	if typ == "TONR" {
		return "TON"
	}
	return typ
}

// declareArray makes an array's context tag, a one-dimensional array of an
// elementary type from 0, as Logix has them.
func (w *fbdWriter) declareArray(v fbd.VarDecl, m []string, scope, init string) {
	lo, _ := strconv.Atoi(m[1])
	hi, _ := strconv.Atoi(m[2])
	elem := strings.ToUpper(m[4])
	switch {
	case m[3] != "":
		w.diagRule(ruleArrayShape, v.Line, "%s: multi-dimensional arrays are not in the v1 subset; declare one array per dimension", v.Name)
	case lo != 0:
		w.diagRule(ruleArrayShape, v.Line, "%s: Logix arrays start at 0, this one starts at %d; declare ARRAY [0..%d]", v.Name, lo, hi-lo)
	case init != "":
		w.diagRule(ruleArrayInit, v.Line, "%s: array initializers are not in the v1 subset; the array downloads as zeros, set values from logic or the HMI", v.Name)
	case elem == "BOOL" && (hi+1)%32 != 0:
		w.diagRule(ruleArrayShape, v.Line, "%s: a Logix BOOL array's size must be a multiple of 32; declare ARRAY [0..%d] OF BOOL", v.Name, ((hi+1)/32+1)*32-1)
	case scalarTypes[elem] != "":
		w.addTag(v.Name, scalarTypes[elem], scope).dim = hi + 1
	default:
		// An array of a structure: the controller has the type.
		w.addTag(v.Name, m[4], scope).dim = hi + 1
	}
}

func (w *fbdWriter) addTag(name, dataType, scope string) *fbdTag {
	k := strings.ToLower(name)
	if t, ok := w.tags[k]; ok {
		return t
	}
	t := &fbdTag{name: name, dataType: dataType, scope: scope}
	w.tags[k] = t
	w.tagOrder = append(w.tagOrder, k)
	w.names[k] = true
	return t
}

// members is a backing type's Data with its new-tag values.
func members(dataType string) []fbdMember {
	return append([]fbdMember(nil), backingMembers[dataType]...)
}

func setMember(ms []fbdMember, name, value string) bool {
	for i := range ms {
		if strings.EqualFold(ms[i].name, name) {
			ms[i].value = value
			return true
		}
	}
	return false
}

// instanceData is an instance's backing tag Data: Studio's values, its
// initializer's members over them.
func (w *fbdWriter) instanceData(v fbd.VarDecl, logix string, d fbdmap.Instr) ([]fbdMember, []fbdSetting) {
	ms := members(fbdmap.Backing[logix])
	init := strings.TrimSpace(v.Init)
	if init == "" {
		return ms, nil
	}
	if !strings.HasPrefix(init, "(") || !strings.HasSuffix(init, ")") {
		w.diag(v.Line, "%s: initial value %q is not a (Name := value) list", v.Name, init)
		return ms, nil
	}
	var set []fbdSetting
	for _, item := range splitTop(init[1 : len(init)-1]) {
		k, val, ok := strings.Cut(item, ":=")
		if !ok {
			w.diag(v.Line, "%s: initializer %q is not Name := value", v.Name, item)
			continue
		}
		k, val = strings.TrimSpace(k), strings.TrimSpace(val)
		pin := d.LogixPin(k)
		if pin == "" {
			for out, iec := range d.State {
				if strings.EqualFold(iec, k) {
					pin = out
				}
			}
		}
		if pin == "" {
			w.diag(v.Line, "%s.%s: %s keeps no such setting in its backing tag", v.Name, k, logix)
			continue
		}
		if pin == "PRE" && fbdmap.Backing[logix] == "FBD_TIMER" && timeWhy(val) == "" {
			if x, perr := st.ParseExpr(val); perr == nil {
				if _, why := foldPreset(w.presetScope(), w.declared, x, "TIMER"); why != "" {
					w.diagRule(rulePreset, v.Line, "%s.%s: %s", v.Name, k, why)
					continue
				}
			}
		}
		lit, ok := w.dataLiteral(d.TypeOf(pin), val)
		if !ok {
			if why := timeWhy(val); why != "" {
				w.diag(v.Line, "%s.%s: %s", v.Name, k, why)
				continue
			}
			w.diag(v.Line, "%s.%s: %q is not a value the %s backing tag can carry", v.Name, k, val, logix)
			continue
		}
		setMember(ms, pin, lit)
		_, isTime := parseTime(val)
		set = append(set, fbdSetting{member: pin, pin: k, value: lit, time: isTime})
	}
	return ms, set
}

// dataLiteral is a nautilus literal in the Decorated spelling of a pin
// of type typ: a TIME (a TONR's PT) is DINT milliseconds.
func (w *fbdWriter) dataLiteral(typ, val string) (string, bool) {
	if ms, ok := parseTime(val); ok {
		if typ != "DINT" {
			return "", false
		}
		return strconv.FormatInt(ms, 10), true
	}
	if typ == "REAL" {
		if f, err := strconv.ParseFloat(strings.TrimPrefix(strings.TrimPrefix(val, "REAL#"), "LREAL#"), 64); err == nil {
			return formatReal(f), true
		}
		if n, ok := parseInt(val); ok {
			return formatReal(float64(n)), true
		}
		return "", false
	}
	return literal(typ, val)
}

// splitTop splits a list at its top-level commas.
func splitTop(s string) []string {
	var out []string
	depth, start := 0, 0
	for i, r := range s {
		switch r {
		case '(', '[':
			depth++
		case ')', ']':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, s[start:i])
				start = i + 1
			}
		}
	}
	if strings.TrimSpace(s[start:]) != "" {
		out = append(out, s[start:])
	}
	return out
}

// isConversion reports a type conversion: Logix converts at the pin, so
// the block itself is not written (its line runs straight through).
func isConversion(n *fbd.Node) bool {
	return n != nil && n.Kind == "block" && convRe.MatchString(strings.ToUpper(n.Label))
}

func (w *fbdWriter) pos(n *fbd.Node, el *fbdEl) {
	if n.X != nil && n.Y != nil {
		el.x, el.y, el.placed = *n.X, *n.Y, true
	}
	el.layer = n.Layer
}

// place makes an element for each block, instance and coil.
func (w *fbdWriter) place() {
	for _, n := range w.m.Nodes {
		switch n.Kind {
		case "coil":
			// One ORef per line into it (Logix's ORef has one input).
			for i := range w.in[n.ID] {
				el := &fbdEl{kind: "ORef", operand: n.Label}
				if i == 0 {
					w.pos(n, el)
				}
				el.layer = n.Layer
				w.add(w.page(n.Net), el)
				w.els[n.ID+"#"+strconv.Itoa(i)] = el
			}
		case "block":
			if isConversion(n) {
				continue
			}
			logix, d, ok := fbdmap.ForIEC(n.Label)
			if !ok || d.Stateful {
				w.diag(n.Line, "%s: Logix FBD has no %s block; use one of %s", n.ID, n.Label, strings.Join(writableFns(), ", "))
				continue
			}
			name := n.Wire
			if name == "" {
				name = w.gen(logix)
			}
			el := &fbdEl{kind: "Block", typ: logix, operand: name, visible: map[string]bool{}, pinOrder: memberNames(fbdmap.Backing[logix])}
			w.pos(n, el)
			w.add(w.page(n.Net), el)
			w.els[n.ID] = el
			t := w.addTag(name, fbdmap.Backing[logix], w.opts.Program)
			if t.data == nil {
				t.data = members(t.dataType)
			}
		case "fb":
			v, declared := w.vars[strings.ToLower(n.Label)]
			if !declared {
				w.diag(n.Line, "%s: declare the instance in the header (VAR %s : %s;) so it has a backing tag", n.Label, n.Label, n.Type)
				continue
			}
			typ := strings.ToUpper(strings.TrimSpace(v.Type))
			el := &fbdEl{operand: n.Label, visible: map[string]bool{}}
			if logix, d, ok := fbdmap.ForIEC(fbType(typ)); ok && d.Stateful {
				el.kind, el.typ, el.pinOrder = "Block", logix, memberNames(fbdmap.Backing[logix])
			} else if t, known := w.fbTypes[typ]; known && !t.User {
				w.diag(n.Line, "%s: Logix FBD has no %s block; the instances it runs are %s", n.Label, typ, strings.Join(writableFBs(), ", "))
				continue
			} else {
				el.kind, el.name = "AddOnInstruction", strings.TrimSpace(v.Type)
			}
			w.pos(n, el)
			w.add(w.page(n.Net), el)
			w.els[n.ID] = el
		}
	}
}

// writableFBs are the standard function blocks Logix FBD has a block for.
func writableFBs() []string {
	return []string{"TON", "TONR", "R_TRIG", "F_TRIG", "SR", "RS"}
}

func writableFns() []string {
	var out []string
	for _, fn := range []string{"AND", "OR", "XOR", "NOT", "EQ", "NE", "GT", "GE", "LT", "LE", "ADD", "SUB", "MUL", "DIV", "SEL"} {
		out = append(out, fn)
	}
	return out
}

func memberNames(dataType string) []string {
	var out []string
	for _, m := range backingMembers[dataType] {
		if m.name != "EnableIn" && m.name != "EnableOut" {
			out = append(out, m.name)
		}
	}
	return out
}

func (w *fbdWriter) add(p *fbdPage, el *fbdEl) { p.els = append(p.els, el) }

// gen is a new backing tag's name: <INSTR>_NN, unused.
func (w *fbdWriter) gen(logix string) string {
	for i := 1; ; i++ {
		name := fmt.Sprintf("%s_%02d", logix, i)
		if !w.names[strings.ToLower(name)] {
			w.names[strings.ToLower(name)] = true
			return name
		}
	}
}

// src is where a line starts: an element and its output pin.
type src struct {
	el    *fbdEl
	param string
}

// connect draws every line into a block, an instance or a coil.
func (w *fbdWriter) connect() {
	for _, n := range w.m.Nodes {
		switch n.Kind {
		case "coil":
			for i, e := range w.in[n.ID] {
				to := w.els[n.ID+"#"+strconv.Itoa(i)]
				if to == nil {
					continue
				}
				s, ok := w.source(e, w.page(n.Net), w.declType(n.Label))
				if ok {
					w.line(w.page(n.Net), s, to, "", w.feedback(e))
				}
			}
		case "block", "fb":
			to := w.els[n.ID]
			if to == nil {
				continue
			}
			if n.Kind == "block" {
				w.checkOperands(n, to.typ, fbdmap.Instrs[to.typ])
			}
			p := w.page(n.Net)
			for _, e := range w.in[n.ID] {
				pin, pinType, ok := w.toPin(n, to, e.ToPin)
				if !ok {
					continue
				}
				if to.kind == "Block" && pin == "PRE" && e.Arg != nil && !w.m.LiteralRefs[e.From] && timeWhy(e.Arg.Text) == "" {
					// A timer's PT is folded as in ST and ladder (#1822): a
					// constant no PRE can hold is refused by line.
					if x, perr := st.ParseExpr(e.Arg.Text); perr == nil {
						if _, why := foldPreset(w.presetScope(), w.declared, x, "TIMER"); why != "" {
							w.diagRule(rulePreset, n.Line, "%s: %s.PT: %s", n.ID, to.operand, why)
							continue
						}
					}
				}
				if lit := w.storedLiteral(e); lit != nil && to.kind == "Block" {
					// A literal the drawing gives no place: the import's
					// stored setting, kept in the backing tag.
					v, ok := w.dataLiteral(pinType, lit.Label)
					if why := timeWhy(lit.Label); !ok && why != "" {
						w.diag(lit.Line, "%s: %s.%s: %s", n.ID, to.operand, pin, why)
						continue
					}
					if !ok {
						w.diag(lit.Line, "%s: %s is not a value %s.%s can hold", n.ID, lit.Label, to.operand, pin)
						continue
					}
					t := w.tags[strings.ToLower(to.operand)]
					setMember(t.data, pin, v)
					// A stored setting too: an online edit cannot change
					// it, so deploy compares it with the controller's.
					_, isTime := parseTime(lit.Label)
					t.set = slices.DeleteFunc(t.set, func(s fbdSetting) bool { return strings.EqualFold(s.member, pin) })
					t.set = append(t.set, fbdSetting{member: pin, pin: e.ToPin, value: v, time: isTime, call: true})
					continue
				}
				s, ok := w.source(e, p, pinType)
				if !ok {
					continue
				}
				to.visible[pin] = true
				w.line(p, s, to, pin, w.feedback(e))
			}
		}
	}
}

// feedback reports a line Logix draws as a FeedbackWire: an output read
// before its block runs. A coil read back (a tag the routine writes,
// read on another line) is a plain read of the tag's IRef.
func (w *fbdWriter) feedback(e *fbd.Edge) bool {
	if !e.Feedback {
		return false
	}
	from := w.nodes[e.From]
	return from == nil || from.Kind != "coil"
}

// storedLiteral is the literal chip an edge comes from when it is the
// block's stored setting, else nil: every literal into a block is, but one
// the (* @literal-refs *) block lists, which Logix draws as a literal IRef
// (lang/fbd literalrefs.go). Its position plays no part: a drag or an auto
// layout never changes what the routine does.
func (w *fbdWriter) storedLiteral(e *fbd.Edge) *fbd.Node {
	n := w.nodes[e.From]
	if n == nil || n.Kind != "input" || n.Src == nil || w.m.LiteralRefs[n.ID] || e.Negated {
		return nil
	}
	return n
}

// toPin is the Logix pin an edge into node n lands on.
func (w *fbdWriter) toPin(n *fbd.Node, el *fbdEl, iec string) (pin, typ string, ok bool) {
	if strings.EqualFold(iec, "EN") {
		w.diag(n.Line, "%s: EN := on %s: a Logix FBD block has no enable input; put the condition into the logic", n.Label, n.Label)
		return "", "", false
	}
	if el.kind == "AddOnInstruction" {
		return iec, w.pinType(el.name, iec), true
	}
	d := fbdmap.Instrs[el.typ]
	if n.Kind == "block" {
		// By formal name (SUB(IN2 := H, IN1 := L) is L - H).
		if pin, ok := fnPin(n, el.typ, d, iec); ok {
			return pin, d.TypeOf(pin), true
		}
		w.diag(n.Line, "%s: %s takes %d inputs in Logix (%s); %s is not one of them", n.ID, el.typ, len(d.Ins), strings.Join(ir.FormalNames(strings.ToUpper(n.Label), len(d.Ins)), ", "), iec)
		return "", "", false
	}
	if pin := d.LogixPin(iec); pin != "" {
		return pin, d.TypeOf(pin), true
	}
	if el.typ == "TONR" && strings.EqualFold(iec, "R") {
		return "Reset", "BOOL", true
	}
	w.diag(n.Line, "%s.%s: %s has no such input in Logix", n.Label, iec, el.typ)
	return "", "", false
}

// outPin is the Logix output an IEC output of an instance is (TON's Q is
// DN); neg asks for the negated output (a latch's OutNot).
func outPin(d fbdmap.Instr, iec string, neg bool) string {
	want := "%s." + iec
	if neg {
		want = "NOT " + want
	}
	for k, form := range d.Outs {
		if strings.EqualFold(form, want) {
			return k
		}
	}
	if strings.EqualFold(iec, "ET") {
		for k, form := range d.Outs {
			if strings.Contains(form, "%s.ET") {
				return k
			}
		}
	}
	return ""
}

func valueOut(d fbdmap.Instr) string {
	for k, form := range d.Outs {
		if form == "" {
			return k
		}
	}
	return ""
}

// source is where the line of edge e starts on page p: through a
// conversion (Logix converts at the pin), through a NOT (a BNOT, or a
// latch's OutNot).
func (w *fbdWriter) source(e *fbd.Edge, p *fbdPage, pinType string) (src, bool) {
	from := w.nodes[e.From]
	if from == nil {
		return src{}, false
	}
	if isConversion(from) {
		ins := w.in[from.ID]
		if len(ins) != 1 {
			return src{}, false
		}
		if !w.convertsAtPin(from, ins[0], pinType) {
			return src{}, false
		}
		innerType := ""
		if inner := w.nodes[ins[0].From]; isConversion(inner) {
			// Two conversions: only a preset's TO_TIME(X_TO_DINT(x)),
			// the import's form of a value into PRE. Another chain (a
			// truncating REAL_TO_DINT, then back to REAL) Logix would
			// make once, at the pin, losing the truncation.
			if strings.ToUpper(from.Label) != "TO_TIME" || !strings.HasSuffix(strings.ToUpper(inner.Label), "_TO_DINT") {
				w.diag(from.Line, "%s of %s: Logix FBD converts only at a pin, once, so the inner conversion's rounding would be lost; keep its result in a variable of its type and convert that", from.Label, inner.Label)
				return src{}, false
			}
			innerType = "DINT"
		}
		inner := *ins[0]
		inner.Negated = inner.Negated != e.Negated
		return w.source(&inner, p, innerType)
	}
	var s src
	switch from.Kind {
	case "input", "coil":
		// A coil is read back (a seal-in): the tag, read at the routine's
		// start.
		n := from
		if from.Kind == "coil" {
			n = nil
		}
		if e.Negated && from.Kind == "input" && from.Src != nil && strings.EqualFold(from.Label, "FALSE") && !w.m.LiteralRefs[from.ID] {
			// The import's spelling of a BNOT whose In has no wire (the
			// pin's stored zero): written back unwired, not as an IRef 0.
			return w.bnot(e, src{}, p), true
		}
		if wi, isWire := w.wires[e.Wire]; isWire && e.Negated && wi.Negated && p.bnots["w:"+wi.Name] != nil {
			// The NOT wire is one BNOT, its In wired already from the read
			// another block drew first: a chip made for this read would
			// be an IRef with no wire. An own box here is not used, so it
			// is refused (refuseUnplacedOwnBoxes).
			if _, ok := w.ownBox(e); ok {
				w.ownNot["r:"+e.At] = wi.Name
				return src{}, false
			}
			return src{el: p.bnots["w:"+wi.Name], param: "Out"}, true
		}
		if xy, ok := w.ownBox(e); ok {
			w.ownUsed["r:"+e.At] = true
			s = src{el: w.chipAt(from.Label, n, xy, p)}
			break
		}
		s = src{el: w.chipNamed(from.Label, n, p)}
	case "block":
		el := w.els[from.ID]
		if el == nil {
			return src{}, false
		}
		s = src{el: el, param: valueOut(fbdmap.Instrs[el.typ])}
		el.visible[s.param] = true
	case "fb":
		el := w.els[from.ID]
		if el == nil {
			return src{}, false
		}
		if el.kind == "AddOnInstruction" {
			s = src{el: el, param: e.FromPin}
		} else {
			d := fbdmap.Instrs[el.typ]
			if e.Negated {
				if pin := outPin(d, e.FromPin, true); pin != "" {
					el.visible[pin] = true
					return src{el: el, param: pin}, true
				}
			}
			pin := outPin(d, e.FromPin, false)
			if pin == "" {
				w.diag(from.Line, "%s.%s: %s has no such output in Logix", from.Label, e.FromPin, el.typ)
				return src{}, false
			}
			s = src{el: el, param: pin}
		}
		el.visible[s.param] = true
	default:
		return src{}, false
	}
	if !e.Negated {
		return s, true
	}
	if c, _ := w.valClass(&fbd.Edge{From: e.From, FromPin: e.FromPin}, 0); c != "" && c != clsBool {
		w.diag(from.Line, "NOT of %s, an %s value: Logix's BNOT takes BOOL only (nautilus's NOT of an %s is bitwise); compare it, or use a BOOL", from.Label, classWord(c), classWord(c))
		return src{}, false
	}
	return w.bnot(e, s, p), true
}

// elementary are the types the import converts between at a pin.
var elementary = map[string]bool{"BOOL": true, "SINT": true, "INT": true, "DINT": true, "REAL": true, "LREAL": true}

// convertsAtPin reports whether Logix makes the conversion n itself at
// the pin it feeds, the shapes the import writes for that: X_TO_Y into a
// pin, coil or parameter of type Y (pinType "" when the type is not
// known here, an Add-On Instruction's parameter), TO_TIME into a timer's
// preset, a timer's ET read as ACC. Any other is refused: written
// without it, Logix would compute something else.
func (w *fbdWriter) convertsAtPin(n *fbd.Node, in *fbd.Edge, pinType string) bool {
	fn := strings.ToUpper(n.Label)
	from := w.nodes[in.From]
	if x, y, ok := strings.Cut(fn, "_TO_"); ok && elementary[x] && elementary[y] && pinType == y {
		return true
	}
	switch {
	case fn == "TO_TIME" && pinType == "DINT":
		return true
	case fn == "TIME_TO_DINT" && from != nil && from.Kind == "fb" && strings.EqualFold(in.FromPin, "ET"):
		return true
	case fn == "TIME_TO_DINT" && from != nil && from.Kind == "input" && strings.HasSuffix(strings.ToUpper(from.Label), ".ET"):
		return true
	}
	if pinType == "" {
		w.diag(n.Line, "%s into a pin or tag whose type this file does not declare: Logix FBD converts only at a pin, to the pin's own type; write the result to a variable of that type and read it there", n.Label)
		return false
	}
	w.diag(n.Line, "%s into a %s pin: Logix FBD converts only at a pin, to the pin's own type (a number into a REAL input, a REAL into an integer tag, a timer preset); convert to %s here, or keep the result in a variable of its type and read that", n.Label, pinType, pinType)
	return false
}

// The types of what flows on a line, as nautilus computes it: Logix's
// compare, math and SEL blocks compute in REAL and its boolean blocks take
// BOOL, so an operand nautilus computes another way (DIV(7, 2) is 3 here,
// 3.5 there; AND of two DINTs is bitwise here) is refused, by name. A type
// this file cannot see (a structure's member, an Add-On Instruction's
// output the catalog lacks) is taken as written.
const (
	clsReal = "REAL"
	clsInt  = "INT"
	clsBool = "BOOL"
	clsTime = "TIME"
)

// class is a declared elementary type's class, "" for any other.
func class(typ string) string {
	switch strings.ToUpper(strings.TrimSpace(typ)) {
	case "REAL", "LREAL":
		return clsReal
	case "SINT", "INT", "DINT", "LINT", "USINT", "UINT", "UDINT", "ULINT", "BYTE", "WORD", "DWORD", "LWORD":
		return clsInt
	case "BOOL":
		return clsBool
	case "TIME":
		return clsTime
	}
	return ""
}

// classWord is a class as a diagnostic says it.
func classWord(c string) string {
	if c == clsInt {
		return "integer"
	}
	return c
}

// litClass is a literal's class: a plain whole number is an ANY_INT
// literal, which takes its operands' type in nautilus.
func litClass(lit string) string {
	u := strings.ToUpper(strings.TrimSpace(lit))
	if pre, _, ok := strings.Cut(u, "#"); ok && !strings.ContainsAny(pre, "0123456789") {
		if pre == "T" || pre == "TIME" {
			return clsTime
		}
		return class(pre)
	}
	switch {
	case u == "TRUE" || u == "FALSE":
		return clsBool
	case strings.ContainsAny(u, ".E") && !strings.Contains(u, "#"):
		return clsReal
	}
	return clsInt
}

var arrayOfRe = regexp.MustCompile(`(?i)^ARRAY\s*\[.*\]\s*OF\s+(\w+)$`)

// declType is the exact elementary type of a name read or written (a
// variable, an array element, an instance's pin), "" when it is not one
// this file declares.
func (w *fbdWriter) declType(label string) string {
	base, rest := label, ""
	if i := strings.IndexAny(label, ".["); i > 0 {
		base, rest = label[:i], label[i:]
	}
	v, ok := w.vars[strings.ToLower(base)]
	if !ok {
		return ""
	}
	typ := strings.TrimSpace(v.Type)
	switch {
	case rest == "":
		return strings.ToUpper(typ)
	case strings.HasPrefix(rest, "[") && strings.HasSuffix(rest, "]") && !strings.Contains(rest, "."):
		if m := arrayOfRe.FindStringSubmatch(typ); m != nil {
			return strings.ToUpper(m[1])
		}
	case strings.HasPrefix(rest, ".") && !strings.ContainsAny(rest[1:], ".["):
		return w.pinType(typ, rest[1:])
	}
	return ""
}

// pinType is the declared type of a block's pin (TON's ET is TIME, an Add-On
// Instruction's parameter its catalog type), "" when not known here.
// refuseEnableOut refuses the ENO of an instance whose block's ENO is the
// Add-On Instruction's EnableOut (enableOutBlocks), as a wire from the call
// and as a member read or written by name: Logix has no such parameter, and
// the import reads no wire from EnableOut back.
func (w *fbdWriter) refuseEnableOut(blocks map[string]bool) {
	refuse := func(inst string, line int) {
		t, ok := w.fbTypes[strings.ToUpper(strings.TrimSpace(w.vars[strings.ToLower(inst)].Type))]
		if !ok || !blocks[strings.ToUpper(t.Name)] {
			return
		}
		var pins []string
		for _, p := range t.Pins {
			pins = append(pins, p.Name)
		}
		w.diagRule(ruleMember, line, "%s.ENO: %s has no parameter ENO (parameters: %s)", inst, t.Name, strings.Join(pins, ", "))
	}
	for _, n := range w.m.Nodes {
		if i := strings.LastIndex(n.Label, "."); i > 0 && strings.EqualFold(n.Label[i+1:], "ENO") {
			refuse(n.Label[:i], n.Line)
		}
	}
	for _, e := range w.m.Edges {
		if from := w.nodes[e.From]; from != nil && from.Kind == "fb" && strings.EqualFold(e.FromPin, "ENO") {
			refuse(from.Label, from.Line)
		}
	}
}

func (w *fbdWriter) pinType(fbType, pin string) string {
	t, ok := w.fbTypes[strings.ToUpper(strings.TrimSpace(fbType))]
	if !ok && strings.EqualFold(strings.TrimSpace(fbType), "TONR") {
		t, ok = w.fbTypes["TON"]
	}
	if !ok {
		return ""
	}
	for _, p := range t.Pins {
		if strings.EqualFold(p.Name, pin) {
			return strings.ToUpper(p.Type)
		}
	}
	return ""
}

// valClass is the class of what edge e carries, and whether it is a
// literal (or a block of literals only).
func (w *fbdWriter) valClass(e *fbd.Edge, depth int) (string, bool) {
	from := w.nodes[e.From]
	if from == nil || depth > 32 {
		return "", false
	}
	switch from.Kind {
	case "input":
		if from.Src != nil {
			return litClass(from.Label), true
		}
		if wi, isWire := w.wires[from.Label]; isWire {
			// Another network's wire, read through its connector.
			if alias := w.aliasOf(wi); alias != "" {
				return class(w.declType(alias)), false
			}
			return w.valClass(&fbd.Edge{From: wi.From, FromPin: wi.FromPin}, depth+1)
		}
		return class(w.declType(from.Label)), false
	case "coil":
		return class(w.declType(from.Label)), false
	case "fb":
		v := w.vars[strings.ToLower(from.Label)]
		return class(w.pinType(v.Type, e.FromPin)), false
	case "block":
		fn := strings.ToUpper(from.Label)
		if _, y, ok := strings.Cut(fn, "_TO_"); ok {
			return class(y), false
		}
		if fn == "TO_TIME" {
			return clsTime, false
		}
		logix, d, ok := fbdmap.ForIEC(fn)
		if !ok {
			return "", false
		}
		if d.TypeOf(valueOut(d)) == clsBool {
			return clsBool, false
		}
		// Math and SEL: REAL when an operand is; otherwise what they are.
		out, allLit := clsInt, true
		for _, in := range w.in[from.ID] {
			if pin, ok := fnPin(from, logix, d, in.ToPin); !ok || d.TypeOf(pin) != clsReal {
				continue
			}
			c, lit := w.valClass(in, depth+1)
			switch {
			case c == clsReal:
				return clsReal, false
			case c != clsInt:
				out = ""
			}
			allLit = allLit && lit
		}
		return out, allLit && out == clsInt
	}
	return "", false
}

// fnPin is the Logix input a function's formal input lands on: IN1..INn,
// or SEL's G, IN0, IN1, in the order of the instruction's inputs.
func fnPin(n *fbd.Node, logix string, d fbdmap.Instr, iec string) (string, bool) {
	for i, p := range ir.FormalNames(strings.ToUpper(n.Label), len(d.Ins)) {
		if strings.EqualFold(p, iec) {
			return d.Ins[i], true
		}
	}
	return "", false
}

// checkOperands refuses a block whose operands nautilus computes in another
// type than Logix does: an integer, TIME or BOOL into a REAL pin, a block of
// integer literals only, a non-BOOL into a boolean block.
func (w *fbdWriter) checkOperands(n *fbd.Node, logix string, d fbdmap.Instr) {
	real, anyReal, allIntLit := false, false, true
	for _, e := range w.in[n.ID] {
		pin, ok := fnPin(n, logix, d, e.ToPin)
		if !ok {
			continue
		}
		c, lit := w.valClass(e, 0)
		arg := w.argText(e)
		switch d.TypeOf(pin) {
		case clsBool:
			if c != "" && c != clsBool {
				w.diag(n.Line, "%s into %s: Logix's %s takes BOOL only (nautilus's %s of %s values is bitwise); compare it, or use a BOOL", arg, n.Label, logix, n.Label, classWord(c))
			}
		case clsReal:
			real = true
			switch {
			case c == clsReal:
				anyReal, allIntLit = true, false
			case c == clsInt && lit:
			case c == clsInt && w.isACC(e) && d.TypeOf(valueOut(d)) == clsBool:
				// A compare of the ACC gives the same answer in REAL.
				allIntLit = false
			case c == clsInt && w.isACC(e):
				allIntLit = false
				w.diag(n.Line, "%s is a timer's ACC, a DINT, and Logix's %s computes in REAL where nautilus computes in DINT; compare the ACC instead, or keep the time in a REAL variable and compute with that", arg, n.Label)
			case c == clsInt:
				allIntLit = false
				typ := w.exactType(e)
				w.diag(n.Line, "%s is %s, and Logix's %s computes in REAL: write %s_TO_REAL(%s) so nautilus computes what the controller does", arg, typ, n.Label, typ, arg)
			case c == clsTime:
				allIntLit = false
				w.diag(n.Line, "%s is a TIME, which Logix's %s (a REAL block) cannot take: compare milliseconds, TIME_TO_DINT(...) against a number", arg, n.Label)
			case c == clsBool:
				allIntLit = false
				w.diag(n.Line, "%s is a BOOL, which Logix's %s (a REAL block) cannot take", arg, n.Label)
			default:
				allIntLit = false
			}
		}
	}
	if real && !anyReal && allIntLit && len(w.in[n.ID]) > 0 {
		w.diag(n.Line, "%s of whole numbers only: nautilus computes it in DINT, Logix's %s in REAL; write the numbers as REAL (7.0)", n.Label, logix)
	}
}

// exactType is the integer type an edge carries, for a diagnostic's
// conversion (DINT when it is not one this file declares).
func (w *fbdWriter) exactType(e *fbd.Edge) string {
	typ := ""
	if from := w.nodes[e.From]; from != nil {
		switch from.Kind {
		case "input", "coil":
			typ = w.declType(from.Label)
		case "fb":
			typ = w.pinType(w.vars[strings.ToLower(from.Label)].Type, e.FromPin)
		case "block":
			_, typ, _ = strings.Cut(strings.ToUpper(from.Label), "_TO_")
		}
	}
	if class(typ) != clsInt {
		return "DINT"
	}
	return typ
}

// isACC reports the import's read of a timer's ACC: TIME_TO_DINT(t.ET),
// a DINT Logix reads as the timer's ACC.
func (w *fbdWriter) isACC(e *fbd.Edge) bool {
	from := w.nodes[e.From]
	if !isConversion(from) || strings.ToUpper(from.Label) != "TIME_TO_DINT" || len(w.in[from.ID]) != 1 {
		return false
	}
	in := w.in[from.ID][0]
	src := w.nodes[in.From]
	return src != nil && ((src.Kind == "fb" && strings.EqualFold(in.FromPin, "ET")) || (src.Kind == "input" && strings.HasSuffix(strings.ToUpper(src.Label), ".ET")))
}

// argText is what an edge reads, for a diagnostic.
func (w *fbdWriter) argText(e *fbd.Edge) string {
	if e.Arg != nil && e.Arg.Text != "" {
		return e.Arg.Text
	}
	if n := w.nodes[e.From]; n != nil {
		return n.Label
	}
	return e.From
}

// bnot is the BNOT that inverts s for edge e: the one its wire names
// (BNOT_01 = NOT x), shared by every line that reads it, else one per
// source on the page.
func (w *fbdWriter) bnot(e *fbd.Edge, s src, p *fbdPage) src {
	name, key := "", ""
	if wi, ok := w.wires[e.Wire]; ok && wi.Negated {
		name, key = wi.Name, "w:"+wi.Name
	} else if s.el != nil {
		key = fmt.Sprintf("s:%p.%s", s.el, s.param)
	} else {
		key = fmt.Sprintf("u:%d", len(p.bnots)) // an unfed In: one BNOT per read, never shared
	}
	if el, ok := p.bnots[key]; ok {
		return src{el: el, param: "Out"}
	}
	if name == "" {
		name = w.gen("BNOT")
	}
	el := &fbdEl{kind: "Block", typ: "BNOT", operand: name, visible: map[string]bool{"In": true, "Out": true}, pinOrder: memberNames("FBD_BOOLEAN_NOT")}
	if xy, ok := w.m.Placed["b:w."+name]; ok {
		el.x, el.y, el.placed = xy[0], xy[1], true
	}
	if s.el != nil {
		el.layer = s.el.layer + 1
	}
	w.add(p, el)
	p.bnots[key] = el
	t := w.addTag(name, "FBD_BOOLEAN_NOT", w.opts.Program)
	if t.data == nil {
		t.data = members(t.dataType)
	}
	if s.el != nil {
		w.line(p, s, el, "In", false)
	}
	return src{el: el, param: "Out"}
}

// chip is the IRef (or ICon, for another network's wire) a variable
// chip is written as. Chips of one label at one position are one IRef.
func (w *fbdWriter) chip(n *fbd.Node, p *fbdPage) *fbdEl {
	return w.chipNamed(n.Label, n, p)
}

func (w *fbdWriter) chipNamed(label string, n *fbd.Node, p *fbdPage) *fbdEl {
	at := ""
	if n != nil && n.X != nil {
		at = fmt.Sprintf("%d,%d", *n.X, *n.Y)
	}
	key := label + "@" + at
	if el, ok := p.chips[key]; ok {
		return el
	}
	el := &fbdEl{kind: "IRef", operand: w.operand(label, n)}
	if _, isWire := w.wires[label]; isWire {
		el.kind, el.name, el.operand = "ICon", label, ""
		w.icons[label] = true
	}
	if n != nil {
		w.pos(n, el)
	}
	w.add(p, el)
	p.chips[key] = el
	return el
}

// ownBox is the position of the box Studio drew for this read alone, from
// the (* @own-boxes *) block (lang/fbd ownboxes.go), keyed by the place
// it is read at; the entry counts as drawn.
func (w *fbdWriter) ownBox(e *fbd.Edge) ([2]int, bool) {
	if e.At == "" {
		return [2]int{}, false
	}
	xy, ok := w.m.OwnBoxes["r:"+e.At]
	return xy, ok
}

// chipAt is the IRef (or ICon) for a read with its own box at xy: chips
// of one label at one position are still one IRef.
func (w *fbdWriter) chipAt(label string, n *fbd.Node, xy [2]int, p *fbdPage) *fbdEl {
	key := fmt.Sprintf("%s@%d,%d", label, xy[0], xy[1])
	if el, ok := p.chips[key]; ok {
		return el
	}
	el := &fbdEl{kind: "IRef", operand: w.operand(label, n)}
	if _, isWire := w.wires[label]; isWire {
		el.kind, el.name, el.operand = "ICon", label, ""
		w.icons[label] = true
	}
	if n != nil {
		el.layer = n.Layer
	}
	el.x, el.y, el.placed = xy[0], xy[1], true
	w.add(p, el)
	p.chips[key] = el
	return el
}

// refuseUnplacedOwnBoxes refuses a routine with an (* @own-boxes *)
// entry no read was drawn from: nothing at that place reads a tag any
// more (the text was changed outside the editor), so writing it would
// drop a box Studio drew without a word. An error, like @logix-merged.
func (w *fbdWriter) refuseUnplacedOwnBoxes(src string) {
	lines := strings.Split(src, "\n")
	ids := make([]string, 0, len(w.m.OwnBoxes))
	for id := range w.m.OwnBoxes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		xy := w.m.OwnBoxes[id]
		if w.ownUsed[id] {
			continue
		}
		line := 0
		for i, l := range lines {
			if f := strings.Fields(l); len(f) > 0 && f[0] == id {
				line = i + 1
				break
			}
		}
		if wire := w.ownNot[id]; wire != "" {
			w.diag(line, "(* @own-boxes *) %s: the read it keeps rides the NOT wire %s, which another block reads first; Logix draws that NOT as one BNOT with one input, so the box Studio drew at %d,%d would have no wire. Remove the line and the read is drawn by the BNOT's one input box", id, wire, xy[0], xy[1])
			continue
		}
		w.diag(line, "(* @own-boxes *) %s: nothing at that place reads a tag any more, so the box Studio drew at %d,%d has nowhere to go. Remove the line if that box should go, or put the read back", id, xy[0], xy[1])
	}
}

// operand is a chip's label as a Logix operand: a literal in Logix's
// spelling, an instance's output by its Logix pin (StartDelay.Q is
// StartDelay.DN).
func (w *fbdWriter) operand(label string, n *fbd.Node) string {
	if n != nil && n.Src != nil {
		switch strings.ToUpper(label) {
		case "TRUE":
			return "1"
		case "FALSE":
			return "0"
		}
		if t, ok := typedReal(label); ok {
			return t // REAL#7: the type is nautilus's, Logix has the digits
		}
		if ms, isTime, why := timeLiteral(label); isTime {
			if why != "" {
				w.diag(n.Line, "%s", timeWhy(label))
				return ""
			}
			return strconv.FormatInt(ms, 10)
		}
		return label
	}
	inst, pin, ok := strings.Cut(label, ".")
	if !ok {
		return label
	}
	v, declared := w.vars[strings.ToLower(inst)]
	if !declared {
		return label
	}
	if _, d, ok := fbdmap.ForIEC(fbType(strings.ToUpper(strings.TrimSpace(v.Type)))); ok && d.Stateful {
		if lp := outPin(d, pin, false); lp != "" {
			return inst + "." + lp
		}
	}
	return label
}

func (w *fbdWriter) line(p *fbdPage, s src, to *fbdEl, toParam string, feedback bool) {
	p.lines = append(p.lines, fbdLine{from: s.el, fromParam: s.param, to: to, toParam: toParam, feedback: feedback})
}

// connectors writes an OCon for each wire a later network reads (its ICon
// there), on the wire's own sheet, fed by the wire's source.
func (w *fbdWriter) connectors() {
	for _, wi := range w.m.Wires {
		if !w.icons[wi.Name] {
			continue
		}
		p := w.page(wi.Net)
		if isConversion(w.nodes[wi.From]) {
			w.diag(w.nodes[wi.From].Line, "wire %s is a %s read in another network: a Logix connector carries the value unconverted, so convert where it is read, or keep the result in a variable", wi.Name, w.nodes[wi.From].Label)
			continue
		}
		el := &fbdEl{kind: "OCon", name: wi.Name}
		if xy, ok := w.m.Placed["b:w."+wi.Name]; ok {
			el.x, el.y, el.placed = xy[0], xy[1], true
		}
		e := &fbd.Edge{From: wi.From, FromPin: wi.FromPin, Wire: wi.Name, Negated: wi.Negated}
		if label := w.aliasOf(wi); label != "" {
			wi.FromLabel = label
		}
		if wi.FromLabel != "" {
			e.From = ""
			for _, n := range w.m.Nodes {
				if n.Kind == "input" && n.Label == wi.FromLabel && n.Net == wi.Net {
					e.From = n.ID
					break
				}
			}
			if e.From == "" {
				s := src{el: w.chipNamed(wi.FromLabel, nil, p)}
				if wi.Negated {
					s = w.bnot(e, s, p)
				}
				w.add(p, el)
				w.line(p, s, el, "", false)
				continue
			}
		}
		s, ok := w.source(e, p, "")
		if !ok {
			continue
		}
		if s.el != nil {
			el.layer = s.el.layer + 1
		}
		w.add(p, el)
		w.line(p, s, el, "", false)
	}
}

// aliasOf is the variable a wire only renames (n1 = N), "" for a wire a
// block or instance drives. The model may draw no chip for the variable
// when nothing in the wire's own network reads it: its id still names it.
func (w *fbdWriter) aliasOf(wi fbd.Wire) string {
	if wi.FromLabel != "" {
		return wi.FromLabel
	}
	if n := w.nodes[wi.From]; n != nil {
		if n.Kind == "input" && n.Src == nil {
			return n.Label
		}
		return ""
	}
	if name, ok := strings.CutPrefix(wi.From, "v:"); ok {
		name, _, _ = strings.Cut(name, "#")
		return name
	}
	return ""
}

// layout places an element the drawing gives no position: by column, top
// down, below what is placed.
func (p *fbdPage) layout() {
	next := map[int]int{}
	bottom := 0
	for _, el := range p.els {
		if el.placed && el.y > bottom {
			bottom = el.y
		}
	}
	for _, el := range p.els {
		if el.placed {
			continue
		}
		col := el.layer
		if el.kind == "ORef" || el.kind == "OCon" {
			col++
		}
		if next[col] == 0 {
			next[col] = bottom + 100
		}
		el.x, el.y = 60+col*160, next[col]
		next[col] += 60
	}
}

// visiblePins is a block's VisiblePins: Studio's defaults and every wired
// pin, in the instruction's own order.
func (el *fbdEl) visiblePins() string {
	show := map[string]bool{}
	for _, p := range defaultVisible[el.typ] {
		show[p] = true
	}
	for p := range el.visible {
		show[p] = true
	}
	var out []string
	if el.kind == "Block" {
		for _, p := range el.pinOrder {
			if show[p] {
				out = append(out, p)
			}
		}
		return strings.Join(out, " ")
	}
	for p := range show {
		out = append(out, l5x.LogixName(p))
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}

// emit writes the routine's <FBDContent>, ids in Studio's element order.
func (w *fbdWriter) emit(b *strings.Builder) {
	wr := func(format string, a ...any) {
		fmt.Fprintf(b, format, a...)
		b.WriteByte('\n')
	}
	wr(`<FBDContent SheetSize="Letter - 8.5 x 11 in" SheetOrientation="Landscape">`)
	id := 0
	for _, p := range w.pages {
		p.layout()
		for _, k := range fbdKinds {
			for _, el := range p.els {
				if el.kind == k {
					el.id = id
					id++
				}
			}
		}
	}
	for _, p := range w.pages {
		wr(`<Sheet Number="%d">`, p.number)
		if p.desc != "" {
			wr(`<Description>`)
			wr(`%s`, cdata(p.desc))
			wr(`</Description>`)
		}
		for _, k := range fbdKinds {
			for _, el := range p.els {
				if el.kind != k {
					continue
				}
				switch k {
				case "IRef", "ORef":
					wr(`<%s ID="%d" X="%d" Y="%d" Operand="%s" HideDesc="false"/>`, k, el.id, el.x, el.y, attr(w.logixOperand(el.operand)))
				case "ICon", "OCon":
					wr(`<%s ID="%d" X="%d" Y="%d" Name="%s"/>`, k, el.id, el.x, el.y, attr(el.name))
				case "Block":
					wr(`<Block Type="%s" ID="%d" X="%d" Y="%d" Operand="%s" VisiblePins="%s" HideDesc="false"/>`, el.typ, el.id, el.x, el.y, attr(w.logixOperand(el.operand)), el.visiblePins())
				case "AddOnInstruction":
					wr(`<AddOnInstruction Name="%s" ID="%d" X="%d" Y="%d" Operand="%s" VisiblePins="%s" HideDesc="false"/>`, attr(l5x.LogixName(el.name)), el.id, el.x, el.y, attr(w.logixOperand(el.operand)), el.visiblePins())
				}
			}
		}
		for _, fb := range []bool{false, true} {
			for _, l := range p.lines {
				if l.feedback != fb {
					continue
				}
				tag := "Wire"
				if fb {
					tag = "FeedbackWire"
				}
				s := fmt.Sprintf(`<%s FromID="%d"`, tag, l.from.id)
				if l.fromParam != "" {
					s += fmt.Sprintf(` FromParam="%s"`, attr(l5x.LogixName(l.fromParam)))
				}
				s += fmt.Sprintf(` ToID="%d"`, l.to.id)
				if l.toParam != "" {
					s += fmt.Sprintf(` ToParam="%s"`, attr(l5x.LogixName(l.toParam)))
				}
				wr(`%s/>`, s)
			}
		}
		wr(`</Sheet>`)
	}
	wr(`</FBDContent>`)
}

// emitTags writes the context tags of one scope, a backing tag with its
// Decorated Data.
func (w *fbdWriter) emitTags(b *strings.Builder, scope string, online bool) {
	var list []*fbdTag
	for _, k := range w.tagOrder {
		if t := w.tags[k]; t.scope == scope {
			list = append(list, t)
		}
	}
	if len(list) == 0 {
		return
	}
	wr := func(format string, a ...any) {
		fmt.Fprintf(b, format, a...)
		b.WriteByte('\n')
	}
	wr(`<Tags Use="Context">`)
	for _, project := range list {
		ext, rx, cst := w.tagAttrs(project)
		if project.def != nil && !online {
			emitTag(b, *project.def)
			continue
		}
		t := project.forLogix()
		rdx := radixOrDecimal(t.dataType)
		if rx != "" {
			rdx = rx
		}
		if online {
			// An online edit never writes a value (logix/deploy): each
			// tag as a name and a shape, which Studio takes for a tag it
			// has.
			dims, radix := "", ""
			if t.dim > 0 {
				dims = fmt.Sprintf(` Dimensions="%d"`, t.dim)
			}
			if scalarTypes[strings.ToUpper(t.dataType)] != "" {
				radix = fmt.Sprintf(` Radix="%s"`, rdx)
			}
			wr(`<Tag Name="%s" TagType="Base" DataType="%s"%s%s Constant="%t" ExternalAccess="%s"/>`, attr(t.name), attr(t.dataType), dims, radix, cst, ext)
			continue
		}
		if t.value != "" {
			radix := rdx
			wr(`<Tag Name="%s" TagType="Base" DataType="%s" Radix="%s" Constant="%t" ExternalAccess="%s">`, attr(t.name), attr(t.dataType), radix, cst, ext)
			ownDesc(wr, t)
			wr(`<Data Format="Decorated">`)
			wr(`<DataValue DataType="%s" Radix="%s" Value="%s"/>`, attr(t.dataType), radix, attr(spellInRadix(t.dataType, radix, t.value)))
			wr(`</Data>`)
			wr(`</Tag>`)
			continue
		}
		if t.dim > 0 {
			radix := ""
			if scalarTypes[strings.ToUpper(t.dataType)] != "" {
				radix = fmt.Sprintf(` Radix="%s"`, rdx)
			}
			if t.description() != "" {
				wr(`<Tag Name="%s" TagType="Base" DataType="%s" Dimensions="%d"%s Constant="%t" ExternalAccess="%s">`, attr(t.name), attr(t.dataType), t.dim, radix, cst, ext)
				ownDesc(wr, t)
				wr(`</Tag>`)
				continue
			}
			wr(`<Tag Name="%s" TagType="Base" DataType="%s" Dimensions="%d"%s Constant="%t" ExternalAccess="%s"/>`, attr(t.name), attr(t.dataType), t.dim, radix, cst, ext)
			continue
		}
		if t.aoi != nil {
			wr(`<Tag Name="%s" TagType="Base" DataType="%s" Constant="%t" ExternalAccess="%s">`, attr(t.name), attr(t.dataType), cst, ext)
			ownDesc(wr, t)
			wr(`<Data Format="Decorated">`)
			writeAOIStructure(wr, t.dataType, t.aoi)
			wr(`</Data>`)
			wr(`</Tag>`)
			continue
		}
		if t.data == nil {
			if t.description() != "" {
				wr(`<Tag Name="%s" TagType="Base" DataType="%s" Constant="%t" ExternalAccess="%s">`, attr(t.name), attr(t.dataType), cst, ext)
				ownDesc(wr, t)
				wr(`</Tag>`)
				continue
			}
			wr(`<Tag Name="%s" TagType="Base" DataType="%s" Constant="%t" ExternalAccess="%s"/>`, attr(t.name), attr(t.dataType), cst, ext)
			continue
		}
		wr(`<Tag Name="%s" TagType="Base" DataType="%s" Constant="%t" ExternalAccess="%s">`, attr(t.name), attr(t.dataType), cst, ext)
		ownDesc(wr, t)
		if l5k, full, ok := fbdTimerData(t.dataType, t.data); ok {
			// Studio ignores an FBD_TIMER's Decorated data without its
			// hidden members, and a new timer starts with PRE 0 (measured
			// on Echo, 2026-12-06): its whole data, as Studio exports a
			// new one.
			wr(`<Data Format="L5K">`)
			wr(`<![CDATA[%s]]>`, l5k)
			wr(`</Data>`)
			wr(`<Data Format="Decorated">`)
			wr(`<Structure DataType="FBD_TIMER">`)
			for _, m := range full {
				radix := ""
				switch {
				case m.name == "Status":
					radix = ` Radix="Hex"`
				case m.typ == "DINT":
					radix = ` Radix="Decimal"`
				}
				wr(`<DataValueMember Name="%s" DataType="%s"%s Value="%s"/>`, m.name, m.typ, radix, m.value)
			}
			wr(`</Structure>`)
			wr(`</Data>`)
			wr(`</Tag>`)
			continue
		}
		wr(`<Data Format="Decorated">`)
		wr(`<Structure DataType="%s">`, attr(t.dataType))
		for _, m := range t.data {
			wr(`<DataValueMember Name="%s" DataType="%s" Value="%s"/>`, m.name, m.typ, m.value)
		}
		wr(`</Structure>`)
		wr(`</Data>`)
		wr(`</Tag>`)
	}
	wr(`</Tags>`)
}

// writeFBDRoutine is WriteRoutine's FBD case: a Routine-target partial
// export of the program's FBD body, its tags as context.
func writeFBDRoutine(src string, opts Options) ([]byte, []Diag, error) {
	w, err := lowerFBD(src, opts)
	if err != nil {
		return nil, nil, err
	}
	if len(w.diags) > 0 {
		sort.SliceStable(w.diags, func(i, j int) bool { return w.diags[i].Line < w.diags[j].Line })
		return nil, w.diags, nil
	}
	return w.routine(false), nil, nil
}

// fbdTimerData is a new FBD_TIMER's whole data as Studio writes it (on
// Echo, v38: L5K [1,0,0,0,0,0,0,0,0,4,0,0], EnableOut 0) with the
// preset over it. ok is false for any other type, or for a timer whose
// data sets a member besides PRE: only the preset's place in the packed
// form is known, and that tag keeps the Decorated data alone.
func fbdTimerData(dataType string, data []fbdMember) (l5k string, full []fbdMember, ok bool) {
	if dataType != "FBD_TIMER" {
		return "", nil, false
	}
	pre := "0"
	for _, m := range data {
		def := ""
		for _, d := range backingMembers["FBD_TIMER"] {
			if d.name == m.name {
				def = d.value
			}
		}
		switch {
		case m.name == "PRE":
			pre = m.value
		case m.name != "EnableOut" && m.value != def:
			return "", nil, false
		}
	}
	if _, err := strconv.ParseInt(pre, 10, 32); err != nil {
		return "", nil, false
	}
	full = []fbdMember{
		{"EnableIn", "BOOL", "1"}, {"TimerEnable", "BOOL", "0"}, {"PRE", "DINT", pre}, {"Reset", "BOOL", "0"},
		{"EnableOut", "BOOL", "0"}, {"ACC", "DINT", "0"}, {"EN", "BOOL", "0"}, {"TT", "BOOL", "0"}, {"DN", "BOOL", "0"},
		{"Status", "DINT", "16#0000_0000"}, {"InstructFault", "BOOL", "0"}, {"PresetInv", "BOOL", "0"},
	}
	return "[1,0," + pre + ",0,0,0,0,0,0,4,0,0]", full, true
}

// forLogix is the tag under the controller's names (l5x.LogixName); the
// writer's own table keeps the project's.
func (t *fbdTag) forLogix() *fbdTag {
	out := *t
	out.name, out.dataType = l5x.LogixName(t.name), l5x.LogixName(t.dataType)
	out.aoi = append([]aoiMember(nil), t.aoi...)
	for i := range out.aoi {
		out.aoi[i].Name = l5x.LogixName(out.aoi[i].Name)
	}
	return &out
}

// routine is the Routine-target partial export of the lowered routine;
// online, every context tag without its data.
func (w *fbdWriter) routine(online bool) []byte {
	o := w.opts
	var b strings.Builder
	wr := func(format string, a ...any) {
		fmt.Fprintf(&b, format, a...)
		b.WriteByte('\n')
	}
	wr(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)
	wr(`<RSLogix5000Content SchemaRevision="1.0" SoftwareRevision="%s" TargetName="%s" TargetType="Routine" TargetSubType="FBD" ContainsContext="true" ExportDate="%s" ExportOptions="References NoRawData L5KData DecoratedData Context ProductDefinedTypes IOTags Dependencies ForceProtectedEncoding AllProjDocTrans">`,
		attr(o.SoftwareRevision), attr(o.Routine), attr(o.ExportDate))
	wr(`<Controller Use="Context" Name="%s">`, attr(o.Controller))
	wr(`<DataTypes Use="Context">`)
	seen := map[string]bool{}
	var types []string
	for _, k := range w.tagOrder {
		dt := w.tags[k].dataType
		if !seen[dt] && (backingMembers[dt] != nil || scalarTypes[strings.ToUpper(dt)] != "") {
			seen[dt] = true
			types = append(types, dt)
		}
	}
	sort.Strings(types)
	for _, dt := range types {
		wr(`<DataType Name="%s" Family="NoFamily" Class="ProductDefined"/>`, dt)
	}
	wr(`</DataTypes>`)
	w.emitTags(&b, "", online)
	wr(`<Programs Use="Context">`)
	wr(`<Program Use="Context" Name="%s">`, attr(o.Program))
	w.emitTags(&b, o.Program, online)
	wr(`<Routines Use="Context">`)
	wr(`<Routine Use="Target" Name="%s" Type="FBD">`, attr(o.Routine))
	w.emit(&b)
	wr(`</Routine>`)
	wr(`</Routines>`)
	wr(`</Program>`)
	wr(`</Programs>`)
	wr(`</Controller>`)
	wr(`</RSLogix5000Content>`)
	return []byte(b.String())
}

func (w *fbdWriter) declared(name string) bool {
	_, ok := w.vars[strings.ToLower(name)]
	return ok
}

// presetScope is what a constant PT may name: the routine's VAR CONSTANTs
// (read from the source's declarations: the model drops the CONSTANT
// qualifier) and the libraries' constants; any other declared variable is
// the run time's. When the declarations do not parse, every declared name
// is the run time's.
func (w *fbdWriter) presetScope() constScope {
	if w.cs != nil {
		return *w.cs
	}
	cs := constScope{file: &st.Program{}, libs: parsedLibs(w.opts.Libs, ""), opaque: true}
	var decl []string
	for _, l := range strings.Split(w.src, "\n") {
		if strings.EqualFold(strings.TrimSpace(l), "FBD") {
			p, err := st.Parse(strings.Join(decl, "\n") + "\nEND_PROGRAM\n")
			if err == nil {
				cs.blocks, cs.opaque = p.VarBlocks, false
			}
			break
		}
		decl = append(decl, l)
	}
	// The manifest tags win over a library constant of the name, as in ST.
	for name := range w.opts.Tags {
		cs.tags = append(cs.tags, name)
	}
	w.cs = &cs
	return cs
}

// tagAttrs are a context tag's carried ExternalAccess, Radix and Constant: a
// controller-scope tag keeps what its tag file's logix: key says; Logix's own
// default otherwise.
func (w *fbdWriter) tagAttrs(t *fbdTag) (ext, radix string, constant bool) {
	ext = "Read/Write"
	if t.own != nil {
		if t.own.attrs.ExternalAccess != "" {
			ext = attr(t.own.attrs.ExternalAccess)
		}
		return ext, attr(t.own.attrs.Radix), t.own.attrs.Constant
	}
	if t.scope != "" {
		if pf, ok := w.progAttrs[strings.ToLower(t.name)]; ok {
			if pf.ExternalAccess != "" {
				ext = attr(pf.ExternalAccess)
			}
			return ext, attr(pf.Radix), pf.Constant != nil && *pf.Constant
		}
		return ext, "", false
	}
	if a, _, ok := ir.Lookup(w.opts.LogixAttrs, t.name); ok {
		if a.ExternalAccess != "" {
			ext = attr(a.ExternalAccess)
		}
		radix = attr(a.Radix)
		constant = a.Constant
	}
	return ext, radix, constant
}

// typedReal strips the REAL#/LREAL# the import puts on a whole number that
// meets a REAL pin: Logix spells the literal with the digits alone.
func typedReal(label string) (string, bool) {
	for _, p := range []string{"REAL#", "LREAL#"} {
		if len(label) > len(p) && strings.EqualFold(label[:len(p)], p) {
			return label[len(p):], true
		}
	}
	return "", false
}
