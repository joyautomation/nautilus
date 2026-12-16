package fbd

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/fbcatalog"
	"github.com/joyautomation/nautilus/lang/internal/hdrvars"
	"github.com/joyautomation/nautilus/lang/internal/seed"
	"github.com/joyautomation/nautilus/lang/ir"
)

// Model is the FBD render model consumed by diagram tooling (the VS Code
// preview webview via `naut fbd graph`). It is a pure projection of the
// netlist — no coordinates, just topology plus a deterministic left-to-right
// layer per node — so the same source always yields the same JSON and the
// renderer owns all geometry.
//
// The model is pre-shaped for human-friendly drawing: each network (connected
// logic cone) is self-contained — input variable chips repeat per network and
// a read of another network's coil is a variable chip, not a wire across the
// sheet — so a renderer can recover the networks by connectivity alone and
// stack them as independent bands, the way FBD editors draw sheets.
type Model struct {
	Name  string  `json:"name"` // POU name (PROGRAM/FUNCTION_BLOCK ident)
	Nodes []*Node `json:"nodes"`
	Edges []*Edge `json:"edges"`
	// Vars lists the header declarations (every section before FBD), whether
	// or not the netlist references them — a diagram's variables panel shows
	// what exists, not just what's wired.
	Vars []VarDecl `json:"vars,omitempty"`
	// Blank marks a whitespace-only source: a new file with no POU yet. The
	// editor opens it empty and the first op writes the skeleton.
	Blank bool `json:"blank,omitempty"`
	// FBTypes is the block catalog the palette's function-block picker
	// lists (lang/fbcatalog, the same list `naut ld graph` sends): the
	// standard blocks, then every user FUNCTION_BLOCK in scope — this
	// file's own, plus the project libraries' when GraphWithLibs is given
	// them — each with its pins.
	FBTypes []fbcatalog.Type `json:"fbTypes,omitempty"`
	// Funcs lists the user FUNCTIONs in scope (this file's and the project
	// libraries'), by their declared names, with inputs and return type —
	// the palette's function field offers them beside the standard
	// functions (#204).
	Funcs []fbcatalog.Type `json:"funcs,omitempty"`
	// Networks lists the body's numbered networks (#207) when it declares
	// any (a NETWORK line); absent, the body is one network, as it always
	// was. Number is the network's 1-based position — what the diagram
	// draws and a programmer calls it ("network 4") — and every node
	// carries the Number it belongs to (Node.Net).
	Networks []Network `json:"networks,omitempty"`
	// Block marks a FUNCTION_BLOCK body: its variables are the block's pins
	// and locals, not controller tags, so the diagram offers no live tag
	// actions (Toggle Bit, Set Live Value, Force) on them.
	Block bool `json:"block,omitempty"`
	// LayoutRelative says the pinned positions (Node.X/Y) are relative to
	// each node's network — x from the diagram's left edge, y from the top
	// of the network's content — not to the whole diagram: the
	// `(* @layout relative` block (layout.go).
	LayoutRelative bool `json:"layoutRelative,omitempty"`
	// Scope is where the diagram's names resolve, for a diagram that is
	// not nautilus source: "Program:MainProgram" or "AOI:Valve" on a Logix
	// FBD routine (lang/l5x), in Logix's own notation, as ld.Rung.Scope.
	// Empty for a .fbd file.
	Scope string `json:"scope,omitempty"`
	// NoAccess lists the diagram's variable chips, as labelled, that the
	// controller holds at External Access None: no value is served for
	// them, and a live view says so instead of leaving a blank. Logix only;
	// absent from an older server.
	NoAccess []string `json:"noAccess,omitempty"`
	// Placed holds every @layout entry by id, those of elements the
	// diagram draws as no box included (a NOT a wire names, the wire a
	// later network reads), for a writer that turns the diagram into
	// another FBD form (logix/writer). Not sent to the editor.
	Placed map[string][2]int `json:"-"`
	// LiteralRefs is the literals (by k: id) a Logix FBD routine draws as
	// a literal input reference, from the (* @literal-refs *) block
	// (literalrefs.go); every other literal into a block is its stored
	// setting. Logix writer metadata: not sent to the editor.
	LiteralRefs map[string]bool `json:"-"`
	// OwnBoxes is the reads (by r: id, the place they are read at) that a
	// Logix FBD routine draws from an input reference of their own at this
	// position, from the (* @own-boxes *) block (ownboxes.go): where the
	// diagram draws one chip per tag, Studio drew a box per read. Logix
	// writer metadata: not sent to the editor.
	OwnBoxes map[string][2]int `json:"-"`
	// OwnBoxIssues is every line of that block the writer cannot read
	// (OwnBoxIssue), which it refuses by line.
	OwnBoxIssues []OwnBoxIssue `json:"-"`
	// Binds lists the output bindings the diagram draws no line for: an
	// instance call's `pin => target` and a function's `ENO => target`.
	// Calls counts each instance's call statements. Neither is sent to the
	// editor; a writer that has no form for them refuses by name.
	Binds []Bind         `json:"-"`
	Calls map[string]int `json:"-"`
	// Wires lists the body's named wires in source order: the network
	// each is defined in and the output pin it carries. Not sent to the
	// editor.
	Wires []Wire `json:"-"`
}

// Wire is one named wire (`w = AND(a, b)`, `alias = w`): Net is the
// network that defines it (0 when the body has none), From/FromPin the
// output it carries, FromLabel that node's label when it is an input
// chip (a wire that names a variable), Negated when a NOT inverts it.
type Wire struct {
	Name      string
	Net       int
	From      string
	FromPin   string
	FromLabel string
	Negated   bool
}

// Network is one numbered network of the body. Implicit marks the
// statements before the first NETWORK line (no header line of its own).
type Network struct {
	Number   int    `json:"number"`
	Title    string `json:"title,omitempty"`
	Line     int    `json:"line,omitempty"` // the NETWORK line; 0 when implicit
	Implicit bool   `json:"implicit,omitempty"`
}

