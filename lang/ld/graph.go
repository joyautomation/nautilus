package ld

import (
	"fmt"
	"github.com/joyautomation/nautilus/lang/internal/hdrvars"
	"strings"

	"github.com/joyautomation/nautilus/lang/fbcatalog"
	"github.com/joyautomation/nautilus/lang/internal/seed"
)

// The ladder render model: rung-structured, because LD layout is CANONICAL
// — rungs stack top to bottom, elements read left to right, branch legs
// stack inside their rung. No coordinates, no layout block; the drawing is
// a pure function of the source, which is exactly what makes ladder ladder.

// Model is the JSON the diagram preview consumes (`naut ld graph`).
//
// A file may hold more than one POU: FUNCTION_BLOCK definitions whose
// bodies are ladder, with or without a PROGRAM alongside them. Rungs and
// declarations stay in one flat, source-ordered list — an editor that
// knows nothing about blocks still draws every rung — and each carries the
// POU it belongs to ("" for the file's PROGRAM). Blocks lists the
// FUNCTION_BLOCK POUs so a viewer can group the rungs under headings.
type Model struct {
	Name     string    `json:"name"`
	Vars     []VarDecl `json:"vars,omitempty"`
	Rungs    []Rung    `json:"rungs"`
	Comments []Comment `json:"comments,omitempty"`
	Blocks   []Block   `json:"blocks,omitempty"`
	// FBTypes is the block catalog the palette's FB picker lists: the
	// standard blocks, then every user block in scope (catalog.go).
	FBTypes []FBType `json:"fbTypes,omitempty"`
	// Blank marks a whitespace-only source: a new file with no POU yet. The
	// editor opens it empty and the first op writes the skeleton.
	Blank bool `json:"blank,omitempty"`

	// res carries the FB signatures this parse resolved, so an edit that
	// inserts a block places its power pins the same way the compiler will.
	res *resolver
}

// Block is one FUNCTION_BLOCK POU defined in the file: a rung group.
type Block struct {
	Name    string `json:"name"`
	Line    int    `json:"line"`    // 1-based line of FUNCTION_BLOCK
	EndLine int    `json:"endLine"` // 1-based line of END_FUNCTION_BLOCK
	Pins    []Pin  `json:"pins,omitempty"`
}

// Pin is one VAR_INPUT / VAR_OUTPUT declaration on a Block, in order:
// dir "in" | "out" | "inout" (the shared catalog's pin).
type Pin = fbcatalog.Pin

// Comment is a run of consecutive full-line // comments inside the LD
// block — a diagram note, rendered above whatever follows it (mirroring
// FBD's comment nodes). Text joins the lines with \n.
type Comment struct {
	Line    int    `json:"line"`
	EndLine int    `json:"endLine"`
	Text    string `json:"text"`
}

// VarDecl mirrors the FBD model's header declaration (the ladder preview
// resolves array bounds and section badges the same way).
type VarDecl struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	Init    string `json:"init,omitempty"`
	Section string `json:"section"`
	Line    int    `json:"line"`
	POU     string `json:"pou,omitempty"` // owning FUNCTION_BLOCK, "" for the program
}

// Rung is one network: a series of condition elements, then its coils.
type Rung struct {
	Name     string    `json:"name"`
	Comment  string    `json:"comment,omitempty"` // the header's (* … *) text
	Line     int       `json:"line"`              // 1-based source line of the RUNG header
	EndLine  int       `json:"endLine"`           // 1-based last line of the rung's body
	Elements []Element `json:"elements"`
	Coils    []Element `json:"coils"`
	POU      string    `json:"pou,omitempty"` // owning FUNCTION_BLOCK, "" for the program
	// Scope is where a rung's operands resolve, for a rung that is not
	// nautilus source: "Program:MainProgram" or "AOI:Valve" on a Logix
	// routine, in Logix's own notation. Empty for a .ld file. A live-value
	// overlay needs it because a Logix rung names a program tag bare
	// ("Counts") while a served tag store holds it as MainProgram_Counts.
	Scope string `json:"scope,omitempty"`
	// NoAccess lists the rung's operands, spelled as the rung writes them,
	// that the controller holds at External Access None: they have no
	// served value, and a live view says so instead of leaving a blank.
	// Only a Logix rung carries it; absent from an older server.
	NoAccess []string `json:"noAccess,omitempty"`
	// Inline marks a one-line rung — elements on the RUNG header itself.
	// An edit rewrites it in place, keeping the author's one-line style.
	Inline  bool `json:"inline,omitempty"`
	bodyCol int  // 1-based column the inline elements start at
	// Verbatim is set on a rung kept as another tool's text (its header's
	// @logix verbatim pragma): it has no elements, only the vendor's writer
	// carries it, and an edit leaves it as it is.
	Verbatim *Verbatim `json:"verbatim,omitempty"`
}

