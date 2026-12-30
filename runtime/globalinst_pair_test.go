//go:build !js

package runtime

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/lang/ir"
)

// Global block instances on a pair (#1661): carried in the state image,
// their clock slots rebased and their tickets forgotten at a hot takeover,
// reset at a cold one, as a program's local instances are.

const giLib = `FUNCTION_BLOCK Cnt
VAR_INPUT IN : BOOL; LIM : DINT := 3; END_VAR
VAR_OUTPUT N : DINT; Q : BOOL; END_VAR
VAR prev : BOOL; END_VAR
IF IN AND NOT prev THEN N := N + 1; END_IF;
prev := IN;
Q := N >= LIM;
END_FUNCTION_BLOCK
`

// giMain calls the three global instances: a running timer, a counter of
// its own toggles, and a WRITE of Sd it posts on Req's rising edge while
// Talk (an input, each controller's own reading) is TRUE.
const giMain = `PROGRAM Main
VAR_EXTERNAL Run : BOOL; Talk : BOOL; Req : BOOL; Sd : INT; GT : TON; GC : Cnt; GW : WRITE; END_VAR
VAR tog : BOOL; END_VAR
GT(IN := Run, PT := T#1h);
tog := NOT tog;
GC(IN := tog);
IF Talk THEN GW(REQ := Req, ID := 'peer', VAR_1 := 'x', SD_1 := Sd); END_IF;
END_PROGRAM`

// giAux reads the counter and writes one of its inputs: a non-caller.
const giAux = `PROGRAM Aux
VAR_EXTERNAL GC : Cnt; Seen : DINT; END_VAR
VAR k : DINT; END_VAR
k := k + 1;
Seen := GC.N;
GC.LIM := 1000;
END_PROGRAM`

// giMods makes a hot rig's runtimes hold the three global instances, GC
// retained, and gives each its own channel "peer" from mk (the leader's
// first: New runs it first).
func giMods(mk func() ChannelIO, retainGC bool) func(*Options) {
	return func(o *Options) {
		o.Libraries = []string{giLib}
		for i := range o.Tasks {
			o.Tasks[i].Program = giAux
			o.Tasks[i].Libraries = []string{giLib}
		}
		for i, d := range o.Tags {
			if d.Name == "Talk" {
				o.Tags[i] = Input("Talk", Init(false))
			}
		}
		gc := TagDef{Name: "GC", Role: RoleState, Type: "Cnt", Retain: retainGC}
		o.Tags = append(o.Tags,
			TagDef{Name: "GT", Role: RoleState, Type: "TON"}, gc,
			TagDef{Name: "GW", Role: RoleState, Type: "WRITE"},
			State("Seen", int64(0)), State("Req", false), TagDef{Name: "Sd", Role: RoleState, Type: "INT", Init: 5})
		if mk != nil {
			o.Channels = []Channel{{Name: "peer", Channel: mk()}}
		}
	}
}

// stuckChannel's writes never finish until the test ends: a WRITE stays in
// flight on the leader.
type stuckChannel struct {
	recChannel
	gate chan struct{}
}

func (c *stuckChannel) Write(ctx context.Context, v string, d ir.Value, e string) error {
	c.recChannel.Write(ctx, v, d, e)
	select {
	case <-c.gate:
	case <-ctx.Done():
	}
	return nil
}

// instSlot is a member of the global instance tag holds in rt's store.
func instSlot(t *testing.T, rt *Runtime, tag, member string) ir.Value {
	t.Helper()
	v, err := rt.Tags().ReadGlobal(tag)
	if err != nil || v.Kind != ir.TypeFB || v.FB == nil {
		t.Fatalf("%s = %+v, %v; want a block instance", tag, v, err)
	}
	i, ok := v.FB.Def.SlotOf(member)
	if !ok {
		t.Fatalf("%s has no %s", tag, member)
	}
	return v.FB.Slots[i]
}

// valChannel records each value written to it, in order.
type valChannel struct {
	mu   sync.Mutex
	vals []ir.Value
}

func (c *valChannel) Read(context.Context, string, ir.Value, string) (ir.Value, error) {
	return ir.Value{}, nil
}

