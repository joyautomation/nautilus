package runtime

import (
	"errors"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	nio "github.com/joyautomation/nautilus/io"
)

// The both: in-flight hold (#1458 slice 12; instance_push.go,
// docs/design/one-struct-model.md §8): a command shows until the peer shows
// it or the bound passes, a refused command is not made again by a program
// that keeps assigning it, ACCEPTED(<path>) says so, and what re-arms it.

const peerDriveLib = `
TYPE Drive : STRUCT
  SpeedSP : REAL;
  Refused : BOOL;
  Want    : REAL;
END_STRUCT; END_TYPE
`

// peerDriveProg assigns the both: member every scan while Want is set: the
// write storm the hold must not turn into one write per scan.
const peerDriveProg = "IF D1.Want <> 0.0 THEN D1.SpeedSP := D1.Want; END_IF;"

// flightPeer is a peer controller: it delivers SpeedSP and the connection's
// companion, records every push, and takes what it is handed only while
// it accepts (as a REAL: float32), so a refusing peer keeps showing its
// own value.
type flightPeer struct {
	mu      sync.Mutex
	speed   float64
	online  bool
	accepts bool
	fail    bool // every write fails
	// slow, with clk, moves the clock on by slow during each write that
	// hands SpeedSP: a push that takes that long to hand it over.
	slow   time.Duration
	clk    *flightClock
	pushes []nio.Values
	forgot []string // ForgetOutput calls
}

func (p *flightPeer) ForgetOutput(name string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.forgot = append(p.forgot, name)
}

func (p *flightPeer) ReadInputs() (nio.Values, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return nio.Values{"D1.SpeedSP": p.speed, "D1__Online": p.online}, nil
}

func (p *flightPeer) WriteOutputs(v nio.Values) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	c := make(nio.Values, len(v))
	for k, x := range v {
		c[k] = x
	}
	p.pushes = append(p.pushes, c)
	if _, ok := v["D1.SpeedSP"]; ok && p.slow > 0 {
		p.clk.add(p.slow)
	}
	if p.fail {
		return errors.New("the controller refused the write")
	}
	if x, ok := v["D1.SpeedSP"].(float64); ok && p.accepts && p.online {
		p.speed = float64(float32(x))
	}
	return nil
}

func (p *flightPeer) InputNames() []string  { return []string{"D1.SpeedSP", "D1__Online"} }
func (p *flightPeer) OutputNames() []string { return []string{"D1.SpeedSP", "Tick"} }

func (p *flightPeer) set(f func(p *flightPeer)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f(p)
}

// handed lists what the pushes from the n-th on handed over as SpeedSP.
func (p *flightPeer) handed(n int) []any {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []any
	for _, x := range p.pushes[n:] {
		if v, ok := x["D1.SpeedSP"]; ok {
			out = append(out, v)
		}
	}
	return out
}

func (p *flightPeer) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.pushes)
}

type flightRig struct {
	r   *Runtime
	p   *flightPeer
	clk *flightClock
}

// newFlightRig: a peer at 10, online, refusing; a bound of 2 s; the scan
// steps the clock 100 ms. opts may add a coordinator.
func newFlightRig(t *testing.T, opts ...func(*Options)) *flightRig {
	t.Helper()
	h := &flightRig{p: &flightPeer{speed: 10, online: true}, clk: &flightClock{t: time.Unix(1_700_000_000, 0)}}
	def := InstanceDef{Members: map[string]MemberDef{
		"SpeedSP": {Kind: MemberBoth, AcceptWithin: 2 * time.Second, Online: "D1__Online"},
		"Refused": {Kind: MemberExpr, Expr: "NOT ACCEPTED(SpeedSP)"},
	}}
	o := Options{
		Program:   "PROGRAM Main\nVAR_EXTERNAL D1 : Drive; END_VAR\n" + peerDriveProg + "\nEND_PROGRAM",
		Libraries: []string{peerDriveLib},
		Driver:    h.p,
		Clock:     h.clk,
		Tags:      []TagDef{InstanceTag("D1", "Drive", def), Input("D1__Online", Init(false))},
	}
	for _, f := range opts {
		f(&o)
	}
	var err error
	h.r, err = New(o)
	if err != nil {
		t.Fatal(err)
	}
	h.scan(1)
	return h
}

