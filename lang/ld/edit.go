package ld

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/lang/fbcatalog"
	"github.com/joyautomation/nautilus/lang/internal/hdrvars"
	"github.com/joyautomation/nautilus/lang/internal/seed"
)

// Structural edits for the ladder view, mirroring the FBD edit seam: the
// webview posts ops addressed at the render model, `naut ld edit`
// resolves them against a fresh parse, and the result comes back as text
// edits. The ladder twist: a rung is one line of text, so an op mutates
// the rung's MODEL and re-prints its body canonically — the rung-level
// rewrite IS the minimal edit, and formatting stays canonical for free.
//
// Element addressing: Path walks the rung's element tree — an index into
// the series, then for a branch [leg, index, leg, index …] as deep as
// needed. Coils are addressed with Coil (their index in the rung's coil
// zone). Inserts address the CONTAINING series with Path and a position
// with Index.

// EditOp is one structural edit.
type EditOp struct {
	Type string `json:"type"`
	Rung string `json:"rung,omitempty"` // rung name
	Path []int  `json:"path,omitempty"`
	// Paths is wrapOr's selection: two or more elements of ONE series.
	Paths [][]int `json:"paths,omitempty"`
	Coil  *int    `json:"coil,omitempty"`
	// setRef / insert payloads
	Ref    string `json:"ref,omitempty"`
	Neg    bool   `json:"neg,omitempty"`
	Mode   string `json:"mode,omitempty"` // coil "", "S", "R"
	Kind   string `json:"kind,omitempty"` // insert: contact | coil | edge | fn | fb | branch
	Fn     string `json:"fn,omitempty"`
	Inst   string `json:"inst,omitempty"`
	FbType string `json:"fbType,omitempty"`
	Args   string `json:"args,omitempty"`
	Index  int    `json:"index,omitempty"`
	// insert can carry a whole element (the webview's paste): branches keep
	// their legs, and fb instance names are uniquified against the program.
	Element *Element `json:"element,omitempty"`
	// rung ops
	Name  string `json:"name,omitempty"`
	After string `json:"after,omitempty"`
	// comment ops: setComment/addComment work on // runs (Comment indexes
	// Model.Comments); setRungComment rewrites the header's (* … *)
	Comment *int   `json:"comment,omitempty"`
	Text    string `json:"text,omitempty"`
	// declareVar payloads (Name is the variable): the header edits the
	// rung grammar can't express, so the diagram can introduce variables.
	VarType string `json:"varType,omitempty"`
	Section string `json:"section,omitempty"`
	// move targets (source is Rung + Path/Coil)
	ToRung  string `json:"toRung,omitempty"`
	ToPath  []int  `json:"toPath,omitempty"`
	ToIndex int    `json:"toIndex,omitempty"`
	ToCoil  bool   `json:"toCoil,omitempty"`
	// Pou names the PROGRAM a blank file is seeded with (see ApplyEdit).
	Pou string `json:"pou,omitempty"`
	// Block names the FUNCTION_BLOCK whose header declareVar / deleteVar /
	// renameVar edit (its pins and locals); "" is the file's PROGRAM.
	Block string `json:"block,omitempty"`
	// NewName is renameVar's new name (Name is the old one).
	NewName string `json:"newName,omitempty"`
	// Body is pasteRung's rung: its elements, coils and header comment, as
	// the render model carries them (a copied rung from the webview).
	Body *RungBody `json:"body,omitempty"`
}

// RungBody is a whole rung's content, for pasteRung.
type RungBody struct {
	Comment  string    `json:"comment,omitempty"`
	Elements []Element `json:"elements"`
	Coils    []Element `json:"coils"`
}

// TextEdit is a 1-based, end-exclusive replacement (mirrors lang/fbd).
type TextEdit struct {
	Line    int    `json:"line"`
	Col     int    `json:"col"`
	EndLine int    `json:"endLine"`
	EndCol  int    `json:"endCol"`
	NewText string `json:"newText"`
}

var identOnly = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// refValid accepts what contacts/coils accept: a name with an optional
// accessor chain — judged by the rung tokenizer itself, so an edit can
// never write text the next parse rejects.
func refValid(s string) bool {
	t := &rungTok{src: s, line: 1}
	got, err := t.ident()
	return err == nil && got == strings.TrimSpace(s) && t.peek() == ""
}

// splitRefForm splits a typed contact reference into the reference and
// its form prefix: "+" rising edge, "-" falling edge, "/" normally closed,
// "" none.
func splitRefForm(s string) (ref, form string) {
	t := strings.TrimSpace(s)
	if t != "" && strings.ContainsRune("+-/", rune(t[0])) {
		return strings.TrimSpace(t[1:]), t[:1]
	}
	return t, ""
}

// setContactForm turns a contact or edge element into the form a prefix
// names ("" NO, "/" NC, "+" P, "-" N), keeping its reference.
func setContactForm(el *Element, form string) {
	switch form {
	case "+", "-":
		el.Kind, el.Neg, el.Mode = "edge", false, map[string]string{"+": "P", "-": "N"}[form]
	case "/":
		el.Kind, el.Neg, el.Mode = "contact", true, ""
	default:
		el.Kind, el.Neg, el.Mode = "contact", false, ""
	}
}

