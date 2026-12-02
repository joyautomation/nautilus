package sparkplug

import (
	"testing"
	"time"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/runtime"
)

// refusedRig is a node over a runtime whose PLAIN struct tag Tank (not an
// instance) is fed by a Memory driver that can refuse one of its members,
// as a Logix controller refuses an AOI/UDT member with External Access
// None (#1629, io.RefusalReporter).
func refusedRig(t *testing.T, opts ...Option) (*Node, *fakeClient, *runtime.Runtime, *nio.Memory) {
	t.Helper()
	mem := nio.NewMemory()
	rt, err := runtime.New(runtime.Options{
		Program:   "PROGRAM Main\nVAR_EXTERNAL Tank : Pump; Level : REAL; END_VAR\nEND_PROGRAM",
		Libraries: []string{qualityLib},
		Driver:    mem,
		Scan:      50 * time.Millisecond,
		Tags: []runtime.TagDef{
			runtime.Typed("Tank", runtime.RoleState, "Pump"),
			runtime.State("Level", 1.0),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	rt.Scan()
	n, err := New(rt, Config{GroupID: "G", EdgeNode: "E"}, opts...)
	if err != nil {
		t.Fatal(err)
	}
	fc := &fakeClient{open: true}
	n.cli = fc
	return n, fc, rt, mem
}

// Refused before the birth: the NBIRTH already says the member is Bad,
// the rest of the plain tag carries no Quality (a plain tag's other
// qualities stay its device's business).
func TestARefusedMemberOfAPlainTagIsBornBad(t *testing.T) {
	n, fc, _, mem := refusedRig(t)
	mem.SetRefused("Tank.Speed")
	if err := n.birth(); err != nil {
		t.Fatal(err)
	}
	ms := wireMetrics(t, fc.published("NBIRTH")[0].payload)
	wantQ(t, "NBIRTH refused", ms, "Tank.Speed", qualityBad, false)
	wantQ(t, "NBIRTH readable sibling", ms, "Tank.Running", 0, false)
	wantQ(t, "NBIRTH other tag", ms, "Level", 0, false)
}

// Refused after the birth (a poll first meets it): the next tick publishes
// the tag with the member Bad though no value moved, and the same flat.
func TestARefusalFoundAfterTheBirthIsPublished(t *testing.T) {
	for _, flat := range []bool{false, true} {
		var opts []Option
		member := "Tank.Speed"
		if flat {
			opts, member = []Option{WithFlattenUDTs()}, "Tank/Speed"
		}
		n, fc, rt, mem := refusedRig(t, opts...)
		if err := n.birth(); err != nil {
			t.Fatal(err)
		}
		tickWithin(t, n, 2*time.Second)
		before := len(fc.published("NDATA"))
		mem.SetRefused("Tank.Speed")
		rt.Scan()
		tickWithin(t, n, 2*time.Second)
		ms := lastNDATA(t, fc, before+1)
		wantQ(t, "after birth", ms, member, qualityBad, false)
	}
}

// The NDATA carrying a plain tag's refusal times out: the next tick that
// can deliver sends it again, though no value moved — as for an
// instance's member quality (TestALostQualityPublishIsSentAgain).
func TestALostRefusalPublishIsSentAgain(t *testing.T) {
	n, fc, rt, mem := refusedRig(t)
	n.tokenTimeout = 50 * time.Millisecond
	if err := n.birth(); err != nil {
		t.Fatal(err)
	}
	tickWithin(t, n, 2*time.Second)
	base := len(fc.published("NDATA"))
	mem.SetRefused("Tank.Speed")
	rt.Scan()
	fc.set(true, true) // the publish hangs
	tickWithin(t, n, 2*time.Second)
	fc.set(true, false)
	tickWithin(t, n, 2*time.Second)
	got := fc.published("NDATA")
	if len(got) != base+2 {
		t.Fatalf("%d NDATA after the lost one, want 1 sent again", len(got)-base-1)
	}
	wantQ(t, "sent again", wireMetrics(t, got[base+1].payload), "Tank.Speed", qualityBad, false)
}

// A refused STRUCT member takes its leaves with it: Tank.St refused marks
// Tank.St.Code Bad (the review of #1644: leaf lookups must honour the
// covering rule refusals follow).
func TestARefusedStructMemberMarksItsLeaves(t *testing.T) {
	n, fc, _, mem := refusedRig(t)
	mem.SetRefused("Tank.St")
	if err := n.birth(); err != nil {
		t.Fatal(err)
	}
	ms := wireMetrics(t, fc.published("NBIRTH")[0].payload)
	wantQ(t, "under a refused struct", ms, "Tank.St.Code", qualityBad, false)
	wantQ(t, "beside it", ms, "Tank.Speed", 0, false)
}

// While a refusal stands nothing is published again for it (no value or
// quality moved); once it ends, the tag is published once more with the
// member no longer Bad.
func TestARefusalPublishesOnceAndItsEndOnce(t *testing.T) {
	n, fc, rt, mem := refusedRig(t)
	mem.SetRefused("Tank.Speed")
	if err := n.birth(); err != nil {
		t.Fatal(err)
	}
	tickWithin(t, n, 2*time.Second)
	base := len(fc.published("NDATA"))
	for range 3 {
		rt.Scan()
		tickWithin(t, n, 2*time.Second)
	}
	if got := len(fc.published("NDATA")) - base; got != 0 {
		t.Errorf("%d NDATA while the refusal stood and nothing moved, want none", got)
	}
	mem.SetRefused()
	rt.Scan()
	tickWithin(t, n, 2*time.Second)
	ms := lastNDATA(t, fc, base+1)
	wantQ(t, "refusal ended", ms, "Tank.Speed", 0, false)
}

// A refusal found while the primary host is offline reaches it live once
// it is back — with store-and-forward too, after the history (the restate
// after a drain counts plain tags carrying a refusal, not only instances).
func TestARefusalWhileTheHostIsOfflineReachesItLive(t *testing.T) {
	for _, sf := range []bool{false, true} {
		var opts []Option
		if sf {
			opts = append(opts, WithStoreForward(100))
		}
		n, fc, rt, mem := refusedRig(t, opts...)
		if err := n.birth(); err != nil {
			t.Fatal(err)
		}
		tickWithin(t, n, 2*time.Second)
		n.mu.Lock()
		n.cfg.PrimaryHostID = "host"
		n.hostOnline = false
		n.mu.Unlock()
		base := len(fc.published("NDATA"))
		mem.SetRefused("Tank.Speed")
		rt.Scan()
		for range 3 {
			tickWithin(t, n, 2*time.Second)
		}
		n.mu.Lock()
		n.hostOnline = true
		n.mu.Unlock()
		for range 3 {
			tickWithin(t, n, 2*time.Second)
		}
		live := liveNDATA(t, fc, base)
		if len(live) == 0 {
			t.Fatalf("sf=%v: the host was never told live that Tank.Speed is refused", sf)
		}
		wantQ(t, "live after the host returned", wireMetrics(t, live[len(live)-1].payload), "Tank.Speed", qualityBad, false)
	}
}
