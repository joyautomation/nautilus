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
		if out, changed := AnalysisSource(src); changed || out != src {
			t.Errorf("%q: AnalysisSource changed the source:\n%s", header, out)
		}
		Rungs(src) // an editor mid-edit: anything but a panic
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