func (c *valChannel) Write(_ context.Context, _ string, d ir.Value, _ string) error {
	c.mu.Lock()
	c.vals = append(c.vals, d)
	c.mu.Unlock()
	return nil
}

func (c *valChannel) Close() error { return nil }

func (c *valChannel) written() []ir.Value {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]ir.Value(nil), c.vals...)
}

func giChannels(t *testing.T) (mk func() ChannelIO, lead *stuckChannel, stby *valChannel) {
	lead = &stuckChannel{gate: make(chan struct{})}
	t.Cleanup(func() { close(lead.gate) })
	stby = &valChannel{}
	n := 0
	return func() ChannelIO {
		n++
		if n == 1 {
			return lead
		}
		return stby
	}, lead, stby
}

// A hot takeover goes on with the old leader's global instances as with
// its local ones: the timer counts the image's age as elapsed on the new
// leader's clock, the counter goes on with its edge memory, an input a
// non-caller wrote comes too, and a WRITE in flight holds no ticket of the
// old controller's: called again, it ends ERROR with STATUS lost, and is
// not sent again (#1661, naut-lead's (5b)).
func TestHotTakeoverCarriesGlobalInstances(t *testing.T) {
	mk, leadCh, stbyCh := giChannels(t)
	r := newHotRig(t, giMain, giMain, giMods(mk, false))
	if err := r.lead.Tags().WriteGlobal("Talk", ir.BoolVal(true)); err != nil { // the leader's reading
		t.Fatal(err)
	}
	if err := r.lead.Tags().WriteGlobal("Req", ir.BoolVal(true)); err != nil {
		t.Fatal(err)
	}
	r.stream(t, 28) // 30 scans after the first: the timer has run 3 s
	// The channel's worker takes the write on its own goroutine.
	for deadline := time.Now().Add(5 * time.Second); leadCh.count() == 0 && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	if leadCh.count() != 1 {
		t.Fatalf("the leader sent %d writes, want the 1 still in flight", leadCh.count())
	}
	if b, tk := instSlot(t, r.lead, "GW", "BUSY"), instSlot(t, r.lead, "GW", "_ticket"); !b.B || tk.I == 0 {
		t.Fatalf("the leader's WRITE: BUSY %v ticket %d; want in flight", b.B, tk.I)
	}
	// Each section carries its tags: the caller's task the instances it
	// calls, so the copy is of one instant with its frame.
	main := r.lead.carried.index[ir.NameKey("GC")]
	if !slices_contains(r.img.Tasks[0].Tags.Idx, main) {
		t.Errorf("the main task's image section %v does not carry GC (place %d)", r.img.Tasks[0].Tags.Idx, main)
	}
	leadET := instSlot(t, r.lead, "GT", "ET").I
	leadN := instSlot(t, r.lead, "GC", "N").I
	leadPrev := instSlot(t, r.lead, "GC", "prev").B
	if leadET < 2000 || leadN < 10 {
		t.Fatalf("leader at the image: GT.ET %d GC.N %d", leadET, leadN)
	}
	r.sc.step(700 * time.Millisecond)

	rep := r.takeOver(t)
	if !rep.Hot {
		t.Fatalf("takeover: %+v, want hot", rep)
	}
	if len(rep.InstancesReset) != 0 {
		t.Errorf("instances reset %q: the image held every one", rep.InstancesReset)
	}
	if et := instSlot(t, r.stby, "GT", "ET").I; et != leadET+700 {
		t.Errorf("GT.ET %d on the first hot scan, want %d: the image's %d plus its 700 ms age, on the new leader's clock", et, leadET+700, leadET)
	}
	// tog goes on from the frame: the first scan counts an edge only when
	// the image's prev was FALSE.
	want := leadN
	if !leadPrev {
		want++
	}
	if n := instSlot(t, r.stby, "GC", "N").I; n != want {
		t.Errorf("GC.N %d on the first hot scan, want %d: the image's %d and its edge memory prev=%v", n, want, leadN, leadPrev)
	}
	if lim := instSlot(t, r.stby, "GC", "LIM").I; lim != 1000 {
		t.Errorf("GC.LIM %d, want the 1000 the non-caller wrote", lim)
	}
	// Talk is FALSE here: the WRITE is not called, so the store shows what
	// the takeover installed.
	if tk := instSlot(t, r.stby, "GW", "_ticket").I; tk != 0 {
		t.Errorf("GW._ticket %d after the hot takeover, want 0: the old controller's ticket names nothing here", tk)
	}
	if err := r.stby.Tags().WriteGlobal("Talk", ir.BoolVal(true)); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		r.sc.step(100 * time.Millisecond)
		r.stby.Scan()
	}
	if e, st, b := instSlot(t, r.stby, "GW", "ERROR"), instSlot(t, r.stby, "GW", "STATUS"), instSlot(t, r.stby, "GW", "BUSY"); !e.B || st.I != ir.CommLost || b.B {
		t.Errorf("GW after the takeover: ERROR %v STATUS %d BUSY %v; want TRUE, %d (lost), FALSE", e.B, st.I, b.B, ir.CommLost)
	}
	// A positive control, so the old WRITE not being sent is seen, not
	// waited for: a fresh WRITE of another value on the new leader. The
	// channel takes requests in order, so an old write still queued would
	// reach it first, or beside it.
	for _, req := range []bool{false, true} {
		if err := r.stby.Tags().WriteGlobal("Req", ir.BoolVal(req)); err != nil {
			t.Fatal(err)
		}
		if err := r.stby.Tags().WriteGlobal("Sd", ir.IntVal(42)); err != nil {
			t.Fatal(err)
		}
		r.sc.step(100 * time.Millisecond)
		r.stby.Scan()
	}
	for deadline := time.Now().Add(5 * time.Second); len(stbyCh.written()) == 0 && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	for range 3 { // the WRITE polls its outcome
		r.sc.step(100 * time.Millisecond)
		r.stby.Scan()
	}
	if w := stbyCh.written(); len(w) != 1 || w[0].I != 42 {
		t.Errorf("the new leader wrote %v; want only the fresh 42: the old leader's WRITE (5) must not be sent again", w)
	}
	if d, e := instSlot(t, r.stby, "GW", "DONE"), instSlot(t, r.stby, "GW", "ERROR"); !d.B || e.B {
		t.Errorf("the fresh WRITE: DONE %v ERROR %v, want done", d.B, e.B)
	}
}