// scan runs n scans, the clock 100 ms on before each.
func (h *flightRig) scan(n int) {
	for range n {
		h.clk.add(100 * time.Millisecond)
		h.r.Scan()
	}
}

// The hard condition of slice 12: a program that assigns a both: member
// every scan while the peer shows another value hands it over once. The
// member shows the command while it is in flight, then the peer's value,
// and ACCEPTED() turns FALSE once the bound has passed.
func TestBothRefusedCommandIsHandedOnce(t *testing.T) {
	h := newFlightRig(t)
	n := h.p.count()
	write(t, h.r, "D1.Want", 50.0)
	h.scan(10) // 1 s: in flight
	wantPath(t, h.r, "D1.SpeedSP", 50.0)
	wantPath(t, h.r, "D1.Refused", false)
	h.scan(40) // 5 s on: refused
	if got := h.p.handed(n); len(got) != 1 || got[0] != 50.0 {
		t.Fatalf("over 50 scans assigning 50 to a peer that shows 10, SpeedSP was handed %v, want [50] once", got)
	}
	wantPath(t, h.r, "D1.SpeedSP", 10.0) // the peer's value, not the program's wish
	wantPath(t, h.r, "D1.Refused", true)
}

// The deliveries during the hold do not flicker the member back to the
// peer's old value, scan after scan, and a peer that takes the write ends
// the hold without a refusal.
func TestBothHeldUntilThePeerShowsIt(t *testing.T) {
	h := newFlightRig(t)
	write(t, h.r, "D1.Want", 50.0)
	for i := range 15 {
		h.scan(1)
		if got := readPath(t, h.r, "D1.SpeedSP"); got != 50.0 {
			t.Fatalf("scan %d in flight: SpeedSP = %v, want the command 50 held", i, got)
		}
	}
	h.p.set(func(p *flightPeer) { p.speed = 50 }) // the peer took it
	h.scan(40)
	wantPath(t, h.r, "D1.SpeedSP", 50.0)
	wantPath(t, h.r, "D1.Refused", false)
}

// A REAL is compared as the peer holds it, float32: 0.1 read back from a
// 32-bit REAL is the command, not a refusal, and not the peer moving off
// it either (which would make the program's next assignment a new command,
// every scan).
func TestBothAcceptedAtFloat32(t *testing.T) {
	h := newFlightRig(t)
	h.p.set(func(p *flightPeer) { p.accepts = true })
	n := h.p.count()
	write(t, h.r, "D1.Want", 0.1)
	h.scan(40)
	if got := h.p.handed(n); len(got) != 1 {
		t.Errorf("0.1 to a REAL peer was handed %v, want once", got)
	}
	wantPath(t, h.r, "D1.Refused", false)
	if math.Abs(float64(float32(0.1))-0.1) == 0 {
		t.Fatal("the test needs 0.1 to differ at float32")
	}
}

