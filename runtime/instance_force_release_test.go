package runtime

import (
	"testing"

	"github.com/joyautomation/nautilus/lang/ir"
)

// Releasing a force on a to: member (naut-lead's rulings, 11-29): the force
// counted as a write, so the member's own value goes out, the one it would
// hold with no force at all; an event: member never gets a press nobody made
// nor keeps a forced value; a read-back member whose device never answered
// sends no placeholder.

// releaseEvent over every row of the table, BOOL and INT alike.
func TestReleaseEventTable(t *testing.T) {
	b, i := ir.BoolVal, func(v int64) ir.Value { return ir.IntVal(v) }
	for _, c := range []struct {
		name    string
		own, at ir.Value
		want    eventRelease
	}{
		{"idle own over a non-idle device: its falling edge", b(false), b(true), eventSendOwn},
		{"idle own over a non-idle number", i(0), i(7), eventSendOwn},
		{"non-idle own over an idle device: no press", b(true), b(false), eventRebase},
		{"non-idle own over an idle number", i(5), i(0), eventRebase},
		{"non-idle own over another non-idle: idle, no press, no latch", i(5), i(7), eventIdle},
		{"equal non-idle: nothing sent, the baseline pinned", b(true), b(true), eventRebase},
		{"equal idle", b(false), b(false), eventSendOwn},
		{"equal number: nothing sent, the baseline pinned", i(7), i(7), eventRebase},
	} {
		if got := releaseEvent(c.own, c.at); got != c.want {
			t.Errorf("%s: releaseEvent(%v, %v) = %v, want %v", c.name, c.own, c.at, got, c.want)
		}
	}
}

// stopPushes is every value of Cmd.Stop handed over since push n.
func stopPushes(p *pushRig, n int) []any { return p.d.since(n, "P101.Cmd.Stop") }

// An event: member the API pressed (TRUE), forced FALSE and released: the
// device keeps FALSE, and the own TRUE is never sent, not at the release,
// not after the driver asks for every output (its baseline is pinned). A
// later press, after the member went FALSE, goes out.
func TestPushEventReleaseNeverPresses(t *testing.T) {
	p := newPushRig(t, "", pumpDef(), false)
	p.r.Scan()
	p.r.Scan()
	write(t, p.r, "P101.Cmd.Stop", true)
	p.r.Scan()
	wantHanded(t, p.d.last(t), "P101.Cmd.Stop", true)
	if err := p.r.Tags().Force("P101.Cmd.Stop", false); err != nil {
		t.Fatal(err)
	}
	p.r.Scan()
	wantHanded(t, p.d.last(t), "P101.Cmd.Stop", false)
	n := p.d.count()
	p.r.Tags().Unforce("P101.Cmd.Stop")
	p.r.Scan()
	wantPath(t, p.r, "P101.Cmd.Stop", true)
	p.d.ask()
	p.r.Scan()
	p.r.Scan()
	for _, v := range stopPushes(p, n) {
		if v == true {
			t.Fatalf("the release pressed Cmd.Stop: pushes %v", stopPushes(p, n))
		}
	}
	write(t, p.r, "P101.Cmd.Stop", false)
	p.r.Scan()
	write(t, p.r, "P101.Cmd.Stop", true)
	p.r.Scan()
	if got := stopPushes(p, n); len(got) == 0 || got[len(got)-1] != true {
		t.Errorf("a real press after the release did not go out: %v", got)
	}
	// The pin goes with the member's first change: once the member is FALSE
	// again and the device has it, a driver asking for every output gets
	// no event re-sent (never sent twice), and the next press still goes out.
	write(t, p.r, "P101.Cmd.Stop", false)
	p.r.Scan()
	m := p.d.count()
	p.d.ask()
	p.r.Scan()
	p.r.Scan()
	if got := stopPushes(p, m); len(got) != 0 {
		t.Errorf("an ask re-sent Cmd.Stop: %v", got)
	}
	write(t, p.r, "P101.Cmd.Stop", true)
	p.r.Scan()
	if got := stopPushes(p, m); len(got) == 0 || got[len(got)-1] != true {
		t.Errorf("a press after a release and an ask did not go out: %v", got)
	}
}

