//go:build !js

package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/retain"
)

// A quorum box's own re-takeover (#1801, selfload.go): the takeover goes
// on from memory when the box's own retain file holds its own last save
// and nothing since; the saver writes nothing between a lease regained
// and the takeover for it.

// ownFile is a pair member's own retain file (Kind "file"), in memory.
type ownFile struct{ *fakeStore }

func (ownFile) Kind() string { return "file" }

// countFile is an ownFile that counts its loads.
type countFile struct {
	ownFile
	loads atomic.Int32
}

func (c *countFile) Load() (retain.State, error) {
	c.loads.Add(1)
	return c.ownFile.Load()
}

// newPairMember is a quorum pair member's runtime: a Termed coordinator,
// its own retain file, and a takeover flush with no image (the peer never
// led, so the standby's shadow is empty). It leads in term 1, taken over.
func newPairMember(t *testing.T) (*Runtime, *keepTerm, ownFile) {
	t.Helper()
	store := ownFile{&fakeStore{}}
	rt, coord := pairMemberOver(t, store)
	return rt, coord, store
}

// pairMemberOver is newPairMember over a given store.
func pairMemberOver(t *testing.T, store retain.Store) (*Runtime, *keepTerm) {
	t.Helper()
	coord := &keepTerm{}
	coord.lead.Store(true)
	coord.term.Store(1)
	rt := newRetained(t, store, coord)
	rt.SetTakeoverFlush(func() (*HotImage, error) { return nil, nil })
	scanToTakeover(t, rt, 1) // the takeover of term 1
	wantLeads(t, rt, 1)
	return rt, coord
}

// scanToTakeover scans until the takeover of term is done. A takeover edge waits
// only sameTickWait for its flush and otherwise finishes on the next tick
// (stream.go), as the running loop's ticks make it; on a starved runner the
// flush goroutine can miss that wait, so one Scan is not always enough. The
// loop is what the runtime does, bounded here by a deadline.
func scanToTakeover(t *testing.T, rt *Runtime, term uint64) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		rt.Scan()
		if got, lead := rt.LeadingTerm(); lead && got == term || time.Now().After(deadline) {
			return
		}
		time.Sleep(time.Millisecond)
	}
}

func wantLeads(t *testing.T, rt *Runtime, term uint64) {
	t.Helper()
	if got, lead := rt.LeadingTerm(); !lead || got != term {
		t.Fatalf("term %d, leading %v; want term %d, leading", got, lead, term)
	}
}

// writeSP writes SP as a client does, and fails the test if it is refused.
func writeSP(t *testing.T, rt *Runtime, v float64) {
	t.Helper()
	if err := rt.Tags().WriteAs([]WriteOp{{Path: "SP", Value: v}}, "test")[0]; err != nil {
		t.Fatalf("write SP=%v: %v", v, err)
	}
}

// retakeover loses the lease (with a scan that sees it, when stepDown)
// and wins it again in term, then scans once: the takeover.
func retakeover(t *testing.T, rt *Runtime, coord *keepTerm, term uint64, stepDown bool) {
	t.Helper()
	coord.lead.Store(false)
	if stepDown {
		rt.Scan()
	}
	coord.term.Store(term)
	coord.lead.Store(true)
	scanToTakeover(t, rt, term)
	wantLeads(t, rt, term)
}

// A quorum box that loses its lease and wins it back in a new term, the
// peer having led nothing in between, takes over from its own memory, not
// from its last save: a write it acknowledged after that save is kept
// (#1801). Both ways the term can move: with a scan that saw the gate
// close (the runtime stood down), and with none (lost and regained between
// two scans). A saver tick in the lapse, refused, does not stop it.
// self_load_never turns it red; red on main 000fc49e2 and #1800 591c46516.
func TestAQuorumBoxsOwnReTakeoverKeepsItsAcknowledgedWrites(t *testing.T) {
	for _, stepDown := range []bool{true, false} {
		name := "no step-down scan"
		if stepDown {
			name = "after a step-down scan"
		}
		t.Run(name, func(t *testing.T) {
			rt, coord, store := newPairMember(t)
			writeSP(t, rt, 5)
			enc := rt.saveRetained(nil)
			if st, _ := store.snapshot(); st.Tags["SP"] != 5.0 {
				t.Fatalf("the save holds SP=%v, want 5", st.Tags["SP"])
			}
			writeSP(t, rt, 7) // acknowledged, not saved yet

			coord.lead.Store(false) // the lease lapses
			if stepDown {
				rt.Scan()
			}
			// The saver's tick in the lapse is refused, and a refusal is not
			// a failed save: it does not stop the self-load.
			if _, err := rt.saveRetainedErr(enc); !errors.Is(err, ErrNotLeading) {
				t.Fatalf("a save in the lapse: %v, want ErrNotLeading", err)
			}
			coord.term.Store(2) // and this box wins it again
			coord.lead.Store(true)
			rt.Scan()
			wantLeads(t, rt, 2)
			if got := rt.Tags().Real("SP"); got != 7 {
				t.Fatalf("SP = %v after this box's own re-takeover, want the acknowledged 7 (not its last save's 5)", got)
			}
		})
	}
}

