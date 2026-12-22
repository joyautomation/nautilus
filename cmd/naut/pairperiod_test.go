package main

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/runtime"
)

// A pair whose task has a period of seconds (#2093): an image waited for
// that task's next scan, the standby gave the stream up first, and a
// takeover was cold.

const periodSlow = `PROGRAM Slow
VAR_EXTERNAL SlowN : DINT; Acc : DINT; Elapsed : DINT; Wall : DINT; END_VAR
VAR tmr : TON; clk : LOCAL_TIME; ms : DINT; began : DINT; %s END_VAR
clk();
ms := ((clk.HOUR * 60 + clk.MINUTE) * 60 + clk.SECOND) * 1000 + clk.MILLISECOND;
IF SlowN = 0 THEN began := ms; END_IF;
SlowN := SlowN + 1;
Acc := Acc + 1;
tmr(IN := TRUE, PT := T#1h);
Elapsed := TIME_TO_DINT(tmr.ET);
Wall := (ms - began + 86400000) MOD 86400000;
END_PROGRAM
`

// periodProject is a pair of a task every period (SlowN counts its scans,
// Acc too but a client writes it as well, Elapsed is a running timer's time
// and Wall the wall clock's since that timer started), and,
// with fast, a main task every fast beside it. Op is a tag only a client
// writes. Nothing is retained: only a hot takeover keeps any of it.
func periodProject(period, fast time.Duration, slowVars string) func(a, b, w string) fstest.MapFS {
	return func(a, b, w string) fstest.MapFS {
		tasks := fmt.Sprintf("  - program: slow.st\n    scan: %s\n", period)
		if fast > 0 {
			tasks = fmt.Sprintf("  - program: fast.st\n    scan: %s\n  - name: slow\n    program: slow.st\n    scan: %s\n", fast, period)
		}
		fs := fstest.MapFS{
			"nautilus.yaml": &fstest.MapFile{Data: []byte(fmt.Sprintf(`name: pairperiod
retain: {}
tasks:
%stags:
  - { name: Keep, role: setpoint, init: 1.0 }
  - { name: SlowN, role: state, init: 0 }
  - { name: Acc, role: state, init: 0 }
  - { name: Elapsed, role: state, init: 0 }
  - { name: Wall, role: state, init: 0 }
  - { name: Op, role: state, init: 0 }
  - { name: FastN, role: state, init: 0 }
redundancy:
  peers:
    a: %s
    b: %s
  witness: %s
  lease: %s
`, tasks, a, b, w, pairLease))},
			"slow.st": &fstest.MapFile{Data: []byte(fmt.Sprintf(periodSlow, slowVars))},
		}
		if fast > 0 {
			fs["fast.st"] = &fstest.MapFile{Data: []byte("PROGRAM Fast\nVAR_EXTERNAL FastN : DINT; END_VAR\nFastN := FastN + 1;\nEND_PROGRAM\n")}
		}
		return fs
	}
}

func (r *pairRig) num(n, path string) int {
	v, _ := strconv.Atoi(r.get(n, path))
	return v
}

func newPeriodRig(t *testing.T, period, fast time.Duration, slowVars string, pmod func(string, *project.Project)) *pairRig {
	t.Helper()
	testPairFiles = periodProject(period, fast, slowVars)
	t.Cleanup(func() { testPairFiles = nil })
	return newPairRigFull(t, pmod, nil)
}

