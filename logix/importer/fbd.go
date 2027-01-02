package importer

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/fbd"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/lang/lint"
	"github.com/joyautomation/nautilus/logix/fbdmap"
	"github.com/joyautomation/nautilus/logix/writer"
)

// A Logix FBD routine becomes a nautilus FBD netlist (lang/fbd): the
// same blocks, wired the same way, in IEC spelling. The writer turns it
// back (logix/writer), so the mapping is chosen to run both ways:
//
//	Logix                         nautilus
//	Sheet n (Description d)       NETWORK 'd'
//	IRef Tag / IRef 5             Tag / 5, where a pin reads it
//	ORef Tag                      Tag := <source>
//	OCon C … ICon C               C = <source> … C, read in a later network
//	Block BAND, backing BAND_01   BAND_01 = AND(a, b)
//	Block TONR, backing T1        T1(IN := en, PT := TO_TIME(pre))  (T1 : TON)
//	AddOnInstruction A, inst V    V(In1 := a)  (V : A), outputs V.Out1
//
// A block with no state of its own (BAND, EQ, MUL …) is a FUNCTION: a
// named wire, its name the backing tag's, so the writer gives the same
// tag back. A block with state (TONR, OSRI, SETD, RESD) is the IEC
// function block that does the same (TON, R_TRIG, SR, RS) and an AOI is
// its FUNCTION_BLOCK: an instance named for the backing tag. A pin no
// wire feeds keeps the value stored in the backing tag in Logix: on an
// instance the argument is left out, which IEC reads the same way (the
// instance keeps its input); on a function the stored value becomes a
// literal argument, or is dropped where it changes nothing (an AND's
// TRUE, an OR's FALSE).
//
// What has no such form is refused by name, and the routine is then
// incomplete (Project.RoutineResults): an instruction outside the table,
// a wired pin the mapped block has no home for, a feedback wire from a
// function, a JSR in a routine with logic.
//
// One difference the netlist cannot show: Logix reads every IRef once,
// at the start of the routine. A read of a tag the same routine writes
// earlier sees last scan's value in Logix and this scan's in a nautilus
// network. The writer brings the Logix reading back, so the controller
// runs what it ran; a nautilus simulation of the routine does not, and
// the import says which routines that touches (latchReads).

func pinIn(list []string, pin string) (string, bool) {
	for _, p := range list {
		if strings.EqualFold(p, pin) {
			return p, true
		}
	}
	return "", false
}

func mapKey(m map[string]string, pin string) (string, string, bool) {
	for k, v := range m {
		if strings.EqualFold(k, pin) {
			return k, v, true
		}
	}
	return "", "", false
}

// isDispatcher reports a routine that only calls others: JSRs and
// comments, no logic. Every FBD MainRoutine in the corpus the importer
// was built on is one.
func isDispatcher(body *l5x.FBDBody, routines []*l5x.Routine) bool {
	// Each JSR must call a routine of the program, each once: a task
	// order runs a program once per scan, so a routine called twice (or
	// one the program does not have) is not an order.
	seen := map[string]bool{}
	for _, name := range dispatchOrder(body) {
		k := strings.ToLower(name)
		found := false
		for _, r := range routines {
			found = found || strings.EqualFold(r.Name, name)
		}
		if seen[k] || !found {
			return false
		}
		seen[k] = true
	}
	jsr := 0
	for _, sh := range body.Sheets {
		if len(sh.Wires) > 0 {
			return false
		}
		for _, el := range sh.Elements {
			switch el.Kind {
			case "JSR":
				jsr++
			case "TextBox":
			default:
				return false
			}
		}
	}
	return jsr > 0
}

// dispatchOrder is the routines a dispatcher calls, in the order it
// calls them: sheet by sheet, each sheet left to right (measured on
// Echo: unwired JSRs run by X, not by export order or ID).
func dispatchOrder(body *l5x.FBDBody) []string {
	var out []string
	for _, sh := range body.Sheets {
		var jsrs []l5x.FBDElement
		for _, el := range sh.Elements {
			if el.Kind == "JSR" {
				jsrs = append(jsrs, el)
			}
		}
		sort.SliceStable(jsrs, func(a, b int) bool { return leftOf(jsrs[a], jsrs[b], a, b) })
		for _, el := range jsrs {
			out = append(out, el.Routine)
		}
	}
	return out
}

// fbdLowering is one FBD routine's translation state.
type fbdLowering struct {
	rt      *routine
	routine *l5x.Routine
	body    *l5x.FBDBody
	// conn maps a connector name (lower-cased) to its wire name and type.
	conn map[string]fbdValue
	// wires holds every wire name the netlist defines, lower-cased.
	wires map[string]bool
	// stmts is the netlist, network by network.
	nets []fbdNet
	// refused collects the reasons the routine is incomplete, kinds the
	// same by kind.
	refused []string
	kinds   []string
	// emptyText counts the empty TextBoxes left out.
	emptyText int
	usesTONR  bool
	// fn holds the IDs of this sheet's function blocks: a feedback wire
	// from one is refused (a function has no last value to read).
	fn map[string]bool
	// ran holds the instances whose call has been written so far (sheet
	// number and element ID): a value read from one through a feedback
	// wire must not be used after it (fedBack).
	ran map[string]bool
	// staged holds this sheet's connectors and wires until the sheet is
	// carried whole: a refused sheet defines nothing later sheets read.
	stagedConn  map[string]fbdValue
	stagedWires map[string]bool
	sheetNo     int
	// names holds, lower-cased, the nautilus name of every tag and
	// instance the routine names (namesOf): no wire may take one.
	names map[string]bool
	// chips lists each sheet's IRef/ICon reads, in netlist order, for
	// the layout block.
	chips map[int][]*chipUse
	cur   int
	// merged lists the wires the layout draws on another element than
	// Studio's (layoutBlock), one line each, for the report.
	merged []string
	// own is the reads Studio drew from a box of their own that the
	// diagram draws on another, by r: place, at Studio's position: the
	// file's (* @own-boxes *) block (lang/fbd ownboxes.go).
	own map[string][2]int
}

type fbdNet struct {
	title string
	stmts []fbdStmt
	// skipped is why the sheet is not imported, "" when it is.
	skipped string
}

// fbdStmt is one netlist line, with what it reads and writes in Logix
// terms for the latch count: reads are the IRef operands it evaluates
// (through every function wire it inlines), writes the ORef operand or
// the instance it runs.
type fbdStmt struct {
	text   string
	wire   string // the wire this line defines, "" for a coil or a call
	reads  []string
	writes []string
	// id is the diagram id the line draws as (lang/fbd: b:w.<wire>,
	// f:<instance>, c:<target>) and el the Logix element it came from,
	// for the layout block; nil for a comment line.
	id string
	el *l5x.FBDElement
	// line is the line the statement is written on (fbdSource).
	line int
}

// chipUse is one IRef or ICon read where a pin takes it, for the layout
// block: the chip labels the netlist may draw it with (the operand as
// read, and as given to the pin), the element, and the statements
// [lo, hi) of its sheet the read is written in.
type chipUse struct {
	labels []string
	el     *l5x.FBDElement
	lo, hi int
}

// fbdValue is an expression with its type and the IRef operands it
// reads (lower-cased) — inlined function wires carry their reads along.
type fbdValue struct {
	expr  string
	typ   string
	reads []string
	// fb names the instances (ran keys) whose output reaches this value
	// through a feedback wire: last scan's value only until they run.
	fb []string
	// chip is the IRef or ICon element the value is read from, nil for a
	// block's output.
	chip *l5x.FBDElement
}

// fbdRefusal is why a sheet is not imported; kind is the constant
// format it was written from, which names nothing (the corpus check
// counts by it).
type fbdRefusal struct{ reason, kind string }