// VarDecl is one header declaration: `Name : Type [:= init];` inside a
// VAR/VAR_EXTERNAL/VAR_INPUT/VAR_OUTPUT/VAR_IN_OUT section.
type VarDecl struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	Init    string `json:"init,omitempty"` // initializer text after :=, if any
	Section string `json:"section"`
	Line    int    `json:"line"` // 1-based source line of the declaration
}

// Bind is one output binding: From's Pin written to Target (From an
// instance's name, or a function block's node id for ENO).
type Bind struct {
	From, Pin, Target string
	Line              int
}

// Node is one diagram element. Kind decides the shape:
//
//	input — a variable/constant chip (far left; label is the name or literal)
//	block — an operator/function block (AND, ADD, GT, MIN, …)
//	fb    — a function-block instance (label = instance name, Type = FB type)
//	coil  — an output variable chip (far right; label is the variable)
//
// IDs are stable across edits that don't change the netlist structure (they
// derive from wire/instance/coil names plus argument position, never from
// statement order), so they double as diff keys. Layer is the left-to-right
// column within the node's network: longest-path depth for blocks/FBs, one
// left of the nearest consumer for input chips, the network's deepest layer
// for coils.
type Node struct {
	ID      string   `json:"id"`
	Kind    string   `json:"kind"`
	Label   string   `json:"label"`
	Type    string   `json:"type,omitempty"` // FB type name, kind == "fb" only
	Wire    string   `json:"wire,omitempty"` // wire name this block drives
	Inputs  []string `json:"inputs,omitempty"`
	Outputs []string `json:"outputs,omitempty"`
	Layer   int      `json:"layer"`
	// Src locates a constant chip's literal token in the .fbd source, so a
	// diagram editor can rewrite the value in place. Set for literal input
	// chips only.
	Src *Span `json:"src,omitempty"`
	// X/Y are a user-pinned position from the (* @layout *) block; absent
	// means auto-layout. Renderers place pinned nodes exactly here.
	X *int `json:"x,omitempty"`
	Y *int `json:"y,omitempty"`
	// Ghost marks a bare input/output reference chip that exists only as a
	// @layout entry so far — no netlist text references it yet. Wiring it
	// writes the real text and the ghost becomes an ordinary chip.
	Ghost bool `json:"ghost,omitempty"`
	// Line is the 1-based source line this element comes from, so renderers
	// can join compiler diagnostics (which carry lines) onto diagram nodes.
	Line int `json:"line,omitempty"`
	// Net is the number of the network the element belongs to (1-based,
	// Model.Networks); omitted for a body without NETWORK lines.
	Net int `json:"net,omitempty"`
	// Exec is a statement's execution order within its network (1-based):
	// FB calls and coils — the statements — carry it, in the order the
	// scan runs them (a call before the statements reading its outputs,
	// otherwise source order). Inline blocks run as part of their coil.
	Exec int `json:"exec,omitempty"`
}

// Span locates an editable region in the .fbd source: the 1-based line/col
// of its first character, optionally the end (just past the last character),
// plus the source text so an editor can verify the document before applying
// a change.
type Span struct {
	Line    int    `json:"line"`
	Col     int    `json:"col"`
	EndLine int    `json:"endLine,omitempty"`
	EndCol  int    `json:"endCol,omitempty"`
	Text    string `json:"text,omitempty"`
}

// Edge is a wire from an output pin to an input pin. Pin names are "" for
// input/coil chips (they have a single implicit anchor). Feedback marks edges
// that close a loop (a coil read back into the logic, or an FB-call cycle);
// they are excluded from layering and typically routed around the diagram.
type Edge struct {
	From     string `json:"from"`
	FromPin  string `json:"fromPin,omitempty"`
	To       string `json:"to"`
	ToPin    string `json:"toPin,omitempty"`
	Wire     string `json:"wire,omitempty"` // signal name, when fed by a named wire
	Negated  bool   `json:"negated,omitempty"`
	Feedback bool   `json:"feedback,omitempty"`
	// Edit anchors. Arg spans the consumer's whole argument expression —
	// the insertion point for a new NOT, and the replacement range when the
	// input is rewired to a different source. When the edge is negated, Not
	// is the NOT keyword and Inner the expression it negates (deleting
	// [Not, Inner) removes the negation); they may sit inside a wire
	// definition when the negation rides a shared wire.
	Arg   *Span `json:"arg,omitempty"`
	Not   *Span `json:"not,omitempty"`
	Inner *Span `json:"inner,omitempty"`
	// At is the place the consumer reads this input: its argument's id
	// without a kind prefix (w.BXOR_01.1, f.StartDelay.PT, c.Run#2). A
	// literal there is the chip k:<At>, and an own box (ownboxes.go) is
	// the entry r:<At>. Not sent to the editor.
	At string `json:"-"`
}

// Graph parses .fbd source and builds its render model. It walks the netlist
// WITHOUT the transpiler's inlining: each operator/function call becomes a
// block node, a wire's fan-out becomes multiple edges from one output pin,
// and inst.pin becomes an edge from an FB output pin. userFBs (optional)
// resolve pin lists for user-defined FB types; unknown types fall back to the
// pins the source actually uses.
//
// Blank source (a new, 0-byte file) is an empty diagram flagged Blank, not
// an error: the editor opens on it and the first op seeds the POU.
func Graph(src string, userFBs ...map[string]*ir.FBDef) (*Model, error) {
	return GraphWithLibs(src, nil, userFBs...)
}