// ApplyEdit resolves op against source and returns the text edits. libs
// are the project's library sources, so an inserted user block records the
// power pins it will really compile to.
//
// Blank source (a 0-byte new file) seeds: the op applies to a PROGRAM
// skeleton named op.Pou, and the result replaces the file in one edit.
func ApplyEdit(src string, op EditOp, libs ...string) ([]TextEdit, error) {
	if seed.Blank(src) {
		return seedEdit(src, op, libs)
	}
	m, err := Graph(src, libs...)
	if err != nil {
		return nil, err
	}
	switch op.Type {
	case "init":
		return nil, nil // already a POU — nothing to seed
	case "addRung":
		return opAddRung(src, m, op)
	case "deleteRung":
		r, err := findRung(m, op.Rung)
		if err != nil {
			return nil, err
		}
		return []TextEdit{{Line: r.Line, Col: 1, EndLine: r.EndLine + 1, EndCol: 1}}, nil
	case "renameRung":
		return opRenameRung(src, m, op)
	case "move":
		return opMove(src, m, op)
	case "setComment":
		return opSetComment(m, op)
	case "addComment":
		return opAddComment(src, m, op)
	case "setRungComment":
		if r, err := findRung(m, op.Rung); err == nil && r.Verbatim != nil {
			return nil, verbatimEditErr(r)
		}
		return opSetRungComment(src, m, op)
	case "declareVar":
		return opDeclareVar(src, m, op)
	case "renameInst":
		return opRenameInst(src, m, op)
	case "deleteVar":
		if err := verbatimNames(m, op.Name, "delete"); err != nil {
			return nil, err
		}
		return opDeleteVar(src, m, op)
	case "renameVar":
		if err := verbatimNames(m, op.Name, "rename"); err != nil {
			return nil, err
		}
		return opRenameVar(src, m, op)
	case "pasteRung":
		return opPasteRung(src, m, op)
	}

	r, err := findRung(m, op.Rung)
	if err != nil {
		return nil, err
	}
	if r.Verbatim != nil {
		return nil, verbatimEditErr(r)
	}
	switch op.Type {
	case "setRef":
		// A contact's retag may also say its form, as the rung grammar
		// writes it: `+Tag` a rising-edge contact, `-Tag` a falling one,
		// `/Tag` normally closed. A bare tag keeps the element's form.
		ref, form := splitRefForm(op.Ref)
		if !refValid(ref) {
			return nil, fmt.Errorf("ld edit: %q is not a valid reference", op.Ref)
		}
		el, err := locate(r, op)
		if err != nil {
			return nil, err
		}
		switch el.Kind {
		case "contact", "edge":
			if form != "" {
				setContactForm(el, form)
			}
		case "coil":
			if el.Mode == "RETURN" {
				return nil, fmt.Errorf("ld edit: ( RETURN ) names no tag to retag")
			}
			if form != "" {
				return nil, fmt.Errorf("ld edit: %q: a coil takes a plain reference (M sets its mode)", op.Ref)
			}
		default:
			return nil, fmt.Errorf("ld edit: only contacts, coils, and edges retag")
		}
		el.Ref = ref
	case "setContactForm":
		// One contact, four forms: NO, NC, P (rising edge), N (falling
		// edge) — the P key cycles them on a selected contact.
		el, err := locate(r, op)
		if err != nil {
			return nil, err
		}
		if el.Kind != "contact" && el.Kind != "edge" {
			return nil, fmt.Errorf("ld edit: only contacts change form")
		}
		form, ok := map[string]string{"NO": "", "NC": "/", "P": "+", "N": "-"}[strings.ToUpper(op.Mode)]
		if !ok {
			return nil, fmt.Errorf("ld edit: a contact's form is NO, NC, P or N, not %q", op.Mode)
		}
		setContactForm(el, form)
	case "toggleNeg":
		el, err := locate(r, op)
		if err != nil {
			return nil, err
		}
		if el.Kind != "contact" && el.Kind != "fn" {
			return nil, fmt.Errorf("ld edit: only contacts and function contacts toggle negation")
		}
		el.Neg = !el.Neg
	case "setCoilMode":
		el, err := locate(r, op)
		if err != nil {
			return nil, err
		}
		if el.Kind != "coil" {
			return nil, fmt.Errorf("ld edit: %s is not a coil", el.Kind)
		}
		if el.Mode == "RETURN" {
			return nil, fmt.Errorf("ld edit: ( RETURN ) has no coil mode")
		}
		if op.Mode != "" && op.Mode != "S" && op.Mode != "R" && op.Mode != "P" && op.Mode != "N" {
			return nil, fmt.Errorf("ld edit: coil mode must be \"\", S, R, P, or N")
		}
		el.Mode = op.Mode
	case "setArgs":
		el, err := locate(r, op)
		if err != nil {
			return nil, err
		}
		if el.Kind == "assign" {
			as, err := ParseAssignments(op.Args)
			if err != nil {
				return nil, fmt.Errorf("ld edit: %v", err)
			}
			el.Text = PrintAssignments(as)
			break
		}
		if el.Kind != "fn" && el.Kind != "fb" {
			return nil, fmt.Errorf("ld edit: only function contacts, blocks and assignments take arguments")
		}
		// A function contact can change its FUNCTION in the same gesture —
		// the diagram edits the whole call text (GT(...) → LE(...)).
		if op.Fn != "" && el.Kind == "fn" {
			if !identOnly.MatchString(op.Fn) {
				return nil, fmt.Errorf("ld edit: %q is not a valid function name", op.Fn)
			}
			el.Fn = fbcatalog.CallName(op.Fn)
		}
		el.Args = op.Args
	case "insert":
		if op.Element != nil {
			uniquifyInsts(m, op.Element)
		} else if op.Kind == "fb" {
			if err := insertInstConflict(m, r.POU, op.Inst, op.FbType); err != nil {
				return nil, err
			}
		}
		if err := opInsert(m, r, op); err != nil {
			return nil, err
		}
	case "delete":
		if err := opDelete(r, op); err != nil {
			return nil, err
		}
	case "addLeg":
		el, err := locate(r, op)
		if err != nil {
			return nil, err
		}
		if el.Kind != "branch" {
			return nil, fmt.Errorf("ld edit: %s is not a branch", el.Kind)
		}
		el.Legs = append(el.Legs, []Element{{Kind: "contact", Ref: "_"}})
	case "deleteLeg":
		if err := opDeleteLeg(r, op); err != nil {
			return nil, err
		}
	case "wrapBranch":
		// Wrap the selected series element in a parallel branch: the element
		// becomes leg one, a `_` placeholder opens leg two (the classic
		// "add an OR path around this contact" gesture).
		if op.Coil != nil {
			return nil, fmt.Errorf("ld edit: coils don't branch — power always reaches the coil zone")
		}
		el, err := locate(r, op)
		if err != nil {
			return nil, err
		}
		wrapped := *el
		*el = Element{Kind: "branch", Legs: [][]Element{
			{wrapped},
			{{Kind: "contact", Ref: "_"}},
		}}
	case "wrapOr":
		if err := opWrapOr(r, op); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("ld edit: unknown op %q", op.Type)
	}

	// The mutated rung re-prints canonically; the parse gate below keeps
	// the never-break-the-text guarantee.
	return rungEdit(src, r)
}

// rungEdit replaces a rung's element text with the canonical print of its
// (mutated) model, keeping the rung's own layout: a one-line rung stays on
// its RUNG header, a two-line rung keeps its indented body line.
func rungEdit(src string, r *Rung) ([]TextEdit, error) {
	if r.Inline {
		body := printRung(r)
		if _, err := parseRungText(body, r.Line); err != nil {
			return nil, fmt.Errorf("ld edit: refused — the result would not parse: %w", err)
		}
		line := strings.Split(src, "\n")[r.Line-1]
		endCol := len(line) + 1
		endLine := r.Line
		if r.EndLine > r.Line {
			// Elements ran over onto following lines — they fold back onto
			// the header, which is where this rung keeps them.
			endLine, endCol = r.EndLine+1, 1
			body += "\n"
		}
		return []TextEdit{{Line: r.Line, Col: r.bodyCol, EndLine: endLine, EndCol: endCol, NewText: body}}, nil
	}
	body := "    " + printRung(r)
	if _, err := parseRungText(body, r.Line); err != nil {
		return nil, fmt.Errorf("ld edit: refused — the result would not parse: %w", err)
	}
	return []TextEdit{{Line: r.Line + 1, Col: 1, EndLine: r.EndLine + 1, EndCol: 1, NewText: body + "\n"}}, nil
}

