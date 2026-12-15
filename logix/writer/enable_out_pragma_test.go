package writer

import (
	"strings"
	"testing"
)

// @logix enable-out marks a block's BOOL output named ENO and nothing else.
func TestEnableOutPragmaOnlyOnTheBoolENO(t *testing.T) {
	for _, c := range []struct{ name, decl string }{
		{"a DINT ENO", "(* @logix enable-out: true *)\n  ENO : DINT;"},
		{"another name", "(* @logix enable-out: true *)\n  Done : BOOL;"},
	} {
		t.Run(c.name, func(t *testing.T) {
			lib := "FUNCTION_BLOCK Blk\nVAR_INPUT  K : DINT; END_VAR\nVAR_OUTPUT\n  " + c.decl + "\nEND_VAR\nLD\n  RUNG p ( X )\nEND_LD\nEND_FUNCTION_BLOCK\n"
			src := "PROGRAM P\nVAR_EXTERNAL X : BOOL; END_VAR\nVAR b : Blk; END_VAR\nLD\n  RUNG r b:Blk(K := 1) ( X )\nEND_LD\nEND_PROGRAM\n"
			_, diags, _ := Write(src, Options{Libs: []string{lib}})
			found := false
			for _, d := range diags {
				found = found || strings.Contains(d.Message, "enable-out marks the BOOL VAR_OUTPUT ENO")
			}
			if !found {
				t.Errorf("want enable-out refused, got %v", diags)
			}
		})
	}
}