// GraphWithLibs is Graph with the project's library sources in scope
// (stproject.PreludeSources): a user FUNCTION_BLOCK a library defines
// draws with all of its pins — so an instance fresh from the palette shows
// the outputs nothing reads yet — and joins the palette's block catalog.
func GraphWithLibs(src string, libs []string, userFBs ...map[string]*ir.FBDef) (*Model, error) {
	if seed.Blank(src) {
		scope := fbcatalog.NewScope("", libs)
		m := &Model{Blank: true, FBTypes: scope.Catalog(), Funcs: scope.Functions()}
		return m.normalize(), nil
	}
	b, err := buildModelIn(src, libs, userFBs...)
	if err != nil {
		return nil, err
	}
	return b.m.normalize(), nil
}

// buildModel is Graph exposing the builder — the edit service needs the
// netlist and node index behind the model, not just the JSON shape.
func buildModel(src string, userFBs ...map[string]*ir.FBDef) (*modelBuilder, error) {
	return buildModelIn(src, nil, userFBs...)
}

func buildModelIn(src string, libs []string, userFBs ...map[string]*ir.FBDef) (*modelBuilder, error) {
	header, body, _, bodyLine, err := splitFBD(src)
	if err != nil {
		return nil, err
	}
	nl, err := parseNetlist(body, bodyLine, false)
	if err != nil {
		return nil, err
	}
	b := &modelBuilder{
		nl:          nl,
		src:         strings.Split(src, "\n"),
		srcStripped: strings.Split(stripComments(src), "\n"),
		exprOf:      map[string]callExpr{},
		m:           &Model{Name: pouName(header), Block: pouIsBlock(header), Vars: parseVarDecls(header)},
		nodes:       map[string]*Node{},
		inputs:      map[string]*Node{},
		coils:       map[string]*Node{},
		fbs:         map[string]*Node{},
		wireOut:     map[string]outRef{},
		stmtNet:     map[string]int{},
		litOld:      map[string]string{},
		scope:       fbcatalog.NewScope(src, libs),
	}
	b.m.FBTypes = b.scope.Catalog()
	b.m.Funcs = b.scope.Functions()
	for _, reg := range userFBs {
		for name, def := range reg {
			if b.userFBs == nil {
				b.userFBs = map[string]*ir.FBDef{}
			}
			b.userFBs[strings.ToUpper(name)] = def
		}
	}
	if err := b.build(); err != nil {
		return nil, err
	}
	comp := b.components()
	b.splitByNetwork(comp)
	b.layer()
	b.placeInputs()
	b.alignCoils(comp)
	b.layout, b.layoutStart, b.layoutEnd, b.layoutRelative = parseLayoutMode(b.src)
	b.migrateLiteralKeys()
	b.m.LayoutRelative = b.layoutRelative
	b.comments = scanComments(b.src, bodyLine)
	for i, run := range b.comments {
		b.add(&Node{ID: "cm:" + strconv.Itoa(i), Kind: "comment", Label: run.text, Line: run.start})
	}
	b.numberNetworks(comp)
	b.buildGhosts()
	for id, e := range b.layout {
		if n, ok := b.nodes[id]; ok {
			x, y := e.x, e.y
			n.X, n.Y = &x, &y
		}
	}
	b.refs, b.refsStart, b.refsEnd, b.refsFound = parseLiteralRefs(b.src)
	b.m.LiteralRefs = map[string]bool{}
	for id := range b.refs {
		b.m.LiteralRefs[id] = true
	}
	if !b.refsFound && b.layoutRelative {
		// Imported before the list existed: the import placed exactly the
		// literals Studio drew as IRefs, so those are its list. The next
		// edit writes it (ApplyEdit), after which positions are only that.
		b.refsLegacy = true
		for _, n := range b.m.Nodes {
			if n.Kind == "input" && n.Src != nil && n.X != nil && strings.HasPrefix(n.ID, "k:") {
				b.m.LiteralRefs[n.ID] = true
			}
		}
	}
	b.own, b.ownStart, b.ownEnd, b.ownFound, b.m.OwnBoxIssues = parseOwnBoxes(b.src, b.endFBDLine())
	b.m.OwnBoxes = b.own
	b.m.Placed = map[string][2]int{}
	for id, e := range b.layout {
		b.m.Placed[id] = [2]int{e.x, e.y}
	}
	for _, w := range b.nl.wireSrc {
		r := b.wireOut[w]
		wire := Wire{Name: w, From: r.node, FromPin: r.pin, Negated: r.negated}
		if b.nl.explicitNetworks() {
			wire.Net = b.nl.wireNet[w] + 1
		}
		if n := b.nodes[r.node]; n != nil && n.Kind == "input" {
			wire.FromLabel = n.Label
		}
		b.m.Wires = append(b.m.Wires, wire)
	}
	return b, nil
}

// outRef identifies the output pin an expression's value comes from, plus
// negation/feedback accumulated on the way. notSpan/innerSpan locate the
// outermost NOT that produced the negation (possibly inside a wire def).
type outRef struct {
	node      string
	pin       string
	wire      string // named-wire label, if routed through one
	negated   bool
	feedback  bool
	notSpan   *Span
	innerSpan *Span
}

type modelBuilder struct {
	nl  *netlist
	src []string // source lines, for slicing argument text into spans
	// srcStripped is src with every comment blanked (see stripComments),
	// same line count and length. Every STRUCTURAL edit-time line scan
	// (finding END_FBD to insert before, header VAR sections) must test
	// against this, not src, so a `(* ... *)` doc comment whose text
	// happens to read like real structure can't be mistaken for it.
	srcStripped []string
	// pinned positions from the @layout block (nil when absent) and the
	// block's 1-based line span, for layout ops.
	layout                 map[string]layoutEntry
	layoutStart, layoutEnd int
	layoutRelative         bool
	m                      *Model
	nodes                  map[string]*Node  // id -> node
	inputs                 map[string]*Node  // input chip per variable name / member path
	coils                  map[string]*Node  // coil node per target (first write wins)
	fbs                    map[string]*Node  // fb node per instance name
	wireOut                map[string]outRef // memoized wire resolutions (fan-out shares them)
	userFBs                map[string]*ir.FBDef
	scope                  *fbcatalog.Scope    // user FB signatures: this file + libraries
	exprOf                 map[string]callExpr // block node id -> the call that produced it
	litSeq                 int
	litOld                 map[string]string // a literal's old ordinal id (k:3) -> its id
	literalKeysMigrated    bool              // the @layout block had ordinal literal keys
	// the (* @literal-refs *) block: its ids and 1-based line span
	refs               map[string]bool
	refsStart, refsEnd int
	refsFound          bool
	refsLegacy         bool              // no list, a relative layout: imported before the list (its placed literals were its IRefs)
	refsWritten        bool              // an edit wrote the list
	own                map[string][2]int // the @own-boxes entries (ownboxes.go)
	ownStart, ownEnd   int
	ownFound           bool
	openSeq            int            // `_` open pins seen so far (openChip)
	comments           []commentRun   // full-line // comment runs in the body
	curNet             int            // network of the statement being built (explicit networks only)
	stmtNet            map[string]int // statement node id -> network index

}