// opMove relocates an element: take it out of its source position, insert
// it at the target (another spot in the same rung, or a different rung).
// Index adjustment for same-series moves, and the re-parse gate on every
// touched rung, keep the drag gesture unable to corrupt the text.
func opMove(src string, m *Model, op EditOp) ([]TextEdit, error) {
	from, err := findRung(m, op.Rung)
	if err != nil {
		return nil, err
	}
	toName := op.ToRung
	if toName == "" {
		toName = op.Rung
	}
	to, err := findRung(m, toName)
	if err != nil {
		return nil, err
	}
	for _, r := range []*Rung{from, to} {
		if r.Verbatim != nil {
			return nil, verbatimEditErr(r)
		}
	}

	// Extract the element from its source.
	var el Element
	if op.Coil != nil {
		if *op.Coil < 0 || *op.Coil >= len(from.Coils) {
			return nil, fmt.Errorf("ld edit: coil %d out of range", *op.Coil)
		}
		if len(from.Coils) == 1 && op.ToCoil && to == from {
			// Reordering a single coil is a no-op, not an orphaned rung.
			return nil, nil
		}
		if len(from.Coils) == 1 && (!op.ToCoil || to != from) {
			return nil, fmt.Errorf("ld edit: a rung needs at least one coil — move something in first")
		}
		el = from.Coils[*op.Coil]
		from.Coils = append(from.Coils[:*op.Coil], from.Coils[*op.Coil+1:]...)
	} else {
		if len(op.Path) == 0 {
			return nil, fmt.Errorf("ld edit: move needs a source path or coil")
		}
		series, err := locateSeries(from, op.Path[:len(op.Path)-1])
		if err != nil {
			return nil, err
		}
		i := op.Path[len(op.Path)-1]
		if i < 0 || i >= len(*series) {
			return nil, fmt.Errorf("ld edit: path %v out of range", op.Path)
		}
		el = (*series)[i]
		*series = append((*series)[:i], (*series)[i+1:]...)
	}

	// Same-rung fixups: the target was addressed against the pre-removal
	// tree, and removing the source shifts its later siblings down by one
	// — both inside the target path (when it walks past the removed
	// element) and in ToIndex (when the target IS the source's series).
	// A drop in the coil zone has no series target (ToIndex counts coil
	// slots), so a coil leaving the series shifts nothing there.
	if to == from && op.Coil == nil && !op.ToCoil {
		parent := op.Path[:len(op.Path)-1]
		srcIdx := op.Path[len(op.Path)-1]
		if len(op.ToPath) > len(parent) && eqInts(op.ToPath[:len(parent)], parent) {
			switch {
			case op.ToPath[len(parent)] == srcIdx:
				return nil, fmt.Errorf("ld edit: can't move an element into itself")
			case op.ToPath[len(parent)] > srcIdx:
				op.ToPath[len(parent)]--
			}
		}
		if eqInts(op.ToPath, parent) && op.ToIndex > srcIdx {
			op.ToIndex--
		}
	}

	// Insert at the target.
	if op.ToCoil {
		if el.Kind != "coil" {
			return nil, fmt.Errorf("ld edit: only coils live in the coil zone")
		}
		i := op.ToIndex
		if i < 0 || i > len(to.Coils) {
			i = len(to.Coils)
		}
		to.Coils = append(to.Coils[:i], append([]Element{el}, to.Coils[i:]...)...)
	} else {
		if el.Kind == "coil" {
			return nil, fmt.Errorf("ld edit: moving a coil into a series is not an editor gesture yet: drop it in the coil zone, or type it in the text")
		}
		series, err := locateSeries(to, op.ToPath)
		if err != nil {
			return nil, err
		}
		i := op.ToIndex
		if i < 0 || i > len(*series) {
			i = len(*series)
		}
		*series = append((*series)[:i], append([]Element{el}, (*series)[i:]...)...)
	}

	// Re-print every touched rung, each behind the parse gate.
	rungs := []*Rung{from}
	if to != from {
		rungs = append(rungs, to)
	}
	var edits []TextEdit
	for _, r := range rungs {
		e, err := rungEdit(src, r)
		if err != nil {
			return nil, err
		}
		edits = append(edits, e...)
	}
	return edits, nil
}

func eqInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func findRung(m *Model, name string) (*Rung, error) {
	for i := range m.Rungs {
		if strings.EqualFold(m.Rungs[i].Name, name) {
			return &m.Rungs[i], nil
		}
	}
	return nil, fmt.Errorf("ld edit: no rung named %q", name)
}

// locate resolves Path/Coil to an element pointer inside the rung.
func locate(r *Rung, op EditOp) (*Element, error) {
	if op.Coil != nil {
		if *op.Coil < 0 || *op.Coil >= len(r.Coils) {
			return nil, fmt.Errorf("ld edit: coil %d out of range", *op.Coil)
		}
		return &r.Coils[*op.Coil], nil
	}
	series := &r.Elements
	var el *Element
	path := op.Path
	for len(path) > 0 {
		i := path[0]
		if i < 0 || i >= len(*series) {
			return nil, fmt.Errorf("ld edit: path %v out of range", op.Path)
		}
		el = &(*series)[i]
		path = path[1:]
		if len(path) > 0 {
			if el.Kind != "branch" || path[0] < 0 || path[0] >= len(el.Legs) {
				return nil, fmt.Errorf("ld edit: path %v does not walk a branch leg", op.Path)
			}
			series = &el.Legs[path[0]]
			path = path[1:]
			el = nil
		}
	}
	if el == nil {
		return nil, fmt.Errorf("ld edit: path %v addresses a series, not an element", op.Path)
	}
	return el, nil
}

