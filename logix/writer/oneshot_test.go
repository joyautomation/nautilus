package writer

import (
	"strings"
	"testing"
)

// ( P q ) ( st ) folds back to OSR(st,q) only where the rung's header names
// st for that instruction; anything else is the two coils it shows, which
// the writer refuses as an edge coil beside another (logix/coil-edge),
// never folded on a guess.
func TestCarriedOneShotFoldsOnlyWhereNamed(t *testing.T) {
	prog := func(rung string) string {
		return "PROGRAM P\nVAR\n  X : BOOL; Q : BOOL; S : BOOL; T : BOOL; N : DINT;\nEND_VAR\nLD\n" + rung + "\nEND_LD\nEND_PROGRAM\n"
	}
	for _, c := range []struct{ name, rung, want string }{
		{"rising", "RUNG r (* @logix OSR S *)\n  X ( P Q ) ( S )", "XIC(X)OSR(S,Q);"},
		{"falling", "RUNG r (* @logix OSF S *)\n  X ( N Q ) ( S )", "XIC(X)OSF(S,Q);"},
		{"beside a LIMIT, words after both", "RUNG r (* band @logix LIMIT 8ad1c0c0 @logix OSR S pulse *)\n  X ( P Q ) ( S )", "XIC(X)OSR(S,Q);"},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, diags, err := Write(prog(c.rung), Options{Controller: "C"})
			if err != nil || len(diags) > 0 {
				t.Fatalf("%v %v", err, diags)
			}
			doc := string(out)
			if !strings.Contains(doc, "<![CDATA["+c.want+"]]>") {
				t.Errorf("want %s in\n%s", c.want, doc)
			}
			if strings.Contains(doc, "@logix") || strings.Contains(doc, "rt_") || strings.Contains(doc, "ft_") {
				t.Errorf("a marker or a generated one-shot tag reached the controller:\n%s", doc)
			}
			if strings.Contains(c.rung, "band") && !strings.Contains(doc, "<![CDATA[band pulse]]>") {
				t.Errorf("want the person's words as the rung comment:\n%s", doc)
			}
			if _, problems, err := RoundTrip(prog(c.rung), Options{Controller: "C"}); err != nil || len(problems) > 0 {
				t.Errorf("round trip: %v %v", err, problems)
			}
		})
	}
	for _, c := range []struct{ name, rung string }{
		{"no marker", "RUNG r\n  X ( P Q ) ( S )"},
		{"another storage named", "RUNG r (* @logix OSR T *)\n  X ( P Q ) ( S )"},
		{"the other instruction named", "RUNG r (* @logix OSF S *)\n  X ( P Q ) ( S )"},
		{"a set coil on it", "RUNG r (* @logix OSR S *)\n  X ( P Q ) ( S S )"},
		{"a third coil", "RUNG r (* @logix OSR S *)\n  X ( P Q ) ( S ) ( T )"},
	} {
		t.Run(c.name, func(t *testing.T) {
			diags, err := Check(prog(c.rung))
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, d := range diags {
				found = found || d.Rule == ruleCoilEdge
			}
			if !found {
				t.Errorf("want the edge-coil refusal, got %v", diags)
			}
		})
	}
}
