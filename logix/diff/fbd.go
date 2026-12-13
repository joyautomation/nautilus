package diff

import (
	"fmt"
	"math/big"
	"sort"
	"strconv"
	"strings"
)

// An FBD routine is a graph: blocks, Add-On Instruction instances, operand
// references and JSRs, joined by wires. Where things sit (X, Y), their
// numbering (ID), the sheet they are on, and how many pins are drawn are
// layout: not compared. Behaviour is the elements, what each names, the
// wires between them (by the element's meaning, not its ID), and the order
// of the elements that execute (blocks, instances, JSRs) is the dataflow the
// wires state; the order the file lists them in is not run order (Studio
// sorts them on import), so it is not compared. Two elements no wire orders
// and that name a common tag may run in either order: that is REFUSED
// ("order not provable"), unless every use is latched, IRef reads with at
// most one of the two writing (see latched), or both sides are the same
// graph by ID, position and file order.
//
// Fail closed: only the elements and attributes below are known. Anything
// else in the body (a connector, a sequencer, an attachment, an attribute
// this code has never seen) makes the routine REFUSED, never SAME.

var fbdAttrs = map[string]map[string]bool{
	"IRef":             set("ID", "X", "Y", "Operand", "HideDesc"),
	"ORef":             set("ID", "X", "Y", "Operand", "HideDesc"),
	"Block":            set("Type", "ID", "X", "Y", "Operand", "VisiblePins", "HideDesc"),
	"AddOnInstruction": set("Name", "ID", "X", "Y", "Operand", "VisiblePins", "HideDesc"),
	"JSR":              set("ID", "X", "Y", "Routine"),
	"Wire":             set("FromID", "FromParam", "ToID", "ToParam"),
	"TextBox":          set("ID", "X", "Y", "Width", "Height"),
}

// How an executing element names a tag.
const (
	tagRead  = 1 << iota // only through an IRef wired into it
	tagWrite             // only through an ORef wired from it
	tagOther             // its operand, an InOut argument, or a routine call
)

// latched reports whether two unwired elements naming one tag run in either
// order to the same effect. Studio latches every IREF at the start of the
// routine (Rockwell, Studio 5000 Logix Designer, Function Block Attributes,
// "Latching Data"), so no read through an IRef sees a write made earlier in
// the same routine: an element's reads cannot depend on whether the other
// ran first. What is left is the tag's final value, which is settled when
// at most one of the two writes it (through an ORef). So: neither names the
// tag any other way (its operand, an InOut argument or a routine call, which
// read and write it directly), and not both write it. That includes an
// element that reads the tag and also writes it (X := X + 1) against a
// reader, the shape measured on Echo for #1871: an ADD reading X through an
// IRef and writing it through an ORef, beside an unwired reader of X through
// an IRef, ran reader first in 8 of 8 downloads whatever the IDs, file
// order, X, Y and names. The reader there was a block; an Add-On
// Instruction's input pin fed by an IRef in a program routine is the same
// IRef, which the latch covers. Two writers stay unsettled (Studio refuses
// two ORefs of one tag at download). Never applied inside Add-On
// Instruction logic (compareFBD's latch argument).
func latched(a, b int) bool {
	if a&tagOther != 0 || b&tagOther != 0 {
		return false
	}
	return a&tagWrite == 0 || b&tagWrite == 0
}

func sortedKeys(m map[string]int) []string {
	var k []string
	for x := range m {
		k = append(k, x)
	}
	sort.Strings(k)
	return k
}

func set(s ...string) map[string]bool {
	m := map[string]bool{}
	for _, x := range s {
		m[x] = true
	}
	return m
}

type fbdModel struct {
	nodes     []string // element keys of the elements that execute, sorted
	unordered []string // pairs no wire orders that share a tag
	layout    string   // the whole graph as filed: every element (id, sheet, X, Y, kind, operand) in file order, then every wire by ID
	calls     []string // the unwired JSRs, in the order Logix runs them (sheet, X, then Y)
	refs      []string // operand references, sorted
	wires     []string // sorted
	args      []string // an instance's InOut arguments, "<instance> .<param> = <operand>", sorted
	spell     []string // every operand, argument and type as written, sorted
	texts     []string // descriptions and text boxes, sorted (cosmetic)
	// drawing is a dispatcher's (a body of unwired JSRs only): its sheet
	// count, sheet size and each call's place. Display only.
	drawing []string
}