// The leader is killed in the middle of a long period. Until then the standby stays in sync on fresh images though
// the task does not scan; a client's write to a tag no program writes, and
// one to a tag the slow task also writes, made between two of its scans,
// stand on the new leader; and the slow task goes on where it was, its
// timer counting from its start on the old leader.
// stream_waits_for_slow_scans turns it red.
func TestPairHotTakeoverWithALongPeriod(t *testing.T) {
	for _, c := range []struct {
		name         string
		period, fast time.Duration
		watch        time.Duration // how long the standby must stay in sync with no scan
	}{
		{"10s alone", 10 * time.Second, 0, 3 * time.Second},
		// Longer than the standby waits for an image (3.2 s).
		{"12s beside 50ms", 12 * time.Second, 50 * time.Millisecond, 4 * time.Second},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Room for a slow election: the default is
			// TestPairHotTakeoverAtTheDefaultHotMaxAge's, the image's
			// age is checked below.
			r := newPeriodRig(t, c.period, c.fast, "", func(_ string, p *project.Project) { p.Redundancy.HotMaxAge = maxAge(10 * time.Second) })
			lead := r.leader()
			stand := other(lead)
			pairWait(t, "the slow task's first scan", c.period+5*time.Second, func() bool { return r.num(lead, "SlowN") >= 1 })
			scans, started := r.num(lead, "SlowN"), time.Now()
			if scans != 1 {
				t.Fatalf("SlowN %d at its first look, want 1", scans)
			}
			pairWait(t, "the standby in sync", 5*time.Second, func() bool {
				s := r.streamStatus(stand)
				return s != nil && s.State == "in-sync"
			})
			for end := time.Now().Add(c.watch); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
				if s := r.streamStatus(stand); s.State != "in-sync" || s.AgeMs > 2500 {
					t.Fatalf("%s into the period the standby is %s, its image %d ms old (%s)", time.Since(started).Round(time.Millisecond), s.State, s.AgeMs, s.Detail)
				}
			}
			r.set(t, lead, "Acc", 500)
			r.set(t, lead, "Op", 7)
			r.shadowed(t, lead)
			if n := r.num(lead, "SlowN"); n != scans {
				t.Fatalf("setup: the slow task scanned again before the kill (%d scans): the test proves nothing", n)
			}
			r.nodes[lead].crash()
			if got := r.leader(); got != stand {
				t.Fatalf("after the kill: leader %q, want %s", got, stand)
			}
			pairWait(t, "the new leader's takeover report", 5*time.Second, func() bool {
				s := r.streamStatus(stand)
				return s != nil && s.Takeover != ""
			})
			if s := r.streamStatus(stand); s.Takeover != "hot" {
				t.Fatalf("takeover %q (%s), want hot", s.Takeover, s.TakeoverCold)
			}
			pairWait(t, "the slow task's first scan on the new leader", c.period+5*time.Second, func() bool { return r.num(stand, "SlowN") > scans })
			if n := r.num(stand, "SlowN"); n != scans+1 {
				t.Errorf("SlowN %d on the new leader's first scan, want %d", n, scans+1)
			}
			if n := r.num(stand, "Acc"); n != 501 {
				t.Errorf("Acc %d, want 501: the client's 500 and one scan", n)
			}
			if n := r.num(stand, "Op"); n != 7 {
				t.Errorf("Op %d, want the client's 7", n)
			}
			// One machine, one clock: the timer agrees with the wall clock.
			// The image's way to the standby (a loaded machine's) is the
			// slack; a timer that lost the takeover would be seconds off.
			if e, w := r.num(stand, "Elapsed"), r.num(stand, "Wall"); w < 1000 || e < w-1000 || e > w+1000 {
				t.Errorf("the timer reads %d ms, %d ms after it started on the old leader", e, w)
			}
		})
	}
}

func maxAge(d time.Duration) *project.Duration { v := project.Duration(d); return &v }

