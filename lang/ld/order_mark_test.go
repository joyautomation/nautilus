package ld

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/fbd"
)

// ldWithFBDBlock is a ladder file whose function block has an FBD body of
// its own: Transpile passes that block through to the FBD hop as written.
const ldWithFBDBlock = `FUNCTION_BLOCK Pulse
VAR_INPUT x : BOOL; END_VAR
VAR_OUTPUT y : BOOL; END_VAR
VAR t1 : TP; END_VAR
FBD
  (* @order source *)
  y := t1.Q
  t1(IN := x, PT := T#1S)
END_FBD
END_FUNCTION_BLOCK

PROGRAM p
VAR_EXTERNAL a : BOOL; b : BOOL; END_VAR
LD
  RUNG r0
    a p1:Pulse() ( b )
END_LD
END_PROGRAM`

// A hand-written order mark would reach the ladder entry, which honours it,
// and switch the FBD block's dataflow order off: it is refused by name, at
// its line.
func TestOrderMarkWrittenInALadderFileIsRefused(t *testing.T) {
	_, err := Transpile(ldWithFBDBlock)
	if err == nil || !strings.Contains(err.Error(), "ld: line 6:") || !strings.Contains(err.Error(), "@order") {
		t.Fatalf("got %v, want a refusal at line 6 naming @order", err)
	}
	// Without the mark the same file goes through, and its FBD block is
	// ordered by dataflow: the call runs before the read.
	plain := strings.Replace(ldWithFBDBlock, "  (* @order source *)\n", "", 1)
	fbdSrc, err := Transpile(plain)
	if err != nil {
		t.Fatal(err)
	}
	stSrc, err := fbd.TranspileLadder(fbdSrc)
	if err != nil {
		t.Fatal(err)
	}
	body := stSrc[:strings.Index(stSrc, "END_FUNCTION_BLOCK")]
	if strings.Index(body, "t1(") > strings.Index(body, "y := t1.Q") {
		t.Errorf("the FBD block's read runs before its call:\n%s", body)
	}
}
