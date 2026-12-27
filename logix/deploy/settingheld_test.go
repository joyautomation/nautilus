package deploy

import (
	"slices"
	"testing"
)

// SettingHeld says "the controller is where the base left it" exactly when
// the plan's settingSince does: serve's watch of the presets and a deploy's
// plan judge a preset by one rule.
func TestSettingHeldIsSettingSince(t *testing.T) {
	vals := []string{"", "1000", "2000", "3000"}
	same := func(a, b string) bool { return a == b }
	for _, sent := range vals {
		for _, rec := range vals {
			b := NewBase()
			if sent != "" {
				b.SentSettings["Line.T.PRE"] = sent
			}
			if rec != "" {
				b.Settings["Line.T.PRE"] = rec
			}
			for _, got := range vals[1:] {
				base, known := b.settingSince("line.t.pre", got, same)
				want := known && base == got
				if held := slices.Contains(b.SettingHeld("line.t.pre"), got); held != want {
					t.Errorf("sent %q, recorded %q, controller %s: held %v, settingSince says unchanged %v", sent, rec, got, held, want)
				}
			}
		}
	}
	if h := (*Base)(nil).SettingHeld("Line.T.PRE"); h != nil {
		t.Errorf("no base holds %v", h)
	}
}
