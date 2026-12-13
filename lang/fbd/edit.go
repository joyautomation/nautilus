package fbd

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/lang/internal/seed"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/lang/st"
)

// Structural edit operations for diagram tooling. A gesture in the FBD
// editor becomes an EditOp addressed by the render model's stable ids; the
// op resolves against a FRESH parse of the current source (so a moved buffer
// can't misfire) and returns the minimal text edits that realize it. The
// text stays the source of truth; no consumer ever computes spans itself.

// TextEdit is one replacement in the .fbd source: 1-based positions, end
// exclusive. An empty NewText deletes; Line==EndLine+Col==EndCol inserts.
type TextEdit struct {
	Line    int    `json:"line"`
	Col     int    `json:"col"`
	EndLine int    `json:"endLine"`
	EndCol  int    `json:"endCol"`
	NewText string `json:"newText"`
}

// EditOp is one structural edit, addressed by render-model ids:
//
//	setLiteral  Node (a k: constant chip), Value
//	toggleNot   To/ToPin (+From/FromPin to disambiguate fan-in)
//	rewire      To/ToPin (+From/FromPin), Source node id (+SourcePin for FBs)
//	rename      Node (b:w.* wire or f:* instance), NewName
//	deleteNode  Node (b:w.* wire, c:* coil, or f:* instance), or Nodes — a
//	            whole selection resolved against ONE parse (comment ids are
//	            ordinals, so per-node ops would retarget after the first)
//	init        (blank source only) write the PROGRAM skeleton
//	insertStatement  Text (netlist statement(s), validated before insert)
//	setLayout   Node, X, Y — pin a dragged node's position
//	clearLayout Node (one entry) or nothing (whole block → full auto-layout)
//	disconnect  To/ToPin (+From/FromPin) — remove the connection into a pin
//	addInput    Node (extensible block), Source (+SourcePin) — append an arg
//	declareVar  NewName, Value (type), Text (section) — add a declaration
//	duplicate   Nodes (+ Text: the source they were copied from, KeepRefs)
//	addNetwork, renameNetwork, moveNetwork, removeNetwork — networks.go;
//	insertStatement with Node n:K lands at the end of network K
type EditOp struct {
	Type      string `json:"type"`
	Node      string `json:"node,omitempty"`
	To        string `json:"to,omitempty"`
	ToPin     string `json:"toPin,omitempty"`
	From      string `json:"from,omitempty"`
	FromPin   string `json:"fromPin,omitempty"`
	Value     string `json:"value,omitempty"`
	NewName   string `json:"newName,omitempty"`
	Source    string `json:"source,omitempty"`
	SourcePin string `json:"sourcePin,omitempty"`
	Text      string `json:"text,omitempty"`
	X         *int   `json:"x,omitempty"`
	Y         *int   `json:"y,omitempty"`
	// Entries batches setLayout: a multi-node drag pins every moved node in
	// ONE op — one text edit, no lost updates.
	Entries []LayoutOpEntry `json:"entries,omitempty"`
	// Nodes lists the selection for duplicate (copy/paste) and a batched
	// deleteNode.
	Nodes []string `json:"nodes,omitempty"`
	// KeepRefs (duplicate with a Text snapshot — a cut's paste) keeps
	// references outside the selection wired instead of severing them.
	KeepRefs bool `json:"keepRefs,omitempty"`
	// Pou names the PROGRAM a blank file is seeded with (see ApplyEdit).
	Pou string `json:"pou,omitempty"`
}

// LayoutOpEntry is one node's pinned position in a batched setLayout.
type LayoutOpEntry struct {
	Node string `json:"node"`
	X    int    `json:"x"`
	Y    int    `json:"y"`
}

// ApplyEdit resolves op against src and returns the text edits realizing it.
//
// Blank source (a 0-byte new file) seeds: the op applies to a PROGRAM
// skeleton named op.Pou, and the result replaces the file in one edit.
//
// libs (optional) are the project's library sources, so a library block's
// pins are known the way GraphWithLibs draws them.
func ApplyEdit(src string, op EditOp, libs ...string) ([]TextEdit, error) {
	if seed.Blank(src) {
		return seedEdit(src, op)
	}
	b, err := buildModelIn(src, libs)
	if err != nil {
		return nil, err
	}
	edits, err := b.applyOp(op)
	if err == nil && len(edits) > 0 && b.refsLegacy && !b.refsWritten {
		// Imported before the literal-refs list: this edit writes it, from
		// the placed literals as they were, before a drag or an auto
		// layout could change which literals are placed (literalrefs.go).
		if lay, lerr := b.writeLiteralRefs(b.m.LiteralRefs); lerr == nil {
			edits = append(edits, lay...)
		}
	}
	if err != nil || len(edits) == 0 || !b.literalKeysMigrated {
		return edits, err
	}
	// The file's @layout still has ordinal literal keys (k:0, …), read
	// against this text: store them by consumer now, with this edit, before
	// one that adds or removes a literal shifts what the ordinals name.
	for _, e := range edits {
		if e.EndLine >= b.layoutStart && e.Line <= b.layoutEnd+1 {
			return edits, nil // the op wrote the block itself, from b.layout
		}
	}
	lay, err := b.writeLayout(b.layout)
	if err != nil {
		return edits, nil
	}
	return append(edits, lay...), nil
}

