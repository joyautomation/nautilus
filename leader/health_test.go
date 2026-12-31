package leader

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/retain"
	"github.com/joyautomation/nautilus/runtime"
)

// The lease needs live scans (#621). These tests drive electors against
// the fake Lease API with explicit times, a tick (duration/4 = 250 ms with
// the tests' 1 s lease) at a time; the health of the first group is a
// stub, of the second a real runtime with a driver whose read can hang.

// stubHealth is a health func a test flips between live and stuck.
type stubHealth struct{ stuck atomic.Bool }

func (s *stubHealth) health(time.Time, time.Duration) error {
	if s.stuck.Load() {
		return errors.New("task main: a scan has not finished within 250ms")
	}
	return nil
}

const testTick = 250 * time.Millisecond // newTestElector's 1 s lease / 4

// A leader whose health says its scans are stuck stops renewing: the
// lease keeps its last renew time, the leader gives up its gate on its
// first tick more than half a lease after it (before anyone can take the
// lease), and the standby takes over once the lease lapses.
func TestUnhealthyLeaderStopsRenewing(t *testing.T) {
	srv, fake := newFakeServer(t)
	a := newTestElector(t, srv, "pod-a", "10.0.0.1:8080")
	b := newTestElector(t, srv, "pod-b", "10.0.0.2:8080")
	h := &stubHealth{}
	a.SetHealth(h.health)

	t0 := time.Now()
	a.tick(t0)
	b.tick(t0)
	if !a.IsLeader() || b.IsLeader() {
		t.Fatalf("setup: a=%v b=%v", a.IsLeader(), b.IsLeader())
	}
	h.stuck.Store(true)
	lastRenew := fake.lease.Spec.RenewTime
	a.tick(t0.Add(testTick))
	if fake.lease.Spec.RenewTime != lastRenew {
		t.Fatal("a leader with stuck scans renewed its lease")
	}
	if !a.IsLeader() {
		t.Fatal("one tick of stuck scans closed the gate: an occasional slow scan would flap it")
	}
	a.tick(t0.Add(3 * testTick))
	b.tick(t0.Add(3 * testTick))
	if a.IsLeader() || b.IsLeader() {
		t.Fatalf("three quarters of a lease after the last renew: a=%v b=%v, want the hung leader down and the lease not yet lapsed", a.IsLeader(), b.IsLeader())
	}
	a.tick(t0.Add(time.Second + testTick))
	b.tick(t0.Add(time.Second + testTick))
	if a.IsLeader() || !b.IsLeader() {
		t.Fatalf("a lease duration and a tick after the last renew: a=%v b=%v, want the standby leading", a.IsLeader(), b.IsLeader())
	}
}

// A gate that stuck scans shut is not a lost lease: the leader holds it
// until it lapses, or is released.
func TestALeaderWithItsGateShutHoldsTheLease(t *testing.T) {
	srv, _ := newFakeServer(t)
	a := newTestElector(t, srv, "pod-a", "10.0.0.1:8080")
	b := newTestElector(t, srv, "pod-b", "10.0.0.2:8080")
	h := &stubHealth{}
	a.SetHealth(h.health)
	const lease = 4 * time.Second // a second of margin for a slow machine
	a.duration, b.duration = lease, lease
	t0 := time.Now().Add(-lease * 3 / 4)
	a.tick(t0)
	b.tick(t0)
	h.stuck.Store(true)
	a.tick(t0.Add(lease * 3 / 4))
	if a.IsLeader() || !a.HoldsLease() || b.HoldsLease() {
		t.Fatalf("gate shut within the lease: leads %v, a holds it %v, b holds it %v; want false, true, false", a.IsLeader(), a.HoldsLease(), b.HoldsLease())
	}
	time.Sleep(time.Until(t0.Add(lease + 20*time.Millisecond)))
	if a.HoldsLease() {
		t.Fatal("it holds a lease that has lapsed")
	}

	h.stuck.Store(false)
	a.tick(time.Now())
	if !a.IsLeader() || !a.HoldsLease() {
		t.Fatal("it did not take the lease again")
	}
	a.Release()
	if a.HoldsLease() {
		t.Fatal("it holds a lease it released")
	}
}

// A replica whose scans are stuck does not acquire: not an empty lease,
// not an expired one. A broken replica must not take over.
func TestUnhealthyReplicaDoesNotAcquire(t *testing.T) {
	srv, _ := newFakeServer(t)
	a := newTestElector(t, srv, "pod-a", "10.0.0.1:8080")
	h := &stubHealth{}
	h.stuck.Store(true)
	a.SetHealth(h.health)

	t0 := time.Now()
	a.tick(t0)
	if a.IsLeader() {
		t.Fatal("a replica with stuck scans created the lease")
	}

	b := newTestElector(t, srv, "pod-b", "10.0.0.2:8080")
	b.tick(t0)                      // b claims it, then dies
	a.tick(t0.Add(2 * time.Second)) // b's lease has long lapsed
	if a.IsLeader() {
		t.Fatal("a replica with stuck scans took over an expired lease")
	}

	h.stuck.Store(false)
	a.tick(t0.Add(2*time.Second + testTick))
	if !a.IsLeader() {
		t.Fatal("once its scans are live again the replica contends as before")
	}
}

