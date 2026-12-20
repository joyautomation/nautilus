package writer

import (
	"strings"
	"testing"
)

// A negated base of a power written as a call, EXPT(x, y), is in
// parentheses on the controller as in the ** form: Logix negates after
// **, so (-2) ** 2 is 4, as nautilus computes it, and -2 ** 2 is -4.
func TestNegativeBaseOfAPowerCall(t *testing.T) {
	for _, c := range []struct{ expr, want string }{
		{"EXPT(REAL#-2, 2.0) + q", "CPT(r,((-2) ** 2.0) + q);"},
		{"EXPT(-q, 2.0) + q", "CPT(r,((-q) ** 2.0) + q);"},
		{"EXPT(q, 2.0) + q", "CPT(r,(q ** 2.0) + q);"},
	} {
		src := "PROGRAM P\nVAR\n  r : REAL;\n  q : REAL;\nEND_VAR\nLD\n  RUNG a\n    { r := " + c.expr + " }\nEND_LD\nEND_PROGRAM\n"
		f := mustWrite(t, src, Options{})
		var got []string
		for _, rg := range f.Controller.Programs[0].Routines[0].Rungs {
			got = append(got, rg.Text)
		}
		if strings.Join(got, "\n") != c.want {
			t.Errorf("%s: written %q, want %q", c.expr, got, c.want)
		}
	}
}
