package runtime

import (
	"testing"

	nio "github.com/joyautomation/nautilus/io"
)

func TestCoveringRefusal(t *testing.T) {
	members := []string{"Pump.Span", "Tank[2].Lvl"}
	for path, want := range map[string]string{
		"Pump.Span": "Pump.Span", "pump.SPAN": "Pump.Span", "Pump.Span.Hi": "Pump.Span", "Pump.Span[0]": "Pump.Span",
		"Tank[2].Lvl": "Tank[2].Lvl", "Tank[2].Lvl.X": "Tank[2].Lvl",
		"Pump.SpanX": "", "Pump": "", "Pump.Raw": "", "Tank[2]": "", "Tank[20].Lvl": "",
	} {
		if got, ok := CoveringRefusal(members, path); got != want || ok != (want != "") {
			t.Errorf("CoveringRefusal(%q) = %q %v, want %q", path, got, ok, want)
		}
	}
}

// The runtime hands on what its driver refuses (io.RefusalReporter) and
// says nothing with a driver that refuses nothing.
func TestRuntimeRefusal(t *testing.T) {
	mem := nio.NewMemory()
	rt, err := New(Options{Program: "PROGRAM Main\nEND_PROGRAM", Driver: mem})
	if err != nil {
		t.Fatal(err)
	}
	if rt.RefusedRevision() != 0 {
		t.Error("nothing refused yet")
	}
	if _, ok := rt.RefusedCovering("Pump.Span"); ok {
		t.Error("covered with nothing refused")
	}
	mem.SetRefused("Pump.Span")
	if addr, ok := rt.RefusedCovering("pump.span.hi"); !ok || addr != "Pump.Span" {
		t.Errorf("RefusedCovering = %q %v", addr, ok)
	}
	if allocs := testing.AllocsPerRun(50, func() {
		mem.SetRefused()
		rt.RefusedCovering("Pump.Span")
	}); allocs > 0 {
		// SetRefused allocates nothing on an empty list either; the point
		// is RefusedCovering's fast path.
		t.Logf("allocs %v", allocs)
	}
}
