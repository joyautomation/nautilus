package importer

import (
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// Only where the writer would drop it: elsewhere it writes (x * 1.0), so a
// conversion added there would change the controller's text.
func TestIntRealPassLeavesOtherShapes(t *testing.T) {
	sc := &scope{local: map[string]*l5x.Tag{}}
	for name, typ := range map[string]string{"r": "REAL", "x": "REAL", "i": "DINT", "j": "DINT", "k": "DINT", "b": "BOOL"} {
		sc.local[name] = &l5x.Tag{Name: name, DataType: typ}
	}
	rw := &stRewrite{im: &importer{}, sc: sc}
	for _, src := range []string{
		"r := r * r * i;", "r := r + i * k;",
		"r := -i * r;", "r := r - i * j;", "r := (i) * r;", "b := i > 1.5;",
		"r := i / j;", "r := r + 2;",
	} {
		if got := rw.intRealPass(src); got != src {
			t.Errorf("%s became %s", src, got)
		}
	}
	// The scope types them: the writer's shape is rewritten, and left to
	// right binding makes the first two operands a pair.
	for src, want := range map[string]string{
		"r := x - (i * r);": "r := x - (DINT_TO_REAL(i) * r);",
		"r := i * r * r;":   "r := DINT_TO_REAL(i) * r * r;",
		"r := x + i + r;":   "r := x + DINT_TO_REAL(i) + r;",
	} {
		if got := rw.intRealPass(src); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
}