// What re-arms a refused leaf: another value, an outside write of the
// refused one (an explicit retry), and the peer showing it after all.
func TestBothRefusedRearms(t *testing.T) {
	h := newFlightRig(t)
	write(t, h.r, "D1.Want", 50.0)
	h.scan(40)
	wantPath(t, h.r, "D1.Refused", true)

	n := h.p.count()
	write(t, h.r, "D1.Want", 60.0) // another value: a new command
	h.scan(40)
	if got := h.p.handed(n); len(got) != 1 || got[0] != 60.0 {
		t.Fatalf("another value was handed %v, want [60] once", got)
	}
	wantPath(t, h.r, "D1.Refused", true)

	write(t, h.r, "D1.Want", 0.0) // the program stops assigning
	h.scan(1)
	n = h.p.count()
	write(t, h.r, "D1.SpeedSP", 60.0) // the operator retries the refused value
	h.scan(1)
	if got := h.p.handed(n); len(got) != 1 || got[0] != 60.0 {
		t.Fatalf("an outside write of the refused value was handed %v, want [60]", got)
	}
	wantPath(t, h.r, "D1.Refused", false) // in flight again
	h.scan(40)
	wantPath(t, h.r, "D1.Refused", true)

	h.p.set(func(p *flightPeer) { p.speed = 60 }) // the peer took it after all
	h.scan(1)
	h.scan(1)
	wantPath(t, h.r, "D1.Refused", false)
}

// A write lost to a comms drop: the bound passes while the connection is
// down, and the leaf is refused. When the connection comes back
// (its companion FALSE to TRUE) the leaf is re-armed once: the program's
// next assignment goes out, and the peer takes it.
func TestBothRearmedWhenTheConnectionComesBack(t *testing.T) {
	h := newFlightRig(t)
	h.p.set(func(p *flightPeer) { p.accepts, p.online = true, false })
	n := h.p.count()
	write(t, h.r, "D1.Want", 50.0)
	h.scan(40)
	wantPath(t, h.r, "D1.Refused", true)
	if got := h.p.handed(n); len(got) != 1 {
		t.Fatalf("handed %v while down, want once", got)
	}
	h.p.set(func(p *flightPeer) { p.online = true })
	h.scan(3)
	if got := h.p.handed(n); len(got) != 2 || got[1] != 50.0 {
		t.Fatalf("after the connection came back SpeedSP was handed %v, want a second 50", got)
	}
	h.scan(40)
	wantPath(t, h.r, "D1.SpeedSP", 50.0)
	wantPath(t, h.r, "D1.Refused", false)
}

// The re-arm is once per return: a peer that still refuses after the
// connection came back is handed the value once more, not every scan, and
// not again until the next return.
func TestBothRearmIsOncePerReturn(t *testing.T) {
	h := newFlightRig(t)
	n := h.p.count()
	write(t, h.r, "D1.Want", 50.0)
	h.scan(40)
	h.p.set(func(p *flightPeer) { p.online = false })
	h.scan(2)
	h.p.set(func(p *flightPeer) { p.online = true })
	h.scan(60)
	if got := h.p.handed(n); len(got) != 2 {
		t.Fatalf("one return of the connection handed %v, want the command twice in all", got)
	}
	wantPath(t, h.r, "D1.Refused", true)
	h.p.set(func(p *flightPeer) { p.online = false })
	h.scan(2)
	h.p.set(func(p *flightPeer) { p.online = true })
	h.scan(60)
	if got := h.p.handed(n); len(got) != 3 {
		t.Fatalf("a second return handed %v, want three in all", got)
	}
}

// A bound under MinAcceptWithin is raised to it: a fast class still leaves
// the write its round trip.
func TestBothBoundFloor(t *testing.T) {
	if got := acceptWithin(10 * time.Millisecond); got != MinAcceptWithin {
		t.Errorf("acceptWithin(10ms) = %v, want %v", got, MinAcceptWithin)
	}
	if got := acceptWithin(0); got != DefaultAcceptWithin {
		t.Errorf("acceptWithin(0) = %v, want %v", got, DefaultAcceptWithin)
	}
	if got := acceptWithin(5 * time.Second); got != 5*time.Second {
		t.Errorf("acceptWithin(5s) = %v", got)
	}
}