// fbdOf reads the FBDContent element's XML. why is non-empty for a body it
// does not understand.
func fbdOf(raw []byte, latch bool) (*fbdModel, string) {
	root, err := parseTree(raw)
	if err != nil {
		return nil, "the FBD body does not parse: " + err.Error()
	}
	if root.name != "FBDContent" {
		return nil, fmt.Sprintf("the FBD body is a %s element, not FBDContent", root.name)
	}
	m := &fbdModel{}
	type endpoint struct{ key string }
	keyOf := map[string]string{}    // ID -> element key
	exec := map[string]bool{}       // ID -> it executes (block, instance, JSR)
	refTag := map[string][]string{} // ID -> the base tags an IRef/ORef names
	isIn := map[string]bool{}
	tags := map[string]map[string]int{} // ID -> tag -> how an executing element names it (tagRead, tagWrite, tagOther bits)
	var layout []string
	var sheets []*xnode
	for _, k := range root.kids {
		if k.name != "Sheet" {
			return nil, fmt.Sprintf("FBDContent holds a %s element, which is not compared", k.name)
		}
		sheets = append(sheets, k)
		layout = append(layout, "sheet "+k.attr("Number")) // sheets as filed, before the sort below
	}
	sort.SliceStable(sheets, func(i, j int) bool {
		x, ex := strconv.Atoi(sheets[i].attr("Number"))
		y, ey := strconv.Atoi(sheets[j].attr("Number"))
		return ex == nil && ey == nil && x < y
	})
	var wires []*xnode
	// Unwired JSRs run sheet by sheet, each left to right by X and, at one
	// X, top to bottom by Y. MEASURED on Echo (5580, 38.11; n=1 per
	// variant): at one X the lower Y ran first, and neither file order nor
	// IDs changed it. Two calls at one X and Y stay unordered.
	type place struct{ sheet, x, y int }
	jsrAt := map[string]place{} // JSR ID -> where it is drawn
	var drawn []string          // each JSR's place, for a dispatcher's drawing
	for si, sh := range sheets {
		for _, a := range sh.attrs {
			if a[0] != "Number" {
				return nil, fmt.Sprintf("Sheet attribute %s is not compared", a[0])
			}
		}
		for _, e := range sh.kids {
			if e.name == "Description" {
				if len(e.kids) > 0 {
					return nil, "a sheet description holds elements, which are not compared"
				}
				m.texts = append(m.texts, "sheet: "+strings.TrimSpace(e.text))
				continue
			}
			allowed, ok := fbdAttrs[e.name]
			if !ok {
				return nil, fmt.Sprintf("FBD element %s is not compared", e.name)
			}
			for _, a := range e.attrs {
				if !allowed[a[0]] {
					return nil, fmt.Sprintf("%s attribute %s is not compared", e.name, a[0])
				}
			}
			if e.name == "TextBox" {
				for _, k := range e.kids {
					if k.name != "Text" || len(k.kids) > 0 {
						return nil, "a text box holds " + k.name + ", which is not compared"
					}
					m.texts = append(m.texts, "textbox: "+strings.TrimSpace(k.text))
				}
				continue
			}
			if strings.TrimSpace(e.text) != "" {
				return nil, fmt.Sprintf("%s holds text, which is not compared", e.name)
			}
			var inouts []*xnode
			for _, k := range e.kids {
				if e.name != "AddOnInstruction" || k.name != "InOutParameter" || len(k.kids) > 0 {
					return nil, fmt.Sprintf("%s holds %s, which is not compared", e.name, k.name)
				}
				for _, a := range k.attrs {
					if a[0] != "Name" && a[0] != "Argument" {
						return nil, fmt.Sprintf("InOutParameter attribute %s is not compared", a[0])
					}
				}
				inouts = append(inouts, k)
			}
			if e.name == "Wire" {
				wires = append(wires, e)
				continue
			}
			var key string
			switch e.name {
			case "IRef":
				key = "in " + operandKey(e.attr("Operand"))
			case "ORef":
				key = "out " + operandKey(e.attr("Operand"))
			case "Block":
				key = "block " + fold(e.attr("Type")) + " " + operandKey(e.attr("Operand"))
			case "AddOnInstruction":
				key = "aoi " + fold(e.attr("Name")) + " " + operandKey(e.attr("Operand"))
			case "JSR":
				key = "jsr " + fold(e.attr("Routine"))
			}
			m.spell = append(m.spell, e.name+" "+e.attr("Type")+"|"+e.attr("Name")+"|"+e.attr("Operand"))
			for _, k := range inouts {
				m.spell = append(m.spell, "arg "+k.attr("Name")+"|"+k.attr("Argument"))
			}
			id := e.attr("ID")
			if id == "" {
				return nil, e.name + " without an ID"
			}
			if _, dup := keyOf[id]; dup {
				return nil, "two FBD elements share ID " + id
			}
			keyOf[id] = key
			line := fmt.Sprintf("%s|%s|%s|%s|%s", id, sh.attr("Number"), e.attr("X"), e.attr("Y"), e.name+" "+key)
			for _, k := range inouts {
				line += fmt.Sprintf("|%s=%s", k.attr("Name"), k.attr("Argument"))
			}
			layout = append(layout, line)
			if e.name == "JSR" {
				x, _ := strconv.Atoi(e.attr("X"))
				y, _ := strconv.Atoi(e.attr("Y"))
				jsrAt[id] = place{si, x, y}
				drawn = append(drawn, fmt.Sprintf("%s at sheet %s (%s, %s)", key, sh.attr("Number"), e.attr("X"), e.attr("Y")))
			}
			for _, k := range inouts {
				m.args = append(m.args, fmt.Sprintf("%s .%s = %s", key, fold(k.attr("Name")), operandKey(k.attr("Argument"))))
			}
			if e.name == "IRef" || e.name == "ORef" {
				m.refs = append(m.refs, key)
				isIn[id] = e.name == "IRef"
				refTag[id] = baseTags(e.attr("Operand"))
			} else {
				m.nodes = append(m.nodes, key)
				exec[id] = true
				tags[id] = map[string]int{}
				for _, t := range baseTags(e.attr("Operand")) {
					tags[id][t] |= tagOther
				}
				for _, k := range inouts {
					for _, t := range baseTags(k.attr("Argument")) {
						tags[id][t] |= tagOther
					}
				}
				if e.name == "JSR" {
					tags[id]["*"] |= tagOther // a routine call may touch any tag
				}
			}
		}
	}
	for _, w := range wires {
		f, okf := keyOf[w.attr("FromID")]
		t, okt := keyOf[w.attr("ToID")]
		if !okf || !okt {
			return nil, "a wire joins an ID no element has"
		}
		m.wires = append(m.wires, fmt.Sprintf("%s.%s -> %s.%s", f, fold(w.attr("FromParam")), t, fold(w.attr("ToParam"))))
	}
	// Unwired JSRs run sheet by sheet, each sheet left to right by X
	// (measured on Echo; logix/importer dispatchOrder): their order is
	// compared. Two at the same X on one sheet are not ordered here: which
	// runs first is not measured.
	wired := map[string]bool{}
	for _, w := range wires {
		wired[w.attr("FromID")], wired[w.attr("ToID")] = true, true
	}
	var free []string
	for id := range jsrAt {
		if !wired[id] {
			free = append(free, id)
		}
	}
	sort.Slice(free, func(i, j int) bool {
		p, q := jsrAt[free[i]], jsrAt[free[j]]
		if p.sheet != q.sheet {
			return p.sheet < q.sheet
		}
		if p.x != q.x {
			return p.x < q.x
		}
		if p.y != q.y {
			return p.y < q.y
		}
		return free[i] < free[j]
	})
	placed := map[string]bool{}
	for _, id := range free {
		placed[id] = true
		m.calls = append(m.calls, keyOf[id])
	}
	// Dataflow among the executing elements, and the tags each names.
	reach := map[string]map[string]bool{}
	for id := range exec {
		reach[id] = map[string]bool{}
	}
	for _, w := range wires {
		f, t := w.attr("FromID"), w.attr("ToID")
		if exec[f] && exec[t] {
			reach[f][t] = true
		}
		if isIn[f] && exec[t] {
			for _, tag := range refTag[f] {
				tags[t][tag] |= tagRead
			}
		}
		if !isIn[t] && exec[f] {
			for _, tag := range refTag[t] {
				tags[f][tag] |= tagWrite
			}
		}
	}
	for k := range exec { // transitive closure
		for i := range exec {
			if reach[i][k] {
				for j := range exec {
					if reach[k][j] {
						reach[i][j] = true
					}
				}
			}
		}
	}
	var ids []string
	for id := range exec {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for x := 0; x < len(ids); x++ {
		for y := x + 1; y < len(ids); y++ {
			a, b := ids[x], ids[y]
			if reach[a][b] || reach[b][a] {
				continue
			}
			if placed[a] && placed[b] {
				if jsrAt[a] == jsrAt[b] {
					m.unordered = append(m.unordered, fmt.Sprintf("%s and %s (two routine calls at the same X and Y: which runs first is not measured)", keyOf[a], keyOf[b]))
				}
				continue // ordered by where they are drawn
			}
			if tags[a]["*"] != 0 || tags[b]["*"] != 0 { // a routine call may touch any tag
				m.unordered = append(m.unordered, fmt.Sprintf("%s and %s (a routine call beside it)", keyOf[a], keyOf[b]))
				continue
			}
			for _, tg := range sortedKeys(tags[a]) {
				kb := tags[b][tg]
				if kb != 0 && !(latch && latched(tags[a][tg], kb)) {
					m.unordered = append(m.unordered, fmt.Sprintf("%s and %s (both name %s)", keyOf[a], keyOf[b], tg))
					break
				}
			}
		}
	}
	var wl []string
	for _, w := range wires {
		wl = append(wl, fmt.Sprintf("wire %s.%s->%s.%s", w.attr("FromID"), w.attr("FromParam"), w.attr("ToID"), w.attr("ToParam")))
	}
	m.layout = strings.Join(append(layout, wl...), "\n")
	sort.Strings(m.unordered)
	sort.Strings(m.nodes)
	sort.Strings(m.refs)
	sort.Strings(m.wires)
	sort.Strings(m.args)
	sort.Strings(m.texts)
	sort.Strings(m.spell)
	if dispatcher := len(m.nodes) > 0 && len(m.refs) == 0 && len(wires) == 0 && len(m.args) == 0; dispatcher {
		for _, n := range m.nodes {
			dispatcher = dispatcher && strings.HasPrefix(n, "jsr ")
		}
		if dispatcher {
			sort.Strings(drawn)
			m.drawing = append([]string{fmt.Sprintf("%d sheet(s), %s %s", len(sheets), root.attr("SheetSize"), root.attr("SheetOrientation"))}, drawn...)
		}
	}
	return m, ""
}

// compareFBD compares two FBD bodies (their FBDContent XML).
func compareFBD(u, p []byte, a *acc, latch bool) {
	um, why := fbdOf(u, latch)
	if why != "" {
		a.add(Refused, "upload FBD: %s", why)
		return
	}
	pm, why := fbdOf(p, latch)
	if why != "" {
		a.add(Refused, "project FBD: %s", why)
		return
	}
	for _, side := range []struct {
		who string
		m   *fbdModel
	}{{"upload", um}, {"project", pm}} {
		// Pairs no wire orders and no latch settles run in an order the
		// controller picks by a rule not known. The same inputs give the same
		// order, so identical placement on both sides is not a difference; the
		// writer renumbers IDs, so a rewritten routine fails closed.
		if len(side.m.unordered) > 0 && !(um.layout == pm.layout) {
			a.add(Refused, "%s FBD: order not provable: no wire orders %s, so which runs first is not known", side.who, side.m.unordered[0])
		}
	}
	multisetDiff(a, "FBD element", um.nodes, pm.nodes, false)
	if a.v < Refused && !equalStrings(um.calls, pm.calls) && equalStrings(sorted(um.calls), sorted(pm.calls)) {
		a.add(Changed, "the routine calls run in another order: upload %s, project %s", strings.Join(um.calls, ", "), strings.Join(pm.calls, ", "))
	}
	multisetDiff(a, "FBD operand reference", um.refs, pm.refs, false)
	multisetDiff(a, "FBD wire", um.wires, pm.wires, false)
	multisetDiff(a, "FBD InOut argument", um.args, pm.args, false)
	if a.v < Changed && !equalStrings(um.spell, pm.spell) {
		a.add(EquivalentText, "FBD operands are spelled differently (case, spacing or radix) with the same meaning")
	}
	if !equalStrings(um.texts, pm.texts) {
		a.add(EquivalentText, "FBD sheet descriptions or text boxes differ")
	}
	// A dispatcher's drawing (target.logix.programs records it): display
	// only, so a different one is EQUIVALENT-TEXT with what differs.
	if um.drawing != nil && pm.drawing != nil && !equalStrings(um.drawing, pm.drawing) {
		only := func(x, y []string) []string {
			n := map[string]int{}
			for _, s := range y {
				n[s]++
			}
			var out []string
			for _, s := range x {
				if n[s] > 0 {
					n[s]--
					continue
				}
				out = append(out, s)
			}
			return out
		}
		a.add(EquivalentText, "the dispatcher is drawn differently: upload %s; project %s", strings.Join(only(um.drawing, pm.drawing), ", "), strings.Join(only(pm.drawing, um.drawing), ", "))
	}
}

// multisetDiff reports what one side has and the other lacks; if the two
// hold the same things and ordered is set, a different order is CHANGED.
func multisetDiff(a *acc, what string, u, p []string, ordered bool) {
	count := map[string]int{}
	for _, x := range u {
		count[x]++
	}
	for _, x := range p {
		count[x]--
	}
	var keys []string
	for k, n := range count {
		if n != 0 {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		if count[k] > 0 {
			a.add(Changed, "%s in the upload only: %s", what, k)
		} else {
			a.add(Changed, "%s in the project only: %s", what, k)
		}
	}
	if len(keys) == 0 && ordered && !equalStrings(u, p) {
		a.add(Changed, "%ss are listed in a different order (execution order)", what)
	}
}

// operandKey is an operand's identity: a numeric literal by value and
// type, anything else by its name with case and spacing folded.
func operandKey(s string) string {
	if l, ok := parseLiteral(strings.TrimSpace(s)); ok {
		if l.real {
			return "real " + strconv.FormatFloat(l.f, 'g', -1, 64)
		}
		return "int " + new(big.Int).Set(l.i).String()
	}
	return normOperand(s)
}

// baseTags names the tags an operand touches, by BASE tag: members, bits
// and indices stripped, and every tag an index reads counted too. A literal
// names none.
func baseTags(s string) []string {
	k := operandKey(s)
	if k == "" || strings.HasPrefix(k, "int ") || strings.HasPrefix(k, "real ") {
		return nil
	}
	var out []string
	var walk func(string)
	walk = func(x string) {
		i := strings.IndexAny(x, ".[")
		base := x
		if i >= 0 {
			base = x[:i]
		}
		if base != "" {
			out = append(out, strings.ToLower(strings.TrimSpace(base)))
		}
		// every identifier inside brackets is read by the index
		depth, start := 0, 0
		for j := 0; j < len(x); j++ {
			switch x[j] {
			case '[':
				if depth == 0 {
					start = j + 1
				}
				depth++
			case ']':
				depth--
				if depth == 0 {
					for _, part := range strings.FieldsFunc(x[start:j], func(r rune) bool { return r == ',' || r == '+' || r == '-' || r == '*' || r == '/' || r == ' ' }) {
						if c := part[0]; c == '_' || (c|0x20) >= 'a' && (c|0x20) <= 'z' {
							walk(part)
						}
					}
				}
			}
		}
	}
	walk(k)
	return out
}

func sorted(s []string) []string {
	out := append([]string(nil), s...)
	sort.Strings(out)
	return out
}