// opWrapOr ORs a selection in one step: two or more elements of the same
// series become the legs of ONE new branch, one element per leg, in
// series order, and the branch takes the place of the first of them
// (`A B C` with all three selected → `[ A | B | C ]`; a gap between the
// selected elements closes up, since the elements it held stay in series
// after the branch). wrapBranch is the one-element form (its leg two is a
// `_` placeholder); addLeg grows an existing branch.
func opWrapOr(r *Rung, op EditOp) error {
	if len(op.Paths) < 2 {
		return fmt.Errorf("ld edit: wrapOr needs two or more elements (one is wrapBranch)")
	}
	if op.Coil != nil {
		return fmt.Errorf("ld edit: coils don't branch — power always reaches the coil zone")
	}
	parent := op.Paths[0]
	if len(parent) == 0 {
		return fmt.Errorf("ld edit: wrapOr: an empty path addresses no element")
	}
	parent = parent[:len(parent)-1]
	idx := make([]int, 0, len(op.Paths))
	seen := map[int]bool{}
	for _, p := range op.Paths {
		if len(p) != len(parent)+1 || !eqInts(p[:len(parent)], parent) {
			return fmt.Errorf("ld edit: wrapOr: %v and %v are not in the same series", op.Paths[0], p)
		}
		i := p[len(p)-1]
		if seen[i] {
			continue
		}
		seen[i] = true
		idx = append(idx, i)
	}
	if len(idx) < 2 {
		return fmt.Errorf("ld edit: wrapOr needs two or more distinct elements")
	}
	series, err := locateSeries(r, parent)
	if err != nil {
		return err
	}
	sort.Ints(idx)
	for _, i := range idx {
		if i < 0 || i >= len(*series) {
			return fmt.Errorf("ld edit: path %v out of range", append(append([]int{}, parent...), i))
		}
	}
	legs := make([][]Element, 0, len(idx))
	for _, i := range idx {
		legs = append(legs, []Element{(*series)[i]})
	}
	out := make([]Element, 0, len(*series)-len(idx)+1)
	for i, el := range *series {
		switch {
		case i == idx[0]:
			out = append(out, Element{Kind: "branch", Legs: legs})
		case seen[i]:
			// pulled into the branch
		default:
			out = append(out, el)
		}
	}
	*series = out
	return nil
}

// locateSeries resolves Path to the series it names ([] = the rung root;
// [i, leg] = that branch leg, recursively).
func locateSeries(r *Rung, path []int) (*[]Element, error) {
	series := &r.Elements
	for len(path) > 0 {
		if len(path) < 2 {
			return nil, fmt.Errorf("ld edit: series path must pair element and leg indexes")
		}
		i, leg := path[0], path[1]
		if i < 0 || i >= len(*series) || (*series)[i].Kind != "branch" {
			return nil, fmt.Errorf("ld edit: series path does not walk a branch")
		}
		if leg < 0 || leg >= len((*series)[i].Legs) {
			return nil, fmt.Errorf("ld edit: leg %d out of range", leg)
		}
		series = &(*series)[i].Legs[leg]
		path = path[2:]
	}
	return series, nil
}

func newElement(op EditOp, res *resolver) (Element, error) {
	switch op.Kind {
	case "contact":
		ref := op.Ref
		if ref == "" {
			ref = "_" // an open contact: retag it next, the diagnostic guides
		}
		if !refValid(ref) {
			return Element{}, fmt.Errorf("ld edit: %q is not a valid reference", ref)
		}
		return Element{Kind: "contact", Ref: ref, Neg: op.Neg}, nil
	case "coil":
		if strings.EqualFold(op.Mode, "RETURN") {
			return Element{Kind: "coil", Mode: "RETURN"}, nil // ends the scan; names nothing
		}
		ref := op.Ref
		if ref == "" {
			ref = "_"
		}
		if !refValid(ref) {
			return Element{}, fmt.Errorf("ld edit: %q is not a valid reference", ref)
		}
		return Element{Kind: "coil", Ref: ref, Mode: op.Mode}, nil
	case "edge":
		ref := op.Ref
		if ref == "" {
			ref = "_"
		}
		if !refValid(ref) {
			return Element{}, fmt.Errorf("ld edit: %q is not a valid reference", ref)
		}
		if op.Mode != "P" && op.Mode != "N" {
			return Element{}, fmt.Errorf("ld edit: an edge contact needs mode P or N")
		}
		return Element{Kind: "edge", Ref: ref, Mode: op.Mode}, nil
	case "branch":
		// A fresh branch: the new parallel path plus a placeholder leg.
		return Element{Kind: "branch", Legs: [][]Element{
			{{Kind: "contact", Ref: "_"}},
			{{Kind: "contact", Ref: "_"}},
		}}, nil
	case "fn":
		if op.Fn == "" {
			return Element{}, fmt.Errorf("ld edit: a function contact needs its function name")
		}
		return Element{Kind: "fn", Fn: fbcatalog.CallName(op.Fn), Args: op.Args}, nil
	case "fb":
		if !identOnly.MatchString(op.Inst) || !identOnly.MatchString(op.FbType) {
			return Element{}, fmt.Errorf("ld edit: a block needs an instance name and a type")
		}
		in, out := res.powerPins(op.FbType, op.Args)
		return Element{Kind: "fb", Inst: op.Inst, Type: op.FbType, Args: op.Args, PowerIn: in, PowerOut: out}, nil
	case "assign":
		text := op.Args
		if text == "" {
			text = op.Text
		}
		if text == "" {
			text = "_ := 0"
		}
		as, err := ParseAssignments(text)
		if err != nil {
			return Element{}, fmt.Errorf("ld edit: %v", err)
		}
		return Element{Kind: "assign", Text: PrintAssignments(as)}, nil
	}
	return Element{}, fmt.Errorf("ld edit: unknown element kind %q", op.Kind)
}

// sanitizeElement validates a pasted element tree; the parse gate is the
// final word, but these errors read better than a printer/parser mismatch.
func sanitizeElement(e *Element) error {
	switch e.Kind {
	case "contact", "coil":
		if e.Ref == "" {
			e.Ref = "_"
		}
		if !refValid(e.Ref) {
			return fmt.Errorf("ld edit: %q is not a valid reference", e.Ref)
		}
	case "edge":
		if e.Ref == "" {
			e.Ref = "_"
		}
		if !refValid(e.Ref) {
			return fmt.Errorf("ld edit: %q is not a valid reference", e.Ref)
		}
		if e.Mode != "P" && e.Mode != "N" {
			return fmt.Errorf("ld edit: an edge contact needs mode P or N")
		}
	case "fn":
		if e.Fn == "" {
			return fmt.Errorf("ld edit: a function contact needs its function name")
		}
	case "fb":
		if !identOnly.MatchString(e.Inst) || !identOnly.MatchString(e.Type) {
			return fmt.Errorf("ld edit: a block needs an instance name and a type")
		}
	case "assign":
		as, err := ParseAssignments(e.Text)
		if err != nil {
			return fmt.Errorf("ld edit: %v", err)
		}
		e.Text = PrintAssignments(as)
	case "branch":
		if len(e.Legs) < 2 {
			return fmt.Errorf("ld edit: a branch needs at least two legs")
		}
		for li := range e.Legs {
			for i := range e.Legs[li] {
				if err := sanitizeElement(&e.Legs[li][i]); err != nil {
					return err
				}
			}
		}
	default:
		return fmt.Errorf("ld edit: unknown element kind %q", e.Kind)
	}
	return nil
}

func collectInsts(els []Element, taken map[string]bool) {
	for _, e := range els {
		if e.Kind == "fb" && e.Inst != "" {
			taken[strings.ToLower(e.Inst)] = true
		}
		for _, leg := range e.Legs {
			collectInsts(leg, taken)
		}
	}
}

