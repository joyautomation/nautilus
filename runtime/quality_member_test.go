package runtime

import (
	"slices"
	"testing"

	nio "github.com/joyautomation/nautilus/io"
)

// A member the controller refuses (#1629) is reported Bad under its own
// path. TagQuality reads it for that path and everything under it, names
// compared without regard to case, and nowhere else: not the root, not a
// sibling, not a longer name that merely starts the same.
func TestTagQualityHonoursAMemberEntry(t *testing.T) {
	drv := nio.NewMemory()
	rt, err := New(Options{
		Program: "PROGRAM Main\nEND_PROGRAM",
		Driver:  drv,
		Inputs:  []string{"Pump"},
		Seed:    nio.Values{"Pump": map[string]any{"Span": 0.0, "Raw": 3.0}},
	})
	if err != nil {
		t.Fatal(err)
	}
	rt.Scan()
	drv.SetQuality("Pump.Span", nio.Bad)
	drv.SetQuality("Tank[2].Lvl", nio.NotConnected)
	for path, want := range map[string]nio.Quality{
		"Pump.Span":    nio.Bad,
		"pump.SPAN":    nio.Bad,
		"Pump.Span.Hi": nio.Bad,
		"Pump.Span[0]": nio.Bad,
		"Pump":         nio.Good,
		"Pump.Raw":     nio.Good,
		"Pump.SpanX":   nio.Good,
	} {
		if got := rt.TagQuality(path); got != want {
			t.Errorf("TagQuality(%q) = %v, want %v", path, got, want)
		}
	}
	// The worse of the two: a Stale root under a Bad member reads Bad, and
	// a Bad root still reads Bad wherever the member says nothing.
	drv.SetQuality("Pump", nio.Stale)
	if got := rt.TagQuality("Pump.Span"); got != nio.Bad {
		t.Errorf("Stale root, Bad member: %v, want Bad", got)
	}
	if got := rt.TagQuality("Pump.Raw"); got != nio.Stale {
		t.Errorf("Stale root, member said nothing: %v, want Stale", got)
	}
	if got := rt.UnreadableMembers(); !slices.Equal(got, []string{"Pump.Span", "Tank[2].Lvl"}) {
		t.Errorf("UnreadableMembers = %v", got)
	}
	drv.SetQuality("Pump.Span", nio.Stale) // a member Stale is not "no reading"
	if got := rt.UnreadableMembers(); !slices.Equal(got, []string{"Tank[2].Lvl"}) {
		t.Errorf("UnreadableMembers after Stale = %v", got)
	}
}
