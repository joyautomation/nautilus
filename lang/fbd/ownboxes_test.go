package fbd

import (
	"fmt"
	"strings"
	"testing"
)

// Reads with a box of their own in the Logix drawing: A's second read
// into X, B into Y, t1's IN and the coil S2 (each a place, r: + Edge.At).
const ownSrc = `PROGRAM Main
VAR_EXTERNAL A : BOOL; B : BOOL; Q : BOOL; R : BOOL; S2 : BOOL; END_VAR
FBD
  X = OR(A, B, A)
  Q := X
  Y = AND(B, A)
  R := Y
  t1 : TON(IN := A, PT := T#5S)
  S2 := B
END_FBD
  (* @literal-refs
    k:f.t1.PT
  *)
  (* @own-boxes
    r:c.S2 60,700
    r:f.t1.IN 60,500
    r:w.X.2 60,300
    r:w.Y.0 60,400
  *)
END_PROGRAM`

// ownOf is the own-boxes entries an edited source reads, "id x,y" sorted.
func ownOf(t *testing.T, src string) string {
	t.Helper()
	var out []string
	for id, xy := range mustGraph(t, src).OwnBoxes {
		out = append(out, fmt.Sprintf("%s %d,%d", id, xy[0], xy[1]))
	}
	sortStrings(out)
	return strings.Join(out, " ")
}

// ownBlock is the block's text as the file has it.
func ownBlock(src string) string {
	i := strings.Index(src, "(* @own-boxes")
	if i < 0 {
		return ""
	}
	return src[i : i+strings.Index(src[i:], "*)")+2]
}

// Each read's place is the id its literal would have, after k: (and the
// own box's, after r:): the key the importer, the writer and the editor
// share.
func TestEdgeAtIsTheReadsPlace(t *testing.T) {
	m := mustGraph(t, ownSrc)
	at := map[string]bool{}
	for _, e := range m.Edges {
		if e.At != "" {
			at[e.To+"/"+e.ToPin+"="+e.At] = true
		}
	}
	for _, want := range []string{"b:w.X/IN1=w.X.0", "b:w.X/IN3=w.X.2", "b:w.Y/IN1=w.Y.0", "f:t1/IN=f.t1.IN", "c:S2/=c.S2"} {
		if !at[want] {
			t.Errorf("no edge %s; have %v", want, at)
		}
	}
	if got := ownOf(t, ownSrc); got != "r:c.S2 60,700 r:f.t1.IN 60,500 r:w.X.2 60,300 r:w.Y.0 60,400" {
		t.Errorf("parsed %q", got)
	}
}

// The block follows the reads it names through every edit that moves or
// removes one, as the literal at the same place would; layout edits never
// touch it.
func TestOwnBoxesFollowSemanticOps(t *testing.T) {
	all := "r:c.S2 60,700 r:f.t1.IN 60,500 r:w.X.2 60,300 r:w.Y.0 60,400"
	for _, c := range []struct {
		name string
		op   EditOp
		want string
	}{
		{"rename the wire", EditOp{Type: "rename", Node: "b:w.X", NewName: "Z"}, "r:c.S2 60,700 r:f.t1.IN 60,500 r:w.Y.0 60,400 r:w.Z.2 60,300"},
		{"rename the instance", EditOp{Type: "rename", Node: "f:t1", NewName: "t2"}, "r:c.S2 60,700 r:f.t2.IN 60,500 r:w.X.2 60,300 r:w.Y.0 60,400"},
		{"delete the wire", EditOp{Type: "deleteNode", Node: "b:w.Y"}, "r:c.S2 60,700 r:f.t1.IN 60,500 r:w.X.2 60,300"},
		{"remove a middle argument: the later one moves down", EditOp{Type: "disconnect", To: "b:w.X", ToPin: "IN2"}, "r:c.S2 60,700 r:f.t1.IN 60,500 r:w.X.1 60,300 r:w.Y.0 60,400"},
		{"remove its own argument", EditOp{Type: "disconnect", To: "b:w.X", ToPin: "IN3"}, "r:c.S2 60,700 r:f.t1.IN 60,500 r:w.Y.0 60,400"},
		{"disconnect the instance pin", EditOp{Type: "disconnect", To: "f:t1", ToPin: "IN"}, "r:c.S2 60,700 r:w.X.2 60,300 r:w.Y.0 60,400"},
		{"disconnect the coil", EditOp{Type: "disconnect", To: "c:S2"}, "r:f.t1.IN 60,500 r:w.X.2 60,300 r:w.Y.0 60,400"},
		{"delete the instance", EditOp{Type: "deleteNode", Node: "f:t1"}, "r:c.S2 60,700 r:w.X.2 60,300 r:w.Y.0 60,400"},
		{"delete the coil", EditOp{Type: "deleteNode", Node: "c:S2"}, "r:f.t1.IN 60,500 r:w.X.2 60,300 r:w.Y.0 60,400"},
		{"rewire the read to another tag", EditOp{Type: "rewire", To: "b:w.X", ToPin: "IN3", Source: "v:B"}, "r:c.S2 60,700 r:f.t1.IN 60,500 r:w.Y.0 60,400"},
		{"rewire the coil to another tag", EditOp{Type: "rewire", To: "c:S2", Source: "v:A"}, "r:f.t1.IN 60,500 r:w.X.2 60,300 r:w.Y.0 60,400"},
		{"rewire another read", EditOp{Type: "rewire", To: "b:w.X", ToPin: "IN1", Source: "v:B"}, all},
		{"turn a literal ref off", EditOp{Type: "literalRef", Node: "k:f.t1.PT", Value: "off"}, all},
	} {
		t.Run(c.name, func(t *testing.T) {
			out := apply(t, ownSrc, mustOp(t, ownSrc, c.op))
			if got := ownOf(t, out); got != c.want {
				t.Errorf("own boxes %q, want %q:\n%s", got, c.want, out)
			}
			if strings.Count(out, "@own-boxes") != 1 {
				t.Errorf("not one block:\n%s", out)
			}
		})
	}
}

