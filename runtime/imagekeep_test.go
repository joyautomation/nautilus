package runtime

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/lang/ir"
)

// Images taken while a scan runs (imagekeep.go).

// haltClock stops the first read after arm, which is the LOCAL_TIME in the
// middle of midMain: the scan stands still there, half done.
type haltClock struct {
	imgClock
	arm     chan struct{} // holds one token while armed
	in, out chan struct{}
}

func newHaltClock() *haltClock {
	return &haltClock{imgClock: imgClock{t: time.Unix(1_700_000_000, 0)}, arm: make(chan struct{}, 1), in: make(chan struct{}), out: make(chan struct{})}
}

func (c *haltClock) Now() time.Time {
	select {
	case <-c.arm:
		c.in <- struct{}{}
		<-c.out
	default:
	}
	return c.imgClock.Now()
}

// midMain assigns its tags and half its locals, reads the clock, then does
// the rest, so a frame read in the middle has a <> b. N is counted (and
// reset by an operator), Lim clamped, Setpoint retained and written by no
// program, Mode neither.
const midMain = `PROGRAM Main
VAR_EXTERNAL N : INT; Lim : INT; Seen : INT; Setpoint : REAL; Mode : INT; END_VAR
VAR a : DINT; b : DINT; clk : LOCAL_TIME; tmr : TON; END_VAR
VAR RETAIN runs : DINT; END_VAR
a := a + 1;
runs := runs + 1;
N := N + 1;
IF Lim > 100 THEN Lim := 100; END_IF;
clk();
tmr(IN := TRUE, PT := T#1h);
Seen := N;
b := b + 1;
END_PROGRAM`

func midMods(o *Options) {
	o.Tags = append(o.Tags, State("N", int64(0)), State("Seen", int64(0)), Setpoint("Lim", int64(50), Retained()))
}

// midRig is a hotRig whose leader's main scan can be stopped half way.
type midRig struct {
	*hotRig
	hc   *haltClock
	done chan struct{}
}

func newMidRig(t *testing.T, main string) *midRig {
	t.Helper()
	m := &midRig{hotRig: newHotRig(t, main, main, midMods), hc: newHaltClock()}
	o := hotOptions(m.hc, main, &memStore{}, nil)
	midMods(&o)
	var err error
	if m.lead, err = New(o); err != nil {
		t.Fatal(err)
	}
	m.lc = &m.hc.imgClock
	return m
}

// scans runs n scans, the last one's end copied for the stream.
func (m *midRig) scans(t *testing.T, n int) {
	t.Helper()
	scanBoth(t, m.lead, m.lc, n-1)
	m.lead.RequestImage()
	scanBoth(t, m.lead, m.lc, 1)
}

// halt starts a scan of main and returns once it stands in the middle.
func (m *midRig) halt(t *testing.T) {
	t.Helper()
	m.lc.step(100 * time.Millisecond)
	m.done = make(chan struct{})
	m.hc.arm <- struct{}{}
	go func() { defer close(m.done); _ = m.lead.TaskProgram(MainTaskName).Run(m.lead.Tags()) }()
	select {
	case <-m.hc.in:
	case <-time.After(5 * time.Second):
		t.Fatal("setup: the scan never reached the middle")
	}
}

func (m *midRig) end() { m.hc.out <- struct{}{}; <-m.done }

// image takes one image as the stream does, never waiting for a scan.
func (m *midRig) image(t *testing.T, term uint64) *Image {
	t.Helper()
	img := &Image{}
	if !m.tryImage(t, img) {
		t.Fatal("no image while a scan runs")
	}
	img.Term, img.Build = term, "b"
	return img
}

func (m *midRig) tryImage(t *testing.T, img *Image) bool {
	t.Helper()
	m.lead.RequestImage()
	for range 5 {
		if m.lead.TakeImage(img) {
			got := make(chan error, 1)
			go func() {
				ret, err := m.lead.ImageRetain(img)
				img.Retain = ret
				got <- err
			}()
			select {
			case err := <-got:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("the retain section waits for the scan in progress")
			}
			return true
		}
		m.lead.CopyIdleTasks(0, time.Hour)
		m.lead.KeepImagesMoving(0, 0)
	}
	return false
}

// write is an operator's, through the front door.
func operatorWrite(t *testing.T, rt *Runtime, tag string, v any) {
	t.Helper()
	if errs := rt.Tags().Write([]WriteOp{{Path: tag, Value: v}}); errs[0] != nil {
		t.Fatal(errs[0])
	}
}