func (b *modelBuilder) add(n *Node) *Node {
	b.nodes[n.ID] = n
	b.m.Nodes = append(b.m.Nodes, n)
	return n
}

// build creates all nodes and edges. Order is deterministic: coils and FB
// instances first (so references to them resolve), then wires in source
// order, then the FB-call and coil edges in source order.
func (b *modelBuilder) build() error {
	for _, n := range b.nl.nodes {
		if n.isCall {
			continue
		}
		if _, dup := b.coils[n.target]; dup {
			continue // repeated writes share one coil node (each adds an edge)
		}
		b.coils[n.target] = b.add(&Node{ID: "c:" + n.target, Kind: "coil", Label: n.target, Line: n.line})
		b.stmtNet["c:"+n.target] = n.net
	}
	for _, d := range b.nl.fbDecls {
		b.fbNode(d.name, d.typ, d.line)
		b.stmtNet["f:"+d.name] = d.net
	}
	for _, n := range b.nl.nodes { // calls of instances declared in the ST header
		if n.isCall {
			b.fbNode(n.inst, "", n.line)
			if _, ok := b.stmtNet["f:"+n.inst]; !ok {
				b.stmtNet["f:"+n.inst] = n.net
			}
		}
	}
	for _, w := range b.nl.wireSrc {
		if _, err := b.resolveWire(w, nil); err != nil {
			return err
		}
	}
	coilWrites := map[string]int{}
	for _, n := range b.nl.nodes {
		b.curNet = n.net
		if n.isCall {
			fb := b.fbs[n.inst]
			if b.m.Calls == nil {
				b.m.Calls = map[string]int{}
			}
			b.m.Calls[n.inst]++
			for _, a := range n.args {
				if a.out {
					l1, c1 := a.val.pos()
					l2, c2 := a.val.end()
					b.m.Binds = append(b.m.Binds, Bind{From: n.inst, Pin: a.pin, Target: b.slice(l1, c1, l2, c2), Line: n.line})
					// `pin => target` writes outward: show the pin on the
					// output side; the binding itself reads as call text.
					ensurePin(&fb.Outputs, a.pin)
					continue
				}
				r, err := b.source(a.val, "b:f."+n.inst+"."+a.pin, nil)
				if err != nil {
					return err
				}
				ensurePin(&fb.Inputs, a.pin)
				b.m.Edges = append(b.m.Edges, b.edgeWithSpans(&Edge{
					From: r.node, FromPin: r.pin, To: fb.ID, ToPin: a.pin,
					Wire: r.wire, Negated: r.negated, Feedback: r.feedback,
					At: "f." + n.inst + "." + a.pin,
				}, a.val, r))
			}
			enFirst(fb)
		} else {
			baseID := "b:c." + n.target
			if k := coilWrites[n.target]; k > 0 {
				baseID += "#" + strconv.Itoa(k+1)
			}
			coilWrites[n.target]++
			r, err := b.source(n.source, baseID, nil)
			if err != nil {
				return err
			}
			b.m.Edges = append(b.m.Edges, b.edgeWithSpans(&Edge{
				From: r.node, FromPin: r.pin, To: b.coils[n.target].ID,
				Wire: r.wire, Negated: r.negated, Feedback: r.feedback,
				At: strings.TrimPrefix(baseID, "b:"),
			}, n.source, r))
		}
	}
	return nil
}

// edgeWithSpans anchors an edge for editing: Arg spans the consumer-side
// argument expression with its source text (where an inserted NOT goes, and
// what a rewire replaces — local to this consumer even when the value rides
// a shared wire), and, when negated, the spans of the NOT that did it.
func (b *modelBuilder) edgeWithSpans(e *Edge, arg expr, r outRef) *Edge {
	line, col := arg.pos()
	endLine, endCol := arg.end()
	e.Arg = &Span{
		Line: line, Col: col, EndLine: endLine, EndCol: endCol,
		Text: b.slice(line, col, endLine, endCol),
	}
	if r.negated {
		e.Not, e.Inner = r.notSpan, r.innerSpan
	}
	return e
}

// slice returns the source text between two 1-based positions (end
// exclusive), "" when out of range — a "" Text makes editors refuse the
// gesture rather than guess.
func (b *modelBuilder) slice(l1, c1, l2, c2 int) string {
	if l1 < 1 || l2 < l1 || l2 > len(b.src) {
		return ""
	}
	if l1 == l2 {
		line := b.src[l1-1]
		if c1 < 1 || c2 < c1 || c2-1 > len(line) {
			return ""
		}
		return line[c1-1 : c2-1]
	}
	var parts []string
	for l := l1; l <= l2; l++ {
		line := b.src[l-1]
		lo, hi := 0, len(line)
		if l == l1 {
			lo = c1 - 1
		}
		if l == l2 {
			hi = c2 - 1
		}
		if lo < 0 || hi < lo || hi > len(line) {
			return ""
		}
		parts = append(parts, line[lo:hi])
	}
	return strings.Join(parts, "\n")
}

