package diff

import "testing"

func TestCompareRungText(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want Verdict
	}{
		{"XIC(a)OTE(b);", "XIC(a)OTE(b);", Same},
		{"XIC(a)OTE(b)", "XIC(a)OTE(b);", EquivalentText},
		{"XIC(a) OTE(b);", "XIC(A)OTE(b);", EquivalentText},
		{"XIC(a)OTE(b)OTE(c);", "XIC(a)[OTE(b),OTE(c)];", EquivalentText},
		{"CPT(x,a+b);", "CPT(x,(a + b));", EquivalentText},
		{"XIC(a)OTE(b);", "XIC(a)OTE(c);", Changed},
		{"XIC(a)OTE(b);", "XIO(a)OTE(b);", Changed},
		{"MOV(a,b);", "MOVE(a,b);", Changed},
		{"XIC(a)[OTE(b),OTE(c)];", "XIC(a)[OTE(c),OTE(b)];", Changed},
		{"XIC(a", "XIC(a);", Refused},
	} {
		got, why := CompareRungText(c.a, c.b)
		if got != c.want {
			t.Errorf("%q vs %q: %v %v, want %v", c.a, c.b, got, why, c.want)
		}
	}
}