// Element is one drawable ladder element.
type Element struct {
	Kind string `json:"kind"` // "contact" | "edge" | "branch" | "fn" | "fb" | "coil" | "assign"
	Ref  string `json:"ref,omitempty"`
	Neg  bool   `json:"neg,omitempty"`  // contact / fn: negated
	Mode string `json:"mode,omitempty"` // coil: "" | "S" | "R" | "P" | "N" | "RETURN" (no Ref); edge: "P" | "N"
	Fn   string `json:"fn,omitempty"`
	Args string `json:"args,omitempty"`
	Inst string `json:"inst,omitempty"`
	Type string `json:"type,omitempty"`
	// Text is an assignment element's body: `y := a + b; z := 0`.
	Text string `json:"text,omitempty"`
	// The boolean pins a rung's power enters/leaves an FB on.
	PowerIn  string `json:"powerIn,omitempty"`
	PowerOut string `json:"powerOut,omitempty"`
	// Pass marks a block that hands the rung condition on unchanged
	// whatever its own output does: a Logix timer or counter instruction
	// (TON, CTU …). Its .DN is not the power that leaves it, so a live view
	// carries the power in through. Only an L5X ladder sets it.
	Pass bool        `json:"pass,omitempty"`
	Legs [][]Element `json:"legs,omitempty"`
	// Trig is an edge contact's implicit R_TRIG / F_TRIG instance, as the
	// compiler names it (rt_<rung>_<ref>): its .Q is the contact's state,
	// for a live overlay. Output only — an edit ignores it.
	Trig string `json:"trig,omitempty"`
}

// EachCoil calls fn for every coil of the rung, in the order a scan
// reaches it: a coil ahead of other elements or in a branch leg (which
// passes its power on), then the trailing coils. What a rung writes is
// its coils, its assignments and its blocks: a reader that wants the
// coils reads them here, never Coils alone, which holds only the rung's
// trailing run.
func (r Rung) EachCoil(fn func(c Element)) {
	eachCoilIn(r.Elements, fn)
	for _, c := range r.Coils {
		if c.Kind == "coil" {
			fn(c)
		}
	}
}

func eachCoilIn(els []Element, fn func(c Element)) {
	for _, e := range els {
		if e.Kind == "coil" {
			fn(e)
		}
		for _, leg := range e.Legs {
			eachCoilIn(leg, fn)
		}
	}
}

