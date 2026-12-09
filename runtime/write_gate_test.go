package runtime

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/retain"
)

// The lease lost and no scan since (the scans stalled, so nothing stands
// the runtime down): the snapshot still says leading in the current term,
// but the takeover the next leadership runs would load the store over a
// write taken now, so the gate asks the coordinator too and refuses (#1788,
// Fable N1). write_gate_ignores_lease turns it red.
func TestTheWriteGateClosesWhenTheLeaseIsLostBeforeAScan(t *testing.T) {
	store := &fakeStore{state: retain.State{Tags: map[string]any{"SP": 11.0}}}
	coord := &keepTerm{}
	coord.lead.Store(true)
	coord.term.Store(1)
	rt := newRetained(t, store, coord)
	rt.Scan() // the takeover
	if err := rt.Tags().WriteAs([]WriteOp{{Path: "SP", Value: 22.0}}, "test")[0]; err != nil {
		t.Fatalf("a write after the takeover: %v", err)
	}

	coord.lead.Store(false) // the lease lapses; no scan sees it
	if _, leading := rt.LeadingTerm(); !leading {
		t.Fatal("the snapshot stood down without a scan; this test needs it still leading")
	}
	if err := rt.Tags().WriteAs([]WriteOp{{Path: "SP", Value: 33.0}}, "test")[0]; !errors.Is(err, ErrTakeoverPending) {
		t.Errorf("a write after the lease was lost, before a scan: %v, want ErrTakeoverPending", err)
	}
	if err := rt.Tags().Force("SP", 44.0); !errors.Is(err, ErrTakeoverPending) {
		t.Errorf("a force after the lease was lost, before a scan: %v, want ErrTakeoverPending", err)
	}
	if err := rt.TakenOver(); !errors.Is(err, ErrTakeoverPending) {
		t.Errorf("TakenOver after the lease was lost, before a scan: %v, want ErrTakeoverPending", err)
	}
	if got := rt.Tags().Real("SP"); got != 22.0 {
		t.Errorf("SP = %v, want the 22 written while leading", got)
	}
}

// flipGate is a Termed coordinator whose Term answers next once, on its
// first call after arm, and term after that: a gate seen closed by one ask
// and open by the next, a moment apart.
type flipGate struct {
	keepTerm
	armed atomic.Bool
	next  atomic.Uint64
}

func (f *flipGate) Term() uint64 {
	if f.armed.CompareAndSwap(true, false) {
		return f.next.Load()
	}
	return f.term.Load()
}

// A request's items get one answer from the gate: if it changes between
// two of them the request is not half applied (op 1 refused, op 2 taken),
// which would break WriteAs's all-or-none per request and an OPC UA Write's
// whole or nothing (#1788, Fable N4). write_gate_per_op turns it red.
func TestTheWriteGateAnswersAWholeRequestOnce(t *testing.T) {
	store := &fakeStore{state: retain.State{Tags: map[string]any{"SP": 11.0}}}
	coord := &flipGate{}
	coord.lead.Store(true)
	coord.term.Store(1)
	rt := newRetained(t, store, coord)
	rt.Scan() // the takeover, term 1

	// The first ask sees a term the runtime has not taken over in; the
	// second, a moment later, the term it has.
	coord.next.Store(2)
	coord.armed.Store(true)
	errs := rt.Tags().WriteAs([]WriteOp{{Path: "SP", Value: 22.0}, {Path: "SP", Value: 23.0}}, "test")
	for i, err := range errs {
		if !errors.Is(err, ErrTakeoverPending) {
			t.Errorf("op %d of a request the gate refused at its first ask: %v, want ErrTakeoverPending for every op", i, err)
		}
	}
	if got := rt.Tags().Real("SP"); got != 11.0 {
		t.Errorf("SP = %v, want the store's 11 (nothing of the refused request applied)", got)
	}

	coord.next.Store(2)
	coord.armed.Store(true)
	outs := rt.Tags().WriteSet([]WriteOp{{Path: "SP", Value: 33.0}, {Path: "Count", Value: int64(8)}}, "test", false)
	for i, o := range outs {
		if !errors.Is(o.Err, ErrTakeoverPending) {
			t.Errorf("op %d of a parameter set the gate refused at its first ask: %+v, want ErrTakeoverPending", i, o)
		}
	}
}

