package fbd

import (
	"errors"
	"strings"
	"testing"
)

// orderSrc reads a block's output ahead of the block's call. In dataflow
// order (FBD's own) the call runs first; in source order (a ladder rung) the
// read sees the value from before the call.
const orderSrc = `PROGRAM p
VAR_EXTERNAL x : BOOL; y : BOOL; END_VAR
FBD
  (* @order source *)
  y := t1.Q
  t1 : TP(IN := x, PT := T#1S)
END_FBD
END_PROGRAM`

func callBeforeRead(t *testing.T, stSrc string) bool {
	t.Helper()
	call, read := strings.Index(stSrc, "t1("), strings.Index(stSrc, "y := t1.Q")
	if call < 0 || read < 0 {
		t.Fatalf("no call or no read in:\n%s", stSrc)
	}
	return call < read
}

// Only the ladder entry honours the mark the LD hop writes.
func TestOrderMarkHonouredOnlyForLadderText(t *testing.T) {
	stSrc, err := TranspileLadder(orderSrc)
	if err != nil {
		t.Fatal(err)
	}
	if callBeforeRead(t, stSrc) {
		t.Errorf("ladder text: the call runs before the read, want source order:\n%s", stSrc)
	}
	// Without the mark, the same netlist is ordered by its dataflow, on
	// either entry.
	plain := strings.Replace(orderSrc, "  (* @order source *)\n", "", 1)
	for name, tr := range map[string]func(string) (string, error){"Transpile": Transpile, "TranspileLadder": TranspileLadder} {
		stSrc, err := tr(plain)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !callBeforeRead(t, stSrc) {
			t.Errorf("%s without the mark: the read runs before the call, want dataflow order:\n%s", name, stSrc)
		}
	}
}

// FBD of the user's own may not carry the mark: every plain entry refuses it
// by name, at its line, wherever it sits in the block.
func TestOrderMarkRefusedInUserFBD(t *testing.T) {
	later := strings.Replace(strings.Replace(orderSrc, "  (* @order source *)\n", "", 1),
		"  t1 : TP", "  (* @order source *)\n  t1 : TP", 1)
	for _, tc := range []struct {
		name string
		src  string
		line int
	}{
		{"first line", orderSrc, 4},
		{"a later line", later, 5},
	} {
		entries := map[string]func(string) error{
			"Transpile": func(s string) error { _, err := Transpile(s); return err },
			"Compile":   func(s string) error { _, err := Compile(s); return err },
			"Graph":     func(s string) error { _, err := Graph(s); return err },
		}
		for name, run := range entries {
			err := run(tc.src)
			var pe *ParseError
			if !errors.As(err, &pe) || pe.Line != tc.line || !strings.Contains(pe.Msg, "@order") {
				t.Errorf("%s, %s: got %v, want a ParseError at line %d naming @order", tc.name, name, err, tc.line)
			}
		}
	}
	// The ladder entry honours the mark on the block's first line only.
	if _, err := TranspileLadder(later); err == nil {
		t.Errorf("TranspileLadder took a mark that is not the block's first line")
	}
}
