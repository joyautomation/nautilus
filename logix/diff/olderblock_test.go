package diff

import "testing"

func stBlock(name string, lines ...string) string {
	body := ""
	for i, l := range lines {
		body += `<Line Number="` + string(rune('0'+i)) + `"><![CDATA[` + l + `]]></Line>`
	}
	return `<AddOnInstructionDefinition Name="` + name + `" Revision="1.0"><Parameters/><Routines><Routine Name="Logic" Type="ST"><STContent>` + body + `</STContent></Routine></Routines></AddOnInstructionDefinition>`
}

func blockVerdict(t *testing.T, up, pr, older string) Item {
	t.Helper()
	piece := Piece{XML: sections{aois: pr}.xml()}
	if older != "" {
		piece.Older = sections{aois: older}.xml()
	}
	r, err := CompareRenders(sections{aois: up}.xml(), []Piece{piece}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	return verdictOf(t, r, "routine", "AOI:A/Logic")
}

// A body the project sends as its own text reads EQUIVALENT-TEXT when the
// upload holds the tree's text of that body (what an older naut sent), and
// CHANGED against any other text; the tree's text of ANOTHER block is no
// excuse.
func TestOlderBlockTextIsEquivalentOnlyToTheSameBlocksTreeText(t *testing.T) {
	own := stBlock("A", "P := N > L;") + stBlock("B", "Q := M > K;")
	tree := stBlock("A", "P := (N > L);") + stBlock("B", "Q := (M > K);")
	for _, c := range []struct {
		name, up string
		want     Verdict
	}{
		{"the older text", stBlock("A", "P := (N > L);") + stBlock("B", "Q := M > K;"), EquivalentText},
		{"another block's older text", stBlock("A", "Q := (M > K);") + stBlock("B", "Q := M > K;"), Changed},
		{"a parenthesis a person moved", stBlock("A", "P := N > (L);") + stBlock("B", "Q := M > K;"), Changed},
		{"another operand", stBlock("A", "P := (N > M);") + stBlock("B", "Q := M > K;"), Changed},
	} {
		if it := blockVerdict(t, c.up, own, tree); it.Verdict != c.want {
			t.Errorf("%s: %s, want %s: %v", c.name, it.Verdict, c.want, it.Details)
		}
	}
	if it := blockVerdict(t, stBlock("A", "P := (N > L);"), stBlock("A", "P := N > L;"), ""); it.Verdict != Changed {
		t.Errorf("no older render: %s, want CHANGED", it.Verdict)
	}
}