// instTaken reports whether name is already declared in the POU a rung
// belongs to: another rung's block instance or a header variable.
func instTaken(m *Model, pou, name string) bool {
	taken := map[string]bool{}
	for i := range m.Rungs {
		if m.Rungs[i].POU == pou {
			collectInsts(m.Rungs[i].Elements, taken)
			collectInsts(m.Rungs[i].Coils, taken)
		}
	}
	for _, v := range m.Vars {
		if v.POU == pou {
			taken[strings.ToLower(v.Name)] = true
		}
	}
	return taken[strings.ToLower(name)]
}

// insertInstConflict decides whether a palette insert may use inst. Another
// rung's `t1:TON` is a second declaration — a compile error, not two rungs
// sharing a timer — so it is refused. A header declaration (`m101 :
// MotorStarter;` in VAR) is different: the in-rung call reuses it (the
// transpiler skips redeclaring a declared instance; permissives.ld does
// exactly this), so the insert goes ahead when the types agree and is
// refused, naming both, when they don't.
func insertInstConflict(m *Model, pou, inst, typ string) error {
	taken := map[string]bool{}
	for i := range m.Rungs {
		if m.Rungs[i].POU == pou {
			collectInsts(m.Rungs[i].Elements, taken)
			collectInsts(m.Rungs[i].Coils, taken)
		}
	}
	if taken[strings.ToLower(inst)] {
		return fmt.Errorf("ld edit: %q is already declared — pick another instance name", inst)
	}
	for _, v := range m.Vars {
		if v.POU == pou && strings.EqualFold(v.Name, inst) {
			if strings.EqualFold(strings.TrimSpace(v.Type), typ) {
				return nil
			}
			return fmt.Errorf("ld edit: %q is declared as %s, not %s — pick another instance name", inst, v.Type, typ)
		}
	}
	return nil
}

// uniquifyInsts renames pasted fb instances that already exist anywhere in
// the program — a paste duplicates state, it never aliases the original.
func uniquifyInsts(m *Model, el *Element) {
	uniquifyInstsAgainst(m, el, map[string]bool{})
}

// uniquifyInstsAgainst is uniquifyInsts with more names already taken
// (header declarations, for a whole-rung paste); a rename keeps the name's
// own number running on — m1 → m2, t1 → t2.
func uniquifyInstsAgainst(m *Model, el *Element, taken map[string]bool) {
	for i := range m.Rungs {
		collectInsts(m.Rungs[i].Elements, taken)
		collectInsts(m.Rungs[i].Coils, taken)
	}
	var walk func(e *Element)
	walk = func(e *Element) {
		if e.Kind == "fb" && taken[strings.ToLower(e.Inst)] {
			base := strings.TrimRight(e.Inst, "0123456789")
			n := 2
			for taken[strings.ToLower(fmt.Sprintf("%s%d", base, n))] {
				n++
			}
			e.Inst = fmt.Sprintf("%s%d", base, n)
		}
		if e.Kind == "fb" {
			taken[strings.ToLower(e.Inst)] = true
		}
		for li := range e.Legs {
			for i := range e.Legs[li] {
				walk(&e.Legs[li][i])
			}
		}
	}
	walk(el)
}

func opInsert(m *Model, r *Rung, op EditOp) error {
	var el Element
	if op.Element != nil {
		el = *op.Element
		if err := sanitizeElement(&el); err != nil {
			return err
		}
	} else {
		var err error
		el, err = newElement(op, m.res)
		if err != nil {
			return err
		}
	}
	if el.Kind == "coil" {
		i := op.Index
		if i < 0 || i > len(r.Coils) {
			i = len(r.Coils)
		}
		r.Coils = append(r.Coils[:i], append([]Element{el}, r.Coils[i:]...)...)
		return nil
	}
	series, err := locateSeries(r, op.Path)
	if err != nil {
		return err
	}
	i := op.Index
	if i < 0 || i > len(*series) {
		i = len(*series)
	}
	*series = append((*series)[:i], append([]Element{el}, (*series)[i:]...)...)
	return nil
}

func opDelete(r *Rung, op EditOp) error {
	if op.Coil != nil {
		if *op.Coil < 0 || *op.Coil >= len(r.Coils) {
			return fmt.Errorf("ld edit: coil %d out of range", *op.Coil)
		}
		if len(r.Coils) == 1 && !elementsHaveFB(r.Elements) {
			// A rung of bare contacts needs a coil to drive, but a delete
			// gesture must never dead-end (the never-block philosophy): the
			// last coil becomes the `_` placeholder, and the diagnostic on
			// `_` guides. A rung with a function block anywhere skips this —
			// the block is what the rung drives (docs/functions.md), so the
			// coil simply goes.
			c := &r.Coils[0]
			if c.Ref == "_" && c.Mode == "" {
				return fmt.Errorf("ld edit: a rung of contacts needs a coil or a function block to drive — add one, or delete the rung itself")
			}
			c.Ref, c.Mode = "_", ""
			return nil
		}
		r.Coils = append(r.Coils[:*op.Coil], r.Coils[*op.Coil+1:]...)
		return nil
	}
	if len(op.Path) == 0 {
		return fmt.Errorf("ld edit: delete needs a path or a coil")
	}
	series, err := locateSeries(r, op.Path[:len(op.Path)-1])
	if err != nil {
		return err
	}
	i := op.Path[len(op.Path)-1]
	if i < 0 || i >= len(*series) {
		return fmt.Errorf("ld edit: path %v out of range", op.Path)
	}
	*series = append((*series)[:i], (*series)[i+1:]...)
	return nil
}

// opDeleteLeg removes leg op.Index of the branch at op.Path. A branch
// left with one leg is no longer an OR: it collapses, and that leg's
// elements take the branch's place in the parent series (`A [ B | C ] D`,
// deleting leg 1 → `A B D`).
func opDeleteLeg(r *Rung, op EditOp) error {
	if op.Coil != nil || len(op.Path) == 0 {
		return fmt.Errorf("ld edit: deleteLeg needs a branch path")
	}
	el, err := locate(r, op)
	if err != nil {
		return err
	}
	if el.Kind != "branch" {
		return fmt.Errorf("ld edit: %s is not a branch", el.Kind)
	}
	if op.Index < 0 || op.Index >= len(el.Legs) {
		return fmt.Errorf("ld edit: leg %d out of range", op.Index)
	}
	el.Legs = append(el.Legs[:op.Index], el.Legs[op.Index+1:]...)
	if len(el.Legs) > 1 {
		return nil
	}
	series, err := locateSeries(r, op.Path[:len(op.Path)-1])
	if err != nil {
		return err
	}
	i := op.Path[len(op.Path)-1]
	var rest []Element
	if len(el.Legs) == 1 {
		rest = el.Legs[0]
	}
	out := make([]Element, 0, len(*series)-1+len(rest))
	out = append(out, (*series)[:i]...)
	out = append(out, rest...)
	out = append(out, (*series)[i+1:]...)
	*series = out
	return nil
}

