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
// creates it. A rename, delete or disconnect moves or drops an entry
// exactly as it does the literal at that place (remapLayout). A rewire
// (another source at that place) drops it: the read it kept is gone. A
// retarget (the chip's tag renamed, with every read from it) keeps it:
// the box still draws that read, now of the new tag.
// Positions in @layout are the drawing alone: a drag or an auto layout
// never touches this block.

var ownBoxesRe = regexp.MustCompile(`\(\*\s*@own-boxes\b`)

// OwnBoxIssue is a line of the own-boxes block the writer cannot read: not
// one `r:<place> x,y` entry, or a place listed twice. The writer refuses
// the routine on it, by line: a box skipped silently would be drawn
// somewhere else on the write back.
type OwnBoxIssue struct {
	Line int    // 1-based
	Text string // what is wrong, naming the line's text
}

// parseOwnBoxes finds the block: its entries, its 1-based line span (0, 0
// and found false when the file has none), and every line it cannot read.
// Only a block after END_FBD (endFBD, 1-based; 0 when none) is the
// writer's, as the import writes it: the same text in the body (inside a
// comment, say) is not.
func parseOwnBoxes(lines []string, endFBD int) (own map[string][2]int, start, end int, found bool, issues []OwnBoxIssue) {
	own = map[string][2]int{}
	at := -1
	for i, l := range lines {
		if i >= endFBD && endFBD > 0 && ownBoxesRe.MatchString(l) {
			at = i
			break
		}
	}
	if at < 0 {
		return own, 0, 0, false, nil
	}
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
		if f := strings.Fields(line); len(f) > 0 {
			if id, xy, ok := ownEntry(f); !ok {
				issues = append(issues, OwnBoxIssue{i + 1, fmt.Sprintf("%q is not an entry (r:<place> x,y)", strings.TrimSpace(line))})
			} else if _, dup := own[id]; dup {
				issues = append(issues, OwnBoxIssue{i + 1, fmt.Sprintf("%s is listed twice", id)})
			} else {
				own[id] = xy
			}
		}
		if closed {
			break
		}
	}
	return own, at + 1, end + 1, true, issues
}

// ownEntry reads one entry's fields: an r: id and its x,y.
func ownEntry(f []string) (string, [2]int, bool) {
	if len(f) != 2 || !strings.HasPrefix(f[0], "r:") || len(f[0]) == 2 {
		return "", [2]int{}, false
	}
	xs, ys, ok := strings.Cut(f[1], ",")
	x, errX := strconv.Atoi(xs)
	y, errY := strconv.Atoi(ys)
	if !ok || errX != nil || errY != nil {
		return "", [2]int{}, false
	}
	return f[0], [2]int{x, y}, true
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
	if !b.ownFound || len(b.m.OwnBoxIssues) > 0 {
		// A block with a line the writer cannot read is left as written:
		// rendering it again would drop that line without a word, and
		// the writer refuses the routine until it is fixed.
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