// fbNode returns the node for an FB instance, creating it on first sight.
// Pin lists come from the built-in/user FB registries when the type is
// known; otherwise they accumulate from usage.
func (b *modelBuilder) fbNode(inst, typ string, line int) *Node {
	if n, ok := b.fbs[inst]; ok {
		if n.Type == "" && typ != "" {
			n.Type = typ
			b.fbPins(n)
		}
		return n
	}
	n := b.add(&Node{ID: "f:" + inst, Kind: "fb", Label: inst, Type: typ, Line: line})
	b.fbPins(n)
	b.fbs[inst] = n
	return n
}

func (b *modelBuilder) fbPins(n *Node) {
	var def *ir.FBDef
	if d, ok := b.userFBs[strings.ToUpper(n.Type)]; ok {
		def = d
	} else if d, ok := ir.FBs[strings.ToUpper(n.Type)]; ok {
		def = d
	}
	if def == nil {
		// A user block known only by its text (this file or a library):
		// its declared pins, so a fresh instance shows every one.
		if sig, ok := b.scope.Lookup(n.Type); ok {
			for _, p := range sig.Inputs {
				ensurePin(&n.Inputs, p.Name)
			}
			for _, p := range sig.InOuts {
				ensurePin(&n.Inputs, p.Name)
			}
			for _, p := range sig.Outputs {
				ensurePin(&n.Outputs, p.Name)
			}
		}
		return
	}
	for _, s := range def.Inputs {
		ensurePin(&n.Inputs, s.Name)
	}
	for _, s := range def.Outputs {
		ensurePin(&n.Outputs, s.Name)
	}
}

// resolveWire memoizes a named wire's source so fan-out shares one output
// pin. visited guards wire→wire cycles (same rule as the transpiler).
func (b *modelBuilder) resolveWire(name string, visited []string) (outRef, error) {
	if r, ok := b.wireOut[name]; ok {
		return r, nil
	}
	for _, v := range visited {
		if v == name {
			return outRef{}, fmt.Errorf("fbd: combinational loop through wire %q", name)
		}
	}
	saved := b.curNet
	b.curNet = b.nl.wireNet[name]
	r, err := b.source(b.nl.wires[name], "b:w."+name, append(visited, name))
	b.curNet = saved
	if err != nil {
		return outRef{}, err
	}
	if n, ok := b.nodes[r.node]; ok && n.Kind == "block" && n.ID == "b:w."+name {
		n.Wire = name
	}
	r.wire = name
	b.wireOut[name] = r
	return r, nil
}

// source resolves an expression to the output pin that carries its value,
// creating block/input nodes (and their internal edges) as needed. baseID is
// the node id to use if the expression itself is a call; nested calls extend
// it with their argument position, which keeps ids stable across reordering.
func (b *modelBuilder) source(e expr, baseID string, visited []string) (outRef, error) {
	switch x := e.(type) {
	case litExpr:
		// A literal is keyed by where it goes in (its consumer and pin,
		// the baseID), not by its place among the file's literals: an edit
		// elsewhere never moves another literal's @layout entry, so a
		// pinned position (and a writer's reading of it) stays with it.
		id := literalID(baseID, b.nodes)
		b.litOld["k:"+strconv.Itoa(b.litSeq)] = id
		b.litSeq++
		// Src.Text is the literal AS WRITTEN (sliced from the source, e.g.
		// TIME#5s), not the canonical label — editors verify and replace the
		// real bytes.
		raw := b.slice(x.line, x.col, x.endLine, x.endCol)
		if raw == "" {
			raw = x.text
		}
		b.add(&Node{
			ID: id, Kind: "input", Label: x.text, Line: x.line,
			Src: &Span{Line: x.line, Col: x.col, EndLine: x.endLine, EndCol: x.endCol, Text: raw},
		})
		return outRef{node: id}, nil
	case notExpr:
		r, err := b.source(x.inner, baseID, visited)
		r.negated = !r.negated
		il, ic := x.inner.pos()
		r.notSpan = &Span{Line: x.line, Col: x.col, Text: "NOT"}
		r.innerSpan = &Span{Line: il, Col: ic}
		return r, err
	case refExpr:
		if _, isWire := b.nl.wires[x.name]; isWire {
			if b.nl.wireNet[x.name] != b.curNet {
				// Another network's wire: a box naming it, not a line
				// across the network boundary.
				return outRef{node: b.inputChip(x.name, x.line).ID}, nil
			}
			return b.resolveWire(x.name, visited)
		}
		if c, ok := b.coils[x.name]; ok {
			// A variable read that is also coil-written: the classic seal-in
			// feedback wire, drawn from the coil back into the logic.
			return outRef{node: c.ID, feedback: true}, nil
		}
		if x.name == "_" {
			return outRef{node: b.openChip(x.line).ID}, nil
		}
		return outRef{node: b.inputChip(x.name, x.line).ID}, nil
	case accExpr:
		// An array-element/member read: a chip labeled with the accessor.
		// Reading the exact element a coil writes is feedback, same as a
		// plain variable seal-in.
		if c, ok := b.coils[x.text]; ok {
			return outRef{node: c.ID, feedback: true}, nil
		}
		return outRef{node: b.inputChip(x.text, x.line).ID}, nil
	case pinExpr:
		if fb, ok := b.fbs[x.inst]; ok {
			if net, ok := b.stmtNet[fb.ID]; ok && net != b.curNet {
				// Another network's instance output: a box, as TIA draws
				// a read of instance data from another network.
				return outRef{node: b.inputChip(x.inst+"."+x.pin, x.line).ID}, nil
			}
			ensurePin(&fb.Outputs, x.pin)
			return outRef{node: fb.ID, pin: x.pin}, nil
		}
		if _, isWire := b.nl.wires[x.inst]; isWire && strings.EqualFold(x.pin, "ENO") && b.nl.wireNet[x.inst] == b.curNet {
			// A block's ENO read as a wire (w.ENO): from the block's ENO pin.
			r, err := b.resolveWire(x.inst, visited)
			if err != nil {
				return outRef{}, err
			}
			if n, ok := b.nodes[r.node]; ok && n.Kind == "block" {
				ensurePin(&n.Outputs, "ENO")
				return outRef{node: n.ID, pin: "ENO"}, nil
			}
		}
		// Not an FB instance: a struct-member read like M.Speed.
		return outRef{node: b.inputChip(x.inst+"."+x.pin, x.line).ID}, nil
	case callExpr:
		b.exprOf[baseID] = x
		pins := b.pinsOf(x)
		inputs := pins
		if x.en != nil {
			inputs = append([]string{"EN"}, pins...)
		}
		outputs := []string{"OUT"}
		if x.eno != nil {
			outputs = append(outputs, "ENO")
		}
		n := b.add(&Node{
			ID: baseID, Kind: "block", Label: x.fn, Line: x.line,
			Inputs:  inputs,
			Outputs: outputs,
		})
		if x.eno != nil {
			l1, c1 := x.eno.pos()
			l2, c2 := x.eno.end()
			b.m.Binds = append(b.m.Binds, Bind{From: n.ID, Pin: "ENO", Target: b.slice(l1, c1, l2, c2), Line: x.line})
		}
		if x.en != nil {
			r, err := b.source(x.en, baseID+".en", visited)
			if err != nil {
				return outRef{}, err
			}
			b.m.Edges = append(b.m.Edges, b.edgeWithSpans(&Edge{
				From: r.node, FromPin: r.pin, To: n.ID, ToPin: "EN",
				Wire: r.wire, Negated: r.negated, Feedback: r.feedback,
				At: strings.TrimPrefix(baseID, "b:") + ".en",
			}, x.en, r))
		}
		for i, a := range x.args {
			r, err := b.source(a, baseID+"."+strconv.Itoa(i), visited)
			if err != nil {
				return outRef{}, err
			}
			b.m.Edges = append(b.m.Edges, b.edgeWithSpans(&Edge{
				From: r.node, FromPin: r.pin, To: n.ID, ToPin: pins[i],
				Wire: r.wire, Negated: r.negated, Feedback: r.feedback,
				At: strings.TrimPrefix(baseID, "b:") + "." + strconv.Itoa(i),
			}, a, r))
		}
		return outRef{node: n.ID, pin: "OUT"}, nil
	}
	return outRef{}, fmt.Errorf("fbd: unrenderable expression %T", e)
}