// Forced to the value it already holds and released: nothing new goes out.
func TestPushEventReleaseOfTheSameValue(t *testing.T) {
	p := newPushRig(t, "", pumpDef(), false)
	p.r.Scan()
	p.r.Scan()
	write(t, p.r, "P101.Cmd.Stop", true)
	p.r.Scan()
	if err := p.r.Tags().Force("P101.Cmd.Stop", true); err != nil {
		t.Fatal(err)
	}
	p.r.Scan()
	n := p.d.count()
	p.r.Tags().Unforce("P101.Cmd.Stop")
	p.r.Scan()
	p.r.Scan()
	for _, v := range stopPushes(p, n) {
		if v != true {
			t.Errorf("a release of the value held sent %v", stopPushes(p, n))
		}
	}
}

// spDef adds SpeedSP (REAL := 50.0) as a to: member, with a read-back when
// rb names one.
func spDef(rb string) InstanceDef {
	d := pumpDef()
	d.Members["SpeedSP"] = MemberDef{Kind: MemberTo, Readback: rb}
	return d
}

// The seed: a to: member nothing wrote, forced and released, sends its
// initialiser (what it holds with no force), as a forced output tag does.
func TestPushReleaseSendsTheSeed(t *testing.T) {
	p := newPushRig(t, "", spDef(""), false)
	p.r.Scan()
	if err := p.r.Tags().Force("P101.SpeedSP", 0.0); err != nil {
		t.Fatal(err)
	}
	p.r.Scan()
	wantHanded(t, p.d.last(t), "P101.SpeedSP", 0.0)
	p.r.Tags().Unforce("P101.SpeedSP")
	p.r.Scan()
	wantHanded(t, p.d.last(t), "P101.SpeedSP", 50.0)
}

// An adopted read-back wins over the initialiser: adopted 40 before the
// force, the release sends 40.
func TestPushReleaseSendsTheAdoptedReadback(t *testing.T) {
	p := newPushRig(t, "", spDef("Speed"), false)
	p.d.set("P101.Speed", 40.0)
	p.r.Scan()
	p.r.Scan()
	wantPath(t, p.r, "P101.SpeedSP", 40.0)
	wantAbsent(t, p.d.last(t), "P101.SpeedSP")
	if err := p.r.Tags().Force("P101.SpeedSP", 0.0); err != nil {
		t.Fatal(err)
	}
	p.r.Scan()
	p.r.Tags().Unforce("P101.SpeedSP")
	p.r.Scan()
	wantHanded(t, p.d.last(t), "P101.SpeedSP", 40.0)
}

// Forced before its first read-back: once a read-back has been delivered,
// the release sends the seed (no adoption on release); if none ever was
// (the device offline since the start), nothing is sent, and nothing when
// the device answers either.
func TestPushReleaseOfAReadbackMemberForcedFirst(t *testing.T) {
	t.Run("read-back delivered", func(t *testing.T) {
		p := newPushRig(t, "", spDef("Speed"), false)
		p.r.Scan()
		if err := p.r.Tags().Force("P101.SpeedSP", 10.0); err != nil {
			t.Fatal(err)
		}
		p.r.Scan()
		p.d.set("P101.Speed", 10.0)
		p.r.Scan()
		p.r.Tags().Unforce("P101.SpeedSP")
		p.r.Scan()
		wantHanded(t, p.d.last(t), "P101.SpeedSP", 50.0)
	})
	t.Run("never delivered", func(t *testing.T) {
		p := newPushRig(t, "", spDef("Speed"), false)
		p.r.Scan()
		if err := p.r.Tags().Force("P101.SpeedSP", 10.0); err != nil {
			t.Fatal(err)
		}
		p.r.Scan()
		n := p.d.count()
		p.r.Tags().Unforce("P101.SpeedSP")
		p.r.Scan()
		p.d.set("P101.Speed", 30.0) // the device answers
		p.r.Scan()
		p.r.Scan()
		for _, v := range p.d.since(n, "P101.SpeedSP") {
			t.Errorf("a placeholder went out: %v", v)
		}
		wantPath(t, p.r, "P101.SpeedSP", 30.0) // adopted, as for a member nothing wrote
	})
}

