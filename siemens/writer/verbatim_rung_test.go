package writer

import (
	"fmt"
	"strings"
	"testing"
)

// A rung kept as Logix text (@logix verbatim) is a hole the S7 target
// cannot fill: the write is refused, naming the rung, never written as the
// empty rung it looks like.
func TestVerbatimRungRefused(t *testing.T) {
	src := `PROGRAM P
VAR x : BOOL; y : BOOL; END_VAR
LD
  RUNG drive (* y follows x *)
    x ( y )
  RUNG keep (* @logix verbatim text: 'OTE(y);', operands: 'y', reason: 'kept' *)
END_LD
END_PROGRAM
`
	out, diags, err := Write(Input{Programs: []Program{{Path: "P.ld", Source: src}}, BlockPrefix: "naut_"})
	all := fmt.Sprint(err, diags)
	if (err == nil && len(diags) == 0) || !strings.Contains(all, "rung keep is kept as Logix text") {
		t.Fatalf("write = %d files, %v %v; want it refused, naming rung keep", len(out.Files), err, diags)
	}
}

// In a library block the program uses, the write is refused too: never an
// S7 block written without the rung. (The library does not compose, so the
// refusal names the block as unknown; naut check names the rung itself.)
func TestVerbatimRungInALibraryRefused(t *testing.T) {
	lib := `FUNCTION_BLOCK Blk
VAR_INPUT Go : BOOL; END_VAR
VAR_OUTPUT Done : BOOL; END_VAR
LD
  RUNG r0 Go ( Done )
  RUNG keep (* @logix verbatim text: 'OTE(Done);', operands: 'Done', reason: 'kept' *)
END_LD
END_FUNCTION_BLOCK
`
	prog := "PROGRAM P\nVAR x : BOOL; y : BOOL; b : Blk; END_VAR\nb(Go := x);\ny := b.Done;\nEND_PROGRAM\n"
	out, diags, err := Write(Input{Programs: []Program{{Path: "P.st", Source: prog, Libs: []string{lib}}}, BlockPrefix: "naut_"})
	if err == nil && len(diags) == 0 {
		t.Fatalf("write = %d files, no error: a block with a verbatim rung was written", len(out.Files))
	}
	if !strings.Contains(fmt.Sprint(err, diags), `"Blk"`) {
		t.Errorf("refused, but not for the block: %v %v", err, diags)
	}
}
