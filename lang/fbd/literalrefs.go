package fbd

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// The literal-references block is Logix writer metadata, the way @layout
// is editor metadata: a comment after END_FBD that the compiler, the
// runtime and the diagram's drawing never read.
//
//	(* @literal-refs
//	    k:w.EQ_01.1
//	    k:f.StartDelay.PT
//	*)
//
// It lists the literal chips (by their k: id) that a Logix FBD routine
// draws as a literal input reference, an IRef wired to the pin, which
// sets the pin every scan. Every other literal into a block is the
// block's stored setting, kept in its backing tag's Data, where an
// operator may tune it: the default (logix/writer). The import writes the
// block for the IRefs Studio drew. Only an edit that means it changes the
// list: the literalRef op, or a rename, delete or disconnect that moves or
// removes the literal (remapLayout). Positions (@layout) are the drawing
// alone, so a drag or an auto layout never changes what a routine does.

var literalRefsRe = regexp.MustCompile(`\(\*\s*@literal-refs\b`)

// parseLiteralRefs finds the block: its ids, and its 1-based line span
// (0, 0 and found false when the file has none).
func parseLiteralRefs(lines []string) (refs map[string]bool, start, end int, found bool) {
	at := -1
	for i, l := range lines {
		if literalRefsRe.MatchString(l) {
			at = i
			break
		}
	}
	if at < 0 {
		return map[string]bool{}, 0, 0, false
	}
	refs = map[string]bool{}
	end = at
	for i := at; i < len(lines); i++ {
		end = i
		line := lines[i]
		if i == at {
			line = literalRefsRe.ReplaceAllString(line, "")
		}
		closed := false
		if idx := strings.Index(line, "*)"); idx >= 0 {
			line, closed = line[:idx], true
		}
		for _, f := range strings.Fields(line) {
			refs[f] = true
		}
		if closed {
			break
		}
	}
	return refs, at + 1, end + 1, true
}

// renderLiteralRefs is the block's canonical text, ids sorted.
func renderLiteralRefs(refs map[string]bool) string {
	ids := make([]string, 0, len(refs))
	for id := range refs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var b strings.Builder
	b.WriteString("  (* @literal-refs\n")
	for _, id := range ids {
		fmt.Fprintf(&b, "    %s\n", id)
	}
	b.WriteString("  *)\n")
	return b.String()
}

// endFBDLine is the 1-based line of the (last) END_FBD, 0 when none.
func (b *modelBuilder) endFBDLine() int {
	end := 0
	for i, line := range b.srcStripped {
		if strings.EqualFold(strings.TrimSpace(line), "END_FBD") {
			end = i + 1
		}
	}
	return end
}

// writeLiteralRefs replaces the block, or creates it at the end of the
// END_FBD line (so it lands ahead of a @layout block an edit may rewrite
// in the same batch, never at the same position).
func (b *modelBuilder) writeLiteralRefs(refs map[string]bool) ([]TextEdit, error) {
	b.refsWritten = true
	text := renderLiteralRefs(refs)
	if b.refsFound {
		return []TextEdit{{Line: b.refsStart, Col: 1, EndLine: b.refsEnd + 1, EndCol: 1, NewText: text}}, nil
	}
	end := b.endFBDLine()
	if end == 0 {
		return nil, fmt.Errorf("fbd edit: no END_FBD to anchor the literal-refs block")
	}
	col := len(b.src[end-1]) + 1
	return []TextEdit{{Line: end, Col: col, EndLine: end, EndCol: col, NewText: "\n" + strings.TrimSuffix(text, "\n")}}, nil
}

// remapLiteralRefs rewrites the listed ids as remapLayout rewrites the
// layout's: a renamed consumer's literal stays listed, a removed one goes.
func (b *modelBuilder) remapLiteralRefs(rewrite func(id string) (string, bool)) []TextEdit {
	if !b.refsFound && !b.refsLegacy {
		return nil
	}
	changed := false
	refs := map[string]bool{}
	for id := range b.m.LiteralRefs { // the list, or a legacy file's placed literals
		nid, keep := rewrite(id)
		if !keep || nid != id {
			changed = true
		}
		if keep {
			refs[nid] = true
		}
	}
	if !changed {
		return nil
	}
	edits, err := b.writeLiteralRefs(refs)
	if err != nil {
		return nil
	}
	return edits
}

// opLiteralRef sets one literal's form for the Logix writer: Value "on"
// lists it (a literal input reference, set every scan), "off" unlists it
// (the block's stored setting). The one edit that means to change a form.
func (b *modelBuilder) opLiteralRef(op EditOp) ([]TextEdit, error) {
	n, ok := b.nodes[op.Node]
	if !ok || n.Kind != "input" || n.Src == nil || !strings.HasPrefix(n.ID, "k:") {
		return nil, fmt.Errorf("fbd edit: %q is not a literal", op.Node)
	}
	on := false
	switch op.Value {
	case "on":
		on = true
	case "off":
	default:
		return nil, fmt.Errorf("fbd edit: literalRef takes on or off, not %q", op.Value)
	}
	if b.m.LiteralRefs[op.Node] == on {
		return nil, nil
	}
	refs := map[string]bool{}
	for id := range b.m.LiteralRefs {
		refs[id] = true
	}
	if on {
		refs[op.Node] = true
	} else {
		delete(refs, op.Node)
	}
	return b.writeLiteralRefs(refs)
}
