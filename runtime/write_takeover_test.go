package runtime

import (
	"errors"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/retain"
)

// A pair's new leader holds the lease before its runtime has taken over:
// the takeover (its next scan's gate) loads the retain store, which would
// overwrite a write taken in between. Such a write is refused with
// ErrNotRunning ("try again"), never acknowledged and then undone, and the
// same write after the takeover sticks (#1788). Forces (dropped by the
// takeover) and a parameter set (WriteSet) are refused the same way.
// write_before_takeover turns it red.
func TestAWriteBeforeTheTakeoverIsRefusedNotUndone(t *testing.T) {
	store := &fakeStore{state: retain.State{Tags: map[string]any{"SP": 11.0}}}
	coord := &keepTerm{}
	coord.lead.Store(true)
	coord.term.Store(1)
	rt := newRetained(t, store, coord)

	// The lease is held; no scan has run, so no takeover yet.
	err := rt.Tags().WriteAs([]WriteOp{{Path: "SP", Value: 22.0}}, "test")[0]
	if !errors.Is(err, ErrNotRunning) || !errors.Is(err, ErrTakeoverPending) {
		rt.Scan()
		t.Fatalf("a write before the takeover answered %v, then read %v after it; want ErrTakeoverPending (ErrNotRunning), not a write the takeover undoes", err, rt.Tags().Real("SP"))
	}
	if err := rt.Tags().Force("SP", 33.0); !errors.Is(err, ErrNotRunning) {
		t.Errorf("a force before the takeover: %v, want ErrNotRunning (the takeover drops forces)", err)
	}
	if out := rt.Tags().WriteSet([]WriteOp{{Path: "SP", Value: 44.0}}, "test", false); !errors.Is(out[0].Err, ErrNotRunning) {
		t.Errorf("a parameter set before the takeover: %+v, want ErrNotRunning", out[0])
	}
	// An online edit too: the takeover replays the store's programs and
	// resets the frames.
	edited := strings.Replace(counterProgram, "n := n + 1;", "n := n + 10;", 1)
	if _, err := rt.Program().SwapWarm(edited); !errors.Is(err, ErrTakeoverPending) {
		t.Errorf("an online edit before the takeover: %v, want ErrTakeoverPending", err)
	}
	if _, err := rt.SwapWarmGroup(map[string]string{MainTaskName: edited}); !errors.Is(err, ErrTakeoverPending) {
		t.Errorf("an activation before the takeover: %v, want ErrTakeoverPending", err)
	}
	if _, err := rt.Program().Rollback(); !errors.Is(err, ErrTakeoverPending) {
		t.Errorf("a rollback before the takeover: %v, want ErrTakeoverPending", err)
	}
	if _, err := rt.Program().PreviewWarm(edited); err != nil {
		t.Errorf("a preview (it changes nothing) before the takeover: %v", err)
	}

	rt.Scan() // the takeover: SP is the store's
	if got := rt.Tags().Real("SP"); got != 11.0 {
		t.Fatalf("SP = %v after the takeover, want the store's 11", got)
	}
	// The retry, after the takeover, lands and stays.
	if err := rt.Tags().WriteAs([]WriteOp{{Path: "SP", Value: 22.0}}, "test")[0]; err != nil {
		t.Fatalf("the retry after the takeover: %v", err)
	}
	rt.Scan()
	if got := rt.Tags().Real("SP"); got != 22.0 {
		t.Fatalf("SP = %v a scan after the retry, want 22", got)
	}

	// The lease lost and regained between two scans: a new term the
	// runtime has not taken over in yet, its leading flag still set from
	// the last. Its takeover reloads the store, so a write is refused until
	// it has run. write_gate_ignores_term turns this red.
	store.mu.Lock()
	store.state.Tags["SP"] = 55.0 // what the other replica left
	store.mu.Unlock()
	coord.term.Store(2)
	err = rt.Tags().WriteAs([]WriteOp{{Path: "SP", Value: 66.0}}, "test")[0]
	if !errors.Is(err, ErrTakeoverPending) {
		rt.Scan()
		t.Fatalf("a write in a new term before its takeover answered %v, then read %v; want ErrTakeoverPending", err, rt.Tags().Real("SP"))
	}
	rt.Scan()
	if err := rt.Tags().WriteAs([]WriteOp{{Path: "SP", Value: 66.0}}, "test")[0]; err != nil {
		t.Fatalf("the retry after the new term's takeover: %v", err)
	}
	rt.Scan()
	if got := rt.Tags().Real("SP"); got != 66.0 {
		t.Fatalf("SP = %v after the retry in term 2, want 66", got)
	}

	// A standby (the lease gone, the runtime stood down) takes no local
	// write either: its next takeover would reload the store over it.
	coord.lead.Store(false)
	rt.Scan()
	if err := rt.Tags().WriteAs([]WriteOp{{Path: "SP", Value: 77.0}}, "test")[0]; !errors.Is(err, ErrNotRunning) {
		t.Errorf("a local write on a standby: %v, want ErrNotRunning", err)
	}
}

// A single controller (no coordinator) has no takeover to wait for: a
// write before its first scan (after LoadRetained, as naut run starts one)
// lands and stays, as before #1788 (#531).
func TestASingleControllersWriteBeforeTheFirstScanStands(t *testing.T) {
	store := &fakeStore{state: retain.State{Tags: map[string]any{"SP": 11.0}}}
	rt := newRetained(t, store, nil)
	rt.LoadRetained()
	if err := rt.Tags().WriteAs([]WriteOp{{Path: "SP", Value: 22.0}}, "test")[0]; err != nil {
		t.Fatalf("a write before the first scan of a single controller: %v", err)
	}
	if err := rt.Tags().Force("Count", int64(5)); err != nil {
		t.Fatalf("a force before the first scan of a single controller: %v", err)
	}
	rt.Scan()
	rt.Scan()
	if got := rt.Tags().Real("SP"); got != 22.0 {
		t.Fatalf("SP = %v after the first scans, want the write's 22", got)
	}
}
