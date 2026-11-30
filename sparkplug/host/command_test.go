package host

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/sparkplug"
	"github.com/joyautomation/nautilus/sparkplug/spb"
)

// A struct wiring both: command (Binding.Command, #1458 slice 14c) goes out
// once per command the runtime names (ForgetOutput), at its one flush, or
// not at all.

// The hold the project gives a both: member and the host's give-up come
// from one interval, and the hold always outlasts the give-up by at least
// one coalesce window: the runtime never refuses a command the host may
// still publish.
func TestCommandWindowsAgree(t *testing.T) {
	if got := AcceptWithin(0); got != 3*time.Second {
		t.Errorf("AcceptWithin(default) = %v, want 3s", got)
	}
	if got := AcceptWithin(2 * time.Second); got != 6*time.Second {
		t.Errorf("AcceptWithin(2s) = %v, want 3 x the interval, 6s", got)
	}
	for _, ci := range []time.Duration{0, time.Millisecond, 20 * time.Millisecond, 100 * time.Millisecond, 500 * time.Millisecond, time.Second, 1500 * time.Millisecond, 2 * time.Second, 10 * time.Second} {
		eff := ci
		if eff <= 0 {
			eff = defaultCommandInterval
		}
		hold, give := AcceptWithin(ci), CommandGiveUp(ci)
		if give < eff {
			t.Errorf("interval %v: the give-up %v is under one coalesce window: a command would be dropped before its flush", ci, give)
		}
		if hold < give+eff {
			t.Errorf("interval %v: the hold %v ends less than a coalesce window after the give-up %v", ci, hold, give)
		}
		// A publish that starts by the give-up is on the wire, or failed,
		// two write timeouts later (paho's hand-off, then the socket).
		if w := commandWriteTimeout(ci); w <= 0 || give+2*w >= hold {
			t.Errorf("interval %v: write timeout %v: give-up %v + two of it is not inside the hold %v", ci, w, give, hold)
		}
	}
	// Only a host with a command binding bounds its publishes.
	withCmd, err := New(commandManifest(), Config{BrokerURL: "tcp://127.0.0.1:1", HostID: "h", Primary: true})
	if err != nil {
		t.Fatal(err)
	}
	plain, err := New(testManifest(), Config{BrokerURL: "tcp://127.0.0.1:1", HostID: "h", Primary: true})
	if err != nil {
		t.Fatal(err)
	}
	if withCmd.writeTimeout() != commandWriteTimeout(0) || plain.writeTimeout() != 0 {
		t.Errorf("write timeouts %v and %v, want %v with a command binding and none without", withCmd.writeTimeout(), plain.writeTimeout(), commandWriteTimeout(0))
	}
}

// commandManifest is testManifest with Pump1.Speed a both: leaf, and a
// device-level template whose Speed is one too.
func commandManifest() Manifest {
	m := testManifest()
	for i := range m.Tags {
		if m.Tags[i].Name == "W6_Pump1_Speed" {
			m.Tags[i].Command = true
		}
	}
	m.Types = append(m.Types, TypeDef{Name: "Valve", Fields: []FieldDef{
		{Name: "Count", Type: "Int32", IECType: "INT"},
		{Name: "Mode", Type: "Int32", IECType: "Mode", Enum: []EnumMember{{Name: "Idle", Value: 0}, {Name: "Run", Value: 10}}},
		{Name: "Small", Type: "Int8"},
	}})
	for _, f := range []string{"Count", "Mode", "Small"} {
		m.Tags = append(m.Tags, Binding{Name: "W6_V1." + f, Node: "W6", Metric: "V1", Member: f, Type: "Valve", Writable: true, Command: true})
	}
	m.Tags = append(m.Tags,
		Binding{Name: "W6_V1", Node: "W6", Metric: "V1", Type: "Valve"},
		Binding{Name: "W6_PLC1_Mot", Node: "W6", Device: "PLC1", Metric: "Mot", Type: "Motor"},
		Binding{Name: "W6_PLC1_Mot.Speed", Node: "W6", Device: "PLC1", Metric: "Mot", Member: "Speed", Type: "Motor", Writable: true, Command: true})
	return m
}

func startCommandDriver(t *testing.T, cfg Config) *Driver {
	t.Helper()
	d, err := New(commandManifest(), cfg, WithLogger(quietLogger()))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	d.Start(context.Background())
	t.Cleanup(d.Stop)
	return d
}