// The change of health is logged once each way, naming the reason, not
// once a tick.
func TestHealthChangeIsLoggedOnce(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	srv, _ := newFakeServer(t)
	a := newTestElector(t, srv, "pod-a", "10.0.0.1:8080")
	h := &stubHealth{}
	a.SetHealth(h.health)
	t0 := time.Now()
	a.tick(t0)
	h.stuck.Store(true)
	for i := 1; i <= 6; i++ {
		a.tick(t0.Add(time.Duration(i) * testTick))
	}
	h.stuck.Store(false)
	for i := 7; i <= 9; i++ {
		a.tick(t0.Add(time.Duration(i) * testTick))
	}
	out := buf.String()
	if n := strings.Count(out, "level=ERROR"); n != 1 {
		t.Fatalf("%d error records, want 1:\n%s", n, out)
	}
	if !strings.Contains(out, "task main") {
		t.Fatalf("the error does not name the stuck task:\n%s", out)
	}
	if n := strings.Count(out, "scans are completing again"); n != 1 {
		t.Fatalf("%d recovery records, want 1:\n%s", n, out)
	}
}

// A standalone elector has no lease and no one to hand over to: with a
// health func, it closes its gate a lease duration after its scans stopped
// completing (a driver's keep-alive then stops masking the hang from the
// device's watchdog), and opens it again once they complete. Without one
// it is always the leader (TestStandalone).
func TestStandaloneGateClosesWhileScansHang(t *testing.T) {
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	e, err := New("test-lease", "pod-a", "")
	if err != nil {
		t.Fatal(err)
	}
	e.duration = time.Second
	h := &stubHealth{}
	e.SetHealth(h.health)

	t0 := time.Now()
	e.standaloneTick(t0)
	h.stuck.Store(true)
	e.standaloneTick(t0.Add(time.Second))
	if !e.IsLeader() {
		t.Fatal("the gate closed before a lease duration without live scans")
	}
	e.standaloneTick(t0.Add(time.Second + testTick))
	if e.IsLeader() {
		t.Fatal("a standalone replica whose scans are hung keeps its gate open")
	}
	h.stuck.Store(false)
	e.standaloneTick(t0.Add(time.Second + 2*testTick))
	if !e.IsLeader() {
		t.Fatal("the gate stays closed once scans complete again")
	}

	// Run ticks on its own when there is a health func: a fresh elector,
	// as this one's last renew is in the test's future.
	e, err = New("test-lease", "pod-a", "")
	if err != nil {
		t.Fatal(err)
	}
	e.duration = 40 * time.Millisecond
	e.SetHealth(h.health)
	h.stuck.Store(true)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.Run(ctx); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for e.IsLeader() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	if e.IsLeader() {
		t.Fatal("standalone Run never closed the gate on hung scans")
	}
}

// ---- with a real runtime ----

// hangDriver is a driver whose next read blocks until the test lets it go:
// a scan stuck in a driver call. It counts output pushes.
type hangDriver struct {
	mu     sync.Mutex
	hang   chan struct{}
	hung   chan struct{}
	writes atomic.Int64
}

func (d *hangDriver) arm() (hung <-chan struct{}, release func()) {
	h, s := make(chan struct{}), make(chan struct{})
	d.mu.Lock()
	d.hang, d.hung = h, s
	d.mu.Unlock()
	var once sync.Once
	return s, func() { once.Do(func() { close(h) }) }
}

func (d *hangDriver) ReadInputs() (nio.Values, error) {
	d.mu.Lock()
	h, s := d.hang, d.hung
	d.hang, d.hung = nil, nil
	d.mu.Unlock()
	if h != nil {
		close(s)
		<-h
	}
	return nio.Values{}, nil
}

func (d *hangDriver) WriteOutputs(nio.Values) error {
	d.writes.Add(1)
	return nil
}

// replica is one pod: an elector, and a runtime that answers to it and
// whose liveness it asks.
type replica struct {
	el  *Elector
	rt  *runtime.Runtime
	drv *hangDriver
}

func newReplica(t *testing.T, e *Elector, scan time.Duration, tasks ...runtime.Task) *replica {
	t.Helper()
	return newReplicaSleeping(t, e, scan, nil, tasks...)
}

// newReplicaSleeping is newReplica with the runtime's loops sleeping
// through sleep (runtime.Options.LoopSleep), so a test can starve one.
func newReplicaSleeping(t *testing.T, e *Elector, scan time.Duration, sleep func(string, context.Context, time.Time) bool, tasks ...runtime.Task) *replica {
	t.Helper()
	drv := &hangDriver{}
	rt, err := runtime.New(runtime.Options{
		// n is a plain VAR: a takeover resets it, so Out falling behind the
		// scan count shows a warm restart.
		Program: `PROGRAM Counter
VAR n : DINT; END_VAR
VAR_EXTERNAL Out : DINT; END_VAR
n := n + 1;
Out := n;
END_PROGRAM`,
		Driver:      drv,
		Outputs:     []string{"Out"},
		Seed:        nio.Values{"Out": int64(0)},
		Scan:        scan,
		Tasks:       tasks,
		Coordinator: e,
		LoopSleep:   sleep,
	})
	if err != nil {
		t.Fatal(err)
	}
	e.SetHealth(rt.Liveness)
	return &replica{el: e, rt: rt, drv: drv}
}