// A standby whose only task is slow takes over at that task's next slot,
// here a whole period after the kill. hot-max-age is judged at the
// election, not at that slot: an image fresh at the election goes hot,
// though older than the limit when it loads, and one already too old at
// the election goes cold. hot_age_at_the_load turns the first red,
// hot_age_from_the_load the second. The time the takeover's own carry takes
// on a slow disk is no part of either: hot_age_after_the_carry turns the
// third red.
func TestPairHotMaxAgeIsJudgedAtTheElection(t *testing.T) {
	for _, c := range []struct {
		name           string
		period, maxAge time.Duration
		carry          time.Duration // how long the takeover's carry takes
		want           string
	}{
		{"fresh at the election", 8 * time.Second, 4 * time.Second, 0, "hot"},
		{"too old at the election", 2 * time.Second, 500 * time.Millisecond, 0, "cold"},
		{"too old at the election, on a slow disk", 2 * time.Second, 500 * time.Millisecond, 1500 * time.Millisecond, "cold"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var slots [2]atomic.Int64 // each member's next slot
			slot := func(n string) *atomic.Int64 { return &slots[strings.Index("ab", n)] }
			r := newPeriodRig(t, c.period, 0, "", func(n string, p *project.Project) {
				p.Redundancy.HotMaxAge = maxAge(c.maxAge)
				p.Runtime.LoopSleep = func(_ string, ctx context.Context, until time.Time) bool {
					slot(n).Store(until.UnixNano())
					select {
					case <-ctx.Done():
						return false
					case <-time.After(time.Until(until)):
						return true
					}
				}
			})
			lead := r.leader()
			stand := other(lead)
			pairWait(t, "the slow task's first scan", c.period+5*time.Second, func() bool { return r.num(lead, "SlowN") >= 1 })
			pairWait(t, "the standby in sync", 5*time.Second, func() bool {
				s := r.streamStatus(stand)
				return s != nil && s.State == "in-sync"
			})
			r.nodes[stand].m.stream.flushMu.Lock()
			r.nodes[stand].m.stream.beforeCarry = func() { time.Sleep(c.carry) }
			r.nodes[stand].m.stream.flushMu.Unlock()
			was := slot(stand).Load()
			pairWait(t, "the standby's slot to pass", c.period+5*time.Second, func() bool { return slot(stand).Load() != was })
			r.nodes[lead].crash()
			if got := r.leader(); got != stand {
				t.Fatalf("after the kill: leader %q, want %s", got, stand)
			}
			pairWait(t, "the new leader's takeover report", 5*time.Second, func() bool {
				s := r.streamStatus(stand)
				return s != nil && s.Takeover != ""
			})
			s := r.streamStatus(stand)
			if s.TakeoverImageAgeMs <= c.maxAge.Milliseconds() {
				t.Fatalf("setup: the image was %d ms old at the load, within hot-max-age: the test proves nothing", s.TakeoverImageAgeMs)
			}
			if s.Takeover != c.want || c.want == "cold" && !strings.Contains(s.TakeoverCold, "over hot-max-age") {
				t.Fatalf("takeover %q (%s), the image %d ms old at the load; want %s", s.Takeover, s.TakeoverCold, s.TakeoverImageAgeMs, c.want)
			}
		})
	}
}

// What the copies between a slow task's scans cost a fast task beside it
// (naut-king, #2093). Measurement only: STREAM_MEASURE=1, and again with
// the copies off: -tags quorum_mut, QUORUM_MUT=stream_waits_for_slow_scans.
// The slow task's frame has 30 000 more leaves.
func TestMeasureAFastTaskBesideTheIdleCopies(t *testing.T) {
	if os.Getenv("STREAM_MEASURE") == "" {
		t.Skip("measurement: STREAM_MEASURE=1")
	}
	r := newPeriodRig(t, 5*time.Second, 10*time.Millisecond, "Big : ARRAY[1..30000] OF REAL;", nil)
	lead := r.leader()
	pairWait(t, "the slow task's first scan", 10*time.Second, func() bool { return r.num(lead, "SlowN") >= 1 })
	time.Sleep(500 * time.Millisecond)
	rt := r.nodes[lead].rt
	var late, exec []float64
	done := make(chan struct{})
	const n = 2500 // 25 s: five slow periods
	cancel := rt.OnScan(func(*runtime.Tags) {
		if len(late) == n {
			return
		}
		s := rt.Stats()
		late, exec = append(late, s.Lateness.LastUs), append(exec, s.LastMs*1000)
		if len(late) == n {
			close(done)
		}
	})
	<-done
	cancel()
	s := r.streamStatus(lead)
	t.Logf("copies between scans %v; image %d bytes, seq %d", !mutNaut("stream_waits_for_slow_scans"), s.Bytes, s.Seq)
	t.Logf("fast task lateness µs: %s", spread(late))
	t.Logf("fast task scan time µs: %s", spread(exec))
}

func spread(v []float64) string {
	v = slices.Clone(v)
	slices.Sort(v)
	at := func(p float64) float64 { return v[int(p*float64(len(v)-1))] }
	return fmt.Sprintf("p50 %.1f, p99 %.1f, p99.9 %.1f, max %.1f (%d scans)", at(.5), at(.99), at(.999), v[len(v)-1], len(v))
}