// applyOp is ApplyEdit's op on a built model.
func (b *modelBuilder) applyOp(op EditOp) ([]TextEdit, error) {
	switch op.Type {
	case "setLiteral":
		return b.opSetLiteral(op)
	case "toggleNot":
		return b.opToggleNot(op)
	case "rewire":
		return b.opRewire(op)
	case "rename":
		return b.opRename(op)
	case "deleteNode":
		if len(op.Nodes) > 0 {
			return b.opDeleteNodes(op.Nodes)
		}
		return b.opDeleteNodes([]string{op.Node})
	case "init":
		return nil, nil // already a POU — nothing to seed
	case "insertStatement":
		return b.opInsert(op)
	case "literalRef":
		return b.opLiteralRef(op)
	case "setLayout":
		return b.opSetLayout(op)
	case "clearLayout":
		return b.opClearLayout(op)
	case "disconnect":
		return b.opDisconnect(op)
	case "addInput":
		return b.opAddInput(op)
	case "declareVar":
		return b.opDeclareVar(op)
	case "deleteVar":
		return b.opDeleteVar(op)
	case "setComment":
		return b.opSetComment(op)
	case "duplicate":
		return b.opDuplicate(op)
	case "retarget":
		return b.opRetarget(op)
	case "addNetwork":
		return b.opAddNetwork(op)
	case "renameNetwork":
		return b.opRenameNetwork(op)
	case "moveNetwork":
		return b.opMoveNetwork(op)
	case "removeNetwork":
		return b.opRemoveNetwork(op)
	}
	return nil, fmt.Errorf("fbd edit: unknown op %q", op.Type)
}

func spanEdit(s *Span, newText string) TextEdit {
	return TextEdit{Line: s.Line, Col: s.Col, EndLine: s.EndLine, EndCol: s.EndCol, NewText: newText}
}

func posEdit(s exprPos, newText string) TextEdit {
	return TextEdit{Line: s.line, Col: s.col, EndLine: s.endLine, EndCol: s.endCol, NewText: newText}
}

// ── setLiteral ─────────────────────────────────────────────────────────────

func (b *modelBuilder) opSetLiteral(op EditOp) ([]TextEdit, error) {
	n, ok := b.nodes[op.Node]
	if !ok || n.Src == nil {
		return nil, fmt.Errorf("fbd edit: %q is not an editable constant", op.Node)
	}
	v := strings.TrimSpace(op.Value)
	if !isLiteral(v) {
		return nil, fmt.Errorf("fbd edit: %q is not a literal value", v)
	}
	if v == n.Src.Text {
		return nil, nil
	}
	return []TextEdit{spanEdit(n.Src, v)}, nil
}

// isLiteral accepts exactly the constants the netlist grammar does: one
// number/string/time/typed-literal token, or TRUE/FALSE. A string the lexer
// could not read ('abc, 'a$Qb') is not one: the edit would write a file
// that does not parse.
func isLiteral(v string) bool {
	toks, lexErrs := st.LexErrors(v)
	if len(lexErrs) > 0 || len(toks) != 2 { // token + EOF
		return false
	}
	switch toks[0].Type {
	case st.TokenNumber, st.TokenString, st.TokenTimeLiteral, st.TokenTypedLiteral:
		return true
	case st.TokenIdent:
		u := strings.ToUpper(toks[0].Literal)
		return u == "TRUE" || u == "FALSE"
	}
	return false
}

// ── toggleNot / rewire ─────────────────────────────────────────────────────

// findEdge locates the edge for an input pin; From/FromPin disambiguate when
// a pin legitimately has fan-in (repeated coil writes).
func (b *modelBuilder) findEdge(op EditOp) (*Edge, error) {
	var match *Edge
	for _, e := range b.m.Edges {
		if e.To != op.To || e.ToPin != op.ToPin {
			continue
		}
		if op.From != "" && (e.From != op.From || e.FromPin != op.FromPin) {
			continue
		}
		if match != nil {
			return nil, fmt.Errorf("fbd edit: ambiguous input %s.%s", op.To, op.ToPin)
		}
		match = e
	}
	if match == nil {
		return nil, fmt.Errorf("fbd edit: no connection into %s.%s", op.To, op.ToPin)
	}
	if match.Arg == nil || match.Arg.Text == "" {
		return nil, fmt.Errorf("fbd edit: connection into %s.%s has no editable source span", op.To, op.ToPin)
	}
	return match, nil
}

func (b *modelBuilder) opToggleNot(op EditOp) ([]TextEdit, error) {
	e, err := b.findEdge(op)
	if err != nil {
		return nil, err
	}
	if e.Negated && e.Not != nil && e.Inner != nil {
		// Delete [NOT, operand) — the keyword and its whitespace.
		return []TextEdit{{
			Line: e.Not.Line, Col: e.Not.Col,
			EndLine: e.Inner.Line, EndCol: e.Inner.Col,
		}}, nil
	}
	return []TextEdit{{
		Line: e.Arg.Line, Col: e.Arg.Col,
		EndLine: e.Arg.Line, EndCol: e.Arg.Col,
		NewText: "NOT ",
	}}, nil
}