func slices_contains(s []int, v int) bool {
	for _, e := range s {
		if e == v {
			return true
		}
	}
	return false
}

// A cold takeover resets a global instance with the frames: a controller
// that led before does not go on from its own earlier leadership's timer
// (an outage-old start time) or counter. A retained one comes back from
// the retain store, edge memory included (#1661).
func TestColdTakeoverResetsGlobalInstances(t *testing.T) {
	r := newHotRig(t, giMain, giMain, giMods(nil, true))
	r.flush = func() (*HotImage, error) { return nil, nil } // no image: cold
	// The standby leads first (term 4), cold, and runs 2 s.
	r.takeOver(t)
	for range 20 {
		r.sc.step(100 * time.Millisecond)
		r.stby.Scan()
	}
	if et := instSlot(t, r.stby, "GT", "ET").I; et < 2000 {
		t.Fatalf("GT.ET %d after 2 s of leading", et)
	}
	n, prev := instSlot(t, r.stby, "GC", "N").I, instSlot(t, r.stby, "GC", "prev").B
	if _, err := r.stby.saveRetainedErr(nil); err != nil {
		t.Fatal(err)
	}
	// It loses the lease, stands by an hour, and leads again (term 5).
	r.coord.lead.Store(false)
	r.stby.Scan()
	r.sc.step(time.Hour)
	r.coord.term.Store(5)
	r.coord.lead.Store(true)
	for {
		r.stby.Scan()
		if term, lead := r.stby.LeadingTerm(); lead && term == 5 {
			break
		}
	}
	if rep := r.stby.LastTakeover(); rep.Hot {
		t.Fatalf("takeover %+v, want cold", rep)
	}
	if et := instSlot(t, r.stby, "GT", "ET").I; et != 0 {
		t.Errorf("GT.ET %d on the first cold scan, want 0: a cold takeover starts a timer over, as it does a local one", et)
	}
	// The retained counter: N and prev as saved; tog started over (FALSE,
	// so the first scan's IN is TRUE: an edge only if prev was FALSE).
	want := n
	if !prev {
		want++
	}
	if got := instSlot(t, r.stby, "GC", "N").I; got != want {
		t.Errorf("retained GC.N %d after the cold takeover, want %d (saved %d, prev %v)", got, want, n, prev)
	}
}

