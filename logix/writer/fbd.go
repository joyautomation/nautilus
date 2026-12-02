package writer

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/fbd"
	"github.com/joyautomation/nautilus/logix/fbdmap"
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
// block's literal input that the drawing gives no place of its own (the
// import's stored value) go there, never onto the pin as a literal, which
// would override an operator's tuning every scan.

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
	m        *fbd.Model
	opts     Options
	nodes    map[string]*fbd.Node
	in       map[string][]*fbd.Edge // edges into a node
	vars     map[string]fbd.VarDecl // by lower-case name
	wires    map[string]fbd.Wire    // by name
	pages    []*fbdPage
	pageOf   map[int]*fbdPage // network number -> page
	els      map[string]*fbdEl
	tags     map[string]*fbdTag // by lower-case name
	tagOrder []string
	names    map[string]bool // lower-case names taken, for generated tags
	diags    []Diag
	icons    map[string]bool // wires read in another network
}

func (w *fbdWriter) diag(line int, format string, a ...any) {
	d := Diag{Rule: ruleFBD, Line: line, Message: fmt.Sprintf(format, a...)}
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
	w := &fbdWriter{m: m, opts: opts, nodes: map[string]*fbd.Node{}, in: map[string][]*fbd.Edge{},
		vars: map[string]fbd.VarDecl{}, wires: map[string]fbd.Wire{}, pageOf: map[int]*fbdPage{},
		els: map[string]*fbdEl{}, tags: map[string]*fbdTag{}, names: map[string]bool{}, icons: map[string]bool{}}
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
		w.names[strings.ToLower(wi.Name)] = true
	}
	w.pagesFromNetworks()
	w.declare()
	w.place()
	w.connect()
	w.connectors()
	return w, nil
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
	controller := map[string]bool{}
	for _, n := range w.opts.ControllerScoped {
		controller[strings.ToLower(n)] = true
	}
	for _, v := range w.m.Vars {
		typ := strings.ToUpper(strings.TrimSpace(v.Type))
		scope := w.opts.Program
		switch strings.ToUpper(v.Section) {
		case "VAR_EXTERNAL":
			scope = ""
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
			t.data = w.instanceData(v, logix, d)
			continue
		}
		switch {
		case scalarTypes[typ] != "":
			w.addTag(v.Name, scalarTypes[typ], scope)
		case typ == "TIME":
			w.addTag(v.Name, "DINT", scope)
		default:
			// A structure, an AOI instance: the controller has its type;
			// a context tag names it without Data (Studio takes that).
			w.addTag(v.Name, strings.TrimSpace(v.Type), scope)
		}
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
func (w *fbdWriter) instanceData(v fbd.VarDecl, logix string, d fbdmap.Instr) []fbdMember {
	ms := members(fbdmap.Backing[logix])
	init := strings.TrimSpace(v.Init)
	if init == "" {
		return ms
	}
	if !strings.HasPrefix(init, "(") || !strings.HasSuffix(init, ")") {
		w.diag(v.Line, "%s: initial value %q is not a (Name := value) list", v.Name, init)
		return ms
	}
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
		lit, ok := w.dataLiteral(d.TypeOf(pin), val)
		if !ok {
			w.diag(v.Line, "%s.%s: %q is not a value the %s backing tag can carry", v.Name, k, val, logix)
			continue
		}
		setMember(ms, pin, lit)
	}
	return ms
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
			typ := n.Type
			if typ == "" {
				typ = w.vars[strings.ToLower(n.Label)].Type
			}
			typ = strings.ToUpper(strings.TrimSpace(typ))
			el := &fbdEl{operand: n.Label, visible: map[string]bool{}}
			if logix, d, ok := fbdmap.ForIEC(fbType(typ)); ok && d.Stateful {
				el.kind, el.typ, el.pinOrder = "Block", logix, memberNames(fbdmap.Backing[logix])
			} else {
				el.kind, el.name = "AddOnInstruction", strings.TrimSpace(w.vars[strings.ToLower(n.Label)].Type)
				if el.name == "" {
					el.name = n.Type
				}
			}
			if _, declared := w.vars[strings.ToLower(n.Label)]; !declared {
				w.diag(n.Line, "%s: declare the instance in the header (VAR %s : %s;) so it has a backing tag", n.Label, n.Label, n.Type)
			}
			w.pos(n, el)
			w.add(w.page(n.Net), el)
			w.els[n.ID] = el
		}
	}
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
				s, ok := w.source(e, w.page(n.Net), w.typeOf(n.Label))
				if ok {
					w.line(w.page(n.Net), s, to, "", w.feedback(e))
				}
			}
		case "block", "fb":
			to := w.els[n.ID]
			if to == nil {
				continue
			}
			p := w.page(n.Net)
			for _, e := range w.in[n.ID] {
				pin, pinType, ok := w.toPin(n, to, e.ToPin)
				if !ok {
					continue
				}
				if lit := w.storedLiteral(e); lit != nil && to.kind == "Block" {
					// A literal the drawing gives no place: the import's
					// stored setting, kept in the backing tag.
					v, ok := w.dataLiteral(pinType, lit.Label)
					if !ok {
						w.diag(lit.Line, "%s: %s is not a value %s.%s can hold", n.ID, lit.Label, to.operand, pin)
						continue
					}
					setMember(w.tags[strings.ToLower(to.operand)].data, pin, v)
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

// typeOf is a declared variable's elementary type, "" when it has none
// here (a member, an undeclared tag).
func (w *fbdWriter) typeOf(name string) string {
	v, ok := w.vars[strings.ToLower(name)]
	if !ok {
		return ""
	}
	t := strings.ToUpper(strings.TrimSpace(v.Type))
	if elementary[t] {
		return t
	}
	return ""
}

// storedLiteral is the literal chip an edge comes from when the layout
// gives it no position (the import's stored setting), else nil.
func (w *fbdWriter) storedLiteral(e *fbd.Edge) *fbd.Node {
	n := w.nodes[e.From]
	if n == nil || n.Kind != "input" || n.Src == nil || n.X != nil || e.Negated {
		return nil
	}
	return n
}

// toPin is the Logix pin an edge into node n lands on.
func (w *fbdWriter) toPin(n *fbd.Node, el *fbdEl, iec string) (pin, typ string, ok bool) {
	if el.kind == "AddOnInstruction" {
		return iec, "", true
	}
	d := fbdmap.Instrs[el.typ]
	if n.Kind == "block" {
		for i, p := range n.Inputs {
			if strings.EqualFold(p, iec) && i < len(d.Ins) {
				return d.Ins[i], d.TypeOf(d.Ins[i]), true
			}
		}
		w.diag(n.Line, "%s: %s takes at most %d inputs in Logix", n.ID, el.typ, len(d.Ins))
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
				w.diag(from.Line, "%s of %s: Logix FBD converts only at a pin, once; write this conversion another way", from.Label, inner.Label)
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
	case "input":
		if to := w.nodes[e.To]; pinType == "REAL" && from.Src == nil && to != nil && to.Kind == "block" {
			w.realPin(from, e)
		}
		s = src{el: w.chip(from, p)}
	case "coil":
		// A coil read back (a seal-in): the tag, read at the routine's start.
		s = src{el: w.chipNamed(from.Label, nil, p)}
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
	if x, y, ok := strings.Cut(fn, "_TO_"); ok && elementary[x] && elementary[y] && (pinType == "" || pinType == y) {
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
	what := "a pin of that type"
	if pinType != "" {
		what = "a " + pinType + " pin"
	}
	w.diag(n.Line, "%s into %s: Logix FBD converts only at a pin, to the pin's own type (a number into a REAL input, a REAL into an integer tag, a timer preset); write this conversion another way", n.Label, what)
	return false
}

// realPin refuses an integer variable into a REAL pin with no
// conversion: Logix's compare and math blocks compute in REAL, nautilus's
// in the operands' type, so DIV(7, 2) would be 3 here and 3.5 there.
// Written with DINT_TO_REAL, both compute the same.
func (w *fbdWriter) realPin(n *fbd.Node, e *fbd.Edge) {
	base := n.Label
	if i := strings.IndexAny(base, ".["); i > 0 {
		base = base[:i]
	}
	v, ok := w.vars[strings.ToLower(base)]
	if !ok || base != n.Label {
		return
	}
	switch t := strings.ToUpper(strings.TrimSpace(v.Type)); t {
	case "SINT", "INT", "DINT", "LINT", "USINT", "UINT", "UDINT", "ULINT":
		w.diag(n.Line, "%s is %s, and Logix's %s computes in REAL: write %s_TO_REAL(%s) so nautilus computes what the controller does", n.Label, t, w.nodes[e.To].Label, t, n.Label)
	}
}

// bnot is the BNOT that inverts s for edge e: the one its wire names
// (BNOT_01 = NOT x), shared by every line that reads it, else one per
// source on the page.
func (w *fbdWriter) bnot(e *fbd.Edge, s src, p *fbdPage) src {
	name, key := "", ""
	if wi, ok := w.wires[e.Wire]; ok && wi.Negated {
		name, key = wi.Name, "w:"+wi.Name
	} else {
		key = fmt.Sprintf("s:%p.%s", s.el, s.param)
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
	el.layer = s.el.layer + 1
	w.add(p, el)
	p.bnots[key] = el
	t := w.addTag(name, "FBD_BOOLEAN_NOT", w.opts.Program)
	if t.data == nil {
		t.data = members(t.dataType)
	}
	w.line(p, s, el, "In", false)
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
		if ms, ok := parseTime(label); ok {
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
		el := &fbdEl{kind: "OCon", name: wi.Name}
		if xy, ok := w.m.Placed["b:w."+wi.Name]; ok {
			el.x, el.y, el.placed = xy[0], xy[1], true
		}
		e := &fbd.Edge{From: wi.From, FromPin: wi.FromPin, Wire: wi.Name, Negated: wi.Negated}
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
		out = append(out, p)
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
					wr(`<%s ID="%d" X="%d" Y="%d" Operand="%s" HideDesc="false"/>`, k, el.id, el.x, el.y, attr(el.operand))
				case "ICon", "OCon":
					wr(`<%s ID="%d" X="%d" Y="%d" Name="%s"/>`, k, el.id, el.x, el.y, attr(el.name))
				case "Block":
					wr(`<Block Type="%s" ID="%d" X="%d" Y="%d" Operand="%s" VisiblePins="%s" HideDesc="false"/>`, el.typ, el.id, el.x, el.y, attr(el.operand), el.visiblePins())
				case "AddOnInstruction":
					wr(`<AddOnInstruction Name="%s" ID="%d" X="%d" Y="%d" Operand="%s" VisiblePins="%s" HideDesc="false"/>`, attr(el.name), el.id, el.x, el.y, attr(el.operand), el.visiblePins())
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
					s += fmt.Sprintf(` FromParam="%s"`, attr(l.fromParam))
				}
				s += fmt.Sprintf(` ToID="%d"`, l.to.id)
				if l.toParam != "" {
					s += fmt.Sprintf(` ToParam="%s"`, attr(l.toParam))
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
func (w *fbdWriter) emitTags(b *strings.Builder, scope string) {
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
	for _, t := range list {
		if t.data == nil {
			wr(`<Tag Name="%s" TagType="Base" DataType="%s" Constant="false" ExternalAccess="Read/Write"/>`, attr(t.name), attr(t.dataType))
			continue
		}
		wr(`<Tag Name="%s" TagType="Base" DataType="%s" Constant="false" ExternalAccess="Read/Write">`, attr(t.name), attr(t.dataType))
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
	w.emitTags(&b, "")
	wr(`<Programs Use="Context">`)
	wr(`<Program Use="Context" Name="%s">`, attr(o.Program))
	w.emitTags(&b, o.Program)
	wr(`<Routines Use="Context">`)
	wr(`<Routine Use="Target" Name="%s" Type="FBD">`, attr(o.Routine))
	w.emit(&b)
	wr(`</Routine>`)
	wr(`</Routines>`)
	wr(`</Program>`)
	wr(`</Programs>`)
	wr(`</Controller>`)
	wr(`</RSLogix5000Content>`)
	return []byte(b.String()), nil, nil
}