// midState is what a controller holds that the next scan goes on from.
func midState(t *testing.T, rt *Runtime) map[string]any {
	t.Helper()
	p := rt.TaskProgram(MainTaskName)
	out := map[string]any{}
	for _, n := range []string{"a", "b", "runs"} {
		out[n] = local(t, p, n).I
	}
	for _, n := range []string{"N", "Lim", "Seen", "Mode", "Setpoint"} {
		v, err := rt.Tags().ReadGlobal(n)
		if err != nil {
			t.Fatal(err)
		}
		out[n] = plain(v)
	}
	return out
}

// What a standby goes on with, after its leader died in the middle of a scan
// in which an operator wrote, is what one controller goes on with whose
// operator wrote just before that scan: the scan that died never happened,
// the write did. The writes: a tag the program counts in that very scan, one
// it clamps, a retained one and a plain one no program writes. And where the
// program and the operator both write N, the operator's stands, as it does
// on one controller that lives on (outside.go): both count on from it.
func TestMidScanImageIsAStateOneControllerCouldBeIn(t *testing.T) {
	writes := func(rt *Runtime) {
		operatorWrite(t, rt, "N", int64(1000))
		operatorWrite(t, rt, "Lim", int64(70))
		operatorWrite(t, rt, "Mode", int64(7))
		operatorWrite(t, rt, "Setpoint", 9.5)
	}
	m := newMidRig(t, midMain)
	m.scans(t, 4)
	m.halt(t)
	writes(m.lead)
	img := m.image(t, 4)
	if rep, err := m.sh.Apply(img); err != nil || !rep.InSync() {
		t.Fatalf("shadow apply: %+v, %v", rep, err)
	}
	m.hotRig.img = img
	// The retained tags come through the standby's own file, which a pair's
	// flush writes (CarryRetained).
	if err := json.Unmarshal(img.Retain, &m.store.st); err != nil {
		t.Fatal(err)
	}
	if rep := m.takeOver(t); !rep.Hot {
		t.Fatalf("takeover %+v, want hot", rep)
	}
	pair := midState(t, m.stby)

	// One controller, the same writes between scans 4 and 5.
	one := newMidRig(t, midMain)
	scanBoth(t, one.lead, one.lc, 4)
	writes(one.lead)
	scanBoth(t, one.lead, one.lc, 1)
	if want := midState(t, one.lead); !reflect.DeepEqual(pair, want) {
		t.Errorf("after the takeover's first scan %v\nwant one controller's %v", pair, want)
	}

	// The same leader, had it lived: N counts on from the operator's value.
	m.end()
	if got := globalI(t, m.lead, "N"); got != 1000 {
		t.Fatalf("N %d after the scan it was written in, want the operator's 1000", got)
	}
	scanBoth(t, m.lead, m.lc, 1)
	if got := globalI(t, m.lead, "N"); got != 1001 || pair["N"] != plain(ir.IntVal(got)) {
		t.Errorf("N %d on the leader that lived, %v on the new leader; want 1001 on both", got, pair["N"])
	}
}

// An image in the middle of a scan holds nothing of that scan: its frame,
// its retained locals and its tags are those of the scan before.
func TestMidScanImageHoldsNothingOfTheScanInProgress(t *testing.T) {
	m := newMidRig(t, midMain)
	m.scans(t, 4)
	m.halt(t)
	defer m.end()
	img := m.image(t, 4)
	if rep, err := m.sh.Apply(img); err != nil || !rep.InSync() {
		t.Fatalf("shadow apply: %+v, %v", rep, err)
	}
	f, nowMs := m.sh.frameOf(MainTaskName)
	p := m.stby.TaskProgram(MainTaskName)
	if a, b := f.Slots[slotOf(t, p, "a")].I, f.Slots[slotOf(t, p, "b")].I; a != 4 || b != 4 {
		t.Errorf("a %d, b %d in the image; want both 4, the last whole scan's", a, b)
	}
	if v := m.sh.tagsOf()[ir.NameKey("N")]; v.I != 4 {
		t.Errorf("N %d in the image, want 4", v.I)
	}
	if want := img.TagsNowMs - 100; nowMs != want {
		t.Errorf("the frame's time %d, want its own copy's %d, a scan before the image's", nowMs, want)
	}
	if !strings.Contains(string(img.Retain), `"runs":4`) {
		t.Errorf("retain section %s, want runs 4 as in the frame", img.Retain)
	}
}

