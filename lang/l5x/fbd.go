package l5x

import (
	"encoding/xml"
	"fmt"
	"strings"

	"github.com/joyautomation/nautilus/lang/fbd"
)

// Drawing a Logix FBD routine as the nautilus FBD render model.
//
// Like Ladder, this is a RENDERING, not a translation: the FBD preview
// draws the sheet Logix exported, so a program written in function blocks
// is readable in the editor with the live overlay on it. Nothing here
// claims the drawing computes what Logix computes.
//
// The export's elements map onto the model's four shapes:
//
//	IRef            an input chip: the operand it reads (a tag or a literal)
//	ORef            a coil chip: the operand it writes
//	ICon / OCon     a connector carrying a signal between sheets: a chip
//	                labelled "▷ Name", which names no tag, so it never
//	                shows a live value it does not have
//	Block           a function block: its backing tag as the instance, the
//	                instruction (GT, BAND, TONR) as its type
//	AddOnInstruction a function block: the instance tag, the AOI as type
//	JSR             a box naming the routine it jumps to
//	TextBox         a comment
//
// Each sheet is a numbered network. Positions are NOT taken from the
// export: every sheet's coordinates start at its own origin, so pinned
// they would pile sheets on top of each other. The model's left-to-right
// layering draws a sheet the way it reads instead: inputs left, blocks by
// depth, outputs right.

// fbdContent is <FBDContent>: its sheets, each a flat list of elements.
type fbdContent struct {
	XMLName xml.Name
	Sheets  []fbdSheet `xml:"Sheet"`
}

type fbdSheet struct {
	Number int       `xml:"Number,attr"`
	Items  []fbdItem `xml:",any"`
}

// fbdItem is any element on a sheet; which attributes mean anything
// depends on its name.
type fbdItem struct {
	XMLName     xml.Name
	ID          string `xml:"ID,attr"`
	Operand     string `xml:"Operand,attr"`
	Type        string `xml:"Type,attr"`
	Name        string `xml:"Name,attr"`
	VisiblePins string `xml:"VisiblePins,attr"`
	Routine     string `xml:"Routine,attr"`
	FromID      string `xml:"FromID,attr"`
	FromParam   string `xml:"FromParam,attr"`
	ToID        string `xml:"ToID,attr"`
	ToParam     string `xml:"ToParam,attr"`
	Text        string `xml:"Text"`
	X           string `xml:"X,attr"`
	Y           string `xml:"Y,attr"`
	HideDesc    string `xml:"HideDesc,attr"`
	// Body is the element's own text: a sheet <Description>'s.
	Body string `xml:",chardata"`
}

// outputPins are the pin names Logix's built-in FBD instructions use for
// outputs, for a visible pin no wire says the direction of. A wire always
// wins: a pin wired as a source is an output, as a destination an input.
var outputPins = map[string]bool{
	"OUT": true, "OUTNOT": true, "DEST": true, "OUTPUTBIT": true, "Q": true,
	"EN": true, "TT": true, "DN": true, "ACC": true, "CV": true,
	"CU": true, "CD": true, "OV": true, "UN": true,
	"ENABLEOUT": true, "STATUS": true, "INSTRUCTFAULT": true,
	"ER": true, "IP": true, "PC": true,
}

// FBD draws one FBD routine — a program's or an Add-On Instruction's,
// selected as Ladder selects ("Program:Main/Flow", "Main/Flow", "Flow") —
// as the nautilus FBD render model.
func FBD(f *File, sel string) (*fbd.Model, error) {
	o, err := findRoutine(f, sel, true)
	if err != nil {
		return nil, err
	}
	return drawFBD(f, o)
}