// ACCEPTED takes one both: leaf; anything else is refused at load, naming
// the fix. AcceptWithin and Online belong to a both: member.
func TestAcceptedRefusals(t *testing.T) {
	for name, c := range map[string]struct {
		def  map[string]MemberDef
		want string
	}{
		"memory": {map[string]MemberDef{"SpeedSP": {Kind: MemberBoth}, "Refused": {Kind: MemberExpr, Expr: "ACCEPTED(Want)"}}, "Want of Drive is a memory: member, and ACCEPTED tells whether the peer took the last write to a both: member; SpeedSP of Drive is one"},
		"root":   {map[string]MemberDef{"SpeedSP": {Kind: MemberBoth}, "Refused": {Kind: MemberExpr, Expr: "ACCEPTED(D1)"}}, "names the instance D1"},
		"bound":  {map[string]MemberDef{"Want": {Kind: MemberMemory, AcceptWithin: time.Second}}, "AcceptWithin and Online are for a MemberBoth"},
		"online": {map[string]MemberDef{"Want": {Kind: MemberMemory, Online: "X"}}, "AcceptWithin and Online are for a MemberBoth"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := New(Options{
				Program:   "PROGRAM Main\nVAR_EXTERNAL D1 : Drive; END_VAR\nEND_PROGRAM",
				Libraries: []string{peerDriveLib},
				Tags:      []TagDef{InstanceTag("D1", "Drive", InstanceDef{Members: c.def})},
			})
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("New = %v, want an error containing %q", err, c.want)
			}
		})
	}
}

// flightClock is a virtual Clock the rig moves by hand.
type flightClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *flightClock) Now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *flightClock) add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

// An operator's write, which nothing assigns again, shows while it is in
// flight: the peer's next reads do not flick it back to the old value
// before the bound has passed.
func TestBothOutsideWriteHeldInFlight(t *testing.T) {
	h := newFlightRig(t)
	write(t, h.r, "D1.SpeedSP", 50.0)
	for i := range 15 {
		h.scan(1)
		if got := readPath(t, h.r, "D1.SpeedSP"); got != 50.0 {
			t.Fatalf("scan %d in flight: SpeedSP = %v, want the operator's 50 held", i, got)
		}
	}
	h.scan(10)
	wantPath(t, h.r, "D1.SpeedSP", 10.0)
	wantPath(t, h.r, "D1.Refused", true)
}

// A new leadership forgets the refusal: the new leader's program assigns
// the value, and it goes out once (it may be the leader the peer listens
// to now).
func TestBothRefusalForgottenOnTakeover(t *testing.T) {
	lead := &pushLead{lead: true}
	h := newFlightRig(t, func(o *Options) { o.Coordinator = lead })
	n := h.p.count()
	write(t, h.r, "D1.Want", 50.0)
	h.scan(40)
	wantPath(t, h.r, "D1.Refused", true)
	lead.lead = false
	h.scan(1)
	lead.lead = true
	h.scan(3)
	wantPath(t, h.r, "D1.Refused", false)
	if got := h.p.handed(n); len(got) != 2 || got[1] != 50.0 {
		t.Fatalf("after a takeover SpeedSP was handed %v, want a second 50", got)
	}
}

// sends counts what a driver that sends only what changed would send of
// SpeedSP: each push that hands it after one that did not, or with another
// value. The push is the whole output set, so a leaf in it rides every
// push while another output changes.
func (p *flightPeer) sends(n int) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := 0
	var last any
	had := false
	for _, x := range p.pushes[n:] {
		v, ok := x["D1.SpeedSP"]
		if ok && (!had || v != last) {
			out++
		}
		last, had = v, ok
	}
	return out
}