func (b *modelBuilder) opRewire(op EditOp) ([]TextEdit, error) {
	// Dropping onto a ghost output chip writes its first (real) coil.
	if strings.HasPrefix(op.To, "g:out.") {
		return b.wireGhostCoil(op)
	}
	e, err := b.findEdge(op)
	if err != nil {
		// Dropping a wire on a currently-unwired FB input pin ADDS the named
		// argument to the call — how a freshly inserted block gets hooked up.
		if strings.HasPrefix(op.To, "f:") && strings.Contains(err.Error(), "no connection") {
			return b.wireNewFBPin(op)
		}
		if strings.EqualFold(op.ToPin, "EN") && strings.Contains(err.Error(), "no connection") {
			return b.wireNewEN(op)
		}
		return nil, err
	}
	ref, err := b.refText(op.Source, op.SourcePin)
	if err != nil {
		return nil, err
	}
	if ref == e.Arg.Text {
		return nil, nil
	}
	// The read at this place is now another source: an own box Studio drew
	// for the old one goes (ownboxes.go).
	own := "k:" + e.At
	dropOwn := func(already func(string) (string, bool)) []TextEdit {
		if _, ok := b.own["r:"+e.At]; !ok || e.At == "" {
			return nil
		}
		if already != nil {
			if _, keep := already(own); !keep {
				return nil // the layout remap drops it
			}
		}
		return b.remapOwnBoxes(func(id string) (string, bool) { return id, id != own })
	}
	// A ghost source just became real text: its pin moves to the real chip id.
	if lay := b.ghostConsumed(op.Source); lay != nil {
		return append(append([]TextEdit{spanEdit(e.Arg, ref)}, lay...), dropOwn(nil)...), nil
	}
	// A literal rewired away from its pin takes its layout entry along, or
	// a literal put there later would inherit its place.
	if strings.HasPrefix(e.From, "k:") {
		drop := idPrefixDrop(e.From)
		return append(append([]TextEdit{spanEdit(e.Arg, ref)}, b.remapLayout(drop)...), dropOwn(drop)...), nil
	}
	return append([]TextEdit{spanEdit(e.Arg, ref)}, dropOwn(nil)...), nil
}

// wireNewFBPin appends "PIN := ref" to an FB call for a pin that has no
// argument yet.
func (b *modelBuilder) wireNewFBPin(op EditOp) ([]TextEdit, error) {
	inst := strings.TrimPrefix(op.To, "f:")
	fbNode, ok := b.nodes[op.To]
	if !ok {
		return nil, fmt.Errorf("fbd edit: unknown instance %q", inst)
	}
	// EN is every call's execution-control input, drawn or not.
	valid := strings.EqualFold(op.ToPin, "EN")
	for _, p := range fbNode.Inputs {
		if p == op.ToPin {
			valid = true
		}
	}
	if !valid {
		return nil, fmt.Errorf("fbd edit: %s has no input pin %q", inst, op.ToPin)
	}
	ref, err := b.refText(op.Source, op.SourcePin)
	if err != nil {
		return nil, err
	}
	for _, n := range b.nl.nodes {
		if n.isCall && n.inst == inst && len(n.args) > 0 {
			l, c := n.args[len(n.args)-1].val.end()
			return append([]TextEdit{{Line: l, Col: c, EndLine: l, EndCol: c,
				NewText: ", " + op.ToPin + " := " + ref}}, b.ghostConsumed(op.Source)...), nil
		}
	}
	return nil, fmt.Errorf("fbd edit: %s has no call statement to extend", inst)
}

// wireNewEN binds a function block's EN (its execution control) for the
// first time: `EN := ref` goes in first, where the diagram draws the pin.
func (b *modelBuilder) wireNewEN(op EditOp) ([]TextEdit, error) {
	call, ok := b.exprOf[op.To]
	if !ok {
		return nil, fmt.Errorf("fbd edit: %q has no EN to wire", op.To)
	}
	ref, err := b.refText(op.Source, op.SourcePin)
	if err != nil {
		return nil, err
	}
	text := "EN := " + ref
	if len(call.items) > 0 {
		text += ", "
	}
	at := call.open
	return append([]TextEdit{{Line: at.line, Col: at.col, EndLine: at.line, EndCol: at.col, NewText: text}},
		b.ghostConsumed(op.Source)...), nil
}

// refText is the netlist expression that reads a node's output: the variable
// or wire name, or inst.pin for a function block.
func (b *modelBuilder) refText(nodeID, pin string) (string, error) {
	n, ok := b.nodes[nodeID]
	if !ok {
		return "", fmt.Errorf("fbd edit: unknown source %q", nodeID)
	}
	switch n.Kind {
	case "input", "coil":
		return n.Label, nil
	case "fb":
		if pin == "" {
			if len(n.Outputs) == 0 {
				return "", fmt.Errorf("fbd edit: %s has no output pins", n.Label)
			}
			pin = n.Outputs[0]
		}
		return n.Label + "." + pin, nil
	case "block":
		if n.Wire == "" {
			return "", fmt.Errorf("fbd edit: name this block's output wire before connecting it elsewhere")
		}
		if strings.EqualFold(pin, "ENO") {
			return n.Wire + ".ENO", nil
		}
		return n.Wire, nil
	}
	return "", fmt.Errorf("fbd edit: %q cannot be a source", nodeID)
}

// ── rename ─────────────────────────────────────────────────────────────────

var identRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// refTextValid reports whether s parses as a single reference — a plain
// tag, an array element/member accessor (Levels[2], tbl[i].val), or an
// inst.pin read — the only texts an edit may write into an argument. The
// judge is the real netlist parser, so an edit can never produce text the
// next parse rejects.
func refTextValid(s string) bool {
	nl, err := parseNetlist("__t := "+s+"\n", 0, false)
	if err != nil || len(nl.nodes) != 1 || nl.nodes[0].isCall {
		return false
	}
	switch nl.nodes[0].source.(type) {
	case refExpr, accExpr, pinExpr:
		return true
	}
	return false
}

func (b *modelBuilder) opRename(op EditOp) ([]TextEdit, error) {
	newName := strings.TrimSpace(op.NewName)
	if !identRe.MatchString(newName) {
		return nil, fmt.Errorf("fbd edit: %q is not a valid identifier", newName)
	}
	if b.nameTaken(newName) {
		return nil, fmt.Errorf("fbd edit: the name %q is already in use", newName)
	}
	switch {
	case strings.HasPrefix(op.Node, "b:w."):
		return b.renameWire(strings.TrimPrefix(op.Node, "b:w."), newName)
	case strings.HasPrefix(op.Node, "f:"):
		return b.renameInstance(strings.TrimPrefix(op.Node, "f:"), newName)
	case strings.HasPrefix(op.Node, "c:"), strings.HasPrefix(op.Node, "v:"):
		return nil, fmt.Errorf("fbd edit: %q is a variable — rename it in the declarations (the netlist follows the declaration)", op.Node)
	}
	return nil, fmt.Errorf("fbd edit: %q is not renameable", op.Node)
}