// No layout op changes the block: a drag (one node or a batch), clearing
// one node's position, an auto layout. The block's text stays byte for
// byte, and the layout lands after it, where the next write finds it.
func TestOwnBoxesUntouchedByLayoutOps(t *testing.T) {
	want := ownBlock(ownSrc)
	for _, c := range []struct {
		name string
		op   EditOp
	}{
		{"drag", EditOp{Type: "setLayout", Node: "c:Q", X: intp(5), Y: intp(5)}},
		{"drag a batch", EditOp{Type: "setLayout", Entries: []LayoutOpEntry{{Node: "c:Q", X: 5, Y: 5}, {Node: "b:w.X", X: 9, Y: 9}, {Node: "f:t1", X: 7, Y: 7}}}},
		{"drag the chip of an own-box read", EditOp{Type: "setLayout", Node: "v:A", X: intp(1), Y: intp(1)}},
	} {
		t.Run(c.name, func(t *testing.T) {
			out := apply(t, ownSrc, mustOp(t, ownSrc, c.op))
			if got := ownBlock(out); got != want {
				t.Errorf("block changed:\n%s", out)
			}
			own, layout, refs := strings.Index(out, "@own-boxes"), strings.Index(out, "@layout"), strings.Index(out, "@literal-refs")
			if layout < own || own < refs {
				t.Fatalf("blocks out of order (literal-refs, own-boxes, layout):\n%s", out)
			}
			for _, op := range []EditOp{
				{Type: "setLayout", Node: "c:R", X: intp(6), Y: intp(6)},
				{Type: "clearLayout", Node: "c:Q"},
				{Type: "clearLayout"},
			} {
				again := apply(t, out, mustOp(t, out, op))
				if ownBlock(again) != want || strings.Count(again, "@layout") > 1 || strings.Count(again, "@own-boxes") != 1 {
					t.Errorf("%s after %s:\n%s", op.Type, c.name, again)
				}
				if l := strings.Index(again, "@layout"); l >= 0 && l < strings.Index(again, "@own-boxes") {
					t.Errorf("%s put the layout ahead of the block:\n%s", op.Type, again)
				}
			}
		})
	}
}

// The block goes with its last entry, and the file still parses.
func TestOwnBoxesBlockGoesWithItsLastEntry(t *testing.T) {
	src := strings.Replace(ownSrc, "    r:c.S2 60,700\n    r:f.t1.IN 60,500\n    r:w.X.2 60,300\n    r:w.Y.0 60,400\n", "    r:c.S2 60,700\n", 1)
	out := apply(t, src, mustOp(t, src, EditOp{Type: "disconnect", To: "c:S2"}))
	if strings.Contains(out, "@own-boxes") || !strings.Contains(out, "@literal-refs") {
		t.Errorf("block not removed cleanly:\n%s", out)
	}
	mustGraph(t, out)
}

// A line the writer cannot read (not one r:<place> x,y, or a place listed
// twice) is an issue by line, never skipped; and only a block after
// END_FBD is read: the same text in the body is not the writer's.
func TestOwnBoxesBadLinesAreIssues(t *testing.T) {
	bad := strings.Replace(ownSrc, "    r:w.X.2 60,300\n", "    r:w.X.2 60, 300\n    r:c.S2 60,710\n    w.Q 1,2\n", 1)
	m := mustGraph(t, bad)
	var got []string
	for _, is := range m.OwnBoxIssues {
		got = append(got, fmt.Sprintf("%d %s", is.Line, is.Text))
	}
	want := []string{
		`17 "r:w.X.2 60, 300" is not an entry (r:<place> x,y)`,
		`18 r:c.S2 is listed twice`,
		`19 "w.Q 1,2" is not an entry (r:<place> x,y)`,
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("issues\n%v\nwant\n%v", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// The first entry of a place stands; the bad lines are no entries.
	if o := ownOf(t, bad); o != "r:c.S2 60,700 r:f.t1.IN 60,500 r:w.Y.0 60,400" {
		t.Errorf("own boxes %q", o)
	}
	// An edit leaves such a block as written: rendering it again would
	// drop the bad line without a word.
	out := apply(t, bad, mustOp(t, bad, EditOp{Type: "rename", Node: "f:t1", NewName: "t2"}))
	if ownBlock(out) != ownBlock(bad) {
		t.Errorf("an edit rewrote a block with a bad line:\n%s", out)
	}

	// In the body, the header is not the block.
	inBody := strings.Replace(ownSrc, "  S2 := B\n", "  S2 := B\n  // (* @own-boxes r:w.Y.0 1,1 *)\n", 1)
	inBody = strings.Replace(inBody, ownBlock(ownSrc), "", 1)
	if m := mustGraph(t, inBody); len(m.OwnBoxes) != 0 || len(m.OwnBoxIssues) != 0 {
		t.Errorf("a header in the body was read: %v %v", m.OwnBoxes, m.OwnBoxIssues)
	}
	if m := mustGraph(t, ownSrc); len(m.OwnBoxIssues) != 0 {
		t.Errorf("the canonical block has issues: %v", m.OwnBoxIssues)
	}
}