// The idle-once hand-over (releaseEvent's third row, which a BOOL event
// never reaches, so it is set here directly): idle goes out once, the own
// value never, not even after the driver asks for every output.
func TestPushIdleOnceHandsOverIdleOnly(t *testing.T) {
	p := newPushRig(t, "", pumpDef(), false)
	p.r.Scan()
	p.r.Scan()
	write(t, p.r, "P101.Cmd.Stop", true)
	p.r.Scan()
	in := p.r.tags.instanceOf("P101")
	p.r.tags.mu.Lock()
	for i := range in.push {
		if l := &in.push[i]; l.key == "P101.Cmd.Stop" {
			l.idleOnce = true
			l.based, l.base, l.live, l.pinned = true, ir.BoolVal(true), false, true
		}
	}
	p.r.tags.pushRev++
	p.r.tags.mu.Unlock()
	n := p.d.count()
	p.r.Scan()
	p.d.ask()
	p.r.Scan()
	p.r.Scan()
	got := stopPushes(p, n)
	if len(got) == 0 || got[0] != false {
		t.Fatalf("pushes of Cmd.Stop = %v, want FALSE first", got)
	}
	for _, v := range got {
		if v == true {
			t.Errorf("the own value went out after idle: %v", got)
		}
	}
}

// A forced FALSE the driver never confirmed taking (its push failed), then
// released with no ask from the driver: the own TRUE is not sent again to a
// device that already took it once (Fable's re-check of #1537).
func TestPushEventReleaseAfterAFailedForcedPush(t *testing.T) {
	p := newPushRig(t, "", pumpDef(), false)
	p.r.Scan()
	p.r.Scan()
	write(t, p.r, "P101.Cmd.Stop", true)
	p.r.Scan()
	wantHanded(t, p.d.last(t), "P101.Cmd.Stop", true)
	if err := p.r.Tags().Force("P101.Cmd.Stop", false); err != nil {
		t.Fatal(err)
	}
	p.d.mu.Lock()
	p.d.fail = true
	p.d.mu.Unlock()
	p.r.Scan()
	p.d.mu.Lock()
	p.d.fail = false
	p.d.mu.Unlock()
	n := p.d.count()
	p.r.Tags().Unforce("P101.Cmd.Stop")
	p.r.Scan()
	p.r.Scan()
	for _, v := range stopPushes(p, n) {
		if v == true {
			t.Fatalf("the release pressed Cmd.Stop again: %v", stopPushes(p, n))
		}
	}
}

// Released while the driver is writing the forced FALSE: the own TRUE is
// not sent after it.
func TestPushEventReleaseDuringTheForcedWrite(t *testing.T) {
	p := newPushRig(t, "", pumpDef(), false)
	p.r.Scan()
	p.r.Scan()
	write(t, p.r, "P101.Cmd.Stop", true)
	p.r.Scan()
	if err := p.r.Tags().Force("P101.Cmd.Stop", false); err != nil {
		t.Fatal(err)
	}
	n := p.d.count()
	p.d.mu.Lock()
	p.d.during = func() { p.r.Tags().Unforce("P101.Cmd.Stop") }
	p.d.mu.Unlock()
	p.r.Scan()
	p.r.Scan()
	p.r.Scan()
	got := stopPushes(p, n)
	if len(got) == 0 || got[0] != false {
		t.Fatalf("pushes of Cmd.Stop = %v, want the forced FALSE first", got)
	}
	for _, v := range got {
		if v == true {
			t.Errorf("the release pressed Cmd.Stop again: %v", got)
		}
	}
}
