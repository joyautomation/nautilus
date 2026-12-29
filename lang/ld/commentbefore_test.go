package ld

import (
	"strings"
	"testing"
)

// A comment before RUNG on its line is refused by everything that reads a
// rung header, never a panic: the line is a header with its comments
// stripped and not as written.
func TestCommentBeforeRung(t *testing.T) {
	const want = "ld: line 6: a comment before RUNG on its line"
	for _, header := range []string{
		"  (* note *) RUNG r",
		"(* note *)RUNG r",
		"\t(* a *) (* b *)\tRUNG r (* c *)",
		"  (* a (* b *) c *) RUNG r",
		"  (* RUNG x *) RUNG r",
		"  /* note */ RUNG r",
		"  (* é *) RUNG",
		"  (* @logix verbatim text: 'OTE(B);', operands: 'B', reason: 'kept' *) RUNG r",
	} {
		src := "PROGRAM p\nVAR A : BOOL; B : BOOL; END_VAR\nLD\n  RUNG first\n    A ( B )\n" + header + "\n    B ( A )\nEND_LD\nEND_PROGRAM"
		if _, err := Transpile(src); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: Transpile = %v, want %q", header, err, want)
		}
		if _, err := Graph(src); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: Graph = %v, want %q", header, err, want)
		}
		// A Logix project's analysis: a kept rung above it is still taken as
		// one, so the comment is what is reported.
		kept := strings.Replace(src, "RUNG first\n    A ( B )", "RUNG first\n    A ( B )\n  RUNG keep (* @logix verbatim text: 'OTE(B);', operands: 'B', reason: 'k' *)", 1)
		out, changed := AnalysisSource(kept)
		if _, err := Transpile(out); !changed || err == nil || !strings.Contains(err.Error(), "ld: line 7: a comment before RUNG") {
			t.Errorf("%q: Transpile(AnalysisSource) = %v (changed %v), want the comment on line 7", header, err, changed)
		}
		// The outline lists the rung at its keyword, by its name.
		r := Rungs(src)
		at := strings.LastIndex(header, "RUNG")
		name, nameCol := "r", at+6
		if strings.HasSuffix(header, "RUNG") {
			name, nameCol = "rung6", 0
		}
		if len(r) != 2 || r[1].Name != name || r[1].Line != 6 || r[1].Col != at+1 || r[1].NameCol != nameCol {
			t.Errorf("%q: Rungs = %+v, want %s at column %d, its name at %d", header, r, name, at+1, nameCol)
		}
	}
}

// A comment before FUNCTION_BLOCK is ordinary source: the diagram and the
// outline read the block's name past it.
func TestCommentBeforeFunctionBlock(t *testing.T) {
	src := "(* a motor *) FUNCTION_BLOCK Motor\nVAR_INPUT A : BOOL; END_VAR\nVAR_OUTPUT B : BOOL; END_VAR\nLD\n  RUNG r\n    A ( B )\nEND_LD\nEND_FUNCTION_BLOCK\n"
	if _, err := Transpile(src); err != nil {
		t.Fatal(err)
	}
	m, err := Graph(src)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Rungs) != 1 || m.Rungs[0].POU != "Motor" {
		t.Errorf("Graph rungs = %+v, want one of Motor", m.Rungs)
	}
	if o := Rungs(src); len(o) != 1 || o[0].POU != "Motor" {
		t.Errorf("Rungs = %+v, want one rung of Motor", o)
	}
}
