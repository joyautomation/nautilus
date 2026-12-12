package runtime

import "testing"

// A whole number under a REAL prefix is a real: REAL#7 / REAL#2 is 3.5, as
// 7.0 / 2.0 is (it divided as integers, 3).
func TestTypedRealLiteralOfAWholeNumberIsReal(t *testing.T) {
	for _, c := range []struct {
		body string
		want float64
	}{
		{"q := REAL#7 / REAL#2;", 3.5},
		{"q := LREAL#7 / LREAL#2;", 3.5},
		{"q := REAL#7 / 2;", 3.5},
		{"q := 7.0 / 2.0;", 3.5},
		{"q := REAL#-7 / REAL#2;", -3.5},
	} {
		r, err := New(Options{Program: "PROGRAM Main VAR_EXTERNAL q : REAL; END_VAR " + c.body + " END_PROGRAM", Seed: map[string]any{"q": 0.0}})
		if err != nil {
			t.Fatalf("%s: %v", c.body, err)
		}
		r.Scan()
		v, _ := r.Tags().ReadGlobal("q")
		if v.F != c.want {
			t.Errorf("%s = %v, want %v", c.body, v.F, c.want)
		}
	}
}
