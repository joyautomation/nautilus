package writer

import (
	"fmt"
	"github.com/joyautomation/nautilus/lang/l5x"
	"strings"
	"testing"
)

// The strict reader of the finished text (stcheck.go) follows Logix's
// rules, not nautilus's.
func TestSTCheckTokens(t *testing.T) {
	for _, c := range []struct {
		text string
		want string // tokens joined by space; "!" when unreadable
	}{
		{"x := (a + 1);", "x := a + 1 ;"},
		{"X := A AND b;", "x := a and b ;"},
		{"x := a & b;", "x := a and b ;"},
		{"x := 1; // a ( b\ny := 2;", "x := 1 ; y := 2 ;"},
		{"(* a (* b *) c := 1;", "c := 1 ;"},      // no nesting: the first *) closes it
		{"(* a (* b *) c *) := 1;", "c * := 1 ;"}, // so what follows the first *) is code
		{"x := 1; (* open", "!"},
		{"/* a */ x := 1;", "x := 1 ;"},
		{"x := a &- b;", "x := a and - b ;"},
		{"x := a @ b;", "!"},
		{"x := a ? b;", "!"},
		{"x := a {b};", "!"},
		{"REGION a\nx := 1;\nEND_REGION", "region a x := 1 ; end_region"}, // more tokens than the tree: it fails the compare
		{"x := 1; // form\x0cfeed", "!"},
		{"x := 1; // \xff\xfe", "!"},
		{"x := 1; // a\x00b", "!"},
		{"Region := 1; // which region", "region := 1 ;"},
		{"x := 'a // b (* c';", "x := 'a // b (* c' ;"},
		{"x := 16#FF + T#5s + 1.5e-3 + 1_000;", "x := 16#ff + t#5s + 1.5e-3 + 1_000 ;"},
		{"FOR i := 1 TO 3 DO x := a[1..2]; END_FOR;", "for i := 1 to 3 do x := a [ 1 .. 2 ] ; end_for ;"},
		{"x := 1; é", "!"},
	} {
		toks, ok := stCheckTokens(c.text)
		got := strings.Join(toks, " ")
		if !ok {
			got = "!"
		}
		if got != c.want {
			t.Errorf("%q read as %q, want %q", c.text, got, c.want)
		}
	}
}

func TestSTCheckSame(t *testing.T) {
	tree := []string{"x := (a + b);"}
	for _, c := range []struct {
		text string
		same bool
	}{
		{"x := a + b; // note", true},
		{"x := (a) + (b);", true},
		{"x := a (* n ( * m * ) k *) + b;", true},
		{"x := a (* n (* m *) k *) + b;", false}, // Logix ends the comment at the first *)
		{"x := a &- b;", false},
		{"x := a - b;", false},
		{"x := a + b;;", false},
		{"x := a + b\n+ c;", false},
		{"x := a + b;\nREGION r", false},
		{"x := a + b;\nEND_REGION", false},
		{"x := a @ + b;", false},
	} {
		if got := stCheckSame([]string{c.text}, tree); got != c.same {
			t.Errorf("%q: same = %v, want %v", c.text, got, c.same)
		}
	}
}