// run starts the runtime's loops until the test ends; release functions
// run first in the cleanup so a blocked read cannot keep Run from
// returning.
func (r *replica) run(t *testing.T, release ...func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.rt.Run(ctx); close(done) }()
	t.Cleanup(func() {
		for _, f := range release {
			f()
		}
		cancel()
		<-done
	})
}

// progress waits until the runtime has completed two more scans, so a look
// at its liveness after it sees a new scan whatever time the test passes:
// the tests' times run ahead of the wall clock, and only a scan that has
// not finished between two looks is on trial.
func (r *replica) progress(t *testing.T) {
	t.Helper()
	want := r.rt.Stats().Count + 2
	deadline := time.Now().Add(5 * time.Second)
	for r.rt.Stats().Count < want {
		if time.Now().After(deadline) {
			t.Fatal("the runtime is not scanning")
		}
		time.Sleep(time.Millisecond)
	}
}

func waitFor(t *testing.T, c <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-c:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for " + what)
	}
}

// hungLeader sets up pod-a leading with its scan hung in a driver read,
// and pod-b a healthy standby whose runtime idles (a standby's scans gate
// out, so its period does not matter; an hour keeps it between scans).
func hungLeader(t *testing.T) (a, b *replica, t0 time.Time, release func()) {
	t.Helper()
	srv, _ := newFakeServer(t)
	a = newReplica(t, newTestElector(t, srv, "pod-a", "10.0.0.1:8080"), 10*time.Millisecond)
	b = newReplica(t, newTestElector(t, srv, "pod-b", "10.0.0.2:8080"), time.Hour)
	t0 = time.Now()
	a.el.tick(t0) // decides before its first scan: the start-up grace
	b.el.tick(t0)
	if !a.el.IsLeader() || b.el.IsLeader() {
		t.Fatalf("setup: a=%v b=%v", a.el.IsLeader(), b.el.IsLeader())
	}
	hung, release := a.drv.arm()
	a.run(t, release)
	b.run(t)
	waitFor(t, hung, "pod-a's read to block")
	return a, b, t0, release
}

// A leader whose scan hangs in a driver read stops renewing and loses the
// lease, and the standby takes over: within the scan's stall bound (a
// tick late at most, since it is seen a tick at a time) plus a lease
// duration plus a tick. The two never lead at once, and when the hung
// scan finally returns it writes nothing: the standby has taken over.
func TestAHungLeaderHandsOverToTheStandby(t *testing.T) {
	a, b, t0, release := hungLeader(t)
	const lease = time.Second
	bound := runtime.StallBound(10*time.Millisecond, lease/2) // 250 ms
	// The hung scan is first seen at the first tick; stuck a bound after
	// (rounded up to a tick); the lease lapses a duration after the last
	// renew; the standby sees it on the tick after.
	limit := testTick + bound + testTick + lease + testTick
	took := time.Duration(0)
	for now := t0.Add(testTick); now.Sub(t0) <= 3*time.Second; now = now.Add(testTick) {
		a.el.tick(now)
		b.el.tick(now)
		if a.el.IsLeader() && b.el.IsLeader() {
			t.Fatalf("at +%s both replicas lead", now.Sub(t0))
		}
		if b.el.IsLeader() && took == 0 {
			took = now.Sub(t0)
		}
	}
	if took == 0 {
		t.Fatal("the standby never took over from a leader whose scan is hung")
	}
	if took > limit {
		t.Fatalf("the standby took over %s after the hang, want within %s", took, limit)
	}
	if a.el.IsLeader() {
		t.Fatal("the hung replica still leads")
	}

	release()
	deadline := time.Now().Add(5 * time.Second)
	for a.rt.Stats().Count < 1 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if a.rt.Stats().Count < 1 {
		t.Fatal("the hung scan never finished")
	}
	if n := a.drv.writes.Load(); n != 0 {
		t.Fatalf("the hung scan pushed outputs after it lost the lease (%d pushes)", n)
	}
}

// A replica whose scan is still hung does not take the lease back: when
// the leader that replaced it dies, it stays a standby until its scans
// complete, then contends as before.
func TestAHungReplicaDoesNotTakeTheLeaseBack(t *testing.T) {
	a, b, t0, release := hungLeader(t)
	now := t0
	for i := 0; i < 12 && !b.el.IsLeader(); i++ {
		now = now.Add(testTick)
		a.el.tick(now)
		b.el.tick(now)
	}
	if !b.el.IsLeader() {
		t.Fatal("setup: the standby never took over from the hung leader")
	}

	// pod-b dies: no more ticks from it. Its lease lapses.
	for i := 0; i < 12; i++ {
		now = now.Add(testTick)
		a.el.tick(now)
		if a.el.IsLeader() {
			t.Fatalf("a replica whose scan is still hung took the lease %s after the other stopped renewing", time.Duration(i+1)*testTick)
		}
	}

	release()
	// Its scans gate out now (a standby), so wait for liveness itself:
	// the hung scan has finished once a look sees its count move.
	deadline := time.Now().Add(5 * time.Second)
	for a.rt.Liveness(now, time.Second/2) != nil {
		if time.Now().After(deadline) {
			t.Fatal("the released scan never finished")
		}
		time.Sleep(time.Millisecond)
	}
	now = now.Add(testTick)
	a.el.tick(now)
	if !a.el.IsLeader() {
		t.Fatal("once its scans complete the replica takes the lapsed lease")
	}
}

