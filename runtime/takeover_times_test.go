//go:build !js

package runtime

import (
	"sync/atomic"
	"testing"
	"time"

	nio "github.com/joyautomation/nautilus/io"
)

// slowInputs is a driver whose inputs are live only once the test says.
// asked says the runtime has asked for them: a takeover first asks in the
// scan that starts its wait for them.
type slowInputs struct {
	*nio.Memory
	live, asked atomic.Bool
}

func (d *slowInputs) InputsReady() bool {
	d.asked.Store(true)
	return d.live.Load()
}

// A takeover reports when this controller was elected (its gate first saw
// the lease) beside when it led, and what it waited for between: here the
// drivers' live inputs, held back 150 ms after the takeover first asked for
// them. The demo's "leading" time ran 0.3-0.6 s past an outside probe's
// "elected" for this reason (naut-lead). Every bound is a time the test
// took itself on the far side of the runtime's own, so a stalled machine
// moves both and no bound needs slack (#1569).
func TestTakeoverReportsElectionAndWaits(t *testing.T) {
	var stbyDrv *slowInputs
	n := 0
	r := newHotRig(t, hotMain, hotMain, func(o *Options) {
		d := &slowInputs{Memory: nio.NewMemory()}
		d.live.Store(true)
		n++
		if n == 2 { // New runs the leader's first
			stbyDrv = d
		}
		o.Driver = d
	})
	r.stream(t, 4)
	stbyDrv.live.Store(false) // the standby's inputs are not live yet
	stbyDrv.asked.Store(false)
	scan := func() (led bool) {
		r.stby.Scan()
		_, led = r.stby.LeadingTerm()
		return led
	}
	r.coord.term.Store(4)
	r.coord.lead.Store(true)
	elected := time.Now()
	// The wait for the inputs starts inside the scan that first asks for
	// them, so between asking and waiting.
	var asking, waiting time.Time
	for deadline := elected.Add(5 * time.Second); !stbyDrv.asked.Load(); {
		asking = time.Now()
		if scan() {
			t.Fatal("took over before its inputs were live")
		}
		waiting = time.Now()
		if waiting.After(deadline) {
			t.Fatal("never asked for its inputs")
		}
	}
	for time.Since(waiting) < 150*time.Millisecond {
		if scan() { // the edge waits: no takeover yet
			t.Fatal("took over before its inputs were live")
		}
		time.Sleep(10 * time.Millisecond)
	}
	held := time.Since(waiting)
	stbyDrv.live.Store(true)
	for deadline := time.Now().Add(5 * time.Second); !scan(); {
		if time.Now().After(deadline) {
			t.Fatal("never took over")
		}
		time.Sleep(time.Millisecond)
	}
	most := time.Since(asking)
	rep := r.stby.LastTakeover()
	if rep.ElectedAt.Before(elected) || rep.ElectedAt.After(waiting) {
		t.Errorf("ElectedAt %v, want from the lease (%v) to the first wait (%v)", rep.ElectedAt, elected, waiting)
	}
	if w := rep.Waits.Inputs; w < held || w > most {
		t.Errorf("waited %v for live inputs, want %v (how long they were held back) to %v", w, held, most)
	}
	if got := rep.LedAt.Sub(rep.ElectedAt); got < rep.Waits.Inputs {
		t.Errorf("elected to leading %v, shorter than the inputs wait %v", got, rep.Waits.Inputs)
	}
	if w := rep.Waits.Prepare; w > waiting.Sub(elected) {
		t.Errorf("prepared for %v, want at most %v: only the inputs held this edge", w, waiting.Sub(elected))
	}
	if w := rep.Waits.Log; w != 0 {
		t.Errorf("waited %v for the log, want 0: there is none here", w)
	}
}

// edgeTimes.report: the waits from the noted times, each at least 0, one
// still open at the takeover ending there, and nothing without an edge.
func TestEdgeTimesReport(t *testing.T) {
	at := time.Unix(1000, 0)
	ms := func(n int) time.Time { return at.Add(time.Duration(n) * time.Millisecond) }
	led := ms(900)
	for _, c := range []struct {
		name string
		e    edgeTimes
		want TakeoverWaits
	}{
		{"in order", edgeTimes{at: at, stored: ms(100), inputs: ms(600), synced: ms(700)}, TakeoverWaits{Prepare: 100 * time.Millisecond, Inputs: 500 * time.Millisecond, Log: 100 * time.Millisecond}},
		{"log caught up first", edgeTimes{at: at, stored: ms(100), inputs: ms(600), synced: ms(50)}, TakeoverWaits{Prepare: 100 * time.Millisecond, Inputs: 500 * time.Millisecond}},
		{"inputs noted before the store", edgeTimes{at: at, stored: ms(300), inputs: ms(200), synced: ms(300)}, TakeoverWaits{Prepare: 300 * time.Millisecond}},
		{"still open at the takeover", edgeTimes{at: at, stored: ms(100)}, TakeoverWaits{Prepare: 100 * time.Millisecond, Inputs: 800 * time.Millisecond}},
	} {
		got, w := c.e.report(led)
		if !got.Equal(at) || w != c.want {
			t.Errorf("%s: elected %v waits %+v, want %v %+v", c.name, got, w, at, c.want)
		}
		if w.Prepare < 0 || w.Inputs < 0 || w.Log < 0 {
			t.Errorf("%s: a negative wait %+v", c.name, w)
		}
	}
	if got, w := (edgeTimes{}).report(led); !got.IsZero() || w != (TakeoverWaits{}) {
		t.Errorf("no edge: %v %+v", got, w)
	}
}