func (b *modelBuilder) nameTaken(name string) bool {
	if _, ok := b.nl.wires[name]; ok {
		return true
	}
	for _, d := range b.nl.fbDecls {
		if d.name == name {
			return true
		}
	}
	for _, n := range b.nl.nodes {
		if !n.isCall && n.target == name {
			return true
		}
	}
	return false
}

func (b *modelBuilder) renameWire(name, newName string) ([]TextEdit, error) {
	lhs, ok := b.nl.wirePos[name]
	if !ok {
		return nil, fmt.Errorf("fbd edit: no wire named %q", name)
	}
	edits := []TextEdit{posEdit(lhs, newName)}
	b.eachExpr(func(e expr) {
		if r, ok := e.(refExpr); ok && r.name == name {
			edits = append(edits, posEdit(r.exprPos, newName))
		}
	})
	// The wire's block and the literals read into it (k:w.<name>.<i>)
	// are keyed by its name.
	wireRewrite := idPrefixRewrite("b:w."+name, "b:w."+newName)
	litRewrite := idPrefixRewrite("k:w."+name, "k:w."+newName)
	edits = append(edits, b.remapLayout(func(id string) (string, bool) {
		id, _ = wireRewrite(id)
		id, _ = litRewrite(id)
		return id, true
	})...)
	return edits, nil
}

// idPrefixRewrite moves layout entries when a rename changes node ids: the
// exact id and any nested ".suffix" children follow the new name.
func idPrefixRewrite(oldPrefix, newPrefix string) func(string) (string, bool) {
	return func(id string) (string, bool) {
		if id == oldPrefix {
			return newPrefix, true
		}
		if strings.HasPrefix(id, oldPrefix+".") {
			return newPrefix + id[len(oldPrefix):], true
		}
		return id, true
	}
}

// idPrefixDrop removes layout entries for a deleted node and its children.
func idPrefixDrop(prefixes ...string) func(string) (string, bool) {
	return func(id string) (string, bool) {
		for _, p := range prefixes {
			if id == p || strings.HasPrefix(id, p+".") || strings.HasPrefix(id, p+"#") || strings.HasPrefix(id, p+"~") {
				return "", false
			}
		}
		return id, true
	}
}

func (b *modelBuilder) renameInstance(inst, newName string) ([]TextEdit, error) {
	var edits []TextEdit
	for _, d := range b.nl.fbDecls {
		if d.name == inst {
			edits = append(edits, posEdit(d.namePos, newName))
		}
	}
	if len(edits) == 0 {
		return nil, fmt.Errorf("fbd edit: no instance named %q", inst)
	}
	for _, n := range b.nl.nodes {
		// A call statement separate from the declaration repeats the name.
		if n.isCall && n.inst == inst && n.lhs != (exprPos{}) {
			dup := false
			for _, d := range b.nl.fbDecls {
				if d.name == inst && d.namePos == n.lhs {
					dup = true // inline decl+call: one token, already edited
				}
			}
			if !dup {
				edits = append(edits, posEdit(n.lhs, newName))
			}
		}
	}
	b.eachExpr(func(e expr) {
		if pe, ok := e.(pinExpr); ok && pe.inst == inst {
			// The span covers inst.pin; replace just the instance part.
			edits = append(edits, TextEdit{
				Line: pe.line, Col: pe.col,
				EndLine: pe.line, EndCol: pe.col + len(inst),
				NewText: newName,
			})
		}
	})
	instRewrite := idPrefixRewrite("f:"+inst, "f:"+newName)
	argRewrite := idPrefixRewrite("b:f."+inst, "b:f."+newName)
	litRewrite := idPrefixRewrite("k:f."+inst, "k:f."+newName)
	edits = append(edits, b.remapLayout(func(id string) (string, bool) {
		id, _ = instRewrite(id)
		id, _ = argRewrite(id)
		id, _ = litRewrite(id)
		return id, true
	})...)
	return edits, nil
}

// eachExpr walks every expression in the netlist (wire definitions, coil
// sources, FB call arguments), depth-first.
func (b *modelBuilder) eachExpr(visit func(expr)) {
	var walk func(e expr)
	walk = func(e expr) {
		visit(e)
		switch x := e.(type) {
		case notExpr:
			walk(x.inner)
		case callExpr:
			for _, a := range x.reads() {
				walk(a)
			}
		}
	}
	for _, name := range b.nl.wireSrc {
		walk(b.nl.wires[name])
	}
	for _, n := range b.nl.nodes {
		if n.isCall {
			for _, a := range n.args {
				walk(a.val)
			}
		} else {
			walk(n.source)
		}
	}
}

// ── insertStatement ────────────────────────────────────────────────────────