// A block laid out differently on the standby (one more internal
// variable) is another set of carried tags: the shadow says so and a
// takeover goes cold, never reading the leader's leaves by the wrong
// layout.
func TestShadowRefusesAGlobalInstanceOfAnotherLayout(t *testing.T) {
	other := func(o *Options) {
		giMods(nil, false)(o)
		lib := strings.Replace(giLib, "VAR prev : BOOL; END_VAR", "VAR prev : BOOL; extra : INT; END_VAR", 1)
		o.Libraries = []string{lib}
		for i := range o.Tasks {
			o.Tasks[i].Libraries = []string{lib}
		}
	}
	lead, err := New(func() Options {
		o := hotOptions(&imgClock{t: time.Unix(1_700_000_000, 0)}, giMain, &memStore{}, nil)
		giMods(nil, false)(&o)
		return o
	}())
	if err != nil {
		t.Fatal(err)
	}
	o := hotOptions(&imgClock{t: time.Unix(1_700_000_000, 0)}, giMain, &memStore{}, nil)
	other(&o)
	stby, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	_, a := lead.CarriedTags()
	_, b := stby.CarriedTags()
	if a == b {
		t.Fatal("one internal variable more leaves the carried tags' layout as it was")
	}
}

// The carried tags of a project with no global instance hash as they did
// before global instances were carried, so a pair of such a project sees
// no layout change from this one.
func TestCarriedLayoutWithoutInstancesUnchanged(t *testing.T) {
	clk := &imgClock{t: time.Unix(1_700_000_000, 0)}
	_, layout := newTagsRuntime(t, clk).CarriedTags()
	if layout != carriedLayoutOnMain {
		t.Errorf("the tags runtime's carried layout is %s, main's was %s", layout, carriedLayoutOnMain)
	}
}

// carriedLayoutOnMain is newTagsRuntime's TagsLayout on main 6045e2ae,
// before global instances were carried.
const carriedLayoutOnMain = "8586e27fb41c2585415fac65"

// An online edit that adds, removes or moves the call of a global instance
// on a pair (naut-lead's (4)): whichever section carries the instance (the
// calling task's, or the store's when no program calls it), the standby's
// copy is the leader's, also in an image taken between the two swaps of a
// move, and a takeover after the edits goes on hot with the instance.
func TestPairCarriesAGlobalInstanceAcrossCallEdits(t *testing.T) {
	r := newHotRig(t, giMain, giMain, giMods(nil, false))
	seq := uint64(0)
	check := func(step string) {
		t.Helper()
		scanBoth(t, r.lead, r.lc, 2)
		img := takeOne(t, r.lead, r.lc)
		seq++
		img.Term, img.Seq, img.Build = 4, seq, "b"
		ret, err := r.lead.ImageRetain(img)
		if err != nil {
			t.Fatal(err)
		}
		img.Retain = ret
		if rep, err := r.sh.Apply(img); err != nil || !rep.InSync() {
			t.Fatalf("%s: shadow apply %+v, %v", step, rep, err)
		}
		want, err := r.lead.Tags().ReadGlobal("GC")
		if err != nil {
			t.Fatal(err)
		}
		got := r.sh.tagsOf()["GC"]
		if a, b := ir.FlattenValueInto(nil, &got), ir.FlattenValueInto(nil, &want); !slicesEqual(a, b) {
			t.Errorf("%s: the standby's GC %v, the leader's %v", step, a, b)
		}
	}
	// The move, as a multi-program activation runs it: Main stops calling
	// first, then Aux starts.
	mainNoCall := strings.Replace(giMain, "GC(IN := tog);", "", 1)
	auxCalls := strings.Replace(giAux, "GC.LIM := 1000;", "GC(IN := (k MOD 2) = 0, LIM := 1000);", 1)
	steps := []struct {
		name, task, src string
	}{
		{"Main stops calling (the move's first swap)", MainTaskName, mainNoCall},
		{"Aux calls (the move's second swap)", "aux", auxCalls},
		{"Aux stops calling (no caller)", "aux", giAux},
		{"Main calls again (added)", MainTaskName, giMain},
		{"the call moves to Aux again", MainTaskName, mainNoCall},
		{"", "aux", auxCalls},
	}
	check("before the edits")
	nBefore := instSlot(t, r.lead, "GC", "N").I
	for _, s := range steps {
		if _, err := r.lead.TaskProgram(s.task).SwapWarm(giLib + s.src); err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
		if s.name != "" {
			check(s.name)
		}
	}
	check("after the move")
	nLead := instSlot(t, r.lead, "GC", "N").I
	if nLead <= nBefore {
		t.Fatalf("GC.N %d after the edits, %d before: Aux's call never counted", nLead, nBefore)
	}
	// The standby runs the same sources, and takes over hot: Aux goes on
	// counting from the leader's N.
	for _, s := range steps {
		if _, err := r.stby.TaskProgram(s.task).SwapWarm(giLib + s.src); err != nil {
			t.Fatalf("standby %s: %v", s.name, err)
		}
	}
	r.stream(t, 4)
	nLead = instSlot(t, r.lead, "GC", "N").I
	if rep := r.takeOver(t); !rep.Hot {
		t.Fatalf("takeover after the edits: %+v, want hot", rep)
	}
	if n := instSlot(t, r.stby, "GC", "N").I; n < nLead || n > nLead+1 {
		t.Errorf("GC.N %d after the takeover, want it to go on from the leader's %d", n, nLead)
	}
}

