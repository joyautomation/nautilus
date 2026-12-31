package writer

import (
	"math"
	"testing"
)

// A PID copy's twin test drops what is at zero; a -0.0 is a stored value.
func TestNonZeroKeepsNegativeZero(t *testing.T) {
	if v := nonZero(0.0); v != nil {
		t.Errorf("nonZero(0.0) = %v", v)
	}
	if f, ok := nonZero(math.Copysign(0, -1)).(float64); !ok || !math.Signbit(f) {
		t.Errorf("nonZero(-0.0) = %v", f)
	}
}