// Graph parses LD source into the render model. libs are project library
// sources whose FUNCTION_BLOCK signatures are in scope, so an FB element
// shows the pins the rung's power actually uses.
//
// Rungs is always a JSON array ([] for an empty body, never null).
func Graph(src string, libs ...string) (*Model, error) {
	m := &Model{Name: pouName(src), Rungs: []Rung{}, Blank: seed.Blank(src)}
	m.Vars = scanVars(src)
	m.Blocks = scanBlocks(src)
	res := newResolver(src, libs)
	m.res = res
	m.FBTypes = res.catalog()

	lines := strings.Split(src, "\n")
	// Structural matches (FUNCTION_BLOCK boundaries, LD / END_LD, RUNG
	// headers) are tested against comment-stripped text so a `(* ... *)`
	// doc comment whose text happens to start a line with one of those
	// keywords is never mistaken for real code; content the caller actually
	// wants — a rung's header comment, the FB name — is still read back
	// from the ORIGINAL line.
	strippedLines := strings.Split(stripComments(src), "\n")
	inLD := false
	pou := "" // the FUNCTION_BLOCK currently open, "" inside the PROGRAM
	var rung *rungParse
	lastBody := 0 // last line holding the current rung's elements
	flush := func() error {
		if rung == nil {
			return nil
		}
		v, isV, err := rung.verbatim()
		if err != nil {
			return err
		}
		p := &rungTok{src: rung.text, line: rung.line}
		elems, err := p.series(false)
		if err != nil {
			return err
		}
		if p.peek() != "" {
			return p.errf("unexpected %q", p.peek())
		}
		end := lastBody
		if end < rung.line {
			end = rung.line
		}
		r := Rung{Name: rung.name, Comment: rung.comment, Line: rung.line, EndLine: end, POU: rung.pou}
		if isV {
			r.Verbatim = &v
		}
		if strings.TrimSpace(rung.headText) != "" {
			r.Inline = true
			r.bodyCol = rung.bodyCol
		}
		condEnd := len(elems)
		for condEnd > 0 {
			if _, ok := elems[condEnd-1].(coilEl); ok {
				condEnd--
				continue
			}
			break
		}
		ec := &edgeCtx{rung: rung.name, seen: map[string]int{}}
		r.Elements = toElements(elems[:condEnd], res, ec)
		r.Coils = toElements(elems[condEnd:], res, nil)
		m.Rungs = append(m.Rungs, r)
		rung = nil
		return nil
	}
	var com *Comment
	flushCom := func() {
		if com != nil {
			m.Comments = append(m.Comments, *com)
			com = nil
		}
	}
	for i := 0; i < len(lines); i++ {
		raw := lines[i]
		n := i + 1
		stripped := strippedLines[i]
		switch {
		case !inLD && fbStartRe.MatchString(stripped):
			pou = fbStartRe.FindStringSubmatch(stripped)[1]
		case !inLD && fbEndRe.MatchString(stripped):
			pou = ""
		case !inLD && ldStartRe.MatchString(stripped):
			inLD = true
		case inLD && ldEndRe.MatchString(stripped):
			flushCom()
			if err := flush(); err != nil {
				return nil, err
			}
			inLD = false
		case inLD:
			// Tested against stripped so a comment can't be mistaken for a
			// RUNG header; the header itself (name, comment, bodyCol) is
			// then re-read from the ORIGINAL lines so a real header
			// comment — even one that runs on to further lines — and the
			// true source column both come through.
			if rungRe.MatchString(stripped) {
				hdr, err := parseRungHeader(lines, i)
				if err != nil {
					return nil, err
				}
				flushCom()
				if err := flush(); err != nil {
					return nil, err
				}
				name := hdr.name
				if name == "" {
					name = fmt.Sprintf("rung%d", n)
				}
				// A header comment that spans more than one line already
				// puts this rung on multiple physical lines, so it never
				// qualifies as the "inline" (one-line) style — headText
				// stays empty and Inline detection (in flush) stays false,
				// even when the comment's closing line also carries
				// elements (those still compile: they're folded into text
				// below, just not offered as inline-editable).
				headText := ""
				bodyCol := 0
				if hdr.endLine == i {
					headText = hdr.tail
					bodyCol = hdr.bodyCol
				}
				rung = &rungParse{name: name, comment: hdr.comment, rawComment: hdr.raw, line: n, pou: pou,
					text: hdr.tail, headText: headText, bodyCol: bodyCol}
				lastBody = hdr.endLine + 1
				i = hdr.endLine
			} else if t := strings.TrimSpace(raw); strings.HasPrefix(t, "//") {
				text := strings.TrimSpace(strings.TrimPrefix(t, "//"))
				if com == nil {
					com = &Comment{Line: n, EndLine: n, Text: text}
				} else {
					com.EndLine = n
					com.Text += "\n" + text
				}
			} else if t != "" {
				flushCom()
				if rung == nil {
					return nil, fmt.Errorf("ld: line %d: rung elements before any RUNG", n)
				}
				rung.text += " " + t
				lastBody = n
			} else {
				flushCom()
			}
		}
	}
	flushCom()
	if err := flush(); err != nil {
		return nil, err
	}
	return m, nil
}

