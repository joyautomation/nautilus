package hmicheck

import (
	"slices"
	"testing"
)

// The same fault in many panels is said for three, rule by rule: what is left
// over stays under the rule it belongs to, so switching one off leaves the
// other's count.
func TestCapPanelsRuleByRule(t *testing.T) {
	var in []legibleLine
	for range 5 {
		in = append(in, legibleLine{RuleContrast, "c"}, legibleLine{RuleSmallText, "s"})
	}
	got := capPanels(in)
	want := []legibleLine{}
	for _, r := range []struct{ rule, text string }{{RuleContrast, "c"}, {RuleSmallText, "s"}} {
		l := legibleLine{r.rule, r.text}
		want = append(want, l, l, l, legibleLine{r.rule, "and 2 more like these in other panels"})
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %v", got)
	}
}