func slicesEqual(a, b []ir.Leaf) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// giBusy is a runtime whose one program calls n global Cnt instances and a
// TON each scan, every one changing every scan: the worst case for the
// copy each changed instance costs (#1661's release gate).
func giBusy(tb testing.TB, n int) (*Runtime, *imgClock) {
	tb.Helper()
	var decl, body strings.Builder
	tags := []TagDef{}
	for i := range n {
		fmt.Fprintf(&decl, "C%d : Cnt; ", i)
		fmt.Fprintf(&body, "C%d(IN := tog);\n", i)
		tags = append(tags, TagDef{Name: fmt.Sprintf("C%d", i), Role: RoleState, Type: "Cnt"})
	}
	tags = append(tags, TagDef{Name: "GT", Role: RoleState, Type: "TON"})
	src := "PROGRAM Main\nVAR_EXTERNAL " + decl.String() + "GT : TON; END_VAR\nVAR tog : BOOL; END_VAR\ntog := NOT tog;\n" + body.String() + "GT(IN := TRUE, PT := T#1h);\nEND_PROGRAM"
	clk := &imgClock{t: time.Unix(1_700_000_000, 0)}
	rt, err := New(Options{Program: src, Libraries: []string{giLib}, Scan: time.Hour, Clock: clk, Tags: tags})
	if err != nil {
		tb.Fatal(err)
	}
	return rt, clk
}

// Carrying the global instances in the image adds no allocation to the
// scan that copies them: the leaves go into the image's reused buffers
// (naut-lead's (1)). The copy each changed instance's publish costs is the
// release gate's, the same with or without a pair.
func TestImageGlobalInstanceCopyAddsNoAllocation(t *testing.T) {
	rt, clk := giBusy(t, 4)
	rt.Scan()
	keys, _ := rt.CarriedTags()
	if len(keys) != 5 || len(rt.prog.carryIdx) != 5 {
		t.Fatalf("carried %v, the program's %v: want the 4 counters and the timer", keys, rt.prog.carryIdx)
	}
	var img Image
	for range 3 {
		rt.RequestImage()
		clk.step(100 * time.Millisecond)
		rt.Scan()
		rt.TakeImage(&img)
	}
	plain := testing.AllocsPerRun(50, func() { clk.step(time.Millisecond); rt.Scan() })
	asked := testing.AllocsPerRun(50, func() {
		clk.step(time.Millisecond)
		rt.RequestImage()
		rt.Scan()
		rt.prog.takeImage(MainTaskName, &img.Tasks[0], imageStamp(rt.imgRound, 0))
	})
	if asked > plain {
		t.Fatalf("a scan that copies its frame and the global instances allocates %v, a plain scan %v", asked, plain)
	}
}