// elementsHaveFB reports whether a rung's condition holds a function block
// call anywhere, branch legs included — the parser's rule for a rung that
// may end without a coil (hasFB in ld.go, on the edit model).
func elementsHaveFB(es []Element) bool {
	for i := range es {
		if es[i].Kind == "fb" {
			return true
		}
		for _, leg := range es[i].Legs {
			if elementsHaveFB(leg) {
				return true
			}
		}
	}
	return false
}

func opAddRung(src string, m *Model, op EditOp) ([]TextEdit, error) {
	name := op.Name
	if name == "" || !identOnly.MatchString(name) {
		return nil, fmt.Errorf("ld edit: a rung needs a valid name")
	}
	if _, err := findRung(m, name); err == nil {
		return nil, fmt.Errorf("ld edit: a rung named %q already exists", name)
	}
	// Insert after the named rung, or before END_LD.
	at := 0
	if op.After != "" {
		r, err := findRung(m, op.After)
		if err != nil {
			return nil, err
		}
		at = r.EndLine + 1
	} else {
		at = findEndLD(src)
		if at == 0 {
			return nil, fmt.Errorf("ld edit: no END_LD to insert before")
		}
	}
	text := fmt.Sprintf("\n  RUNG %s\n    ( _ )\n", name)
	return []TextEdit{{Line: at, Col: 1, EndLine: at, EndCol: 1, NewText: text}}, nil
}

func opRenameRung(src string, m *Model, op EditOp) ([]TextEdit, error) {
	if !identOnly.MatchString(op.Name) {
		return nil, fmt.Errorf("ld edit: %q is not a valid rung name", op.Name)
	}
	if _, err := findRung(m, op.Name); err == nil {
		return nil, fmt.Errorf("ld edit: a rung named %q already exists", op.Name)
	}
	r, err := findRung(m, op.Rung)
	if err != nil {
		return nil, err
	}
	line := strings.Split(src, "\n")[r.Line-1]
	re := regexp.MustCompile(`(?i)(RUNG\s+)` + regexp.QuoteMeta(r.Name))
	if !re.MatchString(line) {
		return nil, fmt.Errorf("ld edit: rung header for %q not found on line %d", r.Name, r.Line)
	}
	newLine := re.ReplaceAllString(line, "${1}"+op.Name)
	return []TextEdit{{Line: r.Line, Col: 1, EndLine: r.Line, EndCol: len(line) + 1, NewText: newLine}}, nil
}

// ── comments ────────────────────────────────────────────────────────────────

// printComment renders note text back as a run of // lines.
func printComment(text string) string {
	var b strings.Builder
	for _, ln := range strings.Split(text, "\n") {
		b.WriteString("  // " + strings.TrimSpace(ln) + "\n")
	}
	return b.String()
}

func opSetComment(m *Model, op EditOp) ([]TextEdit, error) {
	if op.Comment == nil || *op.Comment < 0 || *op.Comment >= len(m.Comments) {
		return nil, fmt.Errorf("ld edit: no such comment")
	}
	c := m.Comments[*op.Comment]
	text := strings.TrimSpace(op.Text)
	if text == "" { // empty text deletes the run, matching the FBD editor
		return []TextEdit{{Line: c.Line, Col: 1, EndLine: c.EndLine + 1, EndCol: 1}}, nil
	}
	return []TextEdit{{Line: c.Line, Col: 1, EndLine: c.EndLine + 1, EndCol: 1, NewText: printComment(text)}}, nil
}

func opAddComment(src string, m *Model, op EditOp) ([]TextEdit, error) {
	text := strings.TrimSpace(op.Text)
	if text == "" {
		return nil, fmt.Errorf("ld edit: a comment needs text")
	}
	// Insert after the named rung, or before END_LD — same placement as addRung.
	at := 0
	if op.After != "" {
		r, err := findRung(m, op.After)
		if err != nil {
			return nil, err
		}
		at = r.EndLine + 1
	} else {
		at = findEndLD(src)
		if at == 0 {
			return nil, fmt.Errorf("ld edit: no END_LD to insert before")
		}
	}
	return []TextEdit{{Line: at, Col: 1, EndLine: at, EndCol: 1, NewText: "\n" + printComment(text)}}, nil
}

// findEndLD returns the 1-based line of the file's first END_LD, or 0 if
// none. Scanned on comment-stripped text so a `(* ... *)` doc comment whose
// text happens to contain a line that reads "END_LD" isn't mistaken for
// the real closer.
func findEndLD(src string) int {
	for i, line := range strings.Split(stripComments(src), "\n") {
		if ldEndRe.MatchString(line) {
			return i + 1
		}
	}
	return 0
}

var headerCommentRe = regexp.MustCompile(`\s*\(\*.*?\*\)\s*$`)

func opSetRungComment(src string, m *Model, op EditOp) ([]TextEdit, error) {
	r, err := findRung(m, op.Rung)
	if err != nil {
		return nil, err
	}
	text := strings.Join(strings.Fields(strings.ReplaceAll(op.Text, "\n", " ")), " ")
	if strings.Contains(text, "*)") {
		return nil, fmt.Errorf("ld edit: a rung comment can't contain *)")
	}
	line := strings.Split(src, "\n")[r.Line-1]
	// A one-line rung carries its elements on this same line: rewrite only
	// the header part, or the new comment would land after the elements
	// (where the next parse would read it as one).
	head, rest := line, ""
	if r.Inline && r.bodyCol >= 1 && r.bodyCol <= len(line)+1 {
		head, rest = line[:r.bodyCol-1], line[r.bodyCol-1:]
	}
	newLine := strings.TrimRight(headerCommentRe.ReplaceAllString(head, ""), " \t")
	if text != "" {
		newLine += "  (* " + text + " *)"
	}
	if rest != "" {
		newLine += "  " + rest
	}
	return []TextEdit{{Line: r.Line, Col: 1, EndLine: r.Line, EndCol: len(line) + 1, NewText: newLine}}, nil
}

// ── header variables ────────────────────────────────────────────────────────
// The same seam as the FBD editor's vars panel: declarations live in the ST
// header (before the LD block), so the diagram edits them textually.

var (
	ldVarSectionRe = regexp.MustCompile(`(?i)^\s*(VAR_EXTERNAL|VAR_INPUT|VAR_OUTPUT|VAR_IN_OUT|VAR)\s*$`)
	programLineRe  = regexp.MustCompile(`(?i)^\s*PROGRAM\s+[A-Za-z_]`)
)

// The sections the diagram declares into: a PROGRAM's tags and locals; a
// FUNCTION_BLOCK's pins (the AOI's parameters) and locals.
var (
	programSections = map[string]bool{"VAR_EXTERNAL": true, "VAR": true}
	blockSections   = map[string]bool{"VAR_INPUT": true, "VAR_OUTPUT": true, "VAR_IN_OUT": true, "VAR": true, "VAR_EXTERNAL": true}
)

