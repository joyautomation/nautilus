package fbd

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// The own-boxes block is Logix writer metadata, like @literal-refs: a
// comment after END_FBD that the compiler, the runtime and the diagram's
// drawing never read.
//
//	(* @own-boxes
//	    r:w.BXOR_01.1 580,560
//	    r:f.Pump.RUNFB 260,480
//	*)
//
// The diagram draws one chip per tag in a network, and a read of a tag
// the network also writes on the coil's own wire. Studio may have drawn
// such a read from an input reference of its own. Each entry names that
// read by the place it is read at (r: and the id a literal there would
// have after k:, Edge.At) and keeps the box's position, so the writer
// draws it again (logix/writer). The import writes the block; no edit
// creates it. A rename, delete, disconnect or rewire moves or drops an
// entry exactly as it does the literal at that place (remapLayout).
// Positions in @layout are the drawing alone: a drag or an auto layout
// never touches this block.

var ownBoxesRe = regexp.MustCompile(`\(\*\s*@own-boxes\b`)

// parseOwnBoxes finds the block: its entries, and its 1-based line span
// (0, 0 and found false when the file has none). A token that is not an
// r: id followed by x,y is skipped.
func parseOwnBoxes(lines []string) (own map[string][2]int, start, end int, found bool) {
	own = map[string][2]int{}
	at := -1
	for i, l := range lines {
		if ownBoxesRe.MatchString(l) {
			at = i
			break
		}
	}
	if at < 0 {
		return own, 0, 0, false
	}
	var fields []string
	end = at
	for i := at; i < len(lines); i++ {
		end = i
		line := lines[i]
		if i == at {
			line = ownBoxesRe.ReplaceAllString(line, "")
		}
		closed := false
		if idx := strings.Index(line, "*)"); idx >= 0 {
			line, closed = line[:idx], true
		}
		fields = append(fields, strings.Fields(line)...)
		if closed {
			break
		}
	}
	for i := 0; i+1 < len(fields); i++ {
		if !strings.HasPrefix(fields[i], "r:") {
			continue
		}
		xs, ys, ok := strings.Cut(fields[i+1], ",")
		x, errX := strconv.Atoi(xs)
		y, errY := strconv.Atoi(ys)
		if !ok || errX != nil || errY != nil {
			continue
		}
		own[fields[i]] = [2]int{x, y}
		i++
	}
	return own, at + 1, end + 1, true
}

// RenderOwnBoxes is the block's canonical text, ids sorted; "" for none.
// The import writes it with this.
func RenderOwnBoxes(own map[string][2]int) string {
	if len(own) == 0 {
		return ""
	}
	ids := make([]string, 0, len(own))
	for id := range own {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var b strings.Builder
	b.WriteString("  (* @own-boxes\n")
	for _, id := range ids {
		xy := own[id]
		fmt.Fprintf(&b, "    %s %d,%d\n", id, xy[0], xy[1])
	}
	b.WriteString("  *)\n")
	return b.String()
}

// remapOwnBoxes rewrites the entries as the literal at each one's place
// is rewritten (r:X follows k:X), so every op that moves or drops a
// literal's id does the same to an own box, through the same rewrite. An
// entry whose place goes is dropped, and the block with its last entry.
func (b *modelBuilder) remapOwnBoxes(rewrite func(id string) (string, bool)) []TextEdit {
	if !b.ownFound {
		return nil
	}
	changed := false
	own := map[string][2]int{}
	for id, xy := range b.own {
		nid, keep := rewrite("k:" + strings.TrimPrefix(id, "r:"))
		if !keep {
			changed = true
			continue
		}
		nid = "r:" + strings.TrimPrefix(nid, "k:")
		if nid != id {
			changed = true
		}
		own[nid] = xy
	}
	if !changed {
		return nil
	}
	return []TextEdit{{Line: b.ownStart, Col: 1, EndLine: b.ownEnd + 1, EndCol: 1, NewText: RenderOwnBoxes(own)}}
}
