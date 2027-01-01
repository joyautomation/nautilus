package host

// The guide's sign of a command that never arrived, as a program reads it:
// the node reports again and has another value than the program's.

import (
	"testing"
	"time"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/sparkplug"
)

// birthSpeed births W6 and PLC1 again, PLC1 reporting sp as its speed
// setpoint, and waits until the host believes the report.
func (h *ageHost) birthSpeed(t *testing.T, sp float64) {
	t.Helper()
	h.bd++
	publishPayload(t, h.edge, "spBv1.0/G/NBIRTH/W6", sparkplug.Payload{
		Timestamp: uint64(time.Now().UnixMilli()),
		Metrics:   []sparkplug.Metric{bdSeq(h.bd), dbl("Well/Level", 4.2)},
	})
	publishPayload(t, h.edge, "spBv1.0/G/DBIRTH/W6/PLC1", sparkplug.Payload{
		Timestamp: uint64(time.Now().UnixMilli()), Seq: 1,
		Metrics: []sparkplug.Metric{boolean("Pump/Run", true), dbl("Pump/SpeedSP", sp)},
	})
	waitForValue(t, h.Driver, "W6_PLC1_Pump_SpeedSP__ReportedGood", func(v any) bool { return v == true })
}

// An expired STOP: the site comes back still running, the program sees it,
// and repeating the STOP sends nothing. Handing over the node's own value of
// a plain tag does go out: the host does not take a plain tag's report for
// what the node holds (the guide says so).
func TestExpiredStopIsSeenAsNotDelivered(t *testing.T) {
	h := startAgeHost(t, "h-age-seen", nil, nil)
	h.die()
	h.birthSpeed(t, 50)
	rt, err := runtime.New(runtime.Options{
		Program: `
PROGRAM Main
VAR_EXTERNAL
	Want, W6_PLC1_Pump_SpeedSP, W6_PLC1_Pump_SpeedSP__Reported : LREAL;
	W6_PLC1_Pump_SpeedSP__ReportedGood, NotDelivered : BOOL;
END_VAR
W6_PLC1_Pump_SpeedSP := Want;
NotDelivered := W6_PLC1_Pump_SpeedSP__ReportedGood AND W6_PLC1_Pump_SpeedSP <> W6_PLC1_Pump_SpeedSP__Reported;
END_PROGRAM
`,
		Driver: h.Driver, Scan: 50 * time.Millisecond,
		Tags: []runtime.TagDef{
			runtime.State("Want", 50.0), runtime.State("NotDelivered", true),
			runtime.Output("W6_PLC1_Pump_SpeedSP", runtime.Init(0.0)),
			{Name: "W6_PLC1_Pump_SpeedSP__Reported", Role: runtime.RoleInput, Comms: true, DriverType: h.InputType("W6_PLC1_Pump_SpeedSP__Reported")},
			{Name: "W6_PLC1_Pump_SpeedSP__ReportedGood", Role: runtime.RoleInput, Comms: true, DriverType: h.InputType("W6_PLC1_Pump_SpeedSP__ReportedGood")},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	expect := func(step string, reported float64, good, notDelivered bool) {
		t.Helper()
		rt.Scan()
		tg := rt.Tags()
		if v, g, n := tg.Real("W6_PLC1_Pump_SpeedSP__Reported"), tg.Bool("W6_PLC1_Pump_SpeedSP__ReportedGood"), tg.Bool("NotDelivered"); v != reported || g != good || n != notDelivered {
			t.Fatalf("%s: the program reads __Reported %v, __ReportedGood %v, not delivered %v; want %v, %v, %v",
				step, v, g, n, reported, good, notDelivered)
		}
	}
	expect("the node runs at 50, as the program wants", 50, true, false)
	h.wantCommands(t, "the node's own 50 of a plain tag goes out", 50)

	h.die()
	rt.Tags().Set("Want", 0.0) // STOP, during the break
	expect("the node is dark", 50, false, false)
	waitQueuedOnW6(t, h.Driver, 1)
	h.clock.advance(11 * time.Second)
	h.wantExpired(t, 1)

	h.birthSpeed(t, 50) // back, still running
	for range 3 {
		expect("back, still at 50", 50, true, true)
	}
	if q := h.Quality()["W6_PLC1_Pump_SpeedSP"]; q != nio.Stale {
		t.Fatalf("the STOP that was never sent reads %v, want Stale: the site has another value", q)
	}
	h.wantCommands(t, "the STOP expired, and repeating it is no command", 50)
	h.wantExpired(t, 1)
}