// The takeover from memory is the takeover it was in every other way: the
// frames reset, VAR RETAIN locals and retained tags go on from memory, a
// plain local starts over, and forces are dropped. self_load_bare_skip
// (memory left as it is, nothing applied) turns it red: the reset drops
// the VAR RETAIN local.
func TestASelfLoadIsATakeoverWithMemorysRetainedState(t *testing.T) {
	store := ownFile{&fakeStore{}}
	coord := &keepTerm{}
	coord.lead.Store(true)
	coord.term.Store(1)
	rt, err := New(Options{
		Program: `PROGRAM Main
VAR RETAIN total : DINT; END_VAR
VAR plain : DINT; END_VAR
VAR_EXTERNAL Tot : DINT; Pln : DINT; Count : DINT; END_VAR
total := total + 1; plain := plain + 1;
Tot := total; Pln := plain; Count := Count + 1;
END_PROGRAM`,
		Tags: []TagDef{
			Setpoint("SP", 65.0),
			{Name: "Count", Role: RoleState, Type: "DINT", Retain: true},
			State("Tot", int64(0)), State("Pln", int64(0)),
		},
		Retain: store, Coordinator: coord,
	})
	if err != nil {
		t.Fatal(err)
	}
	rt.SetTakeoverFlush(func() (*HotImage, error) { return nil, nil })
	rt.Scan()
	rt.Scan()
	rt.saveRetained(nil) // total 2, Count 2
	rt.Scan()
	rt.Scan() // total 4, Count 4, plain 4: none of it saved
	if err := rt.Tags().Force("SP", 1.0); err != nil {
		t.Fatal(err)
	}
	retakeover(t, rt, coord, 2, true)
	if n := rt.Tags().ForceCount(); n != 0 {
		t.Errorf("%d forces after the takeover, want none", n)
	}
	if got := rt.Tags().Real("SP"); got != 65 {
		t.Errorf("SP = %v after the takeover, want its actual 65 (the force dropped)", got)
	}
	want := map[string]int64{"Tot": 5, "Count": 5, "Pln": 1}
	for name, w := range want {
		v, _ := rt.Tags().ReadGlobal(name)
		if v.I != w {
			t.Errorf("%s = %d after the takeover's first scan, want %d (VAR RETAIN and retained tags go on from memory, a plain local starts over)", name, v.I, w)
		}
	}
}