func (im *importer) lowerFBD(sc *scope, r *l5x.Routine, p *pou) *fbdLowering {
	rt := &routine{im: im, sc: sc, p: p, edges: map[string]string{}, presetVar: map[string]string{}, resetCond: map[string]string{},
		resetRung: map[string]int{}, presetLit: map[string]int64{}, timerReset: map[string]string{},
		enable: map[int][]string{}, refs: map[string]int{}}
	fl := &fbdLowering{rt: rt, conn: map[string]fbdValue{}, wires: map[string]bool{}, ran: map[string]bool{}, chips: map[int][]*chipUse{}, own: map[string][2]int{}}
	body, err := l5x.ParseFBD(r)
	if err != nil {
		fl.refused = append(fl.refused, "the FBD body does not read: "+err.Error())
		fl.kinds = append(fl.kinds, "the FBD body does not read")
		return fl
	}
	fl.body, fl.routine = body, r
	fl.names = fl.namesOf(body)
	for si, sh := range body.Sheets {
		fl.stagedConn, fl.stagedWires, fl.sheetNo, fl.cur = map[string]fbdValue{}, map[string]bool{}, sh.Number, si
		net, why := fl.sheet(si, sh)
		if why != "" {
			fl.refused = append(fl.refused, fmt.Sprintf("sheet %d: %s", sh.Number, why))
			net = fbdNet{title: sh.Description, skipped: why}
		} else {
			for k, v := range fl.stagedConn {
				fl.conn[k] = v
			}
			for k := range fl.stagedWires {
				fl.wires[k] = true
			}
		}
		fl.nets = append(fl.nets, net)
	}
	if fl.emptyText > 0 {
		im.proj.note(sc.owner, -1, "textbox", fmt.Sprintf("%d empty text box(es) left out", fl.emptyText))
	}
	if fl.usesTONR {
		im.usesDialect = true
	}
	p.complete = len(fl.refused) == 0
	if !p.complete {
		p.header = append(p.header,
			fmt.Sprintf("Imported from %s by `naut logix import`: %d sheet(s) not carried (kept as comments, the import's report says why).", sc.owner, len(fl.refused)),
			"This program is NOT deployable until they are rewritten in nautilus.")
	} else {
		p.header = append(p.header, fmt.Sprintf("Imported from %s by `naut logix import`.", sc.owner))
	}
	p.total, p.imported = len(body.Sheets), 0
	for _, n := range fl.nets {
		if n.skipped == "" {
			p.imported++
		}
	}
	for _, why := range fl.refused {
		im.proj.note(sc.owner, -1, "fbd", why)
	}
	if n := fl.latchReads(); n > 0 {
		im.proj.note(sc.owner, -1, "latch", fmt.Sprintf("%d read(s) of a tag this routine writes earlier: Logix reads them at the routine's start (last scan's value), a nautilus run reads this scan's; the controller runs what it ran, a nautilus simulation of this routine does not", n))
		p.latchReads = n
	}
	return fl
}

// sheet lowers one sheet: the elements in data-flow order, each a line.
func (fl *fbdLowering) sheet(si int, sh l5x.FBDSheet) (net fbdNet, why string) {
	defer func() {
		if r := recover(); r != nil {
			ref, ok := r.(fbdRefusal)
			if !ok {
				panic(r)
			}
			net, why = fbdNet{}, ref.reason
			fl.kinds = append(fl.kinds, ref.kind)
		}
	}()
	net.title = sh.Description
	byID := map[string]*l5x.FBDElement{}
	for i := range sh.Elements {
		el := &sh.Elements[i]
		if byID[el.ID] != nil {
			fl.refuse("element ID %s is used twice", el.ID)
		}
		byID[el.ID] = el
	}
	for i := range sh.Elements {
		el := &sh.Elements[i]
		if n := baseOf(el.Operand); (strings.EqualFold(n, "TRUE") || strings.EqualFold(n, "FALSE")) && fl.rt.sc.lookup(n) != nil {
			panic(fbdRefusal{reason: literalTagWhy(n, "this sheet", "sheet"), kind: "true-false-tag"})
		}
	}
	into := map[string][]l5x.FBDWire{} // element ID → the wires that end on it
	deps := map[string]map[string]bool{}
	for _, w := range sh.Wires {
		if byID[w.FromID] == nil || byID[w.ToID] == nil {
			fl.refuse("a wire names an element the sheet does not have")
		}
		into[w.ToID] = append(into[w.ToID], w)
		if !w.Feedback {
			if deps[w.ToID] == nil {
				deps[w.ToID] = map[string]bool{}
			}
			deps[w.ToID][w.FromID] = true
		}
	}
	vals := map[string]map[string]fbdValue{} // element ID → output pin (upper) → value
	fl.fn = map[string]bool{}
	// An instance's outputs are known before it runs: a feedback wire
	// reads them ahead of the call (last scan's value).
	for i := range sh.Elements {
		el := &sh.Elements[i]
		switch el.Kind {
		case "Block":
			if d, ok := fbdmap.Instrs[strings.ToUpper(el.Type)]; ok && !d.Stateful {
				fl.fn[el.ID] = true
			} else if ok {
				vals[el.ID] = instanceOuts(d, l5x.Ident(el.Operand))
			}
		case "AddOnInstruction":
			if a := fl.rt.im.aois[strings.ToLower(el.Name)]; a != nil {
				if f := fl.rt.sc.lookup(el.Operand); f != nil {
					vals[el.ID] = aoiOuts(a, fl.rt.im.instanceName(f))
				}
			}
		}
	}
	for _, el := range fl.order(sh.Elements, deps) {
		// The reads this element's lowering records are written in the
		// statements it returns: the layout matches chips to them by line.
		u0, s0 := len(fl.chips[si]), len(net.stmts)
		switch el.Kind {
		case "IRef", "ICon":
			// Read where a pin reads them.
		case "TextBox":
			if el.Text == "" {
				fl.emptyText++
				continue
			}
			for _, line := range strings.Split(strings.ReplaceAll(el.Text, "\r\n", "\n"), "\n") {
				net.stmts = append(net.stmts, fbdStmt{text: strings.TrimRight("// "+line, " ")})
			}
		case "Block":
			net.stmts = append(net.stmts, fl.block(el, into[el.ID], byID, vals)...)
		case "AddOnInstruction":
			net.stmts = append(net.stmts, fl.aoi(el, into[el.ID], byID, vals))
		case "ORef":
			v := fl.source(el, "", into[el.ID], byID, vals)
			fl.fedBack(v)
			target, typ, _ := fl.operand(el.Operand)
			if err := fl.rt.im.sharedWrite(fl.rt.sc, el.Operand); err != nil {
				panic(fbdRefusal{reason: err.Error(), kind: "operand: " + err.reason})
			}
			c := convert(v, typ)
			fl.use(v, c.expr)
			net.stmts = append(net.stmts, fbdStmt{text: target + " := " + c.expr, reads: v.reads,
				writes: []string{strings.ToLower(el.Operand)}, id: "c:" + target, el: el})
			fl.rt.markWritten(el.Operand)
		case "OCon":
			v := fl.source(el, "", into[el.ID], byID, vals)
			fl.fedBack(v)
			name := l5x.Ident(el.Name)
			_, dup := fl.conn[strings.ToLower(el.Name)]
			if _, again := fl.stagedConn[strings.ToLower(el.Name)]; dup || again {
				fl.refuse("connector %s is written twice", el.Name)
			}
			fl.defineWire(name)
			fl.stagedConn[strings.ToLower(el.Name)] = fbdValue{expr: name, typ: v.typ, reads: v.reads, fb: v.fb}
			fl.use(v, v.expr)
			net.stmts = append(net.stmts, fbdStmt{text: name + " = " + v.expr, wire: name, reads: v.reads, id: "b:w." + name, el: el})
		case "JSR":
			fl.refuse("a JSR to %s in a routine with logic (only a routine of JSRs alone is a program order)", el.Routine)
		default:
			fl.refuse("element %s has no nautilus form", el.Kind)
		}
		for _, u := range fl.chips[si][u0:] {
			u.lo, u.hi = s0, len(net.stmts)
		}
	}
	return net, ""
}