// A healthy leader with a scan that is slow now and then keeps the lease,
// and its program's state: one scan stuck for about a second skips renews
// and may close its gate (ticks are 1 ms late here, as real ticks are),
// but nobody else leads meanwhile, the lease keeps its holder and
// transitions, and when the scan completes the replica resumes in the
// same term, with no takeover: no frame reset, no retained reload.
func TestASlowScanKeepsTheLease(t *testing.T) {
	srv, fake := newFakeServer(t)
	a := newReplica(t, newTestElector(t, srv, "pod-a", "10.0.0.1:8080"), 10*time.Millisecond)
	b := newReplica(t, newTestElector(t, srv, "pod-b", "10.0.0.2:8080"), time.Hour)
	t0 := time.Now()
	a.el.tick(t0)
	b.el.tick(t0)
	a.run(t)
	b.run(t)
	a.progress(t)
	term := a.el.Term()

	const jittered = testTick + time.Millisecond
	now := t0
	step := func() {
		t.Helper()
		now = now.Add(jittered)
		a.el.tick(now)
		b.el.tick(now)
		if b.el.IsLeader() {
			t.Fatalf("at +%s the standby leads: a slow scan lost the lease", now.Sub(t0))
		}
		fake.mu.Lock()
		holder, transitions := fake.lease.Spec.HolderIdentity, fake.lease.Spec.LeaseTransitions
		fake.mu.Unlock()
		if !strings.HasPrefix(holder, "pod-a|") || transitions != 1 {
			t.Fatalf("at +%s the lease is %s after %d transitions, want pod-a's first", now.Sub(t0), holder, transitions)
		}
	}
	for range 4 {
		a.progress(t)
		step()
		if !a.el.IsLeader() {
			t.Fatalf("at +%s a healthy leader is not leading", now.Sub(t0))
		}
	}
	hung, release := a.drv.arm()
	t.Cleanup(release)
	waitFor(t, hung, "the slow read")
	before := a.rt.Stats().Count
	closed := false
	for range 4 { // first seen, then stuck past its bound
		step()
		closed = closed || !a.el.IsLeader()
	}
	if !closed {
		t.Fatal("setup: the slow scan never closed the gate, so the resume is not on trial")
	}
	release()
	// Wait for the slow scan to finish (it is counted whether or not the
	// gate closed meanwhile) and for a look that sees it, then let a few
	// more (perhaps gated) scans go by before the next tick looks.
	deadline := time.Now().Add(5 * time.Second)
	for a.rt.Stats().Count <= before {
		if time.Now().After(deadline) {
			t.Fatal("the slow scan never finished")
		}
		time.Sleep(time.Millisecond)
	}
	for a.rt.Liveness(now, time.Second/2) != nil {
		if time.Now().After(deadline) {
			t.Fatal("the finished scan is still seen stuck")
		}
		time.Sleep(time.Millisecond)
	}
	time.Sleep(30 * time.Millisecond)
	step()
	if !a.el.IsLeader() {
		t.Fatal("scans complete again but the gate stays closed")
	}
	for range 6 {
		a.progress(t)
		step()
		if !a.el.IsLeader() {
			t.Fatalf("at +%s a healthy leader is not leading", now.Sub(t0))
		}
	}
	if got := a.el.Term(); got != term {
		t.Fatalf("the term moved from %d to %d with nobody else leading", term, got)
	}
	a.progress(t)
	n := a.rt.Stats().Count
	v, err := a.rt.Tags().ReadGlobal("Out")
	if err != nil {
		t.Fatal(err)
	}
	if v.I+3 < int64(n) {
		t.Fatalf("Out = %d after %d scans: the program restarted (a takeover) when the gate reopened", v.I, n)
	}
}

// A task whose period is longer than the lease does not make the lease
// flap: between its scans it sleeps to a slot still to come, and a
// sleeping task is live. (The window stays inside the slow task's period:
// the test's time runs ahead of the loops', and past its slot plus its
// bound a task that has not scanned is starved, #858.)
func TestASlowTaskDoesNotFlapTheLease(t *testing.T) {
	srv, _ := newFakeServer(t)
	a := newReplica(t, newTestElector(t, srv, "pod-a", "10.0.0.1:8080"), 5*time.Millisecond, runtime.Task{
		Name:    "reports",
		Program: `PROGRAM Reports VAR n : DINT; END_VAR n := n + 1; END_PROGRAM`,
		Scan:    time.Minute, // sixty leases
	})
	b := newReplica(t, newTestElector(t, srv, "pod-b", "10.0.0.2:8080"), time.Hour)
	t0 := time.Now()
	a.el.tick(t0)
	b.el.tick(t0)
	a.run(t)
	b.run(t)
	now := t0
	for i := 0; i < 60; i++ { // 15 s: fifteen leases, a quarter of its period
		a.progress(t)
		now = now.Add(testTick)
		a.el.tick(now)
		b.el.tick(now)
		if !a.el.IsLeader() || b.el.IsLeader() {
			t.Fatalf("at +%s: a=%v b=%v, want the leader to keep the lease", now.Sub(t0), a.el.IsLeader(), b.el.IsLeader())
		}
	}
}

