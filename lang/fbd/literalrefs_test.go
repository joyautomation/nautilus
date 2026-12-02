package fbd

import (
	"strings"
	"testing"
)

const refsSrc = `PROGRAM Main
VAR_EXTERNAL TempC : REAL; A : BOOL; Q : BOOL; Hot : BOOL; R : BOOL; END_VAR
FBD
  X = OR(A, FALSE, TRUE)
  Q := X
  Y = GT(TempC, 80.0)
  R := Y
  Hot := GT(TempC, 90.0)
END_FBD
  (* @literal-refs
    k:c.Hot.1
    k:w.X.2
    k:w.Y.1
  *)
END_PROGRAM`

// refsOf is the literal-refs list an edited source reads.
func refsOf(t *testing.T, src string) []string {
	t.Helper()
	var out []string
	for id := range mustGraph(t, src).LiteralRefs {
		out = append(out, id)
	}
	sortStrings(out)
	return out
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// The list follows the literals it names through every edit that moves or
// removes one, as the layout's positions do; layout edits leave it alone.
func TestLiteralRefsFollowSemanticOps(t *testing.T) {
	if got := strings.Join(refsOf(t, refsSrc), " "); got != "k:c.Hot.1 k:w.X.2 k:w.Y.1" {
		t.Fatalf("parsed %q", got)
	}
	for _, c := range []struct {
		name string
		op   EditOp
		want string
	}{
		{"rename the wire", EditOp{Type: "rename", Node: "b:w.Y", NewName: "Z"}, "k:c.Hot.1 k:w.X.2 k:w.Z.1"},
		{"delete the wire", EditOp{Type: "deleteNode", Node: "b:w.Y"}, "k:c.Hot.1 k:w.X.2"},
		{"remove an earlier argument", EditOp{Type: "disconnect", To: "b:w.X", ToPin: "IN1"}, "k:c.Hot.1 k:w.X.1 k:w.Y.1"},
		{"disconnect the coil", EditOp{Type: "disconnect", To: "c:Hot"}, "k:w.X.2 k:w.Y.1"},
		{"rewire the literal to a variable", EditOp{Type: "rewire", To: "b:w.Y", ToPin: "IN2", Source: "v:TempC"}, "k:c.Hot.1 k:w.X.2"},
		{"turn one off", EditOp{Type: "literalRef", Node: "k:w.Y.1", Value: "off"}, "k:c.Hot.1 k:w.X.2"},
		{"turn one on", EditOp{Type: "literalRef", Node: "k:w.X.1", Value: "on"}, "k:c.Hot.1 k:w.X.1 k:w.X.2 k:w.Y.1"},
		{"drag a literal", EditOp{Type: "setLayout", Node: "k:w.X.1", X: intp(5), Y: intp(5)}, "k:c.Hot.1 k:w.X.2 k:w.Y.1"},
		{"auto layout", EditOp{Type: "clearLayout"}, "k:c.Hot.1 k:w.X.2 k:w.Y.1"},
	} {
		t.Run(c.name, func(t *testing.T) {
			out := apply(t, refsSrc, mustOp(t, refsSrc, c.op))
			if got := strings.Join(refsOf(t, out), " "); got != c.want {
				t.Errorf("list %q, want %q:\n%s", got, c.want, out)
			}
		})
	}
}

func intp(v int) *int { return &v }

// A layout written to a file with the list goes after it, and the next
// write finds it there (no block moves back and forth).
func TestLayoutGoesAfterTheLiteralRefs(t *testing.T) {
	out := apply(t, refsSrc, mustOp(t, refsSrc, EditOp{Type: "setLayout", Node: "c:Q", X: intp(5), Y: intp(5)}))
	refs, layout := strings.Index(out, "@literal-refs"), strings.Index(out, "@layout")
	if refs < 0 || layout < refs {
		t.Fatalf("layout not after the list:\n%s", out)
	}
	again := apply(t, out, mustOp(t, out, EditOp{Type: "setLayout", Node: "c:R", X: intp(6), Y: intp(6)}))
	if strings.Count(again, "@layout") != 1 || strings.Count(again, "@literal-refs") != 1 || strings.Index(again, "@layout") < strings.Index(again, "@literal-refs") {
		t.Errorf("second layout write:\n%s", again)
	}
}

// literalRef takes a literal and on or off, nothing else.
func TestLiteralRefOpRefusesWhatIsNotALiteral(t *testing.T) {
	for _, op := range []EditOp{
		{Type: "literalRef", Node: "v:TempC", Value: "on"},
		{Type: "literalRef", Node: "k:w.Y.1", Value: "maybe"},
	} {
		if _, err := ApplyEdit(refsSrc, op); err == nil {
			t.Errorf("%+v accepted", op)
		}
	}
}