// namesOf is the nautilus name of every tag an IRef or ORef names and of
// every instance a stateful block or an AOI call runs, lower-cased, read
// from the whole routine before any of it is lowered.
func (fl *fbdLowering) namesOf(body *l5x.FBDBody) map[string]bool {
	out := map[string]bool{}
	for _, sh := range body.Sheets {
		for _, el := range sh.Elements {
			switch el.Kind {
			case "IRef", "ORef":
				if numLit.MatchString(el.Operand) {
					continue
				}
				if f := fl.rt.sc.lookup(baseOf(el.Operand)); f != nil {
					out[strings.ToLower(fl.rt.im.instanceName(f))] = true
				}
			case "AddOnInstruction":
				if f := fl.rt.sc.lookup(el.Operand); f != nil {
					out[strings.ToLower(fl.rt.im.instanceName(f))] = true
				}
			case "Block":
				if d, ok := fbdmap.Instrs[strings.ToUpper(el.Type)]; ok && d.Stateful {
					out[strings.ToLower(l5x.Ident(el.Operand))] = true
				}
			}
		}
	}
	return out
}

func (fl *fbdLowering) runKey(el *l5x.FBDElement) string {
	return fmt.Sprintf("%d/%s", fl.sheetNo, el.ID)
}

// fedBack refuses a value read through a feedback wire when the instance
// it loops through has already run: lang/fbd evaluates a wire at each
// use, so this use would see this scan's output where Logix, which
// computes the block once, sees last scan's.
func (fl *fbdLowering) fedBack(vs ...fbdValue) {
	for _, v := range vs {
		for _, k := range v.fb {
			if fl.ran[k] {
				fl.refuse("a value read through a feedback wire is used after the block it loops through runs")
			}
		}
	}
}

// use records a value's chip (when it has one) under the labels the
// netlist draws it with: as read, and as given to the pin.
func (fl *fbdLowering) use(v fbdValue, given string) {
	if v.chip == nil {
		return
	}
	fl.chips[fl.cur] = append(fl.chips[fl.cur], &chipUse{labels: []string{v.expr, given}, el: v.chip})
}

func (fl *fbdLowering) refuse(format string, a ...any) {
	panic(fbdRefusal{reason: fmt.Sprintf(format, a...), kind: format})
}

// order sorts a sheet's elements so each comes after every element its
// non-feedback wires read: Logix's data-flow order. Elements data flow
// leaves free run left to right, as Logix runs them (measured on Echo:
// unwired elements by X, whatever their export order or IDs — Studio
// re-sorts and renumbers a sheet's elements on import). A loop with no
// feedback wire in it is refused.
func (fl *fbdLowering) order(els []l5x.FBDElement, deps map[string]map[string]bool) []*l5x.FBDElement {
	idx := map[string]int{}
	for i, el := range els {
		idx[el.ID] = i
	}
	done := map[string]int{} // 1 visiting, 2 done
	var out []*l5x.FBDElement
	var visit func(i int)
	visit = func(i int) {
		id := els[i].ID
		switch done[id] {
		case 1:
			fl.refuse("a loop of wires with no feedback wire in it")
		case 2:
			return
		}
		done[id] = 1
		var from []int
		for d := range deps[id] {
			from = append(from, idx[d])
		}
		sort.Slice(from, func(a, b int) bool { return leftOf(els[from[a]], els[from[b]], from[a], from[b]) })
		for _, j := range from {
			visit(j)
		}
		done[id] = 2
		out = append(out, &els[i])
	}
	seeds := make([]int, len(els))
	for i := range seeds {
		seeds[i] = i
	}
	sort.Slice(seeds, func(a, b int) bool { return leftOf(els[seeds[a]], els[seeds[b]], seeds[a], seeds[b]) })
	for _, i := range seeds {
		visit(i)
	}
	return out
}

// leftOf orders two elements as Logix runs ones data flow leaves free:
// by X, then Y, then export order.
func leftOf(a, b l5x.FBDElement, ia, ib int) bool {
	if a.X != b.X {
		return a.X < b.X
	}
	if a.Y != b.Y {
		return a.Y < b.Y
	}
	return ia < ib
}

func (fl *fbdLowering) defineWire(name string) {
	k := strings.ToLower(name)
	if fl.wires[k] || fl.stagedWires[k] {
		fl.refuse("two elements give the name %s", name)
	}
	// A wire (a connector, a function's backing tag) must not share a name
	// with anything the routine reads or writes, wherever in the routine:
	// lang/fbd would read the name as the wire.
	if fl.names[k] {
		fl.refuse("%s names both a block or connector and a tag", name)
	}
	if _, clash := fl.rt.p.declIdx[strings.ToLower("VAR_EXTERNAL:"+name)]; clash {
		fl.refuse("%s names both a block and a tag", name)
	}
	if _, clash := fl.rt.p.declIdx[strings.ToLower("VAR:"+name)]; clash {
		fl.refuse("%s names both a block and a tag", name)
	}
	fl.stagedWires[k] = true
}

// source is the value wired into element el's pin ("" for an element
// with one connection point), or nil when no wire feeds it.
func (fl *fbdLowering) sourceOrNil(el *l5x.FBDElement, pin string, wires []l5x.FBDWire, byID map[string]*l5x.FBDElement, vals map[string]map[string]fbdValue) *fbdValue {
	var found *l5x.FBDWire
	for i := range wires {
		if strings.EqualFold(wires[i].ToParam, pin) {
			if found != nil {
				fl.refuse("two wires feed %s.%s", el.ID, pin)
			}
			found = &wires[i]
		}
	}
	if found == nil {
		return nil
	}
	from := byID[found.FromID]
	switch from.Kind {
	case "IRef":
		if found.Feedback {
			fl.refuse("a feedback wire from an IRef")
		}
		v := fl.iref(from.Operand)
		v.chip = from
		return &v
	case "ICon":
		if found.Feedback {
			fl.refuse("a feedback wire from connector %s", from.Name)
		}
		v, ok := fl.conn[strings.ToLower(from.Name)]
		if !ok {
			v, ok = fl.stagedConn[strings.ToLower(from.Name)]
		}
		if !ok {
			fl.refuse("connector %s is read before (or without) the sheet that writes it", from.Name)
		}
		v.chip = from
		return &v
	case "Block", "AddOnInstruction":
		if found.Feedback && fl.fn[from.ID] {
			fl.refuse("a feedback wire from a function (%s)", from.Operand)
		}
		// A feedback wire reads an instance's pin ahead of its call: last
		// scan's value, with no loop in the netlist — so long as nothing
		// reads the value after the call (fedBack).
		out, ok := vals[from.ID][strings.ToUpper(found.FromParam)]
		if !ok {
			fl.refuse("pin %s of %s %s has no nautilus form", found.FromParam, from.Kind, from.Operand)
		}
		if found.Feedback {
			out.fb = append(append([]string{}, out.fb...), fl.runKey(from))
		}
		return &out
	}
	fl.refuse("a wire from %s", from.Kind)
	return nil
}

func (fl *fbdLowering) source(el *l5x.FBDElement, pin string, wires []l5x.FBDWire, byID map[string]*l5x.FBDElement, vals map[string]map[string]fbdValue) fbdValue {
	v := fl.sourceOrNil(el, pin, wires, byID, vals)
	if v == nil {
		fl.refuse("%s %s has nothing wired to it", el.Kind, el.Operand+el.Name)
	}
	return *v
}

// iref is an IRef's operand as a value: a literal, or a tag reference
// through the import's scope (promoted names, members, aliases).
func (fl *fbdLowering) iref(op string) fbdValue {
	if numLit.MatchString(op) {
		typ := "DINT"
		if strings.ContainsAny(op, ".eE") && !strings.Contains(op, "#") {
			typ = "REAL"
		}
		return fbdValue{expr: op, typ: "LIT_" + typ}
	}
	expr, typ, reads := fl.operand(op)
	return fbdValue{expr: expr, typ: typ, reads: reads}
}

// operand translates a tag reference and gives its type ("" unknown).
func (fl *fbdLowering) operand(op string) (string, string, []string) {
	// A sheet that reads the PID would declare it, and nautilus's PID is
	// not written back from FBD.
	if f := fl.rt.sc.lookup(baseOf(op)); f != nil {
		if a := fl.rt.im.aois[strings.ToLower(f.dtype)]; a != nil && writer.IsPIDTwin(a) {
			fl.refuse("%s is nautilus's PID, which is written in ST programs only", baseOf(op))
		}
	}
	expr, err := fl.rt.ref(op, "")
	if err != nil {
		panic(fbdRefusal{reason: err.Error(), kind: "operand: " + err.reason})
	}
	return expr, fl.typeOfOperand(op), []string{strings.ToLower(op)}
}