// opInsert appends netlist statement(s) just above END_FBD — validated as a
// parseable fragment with no name collisions BEFORE anything is written, so
// a bad palette entry becomes an explanation instead of a broken file.
func (b *modelBuilder) opInsert(op EditOp) ([]TextEdit, error) {
	stmt := strings.TrimSpace(op.Text)
	if stmt == "" {
		return nil, fmt.Errorf("fbd edit: nothing to insert")
	}
	frag, err := parseNetlist(stmt, 0, false)
	if err != nil {
		return nil, fmt.Errorf("fbd edit: not a valid netlist statement: %v", err)
	}
	for _, w := range frag.wireSrc {
		if b.nameTaken(w) {
			return nil, fmt.Errorf("fbd edit: the name %q is already in use", w)
		}
	}
	for _, d := range frag.fbDecls {
		if b.nameTaken(d.name) {
			return nil, fmt.Errorf("fbd edit: the name %q is already in use", d.name)
		}
	}
	// Scanned on comment-stripped text so a `(* ... *)` doc comment whose
	// text happens to contain a bare "END_FBD" line isn't mistaken for the
	// real closer.
	endFBD := -1
	for i, line := range b.srcStripped {
		if strings.EqualFold(strings.TrimSpace(line), "END_FBD") {
			endFBD = i + 1 // 1-based
		}
	}
	if endFBD == -1 {
		return nil, fmt.Errorf("fbd edit: no END_FBD to insert before")
	}
	if strings.HasPrefix(op.Node, "n:") {
		// Into a network: at its end rather than the body's.
		if endFBD, err = b.stmtInsertLine(op); err != nil {
			return nil, err
		}
	}
	var text strings.Builder
	for _, line := range strings.Split(stmt, "\n") {
		text.WriteString("  " + strings.TrimSpace(line) + "\n")
	}
	return []TextEdit{{Line: endFBD, Col: 1, EndLine: endFBD, EndCol: 1, NewText: text.String()}}, nil
}

// ── deleteNode ─────────────────────────────────────────────────────────────

// opDeleteNodes deletes a selection in ONE op: every id resolves against
// the same parse, the statement deletions merge, and the layout block is
// rewritten once — dropping the deleted nodes' pins and renumbering the
// cm:N pins of notes that follow a deleted note, so they stay on their note.
func (b *modelBuilder) opDeleteNodes(ids []string) ([]TextEdit, error) {
	var edits []TextEdit
	var drop []string
	goneComments := map[int]bool{}
	seen := map[string]bool{}
	var rideAlong []string
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		// Input chips, constants, and a coil's inline blocks own no
		// statement of their own — they die (or survive) with whatever
		// references them. Select-all hands them over with everything
		// else; refusing the whole batch over them made Del a no-op.
		if rideAlongID(id) {
			rideAlong = append(rideAlong, id)
			continue
		}
		e, d, err := b.deleteTargets(id)
		if err != nil {
			return nil, err
		}
		edits = append(edits, e...)
		drop = append(drop, d...)
		if n, ok := commentOrdinal(id); ok {
			goneComments[n] = true
		}
	}
	if len(rideAlong) > 0 && len(edits) == 0 && len(drop) == 0 {
		// Nothing deletable in the selection: report the first id the way
		// a lone delete always has.
		_, _, err := b.deleteTargets(rideAlong[0])
		return nil, err
	}
	// A deleted statement's literals (k:w.hot.1 of b:w.hot) go with it, or
	// a later statement of the same name would inherit their positions.
	for _, d := range drop {
		if rest, ok := strings.CutPrefix(d, "b:"); ok {
			drop = append(drop, "k:"+rest)
		}
	}
	dropFn := idPrefixDrop(drop...)
	return append(mergeDeletes(edits), b.remapLayout(func(id string) (string, bool) {
		nid, keep := dropFn(id)
		if !keep || len(goneComments) == 0 {
			return nid, keep
		}
		if n, ok := commentOrdinal(id); ok && strings.TrimPrefix(id, "cm:") == fmt.Sprint(n) {
			shift := 0
			for g := range goneComments {
				if g < n {
					shift++
				}
			}
			return fmt.Sprintf("cm:%d", n-shift), true
		}
		return nid, keep
	})...), nil
}

// rideAlongID reports ids that address no statement of their own: input
// chips (v:), constant chips (k:), and the inline blocks inside a coil's
// expression (b:c.*).
func rideAlongID(id string) bool {
	return strings.HasPrefix(id, "v:") || strings.HasPrefix(id, "k:") || strings.HasPrefix(id, "b:c.")
}

// mergeDeletes dedupes a batch's deletions and folds overlapping ones
// together — two selected nodes can share a statement (an instance and a
// wire it defines), and a WorkspaceEdit rejects overlapping ranges.
func mergeDeletes(edits []TextEdit) []TextEdit {
	sort.Slice(edits, func(i, j int) bool {
		if edits[i].Line != edits[j].Line {
			return edits[i].Line < edits[j].Line
		}
		return edits[i].Col < edits[j].Col
	})
	before := func(l1, c1, l2, c2 int) bool { return l1 < l2 || (l1 == l2 && c1 < c2) }
	var out []TextEdit
	for _, e := range edits {
		if n := len(out); n > 0 {
			last := &out[n-1]
			if before(e.Line, e.Col, last.EndLine, last.EndCol) && last.NewText == "" && e.NewText == "" {
				if before(last.EndLine, last.EndCol, e.EndLine, e.EndCol) {
					last.EndLine, last.EndCol = e.EndLine, e.EndCol
				}
				continue
			}
		}
		out = append(out, e)
	}
	return out
}