func drawFBD(f *File, o owned) (*fbd.Model, error) {
	if o.r.Type != "FBD" {
		return nil, fmt.Errorf("l5x: %s/%s is %s, not FBD", o.owner, o.r.Name, o.r.Type)
	}
	var content fbdContent
	if len(o.r.Raw) > 0 {
		if err := xml.Unmarshal(o.r.Raw, &content); err != nil {
			return nil, fmt.Errorf("l5x: %s/%s: %w", o.owner, o.r.Name, err)
		}
		if content.XMLName.Local != "FBDContent" {
			return nil, fmt.Errorf("l5x: %s/%s: the body is <%s>, not <FBDContent>", o.owner, o.r.Name, content.XMLName.Local)
		}
	}
	var aoi *AddOnInstruction
	if strings.HasPrefix(o.scope, "AOI:") {
		aoi = findAOI(f, o.owner)
	}
	m := &fbd.Model{Name: o.r.Name, Scope: o.scope, Block: aoi != nil, Nodes: []*fbd.Node{}, Edges: []*fbd.Edge{}}
	used := map[int]bool{}
	for i, sh := range content.Sheets {
		// The sheet's own number, unless it has none or repeats one: node
		// ids carry it, and two sheets must never share them.
		n := sh.Number
		if n <= 0 || used[n] {
			n = i + 1
			for used[n] {
				n++
			}
		}
		used[n] = true
		m.Networks = append(m.Networks, fbd.Network{Number: n, Title: fmt.Sprintf("Sheet %d", n)})
		if err := drawSheet(m, f, sh, n); err != nil {
			return nil, fmt.Errorf("l5x: %s/%s sheet %d: %w", o.owner, o.r.Name, n, err)
		}
	}
	var chips []string
	for _, n := range m.Nodes {
		if n.Kind == "input" || n.Kind == "coil" {
			chips = append(chips, n.Label)
		}
	}
	m.NoAccess = NoAccessLabels(f, o.scope, chips)
	return m, nil
}

// drawSheet adds one sheet's elements and wires to m as network net.
func drawSheet(m *fbd.Model, f *File, sh fbdSheet, net int) error {
	id := func(x string) string { return fmt.Sprintf("s%d.%s", net, x) }
	nodes := map[string]*fbd.Node{}
	var order []*fbd.Node
	visible := map[string][]string{} // node id → VisiblePins, in order
	aoiOf := map[string]*AddOnInstruction{}
	add := func(it fbdItem, n *fbd.Node) {
		n.ID, n.Net = id(it.ID), net
		nodes[n.ID] = n
		order = append(order, n)
	}
	type wire struct {
		it       fbdItem
		feedback bool
	}
	var wires []wire
	for _, it := range sh.Items {
		switch it.XMLName.Local {
		case "IRef":
			add(it, &fbd.Node{Kind: "input", Label: strings.TrimSpace(it.Operand)})
		case "ORef":
			add(it, &fbd.Node{Kind: "coil", Label: strings.TrimSpace(it.Operand)})
		case "ICon":
			add(it, &fbd.Node{Kind: "input", Label: "▷ " + it.Name})
		case "OCon":
			add(it, &fbd.Node{Kind: "coil", Label: "▷ " + it.Name})
		case "Block":
			// A block with a backing tag is an instance; one without
			// (a function: no state of its own) is a box named for it.
			n := &fbd.Node{Kind: "fb", Label: it.Operand, Type: it.Type}
			if strings.TrimSpace(it.Operand) == "" {
				n = &fbd.Node{Kind: "block", Label: it.Type}
			}
			add(it, n)
			visible[n.ID] = strings.Fields(it.VisiblePins)
		case "AddOnInstruction":
			n := &fbd.Node{Kind: "fb", Label: it.Operand, Type: it.Name}
			add(it, n)
			visible[n.ID] = strings.Fields(it.VisiblePins)
			aoiOf[n.ID] = findAOI(f, it.Name)
		case "JSR":
			add(it, &fbd.Node{Kind: "block", Label: "JSR " + it.Routine})
		case "TextBox":
			add(it, &fbd.Node{Kind: "comment", Label: strings.TrimSpace(it.Text)})
		case "Wire":
			wires = append(wires, wire{it, false})
		case "FeedbackWire":
			wires = append(wires, wire{it, true})
		default:
			// An element this reader has not met still draws, as a box
			// named for it, rather than vanishing from the sheet.
			if it.ID != "" {
				label := it.XMLName.Local
				if it.Type != "" {
					label += " " + it.Type
				}
				add(it, &fbd.Node{Kind: "block", Label: label})
			}
		}
	}

	// Which side each pin is on: what the wires say, then the AOI's own
	// parameter list, then the built-in output names.
	outs := map[string]map[string]bool{}
	ins := map[string]map[string]bool{}
	mark := func(set map[string]map[string]bool, node, pin string) {
		if pin == "" {
			return
		}
		if set[node] == nil {
			set[node] = map[string]bool{}
		}
		set[node][strings.ToUpper(pin)] = true
	}
	for _, w := range wires {
		from, to := nodes[id(w.it.FromID)], nodes[id(w.it.ToID)]
		if from == nil || to == nil {
			return fmt.Errorf("wire %s→%s names an element the sheet does not have", w.it.FromID, w.it.ToID)
		}
		mark(outs, from.ID, w.it.FromParam)
		mark(ins, to.ID, w.it.ToParam)
	}
	isOut := func(node, pin string) bool {
		up := strings.ToUpper(pin)
		if outs[node][up] {
			return true
		}
		if ins[node][up] {
			return false
		}
		if a := aoiOf[node]; a != nil {
			for _, p := range a.Parameters {
				if strings.EqualFold(p.Name, pin) {
					return p.Usage == "Output"
				}
			}
		}
		return outputPins[up]
	}
	for _, n := range order {
		if n.Kind != "fb" && n.Kind != "block" {
			continue
		}
		pins := append([]string{}, visible[n.ID]...)
		seen := map[string]bool{}
		for _, p := range pins {
			seen[strings.ToUpper(p)] = true
		}
		// A wired pin the sheet hides still has to be there to wire to.
		for _, w := range wires {
			for _, end := range [][2]string{{w.it.FromID, w.it.FromParam}, {w.it.ToID, w.it.ToParam}} {
				if id(end[0]) == n.ID && end[1] != "" && !seen[strings.ToUpper(end[1])] {
					seen[strings.ToUpper(end[1])] = true
					pins = append(pins, end[1])
				}
			}
		}
		for _, p := range pins {
			up := strings.ToUpper(p)
			// Wired both ways (an AOI InOut parameter): a pin on each side,
			// so both wires have an end.
			if outs[n.ID][up] && ins[n.ID][up] {
				n.Inputs = append(n.Inputs, p)
				n.Outputs = append(n.Outputs, p)
			} else if isOut(n.ID, p) {
				n.Outputs = append(n.Outputs, p)
			} else {
				n.Inputs = append(n.Inputs, p)
			}
		}
	}

	var edges []*fbd.Edge
	for _, w := range wires {
		from, to := nodes[id(w.it.FromID)], nodes[id(w.it.ToID)]
		e := &fbd.Edge{From: from.ID, FromPin: w.it.FromParam, To: to.ID, ToPin: w.it.ToParam, Feedback: w.feedback}
		// A pin is spelled as the box spells it (Logix names are not case
		// sensitive; the renderer's pin lookup is).
		e.FromPin = spelled(from.Outputs, e.FromPin)
		e.ToPin = spelled(to.Inputs, e.ToPin)
		// A box's unnamed end is its first pin on that side.
		if e.FromPin == "" && len(from.Outputs) > 0 {
			e.FromPin = from.Outputs[0]
		}
		if e.ToPin == "" && len(to.Inputs) > 0 {
			e.ToPin = to.Inputs[0]
		}
		edges = append(edges, e)
	}
	layer(order, edges)
	m.Nodes = append(m.Nodes, order...)
	m.Edges = append(m.Edges, edges...)
	return nil
}

