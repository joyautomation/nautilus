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

const blockWarnProg = "PROGRAM P\nVAR b : Blk; END_VAR\nVAR_EXTERNAL X : BOOL; END_VAR\nLD\n  RUNG r b:Blk(K := 3) ( X )\nEND_LD\nEND_PROGRAM\n"

func blockWarnLib(body string) string {
	return "FUNCTION_BLOCK Blk\nVAR_INPUT  K : DINT; END_VAR\nVAR_OUTPUT\n  N : DINT;\nEND_VAR\n" + body + "\nEND_FUNCTION_BLOCK\n"
}

// A block's logix/st-source warning is reported as its other warnings are:
// at no line of the program (Line 0), naming the block and the line of its
// own source; it reaches the program's writer and its check, and an @allow
// in the block's file silences it.
func TestBlockSTSourceWarningIsTheBlocksNotTheProgramsLine(t *testing.T) {
	loud := "// a\x01b\nN := K + 1;"
	var warned []string
	if _, _, err := Write(blockWarnProg, Options{Libs: []string{blockWarnLib(loud)}, Warn: func(m string) { warned = append(warned, m) }}); err != nil {
		t.Fatal(err)
	}
	if len(warned) != 1 || !strings.Contains(warned[0], "block Blk, line ") || !strings.Contains(warned[0], " of its source: routine Blk: line ") {
		t.Fatalf("Write warned %q, want one warning naming the block and its source line", warned)
	}
	_, ws, err := CheckProgramWarnings("p.ld", blockWarnProg, nil, blockWarnLib(loud))
	if err != nil {
		t.Fatal(err)
	}
	if len(ws) != 1 || ws[0].Rule != STSourceRule || ws[0].Line != 0 || !strings.HasPrefix(ws[0].Message, "block Blk, line ") {
		t.Errorf("check warned %+v, want one logix/st-source warning at line 0 naming the block", ws)
	}
	warned = nil
	allowed := "(* @allow logix/st-source: meant *)\n" + loud
	if _, _, err := Write(blockWarnProg, Options{Libs: []string{blockWarnLib(allowed)}, Warn: func(m string) { warned = append(warned, m) }}); err != nil || len(warned) != 0 {
		t.Errorf("an @allow in the block's file left %q (%v)", warned, err)
	}
}

// The body's own text is checked against the tree's again after the renames,
// and the tree's text goes where they differ.
func TestBlockBodyRecheckedAfterTheRenamesFallsBackToTheTree(t *testing.T) {
	var warned []string
	lw := &lowered{opts: Options{Warn: func(m string) { warned = append(warned, m) }}}
	c := &lowered{opts: lw.opts, root: lw, inAOI: true}
	c.opts.Program = "Blk"
	src := "// c\nN := K + 1;\n"
	a := &aoiDef{Name: "Blk", ST: true, Lines: []string{"// c", "N := K + 2;"}, tree: []string{"N := (K + 1);"},
		own: c, ownSrc: src, ownName: "Blk", ownSrcComment: true, ownLine: 1}
	a.recheckBody()
	if strings.Join(a.Lines, "\n") != "N := (K + 1);" || len(warned) != 1 {
		t.Errorf("lines %q, warned %q; want the tree's text and one warning", a.Lines, warned)
	}
	a = &aoiDef{Name: "Blk", ST: true, Lines: []string{"// c", "N := K + 1;"}, tree: []string{"N := (K + 1);"}, own: c, ownSrc: src, ownName: "Blk", ownSrcComment: true, ownLine: 1}
	warned = nil
	a.recheckBody()
	if len(a.Lines) != 2 || len(warned) != 0 {
		t.Errorf("lines %q, warned %q; want the text as written", a.Lines, warned)
	}
}

// Two blocks in one file: the second's body is found by its own name, and
// goes out as it wrote it.
func TestSecondBlockOfAFileKeepsItsOwnText(t *testing.T) {
	first := "FUNCTION_BLOCK Other\nVAR_INPUT  K : DINT; END_VAR\nVAR_OUTPUT\n  N : DINT;\nEND_VAR\nN := K * 2; // first\nEND_FUNCTION_BLOCK\n"
	second := "FUNCTION_BLOCK Blk\nVAR_INPUT  K : DINT; END_VAR\nVAR_OUTPUT\n  N : DINT;\nEND_VAR\n// second's own\nN := K + 1; (* kept *)\nEND_FUNCTION_BLOCK\n"
	f := mustWrite(t, blockWarnProg, Options{Libs: []string{first + "\n" + second}})
	var got string
	for _, a := range f.Controller.AOIs {
		if a.Name == "Blk" {
			got = strings.TrimSpace(a.Routines[0].Text)
		}
	}
	if want := "// second's own\nN := K + 1; (* kept *)"; got != want {
		t.Errorf("block Blk body\n got %q\nwant %q", got, want)
	}
}