// command hands the driver one both: command the way the runtime does:
// ForgetOutput, then the push.
func command(t *testing.T, d *Driver, name string, v any) {
	t.Helper()
	d.ForgetOutput(name)
	if err := d.WriteOutputs(map[string]any{name: v}); err != nil {
		t.Fatal(err)
	}
}

// carries says a message on topic carries the metric (a both: command's
// partial template), not a Rebirth request.
func carries(topic, metric string) func(recMsg) bool {
	return func(m recMsg) bool {
		if m.topic != topic {
			return false
		}
		p, err := sparkplug.DecodePayload(m.payload)
		if err != nil {
			return false
		}
		for _, mm := range p.Metrics {
			if mm.Name == metric {
				return true
			}
		}
		return false
	}
}

func TestCommandManifestRefusesCommandWithoutMember(t *testing.T) {
	m := testManifest()
	m.Tags = append(m.Tags, Binding{Name: "X", Node: "W6", Metric: "Pump1", Type: "Motor", Writable: true, Command: true})
	if err := m.Validate(); err == nil {
		t.Fatal("a command binding without a member validated")
	}
}

// The push keeps a both: leaf in every snapshot: only a named command goes
// out, once, the first snapshot's included, and a value change the runtime
// did not name a command never does.
func TestCommandGoesOutOncePerNamedCommand(t *testing.T) {
	srv, addr := startBroker(t, "")
	t.Cleanup(func() { _ = closeBroker(srv) })
	obs := newObserver(t, addr, "obs-cmd-once", "spBv1.0/G/NCMD/+", "spBv1.0/G/DCMD/+/+")
	d := startCommandDriver(t, testConfig(addr, "h-cmd-once"))
	waitConnected(t, d)
	bringW6Online(t, d, addr, "edge-cmd-once")

	// The first snapshot carries a command: it is no baseline.
	d.ForgetOutput("W6_Pump1_Speed")
	if err := d.WriteOutputs(outputSnapshot(d, map[string]any{"W6_Pump1_Speed": 10.0})); err != nil {
		t.Fatal(err)
	}
	obs.wait(t, "the first snapshot's command", carries("spBv1.0/G/NCMD/W6", "Pump1"))
	// The push hands the leaf every scan, and once with another value the
	// runtime did not name a command: nothing more goes out.
	scanFor(t, d, 5, map[string]any{"W6_Pump1_Speed": 10.0})
	scanFor(t, d, 3, map[string]any{"W6_Pump1_Speed": 11.0})
	if n := obs.count(carries("spBv1.0/G/NCMD/W6", "Pump1")); n != 1 {
		t.Fatalf("NCMDs = %d, want 1: a both: leaf goes out only when the runtime names a command", n)
	}
	// The runtime names a command of the value the host last sent (the
	// edge moved off it): it goes out again, once.
	command(t, d, "W6_Pump1_Speed", 10.0)
	scanFor(t, d, 3, map[string]any{"W6_Pump1_Speed": 10.0})
	if n := obs.count(carries("spBv1.0/G/NCMD/W6", "Pump1")); n != 2 {
		t.Fatalf("NCMDs = %d, want 2", n)
	}
	// A device's member goes out as a DCMD.
	command(t, d, "W6_PLC1_Mot.Speed", 3.0)
	obs.wait(t, "the device member's DCMD", carries("spBv1.0/G/DCMD/W6/PLC1", "Mot"))
}

// A command for a dark node is dropped, counted, and not sent when the node
// births: the runtime's hold re-arms it on the node's return.
func TestCommandForDarkNodeIsNotParked(t *testing.T) {
	srv, addr := startBroker(t, "")
	t.Cleanup(func() { _ = closeBroker(srv) })
	obs := newObserver(t, addr, "obs-cmd-dark", "spBv1.0/G/NCMD/+")
	d := startCommandDriver(t, testConfig(addr, "h-cmd-dark"))
	waitConnected(t, d)
	baselineScan(t, d)
	command(t, d, "W6_Pump1_Speed", 20.0)
	deadline := time.Now().Add(3 * time.Second)
	for d.Status().WriteDrops == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if s := d.Status(); s.WriteDrops != 1 || s.QueuedWrites != 0 {
		t.Fatalf("drops %d, queued %d: want the command dropped, not parked", s.WriteDrops, s.QueuedWrites)
	}
	bringW6Online(t, d, addr, "edge-cmd-dark")
	time.Sleep(300 * time.Millisecond)
	if n := obs.count(isCommandFor("spBv1.0/G/NCMD/W6")); n != 0 {
		t.Fatalf("the node's birth released %d commands; a both: command is never parked", n)
	}
}