// A task slower than the lease that scans at its slot and sleeps again
// does not make the lease flap either: its sleep follows the test's own
// clock (runtime.Options.LoopSleep), so the 15 s window crosses its first
// slot at +10 s, where it scans, and it then sleeps to +20 s (#616, from
// #859's review). The main task sleeps on the wall clock as usual.
func TestASlowTaskThatScansAtItsSlotKeepsTheLease(t *testing.T) {
	const period = 10 * time.Second // ten leases
	var synth atomic.Int64          // the test's now, in Unix ns
	sleep := func(task string, ctx context.Context, until time.Time) bool {
		if task != "reports" {
			tm := time.NewTimer(time.Until(until))
			defer tm.Stop()
			select {
			case <-ctx.Done():
				return false
			case <-tm.C:
				return true
			}
		}
		for synth.Load() < until.UnixNano() {
			select {
			case <-ctx.Done():
				return false
			case <-time.After(time.Millisecond):
			}
		}
		return true
	}
	srv, _ := newFakeServer(t)
	a := newReplicaSleeping(t, newTestElector(t, srv, "pod-a", "10.0.0.1:8080"), 5*time.Millisecond, sleep, runtime.Task{
		Name:    "reports",
		Program: `PROGRAM Reports VAR n : DINT; END_VAR n := n + 1; END_PROGRAM`,
		Scan:    period,
	})
	b := newReplica(t, newTestElector(t, srv, "pod-b", "10.0.0.2:8080"), time.Hour)
	t0 := time.Now()
	synth.Store(t0.UnixNano())
	a.el.tick(t0)
	b.el.tick(t0)
	a.run(t)
	b.run(t)
	reports := func() uint64 { return a.rt.Stats().Tasks[0].Count }
	now := t0
	for i := 0; i < 60; i++ { // 15 s: fifteen leases, across the task's first slot
		a.progress(t)
		before := reports()
		now = now.Add(testTick)
		synth.Store(now.UnixNano())
		if now.Sub(t0) >= period+testTick && before < 2 {
			// Past the slot (the schedule started a little after t0): give
			// the scan a moment to land before the elector looks. Not a
			// failure here if it does not: a task that never scans is
			// starved, and the elector must say so below.
			for deadline := time.Now().Add(time.Second); reports() < 2 && time.Now().Before(deadline); {
				time.Sleep(time.Millisecond)
			}
		}
		a.el.tick(now)
		b.el.tick(now)
		if !a.el.IsLeader() || b.el.IsLeader() {
			t.Fatalf("at +%s: a=%v b=%v (reports scanned %d times), want the leader to keep the lease", now.Sub(t0), a.el.IsLeader(), b.el.IsLeader(), reports())
		}
	}
	if n := reports(); n != 2 {
		t.Fatalf("the task scanned %d times in the window, want twice, in the start pass and at its slot", n)
	}
}

// A leader that decided before its first scan (the start-up grace) but
// whose scan loops never start does not hold the lease for good: after
// the grace (twice the lease) it stops renewing and the standby takes
// over.
func TestANeverScanningLeaderLosesTheLease(t *testing.T) {
	srv, _ := newFakeServer(t)
	a := newReplica(t, newTestElector(t, srv, "pod-a", "10.0.0.1:8080"), 10*time.Millisecond)
	b := newReplica(t, newTestElector(t, srv, "pod-b", "10.0.0.2:8080"), time.Hour)
	b.run(t) // a's runtime is never run
	t0 := time.Now()
	a.el.tick(t0)
	b.el.tick(t0)
	if !a.el.IsLeader() {
		t.Fatal("the first decision, before any scan, must be able to lead")
	}
	now := t0
	took := time.Duration(0)
	for now.Sub(t0) < 6*time.Second {
		now = now.Add(testTick)
		a.el.tick(now)
		b.el.tick(now)
		if b.el.IsLeader() && took == 0 {
			took = now.Sub(t0)
		}
	}
	if took == 0 || a.el.IsLeader() {
		t.Fatalf("a leader whose scans never started kept the lease (standby took over at %s)", took)
	}
	// grace (2 s) + lease (1 s) + a tick
	if limit := 2*time.Second + time.Second + 2*testTick; took > limit {
		t.Fatalf("the standby took over at +%s, want within %s", took, limit)
	}
}

// ---- review probes: two leaders while the hung leader's API call fails
// or hangs, a late tick, the term ----

