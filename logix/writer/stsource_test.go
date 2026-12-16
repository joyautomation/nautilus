package writer

import (
	"fmt"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/st"
)

const stHead = "PROGRAM P\nVAR\n  a : DINT; b : DINT; c : DINT; f : BOOL; r : REAL; q : REAL;\nEND_VAR\n"

func wrapST(body string) string { return stHead + body + "\nEND_PROGRAM\n" }

// Every comment of the source comes out once, or stays home by rule:
// before the first statement and after the last, inside IF, CASE and FOR,
// before ELSE and END_IF, in the middle of a statement the writer
// rewrites, and in a routine of nothing else (ruling 3).
func TestSTCommentsAreNotLost(t *testing.T) {
	cases := []struct{ name, body string }{
		{"before the first", "// first\nb := 1;"},
		{"after the last", "b := 1;\n// last"},
		{"comments only", "// one\n(* two *)\n/* three */"},
		{"inside IF and before ELSE and END_IF", "IF f THEN\n  // in then\n  b := 1;\n  // end of then\nELSE\n  // in else\n  b := 2;\n  // end of else\nEND_IF;"},
		{"inside CASE", "CASE a OF\n  // in the case\n  1: b := 1; // after one\n  2: b := 2;\nELSE\n  // else\n  b := 3;\nEND_CASE;"},
		{"inside FOR and WHILE", "FOR a := 1 TO 3 DO\n  // loop\n  b := b + 1;\nEND_FOR;\nWHILE b < 9 DO\n  // wh\n  b := b + 1;\nEND_WHILE;"},
		{"middle of a rewritten statement", "f := TRUE (* mid *) AND (* mid2 *) f; // end"},
		{"middle of a header", "IF (* in the head *) f THEN b := 1; END_IF;"},
		{"rewritten block with comments in it", "IF f THEN\n  // c1\n  f := TRUE; // c2\n  // c3\nEND_IF; // c4"},
		{"after a rewritten statement", "r := DINT_TO_REAL(a) / 2; // note"},
		{"nested block comment", "b := 1; (* a (* inner *) b *)\nb := 2;"},
		{"several on a line", "b := 1; /* x */ /* y */ b := 2; // z"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			src := wrapST(c.body)
			prog, err := st.Parse(src)
			if err != nil {
				t.Fatal(err)
			}
			x := newSTSource(src, prog)
			want := len(x.coms)
			if want == 0 {
				t.Fatal("no comments found in the body")
			}
			doc, diags, err := WriteST(src, Options{Controller: "C"})
			if err != nil || len(diags) > 0 {
				t.Fatalf("%v %v", err, diags)
			}
			text := string(doc)
			// Count words the comments carry: each marker once.
			for _, m := range []string{"first", "last", "one", "two", "three", "in then", "end of then", "in else", "end of else", "in the case", "after one", "else", "loop", "wh", "mid", "mid2", "in the head", "c1", "c2", "c3", "c4", "note", "nested", "x", "y", "z"} {
				for _, f := range []string{"// " + m, "(* " + m + " *)", "/* " + m + " */"} {
					if strings.Contains(c.body, f) && strings.Count(text, f) != 1 {
						t.Errorf("%q: %d times in the written routine, want 1:\n%s", f, strings.Count(text, f), routineText(t, doc))
					}
				}
			}
		})
	}
}

// routineText is the written routine's lines.
func routineText(t *testing.T, doc []byte) string {
	t.Helper()
	i := strings.Index(string(doc), "<STContent>")
	j := strings.Index(string(doc), "</STContent>")
	if i < 0 || j < 0 {
		return string(doc)
	}
	return string(doc)[i:j]
}

// @allow and @logix comments (ours) never go to the controller, whether
// the routine goes out whole or statement by statement; the user's own
// words beside them stay home with them.
func TestSTPragmaCommentsStayHome(t *testing.T) {
	for _, body := range []string{
		"// @allow logix/limit reason: here\nb := 1; // keep this",
		"// @allow logix/limit\nf := TRUE;\nb := 1; // kept",
		"b := 1; (* @allow logix/limit with my own words *)",
	} {
		doc, diags, err := WriteST(wrapST(body), Options{Controller: "C"})
		if err != nil || len(diags) > 0 {
			t.Fatalf("%v %v", err, diags)
		}
		if got := routineText(t, doc); strings.Contains(got, "@allow") || strings.Contains(got, "@logix") || strings.Contains(got, "my own words") {
			t.Errorf("a pragma comment went to the controller:\n%s", got)
		}
	}
}

// A comment that is a pragma only in part: the rest stays home.
func TestSTPragmaFormsAreOurs(t *testing.T) {
	for text, want := range map[string]bool{
		"// @allow logix/x": true, "(* @allow logix/x *)": true, "/* @logix verbatim */": true, "//@logix": true,
		"// allow this": false, "// see @allow": false, "(* Imported from the Logix ST routine by `naut logix import` *)": true,
	} {
		if isPragma(text) != want {
			t.Errorf("isPragma(%q) = %v", text, !want)
		}
	}
}