// What a self-load applies is memory, exactly: the retained state after
// the takeover encodes byte for byte as before it, across every section
// (a retained tag, a dirty online edit and its base, a retained global
// instance, an instance's memory members, the VAR RETAIN locals of the
// main task and of another task). The logic is stopped (Run, not
// retained) before the lapse, so the scan after the takeover changes
// nothing. self_load_bare_skip turns it red.
func TestASelfLoadRoundTripsEverySection(t *testing.T) {
	store := ownFile{&fakeStore{}}
	coord := &keepTerm{}
	coord.lead.Store(true)
	coord.term.Store(1)
	clk := &imgClock{t: time.Unix(1_700_000_000, 0)}
	main := `PROGRAM Main
VAR RETAIN total : DINT; END_VAR
VAR_EXTERNAL Mix1 : Cnt; M1 : Mtr; Pulse : BOOL; Run : BOOL; END_VAR
IF Run THEN
  total := total + 1;
  Mix1(IN := Pulse);
  M1.RunHours := M1.RunHours + 1.0;
END_IF;
END_PROGRAM`
	libs := giLib + mtrLib
	rt, err := New(Options{
		Program:   main,
		Libraries: []string{libs},
		Clock:     clk,
		Scan:      time.Hour,
		Tasks: []Task{{Name: "aux", Scan: time.Hour, Libraries: []string{libs},
			Program: "PROGRAM Aux\nVAR RETAIN k : DINT; END_VAR\nVAR_EXTERNAL Run : BOOL; END_VAR\nIF Run THEN k := k + 3; END_IF;\nEND_PROGRAM"}},
		Tags: []TagDef{
			Setpoint("SP", 65.0),
			{Name: "Mix1", Role: RoleState, Type: "Cnt", Retain: true},
			InstanceTag("M1", "Mtr", mtrDef(nil)),
			State("Pulse", false), State("Run", true),
		},
		Retain: store, Coordinator: coord,
	})
	if err != nil {
		t.Fatal(err)
	}
	rt.SetTakeoverFlush(func() (*HotImage, error) { return nil, nil })
	scan := func() {
		t.Helper()
		clk.step(100 * time.Millisecond)
		rt.Scan()
		if err := rt.ScanTask("aux"); err != nil {
			t.Fatal(err)
		}
	}
	for _, b := range []bool{true, false, true} {
		if err := rt.Tags().WriteGlobal("Pulse", ir.BoolVal(b)); err != nil {
			t.Fatal(err)
		}
		scan()
	}
	rt.saveRetained(nil)
	// After the save: an online edit, more scans, a write.
	edited := strings.Replace(main, "END_IF;", "END_IF;\ntotal := total + 0;", 1)
	if _, err := rt.SwapWarmGroup(map[string]string{MainTaskName: libs + edited}); err != nil {
		t.Fatal(err)
	}
	if err := rt.Tags().WriteGlobal("Pulse", ir.BoolVal(false)); err != nil {
		t.Fatal(err)
	}
	scan()
	if err := rt.Tags().WriteGlobal("Pulse", ir.BoolVal(true)); err != nil {
		t.Fatal(err)
	}
	scan()
	writeSP(t, rt, 71)
	if err := rt.Tags().WriteGlobal("Run", ir.BoolVal(false)); err != nil {
		t.Fatal(err)
	}
	coord.lead.Store(false)
	rt.Scan()
	before, err := json.Marshal(rt.retainStateFor(false))
	if err != nil {
		t.Fatal(err)
	}
	var st retain.State
	_ = json.Unmarshal(before, &st)
	if st.Programs[MainTaskName] == "" || st.ProgramBases[MainTaskName] == "" {
		t.Fatalf("no dirty online edit in the state: %s", before)
	}
	// Each section memory holds differs from the file's (the last save),
	// so a takeover that loaded the file would show.
	saved, _ := store.snapshot()
	differs := map[string][2]any{
		"Tags.SP":        {saved.Tags["SP"], st.Tags["SP"]},
		"Tags.Mix1":      {saved.Tags["Mix1"], st.Tags["Mix1"]},
		"Members.M1":     {saved.Members["M1"], st.Members["M1"]},
		"Locals.main":    {saved.Locals[MainTaskName], st.Locals[MainTaskName]},
		"Locals.aux":     {saved.Locals["aux"], st.Locals["aux"]},
		"Programs.main":  {saved.Programs[MainTaskName], st.Programs[MainTaskName]},
		"ParamEdits":     {saved.ParamEdits, st.ParamEdits},
		"ParamBases":     {saved.ParamBases, st.ParamBases},
		"Programs bases": {saved.ProgramBases, st.ProgramBases},
	}
	for name, v := range differs {
		a, _ := json.Marshal(v[0])
		b, _ := json.Marshal(v[1])
		if name == "ParamBases" {
			continue // the base is the init: the same before and after a write
		}
		if string(a) == string(b) || string(b) == "null" {
			t.Errorf("%s: memory holds %s, the file %s; want a value that differs from the file", name, b, a)
		}
	}
	if t.Failed() {
		t.FailNow()
	}
	coord.term.Store(2)
	coord.lead.Store(true)
	rt.Scan()
	wantLeads(t, rt, 2)
	if !rt.LastTakeover().RetainFromSelf {
		t.Fatal("the takeover did not go on from memory")
	}
	after, err := json.Marshal(rt.retainStateFor(false))
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatalf("the retained state changed across a takeover from memory:\nbefore %s\n after %s", before, after)
	}
}

// saveFailFile is an ownFile whose saves fail while failSave is set; its
// loads still read.
type saveFailFile struct {
	ownFile
	failSave atomic.Bool
}

func (f *saveFailFile) Save(s retain.State) error {
	if f.failSave.Load() {
		return errors.New("disk full")
	}
	return f.ownFile.Save(s)
}

// A carry (an image of the peer's leadership, persisted into this box's
// file) means the file is no longer this box's own last save: the next
// takeover loads it, and the peer's values win over this box's memory.
// Any carry clears the flag, one whose save fails included (Fable N3):
// what the file holds is not known then. carry_keeps_own_saved turns both
// red; carry_clears_own_saved_late (the clear after the carry's save
// succeeded) the failed one.
func TestACarryMakesTheNextTakeoverLoadTheStore(t *testing.T) {
	t.Run("a carry that saved", func(t *testing.T) {
		rt, coord, _ := newPairMember(t)
		writeSP(t, rt, 5)
		rt.saveRetained(nil)
		writeSP(t, rt, 7)
		coord.lead.Store(false)
		rt.Scan() // standing by
		req := &carryReq{lead: []byte(`{"tags":{"SP":9}}`), term: 2, seq: 1, reply: make(chan error, 1)}
		if err := rt.carry(req); err != nil {
			t.Fatalf("carry: %v", err)
		}
		coord.term.Store(3)
		coord.lead.Store(true)
		rt.Scan()
		wantLeads(t, rt, 3)
		if got := rt.Tags().Real("SP"); got != 9 {
			t.Fatalf("SP = %v after a takeover over a carried image, want the image's 9", got)
		}
		if rep := rt.LastTakeover(); rep.RetainFromSelf {
			t.Errorf("the takeover over a carried image reports RetainFromSelf")
		}
	})
	t.Run("a carry whose save failed", func(t *testing.T) {
		store := &saveFailFile{ownFile: ownFile{&fakeStore{}}}
		rt, coord := pairMemberOver(t, store)
		writeSP(t, rt, 5)
		rt.saveRetained(nil)
		writeSP(t, rt, 7)
		coord.lead.Store(false)
		rt.Scan() // standing by
		store.failSave.Store(true)
		req := &carryReq{lead: []byte(`{"tags":{"SP":9}}`), term: 2, seq: 1, reply: make(chan error, 1)}
		if err := rt.carry(req); err == nil {
			t.Fatal("a carry over a store whose saves fail succeeded")
		}
		store.failSave.Store(false)
		coord.term.Store(3)
		coord.lead.Store(true)
		rt.Scan()
		wantLeads(t, rt, 3)
		if got := rt.Tags().Real("SP"); got != 5 {
			t.Fatalf("SP = %v after a takeover that followed a failed carry, want the file's 5 (memory's 7 is not what the file was left holding)", got)
		}
		if rep := rt.LastTakeover(); rep.RetainFromSelf {
			t.Errorf("the takeover after a failed carry reports RetainFromSelf")
		}
	})
}

