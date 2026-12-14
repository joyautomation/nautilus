package diff

import "testing"

// Spacing, case and redundant parentheses are the same expression;
// anything that changes what Logix computes is not.
func TestSameExpr(t *testing.T) {
	same := [][2]string{
		{"VALUE>(HHSP-DB)", "VALUE > HHSP - DB"},
		{"( AI - RAWMIN) * (( HIGHSCL - LOWSCL) / ( RAWMAX - RAWMIN)) + LOWSCL", "((AI - RAWMIN) * ((HIGHSCL - LOWSCL) / (RAWMAX - RAWMIN))) + LOWSCL"},
		{"a+b+c", "(a+b)+c"},
		{"a+b*c", "a+(b*c)"},
		{"Tag.Member[ 2 ] * 2", "tag.member[2]*2"},
		{"ABS( x - y )", "abs(x-y)"},
		{"2**3**2", "2**(3**2)"},
		{"-a + b", "(-a) + b"},
		{"-a**2", "-(a**2)"},
		{"a - -b", "a-(-b)"},
		{"-(a)", "-a"},
		{"a**-b", "a**(-b)"},
	}
	for _, c := range same {
		if !sameExpr(c[0], c[1]) {
			t.Errorf("%q and %q should be the same expression", c[0], c[1])
		}
	}
	differ := [][2]string{
		{"(a-b)-c", "a-(b-c)"},
		{"a-b-c", "a-(b-c)"},
		{"(a+b)*c", "a+b*c"},
		{"2**3**2", "(2**3)**2"},
		{"a+b", "a-b"},
		{"a+b", "a+c"},
		{"VALUE > HSP", "VALUE >= HSP"},
		{"1.0 + a", "1 + a"},
		{"a +", "a + b"},
		{"a $ b", "a $ b"},
		{"-a * b", "-(a * b)"},
		{"-a**2", "(-a)**2"},
		{"NOT a**2", "(NOT a)**2"},
		{"a-b", "a+-b"},
		{"a[1 2]", "a[12]"},
		{`T["x"]`, `t["X"]`},
		{"a[1 2]", "a[1 2]"},
	}
	for _, c := range differ {
		if c[0] == c[1] {
			if sameExpr(c[0], c[1]) {
				t.Errorf("an unparseable %q is never the same", c[0])
			}
			continue
		}
		if sameExpr(c[0], c[1]) {
			t.Errorf("%q and %q must differ", c[0], c[1])
		}
	}
}

// A CMP/CPT operand that differs only in spelling reads EQUIV; one whose
// parentheses change the order of evaluation reads CHANGED.
func TestCompareOperandExpression(t *testing.T) {
	for _, c := range []struct {
		u, p string
		want Verdict
	}{
		{"VALUE>(HHSP-DB)", "VALUE > HHSP - DB", EquivalentText},
		{"(a-b)-c", "a-(b-c)", Changed},
		{"a+b", "a-b", Changed},
		{"a+b", "a+c", Changed},
		{"-a**2", "(-a)**2", Changed},
		{"-a**2", "-(a**2)", EquivalentText},
		{"a - -b", "a-(-b)", EquivalentText},
		{"-(a)", "-a", EquivalentText},
		{"a-b", "a+-b", Changed},
	} {
		var a acc
		compareOperand("CMP", 1, c.u, c.p, "rung 1", &a)
		if a.v != c.want {
			t.Errorf("%q vs %q: %v, want %v", c.u, c.p, a.v, c.want)
		}
	}
}
