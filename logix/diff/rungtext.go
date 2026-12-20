package diff

import "strings"

// CompareRungText compares two rungs' neutral texts by the rules a
// routine's rungs are compared by: SAME, EQUIVALENT-TEXT or CHANGED, with
// what differs. Text either side does not understand is REFUSED. The
// import's self-check (logix/importer) asks it whether a rung it carried
// comes back from the writer as the controller has it; the verdicts of a
// comparison of two documents do not go through it.
func CompareRungText(a, b string) (Verdict, []string) {
	if a == b {
		return Same, nil
	}
	x, okx := parseRung(withSemicolon(a))
	y, oky := parseRung(withSemicolon(b))
	if !okx || !oky {
		return Refused, []string{"text not understood, so not compared: " + clip(a) + " vs " + clip(b)}
	}
	ac := &acc{}
	compareTop(x, y, "rung", ac)
	if len(ac.details) == 0 {
		ac.add(EquivalentText, "the rung differs only in spacing")
	}
	return ac.v, ac.details
}

func withSemicolon(s string) string {
	s = strings.TrimSpace(s)
	if !strings.HasSuffix(s, ";") {
		s += ";"
	}
	return s
}