// A scan that commits between the look at the frame and the look at the
// tags gives no image: never its tags with the frame of the scan before. The
// image that follows has the scan's own frame.
func TestMidScanImageNeverMixesTwoScans(t *testing.T) {
	m := newMidRig(t, midMain)
	m.scans(t, 4)
	m.halt(t)
	m.lead.RequestImage()
	img := &Image{}
	for range 3 {
		m.lead.CopyIdleTasks(0, time.Hour)
		m.lead.KeepImagesMoving(0, 0)
		if m.lead.imgPhase == 1 {
			break
		}
		if m.lead.TakeImage(img) {
			t.Fatal("setup: an image before the scan ended")
		}
	}
	p := m.lead.TaskProgram(MainTaskName)
	// The end of the scan, all but the copy it makes: the commit is in, the
	// copy is not.
	p.img.want.Store(false)
	p.img.keep.Store(false)
	m.end()
	for range 3 {
		if m.lead.TakeImage(img) {
			frame, tags := img.Tasks[0].Leaves, img.Tasks[0].Tags
			t.Fatalf("an image of the frame of scan %d with tags %v (frame %v)", img.Tasks[0].Scans, tags.Leaves, frame)
		}
	}
	got := m.image(t, 4)
	if _, err := m.sh.Apply(got); err != nil {
		t.Fatal(err)
	}
	f, _ := m.sh.frameOf(MainTaskName)
	if a, n := f.Slots[slotOf(t, p, "a")].I, m.sh.tagsOf()[ir.NameKey("N")].I; a != 5 || n != 5 {
		t.Errorf("the next image: a %d, N %d; want 5 and 5", a, n)
	}
}

// A kept copy older than the scan before the one in progress goes with the
// tags copied with it; the tags no program writes are the store's now.
func TestMidScanImageOfAnOlderCopyKeepsItsTags(t *testing.T) {
	m := newMidRig(t, midMain)
	m.lead.RequestImage()
	scanBoth(t, m.lead, m.lc, 2)
	m.image(t, 4) // the copy of scan 2 is kept
	scanBoth(t, m.lead, m.lc, 3)
	m.halt(t)
	defer m.end()
	operatorWrite(t, m.lead, "N", int64(1000))
	operatorWrite(t, m.lead, "Mode", int64(7))
	img := m.image(t, 4)
	if _, err := m.sh.Apply(img); err != nil {
		t.Fatal(err)
	}
	f, _ := m.sh.frameOf(MainTaskName)
	tags := m.sh.tagsOf()
	a, n := f.Slots[slotOf(t, m.stby.TaskProgram(MainTaskName), "a")].I, tags[ir.NameKey("N")].I
	if a != n || a > 3 {
		t.Errorf("a %d, N %d; want both of the kept copy's scan", a, n)
	}
	if v := tags[ir.NameKey("Mode")].I; v != 7 {
		t.Errorf("Mode %d, want the operator's 7", v)
	}
}

// The end of a long scan is copied though no image was asked for then: the
// next image, in the middle of the scan that follows at once, needs it.
func TestMidScanImageAfterALongScanIsOfThatScan(t *testing.T) {
	m := newMidRig(t, midMain)
	m.lead.RequestImage()
	scanBoth(t, m.lead, m.lc, 2)
	m.halt(t)
	m.image(t, 4)
	time.Sleep(longScan + 10*time.Millisecond)
	m.end() // nothing is asked for now
	m.halt(t)
	defer m.end()
	operatorWrite(t, m.lead, "N", int64(1000))
	img := m.image(t, 4)
	if _, err := m.sh.Apply(img); err != nil {
		t.Fatal(err)
	}
	f, _ := m.sh.frameOf(MainTaskName)
	if a := f.Slots[slotOf(t, m.stby.TaskProgram(MainTaskName), "a")].I; a != 3 {
		t.Errorf("a %d, want 3, the scan before the one in progress", a)
	}
	if v := m.sh.tagsOf()[ir.NameKey("N")].I; v != 1000 {
		t.Errorf("N %d, want the operator's 1000", v)
	}
}

