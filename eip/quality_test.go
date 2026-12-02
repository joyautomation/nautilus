package eip

import (
	"bytes"
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/runtime"
)

// A read that fails while the session stays up is Bad, with its last good
// value held, until a read succeeds again (#862). It used to stay Good: the
// snapshot simply kept the old value and nothing marked it.
func TestFailedReadIsBadUntilAGoodRead(t *testing.T) {
	host, port, store, srv, _ := startEmulatorFull(t, false)
	store.UpdateValue("Speed", 3.0)
	d, err := New(host, testManifest(), WithPort(port), WithScanRate(20*time.Millisecond), WithOnlineTag("eip__Online"))
	if err != nil {
		t.Fatal(err)
	}
	d.Start(context.Background())
	t.Cleanup(d.Stop)
	waitFor(t, "online with Speed", func() bool {
		v, _ := d.ReadInputs()
		return v["eip__Online"] == true && v["Speed"] == 3.0
	})
	if q := d.Quality(); len(q) != 0 {
		t.Fatalf("quality once online = %v, want all Good", q)
	}

	srv.FailReads("Speed", true)
	store.UpdateValue("Speed", 7.0)
	waitFor(t, "Speed Bad", func() bool { return d.Quality()["Speed"] == nio.Bad })
	v, _ := d.ReadInputs()
	if v["Speed"] != 3.0 {
		t.Errorf("Speed = %v during failed reads, want the last good 3 held", v["Speed"])
	}
	if v["eip__Online"] != true {
		t.Error("the session is up: the companion must stay true")
	}
	if q := d.Quality(); q["TRS"] != nio.Good {
		t.Errorf("TRS = %v: only the failing tag is Bad", q["TRS"])
	}

	srv.FailReads("Speed", false)
	waitFor(t, "Speed Good again with the new value", func() bool {
		v, _ := d.ReadInputs()
		_, said := d.Quality()["Speed"]
		return !said && v["Speed"] == 7.0
	})
}

// The same for a struct polled member by member (leaf mode): a failed
// member read makes the whole tag Bad, the last good struct held, and the
// next complete read clears it.
func TestFailedLeafReadIsBadUntilAGoodRead(t *testing.T) {
	host, port, _, srv, _ := startEmulatorFull(t, true) // struct roots refused: leaf mode
	d, err := New(host, testManifest(), WithPort(port), WithScanRate(20*time.Millisecond), WithOnlineTag("eip__Online"))
	if err != nil {
		t.Fatal(err)
	}
	d.Start(context.Background())
	t.Cleanup(d.Stop)
	waitFor(t, "online, TRS delivered", func() bool {
		v, _ := d.ReadInputs()
		_, has := v["TRS"]
		return v["eip__Online"] == true && has && d.Health().LeafMode > 0
	})
	if q := d.Quality(); len(q) != 0 {
		t.Fatalf("quality once online = %v, want all Good", q)
	}

	srv.FailReads("TRS.Count", true)
	waitFor(t, "TRS Bad", func() bool { return d.Quality()["TRS"] == nio.Bad })
	if v, _ := d.ReadInputs(); v["TRS"] == nil {
		t.Error("TRS's last good value must be held")
	}
	srv.FailReads("TRS.Count", false)
	waitFor(t, "TRS Good again", func() bool { _, said := d.Quality()["TRS"]; return !said })
}

// A dropped session: what was delivered is Stale (its last value held, the
// io.Quality contract and modbus's rule), the companion goes false.
func TestDroppedSessionIsStale(t *testing.T) {
	host, port, store, _, stop := startEmulatorFull(t, false)
	store.UpdateValue("Speed", 3.0)
	d, err := New(host, testManifest(), WithPort(port), WithScanRate(20*time.Millisecond), WithOnlineTag("eip__Online"))
	if err != nil {
		t.Fatal(err)
	}
	d.Start(context.Background())
	t.Cleanup(d.Stop)
	waitFor(t, "online", func() bool { v, _ := d.ReadInputs(); return v["eip__Online"] == true && v["Speed"] == 3.0 })

	stop()
	waitFor(t, "Stale after the drop", func() bool {
		v, _ := d.ReadInputs()
		return v["eip__Online"] == false && d.Quality()["Speed"] == nio.Stale && d.Quality()["TRS"] == nio.Stale
	})
	if v, _ := d.ReadInputs(); v["Speed"] != 3.0 {
		t.Errorf("Speed = %v after the drop, want the last value held", v["Speed"])
	}
}