// A failed publish is not retried by the host, and a command not published
// within its give-up is dropped.
func TestCommandFailedOrLateIsNotSent(t *testing.T) {
	srv, addr := startBroker(t, "")
	t.Cleanup(func() { _ = closeBroker(srv) })
	obs := newObserver(t, addr, "obs-cmd-fail", "spBv1.0/G/NCMD/+")
	d := startCommandDriver(t, testConfig(addr, "h-cmd-fail"))
	waitConnected(t, d)
	bringW6Online(t, d, addr, "edge-cmd-fail")
	baselineScan(t, d)

	fail := func() error { return errors.New("broker gone") }
	testHookPublish.Store(&fail)
	t.Cleanup(func() { testHookPublish.Store(nil) })
	command(t, d, "W6_Pump1_Speed", 30.0)
	time.Sleep(150 * time.Millisecond)
	testHookPublish.Store(nil)
	// Another output's write makes the writer flush again: the failed
	// command does not ride with it.
	scanFor(t, d, 2, map[string]any{"W6_Skid1_Drive_Run": true})
	if pump1Sent(obs) > 0 {
		t.Fatal("the failed both: command was requeued and sent")
	}

	// Late: the writer reaches it past its give-up.
	give := CommandGiveUp(d.cfg.CommandInterval)
	slow := func() { time.Sleep(give + 100*time.Millisecond) }
	testHookAfterSwap.Store(&slow)
	t.Cleanup(func() { testHookAfterSwap.Store(nil) })
	command(t, d, "W6_Pump1_Speed", 31.0)
	time.Sleep(give + 500*time.Millisecond)
	testHookAfterSwap.Store(nil)
	if pump1Sent(obs) > 0 {
		t.Fatal("a both: command past its give-up was published")
	}
}

// A command the host cannot send now (no session, a closed plain gate) is
// dropped, never held for later.
func TestCommandNotHeld(t *testing.T) {
	d, _ := newTestDriver(t, commandManifest(), Config{Primary: true, Log: quietLogger()})
	d.log = quietLogger()
	command(t, d, "W6_Pump1_Speed", 1.0)
	d.flushWrites() // no session
	if d.hasPending() || d.cmdDrops.Load() != 1 {
		t.Fatalf("pending %v, drops %d: want the command dropped with no session", d.hasPending(), d.cmdDrops.Load())
	}

	srv, addr := startBroker(t, "")
	t.Cleanup(func() { _ = closeBroker(srv) })
	obs := newObserver(t, addr, "obs-cmd-gate", "spBv1.0/G/NCMD/+")
	var open atomic.Bool
	d2 := startCommandDriver(t, testConfig(addr, "h-cmd-gate"))
	d2.SetWriteGate(open.Load)
	d2.PlainWriteGate()
	waitConnected(t, d2)
	bringW6Online(t, d2, addr, "edge-cmd-gate")
	baselineScan(t, d2)
	command(t, d2, "W6_Pump1_Speed", 2.0)
	time.Sleep(150 * time.Millisecond)
	open.Store(true)
	scanFor(t, d2, 2, map[string]any{"W6_Skid1_Drive_Run": true})
	if pump1Sent(obs) > 0 {
		t.Fatal("a both: command held across a closed gate went out when it opened")
	}
}

// A value handed while a command is in flight, with no command named, is
// not owed when the command lands (markWritten's rule for other outputs).
func TestCommandLandingOwesNothing(t *testing.T) {
	srv, addr := startBroker(t, "")
	t.Cleanup(func() { _ = closeBroker(srv) })
	obs := newObserver(t, addr, "obs-cmd-owe", "spBv1.0/G/NCMD/+")
	d := startCommandDriver(t, testConfig(addr, "h-cmd-owe"))
	waitConnected(t, d)
	bringW6Online(t, d, addr, "edge-cmd-owe")
	baselineScan(t, d)
	once := false
	hook := func() {
		if !once {
			once = true
			_ = d.WriteOutputs(map[string]any{"W6_Pump1_Speed": 41.0})
		}
	}
	testHookAfterSwap.Store(&hook)
	t.Cleanup(func() { testHookAfterSwap.Store(nil) })
	command(t, d, "W6_Pump1_Speed", 40.0)
	obs.wait(t, "the command", carries("spBv1.0/G/NCMD/W6", "Pump1"))
	time.Sleep(300 * time.Millisecond)
	if n := obs.count(carries("spBv1.0/G/NCMD/W6", "Pump1")); n != 1 {
		t.Fatalf("NCMDs = %d, want 1", n)
	}
	m := obs.wait(t, "the command", carries("spBv1.0/G/NCMD/W6", "Pump1"))
	p, _ := sparkplug.DecodePayload(m.payload)
	if len(p.Metrics) != 1 {
		t.Fatalf("the NCMD carries %d metrics, want the command alone", len(p.Metrics))
	}
	if v := memberOf(t, tmplOf(t, p.Metrics[0]), "Speed"); v.Value != 40.0 || v.Datatype != spb.DataType_Double {
		t.Errorf("sent %v, want 40", v.Value)
	}
}

