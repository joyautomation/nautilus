package runtime

import (
	"strings"
	"testing"
)

// A .fbd program may not carry the `(* @order source *)` mark the LD hop
// writes for itself: it does not load. The same netlist without it does,
// and a ladder program (whose FBD carries the mark) loads and is a peer.
func TestOrderMarkInAnFBDProgramDoesNotLoad(t *testing.T) {
	const fbdSrc = `PROGRAM Main
VAR_EXTERNAL x : BOOL; y : BOOL; END_VAR
FBD
  (* @order source *)
  y := t1.Q
  t1 : TP(IN := x, PT := T#1S)
END_FBD
END_PROGRAM`
	if _, err := Compile(fbdSrc); err == nil || !strings.Contains(err.Error(), "line 4") || !strings.Contains(err.Error(), "@order") {
		t.Fatalf("got %v, want a refusal at line 4 naming @order", err)
	}
	if _, ok := PeerOf(fbdSrc, "main"); ok {
		t.Errorf("PeerOf took an FBD program with the mark")
	}
	if _, err := Compile(strings.Replace(fbdSrc, "  (* @order source *)\n", "", 1)); err != nil {
		t.Fatalf("without the mark: %v", err)
	}

	const ldSrc = `PROGRAM Main
VAR_EXTERNAL x : BOOL; y : BOOL; END_VAR
LD
  RUNG r0
    x t1:TP(PT := T#1S) ( y )
END_LD
END_PROGRAM`
	if _, err := Compile(ldSrc); err != nil {
		t.Fatalf("ladder program: %v", err)
	}
	if _, ok := PeerOf(ldSrc, "main"); !ok {
		t.Errorf("PeerOf refused a ladder program")
	}
}