// termOnLoad is a retain store that moves the coordinator's term while the
// takeover loads it: a lease lost and regained during a slow load.
type termOnLoad struct {
	fakeStore
	coord *keepTerm
	bump  atomic.Bool
}

func (s *termOnLoad) Load() (retain.State, error) {
	if s.bump.CompareAndSwap(true, false) {
		s.coord.term.Add(2)
	}
	return s.fakeStore.Load()
}

// A takeover records the term it sampled before its waits, not the one the
// coordinator holds once its load is done: if the term moved during the
// load, that load was for an earlier leadership, so the write gate stays
// closed and the next tick takes over again (#1788, Fable N7).
// takeover_term_resampled turns it red.
func TestATermThatMovesDuringTheTakeoversLoadTakesOverAgain(t *testing.T) {
	coord := &keepTerm{}
	coord.lead.Store(true)
	coord.term.Store(1)
	store := &termOnLoad{fakeStore: fakeStore{state: retain.State{Tags: map[string]any{"SP": 11.0}}}, coord: coord}
	store.bump.Store(true)
	rt := newRetained(t, store, coord)

	rt.Scan() // the takeover for term 1; the term moves to 3 during its load
	if coord.Term() != 3 {
		t.Fatalf("the term is %d after the first scan; the store was not read by the takeover (this test needs the move inside its load)", coord.Term())
	}
	if term, _ := rt.LeadingTerm(); term != 1 {
		t.Errorf("the takeover recorded term %d, want 1, the term it sampled before its load", term)
	}
	if err := rt.TakenOver(); !errors.Is(err, ErrTakeoverPending) {
		t.Errorf("the gate after a takeover whose load the term moved during: %v, want ErrTakeoverPending", err)
	}
	store.mu.Lock()
	store.state.Tags["SP"] = 55.0 // what term 3's store holds
	store.mu.Unlock()
	rt.Scan() // a takeover again, for term 3
	if term, _ := rt.LeadingTerm(); term != 3 {
		t.Errorf("the second takeover recorded term %d, want 3", term)
	}
	if err := rt.TakenOver(); err != nil {
		t.Errorf("the gate after the second takeover: %v", err)
	}
	if got := rt.Tags().Real("SP"); got != 55.0 {
		t.Errorf("SP = %v after the second takeover, want the store's 55 (it took over again)", got)
	}
}

// Substitute start, stop and acknowledgement in a new term before its
// takeover (the lease lost and regained between two scans, so fresh is
// still set and Leading still says yes): each is refused, since the table
// the takeover loads would replace what they did (#1788, Fable N2/N3).
func TestSubstitutesWaitForTheTakeoverOfANewTerm(t *testing.T) {
	coord := &keepTerm{}
	coord.lead.Store(true)
	coord.term.Store(1)
	rt, _ := newSubRig(t, coord)
	rt.Scan()
	rt.Scan()
	s, err := rt.Substitute("Level", SubstituteRequest{Value: 95.0, For: time.Hour, AckOnStart: true, By: "test"})
	if err != nil {
		t.Fatalf("a substitute start after the takeover: %v", err)
	}

	coord.term.Store(2) // lost and regained between two scans
	if !rt.Leading() {
		t.Fatal("Leading says no in the new term before a scan; this test needs it to say yes")
	}
	if _, err := rt.Substitute("StartPB", SubstituteRequest{Value: true, For: time.Hour, By: "test"}); !errors.Is(err, ErrTakeoverPending) {
		t.Errorf("a substitute start before the new term's takeover: %v, want ErrTakeoverPending", err)
	}
	// The saved start the API makes (reserve, save, apply).
	if _, err := rt.SubstituteSaved(context.Background(), "StartPB", SubstituteRequest{Value: true, For: time.Hour, By: "test"}); !errors.Is(err, ErrTakeoverPending) {
		t.Errorf("a saved substitute start before the new term's takeover: %v, want ErrTakeoverPending", err)
	}
	if _, ok := rt.Restore(s.ID, "test"); ok {
		t.Errorf("a substitute stop before the new term's takeover was taken; want it refused")
	}
	if acked := rt.AckSubstitutes([]uint64{s.ID}, "test"); len(acked) != 0 {
		t.Errorf("a substitute acknowledgement before the new term's takeover took %d; want none", len(acked))
	}
	if n := rt.Tags().SubstituteCount(); n != 1 {
		t.Errorf("%d substitutes active after the refused start and stop, want the 1 started in term 1", n)
	}
}