// pump1Sent counts the NCMDs carrying Pump1 (a both: command).
func pump1Sent(obs *observer) int { return obs.count(carries("spBv1.0/G/NCMD/W6", "Pump1")) }

// A member write goes out at the member's own datatype, an enumerated one
// by its number, and a value the datatype cannot hold is refused, never
// wrapped.
func TestCommandEncodesAtTheMembersDatatype(t *testing.T) {
	srv, addr := startBroker(t, "")
	t.Cleanup(func() { _ = closeBroker(srv) })
	obs := newObserver(t, addr, "obs-cmd-dt", "spBv1.0/G/NCMD/+")
	d := startCommandDriver(t, testConfig(addr, "h-cmd-dt"))
	waitConnected(t, d)
	bringW6Online(t, d, addr, "edge-cmd-dt")
	baselineScan(t, d)
	command(t, d, "W6_V1.Count", int64(5))
	command(t, d, "W6_V1.Mode", "Run")
	m := obs.wait(t, "the valve's command", carries("spBv1.0/G/NCMD/W6", "V1"))
	p, _ := sparkplug.DecodePayload(m.payload)
	tm := tmplOf(t, p.Metrics[0])
	if c := memberOf(t, tm, "Count"); c.Datatype != spb.DataType_Int32 {
		t.Errorf("Count went out as %v, want the member's Int32", c.Datatype)
	}
	if md := memberOf(t, tm, "Mode"); md.Datatype != spb.DataType_Int32 || md.Value != int64(10) && md.Value != int32(10) {
		t.Errorf("Mode went out as %v %v, want Run's number 10 as Int32", md.Datatype, md.Value)
	}
	refused := d.Status().WritesRefused
	command(t, d, "W6_V1.Small", int64(300))
	time.Sleep(300 * time.Millisecond)
	if n := obs.count(carries("spBv1.0/G/NCMD/W6", "V1")); n != 1 {
		t.Errorf("300 for an Int8 member was sent (%d valve commands), want refused", n)
	}
	if s := d.Status(); s.WritesRefused != refused+1 || s.WriteDrops != 1 {
		t.Errorf("refused %d drops %d, want the out-of-range command refused and dropped once", s.WritesRefused-refused, s.WriteDrops)
	}
}

// A command dropped late leaves a newer one for the same leaf, handed
// while the flush ran, to go out.
func TestCommandDropKeepsANewerOne(t *testing.T) {
	srv, addr := startBroker(t, "")
	t.Cleanup(func() { _ = closeBroker(srv) })
	obs := newObserver(t, addr, "obs-cmd-newer", "spBv1.0/G/NCMD/+")
	d := startCommandDriver(t, testConfig(addr, "h-cmd-newer"))
	waitConnected(t, d)
	bringW6Online(t, d, addr, "edge-cmd-newer")
	baselineScan(t, d)
	give := CommandGiveUp(d.cfg.CommandInterval)
	once := false
	hook := func() {
		if once {
			return
		}
		once = true
		time.Sleep(give + 100*time.Millisecond) // the first command goes late
		command(t, d, "W6_Pump1_Speed", 51.0)   // a newer one, handed meanwhile
	}
	testHookAfterSwap.Store(&hook)
	t.Cleanup(func() { testHookAfterSwap.Store(nil) })
	command(t, d, "W6_Pump1_Speed", 50.0)
	m := obs.wait(t, "the newer command", carries("spBv1.0/G/NCMD/W6", "Pump1"))
	p, _ := sparkplug.DecodePayload(m.payload)
	if v := memberOf(t, tmplOf(t, p.Metrics[0]), "Speed"); v.Value != 51.0 {
		t.Errorf("sent %v, want the newer 51", v.Value)
	}
	time.Sleep(200 * time.Millisecond)
	if n := pump1Sent(obs); n != 1 {
		t.Errorf("Pump1 commands = %d, want 1", n)
	}
}
