package writer

import (
	"fmt"
	"strings"
	"testing"
)

const enGateLib = "FUNCTION_BLOCK Gate\nVAR_INPUT  Open : BOOL; Level : REAL; END_VAR\nVAR_OUTPUT Pass : BOOL; END_VAR\nLD\n  RUNG p Open GT(Level, 1.0) ( Pass )\nEND_LD\nEND_FUNCTION_BLOCK\n"

func enProg(rungs string) string {
	return "PROGRAM P\nVAR_EXTERNAL\n  A : BOOL; B : BOOL; X : BOOL; L : REAL; Y : BOOL; Z : BOOL;\nEND_VAR\nVAR g : Gate; h : Gate; END_VAR\nLD\n" + rungs + "END_LD\nEND_PROGRAM\n"
}

// A rung's en-rung marker names the enable helper of its call after
// another rung, as an import writes it so the helper keeps the export's
// name: in a whole write and in an online edit's rungs alike. The marker
// is a note to the writer and never reaches the controller's rung comment,
// and an edge-rung marker beside it, naming another rung, names the
// rung's edge bits.
func TestEnRungMarkerNamesTheHelper(t *testing.T) {
	for _, c := range []struct {
		name, rungs string
		want        []string
		comment     string
	}{
		{"the marker", "  RUNG r1 (* Fill when ready @logix en-rung start *)\n    A B g:Gate(Level := L) ( Y )\n",
			[]string{"XIC(A)XIC(B)OTE(en_start_g);", "Gate(g,en_start_g,L)XIC(g.Pass)OTE(Y);"}, "Fill when ready"},
		{"no marker", "  RUNG r1 (* Fill when ready *)\n    A B g:Gate(Level := L) ( Y )\n",
			[]string{"XIC(A)XIC(B)OTE(en_r1_g);", "Gate(g,en_r1_g,L)XIC(g.Pass)OTE(Y);"}, "Fill when ready"},
		{"both markers, two rungs", "  RUNG r9 (* @logix edge-rung e1 @logix en-rung s1 *)\n    A +X g:Gate(Level := L) ( Y )\n",
			[]string{"XIC(X)OSR(rt_e1_X,rt_e1_X_Q);", "XIC(A)XIC(rt_e1_X_Q)OTE(en_s1_g);", "Gate(g,en_s1_g,L)XIC(g.Pass)OTE(Y);"}, ""},
	} {
		for _, online := range []bool{false, true} {
			write := Write
			if online {
				write = WriteRungs
			}
			doc, diags, err := write(enProg(c.rungs), Options{Controller: "C", Libs: []string{enGateLib}})
			if err != nil || len(diags) > 0 {
				t.Errorf("%s (online %v): %v %v", c.name, online, err, diags)
				continue
			}
			got := string(doc)
			for _, w := range c.want {
				if !strings.Contains(got, "<![CDATA["+w+"]]>") {
					t.Errorf("%s (online %v): no %s in\n%s", c.name, online, w, got)
				}
			}
			if strings.Contains(got, "@logix") || c.comment != "" && !strings.Contains(got, c.comment) {
				t.Errorf("%s (online %v): want the rung comment %q and no marker:\n%s", c.name, online, c.comment, got)
			}
		}
	}
}

// A marker the writer cannot read as written is refused by name, in a
// whole write and an online edit alike, not taken in part or sent to the
// controller as the rung's comment.
func TestRungMarkerFaultRefused(t *testing.T) {
	for _, c := range []struct{ comment, want string }{
		{"@logix en-rung start @logix en-rung r7", "rung r1's header: it has two @logix en-rung markers; keep one"},
		{"@logix edge-rung e1 @logix edge-rung e2", "rung r1's header: it has two @logix edge-rung markers"},
		{"Fill @logix en-rung", "rung r1's header: its @logix en-rung marker names no rung"},
		{"@logix en-rung 7", "rung r1's header: its @logix en-rung marker names no rung"},
	} {
		for _, online := range []bool{false, true} {
			write := Write
			if online {
				write = WriteRungs
			}
			_, diags, err := write(enProg("  RUNG r1 (* "+c.comment+" *)\n    A +X g:Gate(Level := L) ( Y )\n"), Options{Controller: "C", Libs: []string{enGateLib}})
			if got := fmt.Sprint(diags); err != nil || !strings.Contains(got, c.want) || !strings.Contains(got, "logix/pragma") {
				t.Errorf("%q (online %v): want %q, got %v %v", c.comment, online, c.want, diags, err)
			}
		}
	}
}

// A copied rung keeps its en-rung marker, so two calls of one instance
// would take one helper: refused by name, the diagnostic naming the marker
// to change. Calls of two instances under one marker take two names.
func TestEnRungMarkerClashNamesTheMarker(t *testing.T) {
	copied := "  RUNG r1 (* @logix en-rung start *)\n    A g:Gate(Level := L) ( Y )\n  RUNG r3 (* @logix en-rung start *)\n    B g:Gate(Level := L) ( Z )\n"
	_, diags, err := Write(enProg(copied), Options{Controller: "C", Libs: []string{enGateLib}})
	got := fmt.Sprint(diags)
	if err != nil || !strings.Contains(got, "generated tag en_start_g is already the storage") || !strings.Contains(got, "change or remove the en-rung marker") ||
		!strings.Contains(got, "rung r1's (* @logix en-rung start *) or rung r3's (* @logix en-rung start *)") {
		t.Errorf("want the clash naming both markers, got %v %v", diags, err)
	}
	// a marker naming a rung that calls the same instance
	named := "  RUNG start\n    A g:Gate(Level := L) ( Y )\n  RUNG r3 (* @logix en-rung start *)\n    B g:Gate(Level := L) ( Z )\n"
	_, diags, _ = Write(enProg(named), Options{Controller: "C", Libs: []string{enGateLib}})
	if got := fmt.Sprint(diags); !strings.Contains(got, "generated tag en_start_g is already the storage") || !strings.Contains(got, "rung r3's (* @logix en-rung start *)") || strings.Contains(got, "rung start's (*") {
		t.Errorf("want the clash naming r3's marker alone, got %v", diags)
	}
	two := "  RUNG r1 (* @logix en-rung start *)\n    A g:Gate(Level := L) ( Y )\n  RUNG r3 (* @logix en-rung start *)\n    B h:Gate(Level := L) ( Z )\n"
	doc, diags, err := Write(enProg(two), Options{Controller: "C", Libs: []string{enGateLib}})
	if err != nil || len(diags) > 0 || !strings.Contains(string(doc), "OTE(en_start_g)") || !strings.Contains(string(doc), "OTE(en_start_h)") {
		t.Errorf("two instances: %v %v\n%s", err, diags, doc)
	}
}