// deleteTargets resolves one deletable id to its statement deletions and
// the layout-id prefixes the deletion orphans.
func (b *modelBuilder) deleteTargets(id string) ([]TextEdit, []string, error) {
	switch {
	case strings.HasPrefix(id, "b:w."):
		name := strings.TrimPrefix(id, "b:w.")
		span, ok := b.nl.wireSpan[name]
		if !ok {
			return nil, nil, fmt.Errorf("fbd edit: no wire named %q", name)
		}
		// References the wire still feeds become undeclared identifiers —
		// allowed by design: the edit lands, diagnostics mark the holes.
		return []TextEdit{b.deleteSpan(span)}, []string{"b:w." + name}, nil

	case strings.HasPrefix(id, "c:"):
		target := strings.TrimPrefix(id, "c:")
		var edits []TextEdit
		for _, n := range b.nl.nodes {
			if !n.isCall && n.target == target {
				edits = append(edits, b.deleteSpan(n.span))
			}
		}
		if len(edits) == 0 {
			return nil, nil, fmt.Errorf("fbd edit: no coil writing %q", target)
		}
		return edits, []string{"c:" + target, "b:c." + target}, nil

	case strings.HasPrefix(id, "f:"):
		inst := strings.TrimPrefix(id, "f:")
		// Remaining inst.pin reads become diagnostics, not a blocked edit.
		var edits []TextEdit
		seen := map[exprPos]bool{}
		for _, d := range b.nl.fbDecls {
			if d.name == inst && !seen[d.span] {
				seen[d.span] = true
				edits = append(edits, b.deleteSpan(d.span))
			}
		}
		for _, n := range b.nl.nodes {
			if n.isCall && n.inst == inst && !seen[n.span] {
				seen[n.span] = true
				edits = append(edits, b.deleteSpan(n.span))
			}
		}
		if len(edits) == 0 {
			return nil, nil, fmt.Errorf("fbd edit: no instance named %q", inst)
		}
		return edits, []string{"f:" + inst, "b:f." + inst}, nil

	case strings.HasPrefix(id, "cm:"):
		n, ok := commentOrdinal(id)
		if !ok || n < 0 || n >= len(b.comments) {
			return nil, nil, fmt.Errorf("fbd edit: unknown comment %q", id)
		}
		return b.deleteComment(n), []string{id}, nil

	case strings.HasPrefix(id, "g:"):
		// A ghost lives only in the layout block — deleting is dropping it.
		if _, _, ok := ghostName(id); !ok {
			return nil, nil, fmt.Errorf("fbd edit: unknown ghost %q", id)
		}
		return nil, []string{id}, nil
	}
	return nil, nil, fmt.Errorf("fbd edit: %q is not deletable", id)
}

// deleteSpan removes a statement, taking its whole line(s) when nothing else
// shares them — so deletions don't leave blank husks — but preserving any
// trailing comment by shrinking to the exact span.
func (b *modelBuilder) deleteSpan(span exprPos) TextEdit {
	wholeLines := true
	if span.line-1 < len(b.src) {
		before := b.src[span.line-1][:span.col-1]
		if strings.TrimSpace(before) != "" {
			wholeLines = false
		}
	}
	if span.endLine-1 < len(b.src) {
		line := b.src[span.endLine-1]
		if span.endCol-1 <= len(line) && strings.TrimSpace(line[span.endCol-1:]) != "" {
			wholeLines = false
		}
	}
	if wholeLines {
		return TextEdit{Line: span.line, Col: 1, EndLine: span.endLine + 1, EndCol: 1}
	}
	return TextEdit{Line: span.line, Col: span.col, EndLine: span.endLine, EndCol: span.endCol}
}

// ── disconnect / addInput ──────────────────────────────────────────────────

// opArity is the pin-count contract of an operator/function block: min
// inputs and max (-1 = extensible). Unknown functions are unrestricted —
// compile diagnostics own their arity.
func opArity(fn string) (min, max int) {
	switch fn {
	case "AND", "OR", "XOR", "ADD", "MUL", "MIN", "MAX", "MUX", "CONCAT":
		return 2, -1
	case "SUB", "DIV", "MOD", "GT", "GE", "LT", "LE", "EQ", "NE",
		"SHL", "SHR", "ROL", "ROR", "EXPT", "ATAN2", "LEFT", "RIGHT", "FIND":
		return 2, 2
	case "NOT", "MOVE", "LEN", "TRUNC", "ASIN", "ACOS", "ATAN":
		return 1, 1
	case "LIMIT", "SEL", "MID", "INSERT", "DELETE":
		return 3, 3
	case "REPLACE":
		return 4, 4
	}
	// Any other fixed-arity standard function — the conversion matrix
	// (INT_TO_REAL, TO_DWORD, TRUNC_INT, …) — takes exactly its inputs.
	if sig, ok := ir.Builtins[strings.ToUpper(fn)]; ok && !sig.Variadic {
		return len(sig.Params), len(sig.Params)
	}
	return 1, -1
}

// arity is opArity, with a user FUNCTION in scope fixed at its inputs.
func (b *modelBuilder) arity(c callExpr) (min, max int) {
	if f, ok := b.scope.Function(c.fn); ok {
		return len(f.Inputs), len(f.Inputs)
	}
	return opArity(c.fn)
}