// With another output changing every scan the push goes out every scan:
// the refused command still goes to the peer once, and is out of the push
// once refused.
func TestBothRefusedOnceAmongChangingOutputs(t *testing.T) {
	h := newFlightRig(t, func(o *Options) {
		o.Program = strings.Replace(o.Program, "END_PROGRAM", "Tick := Tick + 1;\nEND_PROGRAM", 1)
		o.Program = strings.Replace(o.Program, "VAR_EXTERNAL D1 : Drive;", "VAR_EXTERNAL D1 : Drive; Tick : DINT;", 1)
		o.Tags = append(o.Tags, Output("Tick", Init(int64(0))))
	})
	n := h.p.count()
	write(t, h.r, "D1.Want", 50.0)
	h.scan(50)
	if got := h.p.sends(n); got != 1 {
		t.Fatalf("SpeedSP was sent %d times among 50 pushes, want once", got)
	}
	if got := h.p.handed(h.p.count() - 1); len(got) != 0 {
		t.Errorf("the refused command is still in the push: %v", got)
	}
}

// A push the driver never takes (every write fails) starts no bound from a
// hand-over: the command is refused at twice the bound from when it was
// made, and leaves the push, rather than being offered every scan for good.
func TestBothNeverHandedIsRefused(t *testing.T) {
	h := newFlightRig(t)
	h.p.set(func(p *flightPeer) { p.fail = true })
	write(t, h.r, "D1.Want", 50.0)
	h.scan(30) // 3 s: past the bound, not twice it
	wantPath(t, h.r, "D1.Refused", false)
	h.scan(20)
	wantPath(t, h.r, "D1.Refused", true)
	wantPath(t, h.r, "D1.SpeedSP", 10.0)
	n := h.p.count()
	h.scan(10)
	if got := h.p.handed(n); len(got) != 0 {
		t.Errorf("a refused command was offered again: %v", got)
	}
	// The driver recovers: the command no push took gets its go, once,
	// and a peer that takes it is not refused.
	h.p.set(func(p *flightPeer) { p.fail, p.accepts = false, true })
	h.scan(40)
	if got := h.p.handed(n); len(got) != 1 || got[0] != 50.0 {
		t.Fatalf("after the driver recovered SpeedSP was handed %v, want 50 once", got)
	}
	wantPath(t, h.r, "D1.SpeedSP", 50.0)
	wantPath(t, h.r, "D1.Refused", false)
}

// A takeover hold longer than twice the bound pushes nothing: the command
// it held back is not refused for good, and goes out when the hold ends.
func TestBothHeldBackByAPushHoldGoesOutAfter(t *testing.T) {
	h := newFlightRig(t)
	h.p.set(func(p *flightPeer) { p.accepts = true })
	h.r.hold.mu.Lock()
	h.r.hold.cfg = &TakeoverHold{Release: "NoSuchRelease", Max: time.Hour}
	h.r.hold.holding, h.r.hold.since = true, h.clk.Now()
	h.r.hold.mu.Unlock()
	n := h.p.count()
	write(t, h.r, "D1.Want", 50.0)
	h.scan(80)
	if got := h.p.handed(n); len(got) != 0 {
		t.Fatalf("pushed during the hold: %v", got)
	}
	h.r.hold.mu.Lock()
	h.r.hold.holding = false
	h.r.hold.mu.Unlock()
	h.scan(40)
	if got := h.p.handed(n); len(got) != 1 || got[0] != 50.0 {
		t.Fatalf("after the hold SpeedSP was handed %v, want 50 once", got)
	}
	wantPath(t, h.r, "D1.Refused", false)
}

// An outage shorter than the bound, during the flight: the write may have
// been lost to it, so when the bound passes with the connection back the
// leaf is re-armed, not refused, and the program's next assignment goes out.
func TestBothShortOutageDuringTheFlightRearms(t *testing.T) {
	h := newFlightRig(t)
	n := h.p.count()
	write(t, h.r, "D1.Want", 50.0)
	h.scan(1)
	h.p.set(func(p *flightPeer) { p.online = false })
	h.scan(5)
	h.p.set(func(p *flightPeer) { p.online, p.accepts = true, true })
	h.scan(30)
	if got := h.p.handed(n); len(got) != 2 {
		t.Fatalf("SpeedSP was handed %v, want a second time after the outage", got)
	}
	wantPath(t, h.r, "D1.SpeedSP", 50.0)
	wantPath(t, h.r, "D1.Refused", false)
}