// spelled is pin as list spells it, matched without regard to case; pin
// itself when the list has no such pin.
func spelled(list []string, pin string) string {
	for _, p := range list {
		if strings.EqualFold(p, pin) {
			return p
		}
	}
	return pin
}

// layer assigns left-to-right columns the way the FBD preview expects:
// boxes by their longest path from the sheet's inputs (feedback wires
// excluded, so a loop cannot run away), each input chip one left of the
// nearest box it feeds, every output chip in the sheet's last column.
func layer(nodes []*fbd.Node, edges []*fbd.Edge) {
	byID := map[string]*fbd.Node{}
	for _, n := range nodes {
		byID[n.ID] = n
	}
	isBox := func(n *fbd.Node) bool { return n.Kind == "fb" || n.Kind == "block" }
	// A loop of plain wires (Logix marks most with a FeedbackWire, not
	// all): the wire that closes it, found depth-first in sheet order, is
	// drawn as feedback, routed around, like a marked one.
	const (
		unseen = iota
		onPath
		done
	)
	state := map[string]int{}
	out := map[string][]*fbd.Edge{}
	for _, e := range edges {
		if !e.Feedback {
			out[e.From] = append(out[e.From], e)
		}
	}
	var visit func(id string)
	visit = func(id string) {
		state[id] = onPath
		for _, e := range out[id] {
			switch state[e.To] {
			case onPath:
				e.Feedback = true
			case unseen:
				visit(e.To)
			}
		}
		state[id] = done
	}
	for _, n := range nodes {
		if state[n.ID] == unseen {
			visit(n.ID)
		}
	}
	deepest := 0
	for _, n := range nodes {
		if isBox(n) {
			n.Layer = 1
		}
	}
	// Longest path by relaxation: without cycles it settles within one
	// pass per node.
	for range nodes {
		changed := false
		for _, e := range edges {
			from, to := byID[e.From], byID[e.To]
			if e.Feedback || !isBox(from) || !isBox(to) {
				continue
			}
			if to.Layer < from.Layer+1 {
				to.Layer = from.Layer + 1
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	for _, n := range nodes {
		if isBox(n) && n.Layer > deepest {
			deepest = n.Layer
		}
	}
	for _, n := range nodes {
		switch n.Kind {
		case "coil":
			n.Layer = deepest + 1
		case "input":
			min := -1
			for _, e := range edges {
				if e.From == n.ID && !e.Feedback {
					if l := byID[e.To].Layer; min < 0 || l < min {
						min = l
					}
				}
			}
			if min < 0 {
				min = 1 // feeds nothing (or only feedback): far left
			}
			n.Layer = max(min-1, 0)
		}
	}
	// An input wired straight to an output chip sits in the column before
	// it, wherever the boxes put the outputs.
	for _, e := range edges {
		from, to := byID[e.From], byID[e.To]
		if from.Kind == "input" && to.Kind == "coil" && from.Layer >= to.Layer {
			from.Layer = to.Layer - 1
		}
	}
}

// STView is an ST routine as `naut logix graph` gives it: its text, read
// in its scope (as ld.Rung.Scope), for a read-only view with live values.
type STView struct {
	Name     string `json:"name"`
	Scope    string `json:"scope"`
	Language string `json:"language"` // "st"
	Text     string `json:"text"`
	Line     int    `json:"line"` // the <Routine> line in the export
	// Locals are a program routine's own tag names: a name the program
	// declares is never a controller tag's, served or not (an unserved
	// one shows no value rather than its controller namesake's).
	Locals []string `json:"locals,omitempty"`
}

// Draw renders a routine in its own language: an FBD routine as the FBD
// model, an ST routine as its text (STView), anything else as Ladder draws
// it. Without a routine selected it is Ladder, every RLL routine. It is
// what `naut logix graph` prints.
//
// A name that selects an FBD routine among others is an error naming
// them all: drawing only the ladder ones would hide the FBD one.
func Draw(f *File, opts LadderOptions) (any, error) {
	if opts.Routine != "" && f != nil && f.Controller != nil {
		hits := matchRoutines(allRoutines(f, opts.AOIs), opts.Routine)
		for _, o := range hits {
			if o.r.Type != "FBD" && o.r.Type != "ST" {
				continue
			}
			if len(hits) > 1 {
				return nil, ambiguous(opts.Routine, hits)
			}
			if o.r.Type == "ST" {
				v := &STView{Name: o.r.Name, Scope: o.scope, Language: "st", Text: o.r.Text, Line: o.r.Line}
				for _, p := range f.Controller.Programs {
					if "Program:"+p.Name == o.scope {
						for _, t := range p.Tags {
							v.Locals = append(v.Locals, t.Name)
						}
					}
				}
				return v, nil
			}
			return drawFBD(f, o)
		}
	}
	return Ladder(f, opts)
}

// findRoutine is the routine sel names, programs' and (with aois)
// Add-On Instructions' alike; an error when it names none or, bare,
// more than one.
func findRoutine(f *File, sel string, aois bool) (owned, error) {
	if f == nil || f.Controller == nil {
		return owned{}, fmt.Errorf("l5x: no controller to read routines from")
	}
	all := allRoutines(f, aois)
	hits := matchRoutines(all, sel)
	switch len(hits) {
	case 1:
		return hits[0], nil
	case 0:
		return owned{}, fmt.Errorf("l5x: no routine matches %q (have: %s)", sel, strings.Join(routineNames(all), ", "))
	}
	return owned{}, ambiguous(sel, hits)
}

func matchRoutines(all []owned, sel string) []owned {
	var hits []owned
	for _, o := range all {
		if routineMatches(o, sel) {
			hits = append(hits, o)
		}
	}
	return hits
}

func ambiguous(sel string, hits []owned) error {
	var refs []string
	for _, o := range hits {
		refs = append(refs, o.scope+"/"+o.r.Name+" ("+o.r.Type+")")
	}
	return fmt.Errorf("l5x: %q names more than one routine: %s", sel, strings.Join(refs, ", "))
}

func findAOI(f *File, name string) *AddOnInstruction {
	for _, a := range f.Controller.AOIs {
		if strings.EqualFold(a.Name, name) {
			return a
		}
	}
	return nil
}
