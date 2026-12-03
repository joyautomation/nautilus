//go:build !js

package runtime

import (
	"sync/atomic"
	"testing"
	"time"

	nio "github.com/joyautomation/nautilus/io"
)

// slowInputs is a driver whose inputs are live only once the test says.
type slowInputs struct {
	*nio.Memory
	live atomic.Bool
}

func (d *slowInputs) InputsReady() bool { return d.live.Load() }

// A takeover reports when this controller was elected (its gate first saw
// the lease) beside when it led, and what it waited for between: here the
// drivers' live inputs, held back about 150 ms after the election. The
// demo's "leading" time ran 0.3-0.6 s past an outside probe's "elected"
// for this reason (naut-lead).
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
	r.coord.term.Store(4)
	r.coord.lead.Store(true)
	elected := time.Now()
	for time.Since(elected) < 150*time.Millisecond {
		r.stby.Scan() // the edge waits: no takeover yet
		if _, lead := r.stby.LeadingTerm(); lead {
			t.Fatal("took over before its inputs were live")
		}
		time.Sleep(10 * time.Millisecond)
	}
	stbyDrv.live.Store(true)
	for deadline := time.Now().Add(5 * time.Second); ; {
		r.stby.Scan()
		if _, lead := r.stby.LeadingTerm(); lead {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("never took over")
		}
		time.Sleep(time.Millisecond)
	}
	rep := r.stby.LastTakeover()
	if rep.ElectedAt.IsZero() || rep.ElectedAt.Before(elected) || rep.ElectedAt.Sub(elected) > 50*time.Millisecond {
		t.Errorf("ElectedAt %v, want just after the lease came (%v)", rep.ElectedAt, elected)
	}
	if w := rep.Waits.Inputs; w < 140*time.Millisecond || w > time.Second {
		t.Errorf("waited %v for live inputs, want about 150ms", w)
	}
	if got := rep.LedAt.Sub(rep.ElectedAt); got < rep.Waits.Inputs {
		t.Errorf("elected to leading %v, shorter than the inputs wait %v", got, rep.Waits.Inputs)
	}
	if rep.Waits.Prepare > 50*time.Millisecond || rep.Waits.Log > 50*time.Millisecond {
		t.Errorf("waits %+v: only the inputs held this edge", rep.Waits)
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
