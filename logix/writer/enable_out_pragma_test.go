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

// A block written by hand with an ENO: its body goes out as written, with
// ENO spelled EnableOut where it is the block's own, and not in a comment,
// a string or a member of that name.
func TestHandWrittenSTBlockKeepsItsTextAndRenamesENO(t *testing.T) {
	lib := "FUNCTION_BLOCK Blk\nVAR_INPUT  K : DINT; END_VAR\nVAR_OUTPUT\n  N : DINT;\n  (* @logix enable-out: true *)\n  ENO : BOOL;\nEND_VAR\n" +
		"// ENO says the count is under K\nN := N + 1; (* ENO again *)\nIF N > K THEN\n  ENO := FALSE;\nEND_IF;\nEND_FUNCTION_BLOCK\n"
	src := "PROGRAM P\nVAR b : Blk; END_VAR\nVAR_EXTERNAL X : BOOL; END_VAR\nLD\n  RUNG r b:Blk(K := 3) ( X )\nEND_LD\nEND_PROGRAM\n"
	f := mustWrite(t, src, Options{Libs: []string{lib}})
	if len(f.Controller.AOIs) != 1 {
		t.Fatalf("AOIs: %+v", f.Controller.AOIs)
	}
	want := "// ENO says the count is under K\nN := N + 1; (* ENO again *)\nIF N > K THEN\n  EnableOut := 0;\nEND_IF;"
	if got := strings.TrimSpace(f.Controller.AOIs[0].Routines[0].Text); got != want {
		t.Errorf("block body\n got %q\nwant %q", got, want)
	}
}

func TestRenameENOIsByToken(t *testing.T) {
	for in, want := range map[string]string{
		"ENO := TRUE;":               "EnableOut := TRUE;",
		"x := eno;":                  "x := EnableOut;",
		"// ENO\nENO := 0;":          "// ENO\nEnableOut := 0;",
		"(* ENO *) y := 'ENO';":      "(* ENO *) y := 'ENO';",
		"y := s.ENO + ENO_2 + XENO;": "y := s.ENO + ENO_2 + XENO;",
	} {
		if got := renameENO(in); got != want {
			t.Errorf("renameENO(%q) = %q, want %q", in, got, want)
		}
	}
}

// A comment inside the importer's `ENO := TRUE;` preset (written by hand: the
// importer puts none there) goes with the preset, and writing the block does
// not panic on the two edits that meet.
func TestCommentInsideTheENOPresetDoesNotBreakTheBody(t *testing.T) {
	for _, preset := range []string{"ENO := (* c *) TRUE;", "ENO (* c *) := TRUE;", "ENO := TRUE; (* c *)", "(* c *) ENO := TRUE;"} {
		t.Run(preset, func(t *testing.T) {
			lib := "FUNCTION_BLOCK Blk\nVAR_INPUT  K : DINT; END_VAR\nVAR_OUTPUT\n  N : DINT;\n  (* @logix enable-out: true *)\n  ENO : BOOL;\nEND_VAR\n" +
				preset + "\nN := K + 1;\nEND_FUNCTION_BLOCK\n"
			src := "PROGRAM P\nVAR b : Blk; END_VAR\nVAR_EXTERNAL X : BOOL; END_VAR\nLD\n  RUNG r b:Blk(K := 3) ( X )\nEND_LD\nEND_PROGRAM\n"
			f := mustWrite(t, src, Options{Libs: []string{lib}})
			got := f.Controller.AOIs[0].Routines[0].Text
			if !strings.Contains(got, "N := K + 1;") && !strings.Contains(got, "N := (K + 1);") || strings.Contains(got, "TRUE") || strings.Contains(got, "ENO") {
				t.Errorf("block body %q: want the count and no preset", got)
			}
		})
	}
}