// Until its first scan ends, a program whose frame was reset (a cold
// takeover) or edited has no copy to go in, and the image waits.
func TestMidScanImageNeedsACopyOfTheFrameThatRuns(t *testing.T) {
	for what, change := range map[string]func(*testing.T, *Program){
		"reset": func(_ *testing.T, p *Program) { p.ResetFrame() },
		"edit": func(t *testing.T, p *Program) {
			if _, err := p.SwapWarm(strings.Replace(midMain, "b := b + 1;", "b := b + 2;", 1)); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(what, func(t *testing.T) {
			m := newMidRig(t, midMain)
			m.lead.RequestImage()
			scanBoth(t, m.lead, m.lc, 3)
			m.image(t, 4)
			change(t, m.lead.TaskProgram(MainTaskName))
			m.halt(t)
			if m.tryImage(t, &Image{}) {
				t.Error("an image with a frame that is gone")
			}
			m.end()
			if !m.tryImage(t, &Image{}) {
				t.Error("no image once the first scan ended")
			}
		})
	}
}

// A hot takeover's first scan has a copy to go in: the frame it installed.
func TestMidScanImageInAHotTakeoversFirstScan(t *testing.T) {
	r := newHotRig(t, hotMain, hotMain)
	r.stream(t, 3)
	if rep := r.takeOver(t); !rep.Hot {
		t.Fatalf("%+v", rep)
	}
	for _, np := range r.stby.namedPrograms() {
		k := np.prog.img.kept
		if k.prog == nil || k.gen != np.prog.img.gen || k.run+1 != np.prog.runs.Load() {
			t.Errorf("%s: no copy kept of the frame its first scan began with", np.name)
		}
	}
}

// hot-max-age counts the image's oldest frame: an image just taken in the
// middle of a 3 s scan holds a frame 3 s old.
func TestHotMaxAgeCountsTheOldestFrame(t *testing.T) {
	for _, c := range []struct {
		max time.Duration
		hot bool
	}{{2 * time.Second, false}, {4 * time.Second, true}} {
		m := newMidRig(t, midMain)
		m.lead.RequestImage()
		scanBoth(t, m.lead, m.lc, 3)
		m.halt(t)
		m.lc.step(3 * time.Second)
		img := m.image(t, 4)
		m.end()
		if _, err := m.sh.Apply(img); err != nil {
			t.Fatal(err)
		}
		m.hotRig.img = img
		m.flush = m.take(c.max, nil)
		rep := m.takeOver(t)
		if rep.Hot != c.hot || !c.hot && !strings.Contains(rep.Reason, "oldest task state") {
			t.Errorf("hot-max-age %s: %+v, want hot %v", c.max, rep, c.hot)
		}
	}
}

// Between scans the stream's retain section is the saver's, byte for byte.
func TestImageRetainIsTheSavers(t *testing.T) {
	m := newMidRig(t, midMain)
	m.lead.RequestImage()
	scanBoth(t, m.lead, m.lc, 3)
	img := m.image(t, 4)
	want, err := m.lead.RetainImage()
	if err != nil {
		t.Fatal(err)
	}
	if string(img.Retain) != string(want) || !strings.Contains(string(want), `"runs":`) || !strings.Contains(string(want), `"Lim":`) {
		t.Errorf("the image's %s\nthe saver's %s", img.Retain, want)
	}
}

// Retained tags are of one instant: a write between the take and the
// section's making is in neither or both of the image's sections.
func TestImageRetainIsOfTheTakesInstant(t *testing.T) {
	m := newMidRig(t, midMain)
	m.scans(t, 3)
	m.halt(t)
	defer m.end()
	img := m.image(t, 4)
	operatorWrite(t, m.lead, "Setpoint", 8.0)
	operatorWrite(t, m.lead, "Mode", int64(7))
	ret, err := m.lead.ImageRetain(img)
	if err != nil {
		t.Fatal(err)
	}
	var st struct{ Tags map[string]any }
	if err := json.Unmarshal(ret, &st); err != nil {
		t.Fatal(err)
	}
	if st.Tags["Setpoint"] != 4.5 {
		t.Errorf("Setpoint %v in the retain section, want 4.5 as when the image was taken (its Mode is)", st.Tags["Setpoint"])
	}
}

// An SFC command an operator gives between two scans is in an image taken
// during the next one.
func TestMidScanImageHoldsAnSFCCommand(t *testing.T) {
	const chart = `PROGRAM Main
VAR_EXTERNAL Mode : INT; END_VAR
VAR clk : LOCAL_TIME; END_VAR
SFC
INITIAL_STEP S0:
    Tick(N);
END_STEP
STEP S1:
    Tick(N);
END_STEP
ACTION Tick:
    clk();
END_ACTION
TRANSITION FROM S0 TO S1
    := Mode = 1;
END_TRANSITION
TRANSITION FROM S1 TO S0
    := Mode = 2;
END_TRANSITION
END_SFC
END_PROGRAM`
	m := newMidRig(t, chart)
	m.lead.RequestImage()
	scanBoth(t, m.lead, m.lc, 2)
	m.image(t, 4)
	p := m.lead.TaskProgram(MainTaskName)
	if _, err := p.SetStep("S1"); err != nil {
		t.Fatal(err)
	}
	m.halt(t)
	defer m.end()
	if _, err := m.sh.Apply(m.image(t, 4)); err != nil {
		t.Fatal(err)
	}
	f, _ := m.sh.frameOf(MainTaskName)
	i, ok := p.stepSlotLocked("S1") // the scan holds the lock; slots are only looked up
	if !ok || !f.Slots[i].B {
		t.Error("step S1 is not active in the image: the operator's command is lost")
	}
}