// typeOfOperand follows a reference's member chain to its type; "" when
// a step is unknown (the value is then used as it is).
func (fl *fbdLowering) typeOfOperand(op string) string {
	base := baseOf(op)
	f := fl.rt.sc.lookup(base)
	if f == nil {
		return ""
	}
	dtype, dims := f.dtype, f.dims
	rest := op[len(base):]
	for rest != "" {
		switch rest[0] {
		case '[':
			j := strings.IndexByte(rest, ']')
			if j < 0 || dims == "" {
				return ""
			}
			dims, rest = "", rest[j+1:]
		case '.':
			j := 1
			for j < len(rest) && rest[j] != '.' && rest[j] != '[' {
				j++
			}
			name := rest[1:j]
			if name != "" && name[0] >= '0' && name[0] <= '9' {
				dtype, dims = "BOOL", ""
			} else {
				t, d, ok := fl.rt.im.memberType(dtype, name)
				if !ok {
					return ""
				}
				dtype, dims = t, d
			}
			rest = rest[j:]
		default:
			return ""
		}
	}
	if dims != "" {
		return ""
	}
	return strings.ToUpper(dtype)
}

// convert makes v the type a pin or a tag takes, as Logix converts on a
// wire: a literal is respelled, an elementary value is converted with
// IEC's X_TO_Y, anything else is left to `naut check`.
func convert(v fbdValue, to string) fbdValue {
	to = strings.ToUpper(to)
	switch v.typ {
	case "LIT_DINT", "LIT_REAL":
		switch to {
		case "BOOL":
			if v.expr == "0" {
				return fbdValue{expr: "FALSE", typ: to}
			}
			if v.expr == "1" {
				return fbdValue{expr: "TRUE", typ: to}
			}
		case "REAL", "LREAL":
			// Logix FBD math is REAL. A whole number into a REAL pin keeps its
			// digits but is typed, so nautilus computes DIV(7,2) as 3.5, not 3;
			// the writer strips the type and writes the digits as spelled.
			if v.typ == "LIT_DINT" && numLit.MatchString(v.expr) && !strings.Contains(v.expr, "#") {
				return fbdValue{expr: to + "#" + v.expr, typ: to, reads: v.reads}
			}
		}
		return fbdValue{expr: v.expr, typ: to, reads: v.reads}
	}
	if v.typ == to || !elementary[v.typ] || !elementary[to] {
		return v
	}
	return fbdValue{expr: v.typ + "_TO_" + to + "(" + v.expr + ")", typ: to, reads: v.reads}
}

// stored is the value a backing tag holds for an unfed pin, as a literal
// of type typ; ok is false when the export carries none.
func (fl *fbdLowering) stored(backing, pin, typ string) (string, bool) {
	f := fl.rt.sc.lookup(backing)
	if f == nil || f.tag == nil {
		return "", false
	}
	m, ok := f.tag.Value.(map[string]any)
	if !ok {
		return "", false
	}
	for k, v := range m {
		if !strings.EqualFold(k, pin) {
			continue
		}
		switch x := v.(type) {
		case bool:
			if typ == "BOOL" {
				return map[bool]string{true: "TRUE", false: "FALSE"}[x], true
			}
		case int64:
			if typ == "BOOL" {
				return map[bool]string{true: "TRUE", false: "FALSE"}[x != 0], true
			}
			if typ == "REAL" {
				return fmt.Sprintf("%d.0", x), true
			}
			return fmt.Sprint(x), true
		case float64:
			if math.IsNaN(x) || math.IsInf(x, 0) {
				return "", false
			}
			s := iecReal(x)
			return s, true
		}
	}
	return "", false
}

// mentioned reports whether logic outside this routine names ref (a
// backing tag, or a member of one): any other routine of the program
// for a program tag, any routine of the export for a controller tag.
func (fl *fbdLowering) mentioned(backing, ref string) bool {
	f := fl.rt.sc.lookup(backing)
	program := ""
	if f != nil && f.tag != nil {
		program = f.tag.Scope
	}
	re := regexp.MustCompile(`(^|[^a-z0-9_.])` + regexp.QuoteMeta(strings.ToLower(ref)) + `($|[^a-z0-9_])`)
	for _, r := range fl.rt.im.allRoutines() {
		if r == fl.routine || (program != "" && !strings.EqualFold(r.Owner, program)) {
			continue
		}
		if re.MatchString(fl.rt.im.textOf(r)) {
			return true
		}
	}
	return false
}

// textOf is routineText, lower-cased, read once per routine per import.
func (im *importer) textOf(r *l5x.Routine) string {
	if im.texts == nil {
		im.texts = map[*l5x.Routine]string{}
	}
	t, ok := im.texts[r]
	if !ok {
		t = strings.ToLower(routineText(r))
		im.texts[r] = t
	}
	return t
}

// routineText is everything a routine's logic says: rung texts, ST text,
// an FBD or SFC body's XML.
func routineText(r *l5x.Routine) string {
	var b strings.Builder
	for _, rg := range r.Rungs {
		b.WriteString(rg.Text)
		b.WriteByte('\n')
	}
	b.WriteString(r.Text)
	b.Write(r.Raw)
	return b.String()
}

// allRoutines is every program's and Add-On Instruction's routine.
func (im *importer) allRoutines() []*l5x.Routine {
	var out []*l5x.Routine
	for _, p := range im.file.Controller.Programs {
		out = append(out, p.Routines...)
	}
	for _, a := range im.file.Controller.AOIs {
		out = append(out, a.Routines...)
	}
	return out
}

// storedInit is the stored value of an instance pin no wire feeds, as
// the literal its declaration's initializer gives it, or "" when it is the
// type's default (zero, FALSE) and needs none. Logix runs the block on the
// stored setting (a TONR's PRE, an AOI's configuration); nautilus starts
// the instance there with IEC structured initialization
// (`t : TON := (PT := T#5S)`). typ is the pin's type; "TIME_MS" is a DINT of
// milliseconds given to a TIME pin. A backing tag the export gives no
// values for, or a value with no literal of that type, is refused.
func (fl *fbdLowering) storedInit(backing, pin, typ, what string) string {
	return fl.storedInitVs(backing, pin, typ, what, "")
}

// storedInitVs is storedInit for a pin whose declaration carries the
// default def (an Add-On Instruction parameter's := literal, "" when it
// has none): an instance starts at def, so the stored value is carried
// only where it differs, and a stored zero against a non-zero default is
// an explicit zero (see carryStored).
func (fl *fbdLowering) storedInitVs(backing, pin, typ, what, def string) string {
	f := fl.rt.sc.lookup(backing)
	if f == nil || f.tag == nil {
		fl.refuse("%s %s: the export has no backing tag to read its stored values from", what, backing)
	}
	m, ok := f.tag.Value.(map[string]any)
	if !ok {
		fl.refuse("%s %s: the export stores no values for it", what, backing)
	}
	for k, v := range m {
		if !strings.EqualFold(k, pin) {
			continue
		}
		lit, carry, ok := carryStored(v, typ, def)
		if !ok {
			fl.refuse("%s %s: pin %s holds a stored value (%v) with no %s literal", what, backing, pin, v, typ)
		}
		if !carry {
			return ""
		}
		return lit
	}
	// A member the export does not list (a structure or array parameter)
	// starts at the type's default, as the export's own would.
	return ""
}

// carryStored spells a stored value as a literal of typ and says whether
// an instance must carry it: when the declaration has no default (def
// ""), unless it is the type's zero; when it has one, unless it is that
// default. A stored zero against a non-zero default is carried (as an
// explicit 0), since leaving it out would start the instance at the
// default.
func carryStored(v any, typ, def string) (lit string, carry, ok bool) {
	lit, zero, ok := initLiteral(v, typ)
	if !ok {
		return "", false, false
	}
	if def == "" {
		return lit, !zero, true
	}
	return lit, lit != def, true
}

// paramDefault is the literal an Add-On Instruction parameter's default
// gives its declaration (`Raw : DINT := 27648`), "" when it has none, is
// zero, or is not a scalar with a literal.
func paramDefault(pr *l5x.Parameter) string {
	if pr.Default == nil || pr.Dimension > 0 {
		return ""
	}
	lit, zero, ok := initLiteral(pr.Default, pr.DataType)
	if !ok || zero {
		return ""
	}
	return lit
}

