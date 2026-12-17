package pragma

import (
	"regexp"
	"strconv"
	"strings"
)

// apart.go: whether two references of one tag name different data. The
// importer asks it of a one-shot's storage bit and every other operand
// naming its tag; the Logix writer asks it of a carried ONS's storage
// bit (@logix ONS), so the two agree on what "named elsewhere" means.

// refStep is one step of a reference after its tag: a member or bit, or an
// element's index.
type refStep struct {
	text  string
	index bool
}

var refStepRe = regexp.MustCompile(`^\s*(?:\.\s*([A-Za-z0-9_]+)|\[([^\[\]]*)\])\s*`)

// refSteps splits a reference (words[1].0) into its tag, lower-cased, and
// steps. ok is false for an expression, or for anything it does not read
// (a nested index, an indirect bit .[i]).
func refSteps(ref string) (base string, steps []refStep, ok bool) {
	ref = strings.ToLower(strings.TrimSpace(ref))
	base = strings.TrimSpace(refBase(ref))
	if !identOnly.MatchString(base) {
		return "", nil, false
	}
	for rest := ref[len(refBase(ref)):]; rest != ""; {
		m := refStepRe.FindStringSubmatch(rest)
		if m == nil {
			return "", nil, false
		}
		steps = append(steps, refStep{m[1] + m[2], m[1] == ""})
		rest = rest[len(m[0]):]
	}
	return base, steps, true
}

// Apart reports whether references a and st are sure to be different data of
// one tag: where they part, two members or bits (flags.1 beside flags.0),
// or two elements whose literal indexes differ (ons[1] beside ons[0]). Not
// so when one holds the other, or past an index that may be st's.
func Apart(a, st string) bool {
	ba, sa, oka := refSteps(a)
	bs, ss, oks := refSteps(st)
	if !oka || !oks || ba != bs {
		return false
	}
	for k := 0; k < len(sa) && k < len(ss); k++ {
		if sa[k].index != ss[k].index {
			return false
		}
		if sa[k].index {
			if literalsDiffer(sa[k].text, ss[k].text) {
				return true
			}
			if sa[k].text != ss[k].text {
				return false
			}
			continue
		}
		x, errx := strconv.Atoi(sa[k].text)
		y, erry := strconv.Atoi(ss[k].text)
		if errx == nil && erry == nil {
			if x != y {
				return true
			}
		} else if sa[k].text != ss[k].text {
			return true
		}
	}
	return false
}

// literalsDiffer: two index lists of one length with, at one position, two
// decimal literals of different value.
func literalsDiffer(a, b string) bool {
	la, lb := strings.Split(a, ","), strings.Split(b, ",")
	if len(la) != len(lb) {
		return false
	}
	for k := range la {
		x, errx := strconv.Atoi(strings.TrimSpace(la[k]))
		y, erry := strconv.Atoi(strings.TrimSpace(lb[k]))
		if errx == nil && erry == nil && x != y {
			return true
		}
	}
	return false
}

// refBase is a reference's tag: flags of flags.0, words of words[1].0.
func refBase(ref string) string {
	if i := strings.IndexAny(ref, ".["); i >= 0 {
		return ref[:i]
	}
	return ref
}