// Every input of the review of #1968, each compared by the check on the
// finished text: what goes out reads as the tree's tokens, and the named
// text is not in it.
func TestSTFinishedTextIsTheTreesTokens(t *testing.T) {
	const vars = "VAR\n  a, b, c, x : DINT;\n  f, g, h : BOOL;\nEND_VAR\n"
	prog := func(body string) string { return "PROGRAM p\n" + vars + body + "\nEND_PROGRAM\n" }
	cases := []struct {
		name string
		src  string
		has  []string
		not  []string
	}{
		// M1: a nested comment turned code off.
		{"nested comment before a statement", prog("(* outer (* inner *) tail *) x := 1;"),
			[]string{"(* outer ( * inner * ) tail *)", "x := 1;"}, []string{"// outer", "// "}},
		{"nested comment inside a statement", prog("x := a (* n (* m *) k *) + b\n  + c;"),
			[]string{"(* n ( * m * ) k *)"}, []string{"// n"}},
		{"nested comment, code after it in an IF", prog("IF f THEN\n  x := 1; (* n (* m *) *) a := 2;\nEND_IF;"),
			[]string{"(* n ( * m * ) *)", "a := 2;"}, []string{"// n"}},
		// M2: text that is no token of a statement.
		{"&- is AND minus in Logix", prog("x := a &- b;"), nil, []string{"&"}},
		{"@ is no token", prog("x := a @ + b;"), nil, []string{"@"}},
		{"a stray & before a statement", prog("& x := 2;\nx := 3;"), nil, []string{"&"}},
		{"REGION", prog("REGION Scale the input\nx := a + 1;\nEND_REGION"), []string{"x := a + 1;"}, []string{"REGION"}},
		{"stray semicolons", prog("x := 1;;\n;\nx := 2 ;"), []string{"x := 1;", "x := 2"}, []string{";;", "\n;\n"}},
		// S1: a dropped pragma comment leaves its neighbours apart.
		{"pragma between THEN and a statement", prog("IF f THEN(* @allow q *)x := 6; END_IF;"), []string{"IF f THEN x := 6; END_IF;"}, []string{"THENx"}},
		{"pragma between AND and a name", prog("f := g AND(* @allow r *)h;"), []string{"f := g AND h;"}, []string{"ANDh"}},
		// A statement that fails the check goes from the tree, its comments
		// in front on lines of their own; the others keep their text.
		{"one bad statement among good ones", prog("x := a + b; // first\nx := a &- b; // keep me\n(* lone *)\nx := 2;   // second"),
			[]string{"x := a + b; // first", "// keep me", "(* lone *)", "x := 2;   // second"}, []string{"&"}},
		// S2: a comment inside a statement written from source goes once.
		{"comment in a statement beside a rewritten one", prog("x := a MOD 3 + 1;\nx := a + (* note *) b;"), nil, nil},
		{"CASE comments beside a rewritten statement", prog("x := a MOD 3 + 1;\nCASE a OF\n  // before first label\n  1: x := 1;\n  2: (* empty arm *)\n  3: x := 3; // three\nELSE\n  x := 4;\nEND_CASE;"), nil, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			lw, err := lowerST(c.src, Options{Tags: map[string]string{"x": "DINT"}})
			if err != nil {
				t.Skipf("refused: %v", err)
			}
			if !stCheckSame(lw.stLines, lw.stTree) {
				t.Errorf("the finished text is not the tree's tokens:\n%s", strings.Join(lw.stLines, "\n"))
			}
			text := strings.Join(lw.stLines, "\n")
			for _, h := range c.has {
				if !strings.Contains(text, h) {
					t.Errorf("missing %q in:\n%s", h, text)
				}
			}
			for _, n := range c.not {
				if strings.Contains(text, n) {
					t.Errorf("%q must not be sent:\n%s", n, text)
				}
			}
		})
	}
	for _, w := range []string{"note", "before first label", "empty arm", "three"} {
		_ = w
	}
	// A comment goes once.
	for _, c := range []struct{ src, word string }{
		{prog("x := a MOD 3 + 1;\nx := a + (* note *) b;"), "note"},
		{prog("x := a MOD 3 + 1;\nCASE a OF\n  // before first label\n  1: x := 1;\n  2: (* empty arm *)\n  3: x := 3; // three\nELSE\n  x := 4;\nEND_CASE;"), "empty arm"},
		{prog("x := a MOD 3 + 1;\nCASE a OF\n  // before first label\n  1: x := 1;\nELSE\n  x := 4;\nEND_CASE;"), "before first label"},
	} {
		lw, err := lowerST(c.src, Options{Tags: map[string]string{"x": "DINT"}})
		if err != nil {
			t.Fatal(err)
		}
		if n := strings.Count(strings.Join(lw.stLines, "\n"), c.word); n != 1 {
			t.Errorf("%q sent %d times:\n%s", c.word, n, strings.Join(lw.stLines, "\n"))
		}
	}
}

