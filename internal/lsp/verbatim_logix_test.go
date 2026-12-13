//go:build !js

package lsp

import (
	"path/filepath"
	"strings"
	"testing"
)

// A rung kept as Logix text (@logix verbatim), as `naut logix import`
// writes one, in a program and in a block the program composes.
const keptMain = `PROGRAM Main
VAR_EXTERNAL
    Go  : BOOL;
    Out : BOOL;
END_VAR
VAR
    b : Blk;
END_VAR
LD
  RUNG keep (* @logix verbatim text: 'XIC(Go)OTE(Out);', operands: 'Go, Out', reason: 'kept' *)
  RUNG r1 (* run the block *)
    Go b:Blk()
END_LD
END_PROGRAM
`

const keptBlk = `FUNCTION_BLOCK Blk
VAR_INPUT Go : BOOL; END_VAR
VAR_OUTPUT Done : BOOL; END_VAR
VAR Acc : DINT; END_VAR
LD
  RUNG keep (* @logix verbatim text: 'XIC(Go)ADD(Acc,1,Acc);', operands: 'Go, Acc', reason: 'kept' *)
  RUNG r1 (* done *)
    Go ( Done )
END_LD
END_FUNCTION_BLOCK
`

// On a Logix target the editor says what naut check says: the kept rung
// is a warning, and the rest of the file, and the block it composes, are
// analysed around it (an undeclared name after it is still found).
// Elsewhere the rung is an error, a hole nautilus cannot run.
func TestVerbatimRungInTheEditor(t *testing.T) {
	t.Run("logix target", func(t *testing.T) {
		root := writeLogixProject(t, logixManifest+logixTargetSection, map[string]string{"Main.ld": keptMain, "lib/Blk.ld": keptBlk})
		_, diags := startSession(t).openAndDiagnose(filepath.Join(root, "Main.ld"), "nautilus-ld")
		// The program's rung on its line; the block's, as the Logix rules
		// report a block's, on the program's first, naming it.
		var lines []int
		for _, d := range diags {
			if d.Code != "logix/verbatim-rung" || d.Severity != SeverityWarning {
				t.Errorf("got %+v, want only logix/verbatim-rung warnings", d)
			}
			lines = append(lines, d.Range.Start.Line)
		}
		if len(diags) != 2 || lines[0] != 0 || !strings.Contains(diags[0].Message, "block Blk") || lines[1] != 9 {
			t.Fatalf("got %+v, want the block's warning and the program's on line 10", diags)
		}
	})
	t.Run("logix target, the rest analysed", func(t *testing.T) {
		bad := strings.Replace(keptMain, "    Go b:Blk()\n", "    Nope b:Blk()\n", 1)
		root := writeLogixProject(t, logixManifest+logixTargetSection, map[string]string{"Main.ld": bad, "lib/Blk.ld": keptBlk})
		_, diags := startSession(t).openAndDiagnose(filepath.Join(root, "Main.ld"), "nautilus-ld")
		if len(diags) != 1 || diags[0].Severity != SeverityError || diags[0].Range.Start.Line != 10 || !strings.Contains(diags[0].Message, "Nope") {
			t.Fatalf("got %+v, want only the undeclared Nope on line 11", diags)
		}
	})
	t.Run("no logix target", func(t *testing.T) {
		root := writeLogixProject(t, logixManifest, map[string]string{"Main.ld": keptMain, "lib/Blk.ld": keptBlk})
		_, diags := startSession(t).openAndDiagnose(filepath.Join(root, "Main.ld"), "nautilus-ld")
		if len(diags) == 0 || diags[0].Severity != SeverityError || !strings.Contains(diags[0].Message, "Logix text") {
			t.Fatalf("got %+v, want the kept rung an error", diags)
		}
	})
}