// opDisconnect removes the connection into an input pin. FB pins drop their
// named argument; extensible operator inputs drop the argument when the
// block keeps its minimum arity; fixed-arity inputs placehold with `_`; a
// coil reverts to a floating ghost output (its statement can't dangle in
// text form, and a placeholder felt like an error, not an unwiring).
func (b *modelBuilder) opDisconnect(op EditOp) ([]TextEdit, error) {
	edge, err := b.findEdge(op)
	if err != nil {
		return nil, err
	}
	switch {
	case strings.HasPrefix(op.To, "f:"):
		inst := strings.TrimPrefix(op.To, "f:")
		for _, n := range b.nl.nodes {
			if !n.isCall || n.inst != inst {
				continue
			}
			for i, a := range n.args {
				if a.pin != op.ToPin {
					continue
				}
				// The pin's literal (k:f.t1.PT) and inline blocks go with it,
				// or a literal put there later would inherit their place.
				lay := b.remapLayout(idPrefixDrop("k:f."+inst+"."+a.pin, "b:f."+inst+"."+a.pin))
				if len(n.args) == 1 {
					// The call needs an argument list to stay parseable — a
					// placeholder leaves the open pin as a diagnostic.
					l, c := n.args[i].val.pos()
					el, ec := n.args[i].val.end()
					return append([]TextEdit{posEdit(exprPos{l, c, el, ec}, "_")}, lay...), nil
				}
				return append([]TextEdit{argRemoval(i, len(n.args),
					func(j int) exprPos { return n.args[j].pinPos },
					func(j int) expr { return n.args[j].val })}, lay...), nil
			}
		}
		return nil, fmt.Errorf("fbd edit: %s has no argument for pin %q", inst, op.ToPin)

	case strings.HasPrefix(op.To, "c:"):
		// Unwiring a coil reverts BOTH endpoints to floating ghost
		// references — the inverse of wiring a ghost output. The statement
		// (with any inline expression) goes away; the coil keeps its canvas
		// spot as g:out.<target>, and a bare variable source keeps its spot
		// as g:in.<name>.
		target := strings.TrimPrefix(op.To, "c:")
		for _, n := range b.nl.nodes {
			if !n.isCall && n.target == target {
				return append([]TextEdit{b.deleteSpan(n.span)},
					b.ghostRevert(edge, target, op.Entries)...), nil
			}
		}
		return nil, fmt.Errorf("fbd edit: no coil writing %q", target)

	default: // operator/function block
		call, ok := b.exprOf[op.To]
		if !ok {
			return nil, fmt.Errorf("fbd edit: unknown block %q", op.To)
		}
		node := b.nodes[op.To]
		// Every argument as written (EN, ENO and formal names included):
		// a removal takes one with its separator.
		removeItem := func(match func(argItem) bool) ([]TextEdit, error) {
			for i, it := range call.items {
				if match(it) {
					if len(call.items) == 1 {
						el, ec := it.val.end()
						return []TextEdit{{Line: it.head.line, Col: it.head.col, EndLine: el, EndCol: ec}}, nil
					}
					return []TextEdit{argRemoval(i, len(call.items),
						func(j int) exprPos { return call.items[j].head },
						func(j int) expr { return call.items[j].val })}, nil
				}
			}
			return nil, fmt.Errorf("fbd edit: %s has no input %q", node.Label, op.ToPin)
		}
		if strings.EqualFold(op.ToPin, "EN") {
			// Unbinding EN: the block runs every scan again (EN = TRUE).
			edits, err := removeItem(func(it argItem) bool { return it.pin == "EN" })
			if err != nil {
				return nil, err
			}
			rest := strings.TrimPrefix(op.To, "b:")
			return append(edits, b.remapLayout(idPrefixDrop("k:"+rest+".en", "b:"+rest+".en"))...), nil
		}
		idx := -1
		for i, p := range b.pinsOf(call) {
			if p == op.ToPin {
				idx = i
			}
		}
		if idx < 0 || idx >= len(call.args) {
			return nil, fmt.Errorf("fbd edit: %s has no input %q", node.Label, op.ToPin)
		}
		minA, _ := b.arity(call)
		if len(call.args)-1 < minA {
			// Fixed-arity (and minimum-arity) pins keep their POSITION with a
			// placeholder — removing the arg would silently shift the others.
			l, c := call.args[idx].pos()
			el, ec := call.args[idx].end()
			return append([]TextEdit{posEdit(exprPos{l, c, el, ec}, "_")},
				b.remapLayout(argKeyRewrite(op.To, idx, false))...), nil
		}
		target := call.args[idx]
		edits, err := removeItem(func(it argItem) bool {
			l, c := it.val.pos()
			tl, tc := target.pos()
			return l == tl && c == tc && it.pin != "EN" && it.pin != "ENO"
		})
		if err != nil {
			return nil, err
		}
		// The later arguments move down one place in the text; their
		// literals' and inline blocks' ids (keyed by place) move with them.
		return append(edits, b.remapLayout(argKeyRewrite(op.To, idx, true))...), nil
	}
}

// argRemoval spans one argument plus its list separator: interior/trailing
// args take the comma before them, a leading arg takes the comma after.
func argRemoval(i, n int, headOf func(int) exprPos, valOf func(int) expr) TextEdit {
	endL, endC := valOf(i).end()
	if i > 0 {
		prevL, prevC := valOf(i - 1).end()
		return TextEdit{Line: prevL, Col: prevC, EndLine: endL, EndCol: endC}
	}
	start := headOf(i)
	next := headOf(i + 1)
	return TextEdit{Line: start.line, Col: start.col, EndLine: next.line, EndCol: next.col}
}

// opRetarget points a variable chip at a different tag: every argument this
// chip feeds is rewritten in place — negation bubbles stay (only Inner is
// swapped) — so `_` open pins and mis-wired reads change tags without
// redrawing wires. With Value set the new name is declared too (Value = its
// type, Text = the section): pick-or-create in one gesture. Only this
// chip's own references change; fan-out cone copies (v:Name#2) are separate
// chips by construction.
func (b *modelBuilder) opRetarget(op EditOp) ([]TextEdit, error) {
	if !strings.HasPrefix(op.Node, "v:") {
		return nil, fmt.Errorf("fbd edit: %q is not a variable chip", op.Node)
	}
	name := strings.TrimSpace(op.NewName)
	if !refTextValid(name) {
		return nil, fmt.Errorf("fbd edit: %q is not a valid tag reference (a name, an array element like Levels[2], or inst.pin)", name)
	}
	var edits []TextEdit
	for _, e := range b.m.Edges {
		if e.From != op.Node {
			continue
		}
		span := e.Arg
		if span == nil {
			continue
		}
		if e.Inner != nil {
			// Inner marks where the negated expression STARTS (a point, not
			// a span); it runs to the argument's end. Replacing just that
			// keeps the NOT bubble.
			span = &Span{Line: e.Inner.Line, Col: e.Inner.Col, EndLine: e.Arg.EndLine, EndCol: e.Arg.EndCol}
		}
		cur := span.Text
		if cur == "" {
			cur = b.slice(span.Line, span.Col, span.EndLine, span.EndCol)
		}
		if cur == "" || cur == name {
			continue
		}
		edits = append(edits, spanEdit(span, name))
	}
	if op.Value != "" {
		// Declare-and-wire: "Name : TYPE" in the chip editor.
		decl, err := b.opDeclareVar(EditOp{NewName: name, Value: op.Value, Text: op.Text})
		if err != nil {
			return nil, err
		}
		edits = append(edits, decl...)
	}
	if len(edits) == 0 {
		return nil, fmt.Errorf("fbd edit: %q already reads %s", op.Node, name)
	}
	return edits, nil
}

