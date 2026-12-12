package writer

import "testing"

// A tag shown in a radix has its data spelled that way, as Studio exports it.
func TestSpellInRadix(t *testing.T) {
	for _, c := range []struct{ dt, radix, in, want string }{
		{"DINT", "Hex", "255", "16#0000_00ff"},
		{"DINT", "Hex", "-1", "16#ffff_ffff"},
		{"INT", "Hex", "255", "16#00ff"},
		{"SINT", "Hex", "15", "16#0f"},
		{"INT", "Octal", "7", "8#000_007"},
		{"DINT", "Binary", "5", "2#0000_0000_0000_0000_0000_0000_0000_0101"},
		{"SINT", "Binary", "5", "2#0000_0101"},
		{"REAL", "Exponential", "1.5", "1.50000000e+000"},
		{"LREAL", "Exponential", "0.1", "1.0000000000000001e-001"},
		{"DINT", "Decimal", "255", "255"},
		{"DINT", "Hex", "16#00ff", "16#0000_00ff"},
		{"DINT", "Hex", "", ""},
	} {
		if got := spellInRadix(c.dt, c.radix, c.in); got != c.want {
			t.Errorf("%s %s %q = %q, want %q", c.dt, c.radix, c.in, got, c.want)
		}
	}
}