// initLiteral spells a decoded stored value as a literal of typ, and says
// whether it is that type's default.
// iecReal spells a REAL the way IEC 61131-3 writes one: a decimal point
// always, and an exponent as E with no plus sign or leading zeros
// (1.0E6, 2.5E-5), where %g gives 1e+06.
func iecReal(x float64) string {
	mant, exp, hasExp := strings.Cut(strconv.FormatFloat(x, 'g', -1, 64), "e")
	if !strings.Contains(mant, ".") {
		mant += ".0"
	}
	if !hasExp {
		return mant
	}
	sign := ""
	if strings.HasPrefix(exp, "-") {
		sign = "-"
	}
	exp = strings.TrimLeft(strings.TrimLeft(exp, "+-"), "0")
	if exp == "" {
		exp = "0"
	}
	return mant + "E" + sign + exp
}

func initLiteral(v any, typ string) (lit string, zero, ok bool) {
	up := strings.ToUpper(typ)
	switch x := v.(type) {
	case bool:
		if up == "BOOL" {
			return map[bool]string{true: "TRUE", false: "FALSE"}[x], !x, true
		}
	case int64:
		switch {
		case up == "BOOL":
			return map[bool]string{true: "TRUE", false: "FALSE"}[x != 0], x == 0, true
		case up == "TIME_MS":
			return timeLit(x), x == 0, true
		case up == "REAL" || up == "LREAL":
			return fmt.Sprintf("%d.0", x), x == 0, true
		case elementary[up]:
			return fmt.Sprint(x), x == 0, true
		}
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return "", false, false
		}
		if up == "REAL" || up == "LREAL" {
			s := iecReal(x)
			return s, isPosZero(x), true
		}
	}
	return "", false, false
}

