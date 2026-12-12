package diff

import (
	"math/big"
	"strconv"
	"strings"
)

// literal is a numeric literal's value and type. Two spellings are
// equivalent only when both are equal: 16#FF and 255 are (both integers
// of 255), 1.0 and 1.0e0 are (both reals of 1), 1 and 1.0 are not (an
// integer and a real are different types in Logix).
type literal struct {
	real bool
	i    *big.Int
	f    float64
}

func (a literal) equal(b literal) bool {
	if a.real != b.real {
		return false
	}
	if a.real {
		return a.f == b.f
	}
	return a.i.Cmp(b.i) == 0
}

// parseLiteral reads a Logix numeric literal: decimal, 2#/8#/16# with
// underscores, or a real with a point and/or exponent. ok is false for
// anything else (a name, a time literal, text).
func parseLiteral(s string) (literal, bool) {
	if s == "" {
		return literal{}, false
	}
	clean := strings.ReplaceAll(s, "_", "")
	if i := strings.IndexByte(clean, '#'); i > 0 {
		base, err := strconv.Atoi(clean[:i])
		if err != nil || (base != 2 && base != 8 && base != 16 && base != 10) {
			return literal{}, false
		}
		n, ok := new(big.Int).SetString(clean[i+1:], base)
		if !ok {
			return literal{}, false
		}
		return literal{i: n}, true
	}
	c := clean[0]
	if c != '.' && (c < '0' || c > '9') {
		return literal{}, false
	}
	if strings.ContainsAny(clean, ".eE") {
		f, err := strconv.ParseFloat(clean, 64)
		if err != nil {
			return literal{}, false
		}
		return literal{real: true, f: f}, true
	}
	n, ok := new(big.Int).SetString(clean, 10)
	if !ok {
		return literal{}, false
	}
	return literal{i: n}, true
}