// blockFile is an ownFile whose next save, once armed, blocks before it
// writes until released: a slow fsync. Loads still read the file as it
// was.
type blockFile struct {
	ownFile
	armed   atomic.Bool
	entered chan struct{}
	release chan struct{}
}

func (f *blockFile) Save(s retain.State) error {
	if f.armed.CompareAndSwap(true, false) {
		close(f.entered)
		<-f.release
	}
	return f.ownFile.Save(s)
}

// A save in flight across a takeover that loaded the file (Fable N1):
// term 1 loaded the file (SP 5) and took 7; the saver passed its guard
// and sits in a slow save of 7; the lease lapses, and term 2's takeover
// reads the file before that save lands, so memory is 5 again. The save
// lands (the file 7), but it is not this process's own last save: memory
// is older than it. Term 3's takeover loads the file. own_saved_after_lapse
// (the flag set however the leadership moved) turns it red: term 3 goes
// on from memory's 5.
func TestASaveInFlightAcrossALoadingTakeoverDoesNotMarkTheFileOwn(t *testing.T) {
	store := &blockFile{
		ownFile: ownFile{&fakeStore{state: retain.State{Tags: map[string]any{"SP": 5.0}}}},
		entered: make(chan struct{}), release: make(chan struct{}),
	}
	rt, coord := pairMemberOver(t, store) // term 1 loads the file: 5
	writeSP(t, rt, 7)
	store.armed.Store(true)
	saved := make(chan error, 1)
	go func() {
		_, err := rt.saveRetainedErr(nil)
		saved <- err
	}()
	<-store.entered // past the guard, in the save
	retakeover(t, rt, coord, 2, true)
	if got := rt.Tags().Real("SP"); got != 5 {
		t.Fatalf("SP = %v after term 2's takeover, want the file's 5 (the save of 7 has not landed)", got)
	}
	close(store.release)
	if err := <-saved; err != nil {
		t.Fatalf("the save in flight: %v", err)
	}
	if st, _ := store.snapshot(); st.Tags["SP"] != 7.0 {
		t.Fatalf("the file holds SP=%v after the save landed, want 7", st.Tags["SP"])
	}
	retakeover(t, rt, coord, 3, true)
	if got := rt.Tags().Real("SP"); got != 7 {
		t.Fatalf("SP = %v after term 3's takeover, want the file's 7: memory (5) is older than the save that landed", got)
	}
	if rt.LastTakeover().RetainFromSelf {
		t.Error("term 3's takeover went on from memory over a newer file")
	}
}

// A read of the store that failed while standing by (the stream's
// StreamPosition, here) latches the store as bad: the next takeover is
// the cold start it was on an unreadable file, not a self-load, even once
// the file reads again (Fable N2). self_load_ignores_load_failed turns it
// red.
func TestAFailedReadWhileStandingByMakesTheNextTakeoverLoadTheStore(t *testing.T) {
	rt, coord, store := newPairMember(t)
	writeSP(t, rt, 5)
	rt.saveRetained(nil)
	writeSP(t, rt, 7)
	coord.lead.Store(false)
	rt.Scan() // standing by
	setFail(store.fakeStore, true)
	if _, err := rt.StreamPosition(); err == nil {
		t.Fatal("StreamPosition over a failing store succeeded")
	}
	setFail(store.fakeStore, false)
	coord.term.Store(2)
	coord.lead.Store(true)
	rt.Scan()
	wantLeads(t, rt, 2)
	if rt.LastTakeover().RetainFromSelf {
		t.Fatal("the takeover after a failed read of the store went on from memory")
	}
	if got := rt.Tags().Real("SP"); got != 5 {
		t.Fatalf("SP = %v, want the file's 5: a takeover after a failed read is no self-load", got)
	}
}