// initText renders an instance's initializer from its pins in order.
func initList(pins []string, vals map[string]string) string {
	var parts []string
	for _, p := range pins {
		if v, ok := vals[p]; ok {
			parts = append(parts, p+" := "+v)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "(" + strings.Join(parts, ", ") + ")"
}

// block lowers a Block: a function wire or an instance call.
func (fl *fbdLowering) block(el *l5x.FBDElement, wires []l5x.FBDWire, byID map[string]*l5x.FBDElement, vals map[string]map[string]fbdValue) []fbdStmt {
	d, ok := fbdmap.Instrs[strings.ToUpper(el.Type)]
	if !ok {
		fl.refuse("instruction %s has no nautilus form yet", el.Type)
	}
	if strings.TrimSpace(el.Operand) == "" {
		fl.refuse("%s block %s has no backing tag", el.Type, el.ID)
	}
	if strings.ContainsAny(el.Operand, ".[") {
		fl.refuse("%s %s: a backing tag that is a member or an array element", el.Type, el.Operand)
	}
	name := l5x.Ident(el.Operand)
	// Every wired input must have a home in the mapped block.
	for _, w := range wires {
		if _, ok := pinIn(d.Ins, w.ToParam); !ok {
			fl.refuse("%s %s: pin %s has no nautilus form", el.Type, el.Operand, w.ToParam)
		}
	}
	if !d.Stateful {
		var args []string
		var reads, fb []string
		for _, pin := range d.Ins {
			v := fl.sourceOrNil(el, pin, wires, byID, vals)
			if v == nil {
				lit, ok := fl.stored(el.Operand, pin, d.TypeOf(pin))
				if !ok {
					fl.refuse("%s %s: pin %s is not wired and the export stores no value for it", el.Type, el.Operand, pin)
				}
				if fl.mentioned(el.Operand, el.Operand+"."+pin) {
					fl.refuse("%s %s: pin %s is not wired, and other logic names %s.%s, so its value is not the export's", el.Type, el.Operand, pin, el.Operand, pin)
				}
				if lit != d.Identity {
					args = append(args, lit) // the stored value, which Logix reads
				}
				continue
			}
			c := convert(*v, d.TypeOf(pin))
			fl.use(*v, c.expr)
			args = append(args, c.expr)
			reads = append(reads, c.reads...)
			fb = append(fb, v.fb...)
		}
		for len(args) < d.MinArgs {
			args = append(args, d.Identity)
		}
		fl.defineWire(name)
		vals[el.ID] = map[string]fbdValue{}
		for out := range d.Outs {
			vals[el.ID][strings.ToUpper(out)] = fbdValue{expr: name, typ: d.TypeOf(out), reads: reads, fb: fb}
		}
		return []fbdStmt{{text: name + " = " + d.Fn + "(" + strings.Join(args, ", ") + ")", wire: name, reads: reads, id: "b:w." + name, el: el}}
	}

	// An instance: declared in the program, called with its fed pins,
	// starting at the export's stored settings.
	inits := map[string]string{}
	var order []string
	for _, pin := range d.Ins {
		if fl.sourceOrNil(el, pin, wires, byID, vals) != nil {
			continue
		}
		_, iec, _ := mapKey(d.Pins, pin)
		typ := d.TypeOf(pin)
		if iec == "PT" {
			typ = "TIME_MS"
		}
		if lit := fl.storedInit(el.Operand, pin, typ, el.Type); lit != "" {
			inits[iec] = lit
		}
		order = append(order, iec)
	}
	outs := make([]string, 0, len(d.State))
	for out := range d.State {
		outs = append(outs, out)
	}
	sort.Strings(outs) // the map's order is random; the file's must not be
	for _, out := range outs {
		iec := d.State[out]
		if lit := fl.storedInit(el.Operand, out, d.TypeOf(out), el.Type); lit != "" {
			inits[iec] = lit
		}
		order = append(order, iec)
	}
	typ := d.Fn
	if strings.EqualFold(el.Type, "TONR") {
		// A TONR whose Reset is wired, or stored set, is the dialect's
		// TONR (a TON with a Reset pin); IEC's TON has no Reset.
		if v := fl.sourceOrNil(el, "Reset", wires, byID, vals); v != nil || inits["Reset"] != "" {
			typ = "TONR"
			fl.usesTONR = true
		}
	}
	if fl.mentioned(el.Operand, el.Operand) {
		fl.refuse("%s %s: other logic names its backing tag, whose state the block's instance keeps", el.Type, el.Operand)
	}
	fl.declareInstance(el.Operand, name, typ, initList(order, inits))
	var binds, reads []string
	for _, pin := range d.Ins {
		v := fl.sourceOrNil(el, pin, wires, byID, vals)
		if v == nil {
			continue // the instance keeps what it holds, from its initializer
		}
		fl.fedBack(*v)
		_, iec, _ := mapKey(d.Pins, pin)
		if iec == "Reset" && typ != "TONR" {
			continue
		}
		c := convert(*v, d.TypeOf(pin))
		if iec == "PT" {
			c = ptOf(c)
		}
		fl.use(*v, c.expr)
		binds = append(binds, iec+" := "+c.expr)
		reads = append(reads, c.reads...)
	}
	fl.ran[fl.runKey(el)] = true
	// `inst : TYPE(...)` on an instance the header declares is a call on
	// it (lang/fbd), and draws the block with its type.
	return []fbdStmt{{text: name + " : " + typ + "(" + strings.Join(binds, ", ") + ")", reads: reads, writes: []string{strings.ToLower(el.Operand)}, id: "f:" + name, el: el}}
}

// ptOf turns a DINT of milliseconds (a TONR's PRE) into the TIME a PT
// pin takes.
func ptOf(v fbdValue) fbdValue {
	if n, err := parseMs(v.expr); err == nil {
		return fbdValue{expr: timeLit(n), typ: "TIME"}
	}
	return fbdValue{expr: "TO_TIME(" + v.expr + ")", typ: "TIME", reads: v.reads}
}

func parseMs(s string) (int64, error) {
	var n int64
	_, err := fmt.Sscan(s, &n)
	if err != nil || fmt.Sprint(n) != strings.TrimSpace(s) {
		return 0, fmt.Errorf("not an integer")
	}
	return n, nil
}

// instanceOuts is a block instance's outputs, by Logix pin.
func instanceOuts(d fbdmap.Instr, name string) map[string]fbdValue {
	out := map[string]fbdValue{}
	for pin, form := range d.Outs {
		out[strings.ToUpper(pin)] = fbdValue{expr: fmt.Sprintf(form, name), typ: d.TypeOf(pin)}
	}
	return out
}

// aoiOuts is an Add-On Instruction instance's outputs, by parameter.
func aoiOuts(a *l5x.AddOnInstruction, inst string) map[string]fbdValue {
	out := map[string]fbdValue{}
	for _, pr := range a.Parameters {
		if pr.Usage == "Output" && !strings.EqualFold(pr.Name, "EnableOut") {
			out[strings.ToUpper(pr.Name)] = fbdValue{expr: inst + "." + l5x.Ident(pr.Name), typ: strings.ToUpper(pr.DataType)}
		}
	}
	return out
}

// declareInstance declares a block's backing tag as the program's
// instance of typ.
func (fl *fbdLowering) declareInstance(backing, name, typ, init string) {
	f := fl.rt.sc.lookup(backing)
	d := decl{Name: name, Type: typ, Section: "VAR", Init: init}
	if f != nil && f.tag != nil {
		fl.rt.im.describe(fl.rt.sc.owner, &d, f.tag.Description)
		if f.ext && fl.rt.sc.ctrl != nil && fl.rt.sc.ctrl[strings.ToLower(f.tag.Name)] == f.tag {
			d.Comment = strings.TrimSpace(movedComment + d.Comment)
			fl.rt.im.movedInstance(f)
		}
	}
	if _, dup := fl.rt.p.declIdx[strings.ToLower("VAR:"+name)]; dup {
		fl.refuse("backing tag %s runs two blocks", backing)
	}
	fl.rt.p.declare(d)
}

// aoi lowers an Add-On Instruction call: inst(In := …), its outputs
// read as inst.Out.
func (fl *fbdLowering) aoi(el *l5x.FBDElement, wires []l5x.FBDWire, byID map[string]*l5x.FBDElement, vals map[string]map[string]fbdValue) fbdStmt {
	a := fl.rt.im.aois[strings.ToLower(el.Name)]
	if a == nil {
		fl.refuse("Add-On Instruction %s is not in the export", el.Name)
	}
	if writer.IsPIDTwin(a) {
		fl.refuse("%s is nautilus's PID, which is written in ST programs only", el.Name)
	}
	f := fl.rt.sc.lookup(el.Operand)
	if f == nil {
		fl.refuse("instance %s is not in scope", el.Operand)
	}
	if !strings.EqualFold(f.dtype, a.Name) || f.dims != "" {
		fl.refuse("instance %s is not a %s", el.Operand, a.Name)
	}
	if !fl.rt.im.declareFound(fl.rt.sc, fl.rt.p, f, "") {
		fl.refuse("instance %s has no nautilus declaration", el.Operand)
	}
	if f.refused != nil {
		panic(fbdRefusal{reason: f.refused.Error(), kind: "operand: " + f.refused.reason})
	}
	if fl.mentioned(el.Operand, el.Operand) {
		fl.refuse("%s %s: other logic names the instance, whose state this call keeps", a.Name, el.Operand)
	}
	inst := f.name
	inits := map[string]string{}
	var order []string
	var binds, reads, writes []string
	writes = append(writes, strings.ToLower(el.Operand))
	param := func(pin string) *l5x.Parameter {
		for i := range a.Parameters {
			if strings.EqualFold(a.Parameters[i].Name, pin) {
				return &a.Parameters[i]
			}
		}
		return nil
	}
	for _, w := range wires {
		pr := param(w.ToParam)
		if pr == nil || pr.Usage == "Output" || strings.EqualFold(pr.Name, "EnableIn") {
			fl.refuse("%s %s: pin %s has no nautilus form", a.Name, el.Operand, w.ToParam)
		}
	}
	for i := range a.Parameters {
		pr := &a.Parameters[i]
		if strings.EqualFold(pr.Name, "EnableIn") || strings.EqualFold(pr.Name, "EnableOut") {
			continue
		}
		switch pr.Usage {
		case "Input", "InOut":
			v := fl.sourceOrNil(el, pr.Name, wires, byID, vals)
			if v == nil {
				if pr.Usage == "InOut" {
					fl.refuse("%s %s: InOut %s is not wired", a.Name, el.Operand, pr.Name)
				}
				if lit := fl.storedInitVs(el.Operand, pr.Name, pr.DataType, a.Name, paramDefault(pr)); lit != "" {
					inits[l5x.Ident(pr.Name)] = lit
				}
				order = append(order, l5x.Ident(pr.Name))
				continue
			}
			fl.fedBack(*v)
			if pr.Usage == "InOut" {
				// The call writes what an InOut is bound to.
				writes = append(writes, v.reads...)
			}
			c := convert(*v, pr.DataType)
			fl.use(*v, c.expr)
			binds = append(binds, l5x.Ident(pr.Name)+" := "+c.expr)
			reads = append(reads, c.reads...)
		}
	}
	// An output holds the instance's last result: it starts at the
	// export's stored value, as the controller's instance does.
	for _, pr := range a.Parameters {
		if pr.Usage != "Output" || strings.EqualFold(pr.Name, "EnableOut") {
			continue
		}
		if _, ok := fl.rt.im.typeText(pr.DataType, dimText(pr.Dimension)); !ok || pr.Dimension > 0 {
			continue
		}
		if lit := fl.storedInitVs(el.Operand, pr.Name, pr.DataType, a.Name, paramDefault(&pr)); lit != "" {
			inits[l5x.Ident(pr.Name)] = lit
		}
		order = append(order, l5x.Ident(pr.Name))
	}
	if init := initList(order, inits); init != "" {
		d := fl.rt.p.declIdx[strings.ToLower("VAR:"+inst)]
		if d == nil {
			fl.refuse("%s %s: the instance is not a program's own, so its stored settings have no initializer", a.Name, el.Operand)
		}
		if d.Init != "" && d.Init != init {
			fl.refuse("%s %s: called twice with different stored settings", a.Name, el.Operand)
		}
		d.Init = init
	}
	fl.ran[fl.runKey(el)] = true
	return fbdStmt{text: inst + " : " + l5x.Ident(a.Name) + "(" + strings.Join(binds, ", ") + ")", reads: reads, writes: writes, id: "f:" + inst, el: el}
}

var anyIndex = regexp.MustCompile(`\[[^\]]*\]`)

// latchReads counts the reads a nautilus run sees differently from
// Logix: an IRef of a tag (or a member of one) that a statement earlier
// in the routine writes. Logix read it at the routine's start.
func (fl *fbdLowering) latchReads() int {
	var written []string
	n := 0
	overlaps := func(a, b string) bool {
		// Any index may be any element: arr[i] and arr[2] overlap.
		a, b = anyIndex.ReplaceAllString(a, "[]"), anyIndex.ReplaceAllString(b, "[]")
		if a == b {
			return true
		}
		if len(a) > len(b) {
			a, b = b, a
		}
		return strings.HasPrefix(b, a) && (b[len(a)] == '.' || b[len(a)] == '[')
	}
	for _, net := range fl.nets {
		if net.skipped != "" {
			continue
		}
		for _, s := range net.stmts {
			if s.wire == "" {
				for _, r := range s.reads {
					for _, w := range written {
						if overlaps(r, w) {
							n++
							break
						}
					}
				}
			}
			written = append(written, s.writes...)
		}
	}
	return n
}

// networkTitle is a sheet Description as a NETWORK title: one line, in
// an IEC string ($ and ' escaped).
func networkTitle(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	s = strings.ReplaceAll(s, "$", "$$")
	return strings.ReplaceAll(s, "'", "$'")
}

// fbdSource renders the routine as a .fbd program.
func (im *importer) fbdSource(p *pou, fl *fbdLowering) []byte {
	var b strings.Builder
	var ids []string
	for _, r := range lint.Rules {
		if strings.HasPrefix(r.ID, "FBD") {
			ids = append(ids, r.ID)
		}
	}
	src := im.opts.Source
	if src == "" {
		src = "the " + im.file.Controller.Name + " export"
	}
	if len(ids) > 0 {
		fmt.Fprintf(&b, "(* @allow %s: imported from %s by `naut logix import`; delete this line to lint it *)\n",
			strings.Join(ids, " "), safeComment(src))
	}
	p.writeHeader(&b)
	b.WriteString("FBD\n")
	// line counts the lines written so far: each statement records the
	// line it is on, and the layout matches a chip's reads (its edges'
	// spans) to the statements by it.
	// Every write counts the line breaks it writes, so a text with one
	// inside cannot shift the statements after it off their lines.
	line := strings.Count(b.String(), "\n")
	write := func(text string) {
		b.WriteString(text)
		line += strings.Count(text, "\n")
	}
	for i, n := range fl.nets {
		if i > 0 {
			write("\n")
		}
		if n.title != "" {
			write(fmt.Sprintf("  NETWORK '%s'\n", networkTitle(n.title)))
		} else {
			write("  NETWORK\n")
		}
		// The writer refuses a source holding this form (logix/writer/incomplete.go knows only "// not imported (NAME"): change one, change both.
		if n.skipped != "" {
			write(fmt.Sprintf("  // not imported (%s)\n", n.skipped))
			continue
		}
		for j, s := range n.stmts {
			fl.nets[i].stmts[j].line = line + 1
			write(fmt.Sprintf("  %s\n", s.text))
		}
	}
	b.WriteString("END_FBD\n")
	fmt.Fprintf(&b, "END_%s\n", p.kind)
	out := b.String()
	if block := fl.layoutBlock(out); block != "" {
		out = strings.Replace(out, "END_FBD\n", "END_FBD\n"+block, 1)
	}
	for _, why := range fl.merged {
		im.proj.note(fl.rt.sc.owner, -1, "layout-merged", why)
	}
	if n := len(fl.merged); n > 0 {
		// The loss on disk, for whatever writes the routine back later (an
		// online edit runs against the files, not this report): Logix
		// writer metadata, which the compiler, the runtime and the drawing
		// never read, and which an editor edit leaves where it is (it
		// rewrites the @layout block alone).
		// Each merged wire is named, so a refusal can say which box is
		// lost without the import's report.
		out += fmt.Sprintf("%s %d: %s. The logic is the same; writing this routine back would not give Studio's drawing *)\n",
			logixMergedMarker, n, strings.ReplaceAll(strings.Join(fl.merged, "; "), "*)", "* )"))
	}
	return []byte(out)
}

// logixMergedMarker opens the line an imported FBD routine carries when
// RoutineResult.LayoutMerged is not 0: the Logix writer refuses a file
// with it rather than write one box where Studio had two.
const logixMergedMarker = "(* @logix-merged"

// layoutBlock is the routine's drawing as a relative @layout block
// (lang/fbd): each element at its sheet's own coordinates, so the editor
// shows the sheets Studio users know and the writer gives the same
// positions back. Blocks, instances, coils and connectors are keyed by
// the ids their lines draw as — kept even where the netlist draws no box
// (an inline NOT, a connector), for the writer. (A refused sheet is a
// comment: it draws nothing, so nothing of it is placed.)
//
// A chip is one box per tag per network (lang/fbd), so it is matched to
// the reads written on the lines its wires come from, and takes the
// first one's IRef or ICon position. One IRef read by two networks is
// two chips at its one position: the writer (chips of one label at one
// position are one IRef) gives the one IRef back. Two IRefs of one tag
// read in one network are one chip: the first read's position wins and
// the other's wire is drawn on it, and so are the wires of a second ORef
// to a tag (one coil per tag). Each such wire is in fl.merged: the file
// does not give Studio's drawing back, and the import says so.
func (fl *fbdLowering) layoutBlock(src string) string {
	entries := map[string][2]int{}
	owner := map[string]*l5x.FBDElement{}
	// The literal chips that are Studio IRefs: the writer draws a listed
	// literal as an IRef and keeps every other as the block's stored
	// setting (lang/fbd literalrefs.go), whatever the drawing does later.
	refs := map[string]bool{}
	for _, n := range fl.nets {
		for _, s := range n.stmts {
			if s.id == "" || s.el == nil {
				continue
			}
			if first := owner[s.id]; first != nil {
				if first != s.el {
					fl.merged = append(fl.merged, fmt.Sprintf("%s %s at %d,%d is drawn on the one at %d,%d (one box per %s)",
						s.el.Kind, elementName(s.el), s.el.X, s.el.Y, first.X, first.Y, s.id))
				}
				continue
			}
			owner[s.id] = s.el
			entries[s.id] = [2]int{s.el.X, s.el.Y}
		}
	}
	m, err := fbd.Graph(src)
	if err != nil {
		return layoutText(entries, refs, nil)
	}
	// The lines each node's wires out are written on — the argument's, and
	// the named wire's definition when the read rides one (an alias, a
	// NOT wire drawn as a bubble) — and the node each
	// one feeds (an inline call's parent).
	wireLine := map[string]int{}
	for _, n := range fl.nets {
		for _, s := range n.stmts {
			if s.wire != "" {
				wireLine[s.wire] = s.line
			}
		}
	}
	lines := map[string]map[int]bool{}
	feeds := map[string]string{}
	for _, e := range m.Edges {
		if lines[e.From] == nil {
			lines[e.From] = map[int]bool{}
		}
		if e.Arg != nil {
			lines[e.From][e.Arg.Line] = true
		}
		if l, ok := wireLine[e.Wire]; ok {
			lines[e.From][l] = true
		}
		if _, ok := feeds[e.From]; !ok {
			feeds[e.From] = e.To
		}
	}
	// The IRef/ICon elements, by sheet and ID, that have a chip of their
	// own or whose loss is already counted.
	type sheetEl struct {
		si int
		id string
	}
	accounted := map[sheetEl]bool{}
	// The reads Studio drew from a box of their own that the diagram draws
	// on another (a second IRef of a tag in a network, a read on the
	// coil's wire): each gets an (* @own-boxes *) entry at its place, or,
	// if that place is not found, stays a loss the writer refuses.
	type ownRead struct {
		si  int
		u   *chipUse
		why string
	}
	var pending []ownRead
	for _, n := range m.Nodes {
		if n.Kind != "input" || n.Ghost {
			continue
		}
		si := n.Net - 1
		if n.Net == 0 && len(fl.nets) == 1 {
			si = 0
		}
		if si < 0 || si >= len(fl.nets) {
			continue
		}
		var first *chipUse
		for _, u := range fl.chips[si] {
			if !u.labelled(n.Label) || !fl.readOn(si, u, lines[n.ID]) {
				continue
			}
			if first == nil {
				first = u
				entries[n.ID] = [2]int{u.el.X, u.el.Y}
				if n.Src != nil {
					refs[n.ID] = true
				}
				accounted[sheetEl{si, u.el.ID}] = true
			} else if u.el != first.el {
				pending = append(pending, ownRead{si, u, fmt.Sprintf("%s %s at %d,%d is drawn on the one at %d,%d (one box per tag in a network)",
					u.el.Kind, elementName(u.el), u.el.X, u.el.Y, first.el.X, first.el.Y)})
				accounted[sheetEl{si, u.el.ID}] = true
			}
		}
	}
	// Every IRef/ICon of a carried sheet is a box of Studio's drawing. One
	// that took no chip is drawn by no box of its own: a read of a tag the
	// same network writes is drawn on the coil's feedback wire (lang/fbd),
	// not as a chip, and one Studio left unwired (read by nothing) takes no
	// chip either. That loses the box as surely as a merged chip does.
	if fl.body != nil {
		for si, sh := range fl.body.Sheets {
			if si >= len(fl.nets) || fl.nets[si].skipped != "" {
				continue
			}
			for _, el := range sh.Elements {
				if (el.Kind != "IRef" && el.Kind != "ICon") || accounted[sheetEl{si, el.ID}] {
					continue
				}
				why := fmt.Sprintf("%s %s at %d,%d has no box of its own here", el.Kind, elementName(&el), el.X, el.Y)
				read := false
				for _, u := range fl.chips[si] {
					if u.el.ID == el.ID {
						pending = append(pending, ownRead{si, u, why})
						read = true
					}
				}
				if !read {
					// Read by nothing: no place to key it by.
					fl.merged = append(fl.merged, fmt.Sprintf("%s %s at %d,%d is read by nothing", el.Kind, elementName(&el), el.X, el.Y))
				}
			}
		}
	}
	// A read the diagram draws on the coil's wire has no chip, whether or
	// not its IRef also feeds a chip elsewhere (fan-out): each such read
	// keeps the box too.
	nodeOf := map[string]*fbd.Node{}
	for _, nd := range m.Nodes {
		nodeOf[nd.ID] = nd
	}
	isPending := map[*chipUse]bool{}
	for _, r := range pending {
		isPending[r.u] = true
	}
	for si := range fl.nets {
		for _, u := range fl.chips[si] {
			if isPending[u] {
				continue
			}
			e, ok := fl.placeOf(m, si, u)
			switch {
			case ok && nodeOf[e.From] != nil && nodeOf[e.From].Kind == "coil":
				pending = append(pending, ownRead{si, u, fmt.Sprintf("%s %s at %d,%d has no box of its own here", u.el.Kind, elementName(u.el), u.el.X, u.el.Y)})
			case !ok && fl.onCoil(m, si, u):
				// Drawn on the coil's wire, but at no one place: a NOT
				// wire two blocks read is one read drawn as two edges.
				// Its box cannot be kept, so it is a loss, never skipped.
				fl.merged = append(fl.merged, fmt.Sprintf("%s %s at %d,%d is drawn on its coil's wire at more than one place", u.el.Kind, elementName(u.el), u.el.X, u.el.Y))
			}
		}
	}
	keptBy := map[string]*chipUse{}
	for _, r := range pending {
		e, ok := fl.placeOf(m, r.si, r.u)
		if !ok || e.At == "" {
			fl.merged = append(fl.merged, r.why)
			continue
		}
		if keptBy["r:"+e.At] == r.u {
			continue // one read found twice (as merged and as unchipped)
		}
		if keptBy["r:"+e.At] != nil {
			// Two reads at one place: one entry cannot keep both boxes.
			fl.merged = append(fl.merged, fmt.Sprintf("%s %s at %d,%d is read at the place another kept box is (r:%s)", r.u.el.Kind, elementName(r.u.el), r.u.el.X, r.u.el.Y, e.At))
			continue
		}
		keptBy["r:"+e.At] = r.u
		fl.own["r:"+e.At] = [2]int{r.u.el.X, r.u.el.Y}
	}
	// A conversion the import wrote inline (DINT_TO_REAL(Count)) has no
	// Studio element: it sits just left of what it feeds, a row per
	// argument, rather than wherever auto layout would put it — and a
	// conversion inside one left of that, whatever the node order.
	var place func(id string, depth int) bool
	place = func(id string, depth int) bool {
		if _, ok := entries[id]; ok {
			return true
		}
		parent, ok := feeds[id]
		if !ok || depth > 16 || !place(parent, depth+1) {
			return false
		}
		xy := entries[parent]
		entries[id] = [2]int{xy[0] - 130, xy[1] + 30*argRow(id)}
		return true
	}
	for _, n := range m.Nodes {
		if n.Kind == "block" {
			place(n.ID, 0)
		}
	}
	return layoutText(entries, refs, fl.own)
}

// placeOf is the place (fbd.Edge.At) the netlist reads u at: among the
// edges written on u's statements from a node labelled as u reads (as
// read or as given: Studio's 1 into a BOOL pin is TRUE), the one in u's
// turn among the uses there read the same way, in text order. A read
// that rides a named wire (a NOT drawn as a bubble) is written where the
// wire is defined, not on the line that uses the wire.
// Not found (the counts differ) is false: the caller then keeps the loss,
// which the writer refuses.
func (fl *fbdLowering) placeOf(m *fbd.Model, si int, u *chipUse) (*fbd.Edge, bool) {
	cands, k, n := fl.placesOf(m, si, u)
	if k < 0 || len(cands) != n {
		return nil, false
	}
	return cands[k], true
}

// onCoil says whether the netlist draws any of the edges u's read may be
// as a coil's (feedback) wire.
func (fl *fbdLowering) onCoil(m *fbd.Model, si int, u *chipUse) bool {
	cands, _, _ := fl.placesOf(m, si, u)
	for _, e := range cands {
		for _, nd := range m.Nodes {
			if nd.ID == e.From && nd.Kind == "coil" {
				return true
			}
		}
	}
	return false
}

// placesOf is placeOf's candidates in text order, u's turn k among the
// n uses read the same way on its statements.
func (fl *fbdLowering) placesOf(m *fbd.Model, si int, u *chipUse) (cands []*fbd.Edge, k, n int) {
	k = -1
	for _, o := range fl.chips[si] {
		if o.lo != u.lo || o.hi != u.hi || o.labels[0] != u.labels[0] || o.labels[1] != u.labels[1] {
			continue
		}
		if o == u {
			k = n
		}
		n++
	}
	on := map[int]bool{}
	for i := u.lo; i < u.hi && i < len(fl.nets[si].stmts); i++ {
		on[fl.nets[si].stmts[i].line] = true
	}
	byID := map[string]*fbd.Node{}
	for _, nd := range m.Nodes {
		byID[nd.ID] = nd
	}
	wireLine := map[string]int{}
	for _, n := range fl.nets {
		for _, s := range n.stmts {
			if s.wire != "" {
				wireLine[s.wire] = s.line
			}
		}
	}
	lineOf := func(e *fbd.Edge) int {
		if l, ok := wireLine[e.Wire]; ok && e.Wire != "" {
			return l
		}
		return e.Arg.Line
	}
	for _, e := range m.Edges {
		from := byID[e.From]
		if e.Arg == nil || !on[lineOf(e)] || from == nil || from.Ghost || !u.labelled(from.Label) {
			continue
		}
		if from.Kind != "input" && from.Kind != "coil" {
			continue
		}
		cands = append(cands, e)
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if li, lj := lineOf(cands[i]), lineOf(cands[j]); li != lj {
			return li < lj
		}
		return cands[i].Arg.Col < cands[j].Arg.Col
	})
	return cands, k, n
}

// labelled says whether the netlist may draw the read as a chip labelled
// label.
func (u *chipUse) labelled(label string) bool {
	return u.labels[0] == label || u.labels[1] == label
}

// readOn says whether the read is written on one of lines (a chip's
// wires'), in its sheet.
func (fl *fbdLowering) readOn(si int, u *chipUse, lines map[int]bool) bool {
	for k := u.lo; k < u.hi && k < len(fl.nets[si].stmts); k++ {
		if lines[fl.nets[si].stmts[k].line] {
			return true
		}
	}
	return false
}

// argRow is the argument an inline call's block is in its parent, from
// its id's last part (b:w.MUL_01.1 is the second): 0 when it names a pin.
func argRow(id string) int {
	i := strings.LastIndexByte(id, '.')
	if i < 0 {
		return 0
	}
	row, err := strconv.Atoi(id[i+1:])
	if err != nil {
		return 0
	}
	return row
}

// elementName is how the report names an element: its operand, or a
// connector's name.
func elementName(el *l5x.FBDElement) string {
	if el.Operand != "" {
		return el.Operand
	}
	return el.Name
}

func layoutText(entries map[string][2]int, refs map[string]bool, own map[string][2]int) string {
	if len(entries) == 0 {
		return ""
	}
	// Written even empty: a routine with a relative layout and no list is
	// one imported before the list existed (its placed literals were its
	// IRefs), which the editor's first edit gives a list.
	var b strings.Builder
	b.WriteString("  (* @literal-refs\n")
	rids := make([]string, 0, len(refs))
	for id := range refs {
		rids = append(rids, id)
	}
	sort.Strings(rids)
	for _, id := range rids {
		fmt.Fprintf(&b, "    %s\n", id)
	}
	b.WriteString("  *)\n")
	b.WriteString(fbd.RenderOwnBoxes(own))
	ids := make([]string, 0, len(entries))
	for id := range entries {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	b.WriteString("  (* @layout relative\n")
	for _, id := range ids {
		fmt.Fprintf(&b, "    %s %d,%d\n", id, entries[id][0], entries[id][1])
	}
	b.WriteString("  *)\n")
	return b.String()
}