// findBlock returns the FUNCTION_BLOCK the file defines by that name.
func findBlock(m *Model, name string) (*Block, error) {
	for i := range m.Blocks {
		if strings.EqualFold(m.Blocks[i].Name, name) {
			return &m.Blocks[i], nil
		}
	}
	return nil, fmt.Errorf("ld edit: no FUNCTION_BLOCK named %q in this file", name)
}

// opDeclareVar inserts "name : TYPE;" into a header section, creating the
// section above LD if needed. The header is the PROGRAM's (VAR_EXTERNAL by
// default, VAR for retained locals) or, with Block, that FUNCTION_BLOCK's:
// its pins (VAR_INPUT / VAR_OUTPUT / VAR_IN_OUT) and locals.
func opDeclareVar(src string, m *Model, op EditOp) ([]TextEdit, error) {
	name := strings.TrimSpace(op.Name)
	typ := strings.TrimSpace(op.VarType)
	section := strings.ToUpper(strings.TrimSpace(op.Section))
	if section == "" {
		section = "VAR_EXTERNAL"
		if op.Block != "" {
			section = "VAR_INPUT"
		}
	}
	allowed := programSections
	if op.Block != "" {
		allowed = blockSections
	}
	if !allowed[section] {
		if op.Block == "" && blockSections[section] {
			return nil, fmt.Errorf("ld edit: %s declares a FUNCTION_BLOCK's pins — a PROGRAM takes VAR_EXTERNAL or VAR", section)
		}
		return nil, fmt.Errorf("ld edit: unknown section %q", section)
	}
	if !identOnly.MatchString(name) {
		return nil, fmt.Errorf("ld edit: %q is not a valid identifier", name)
	}
	if !identOnly.MatchString(typ) {
		return nil, fmt.Errorf("ld edit: %q is not a valid type name", typ)
	}

	// Scanned on comment-stripped text so a `(* ... *)` doc comment whose
	// text happens to start a line with "LD" or "VAR" isn't mistaken for
	// real header structure. The header is the named block's, else the
	// PROGRAM's when the file has one (FUNCTION_BLOCKs may precede it),
	// else the first POU's.
	lines := strings.Split(stripComments(src), "\n")
	start, stop := 0, len(lines)
	if op.Block != "" {
		b, err := findBlock(m, op.Block)
		if err != nil {
			return nil, err
		}
		start, stop = b.Line-1, b.EndLine
		for _, v := range m.Vars {
			if strings.EqualFold(v.POU, b.Name) && strings.EqualFold(v.Name, name) {
				return nil, fmt.Errorf("ld edit: %q is already declared in %s", name, b.Name)
			}
		}
	} else {
		hasProgram := m.Name != ""
		for _, v := range m.Vars {
			// The PROGRAM's header is the one this op writes; a FUNCTION_BLOCK
			// defined in the same file has its own scope.
			if (v.POU == "" || !hasProgram) && strings.EqualFold(v.Name, name) {
				return nil, fmt.Errorf("ld edit: %q is already declared", name)
			}
		}
		for i, l := range lines {
			if programLineRe.MatchString(l) {
				start = i
				break
			}
		}
	}
	ldLine := -1 // 0-based line of the LD block start = end of the header
	for i := start; i < stop; i++ {
		if ldStartRe.MatchString(lines[i]) {
			ldLine = i
			break
		}
	}
	if ldLine == -1 {
		return nil, fmt.Errorf("ld edit: no LD block")
	}

	insertAt := -1 // 0-based line of the target section's END_VAR
	inSection := ""
	for i := start; i < ldLine; i++ {
		if mm := ldVarSectionRe.FindStringSubmatch(lines[i]); mm != nil {
			inSection = strings.ToUpper(mm[1])
			continue
		}
		if strings.EqualFold(strings.TrimSpace(lines[i]), "END_VAR") {
			if inSection == section {
				insertAt = i
			}
			inSection = ""
		}
	}

	decl := "    " + name + " : " + typ + ";\n"
	if insertAt >= 0 {
		at := insertAt + 1 // 1-based line of END_VAR
		return []TextEdit{{Line: at, Col: 1, EndLine: at, EndCol: 1, NewText: decl}}, nil
	}
	// A new section. A block's pins read in the order IEC writes them —
	// VAR_INPUT, VAR_IN_OUT, VAR_OUTPUT, then locals — so a new section goes
	// ahead of the first existing one that sorts after it; anything else
	// lands just above LD.
	at := ldLine + 1
	if op.Block != "" {
		rank := map[string]int{"VAR_INPUT": 0, "VAR_IN_OUT": 1, "VAR_OUTPUT": 2, "VAR_EXTERNAL": 3, "VAR": 4}
		for i := start; i < ldLine; i++ {
			if mm := ldVarSectionRe.FindStringSubmatch(lines[i]); mm != nil && rank[strings.ToUpper(mm[1])] > rank[section] {
				at = i + 1
				break
			}
		}
	}
	return []TextEdit{{Line: at, Col: 1, EndLine: at, EndCol: 1,
		NewText: section + "\n" + decl + "END_VAR\n"}}, nil
}

// findVar picks the declaration a header op names: in Block's header when
// it is given, else the PROGRAM's — or, in a file with no PROGRAM, the
// first declaration by that name.
func findVar(m *Model, name, block string) (*VarDecl, error) {
	var fallback *VarDecl
	for i := range m.Vars {
		v := &m.Vars[i]
		if !strings.EqualFold(v.Name, name) {
			continue
		}
		if block != "" {
			if strings.EqualFold(v.POU, block) {
				return v, nil
			}
			continue
		}
		if v.POU == "" {
			return v, nil
		}
		if fallback == nil {
			fallback = v
		}
	}
	if fallback != nil && m.Name == "" {
		return fallback, nil
	}
	if block != "" {
		return nil, fmt.Errorf("ld edit: %s declares no %q", block, name)
	}
	return nil, fmt.Errorf("ld edit: no declaration named %q", name)
}

// opDeleteVar removes a declaration by name. References the rungs still
// hold become undeclared-variable diagnostics — deliberately allowed, the
// same breadcrumb philosophy as the FBD editor.
func opDeleteVar(src string, m *Model, op EditOp) ([]TextEdit, error) {
	v, err := findVar(m, strings.TrimSpace(op.Name), op.Block)
	if err != nil {
		return nil, err
	}
	// The whole line when the declaration stands alone on it, else just
	// its `name : TYPE;` — a compact header keeps its neighbours.
	col, end, whole, ok, why := hdrvars.DeleteSpanIn(strings.Split(src, "\n"), v.Line, v.Name)
	if !ok {
		if why != "" {
			return nil, fmt.Errorf("ld edit: %s", why)
		}
		return nil, fmt.Errorf("ld edit: can't locate the declaration of %q", v.Name)
	}
	if whole {
		return []TextEdit{{Line: v.Line, Col: 1, EndLine: hdrvars.CommentEndLine(strings.Split(src, "\n"), v.Line) + 1, EndCol: 1}}, nil
	}
	return []TextEdit{{Line: v.Line, Col: col, EndLine: v.Line, EndCol: end}}, nil
}