// M3: the body is what follows the PROGRAM's declarations, not a search for
// the last END_VAR: a header or a block declared beside the statements is
// never routine text.
func TestSTBodyRangeComesFromTheParser(t *testing.T) {
	for _, c := range []struct {
		name, src string
		not       []string
	}{
		{"file-level constants before an implicit program", "VAR_GLOBAL CONSTANT\n  K : DINT := 3;\nEND_VAR\nPROGRAM p\nx := x + 1;\nEND_PROGRAM\n", []string{"PROGRAM", "END_VAR", "VAR_GLOBAL"}},
		{"a block declared before the statements", "PROGRAM p\nVAR\n  a : DINT;\nEND_VAR\nFUNCTION_BLOCK fb\nVAR\n  q : DINT;\nEND_VAR\nq := q + 1;\nEND_FUNCTION_BLOCK\nx := x + 1;\nEND_PROGRAM\n", []string{"FUNCTION_BLOCK", "q := q", "END_VAR"}},
		{"a block declared between two statements", "PROGRAM p\nVAR\n  a : DINT;\nEND_VAR\na := 1;\nFUNCTION_BLOCK fb\nVAR\n  q : DINT;\nEND_VAR\nq := q + 1;\nEND_FUNCTION_BLOCK\nx := x + 1;\nEND_PROGRAM\n", []string{"FUNCTION_BLOCK", "q := q", "END_VAR"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			lw, err := lowerST(c.src, Options{Tags: map[string]string{"x": "DINT"}})
			if err != nil {
				t.Skipf("refused: %v", err)
			}
			text := strings.Join(lw.stLines, "\n")
			for _, n := range c.not {
				if strings.Contains(text, n) {
					t.Errorf("%q is not routine text:\n%s", n, text)
				}
			}
			if !stCheckSame(lw.stLines, lw.stTree) {
				t.Errorf("not the tree's tokens:\n%s", text)
			}
		})
	}
}

// S5: white space at the end of a line goes as it was.
func TestSTTrailingWhiteSpaceGoesAsWritten(t *testing.T) {
	src := "PROGRAM p\nVAR\n  a, b : DINT;\nEND_VAR\na := 1;  \t\n// note   \nb := 2;   \nEND_PROGRAM\n"
	lw, err := lowerST(src, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"a := 1;  \t", "// note   ", "b := 2;   "} {
		if !strings.Contains(strings.Join(lw.stLines, "\n"), want) {
			t.Errorf("missing %q in %q", want, lw.stLines)
		}
	}
}

// S6: the placement of comments around a statement the writer respells.
func TestSTCommentsKeepTheirPlaceBesideARewrittenStatement(t *testing.T) {
	const vars = "VAR\n  a, b, x : DINT;\n  f : BOOL;\n  r : REAL;\nEND_VAR\n"
	prog := func(body string) string { return "PROGRAM p\n" + vars + body + "\nEND_PROGRAM\n" }
	order := func(t *testing.T, src string, want ...string) {
		t.Helper()
		lw, err := lowerST(src, Options{})
		if err != nil {
			t.Fatal(err)
		}
		text, at := strings.Join(lw.stLines, "\n"), -1
		for _, w := range want {
			i := strings.Index(text, w)
			if i < 0 || i < at {
				t.Fatalf("%q is not after the one before it in:\n%s", w, text)
			}
			at = i
		}
	}
	t.Run("the trailing comments of a rewritten statement stay after it", func(t *testing.T) {
		order(t, prog("IF f THEN\n  x := a MOD 3 + 1;\n  // end of then one\n  // end of then two\nEND_IF;"),
			"((a MOD 3) + 1)", "// end of then one", "// end of then two", "END_IF")
	})
	t.Run("a comment in front of a statement stays in front of it", func(t *testing.T) {
		order(t, prog("x := a MOD 3 + 1;\n// about b\nb := 2;\n// about the next\nx := a MOD 5 + 1;"),
			"((a MOD 3) + 1)", "// about b", "b := 2;", "// about the next", "((a MOD 5) + 1)")
	})
	t.Run("a source with less in it than the tree renders", func(t *testing.T) {
		// r := a is written with the conversion Logix needs; the comment stays.
		lw, err := lowerST(prog("r := a; // widened"), Options{})
		if err != nil {
			t.Fatal(err)
		}
		if !stCheckSame(lw.stLines, lw.stTree) || !strings.Contains(strings.Join(lw.stLines, "\n"), "// widened") {
			t.Errorf("not the tree's tokens, or the comment is lost:\n%s", strings.Join(lw.stLines, "\n"))
		}
	})
}