// inputChip returns the shared input node for a variable (or struct member
// path), creating it on first use.
func (b *modelBuilder) inputChip(name string, line int) *Node {
	if n, ok := b.inputs[name]; ok {
		return n
	}
	n := b.add(&Node{ID: "v:" + name, Kind: "input", Label: name, Line: line})
	b.inputs[name] = n
	return n
}

// openChip returns a fresh chip for one `_` open pin. `_` is no variable
// — each placeholder is its own hole — so it is never shared the way a
// tag's chip is: a block inserted with thirteen open pins draws thirteen `_`
// chips, one beside each pin, and retargeting one fills that pin alone.
// Ids run v:_, v:_#2, v:_#3, … in source order (the fan-out copies'
// v:Name#k shape; a per-use chip lives in one network, so splitByNetwork
// never copies it and the two schemes cannot collide).
func (b *modelBuilder) openChip(line int) *Node {
	b.openSeq++
	id := "v:_"
	if b.openSeq > 1 {
		id = fmt.Sprintf("v:_#%d", b.openSeq)
	}
	return b.add(&Node{ID: id, Kind: "input", Label: "_", Line: line})
}

// layer assigns longest-path layers: inputs at 0, every other node one past
// its deepest forward input. Feedback edges don't count, and any cycle among
// FB calls (legal — scan semantics) is broken deterministically by marking
// the closing edge as feedback. Coils are then aligned to the rightmost
// column, the IEC visual convention.
func (b *modelBuilder) layer() {
	inEdges := map[string][]*Edge{}
	for _, e := range b.m.Edges {
		inEdges[e.To] = append(inEdges[e.To], e)
	}
	const (
		white = 0 // unvisited
		grey  = 1 // in progress (on the DFS stack)
		black = 2 // done
	)
	state := map[string]int{}
	var visit func(id string) int
	visit = func(id string) int {
		n := b.nodes[id]
		if state[id] == black {
			return n.Layer
		}
		if state[id] == grey {
			return -1 // cycle: caller marks the closing edge as feedback
		}
		state[id] = grey
		layer := 0
		if n.Kind != "input" {
			deepest := -1
			for _, e := range inEdges[id] {
				if e.Feedback {
					continue
				}
				if l := visit(e.From); l < 0 {
					e.Feedback = true
				} else if l > deepest {
					deepest = l
				}
			}
			layer = deepest + 1
			if layer == 0 {
				layer = 1 // e.g. an FB with only feedback/constant-free inputs
			}
		}
		n.Layer = layer
		state[id] = black
		return layer
	}
	max := 0
	for _, n := range b.m.Nodes {
		if l := visit(n.ID); l > max {
			max = l
		}
	}
	for _, n := range b.m.Nodes {
		if n.Kind == "coil" {
			n.Layer = max
		}
	}
}

