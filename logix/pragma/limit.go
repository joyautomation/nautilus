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
// inside the branch's first leg, and must not fold there. A hash is listed
// once per LIMIT, so a LIMIT and an authored pair with the same operands in
// one rung fold once.
func LimitMarker(entries [][4]string) string {
	if len(entries) == 0 {
		return ""
	}
	hs := make([]string, len(entries))
	for i, t := range entries {
		hs[i] = LimitSig(t[0], t[1], t[2], t[3])
	}
	return markerWord + " " + strings.Join(hs, " ")
}

const markerWord = "@logix LIMIT"

// LimitSig is the hash of one lowered LIMIT, blind to spacing and case:
// eight lower-case hex digits.
func LimitSig(shape, low, test, high string) string {
	norm := func(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), "")) }
	h := fnv.New32a()
	fmt.Fprintf(h, "%s|%s|%s|%s", shape, norm(low), norm(test), norm(high))
	return fmt.Sprintf("%08x", h.Sum32())
}

func isHash(s string) bool {
	if len(s) != 8 {
		return false
	}
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}

// marker finds the LIMIT marker in a header comment: where it starts, the
// hashes it lists, and the words after them.
func marker(comment string) (at int, hashes []string, rest []string, ok bool) {
	at = strings.Index(comment, markerWord)
	if at < 0 {
		return 0, nil, nil, false
	}
	words := strings.Fields(comment[at+len(markerWord):])
	for len(words) > 0 && isHash(words[0]) {
		hashes = append(hashes, words[0])
		words = words[1:]
	}
	return at, hashes, words, true
}

// LimitHashes reads the LIMIT hashes a rung header comment lists, one per
// LIMIT, repeats kept.
func LimitHashes(comment string) []string {
	_, hs, _, _ := marker(comment)
	return hs
}

// StripLimit is a header comment without its LIMIT marker: the marker
// is a note to the writer, not rung documentation, so it never reaches the
// controller. Words a person put after it stay.
func StripLimit(comment string) string {
	at, _, rest, ok := marker(comment)
	if !ok {
		return comment
	}
	return strings.TrimSpace(strings.TrimSpace(comment[:at]) + " " + strings.Join(rest, " "))
}