// A hung leader closes its gate without the API: its step-down is decided
// before the Lease GET, so a GET that fails cannot keep it leading while
// the standby takes the lease.
func TestAHungLeaderWhoseGETFailsDoesNotLeadWithTheStandby(t *testing.T) {
	srv, fake := newFakeServer(t)
	a := newTestElector(t, srv, "pod-a", "10.0.0.1:8080")
	b := newTestElector(t, srv, "pod-b", "10.0.0.2:8080")
	h := &stubHealth{}
	a.SetHealth(h.health)
	t0 := time.Now()
	a.tick(t0)
	b.tick(t0)
	h.stuck.Store(true)
	a.tick(t0.Add(testTick))
	a.tick(t0.Add(2*testTick - time.Millisecond)) // stuck, not yet half a lease since the renew
	fake.setFail(true)
	a.tick(t0.Add(3 * testTick)) // its GET fails
	fake.setFail(false)
	b.tick(t0.Add(time.Second + time.Millisecond))
	if a.IsLeader() && b.IsLeader() {
		t.Fatal("both replicas lead: the hung leader's failed GET kept its gate open")
	}
	if !b.IsLeader() {
		t.Fatal("setup: the standby did not take the lapsed lease")
	}
}

// Nor can a GET that hangs: the standby ticks while the hung leader's GET
// is still in flight.
func TestAHungLeaderWhoseGETHangsDoesNotLeadWithTheStandby(t *testing.T) {
	srv, fake := newFakeServer(t)
	a := newTestElector(t, srv, "pod-a", "10.0.0.1:8080")
	b := newTestElector(t, srv, "pod-b", "10.0.0.2:8080")
	h := &stubHealth{}
	a.SetHealth(h.health)
	t0 := time.Now()
	a.tick(t0)
	b.tick(t0)
	h.stuck.Store(true)
	a.tick(t0.Add(testTick))
	a.tick(t0.Add(2*testTick - time.Millisecond)) // stuck, not yet half a lease since the renew
	arrived, release := fake.armHoldGet()
	t.Cleanup(release)
	done := make(chan struct{})
	go func() { a.tick(t0.Add(3 * testTick)); close(done) }()
	waitFor(t, arrived, "pod-a's GET")
	b.tick(t0.Add(time.Second + time.Millisecond))
	if a.IsLeader() && b.IsLeader() {
		t.Fatal("both replicas lead: the hung leader's slow GET kept its gate open")
	}
	if !b.IsLeader() {
		t.Fatal("setup: the standby did not take the lapsed lease")
	}
	release()
	waitFor(t, done, "pod-a's tick")
}

// IsLeader is fenced by the time since the last renew, read when it is
// asked, not on the elector's next tick: a leader whose tick is late (a
// starved goroutine, an API call that hangs) does not lead past its
// lease, or past half of it while its scans are stuck.
func TestALeaderWhoseTickIsLateIsFenced(t *testing.T) {
	srv, _ := newFakeServer(t)
	a := newTestElector(t, srv, "pod-a", "10.0.0.1:8080")
	a.duration = 100 * time.Millisecond
	a.tick(time.Now())
	if !a.IsLeader() {
		t.Fatal("setup: no lead")
	}
	time.Sleep(150 * time.Millisecond)
	if a.IsLeader() || a.Status().IsLeader {
		t.Fatal("a leader whose last renew is older than its lease still leads")
	}

	b := newTestElector(t, srv, "pod-b", "10.0.0.2:8080")
	b.duration = 400 * time.Millisecond
	h := &stubHealth{}
	b.SetHealth(h.health)
	b.tick(time.Now().Add(2 * time.Second)) // takes a's lapsed lease
	if !b.IsLeader() {
		t.Fatal("setup: no lead")
	}
	h.stuck.Store(true)
	b.tick(time.Now().Add(2 * time.Second)) // stuck: no renew, too soon to step down
	b.mu.Lock()
	b.lastRenewOK = time.Now() // the fence reads the wall clock
	b.mu.Unlock()
	if !b.IsLeader() {
		t.Fatal("setup: stepped down at once")
	}
	time.Sleep(250 * time.Millisecond)
	if b.IsLeader() {
		t.Fatal("a leader with stuck scans still leads more than half a lease after its last renew")
	}
}

// The term stays the same when a replica closes its gate and opens it
// again on a lease nobody else held, and moves when it takes the lease
// after another replica held it.
func TestTermMovesOnlyWhenAnotherReplicaMayHaveLed(t *testing.T) {
	srv, _ := newFakeServer(t)
	a := newTestElector(t, srv, "pod-a", "10.0.0.1:8080")
	b := newTestElector(t, srv, "pod-b", "10.0.0.2:8080")
	h := &stubHealth{}
	a.SetHealth(h.health)
	t0 := time.Now()
	a.tick(t0)
	first := a.Term()
	if first == 0 {
		t.Fatal("a leader has no term")
	}
	h.stuck.Store(true)
	a.tick(t0.Add(3 * testTick)) // gate closes
	if a.IsLeader() {
		t.Fatal("setup: the gate did not close")
	}
	h.stuck.Store(false)
	a.tick(t0.Add(4 * testTick)) // renews the same lease
	if !a.IsLeader() || a.Term() != first {
		t.Fatalf("resumed on its own lease: lead=%v term %d, want the same term %d", a.IsLeader(), a.Term(), first)
	}
	b.tick(t0.Add(3 * time.Second)) // a stopped renewing: b takes it
	a.tick(t0.Add(3*time.Second + testTick))
	if a.IsLeader() {
		t.Fatal("setup: a still leads")
	}
	a.tick(t0.Add(5 * time.Second)) // b went quiet: a takes it back
	if !a.IsLeader() || a.Term() == first {
		t.Fatalf("took the lease back after b held it: lead=%v term %d, want a new term", a.IsLeader(), a.Term())
	}
}