// opAddInput appends an argument to an extensible block — the "+" pin: the
// input EXISTS because it is wired, so no dangling placeholder state.
func (b *modelBuilder) opAddInput(op EditOp) ([]TextEdit, error) {
	call, ok := b.exprOf[op.Node]
	if !ok {
		return nil, fmt.Errorf("fbd edit: unknown block %q", op.Node)
	}
	_, maxA := b.arity(call)
	if maxA != -1 && len(call.args) >= maxA {
		return nil, fmt.Errorf("fbd edit: %s takes exactly %d inputs", call.fn, maxA)
	}
	if len(call.args) == 0 {
		return nil, fmt.Errorf("fbd edit: %s has no argument list to extend", call.fn)
	}
	ref, err := b.refText(op.Source, op.SourcePin)
	if err != nil {
		return nil, err
	}
	l, c := call.args[len(call.args)-1].end()
	text := ", " + ref
	if call.names != nil {
		// A formal call stays formal: the new input by its standard name.
		text = ", " + blockPins(call.fn, len(call.args)+1)[len(call.args)] + " := " + ref
	}
	return append([]TextEdit{{Line: l, Col: c, EndLine: l, EndCol: c, NewText: text}},
		b.ghostConsumed(op.Source)...), nil
}

// ── declareVar ─────────────────────────────────────────────────────────────

var varSectionRe = regexp.MustCompile(`(?i)^\s*(VAR_EXTERNAL|VAR)\s*$`)
var declNameRe = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_]*)\s*:`)

// opDeclareVar inserts "name : TYPE;" into a header section — the one edit
// the netlist can't express, so the diagram can introduce variables. NewName
// is the variable, Value the type, Text the section ("VAR_EXTERNAL" default,
// or "VAR" for retained locals). A missing section is created above FBD.
func (b *modelBuilder) opDeclareVar(op EditOp) ([]TextEdit, error) {
	name := strings.TrimSpace(op.NewName)
	typ := strings.TrimSpace(op.Value)
	section := strings.ToUpper(strings.TrimSpace(op.Text))
	if section == "" {
		section = "VAR_EXTERNAL"
	}
	if section != "VAR" && section != "VAR_EXTERNAL" {
		return nil, fmt.Errorf("fbd edit: unknown section %q", section)
	}
	if !identRe.MatchString(name) {
		return nil, fmt.Errorf("fbd edit: %q is not a valid identifier", name)
	}
	if !identRe.MatchString(typ) {
		return nil, fmt.Errorf("fbd edit: %q is not a valid type name", typ)
	}

	// The header ends where the FBD block begins. Scanned on comment-stripped
	// text (see stripComments) so a `(* ... *)` doc comment whose text
	// happens to read like real header structure can't be mistaken for it.
	fbdLine := -1
	for i, l := range b.srcStripped {
		if strings.EqualFold(strings.TrimSpace(l), "FBD") {
			fbdLine = i
			break
		}
	}
	if fbdLine == -1 {
		return nil, fmt.Errorf("fbd edit: no FBD block")
	}

	// Scan header sections: existing declarations (duplicate check across
	// ALL sections) and the insertion point for the requested one.
	insertAt := -1 // 0-based line index of the target section's END_VAR
	inSection := ""
	for i := 0; i < fbdLine; i++ {
		line := b.srcStripped[i]
		if m := varSectionRe.FindStringSubmatch(line); m != nil {
			inSection = strings.ToUpper(m[1])
			continue
		}
		trimmed := strings.ToUpper(strings.TrimSpace(line))
		if trimmed == "END_VAR" {
			if inSection == section {
				insertAt = i
			}
			inSection = ""
			continue
		}
		if inSection != "" {
			for _, m := range declNameRe.FindAllStringSubmatch(line, -1) {
				if strings.EqualFold(m[1], name) {
					return nil, fmt.Errorf("fbd edit: %q is already declared", name)
				}
			}
		}
	}
	for _, v := range b.m.Vars { // compact one-line sections the scan above skips
		if strings.EqualFold(v.Name, name) {
			return nil, fmt.Errorf("fbd edit: %q is already declared", name)
		}
	}
	if b.nameTaken(name) {
		return nil, fmt.Errorf("fbd edit: the name %q is already in use", name)
	}

	decl := "  " + name + " : " + typ + ";\n"
	if insertAt >= 0 {
		at := insertAt + 1 // 1-based line of END_VAR
		return []TextEdit{{Line: at, Col: 1, EndLine: at, EndCol: 1, NewText: decl}}, nil
	}
	// No such section yet: create it just above FBD.
	at := fbdLine + 1
	return []TextEdit{{Line: at, Col: 1, EndLine: at, EndCol: 1,
		NewText: section + "\n" + decl + "END_VAR\n"}}, nil
}