// Nested block comments stay block comments with their inner delimiters broken up; the others as written; a `]]>`
// cannot end the CDATA.
func TestSTCommentForms(t *testing.T) {
	if got := sendable("(* a (* b *) c *)"); got != "(* a ( * b * ) c *)" {
		t.Errorf("nested = %q", got)
	}
	if got := sendable("(* one\n   two (* x *)\n*)"); got != "(* one\n   two ( * x * )\n*)" {
		t.Errorf("nested, several lines = %q", got)
	}
	for _, c := range []string{"(* plain *)", "/* plain */", "// plain", "(* two\nlines *)", "// Füllstand ≥ 80, 温度"} {
		if sendable(c) != c {
			t.Errorf("%q changed to %q", c, sendable(c))
		}
	}
	doc, diags, err := WriteST(wrapST("b := 1; // a ]]> b\nf := TRUE; (* ]]> *)"), Options{Controller: "C"})
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	if !strings.Contains(string(doc), "]]]]><![CDATA[>") {
		t.Errorf("a ]]> in a comment is not split:\n%s", routineText(t, doc))
	}
	// A string with a comment opener in it is not a comment.
	prog, _ := st.Parse("PROGRAM P\nVAR\n  s : STRING;\nEND_VAR\ns := '(* no *) // no';\nEND_PROGRAM\n")
	if x := newSTSource("PROGRAM P\nVAR\n  s : STRING;\nEND_VAR\ns := '(* no *) // no';\nEND_PROGRAM\n", prog); len(x.coms) != 0 {
		t.Errorf("a string was read as a comment: %v", x.coms)
	}
}

// opRankSame: one test per pair of operators (ruling 1). The pair is left
// bare only where Logix's documented order ranks it as nautilus does.
func TestSTOperatorPairs(t *testing.T) {
	ops := []string{"OR", "XOR", "AND", "=", "<>", "<", "<=", ">", ">=", "+", "-", "*", "/", "MOD"}
	rank := map[string]int{"OR": 1, "XOR": 2, "AND": 3, "=": 4, "<>": 4, "<": 5, "<=": 5, ">": 5, ">=": 5, "+": 6, "-": 6, "*": 7, "/": 7}
	cmp := map[string]bool{"=": true, "<>": true, "<": true, "<=": true, ">": true, ">=": true}
	for _, parent := range ops {
		for _, child := range ops {
			for _, left := range []bool{true, false} {
				name := fmt.Sprintf("%s under %s left=%v", child, parent, left)
				t.Run(name, func(t *testing.T) {
					got := opRankSame(parent, child, left)
					var want bool
					switch {
					case parent == "MOD" || child == "MOD":
						want = false
					case rank[child] > rank[parent]:
						want = true // tighter in the manual and in nautilus alike
					case rank[child] == rank[parent] && left && !cmp[parent]:
						want = true // one class, left to right
					}
					// Where nautilus puts both comparison rows on one level
					// the bare form is still tighter than a logical or
					// arithmetic neighbour, never beside a comparison.
					if cmp[parent] && cmp[child] {
						want = false
					}
					if got != want {
						t.Errorf("opRankSame = %v, want %v", got, want)
					}
				})
			}
		}
	}
}

// parenSafe on source: a bare unary operand beside a binary operator, a
// bare MOD, and a bare chain of comparisons keep the tree's parentheses.
func TestSTParenSafe(t *testing.T) {
	for body, want := range map[string]bool{
		"b := a + 1;":                true,
		"b := a * 2 + 1;":            true,
		"b := (a + 1) * 2;":          true,
		"b := a - 1 - 2;":            true,
		"f := a > 1 AND a < 9;":      true,
		"f := a > 1 OR a < 9 AND f;": true,
		"b := a MOD 3 + 1;":          false,
		"b := a + 1 MOD 3;":          false,
		"f := a = 1 = f;":            false,
		"f := a < 1 = f;":            false,
		"f := NOT f AND f;":          false,
		"f := f AND NOT f;":          false,
		"b := -a * 2;":               false,
		"f := NOT (f AND f);":        true,
		"b := -a;":                   true,
		"b := a - (1 - 2);":          true,
	} {
		prog, err := st.Parse(wrapST(body))
		if err != nil {
			t.Fatalf("%s: %v", body, err)
		}
		if got := parenSafe(prog.Statements[0]); got != want {
			t.Errorf("%s: parenSafe = %v, want %v", body, got, want)
		}
	}
}

// The source text only goes where the tokens agree: a statement the writer
// rewrites keeps the tree's text, parenthesised, and its comments.
func TestSTWrittenOrRewritten(t *testing.T) {
	doc, diags, err := WriteST(wrapST("b := a + 1; // kept\nb := a MOD 3 + 1; // rewritten\nf := TRUE;"), Options{Controller: "C"})
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	got := routineText(t, doc)
	for _, want := range []string{"b := a + 1; // kept", "b := ((a MOD 3) + 1); // rewritten", "f := 1;"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}