// An orderly stop (Run has returned) is not a hang: it is logged at info.
func TestAStoppedRuntimeIsLoggedAtInfo(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	srv, _ := newFakeServer(t)
	a := newTestElector(t, srv, "pod-a", "10.0.0.1:8080")
	var stopped atomic.Bool
	a.SetHealth(func(time.Time, time.Duration) error {
		if stopped.Load() {
			return runtime.ErrStopped
		}
		return nil
	})
	t0 := time.Now()
	a.tick(t0)
	stopped.Store(true)
	a.tick(t0.Add(testTick))
	out := buf.String()
	if strings.Contains(out, "level=ERROR") {
		t.Fatalf("an orderly stop was logged as an error:\n%s", out)
	}
	if !strings.Contains(out, "scan loops have stopped") {
		t.Fatalf("no record of the stop:\n%s", out)
	}
}

// NewLocal is open from the start and has one term: a project without
// redundancy never sees its gate closed while healthy.
func TestNewLocalIsOpenFromTheStart(t *testing.T) {
	e := NewLocal("plant", time.Second)
	if !e.IsLeader() || e.Term() == 0 {
		t.Fatalf("lead=%v term=%d, want open with a term", e.IsLeader(), e.Term())
	}
	e.SetHealth(func(time.Time, time.Duration) error { return nil })
	e.standaloneTick(time.Now().Add(time.Hour))
	if !e.IsLeader() || e.Term() != 1 {
		t.Fatalf("lead=%v term=%d after a live tick", e.IsLeader(), e.Term())
	}
}

// loopStarver starves one task's loop between scans on demand: its sleep
// to the next slot blocks, as a task does that never gets the CPU (#858).
type loopStarver struct {
	task       string
	starve     atomic.Bool
	free       chan struct{}
	once       sync.Once
	parked     chan struct{} // closed once the loop is blocked in its sleep
	parkedOnce sync.Once
}

func newLoopStarver(task string) *loopStarver {
	return &loopStarver{task: task, free: make(chan struct{}), parked: make(chan struct{})}
}

func (s *loopStarver) release() { s.starve.Store(false); s.once.Do(func() { close(s.free) }) }

func (s *loopStarver) sleep(task string, ctx context.Context, until time.Time) bool {
	if task == s.task && s.starve.Load() {
		s.parkedOnce.Do(func() { close(s.parked) })
		select {
		case <-s.free:
		case <-ctx.Done():
			return false
		}
	}
	select {
	case <-time.After(time.Until(until)):
		return ctx.Err() == nil
	case <-ctx.Done():
		return false
	}
}

// starvedLeader sets up pod-a leading with a 10 ms task starved between
// scans (its main task keeps scanning), and pod-b a healthy standby.
func starvedLeader(t *testing.T) (a, b *replica, st *loopStarver, t0 time.Time) {
	t.Helper()
	srv, _ := newFakeServer(t)
	st = newLoopStarver("fast")
	fast := runtime.Task{Name: "fast", Scan: 10 * time.Millisecond, Program: `PROGRAM Fast VAR n : DINT; END_VAR n := n + 1; END_PROGRAM`}
	a = newReplicaSleeping(t, newTestElector(t, srv, "pod-a", "10.0.0.1:8080"), 10*time.Millisecond, st.sleep, fast)
	b = newReplica(t, newTestElector(t, srv, "pod-b", "10.0.0.2:8080"), time.Hour)
	t0 = time.Now()
	a.el.tick(t0)
	b.el.tick(t0)
	if !a.el.IsLeader() || b.el.IsLeader() {
		t.Fatalf("setup: a=%v b=%v", a.el.IsLeader(), b.el.IsLeader())
	}
	a.run(t, st.release)
	b.run(t)
	for a.rt.Stats().Tasks[0].Count < 2 {
		time.Sleep(time.Millisecond)
	}
	st.starve.Store(true)
	waitFor(t, st.parked, "the starved task to park in its sleep")
	return a, b, st, t0
}

// A leader with a task starved between scans (it never reaches its next
// slot; the main task scans on) stops renewing and the standby takes over,
// within the slot overdue by its bound plus a lease and a few ticks, and
// the two never lead at once (#858; #787 F6b builds on this).
func TestAStarvedLeaderHandsOverToTheStandby(t *testing.T) {
	a, b, _, t0 := starvedLeader(t)
	const lease = time.Second
	bound := runtime.StallBound(10*time.Millisecond, lease/2) // 250 ms
	limit := testTick + 10*time.Millisecond + bound + testTick + lease + testTick
	took := time.Duration(0)
	for now := t0.Add(testTick); now.Sub(t0) <= 3*time.Second; now = now.Add(testTick) {
		time.Sleep(15 * time.Millisecond) // the main task ticks (scans, or gates out once a standby)
		a.el.tick(now)
		b.el.tick(now)
		if a.el.IsLeader() && b.el.IsLeader() {
			t.Fatalf("at +%s both replicas lead", now.Sub(t0))
		}
		if b.el.IsLeader() && took == 0 {
			took = now.Sub(t0)
		}
	}
	if took == 0 {
		t.Fatal("the standby never took over from a leader whose task is starved between scans")
	}
	if took > limit {
		t.Fatalf("the standby took over %s after the starvation, want within %s", took, limit)
	}
	if a.el.IsLeader() {
		t.Fatal("the starved replica still leads")
	}
}