// The edge's read must carry this process's own last save's mark (Fable
// N4): a file whose stream mark is a carry's (Seq and At set), however it
// came to be, is loaded, even with the flag set. self_load_ignores_mark
// turns it red.
func TestAFileWithoutTheOwnSavesMarkIsLoaded(t *testing.T) {
	rt, coord, store := newPairMember(t)
	writeSP(t, rt, 5)
	rt.saveRetained(nil)
	writeSP(t, rt, 7)
	// Not through the saver, so the flag stays set: the file now says a
	// carry wrote it.
	store.mu.Lock()
	store.state = retain.State{
		Tags:   map[string]any{"SP": 6.0},
		Stream: &retain.StreamPos{Term: 1, Seq: 3, At: time.Unix(1_700_000_000, 0).UTC()},
	}
	store.mu.Unlock()
	retakeover(t, rt, coord, 2, true)
	if rt.LastTakeover().RetainFromSelf {
		t.Fatal("a takeover went on from memory over a file with a carry's mark")
	}
	if got := rt.Tags().Real("SP"); got != 6 {
		t.Fatalf("SP = %v, want the file's 6", got)
	}
}

// A takeover from memory nudges the saver: the term-marked write that
// ends RetainOnlyInMemory lands at once, not at the saver's next tick
// (up to saveInterval). self_load_no_kick turns it red: nothing is saved
// until the tick, saveInterval after the saver started.
func TestASelfLoadIsSavedPromptly(t *testing.T) {
	rt, coord, store := newPairMember(t)
	writeSP(t, rt, 5)
	rt.saveRetained(nil)
	writeSP(t, rt, 7)
	_, saves := store.snapshot()
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	start := time.Now()
	go func() {
		defer close(stopped)
		rt.retainSaver(ctx)
	}()
	defer func() {
		cancel()
		<-stopped
	}()
	retakeover(t, rt, coord, 2, true)
	if !rt.LastTakeover().RetainFromSelf {
		t.Fatal("the takeover did not go on from memory")
	}
	// Strictly before the saver's first tick.
	for time.Since(start) < saveInterval-200*time.Millisecond {
		st, n := store.snapshot()
		if n > saves && !rt.RetainOnlyInMemory() {
			if st.Tags["SP"] != 7.0 || st.Stream == nil || st.Stream.Term != 2 {
				t.Fatalf("the prompt save holds SP=%v, mark %+v; want 7 marked with term 2", st.Tags["SP"], st.Stream)
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("no save within %v of a takeover from memory (before the saver's tick)", time.Since(start).Round(time.Millisecond))
}

// A save that fails leaves what the file holds unknown, so the next
// takeover loads the file. own_saved_kept_on_failure turns it red.
func TestAFailedSaveMakesTheNextTakeoverLoadTheStore(t *testing.T) {
	rt, coord, store := newPairMember(t)
	writeSP(t, rt, 5)
	enc := rt.saveRetained(nil)
	writeSP(t, rt, 7)
	setFail(store.fakeStore, true)
	if _, err := rt.saveRetainedErr(enc); err == nil {
		t.Fatal("a save to a failing store succeeded")
	}
	setFail(store.fakeStore, false)
	retakeover(t, rt, coord, 2, true)
	if got := rt.Tags().Real("SP"); got != 5 {
		t.Fatalf("SP = %v after a takeover that followed a failed save, want the file's 5", got)
	}
}

// A load that fails at a takeover (the takeover runs on what it holds,
// as before) leaves what the file holds unknown too: once the file reads
// again, the next takeover loads it. own_saved_kept_on_failure turns it
// red.
func TestAFailedLoadMakesTheNextTakeoverLoadTheStore(t *testing.T) {
	rt, coord, store := newPairMember(t)
	writeSP(t, rt, 8)
	rt.saveRetained(nil)
	writeSP(t, rt, 9)
	coord.lead.Store(false)
	rt.Scan()
	setFail(store.fakeStore, true)
	coord.term.Store(3)
	coord.lead.Store(true)
	rt.Scan()
	wantLeads(t, rt, 3)
	setFail(store.fakeStore, false)
	retakeover(t, rt, coord, 4, true)
	if got := rt.Tags().Real("SP"); got != 8 {
		t.Fatalf("SP = %v after a takeover that followed a failed load, want the file's 8", got)
	}
}

// What the flag does not cover, pinned (#1801 residual): a takeover that
// loaded the store starts its leadership with the flag down, until its
// first save. A write before that save is lost at a self re-takeover, as
// before #1801: at most one saver period after a takeover that loaded.
func TestAWriteBeforeTheFirstSaveOfALoadedLeadershipIsNotKept(t *testing.T) {
	// The file an earlier process saved: term 1's takeover loads it.
	store := ownFile{&fakeStore{state: retain.State{Tags: map[string]any{"SP": 5.0}}}}
	rt, coord := pairMemberOver(t, store)
	writeSP(t, rt, 7) // no save in term 1
	retakeover(t, rt, coord, 2, true)
	if got := rt.Tags().Real("SP"); got != 5 {
		t.Fatalf("SP = %v; this residual is the file's 5: if it is 7 now, update the docs and this test", got)
	}
}

// The flag is this process's: a new process over the same file loads the
// file, never a memory it does not have.
func TestARestartLoadsTheStore(t *testing.T) {
	rt, _, store := newPairMember(t)
	writeSP(t, rt, 5)
	rt.saveRetained(nil)
	writeSP(t, rt, 7)
	rt2, _ := pairMemberOver(t, store)
	if got := rt2.Tags().Real("SP"); got != 5 {
		t.Fatalf("SP = %v after a restart, want the file's 5", got)
	}
	if rt2.LastTakeover().RetainFromSelf {
		t.Error("a restart reports RetainFromSelf")
	}
}

// Only a pair member's own file: a store another replica may write (a
// k8s Lease's ConfigMap, shared) or a runtime with no takeover flush
// loads the store at every takeover, as before. self_load_any_store turns
// it red.
func TestOnlyAPairMembersOwnFileSelfLoads(t *testing.T) {
	cases := []struct {
		name  string
		store retain.Store
		flush bool
	}{
		{"a configmap", &fakeStore{}, true},
		{"no takeover flush", ownFile{&fakeStore{}}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			coord := &keepTerm{}
			coord.lead.Store(true)
			coord.term.Store(1)
			rt := newRetained(t, c.store, coord)
			if c.flush {
				rt.SetTakeoverFlush(func() (*HotImage, error) { return nil, nil })
			}
			rt.Scan()
			writeSP(t, rt, 5)
			rt.saveRetained(nil)
			writeSP(t, rt, 7)
			retakeover(t, rt, coord, 2, true)
			if got := rt.Tags().Real("SP"); got != 5 {
				t.Fatalf("SP = %v, want the store's 5: only a pair member's own file goes on from memory", got)
			}
		})
	}
}

// A substitute start still being saved is not in the table, so a
// takeover from memory leaves it out: a start refused once the gate
// closes is not made active by the takeover (#1800's residual). An active
// substitute made after the last save goes on, its section as it was.
// self_snapshot_keeps_pending turns it red.
func TestASelfLoadLeavesOutAStartStillBeingSaved(t *testing.T) {
	store, clk := ownFile{&fakeStore{}}, noon()
	coord := &keepTerm{}
	coord.lead.Store(true)
	coord.term.Store(1)
	rt, _ := newRetainSubRig(t, coord, store, clk)
	rt.SetTakeoverFlush(func() (*HotImage, error) { return nil, nil })
	rt.Scan()
	wantLeads(t, rt, 1)
	rt.saveRetained(nil)
	flow, err := rt.Substitute("Flow", SubstituteRequest{Value: 7.0, For: time.Hour, By: "op"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rt.reserveStart("Level", SubstituteRequest{Value: 95.0, For: time.Hour, By: "op"}); err != nil {
		t.Fatal(err)
	}
	coord.lead.Store(false)
	rt.Scan()
	before, _ := json.Marshal(rt.retainStateFor(false).Substitutes)
	coord.term.Store(2)
	coord.lead.Store(true)
	rt.Scan()
	wantLeads(t, rt, 2)
	if !rt.LastTakeover().RetainFromSelf {
		t.Fatal("the takeover did not go on from memory: the case proves nothing")
	}
	if l := rt.Substitutes(); len(l) != 1 || l[0].ID != flow.ID {
		t.Fatalf("%+v active after the takeover, want only Flow's %d: a start still being saved came in with it", l, flow.ID)
	}
	if after, _ := json.Marshal(rt.retainStateFor(false).Substitutes); string(after) != string(before) {
		t.Fatalf("the substitutes section changed across the takeover:\nbefore %s\n after %s", before, after)
	}
}

// The saver writes nothing between a lease regained in a new term and the
// takeover for it: not its tick, not SaveRetained (nor its retry over a
// conflict), not Run's last save. A lone controller, and a coordinator
// that has no term, save as before. saver_ignores_term turns it red.
func TestTheSaverWaitsForTheTakeoverOfItsTerm(t *testing.T) {
	inner := &fakeStore{}
	store := &conflictStore{fakeStore: inner}
	coord := &keepTerm{}
	coord.lead.Store(true)
	coord.term.Store(1)
	rt := newRetained(t, store, coord)
	rt.Scan()
	writeSP(t, rt, 5)
	enc, err := rt.saveRetainedErr(nil)
	if !errors.Is(err, retain.ErrConflict) {
		t.Fatalf("the first save: %v, want the conflict store's ErrConflict", err)
	}
	if enc, err = rt.saveRetainedErr(enc); err != nil {
		t.Fatal(err)
	}
	writeSP(t, rt, 7)
	_, saves := inner.snapshot()
	asked := store.conflicts.Load()

	coord.lead.Store(false) // lost and regained between two scans
	coord.term.Store(2)
	coord.lead.Store(true)
	if _, err := rt.saveRetainedErr(enc); !errors.Is(err, ErrNotLeading) {
		t.Errorf("a saver tick before the takeover of term 2: %v, want ErrNotLeading", err)
	}
	// SaveRetained, as an API handler asks it, through the saver.
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan []byte)
	go func() { done <- rt.retainSaver(ctx) }()
	c, cancel2 := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel2()
	if err := rt.SaveRetained(c); !errors.Is(err, ErrNotLeading) {
		t.Errorf("SaveRetained before the takeover of term 2: %v, want ErrNotLeading", err)
	}
	cancel()
	rt.saveRetained(<-done) // Run's last save at an orderly stop
	if st, n := inner.snapshot(); n != saves || st.Tags["SP"] != 5.0 {
		t.Fatalf("the store took %d saves (SP %v) between the lease and the takeover, want none", n-saves, st.Tags["SP"])
	}
	if n := store.conflicts.Load() - asked; n != 0 {
		t.Errorf("the store was asked to save %d times between the lease and the takeover, want never", n)
	}
	rt.Scan() // the takeover of term 2
	if _, err := rt.saveRetainedErr(nil); err != nil {
		t.Fatalf("a save after the takeover: %v", err)
	}

	// No term: a lone controller, and a plain coordinator, save as before.
	for _, coord := range []Coordinator{nil, &flag{lead: true}} {
		s := &fakeStore{}
		rt := newRetained(t, s, coord)
		rt.Scan()
		writeSP(t, rt, 6)
		if _, err := rt.saveRetainedErr(nil); err != nil {
			t.Errorf("coordinator %T: save: %v", coord, err)
		}
		if st, _ := s.snapshot(); st.Tags["SP"] != 6.0 {
			t.Errorf("coordinator %T: the store holds SP %v, want 6", coord, st.Tags["SP"])
		}
	}
}

// movingConflict is a store whose first save finds the store changed
// (ErrConflict) because, meanwhile, the lease went to a new term.
type movingConflict struct {
	*fakeStore
	coord *keepTerm
	saves atomic.Int32
}

func (m *movingConflict) Save(s retain.State) error {
	if m.saves.Add(1) == 1 {
		m.coord.term.Add(1)
		return retain.ErrConflict
	}
	return m.fakeStore.Save(s)
}

// SaveRetained's retry over a conflict asks the term again: a lease that
// moved to a new term between the first try and the retry is a takeover
// still to run, so the retry writes nothing. saver_ignores_term turns it
// red.
func TestTheSaversConflictRetryWaitsForTheTakeoverOfItsTerm(t *testing.T) {
	coord := &keepTerm{}
	coord.lead.Store(true)
	coord.term.Store(1)
	store := &movingConflict{fakeStore: &fakeStore{}, coord: coord}
	rt := newRetained(t, store, coord)
	rt.Scan()
	wantLeads(t, rt, 1)
	writeSP(t, rt, 5)
	ctx := withSaver(t, rt)
	if err := rt.SaveRetained(ctx); !errors.Is(err, ErrNotLeading) {
		t.Errorf("SaveRetained whose retry came after the term moved: %v, want ErrNotLeading", err)
	}
	if n := store.saves.Load(); n != 1 {
		t.Errorf("the store was asked to save %d times, want once (the conflict), not the retry", n)
	}
}

// selfKeeper is a live I/O configuration a test sets up: it runs io, is
// current or not, and calls onRetained when asked what to keep.
type selfKeeper struct {
	io         *retain.IOState
	current    atomic.Bool
	onRetained func()
}

func (k *selfKeeper) RetainedIO() *retain.IOState {
	if f := k.onRetained; f != nil {
		f()
	}
	return k.io
}
func (k *selfKeeper) IOCurrent(*retain.IOState) bool                   { return k.current.Load() }
func (k *selfKeeper) RestoreIO(context.Context, *retain.IOState) error { return nil }
func (k *selfKeeper) IOUnreadable(error)                               {}
func (k *selfKeeper) IOSaved(*retain.IOState)                          {}

// With a live I/O configuration the edge reads the store once, for the
// I/O restore and the takeover alike; a self-load uses that read, and the
// state it applies has the read's I/O configuration (what the edge
// re-applied), not a later read's. self_load_rereads_store turns it red.
func TestASelfLoadUsesTheEdgesReadOfTheStore(t *testing.T) {
	store := &countFile{ownFile: ownFile{&fakeStore{}}}
	k := &selfKeeper{io: keptIO()}
	k.current.Store(true)
	coord := &keepTerm{}
	coord.lead.Store(true)
	coord.term.Store(1)
	rt := newRetained(t, store, coord)
	rt.SetIO(k)
	rt.SetTakeoverFlush(func() (*HotImage, error) { return nil, nil })
	rt.Scan()
	wantLeads(t, rt, 1)
	writeSP(t, rt, 5)
	rt.saveRetained(nil)
	writeSP(t, rt, 7)
	var applied []retain.State
	selfLoadHook = func(st retain.State) { applied = append(applied, st) }
	t.Cleanup(func() { selfLoadHook = nil })

	coord.lead.Store(false)
	rt.Scan()
	k.current.Store(false) // the edge re-applies what it reads
	coord.term.Store(2)
	coord.lead.Store(true)
	before := store.loads.Load()
	rt.Scan() // the edge reads the store and starts the restore
	if _, lead := rt.LeadingTerm(); lead {
		t.Fatal("took over before the I/O restore: the case proves nothing")
	}
	// Tell a later read from the edge's.
	store.mu.Lock()
	store.state.IO = &retain.IOState{Units: map[string]retain.IOUnit{"modbus/DEV_B": {Base: "x", Hash: "later"}}}
	store.mu.Unlock()
	waitFor(t, "the takeover", func() bool { rt.Scan(); _, lead := rt.LeadingTerm(); return lead })
	if n := store.loads.Load() - before; n != 1 {
		t.Errorf("the store was read %d times for this edge, want once", n)
	}
	if len(applied) != 1 {
		t.Fatalf("%d self-loads, want one", len(applied))
	}
	if io := applied[0].IO; io == nil || io.Units["modbus/DEV_A"].Hash != "h" {
		t.Errorf("the self-load's I/O configuration is %+v, want the edge's read (DEV_A)", io)
	}
	if got := rt.Tags().Real("SP"); got != 7 {
		t.Errorf("SP = %v, want 7", got)
	}
}

// A term that moves while a self-load takeover runs: the takeover is for
// the term sampled before it (#1788), the next tick takes over again, and
// that one goes on from memory too, so the write is still kept.
func TestATermThatMovesDuringASelfLoadTakesOverFromMemoryAgain(t *testing.T) {
	store := ownFile{&fakeStore{}}
	k := &selfKeeper{}
	k.current.Store(true)
	coord := &keepTerm{}
	coord.lead.Store(true)
	coord.term.Store(1)
	rt := newRetained(t, store, coord)
	rt.SetIO(k)
	rt.SetTakeoverFlush(func() (*HotImage, error) { return nil, nil })
	rt.Scan()
	writeSP(t, rt, 5)
	rt.saveRetained(nil)
	writeSP(t, rt, 7)
	coord.lead.Store(false)
	rt.Scan()
	var moved atomic.Bool
	k.onRetained = func() { // asked by the self-load's snapshot, under leadMu
		if !moved.Swap(true) {
			coord.term.Store(3)
		}
	}
	coord.term.Store(2)
	coord.lead.Store(true)
	rt.Scan()
	if !moved.Load() {
		t.Fatal("the self-load never asked the keeper: the case proves nothing")
	}
	wantLeads(t, rt, 2)
	if err := rt.TakenOver(); !errors.Is(err, ErrTakeoverPending) {
		t.Errorf("the write gate after a takeover for term 2 in term 3: %v, want ErrTakeoverPending", err)
	}
	rt.Scan()
	wantLeads(t, rt, 3)
	if got := rt.Tags().Real("SP"); got != 7 {
		t.Fatalf("SP = %v after the second takeover, want 7", got)
	}
	if !rt.LastTakeover().RetainFromSelf {
		t.Error("the second takeover did not go on from memory")
	}
}

// Memory that cannot be encoded (or decoded) is not taken over from: the
// takeover loads the store, as before.
func TestASelfLoadThatCannotEncodeLoadsTheStore(t *testing.T) {
	for _, which := range []string{"encode", "decode"} {
		t.Run(which, func(t *testing.T) {
			rt, coord, _ := newPairMember(t)
			writeSP(t, rt, 5)
			rt.saveRetained(nil)
			writeSP(t, rt, 7)
			if which == "encode" {
				selfMarshal = func(any) ([]byte, error) { return nil, errors.New("no") }
			} else {
				selfUnmarshal = func([]byte, any) error { return errors.New("no") }
			}
			t.Cleanup(func() { selfMarshal, selfUnmarshal = json.Marshal, json.Unmarshal })
			retakeover(t, rt, coord, 2, true)
			if got := rt.Tags().Real("SP"); got != 5 {
				t.Fatalf("SP = %v, want the store's 5", got)
			}
			if rt.LastTakeover().RetainFromSelf || rt.RetainOnlyInMemory() {
				t.Error("a takeover that loaded the store reports going on from memory")
			}
		})
	}
}

// A takeover from memory says so: its report (RetainFromSelf), and its
// values held only in memory (RetainOnlyInMemory) until the saver's next
// write, its next tick. self_load_unreported
// turns it red.
func TestASelfLoadIsReportedAndSavedAtTheNextTick(t *testing.T) {
	rt, coord, store := newPairMember(t)
	writeSP(t, rt, 5)
	last := rt.saveRetained(nil)
	retakeover(t, rt, coord, 2, true) // nothing written since the save
	if !rt.LastTakeover().RetainFromSelf {
		t.Error("the report of a takeover from memory lacks RetainFromSelf")
	}
	if !rt.RetainOnlyInMemory() {
		t.Error("RetainOnlyInMemory is false after a takeover from memory, before any save")
	}
	// The saver's tick, no value changed since its last write: it writes
	// (the file is marked with the term it leads in, new since).
	_, saves := store.snapshot()
	enc, err := rt.saveRetainedErr(last)
	if err != nil {
		t.Fatal(err)
	}
	if _, n := store.snapshot(); n != saves+1 {
		t.Fatalf("%d saves at the tick after a takeover from memory, want one", n-saves)
	}
	if rt.RetainOnlyInMemory() {
		t.Error("RetainOnlyInMemory still true after a save")
	}
	if _, err := rt.saveRetainedErr(enc); err != nil {
		t.Fatal(err)
	}
	if _, n := store.snapshot(); n != saves+1 {
		t.Errorf("the next tick, nothing changed, saved again")
	}
}
