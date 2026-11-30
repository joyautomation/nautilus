package opcua

import (
	"testing"
	"time"

	nio "github.com/joyautomation/nautilus/io"
)

// Reads counts the server's answers for a binding, not the scans that hand
// the held snapshot; ForgetWritten has the next push send an unchanged value
// (the IO-Link port gate's confirmation, #1545).
func TestReadsCountsAnswersAndForgetWrittenResends(t *testing.T) {
	ts := startServer(t, freePort(t))
	addBytes(t, ts, "Out", []byte{0, 0}, true)
	m := byteManifest(
		TagBinding{Name: "OutRead", NodeID: "ns=2;s=Out", Type: ByteString},
		TagBinding{Name: "Out", NodeID: "ns=2;s=Out", Type: ByteString, Writable: true, ScanClass: NoPoll},
	)
	d := startDriver(t, ts.url, m)
	waitFor(t, "online", d.Online)
	waitFor(t, "a first answer", func() bool { return d.Reads("OutRead") > 0 })
	if d.Reads("Out") != 0 || d.Reads("nope") != 0 {
		t.Errorf("a never-polled binding or none: %d, %d", d.Reads("Out"), d.Reads("nope"))
	}
	n := d.Reads("OutRead")
	for i := 0; i < 5; i++ {
		read(t, d) // the scans hand the held snapshot
	}
	if got := d.Reads("OutRead"); got > n+1 {
		t.Errorf("reads %d after five snapshot hand-outs from %d: it counts scans, not answers", got, n)
	}
	waitFor(t, "another answer", func() bool { return d.Reads("OutRead") > n })

	_ = d.WriteOutputs(nio.Values{"Out": "0000"}) // the baseline
	_ = d.WriteOutputs(nio.Values{"Out": "BEEF"})
	waitFor(t, "the write", func() bool { b, _ := ts.get(t, "Out").([]byte); return len(b) == 2 && b[0] == 0xBE })
	ts.set(t, "Out", []byte{0, 0}) // the server loses it
	_ = d.WriteOutputs(nio.Values{"Out": "BEEF"})
	time.Sleep(300 * time.Millisecond)
	if b, _ := ts.get(t, "Out").([]byte); len(b) == 2 && b[0] == 0xBE {
		t.Fatal("the premise: an unchanged value is not sent again")
	}
	d.ForgetWritten("Out")
	_ = d.WriteOutputs(nio.Values{"Out": "BEEF"})
	waitFor(t, "sent again after ForgetWritten", func() bool { b, _ := ts.get(t, "Out").([]byte); return len(b) == 2 && b[0] == 0xBE })
}

// In read-mode subscribe a value that does not change is never notified
// again, yet it is current while the subscription lives: Reads advances with
// each healthy probe, so a reader waiting for an answer after a hand-over is
// not left waiting for a change that never comes. Sessions counts the
// sessions made.
func TestReadsAdvanceOnAQuietSubscription(t *testing.T) {
	ts := startServer(t, freePort(t))
	addBytes(t, ts, "Out", []byte{0, 0}, true)
	d := startDriver(t, ts.url, byteManifest(TagBinding{Name: "OutRead", NodeID: "ns=2;s=Out", Type: ByteString}), WithReadMode(ReadModeSubscribe))
	waitFor(t, "online", d.Online)
	if d.Sessions() != 1 {
		t.Errorf("sessions %d, want 1", d.Sessions())
	}
	waitFor(t, "a first answer", func() bool { return d.Reads("OutRead") > 0 })
	time.Sleep(1500 * time.Millisecond) // the priming read and the initial notification are in
	n := d.Reads("OutRead")
	deadline := time.Now().Add(2500 * time.Millisecond) // a probe a second; the refresh read is 30 s away
	for d.Reads("OutRead") == n {
		if time.Now().After(deadline) {
			t.Fatal("a quiet subscription never advances Reads: a hand-over would wait for a change that never comes")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
