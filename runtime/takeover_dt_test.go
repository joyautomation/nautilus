package runtime_test

import (
	"testing"
	"time"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/runtime"
)

// RED-020: a takeover zeroes the scan clock, so the first dt is one scan
// (the target), not the time spent standing by, which would slam every
// integrator in the resource.
func TestFirstDtAfterTakeoverIsOneScan(t *testing.T) {
	coord := &termFlag{}
	coord.lead.Store(true)
	coord.term.Store(1)
	clk := &fakeClock{now: time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)}
	rt, err := runtime.New(runtime.Options{
		Program: `PROGRAM Main
VAR_EXTERNAL Out : DINT; END_VAR
Out := 5;
END_PROGRAM`,
		Driver:      &hangDriver{},
		Outputs:     []string{"Out"},
		Seed:        nio.Values{"Out": int64(0)},
		Scan:        100 * time.Millisecond,
		DtTag:       "Dt",
		Clock:       clk,
		Coordinator: coord,
	})
	if err != nil {
		t.Fatal(err)
	}
	dt := func() float64 {
		t.Helper()
		v, err := rt.Tags().ReadGlobal("Dt")
		if err != nil {
			t.Fatal(err)
		}
		return v.F
	}
	rt.Scan()
	clk.now = clk.now.Add(250 * time.Millisecond)
	rt.Scan()
	if got := dt(); got < 0.249 || got > 0.251 {
		t.Fatalf("a steady scan: dt = %v, want the measured 0.25", got)
	}

	coord.lead.Store(false) // standby for an hour while another replica leads
	rt.Scan()
	clk.now = clk.now.Add(time.Hour)
	coord.term.Store(2)
	coord.lead.Store(true)
	rt.Scan()
	if got := dt(); got < 0.099 || got > 0.101 {
		t.Fatalf("first scan after a takeover: dt = %v, want one scan (0.1), not the hour stood by", got)
	}
}
