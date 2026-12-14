package pragma

import (
	"fmt"
	"hash/fnv"
	"strings"
)

// A Logix LIMIT(low, test, high) imports as compares: the pair
// GE(test, low) LE(test, high) when both bounds are literals in order, else
// a three-leg branch (logix/importer/data.go, limitInstr). Compares an
// author wrote (GEQ(x,1) LEQ(x,3000)) import to exactly the same text, so
// the writer cannot tell by shape which of the two to give back as LIMIT.
// The importer says so in the rung's header comment:
//
//	RUNG r3 (* @logix LIMIT 1a2b3c4d 0f0f0f0f *)
//
// one hash per LIMIT lowered in the rung, of its (low, test, high) as the
// compares name them. The writer folds a shape back to LIMIT only when its
// hash is listed; a shape the pragma does not name, or one edited since,
// is written as the compares it is.

// LimitMarker is the header-comment text that names the LIMITs a rung
// lowered, "" for none. Each entry is (shape, low, test, high), the shape
// "pair" (GE LE) or "branch" (the three legs), the operands as written in
// the lowered compares. The shape is part of the hash: the pair also sits
// inside the branch's first leg, and must not fold there.
func LimitMarker(triples [][4]string) string {
	if len(triples) == 0 {
		return ""
	}
	seen := map[string]bool{}
	var hs []string
	for _, t := range triples {
		h := LimitSig(t[0], t[1], t[2], t[3])
		if !seen[h] {
			seen[h] = true
			hs = append(hs, h)
		}
	}
	return "@logix LIMIT " + strings.Join(hs, " ")
}

// LimitSig is the hash of one lowered LIMIT, blind to spacing and case.
func LimitSig(shape, low, test, high string) string {
	norm := func(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), "")) }
	h := fnv.New32a()
	fmt.Fprintf(h, "%s|%s|%s|%s", shape, norm(low), norm(test), norm(high))
	return fmt.Sprintf("%08x", h.Sum32())
}

// LimitSet reads the LIMIT hashes a rung header comment names.
func LimitSet(comment string) map[string]bool {
	i := strings.Index(comment, "@logix LIMIT")
	if i < 0 {
		return nil
	}
	set := map[string]bool{}
	for _, f := range strings.Fields(comment[i+len("@logix LIMIT"):]) {
		if len(f) != 8 {
			break
		}
		set[f] = true
	}
	return set
}

// StripLimit is a header comment without its LIMIT marker: the marker
// is a note to the writer, not rung documentation, so it never reaches the
// controller.
func StripLimit(comment string) string {
	i := strings.Index(comment, "@logix LIMIT")
	if i < 0 {
		return comment
	}
	rest := strings.Fields(comment[i+len("@logix LIMIT"):])
	for len(rest) > 0 && len(rest[0]) == 8 {
		rest = rest[1:]
	}
	return strings.TrimSpace(strings.TrimSpace(comment[:i]) + " " + strings.Join(rest, " "))
}