// A member the controller refuses for good (External Access None on an AOI
// or UDT member) is assembled as zero so the struct stays whole, and that
// zero is no reading: Quality says Bad for that member's own path, and
// only for it, so an overlay can say "not readable" instead of showing 0
// (#1629). It reaches the runtime's quality map, which the API serves.
func TestRefusedMemberIsBadNotAReading(t *testing.T) {
	host, port, store, srv, _ := startEmulatorFull(t, true) // struct roots refused: leaf mode
	store.UpdateValue("TRS.Count", 12.0)
	store.UpdateValue("TRS.Header.Displacement", 3.5)
	srv.RefuseReads("TRS.Count", true)
	d, err := New(host, testManifest(), WithPort(port), WithScanRate(20*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	if d.RefusedRevision() != 0 || d.RefusedMembers() != nil {
		t.Fatalf("before any poll: refused %d %v", d.RefusedRevision(), d.RefusedMembers())
	}
	d.Start(context.Background())
	t.Cleanup(d.Stop)
	waitFor(t, "TRS delivered member by member", func() bool {
		v, _ := d.ReadInputs()
		trs, ok := v["TRS"].(ir.Value)
		return ok && len(trs.Fld) == 2 && trs.Fld[0].Fld[0].F == 3.5
	})
	waitFor(t, "TRS.Count Bad", func() bool { return d.Quality()["TRS.Count"] == nio.Bad })
	// The refusal itself, for the alarm gate and OPC UA (io.RefusalReporter).
	if d.RefusedRevision() == 0 || !slices.Equal(d.RefusedMembers(), []string{"TRS.Count"}) {
		t.Errorf("refused: rev %d members %v, want TRS.Count", d.RefusedRevision(), d.RefusedMembers())
	}
	v, _ := d.ReadInputs()
	if trs := v["TRS"].(ir.Value); trs.Fld[1].I != 0 {
		t.Errorf("the refused member assembles as %v, want 0 (the struct stays whole)", trs.Fld[1])
	}
	q := d.Quality()
	if len(q) != 1 {
		t.Errorf("quality = %v, want only TRS.Count Bad (the rest of TRS was read)", q)
	}
	// The whole tag stays Good: one refused member says nothing about the
	// members that were read.
	if got, said := q["TRS"]; said {
		t.Errorf("TRS = %v: one refused member must not make the whole tag non-Good", got)
	}

	rt, err := runtime.New(runtime.Options{
		Program: "PROGRAM Main\nEND_PROGRAM",
		Driver:  d,
		Inputs:  d.InputNames(),
		Outputs: d.OutputNames(),
	})
	if err != nil {
		t.Fatal(err)
	}
	rt.Scan()
	if got := rt.Quality()["TRS.Count"]; got != nio.Bad {
		t.Errorf("runtime quality of TRS.Count = %v, want Bad (served on the API)", got)
	}
	if got, said := rt.Quality()["TRS"]; said {
		t.Errorf("runtime quality of TRS = %v, want Good (absent)", got)
	}
	if got := rt.TagQuality("TRS"); got != nio.Good {
		t.Errorf("TagQuality(TRS) = %v, want Good", got)
	}
	if got := rt.TagQuality("TRS.Header.Displacement"); got != nio.Good {
		t.Errorf("TagQuality of a member that was read = %v, want Good", got)
	}
}

func TestMemberPath(t *testing.T) {
	for _, c := range [][3]string{{"TRS", "Count", "TRS.Count"}, {"TRS", "Header.Valid", "TRS.Header.Valid"}, {"Arr", "[2].X", "Arr[2].X"}} {
		if got := memberPath(c[0], c[1]); got != c[2] {
			t.Errorf("memberPath(%q, %q) = %q, want %q", c[0], c[1], got, c[2])
		}
	}
}

// A controller full of AOI instances refuses dozens of whole-struct reads
// and hides dozens of members at once; at Info that is one line each, not
// one per tag (the per-tag detail is at Debug, the members on the API).
func TestRefusalsLogOneLineEach(t *testing.T) {
	host, port, _, srv, _ := startEmulatorFull(t, true) // both struct roots refused
	srv.RefuseReads("TRS.Count", true)
	srv.RefuseReads("TRSCmd.Count", true)
	var buf syncBuffer
	log := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	d, err := New(host, testManifest(), WithPort(port), WithScanRate(20*time.Millisecond), WithLogger(log))
	if err != nil {
		t.Fatal(err)
	}
	d.Start(context.Background())
	t.Cleanup(d.Stop)
	waitFor(t, "both members Bad", func() bool {
		q := d.Quality()
		return q["TRS.Count"] == nio.Bad && q["TRSCmd.Count"] == nio.Bad
	})
	time.Sleep(100 * time.Millisecond) // a few more polls: nothing more may be logged
	out := buf.String()
	if n := strings.Count(out, "whole-struct reads refused"); n != 1 || !strings.Contains(out, "count=2") || !strings.Contains(out, `tags="TRS, TRSCmd"`) {
		t.Errorf("root refusals logged %d times, want once naming both:\n%s", n, out)
	}
	if n := strings.Count(out, "will not serve"); n != 1 || !strings.Contains(out, `members="TRS.Count, TRSCmd.Count"`) {
		t.Errorf("hidden members logged %d times, want once naming both:\n%s", n, out)
	}
	if strings.Contains(out, "switching to member reads") || strings.Contains(out, "assembling as zero") {
		t.Errorf("a per-tag line reached Info:\n%s", out)
	}
}

func TestSample(t *testing.T) {
	if got := sample([]string{"c", "a", "b"}); got != "a, b, c" {
		t.Errorf("sample = %q", got)
	}
	if got := sample([]string{"g", "f", "e", "d", "c", "b", "a"}); got != "a, b, c, d, e, … (+2)" {
		t.Errorf("sample = %q", got)
	}
	if got := sample([]string{"f", "e", "d", "c", "b", "a"}); got != "a, b, c, d, e, … (+1)" {
		t.Errorf("sample = %q", got)
	}
}

// syncBuffer is a bytes.Buffer safe for the driver's goroutine to write
// while the test reads.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// A refusal is reported under the member's NAUTILUS path — a manifest
// field renamed from its device name (`device:`) included — because that
// is the path alarms and OPC UA ask about. And the revision moves before
// the zero is published: whoever sees the zero sees the refusal (Fable
// re-check of #1637, N3 and N5).
func TestARefusalIsReportedUnderTheNautilusNameBeforeItsZero(t *testing.T) {
	host, port, store, srv, _ := startEmulatorFull(t, true)
	store.UpdateValue("TRS.Count", 12.0)
	srv.RefuseReads("TRS.Count", true)
	m := testManifest()
	m.Types[1].Fields[1] = FieldDef{Name: "Cnt", Device: "Count", Type: "DINT"}
	d, err := New(host, m, WithPort(port), WithScanRate(10*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	d.Start(context.Background())
	t.Cleanup(d.Stop)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		v, _ := d.ReadInputs()
		_, delivered := v["TRS"]
		rev := d.RefusedRevision() // read AFTER the inputs
		if delivered {
			if rev == 0 {
				t.Fatal("TRS (with its refused member's zero) was published before the refusal's revision moved")
			}
			break
		}
		time.Sleep(time.Millisecond)
	}
	if got := d.RefusedMembers(); !slices.Equal(got, []string{"TRS.Cnt"}) {
		t.Errorf("refused = %v, want the nautilus path TRS.Cnt (device name Count)", got)
	}
	if q := d.Quality()["TRS.Cnt"]; q != nio.Bad {
		t.Errorf("quality of TRS.Cnt = %v, want Bad", q)
	}
}