// A refused command the peer shows after all is accepted, and the
// program's assignment of it is no new command: nothing is sent to a peer
// that already holds it.
func TestBothLateAcceptSendsNothingMore(t *testing.T) {
	h := newFlightRig(t)
	n := h.p.count()
	write(t, h.r, "D1.Want", 50.0)
	h.scan(40)
	wantPath(t, h.r, "D1.Refused", true)
	h.p.set(func(p *flightPeer) { p.speed = 50 })
	h.scan(20)
	wantPath(t, h.r, "D1.Refused", false)
	if got := h.p.handed(n); len(got) != 1 {
		t.Errorf("SpeedSP was handed %v, want once: the peer took it late", got)
	}
	h.p.set(func(p *flightPeer) { p.speed = 30 }) // the peer moves off it
	h.scan(2)
	if got := h.p.handed(n); len(got) != 2 || got[1] != 50.0 {
		t.Errorf("after the peer moved off, SpeedSP was handed %v, want the program's 50 again", got)
	}
}

// A Go write (SetPath) of the refused value is no new command, and the
// member keeps showing the peer's value.
func TestBothSetPathOfTheRefusedValue(t *testing.T) {
	h := newFlightRig(t)
	write(t, h.r, "D1.Want", 50.0)
	h.scan(40)
	write(t, h.r, "D1.Want", 0.0)
	h.scan(1)
	n := h.p.count()
	if err := h.r.Tags().SetPath("D1.SpeedSP", 50.0); err != nil {
		t.Fatal(err)
	}
	wantPath(t, h.r, "D1.SpeedSP", 10.0)
	h.scan(3)
	if got := h.p.handed(n); len(got) != 0 {
		t.Errorf("a Go write of the refused value was handed %v", got)
	}
}

// Each new both: command tells the driver to forget what it last sent of
// the member (io.OutputForgetter), so a command of the value it sent before
// the peer moved off it goes out again; a steady command does not.
func TestBothNewCommandIsForgotten(t *testing.T) {
	h := newFlightRig(t)
	h.p.set(func(p *flightPeer) { p.accepts = true })
	write(t, h.r, "D1.Want", 50.0)
	h.scan(10)
	forgot := func() int { h.p.mu.Lock(); defer h.p.mu.Unlock(); return len(h.p.forgot) }
	if got := forgot(); got != 1 {
		t.Fatalf("the first command forgot %d times, want once", got)
	}
	h.p.set(func(p *flightPeer) { p.speed = 30 }) // another client moves it
	h.scan(10)
	if got := forgot(); got != 2 {
		t.Errorf("the program's 50 again after the peer moved: forgot %d times in all, want 2", got)
	}
	wantPath(t, h.r, "D1.SpeedSP", 50.0)
}

// The bound runs from when the push handed the command over, not from the
// scan's start (#1458 slice 14c): a driver that sends after it is handed a
// command (a Sparkplug host gives up within its own window of being handed
// it) never sees the hold end first, however long the scan took to get to
// its push.
func TestBothBoundRunsFromTheHandOver(t *testing.T) {
	h := newFlightRig(t)
	h.p.set(func(p *flightPeer) { p.slow, p.clk = 1900*time.Millisecond, h.clk })
	write(t, h.r, "D1.Want", 50.0)
	h.scan(1) // the push takes 1.9 s to hand it over
	h.p.set(func(p *flightPeer) { p.slow = 0 })
	h.scan(15) // 3.5 s from that scan's start, 1.5 s from the hand-over
	wantPath(t, h.r, "D1.SpeedSP", 50.0)
	wantPath(t, h.r, "D1.Refused", false)
	h.scan(10) // 2.5 s from the hand-over: refused
	wantPath(t, h.r, "D1.Refused", true)
}
