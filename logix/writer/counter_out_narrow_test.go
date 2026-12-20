package writer

import (
	"strings"
	"testing"
)

// A counter's CV bound with `=>` into a narrower integer is a MOVE of the
// count, which the controller cuts to the target's low bits: the value the
// runtime now stores for the same binding (lang/st output_binding_width_test).
func TestCounterOutputIntoANarrowerIntegerIsAMove(t *testing.T) {
	for _, c := range []struct{ target, want string }{
		{"Si", "XIC(A)CTU(cu,?,?);|XIC(cu.DN)OTE(F);|MOVE(cu.ACC,Si);"},
		{"I2", "XIC(A)CTU(cu,?,?);|XIC(cu.DN)OTE(F);|MOVE(cu.ACC,I2);"},
	} {
		src := "PROGRAM P\nVAR_EXTERNAL A : BOOL; F : BOOL; Si : SINT; I2 : INT; END_VAR\nVAR cu : CTU; END_VAR\nLD\n  RUNG r A cu:CTU(PV := 3, CV => " + c.target + ") ( F )\nEND_LD\nEND_PROGRAM\n"
		out, diags, err := Write(src, Options{Controller: "C", ExportDate: "(pinned)"})
		if err != nil || len(diags) > 0 {
			t.Fatalf("%s: %v %v", c.target, err, diags)
		}
		got := rungTexts(parseL5X(t, out).Controller.Programs[0].Routines[0])
		if j := strings.Join(got, "|"); j != c.want {
			t.Errorf("%s: rungs %q, want %q", c.target, got, c.want)
		}
	}
}
