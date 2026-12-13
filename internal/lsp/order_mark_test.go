package lsp

import "testing"

// A ladder file's ST view maps back through the FBD hop, read by the ladder
// entry (fbd.TranspileLadderWithLines): the plain FBD entry refuses the
// order mark the hop writes, and the map would be lost.
func TestLadderSTViewHasALineMap(t *testing.T) {
	const src = `PROGRAM Main
VAR_EXTERNAL x : BOOL; y : BOOL; END_VAR
LD
  RUNG r0
    x ( y )
END_LD
END_PROGRAM`
	if m := stViewLineMap("main.ld", src, ""); m == nil {
		t.Fatal("no line map for a ladder file")
	}
}