// BenchmarkPairScanGlobalInstances is a pair leader's scan with an image
// taken every scan, 60 busy global instances. With QUORUM_MUT=
// image_tags_fb_not_carried (build tag quorum_mut) the image leaves them
// out, as before #1661 PR2: the difference is what carrying them costs.
func BenchmarkPairScanGlobalInstances(b *testing.B) {
	rt, clk := giBusy(b, 60)
	var img Image
	for range 3 {
		rt.RequestImage()
		clk.step(100 * time.Millisecond)
		rt.Scan()
		rt.TakeImage(&img)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		clk.step(time.Millisecond)
		rt.RequestImage()
		rt.Scan()
		rt.TakeImage(&img)
	}
}

// giAuxQuiet is an Aux that leaves GC alone.
const giAuxQuiet = `PROGRAM Aux
VAR k : DINT; END_VAR
k := k + 1;
END_PROGRAM`

// A retained global instance that loses its caller in an online edit, so
// that no program writes it, is still carried: in the store's section of
// the image, whose retained tags the retain section would otherwise stand
// for (it holds no block that keeps time). A hot takeover installs the
// image's, not the older one of the retain file (Fable on #1661 PR2).
func TestHotTakeoverCarriesARetainedInstanceThatLostItsCaller(t *testing.T) {
	r := newHotRig(t, giMain, giMain, giMods(nil, true))
	scanBoth(t, r.lead, r.lc, 6)
	// The standby's retain file, as the stream carried it: GC as of now.
	if err := r.store.Save(r.lead.retainState()); err != nil {
		t.Fatal(err)
	}
	filed := instSlot(t, r.lead, "GC", "N").I
	scanBoth(t, r.lead, r.lc, 6)
	mainNoCall := strings.Replace(giMain, "GC(IN := tog);", "", 1)
	for _, rt := range []*Runtime{r.lead, r.stby} {
		if _, err := rt.TaskProgram(MainTaskName).SwapWarm(giLib + mainNoCall); err != nil {
			t.Fatal(err)
		}
		if _, err := rt.TaskProgram("aux").SwapWarm(giLib + giAuxQuiet); err != nil {
			t.Fatal(err)
		}
	}
	r.stream(t, 2)
	leadN := instSlot(t, r.lead, "GC", "N").I
	if leadN <= filed {
		t.Fatalf("GC.N %d at the image, %d in the retain file: the case proves nothing", leadN, filed)
	}
	if rep := r.takeOver(t); !rep.Hot {
		t.Fatalf("takeover: %+v, want hot", rep)
	}
	if n := instSlot(t, r.stby, "GC", "N").I; n != leadN {
		t.Errorf("GC.N %d after the hot takeover, want the image's %d (the retain file holds %d)", n, leadN, filed)
	}
}

// A hot image that holds no copy of a global instance (one that gained
// its caller while the image was being taken) never leaves the new leader
// its own: the instance goes back to its declaration and its retained
// value, as on a cold takeover.
func TestHotTakeoverResetsAnInstanceTheImageLacks(t *testing.T) {
	r := newHotRig(t, giMain, giMain, giMods(nil, true))
	// The standby led once (its own GC counted), then stood by.
	r.stby.Scan() // not leading: nothing
	scanBoth(t, r.lead, r.lc, 6)
	if err := r.store.Save(r.lead.retainState()); err != nil {
		t.Fatal(err)
	}
	filed := instSlot(t, r.lead, "GC", "N").I
	// The standby's own GC, unlike the leader's: written as if its own
	// earlier leadership had counted.
	own := ir.CloneValue(instValue(t, r.stby, "GC"))
	i, _ := own.FB.Def.SlotOf("N")
	own.FB.Slots[i] = ir.IntVal(999)
	r.stby.tags.mu.Lock()
	r.stby.tags.writeLocked("GC", own)
	r.stby.tags.mu.Unlock()
	r.stream(t, 2)
	take := r.flush
	r.flush = func() (*HotImage, error) {
		h, err := take()
		if h != nil && h.tags != nil {
			h.tags.have[r.stby.carried.index[ir.NameKey("GC")]] = false
		}
		return h, err
	}
	rep := r.takeOver(t)
	if !rep.Hot {
		t.Fatalf("takeover: %+v, want hot", rep)
	}
	if want := "GC reset and restored from retain: the image held no copy of it (it gained a caller while the image was taken)"; len(rep.InstancesReset) != 1 || rep.InstancesReset[0] != want {
		t.Errorf("the takeover report's instances reset %q, want [%q]: an operator who sees the count go back has the reason", rep.InstancesReset, want)
	}
	// The retained N, plus at most the first scan's edge.
	if n := instSlot(t, r.stby, "GC", "N").I; n < filed || n > filed+1 {
		t.Errorf("GC.N %d after a hot takeover whose image lacks it, want the retained %d: never the standby's own 999", n, filed)
	}
}