// ── whole-rung paste ────────────────────────────────────────────────────────

// opPasteRung inserts a copied rung after op.After (or before the file's
// END_LD): a fresh rung name from op.Name (m1 → m2, the next free one),
// its instances renamed the way an element paste renames them (a copy
// duplicates state, never aliases it), its header comment kept.
func opPasteRung(src string, m *Model, op EditOp) ([]TextEdit, error) {
	if op.Body == nil {
		return nil, fmt.Errorf("ld edit: pasteRung needs the rung's body")
	}
	r := Rung{Comment: op.Body.Comment, Elements: op.Body.Elements, Coils: op.Body.Coils}
	if len(r.Elements) == 0 && len(r.Coils) == 0 {
		return nil, fmt.Errorf("ld edit: a pasted rung needs at least one element")
	}
	for i := range r.Elements {
		// A coil among the elements (mid-rung, or in a leg) passes its
		// power on: a copied rung keeps it where it was.
		if err := sanitizeElement(&r.Elements[i]); err != nil {
			return nil, err
		}
	}
	for i := range r.Coils {
		if r.Coils[i].Kind != "coil" {
			return nil, fmt.Errorf("ld edit: only coils live in the coil zone")
		}
		if err := sanitizeElement(&r.Coils[i]); err != nil {
			return nil, err
		}
	}
	if strings.Contains(r.Comment, "*)") {
		return nil, fmt.Errorf("ld edit: a rung comment can't contain *)")
	}
	taken := map[string]bool{}
	for _, v := range m.Vars {
		taken[strings.ToLower(v.Name)] = true
	}
	for i := range r.Elements {
		uniquifyInstsAgainst(m, &r.Elements[i], taken)
	}

	name := nextRungName(m, op.Name)
	at := 0
	if op.After != "" {
		after, err := findRung(m, op.After)
		if err != nil {
			return nil, err
		}
		at = after.EndLine + 1
	} else {
		at = findEndLD(src)
		if at == 0 {
			return nil, fmt.Errorf("ld edit: no END_LD to insert before")
		}
	}
	body := "    " + printRung(&r)
	if _, err := parseRungText(body, at); err != nil {
		return nil, fmt.Errorf("ld edit: refused — the result would not parse: %w", err)
	}
	head := "  RUNG " + name
	if c := strings.Join(strings.Fields(r.Comment), " "); c != "" {
		head += "  (* " + c + " *)"
	}
	return []TextEdit{{Line: at, Col: 1, EndLine: at, EndCol: 1, NewText: "\n" + head + "\n" + body + "\n"}}, nil
}

// nextRungName is a copy's rung name: the source's, numbered on — m1 → m2,
// seal → seal2 — to the first that no rung in the file uses.
func nextRungName(m *Model, from string) string {
	from = strings.TrimSpace(from)
	if !identOnly.MatchString(from) {
		from = "rung"
	}
	base := strings.TrimRight(from, "0123456789")
	if base == "" {
		base = "rung"
	}
	n := 2
	if digits := from[len(base):]; digits != "" {
		fmt.Sscanf(digits, "%d", &n)
		n++
	}
	for {
		name := fmt.Sprintf("%s%d", base, n)
		if _, err := findRung(m, name); err != nil {
			return name
		}
		n++
	}
}

// ── printing ────────────────────────────────────────────────────────────────

// printRung renders a rung's body back to canonical rung text.
func printRung(r *Rung) string {
	parts := make([]string, 0, len(r.Elements)+len(r.Coils))
	for i := range r.Elements {
		parts = append(parts, printElement(&r.Elements[i]))
	}
	for i := range r.Coils {
		parts = append(parts, printElement(&r.Coils[i]))
	}
	return strings.Join(parts, " ")
}

func printElement(e *Element) string {
	switch e.Kind {
	case "contact":
		if e.Neg {
			return "/" + e.Ref
		}
		return e.Ref
	case "fn":
		if e.Neg {
			return "/" + e.Fn + "(" + e.Args + ")"
		}
		return e.Fn + "(" + e.Args + ")"
	case "edge":
		if e.Mode == "N" {
			return "-" + e.Ref
		}
		return "+" + e.Ref
	case "fb":
		if strings.TrimSpace(e.Args) == "" {
			return e.Inst + ":" + e.Type
		}
		return e.Inst + ":" + e.Type + "(" + e.Args + ")"
	case "branch":
		legs := make([]string, len(e.Legs))
		for i, leg := range e.Legs {
			ps := make([]string, len(leg))
			for j := range leg {
				ps[j] = printElement(&leg[j])
			}
			legs[i] = strings.Join(ps, " ")
		}
		return "[ " + strings.Join(legs, " | ") + " ]"
	case "coil":
		if e.Mode == "RETURN" {
			return "( RETURN )"
		}
		if e.Mode != "" {
			return "( " + e.Mode + " " + e.Ref + " )"
		}
		return "( " + e.Ref + " )"
	case "assign":
		return "{ " + e.Text + " }"
	}
	return ""
}

// parseRungText re-parses a printed body as the never-break gate.
func parseRungText(body string, line int) ([]any, error) {
	p := &rungTok{src: strings.TrimSpace(body), line: line}
	elems, err := p.series(false)
	if err != nil {
		return nil, err
	}
	if p.peek() != "" {
		return nil, p.errf("unexpected %q", p.peek())
	}
	return elems, nil
}

// verbatimEditErr refuses an edit inside a verbatim rung: its text is the
// vendor's, sent back as it is. Move, rename or delete the rung instead.
func verbatimEditErr(r *Rung) error {
	return fmt.Errorf("ld edit: rung %s is kept as Logix text (@logix verbatim: %s), so its elements and "+
		"comment are not edited here: change it in the vendor's tool and import it again, or delete the rung",
		r.Name, r.Verbatim.Reason)
}

// verbatimNames refuses to rename or delete a name a verbatim rung uses
// (an operand, or a name in its text): the text would still say the old
// name, and the vendor's writer sends the text back as it is.
func verbatimNames(m *Model, name, what string) error {
	name = strings.TrimSpace(name)
	for i := range m.Rungs {
		r := &m.Rungs[i]
		if r.Verbatim != nil && r.Verbatim.Uses(name) {
			return fmt.Errorf("ld edit: can't %s %s: rung %s (line %d) is kept as Logix text that names it, "+
				"and that text is sent back as it is", what, name, r.Name, r.Line)
		}
	}
	return nil
}
