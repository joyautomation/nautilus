package l5x

import "testing"

// A negative value in Hex, Octal or Binary is its two's-complement pattern at
// the type's width, not a large unsigned number.
func TestScalarValueIsTwosComplementAtTheWidth(t *testing.T) {
	for _, c := range []struct {
		dt, radix, raw string
		want           int64
	}{
		{"SINT", "Hex", "16#fe", -2},
		{"INT", "Hex", "16#ffff", -1},
		{"INT", "Octal", "8#177_777", -1},
		{"DINT", "Hex", "16#ffff_fffe", -2},
		{"DINT", "Binary", "2#1111_1111_1111_1111_1111_1111_1111_1110", -2},
		{"DINT", "Hex", "16#0000_00ff", 255},
		{"SINT", "Hex", "16#7f", 127},
		{"USINT", "Hex", "16#fe", 254},
		{"LINT", "Hex", "16#ffff_ffff_ffff_fffe", -2},
		{"LINT", "Hex", "16#7fff_ffff_ffff_ffff", 9223372036854775807},
		{"DINT", "Decimal", "-2", -2},
	} {
		if got := scalarValue(c.dt, c.radix, c.raw); got != c.want {
			t.Errorf("%s %s %s = %v, want %d", c.dt, c.radix, c.raw, got, c.want)
		}
	}
}