// A replica with a task still starved does not take the lease back when
// the leader that replaced it dies; released, it contends as before.
func TestAStarvedReplicaDoesNotTakeTheLease(t *testing.T) {
	a, b, st, t0 := starvedLeader(t)
	now := t0
	for i := 0; i < 16 && !b.el.IsLeader(); i++ {
		time.Sleep(15 * time.Millisecond)
		now = now.Add(testTick)
		a.el.tick(now)
		b.el.tick(now)
	}
	if !b.el.IsLeader() {
		t.Fatal("setup: the standby never took over from the starved leader")
	}
	for i := 0; i < 12; i++ { // pod-b dies: its lease lapses
		time.Sleep(15 * time.Millisecond) // a's main task ticks: only the starved task is on trial
		now = now.Add(testTick)
		a.el.tick(now)
		if a.el.IsLeader() {
			t.Fatalf("a replica whose task is still starved took the lease %s after the other stopped renewing", time.Duration(i+1)*testTick)
		}
	}
	st.release()
	// A standby now: its scans gate out, so wait for liveness itself, which
	// a gated tick satisfies.
	deadline := time.Now().Add(5 * time.Second)
	for a.rt.Liveness(now, time.Second/2) != nil {
		if time.Now().After(deadline) {
			t.Fatal("the released task never ran again")
		}
		time.Sleep(time.Millisecond)
	}
	now = now.Add(testTick)
	a.el.tick(now)
	if !a.el.IsLeader() {
		t.Fatal("once its task runs again the replica takes the lapsed lease")
	}
}

// slowSaveStore is a retain store whose Save is slow: it holds Run's
// orderly stop open (the saver's in-flight tick, then the final save).
type slowSaveStore struct {
	delay   time.Duration
	started chan struct{}
	once    sync.Once
	saves   atomic.Int64
}

func (s *slowSaveStore) Load() (retain.State, error) { return retain.State{}, nil }
func (s *slowSaveStore) Save(retain.State) error {
	s.once.Do(func() { close(s.started) })
	time.Sleep(s.delay)
	s.saves.Add(1)
	return nil
}
func (s *slowSaveStore) Kind() string { return "slow" }

// An orderly stop that takes a while, with the elector ticking through it
// as naut run keeps it (#531), is not starvation: the leader keeps the
// lease, the standby does not take it, and the final retained save is made
// under the leader check. Read as starved, the gate would close and that
// save would be skipped, losing what changed since the last tick.
func TestASlowOrderlyStopKeepsTheLeaseForTheFinalSave(t *testing.T) {
	srv, _ := newFakeServer(t)
	e := newTestElector(t, srv, "pod-a", "10.0.0.1:8080")
	b := newReplica(t, newTestElector(t, srv, "pod-b", "10.0.0.2:8080"), time.Hour)
	store := &slowSaveStore{delay: 1500 * time.Millisecond, started: make(chan struct{})}
	rt, err := runtime.New(runtime.Options{
		Program: `PROGRAM Counter
VAR_EXTERNAL Out : DINT; END_VAR
Out := Out + 1;
END_PROGRAM`,
		Outputs:     []string{"Out"},
		Seed:        nio.Values{"Out": int64(0)},
		Scan:        10 * time.Millisecond,
		Coordinator: e,
		Retain:      store,
		RetainTags:  []string{"Out"},
	})
	if err != nil {
		t.Fatal(err)
	}
	e.SetHealth(rt.Liveness)
	t0 := time.Now()
	e.tick(t0)
	b.el.tick(t0)
	if !e.IsLeader() {
		t.Fatal("setup: pod-a does not lead")
	}
	b.run(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { rt.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()

	now := t0
	tick := func() {
		now = now.Add(testTick)
		e.tick(now)
		b.el.tick(now)
	}
	// The leader is healthy and renewing while the saver's first tick
	// comes round (~2 s), then a few more scans, so the final save has
	// something new to write.
	for wait := time.Now().Add(5 * time.Second); ; time.Sleep(15 * time.Millisecond) {
		tick()
		select {
		case <-store.started:
		default:
			if time.Now().After(wait) {
				t.Fatal("the saver never saved")
			}
			continue
		}
		break
	}
	for deadline := time.Now().Add(50 * time.Millisecond); time.Now().Before(deadline); time.Sleep(15 * time.Millisecond) {
		tick()
	}
	cancel() // mid-save: the stop takes ~3 s
	for stopping := true; stopping; {
		select {
		case <-done:
			stopping = false
		case <-time.After(15 * time.Millisecond):
			tick()
			if !e.IsLeader() || b.el.IsLeader() {
				t.Fatalf("at +%s into the orderly stop: a=%v b=%v, want the leader to keep the lease until it is done", now.Sub(t0), e.IsLeader(), b.el.IsLeader())
			}
		}
	}
	if n := store.saves.Load(); n < 2 {
		t.Fatalf("%d saves, want the in-flight one and the final one", n)
	}
}