func instValue(t *testing.T, rt *Runtime, tag string) ir.Value {
	t.Helper()
	v, err := rt.Tags().ReadGlobal(tag)
	if err != nil || v.Kind != ir.TypeFB {
		t.Fatalf("%s = %+v, %v", tag, v, err)
	}
	return v
}

// The instance travels with its caller's frame only (Fable on #1661 PR2):
// a non-caller that writes an input and copies after the caller has run
// on does not carry a newer instance than the caller's frame. Here Aux
// copies first, Main last (so it is not asked again), Main scans on, and
// Aux's second copy comes after: the image's GC is Main's.
func TestImageCarriesAnInstanceWithItsCallersFrame(t *testing.T) {
	r := newHotRig(t, giMain, giMain, giMods(nil, false))
	scanBoth(t, r.lead, r.lc, 3)
	r.lead.RequestImage()
	r.lc.step(10 * time.Millisecond)
	if err := r.lead.ScanTask("aux"); err != nil { // Aux's copy
		t.Fatal(err)
	}
	r.lc.step(10 * time.Millisecond)
	r.lead.Scan() // Main's copy, the last: Aux is asked again
	atCopy := ir.CloneValue(instValue(t, r.lead, "GC"))
	img := &Image{}
	if r.lead.TakeImage(img) {
		t.Fatal("an image after the first round: the case proves nothing")
	}
	r.lc.step(10 * time.Millisecond)
	r.lead.Scan() // Main runs on: GC changes (tog, prev)
	r.lc.step(10 * time.Millisecond)
	if err := r.lead.ScanTask("aux"); err != nil { // Aux's second copy
		t.Fatal(err)
	}
	if !r.lead.TakeImage(img) {
		t.Fatal("no image")
	}
	if now := instValue(t, r.lead, "GC"); slicesEqual(ir.FlattenValueInto(nil, &now), ir.FlattenValueInto(nil, &atCopy)) {
		t.Fatal("GC did not change after Main's copy: the case proves nothing")
	}
	img.Term, img.Seq, img.Build = 4, 1, "b"
	if rep, err := r.sh.Apply(img); err != nil || !rep.InSync() {
		t.Fatalf("apply: %+v, %v", rep, err)
	}
	got := r.sh.tagsOf()["GC"]
	if !slicesEqual(ir.FlattenValueInto(nil, &got), ir.FlattenValueInto(nil, &atCopy)) {
		t.Errorf("the image's GC is not Main's as of its frame copy: a non-caller's later copy won")
	}
}

// A caller's commit does not publish over an instance replaced whole
// under its scan (a takeover's reset or install, run in another task's
// gate): that value stands, and the next scan steps it (Fable on #1661
// PR2).
func TestCallerCommitKeepsAReplacedInstance(t *testing.T) {
	rt, _ := giBusy(t, 1)
	rt.Scan()
	rt.Scan()
	v := newScanView(rt.tags)
	v.setCalls([]string{"C0"}, instanceDefs(rt.prog.prog))
	v.snapshot([]string{"C0"})
	o := v.owned["C0"]
	n, _ := o.def.SlotOf("N")
	o.work.Slots[n] = ir.IntVal(77) // this scan's step
	rt.resetInstances()             // another task's gate, under the scan
	v.commit()
	if got := instSlot(t, rt, "C0", "N").I; got != 0 {
		t.Errorf("C0.N %d after the commit, want the reset's 0: the scan's step of the replaced instance was published over it", got)
	}
	v.snapshot([]string{"C0"})
	if w := v.owned["C0"].work.Slots[n].I; w != 0 {
		t.Errorf("the next scan steps N %d, want the reset's 0", w)
	}
}