// toElements converts parsed elements to the render model. ec, when given,
// names edge contacts' implicit instances in the compiler's order (the
// rung's condition, depth first — seriesCond's walk).
func toElements(elems []any, res *resolver, ec *edgeCtx) []Element {
	out := make([]Element, 0, len(elems))
	for _, e := range elems {
		switch x := e.(type) {
		case contact:
			out = append(out, Element{Kind: "contact", Ref: x.ref, Neg: x.neg})
		case fnEl:
			out = append(out, Element{Kind: "fn", Fn: x.fn, Args: x.args, Neg: x.neg})
		case edgeEl:
			mode, kind := "P", "rt"
			if !x.rise {
				mode, kind = "N", "ft"
			}
			el := Element{Kind: "edge", Ref: x.ref, Mode: mode}
			if ec != nil {
				el.Trig = ec.name(kind, x.ref)
			}
			out = append(out, el)
		case fbEl:
			in, pOut := res.powerPins(x.typ, x.args)
			out = append(out, Element{
				Kind: "fb", Inst: x.inst, Type: x.typ, Args: x.args,
				PowerIn: in, PowerOut: pOut,
			})
		case branch:
			b := Element{Kind: "branch"}
			for _, leg := range x.legs {
				b.Legs = append(b.Legs, toElements(leg, res, ec))
			}
			out = append(out, b)
		case coilEl:
			// A mid-rung edge coil's one-shot takes its name in the
			// compiler's walk order, so a later edge contact on the same
			// tag gets the name the compiler gave it.
			if ec != nil && (x.mode == "P" || x.mode == "N") {
				kind := "rt"
				if x.mode == "N" {
					kind = "ft"
				}
				ec.name(kind, x.ref)
			}
			out = append(out, Element{Kind: "coil", Ref: x.ref, Mode: x.mode})
		case assignEl:
			out = append(out, Element{Kind: "assign", Text: x.text})
		}
	}
	return out
}

// pouName reads the file's PROGRAM name, tested against comment-stripped
// text so a `(* ... *)` doc comment whose text happens to start a line with
// "PROGRAM " isn't mistaken for the declaration.
func pouName(src string) string {
	for _, line := range strings.Split(stripComments(src), "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(strings.ToUpper(t), "PROGRAM ") {
			f := strings.Fields(t)
			if len(f) >= 2 {
				return f[1]
			}
		}
	}
	return ""
}

// scanBlocks lists the FUNCTION_BLOCK POUs the file defines, with their
// pins — the rung groups an editor draws under their own headings. Block
// boundaries are found on comment-stripped text (see stripComments);
// scanFBBody strips comments again over the ORIGINAL body text itself
// before reading pins.
func scanBlocks(src string) []Block {
	var out []Block
	lines := strings.Split(src, "\n")
	stripped := strings.Split(stripComments(src), "\n")
	start := -1
	name := ""
	for i, l := range stripped {
		if start == -1 {
			if m := fbStartRe.FindStringSubmatch(l); m != nil {
				name, start = m[1], i
			}
			continue
		}
		if fbEndRe.MatchString(l) {
			sig := fbcatalog.ScanBody(name, strings.Join(lines[start+1:i], "\n"))
			b := Block{Name: name, Line: start + 1, EndLine: i + 1}
			b.Pins = append(append(b.Pins, sig.Inputs...), sig.Outputs...)
			out = append(out, b)
			start, name = -1, ""
		}
	}
	return out
}

// scanVars reads every `name : TYPE [:= init];` in the VAR* sections with
// the shared header scanner (lang/internal/hdrvars, also lang/sfc's and
// lang/fbd's): one-line sections, qualifiers, and CONSTANT reported as the
// "VAR CONSTANT" section the vars panel shows. Rung bodies (LD … END_LD) are
// blanked first, so a rung naming a tag VAR_x is never read as a section.
// Declarations inside a FUNCTION_BLOCK carry that block's name in POU.
func scanVars(src string) []VarDecl {
	lines := strings.Split(stripComments(src), "\n")
	pouAt := make([]string, len(lines))
	pou, inLD := "", false
	for i, raw := range lines {
		switch {
		case inLD && ldEndRe.MatchString(raw):
			inLD = false
			lines[i] = ""
		case inLD:
			lines[i] = ""
		case ldStartRe.MatchString(raw):
			inLD = true
			lines[i] = ""
		case fbStartRe.MatchString(raw):
			pou = fbStartRe.FindStringSubmatch(raw)[1]
		case fbEndRe.MatchString(raw):
			pou = ""
		}
		pouAt[i] = pou
	}
	var out []VarDecl
	for _, d := range hdrvars.Scan(strings.Join(lines, "\n")) {
		sec := d.Section
		if d.Constant {
			sec += " CONSTANT"
		}
		out = append(out, VarDecl{Name: d.Name, Type: d.Type, Init: d.Init, Section: sec, Line: d.Line, POU: pouAt[d.Line-1]})
	}
	return out
}
