package eip

import (
	"context"
	"io"
	"net"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/lang/ir"
)

// trsCount is TRS.Count as the driver delivers it.
func trsCount(d *Driver) (int64, bool) {
	v, _ := d.ReadInputs()
	trs, ok := v["TRS"].(ir.Value)
	if !ok || len(trs.Fld) != 2 {
		return 0, false
	}
	return trs.Fld[1].I, true
}

// pollsAfter waits until the driver has completed n more polls.
func pollsAfter(t *testing.T, d *Driver, n uint64) {
	t.Helper()
	start := d.Health().Polls
	waitFor(t, "more polls", func() bool { return d.Health().Polls >= start+n })
}

// A controller mid-download refuses what it serves again once it is done,
// and the driver takes a refusal as for good (#1629). RetryRefused (what
// serve calls after a deploy) asks again: a member served now reads as a
// value and its Bad mark goes, the refused list shrinks and its revision
// moves. A struct whose whole read was refused is read whole again.
func TestRetryRefusedReadsAgainWhatTheControllerServesNow(t *testing.T) {
	host, port, store, srv, _ := startEmulatorFull(t, false)
	store.UpdateValue("TRS.Count", 12.0)
	srv.RefuseReads("TRS", true) // the struct, as a download refuses it
	srv.RefuseReads("TRS.Count", true)
	d, err := New(host, testManifest(), WithPort(port), WithScanRate(20*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	d.Start(context.Background())
	t.Cleanup(d.Stop)
	waitFor(t, "TRS.Count refused", func() bool { return d.Quality()["TRS.Count"] == nio.Bad })
	if d.Health().LeafMode != 1 {
		t.Fatalf("leaf mode %d, want TRS read member by member", d.Health().LeafMode)
	}
	rev := d.RefusedRevision()

	// Served again, but nobody said the program changed: still refused.
	srv.RefuseReads("TRS", false)
	srv.RefuseReads("TRS.Count", false)
	pollsAfter(t, d, 5)
	if d.Quality()["TRS.Count"] != nio.Bad {
		t.Fatalf("TRS.Count %v before RetryRefused, want still Bad (a refusal is remembered)", d.Quality()["TRS.Count"])
	}

	d.RetryRefused()
	waitFor(t, "TRS.Count read again", func() bool { n, ok := trsCount(d); return ok && n == 12 })
	waitFor(t, "TRS.Count Good", func() bool { _, bad := d.Quality()["TRS.Count"]; return !bad })
	if d.RefusedMembers() != nil {
		t.Errorf("refused %v after the retry, want none", d.RefusedMembers())
	}
	if d.RefusedRevision() == rev {
		t.Errorf("refused revision stayed %d: the list shrank, a reader must see it", rev)
	}
	if d.Health().LeafMode != 0 {
		t.Errorf("leaf mode %d after the retry, want TRS read whole again", d.Health().LeafMode)
	}
}

// A member still refused after a retry never reads Good in between: its
// Bad mark stays from the RetryRefused to the refusal that confirms it,
// and the confirmation is no new refusal (the revision stays put).
func TestRetryRefusedKeepsAStillRefusedMemberBad(t *testing.T) {
	host, port, store, srv, _ := startEmulatorFull(t, true) // struct roots refused: leaf mode
	store.UpdateValue("TRS.Count", 12.0)
	srv.RefuseReads("TRS.Count", true)
	d, err := New(host, testManifest(), WithPort(port), WithScanRate(5*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	d.Start(context.Background())
	t.Cleanup(d.Stop)
	waitFor(t, "TRS.Count refused", func() bool { return d.Quality()["TRS.Count"] == nio.Bad })
	rev := d.RefusedRevision()

	d.RetryRefused()
	stop := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(stop) {
		if q := d.Quality()["TRS.Count"]; q != nio.Bad {
			t.Fatalf("TRS.Count %v during the retry, want Bad throughout", q)
		}
		if !slices.Equal(d.RefusedMembers(), []string{"TRS.Count"}) {
			t.Fatalf("refused %v during the retry, want TRS.Count throughout", d.RefusedMembers())
		}
	}
	if d.RefusedRevision() != rev {
		t.Errorf("refused revision %d -> %d: refused again is not a new refusal", rev, d.RefusedRevision())
	}
}

// dropProxy forwards to target; cut closes every connection it carries, a
// session the controller dropped (as one does across a download).
func dropProxy(t *testing.T, target string) (port int, cut func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	var mu sync.Mutex
	var conns []net.Conn
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			s, err := net.Dial("tcp", target)
			if err != nil {
				_ = c.Close()
				continue
			}
			mu.Lock()
			conns = append(conns, c, s)
			mu.Unlock()
			go func() { _, _ = io.Copy(c, s); _ = c.Close() }()
			go func() { _, _ = io.Copy(s, c); _ = s.Close() }()
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port, func() {
		mu.Lock()
		defer mu.Unlock()
		for _, c := range conns {
			_ = c.Close()
		}
		conns = nil
	}
}

// A new session may be a new program (a download drops the connection),
// so it forgets what the last one refused, with nobody calling
// RetryRefused.
func TestANewSessionAsksAgainWhatTheLastRefused(t *testing.T) {
	host, port, store, srv, _ := startEmulatorFull(t, true)
	store.UpdateValue("TRS.Count", 12.0)
	srv.RefuseReads("TRS.Count", true)
	pport, cut := dropProxy(t, net.JoinHostPort(host, strconv.Itoa(port)))
	d, err := New(host, testManifest(), WithPort(pport), WithScanRate(20*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	d.Start(context.Background())
	t.Cleanup(d.Stop)
	waitFor(t, "TRS.Count refused", func() bool { return d.Quality()["TRS.Count"] == nio.Bad })

	srv.RefuseReads("TRS.Count", false)
	reconnects := d.Health().Reconnects
	cut()
	waitFor(t, "a new session", func() bool { return d.Health().Reconnects > reconnects && d.Health().Connected })
	waitFor(t, "TRS.Count read on the new session", func() bool {
		n, ok := trsCount(d)
		_, bad := d.Quality()["TRS.Count"]
		return ok && n == 12 && !bad
	})
}
