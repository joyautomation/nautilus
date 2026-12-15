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
	// Without the marker, or with a different one, nothing folds: the edge
	// coil beside the other coils is written as a leg of the output branch,
	// on a generated storage bit, and the named bit stays an ordinary coil.
	for _, c := range []struct{ name, rung, want string }{
		{"no marker", "RUNG r\n  X ( P Q ) ( S )", "XIC(X)[OSR(rt_r_Q,Q) ,OTE(S) ];"},
		{"another storage named", "RUNG r (* @logix OSR T *)\n  X ( P Q ) ( S )", "XIC(X)[OSR(rt_r_Q,Q) ,OTE(S) ];"},
		{"the other instruction named", "RUNG r (* @logix OSF S *)\n  X ( P Q ) ( S )", "XIC(X)[OSR(rt_r_Q,Q) ,OTE(S) ];"},
		{"a set coil on it", "RUNG r (* @logix OSR S *)\n  X ( P Q ) ( S S )", "XIC(X)[OSR(rt_r_Q,Q) ,OTL(S) ];"},
		{"a third coil", "RUNG r (* @logix OSR S *)\n  X ( P Q ) ( S ) ( T )", "XIC(X)[OSR(rt_r_Q,Q) ,OTE(S) ,OTE(T) ];"},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, diags, err := Write(prog(c.rung), Options{Controller: "C"})
			if err != nil || len(diags) > 0 {
				t.Fatalf("%v %v", err, diags)
			}
			if !strings.Contains(string(out), "<![CDATA["+c.want+"]]>") {
				t.Errorf("want %s in\n%s", c.want, out)
			}
		})
	}
}

// A carried one-shot folds back only while its storage bit has no other
// writer in the POU: Logix's OSR reads st, nautilus's edge coil keeps its
// own memory, so a write added since would make the controller run
// something nautilus does not. The writer refuses, naming that write. A
// read, or another bit of the same element, is fine. So is a one-shot whose
// two bits are one (m3): it is no one-shot the import carried.
func TestCarriedOneShotRefusesASecondWriter(t *testing.T) {
	prog := func(rungs string) string {
		return "PROGRAM P\nVAR\n  X : BOOL; B : BOOL; Q : BOOL; Q2 : BOOL; S : BOOL; Y : BOOL; W : DINT; T1 : TON;\nEND_VAR\nLD\n" + rungs + "\nEND_LD\nEND_PROGRAM\n"
	}
	osr := "RUNG r (* @logix OSR S *)\n  X ( P Q ) ( S )\n"
	for _, c := range []struct{ name, rungs, writer string }{
		{"a reset coil", osr + "RUNG r1\n  B ( R S )", "( R S ) on rung r1"},
		{"a plain coil", osr + "RUNG r1\n  B ( S )", "( S ) on rung r1"},
		{"a coil ahead of the one-shot", "RUNG r (* @logix OSR S *)\n  X ( S ) B ( P Q ) ( S )", "( S ) on rung r"},
		{"a second carried one-shot", osr + "RUNG r1 (* @logix OSR S *)\n  B ( P Q2 ) ( S )", "( S ) on rung r"},
		{"the word it is a bit of", "RUNG r (* @logix OSR W.0 *)\n  X ( P Q ) ( W.0 )\nRUNG r1\n  B { W := 0 }", "W := 0"},
		{"a block's output", osr + "RUNG r1\n  B T1:TON(PT := T#1s, Q => S)", "Q => S"},
		{"a rung kept as Logix text", osr + "RUNG r1 (* @logix verbatim text: 'XIC(B)OTU(S);', reason: 'test', operands: 'B, S' *)", "rung r1 (kept as Logix text)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, diags, err := Write(prog(c.rungs), Options{Controller: "C"})
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, d := range diags {
				found = found || d.Rule == ruleCoilEdge && strings.Contains(d.Message, c.writer) && strings.Contains(d.Message, "OSR(")
			}
			if !found {
				t.Errorf("want the edge-coil refusal naming %s, got %v", c.writer, diags)
			}
		})
	}
	for _, c := range []struct{ name, rungs string }{
		{"a contact reads it", osr + "RUNG r1\n  S ( Y )"},
		{"a rung kept as Logix text reads it", osr + "RUNG r1 (* @logix verbatim text: 'XIC(S)OTE(Y);', reason: 'test', operands: 'S, Y' *)"},
		{"another bit of its word", "RUNG r (* @logix OSR W.0 *)\n  X ( P Q ) ( W.0 )\nRUNG r1\n  B ( W.1 )"},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, diags, err := Write(prog(c.rungs), Options{Controller: "C"})
			if err != nil || len(diags) > 0 {
				t.Fatalf("%v %v", err, diags)
			}
			if !strings.Contains(string(out), "OSR(") {
				t.Errorf("want the one-shot folded:\n%s", out)
			}
		})
	}
	// m3: ( P S ) ( S ) is no one-shot: refused as the two coils it is
	diags, err := Check(prog("RUNG r (* @logix OSR S *)\n  X ( P S ) ( S )"))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, d := range diags {
		found = found || d.Rule == ruleCoilEdge && !strings.Contains(d.Message, "OSR(")
	}
	if !found {
		t.Errorf("want the plain edge-coil refusal, got %v", diags)
	}
}

// Generated storage names are one name to Logix whatever the case: two
// edges on one tag spelled in two cases must not each get a bit.
func TestEdgeStorageNamesFoldCase(t *testing.T) {
	for _, rung := range []string{"A [ ( P X ) | ( P x ) ]", "A ( P X ) B ( P x )"} {
		src := "PROGRAM P\nVAR_EXTERNAL A : BOOL; B : BOOL; X : BOOL; END_VAR\nLD\n  RUNG r " + rung + "\nEND_LD\nEND_PROGRAM\n"
		out, diags, err := Write(src, Options{Controller: "C"})
		if err == nil && len(diags) == 0 && strings.Contains(string(out), `Name="rt_r_X"`) && strings.Contains(string(out), `Name="rt_r_x"`) {
			t.Errorf("%s: two storage tags that are one name:\n%s", rung, out)
		}
	}
}