// components groups the non-input nodes (blocks, FBs, coils) into networks —
// the independently-drawn logic cones of an FBD sheet — via union-find over
// non-feedback edges. Input chips deliberately don't union: two networks
// reading the same variable stay separate sheets, each with its own copy of
// the variable box (splitByNetwork makes the copies). Component indices are
// deterministic: numbered by first appearance in the node list.
func (b *modelBuilder) components() map[string]int {
	parent := map[string]string{}
	var find func(string) string
	find = func(x string) string {
		if parent[x] == "" || parent[x] == x {
			parent[x] = x
			return x
		}
		r := find(parent[x])
		parent[x] = r
		return r
	}
	for _, n := range b.m.Nodes {
		if n.Kind != "input" {
			find(n.ID)
		}
	}
	for _, e := range b.m.Edges {
		if e.Feedback {
			continue
		}
		from, to := b.nodes[e.From], b.nodes[e.To]
		if from.Kind == "input" || to.Kind == "input" {
			continue
		}
		parent[find(e.From)] = find(e.To)
	}
	comp := map[string]int{}
	next := 0
	for _, n := range b.m.Nodes {
		if n.Kind == "input" {
			continue
		}
		r := find(n.ID)
		if _, ok := comp[r]; !ok {
			comp[r] = next
			next++
		}
		comp[n.ID] = comp[r]
	}
	return comp
}

// splitByNetwork gives each network its own copy of every input chip it
// reads (the IEC convention: a variable box repeats per network) and turns
// cross-network coil reads into ordinary variable chips — only a read inside
// the coil's own cone stays drawn as a seal-in feedback wire. The first
// network to use a chip keeps the original id; later copies append #2, #3, …
// so ids stay deterministic diff keys.
func (b *modelBuilder) splitByNetwork(comp map[string]int) {
	// chip instance per (variable label, network)
	byComp := map[string]map[int]*Node{}
	count := map[string]int{}
	instance := func(baseID, label string, c int) *Node {
		if byComp[baseID] == nil {
			byComp[baseID] = map[int]*Node{}
		}
		if n, ok := byComp[baseID][c]; ok {
			return n
		}
		count[baseID]++
		k := count[baseID]
		if orig, ok := b.nodes[baseID]; ok && orig.Kind == "input" && k == 1 {
			byComp[baseID][c] = orig // first network keeps the original chip
			return orig
		}
		id := baseID
		if k > 1 {
			id = fmt.Sprintf("%s#%d", baseID, k)
		}
		line := 0
		if orig, ok := b.nodes[baseID]; ok {
			line = orig.Line
		}
		n := b.add(&Node{ID: id, Kind: "input", Label: label, Line: line})
		byComp[baseID][c] = n
		return n
	}
	for _, e := range b.m.Edges {
		tc := comp[e.To]
		from := b.nodes[e.From]
		switch {
		case from.Kind == "input":
			// Literals are per-use already; shared variable chips re-home to
			// the reading network's copy.
			if strings.HasPrefix(from.ID, "v:") {
				e.From = instance(from.ID, from.Label, tc).ID
			}
		case from.Kind == "coil" && e.Feedback && comp[e.From] != tc:
			// Reading another network's coil: a variable box, not a wire
			// across the sheet.
			e.From = instance("v:"+from.Label, from.Label, tc).ID
			e.Feedback = false
		}
	}
	// Drop variable chips whose consumers all moved to copies.
	used := map[string]bool{}
	for _, e := range b.m.Edges {
		used[e.From] = true
		used[e.To] = true
	}
	kept := b.m.Nodes[:0]
	for _, n := range b.m.Nodes {
		if n.Kind == "input" && !used[n.ID] {
			delete(b.nodes, n.ID)
			continue
		}
		kept = append(kept, n)
	}
	b.m.Nodes = kept
}

// placeInputs pulls every input chip up against its nearest consumer —
// layer = min(consumer layer) − 1 — instead of a single far-left column, so
// wires stay short. Runs after layer(); chips contribute 0 to block depths
// either way.
func (b *modelBuilder) placeInputs() {
	minTo := map[string]int{}
	for _, e := range b.m.Edges {
		if from := b.nodes[e.From]; from == nil || from.Kind != "input" {
			continue
		}
		l := b.nodes[e.To].Layer
		if cur, ok := minTo[e.From]; !ok || l < cur {
			minTo[e.From] = l
		}
	}
	for _, n := range b.m.Nodes {
		if n.Kind != "input" {
			continue
		}
		if l, ok := minTo[n.ID]; ok && l > 0 {
			n.Layer = l - 1
		}
	}
}

// alignCoils right-aligns each coil to its own network's deepest layer (each
// network is drawn as an independent band, so a global rail would just
// stretch wires).
func (b *modelBuilder) alignCoils(comp map[string]int) {
	maxOf := map[int]int{}
	for _, n := range b.m.Nodes {
		if c, ok := comp[n.ID]; ok && n.Layer > maxOf[c] {
			maxOf[c] = n.Layer
		}
	}
	for _, n := range b.m.Nodes {
		if n.Kind == "coil" {
			n.Layer = maxOf[comp[n.ID]]
		}
	}
}

// explicitNetworks reports whether the body declares networks (a NETWORK
// line); without one the body is a single network and the model says so by
// leaving Networks (and every Node.Net) out.
func (nl *netlist) explicitNetworks() bool {
	return len(nl.networks) > 1 || len(nl.networks) == 1 && !nl.networks[0].implicit
}