// S6 (d): a promoted program tag's name on the second line of a block
// comment is still in the comment: the text is read as one piece, so the
// name stays as written and the code around it is renamed.
func TestSTRenameReadsABlockCommentWhole(t *testing.T) {
	o := Options{Controller: "Mini", Program: "Line", Routine: "Calc",
		Tags:        map[string]string{"Line_Shared": "DINT"},
		AllTags:     true,
		ProgramTags: map[string]ProgramTag{"line_shared": {"Line", "Shared"}}}
	src := "PROGRAM Line_Calc\nVAR_EXTERNAL Line_Shared : DINT; END_VAR\n(* counts\n   Line_Shared up *)\nLine_Shared := Line_Shared + 1;\nEND_PROGRAM\n"
	raw, diags, err := WriteST(src, o)
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	text := routineText(t, raw)
	if !strings.Contains(text, "[CDATA[   Line_Shared up *)]]") || strings.Contains(text, "Line_Shared :=") || !strings.Contains(text, "Shared := Shared + 1;") {
		t.Errorf("the rename of a block comment over two lines:\n%s", text)
	}
}

// N1: a long routine is written, every statement and comment in place (a
// 25,000-line routine took 7 s when every comment and statement walked all
// the spans and tokens; now a quarter second). No wall-clock limit: a slow
// runner would miss it, and the size is what the race detector must carry.
func TestSTLongRoutineIsNotQuadratic(t *testing.T) {
	var b strings.Builder
	b.WriteString("PROGRAM p\nVAR\n  a, b, x : DINT;\n  f : BOOL;\nEND_VAR\n")
	for i := 0; i < 5000; i++ {
		fmt.Fprintf(&b, "// step %d\nIF f THEN\n  x := (a + %d); // note\n  b := a MOD 3 + 1;\nEND_IF;\n", i, i)
	}
	b.WriteString("END_PROGRAM\n")
	lw, err := lowerST(b.String(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !stCheckSame(lw.stLines, lw.stTree) {
		t.Error("the long routine's text is not the tree's tokens")
	}
}

// S-2: the last fallback. `s . Line_Shared` is a member whose name is a
// promoted program tag's: the rename would make it `s . Shared`, another
// member, so the check after the rename sends the tree, without comments,
// with a warning that can be silenced.
func TestSTLastFallbackWarnsAndCanBeSilenced(t *testing.T) {
	const decl = "TYPE Pair : STRUCT Line_Shared : DINT; END_STRUCT; END_TYPE\nPROGRAM Line_Calc\nVAR_EXTERNAL Line_Shared : DINT; END_VAR\nVAR s : Pair; END_VAR\n"
	run := func(head string, quiet bool) (text string, warns []string) {
		o := Options{Controller: "Mini", Program: "Line", Routine: "Calc",
			Tags:        map[string]string{"Line_Shared": "DINT"},
			AllTags:     true,
			ProgramTags: map[string]ProgramTag{"line_shared": {"Line", "Shared"}},
			Warn:        func(m string) { warns = append(warns, m) }}
		if quiet {
			o.Quiet = map[string]bool{STSourceRule: true}
		}
		raw, diags, err := WriteST(decl+head+"// bump\ns . Line_Shared := Line_Shared + 1; // same\nEND_PROGRAM\n", o)
		if err != nil || len(diags) > 0 {
			t.Fatalf("%v %v", err, diags)
		}
		return routineText(t, raw), warns
	}
	text, warns := run("", false)
	if strings.Contains(text, "s . Shared") || strings.Contains(text, "// bump") || !strings.Contains(text, "s.Line_Shared := (Shared + 1);") {
		t.Errorf("the tree's text, without comments, with the member kept:\n%s", text)
	}
	if len(warns) != 1 || !strings.Contains(warns[0], "Line/Calc") || !strings.Contains(warns[0], STSourceRule) || !strings.Contains(warns[0], "round the dot") || strings.Contains(warns[0], "cannot hold") {
		t.Errorf("want one logix/st-source warning naming Line/Calc, got %q", warns)
	}
	if _, warns := run("", true); len(warns) != 0 {
		t.Errorf("check.disable does not silence it: %q", warns)
	}
	if _, warns := run("(* @allow logix/st-source: the member is meant *)\n", false); len(warns) != 0 {
		t.Errorf("@allow does not silence it: %q", warns)
	}
}

// MUST-1: REGION leaves no statement behind. A comment in front of a
// REGION goes in front of the region's first statement (or the next one,
// or the end of the routine when nothing follows); none is lost, and the
// routine is written from its own text.
func TestSTCommentsAroundARegionAreAllSent(t *testing.T) {
	const vars = "VAR\n  a, x : DINT;\nEND_VAR\n"
	for name, c := range map[string]struct {
		body  string
		order []string
	}{
		"the report's input": {
			"// Scaling: counts to units\nREGION Scale\n  x := a * 2; // gain\nEND_REGION\n// Limits come from the sheet\nREGION Limit\n  IF x > 100 THEN\n    x := 100;\n  END_IF;\nEND_REGION\n// end of routine",
			[]string{"// Scaling: counts to units", "x := a * 2; // gain", "// Limits come from the sheet", "IF x > 100 THEN", "// end of routine"},
		},
		"an empty region": {
			"// before\nREGION Nothing\nEND_REGION\n// after\nx := 1;",
			[]string{"// before", "// after", "x := 1;"},
		},
		"a routine of one comment and an empty region": {
			"// only this\nREGION Nothing\nEND_REGION",
			[]string{"// only this"},
		},
		"a tag named Region is a statement, not a region": {
			"// which region\nRegion := a + 1; // keep\nx := a + 2; (* and this *)",
			[]string{"// which region", "Region := a + 1; // keep", "x := a + 2; (* and this *)"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			decl := vars
			if strings.Contains(c.body, "Region :=") {
				decl = "VAR\n  Region, a, x : DINT;\nEND_VAR\n"
			}
			var warns []string
			raw, diags, err := WriteST("PROGRAM p\n"+decl+c.body+"\nEND_PROGRAM\n", Options{Warn: func(m string) { warns = append(warns, m) }})
			if err != nil || len(diags) > 0 {
				t.Fatalf("%v %v", err, diags)
			}
			text, at := routineText(t, raw), -1
			for _, w := range c.order {
				i := strings.Index(text, w)
				if i < 0 || i < at {
					t.Fatalf("%q is missing or out of order in:\n%s", w, text)
				}
				at = i
			}
			if n, want := strings.Count(text, "//")+strings.Count(text, "(*"), strings.Count(c.body, "//")+strings.Count(c.body, "(*"); n != want {
				t.Errorf("%d comments out, %d in:\n%s", n, want, text)
			}
			if len(warns) > 0 {
				t.Errorf("the routine should go as its own text, without a warning: %q", warns)
			}
		})
	}
}

// S-4: a byte XML 1.0 cannot hold fails the check, so the tree's text goes
// with the warning, and the L5X reads.
func TestSTUnwritableByteInAComment(t *testing.T) {
	for name, bad := range map[string]string{"form feed": "form\x0cfeed", "invalid UTF-8": "bad \xff\xfe bytes", "NUL": "a\x00b"} {
		t.Run(name, func(t *testing.T) {
			var warns []string
			raw, _, err := WriteST("PROGRAM p\nVAR\n  a : DINT;\nEND_VAR\na := 1; // "+bad+"\nEND_PROGRAM\n", Options{Warn: func(m string) { warns = append(warns, m) }})
			if err != nil {
				t.Fatal(err)
			}
			if _, perr := l5x.Parse(raw); perr != nil {
				t.Errorf("the written file does not read: %v", perr)
			}
			if text := routineText(t, raw); strings.Contains(text, "//") || !strings.Contains(text, "a := 1;") {
				t.Errorf("the tree's text, without the comment:\n%s", text)
			}
			if len(warns) != 1 || !strings.Contains(warns[0], STSourceRule) || !strings.Contains(warns[0], "line 5 holds a character an L5X file cannot hold") || strings.Contains(warns[0], "round the dot") {
				t.Errorf("want one logix/st-source warning naming the character and its line, got %q", warns)
			}
		})
	}
}

// S-5: where each comment goes, in the routine's own text and, with one
// statement respelled, statement by statement. The lines are exact.
func TestSTCommentPlacementTable(t *testing.T) {
	const vars = "VAR\n a, b, x : DINT;\n f : BOOL;\nEND_VAR\n"
	for name, c := range map[string]struct{ x, want string }{
		"own text":               {"a + 1", "// head\nIF f THEN // after then\n  // lead one\n  x := a + 1; // same one\n  // trail one\n  // trail two\nELSE\n  b := 2;\n  // end of else\nEND_IF;\n// between\nx := 3; /* glued */ b := 4;\n// tail one\n(* tail two *)"},
		"statement by statement": {"a MOD 3 + 1", "// head\nIF f THEN\n  // after then\n  // lead one\n  x := ((a MOD 3) + 1); // same one\n  // trail one\n  // trail two\nELSE\n  b := 2;\n  // end of else\nEND_IF;\n// between\nx := 3; /* glued */\nb := 4;\n// tail one\n(* tail two *)"},
	} {
		t.Run(name, func(t *testing.T) {
			body := "// head\nIF f THEN // after then\n  // lead one\n  x := " + c.x + "; // same one\n  // trail one\n  // trail two\nELSE\n  b := 2;\n  // end of else\nEND_IF;\n// between\nx := 3; /* glued */ b := 4;\n// tail one\n(* tail two *)"
			lw, err := lowerST("PROGRAM p\n"+vars+body+"\nEND_PROGRAM\n", Options{})
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(lw.stLines, "\n"); got != c.want {
				t.Errorf("got:\n%s\nwant:\n%s", got, c.want)
			}
		})
	}
}

// S-3: only (* and *) inside a (* *) comment are broken up.
func TestSTDefangBreaksOnlyWhatLogixEndsAt(t *testing.T) {
	for in, want := range map[string]string{
		"(* a (* b *) c *)":         "(* a ( * b * ) c *)",
		"/* see (* the note */":     "/* see (* the note */",
		"(* files in logs/*.csv *)": "(* files in logs/*.csv *)",
		"(* rate in m*/s *)":        "(* rate in m*/s *)",
		"// a (* b *) c":            "// a (* b *) c",
	} {
		if got := defang(in); got != want {
			t.Errorf("defang(%q) = %q, want %q", in, got, want)
		}
	}
}
