package report

import "testing"

// Durations, versions and slash dates name no one (#1568); what only looks
// like them is still taken.
func TestDurationsVersionsAndDatesStay(t *testing.T) {
	s := NewScrubber(nil)
	for in, want := range map[string]string{
		"timed out after 30s":        "timed out after 30s",
		"timed out after 250ms":      "timed out after 250ms",
		"timed out after 1h30m":      "timed out after 1h30m",
		"needs v0.23.1 or later":     "needs v0.23.1 or later",
		"failed on 2026/12/01":       "failed on 2026/12/01",
		"timed out after 30sa":       "timed out after <name>",
		"timed out on P30s":          "timed out on <name>",
		"failed on 2026/12/01/plant": "failed on <path>",
		"failed on v1.2.3.4":         "failed on v<addr>",
	} {
		if got := s.Text(in); got != want {
			t.Errorf("Text(%q) = %q, want %q", in, got, want)
		}
	}
}