// numberNetworks stamps the model with the networks (#207): each statement
// node's execution order within its network (Exec), and — when the body
// declares networks — the network list and each node's network number.
// Statements carry their network from the parse; inline blocks take their
// component's, input chips their consumer's, notes the network whose lines
// they sit in.
func (b *modelBuilder) numberNetworks(comp map[string]int) {
	_ = b.nl.prepareExec() // a bad ENO read is the transpiler's diagnostic
	if order, err := b.nl.order(); err == nil {
		seq := map[int]int{}
		for _, i := range order {
			n := b.nl.nodes[i]
			seq[n.net]++
			id := "c:" + n.target
			if n.isCall {
				id = "f:" + n.inst
			}
			if node, ok := b.nodes[id]; ok && node.Exec == 0 {
				node.Exec = seq[n.net]
			}
		}
	}
	if !b.nl.explicitNetworks() {
		return
	}
	for i, nw := range b.nl.networks {
		b.m.Networks = append(b.m.Networks, Network{Number: i + 1, Title: nw.title, Line: nw.line, Implicit: nw.implicit})
	}
	compNet := map[int]int{}
	for id, net := range b.stmtNet {
		if c, ok := comp[id]; ok {
			compNet[c] = net
		}
	}
	for w, net := range b.nl.wireNet {
		if c, ok := comp["b:w."+w]; ok {
			if _, set := compNet[c]; !set {
				compNet[c] = net
			}
		}
	}
	for _, n := range b.m.Nodes {
		if c, ok := comp[n.ID]; ok {
			if net, ok := compNet[c]; ok {
				n.Net = net + 1
			}
		}
	}
	for _, e := range b.m.Edges {
		from, to := b.nodes[e.From], b.nodes[e.To]
		if from != nil && to != nil && from.Kind == "input" && from.Net == 0 {
			from.Net = to.Net
		}
	}
	for _, n := range b.m.Nodes {
		if n.Kind == "comment" {
			n.Net = b.netAtLine(n.Line)
		}
	}
}

// netAtLine is the number of the network whose lines hold source line l.
func (b *modelBuilder) netAtLine(l int) int {
	num := 1
	for i, nw := range b.nl.networks {
		if !nw.implicit && nw.line <= l {
			num = i + 1
		}
	}
	return num
}

// formalPins names a block's inputs: as the call names them (a formal
// call), else by the standard's names (blockPins).
func formalPins(c callExpr) []string {
	if c.names != nil {
		return c.names
	}
	return blockPins(c.fn, len(c.args))
}

// pinsOf is formalPins, with a user FUNCTION's own input names for a
// positional call of one in scope (ScaleAnalog's Raw/EngLo/EngHi, not
// IN1..IN3) — the names its declaration gives them.
func (b *modelBuilder) pinsOf(c callExpr) []string {
	if c.names == nil {
		if f, ok := b.scope.Function(c.fn); ok && len(f.Inputs) == len(c.args) {
			pins := make([]string, len(f.Inputs))
			for i, p := range f.Inputs {
				pins[i] = p.Name
			}
			return pins
		}
	}
	return formalPins(c)
}

// enFirst moves an FB's EN pin to the top, where IEC draws it.
func enFirst(n *Node) {
	for i, p := range n.Inputs {
		if strings.EqualFold(p, "EN") && i > 0 {
			n.Inputs = append([]string{p}, append(n.Inputs[:i:i], n.Inputs[i+1:]...)...)
			return
		}
	}
}

func ensurePin(pins *[]string, name string) {
	for _, p := range *pins {
		if p == name {
			return
		}
	}
	*pins = append(*pins, name)
}

// BlockPins is blockPins for callers outside the package — the language
// server's signature help names a call's parameters the way the diagram
// names the block's pins, so the two never disagree.
func BlockPins(fn string, n int) []string { return blockPins(fn, n) }

// blockPins names an operator/function block's input pins per IEC
// convention (ir.FormalNames — one table with the ST lowering's formal
// calls and the language server).
func blockPins(fn string, n int) []string { return ir.FormalNames(fn, n) }

var pouNameRe = regexp.MustCompile(`(?im)^\s*(PROGRAM|FUNCTION_BLOCK)\s+([A-Za-z_][A-Za-z0-9_]*)`)

// ownPOU is the PROGRAM/FUNCTION_BLOCK header line that owns the FBD body:
// the LAST one in the header, since a file may define ST library blocks
// ahead of its program. Matched against comment-stripped text so a
// `(* ... *)` doc comment whose text happens to start a line with "PROGRAM "
// or "FUNCTION_BLOCK " isn't mistaken for the real declaration. nil if none.
func ownPOU(header string) []string {
	all := pouNameRe.FindAllStringSubmatch(stripComments(header), -1)
	if len(all) == 0 {
		return nil
	}
	return all[len(all)-1]
}

// pouName extracts the POU identifier from the ST header, "" if not found.
func pouName(header string) string {
	if m := ownPOU(header); m != nil {
		return m[2]
	}
	return ""
}

// pouIsBlock reports whether the body's POU is a FUNCTION_BLOCK.
func pouIsBlock(header string) bool {
	m := ownPOU(header)
	return m != nil && strings.EqualFold(m[1], "FUNCTION_BLOCK")
}

// Header declaration scanning for the variables panel — the shared
// hdrvars scanner, which reads compact forms (several declarations on a
// line, a whole `VAR … END_VAR` on one line) and skips comments.
func parseVarDecls(header string) []VarDecl {
	var out []VarDecl
	for _, d := range hdrvars.Scan(header) {
		out = append(out, VarDecl{Name: d.Name, Type: d.Type, Init: d.Init, Section: d.Section, Line: d.Line})
	}
	return out
}

// literalID is a literal chip's id: k: and the consumer-side baseID it is
// read at (k:c.Q, k:w.BAND_02.1, k:f.t1.PT). The rare second literal at
// one place (two calls of one instance setting one pin) takes ~2, ~3.
func literalID(baseID string, taken map[string]*Node) string {
	base := "k:" + strings.TrimPrefix(baseID, "b:")
	id := base
	for i := 2; taken[id] != nil; i++ {
		id = base + "~" + strconv.Itoa(i)
	}
	return id
}

// migrateLiteralKeys reads a @layout block written before literals were
// keyed by consumer (k:0, k:1, … in source order): each such entry moves to
// its literal's id. The ordinals are exact for the text they were written
// with, and the editor's next layout write stores the new ids, after which
// an inserted literal no longer shifts them.
func (b *modelBuilder) migrateLiteralKeys() {
	for old, id := range b.litOld {
		e, ok := b.layout[old]
		if !ok {
			continue
		}
		delete(b.layout, old)
		b.literalKeysMigrated = true
		if _, set := b.layout[id]; !set {
			b.layout[id] = e
		}
	}
}
