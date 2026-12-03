package runtime

import (
	"fmt"
	"os"
	gort "runtime"
	"runtime/metrics"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/lang/ir"
)

// The store write lock a caller's commit of busy global instances holds,
// and what it does to another task's scan (#1661's release gate). Not a
// pass/fail test: it prints numbers, with NAUT_LOCKHOLD=1, for the PR and
// #1661. Run it on a Verdin-like budget (one core, 10% of it):
//
//	go test -c -o lockhold.test ./runtime/
//	taskset -c 0 env GOMAXPROCS=1 NAUT_LOCKHOLD=1 systemd-run --user --scope \
//	  -p CPUQuota=10% -p CPUQuotaPeriodSec=1ms ./lockhold.test -test.run LockHold -test.v
//
// It uses only what main had before the store kept instances live, so the
// same file measures before and after.

// lockholdLib is the corpus's median block (15 inputs, 15 outputs, 6
// internals) with a STRING output and a nested instance, every one of
// them changing every scan.
func lockholdLib() string {
	var s strings.Builder
	s.WriteString("FUNCTION_BLOCK LhInner\nVAR_INPUT IN : BOOL; END_VAR\nVAR_OUTPUT Q : BOOL; END_VAR\nQ := IN;\nEND_FUNCTION_BLOCK\n")
	s.WriteString("FUNCTION_BLOCK Lh\nVAR_INPUT\n")
	for i := range 15 {
		fmt.Fprintf(&s, "I%d : REAL;\n", i)
	}
	s.WriteString("END_VAR\nVAR_OUTPUT\nS : STRING;\n")
	for i := range 15 {
		fmt.Fprintf(&s, "O%d : REAL;\n", i)
	}
	s.WriteString("END_VAR\nVAR\ninner : LhInner;\n")
	for i := range 6 {
		fmt.Fprintf(&s, "L%d : DINT;\n", i)
	}
	s.WriteString("END_VAR\nL0 := L0 + 1;\n")
	for i := range 15 {
		fmt.Fprintf(&s, "O%d := I%d * 2.0 + DINT_TO_REAL(L0);\n", i, i)
	}
	s.WriteString("IF (L0 MOD 2) = 0 THEN S := 'even'; ELSE S := 'odd'; END_IF;\ninner(IN := (L0 MOD 2) = 0);\nEND_FUNCTION_BLOCK\n")
	return s.String()
}

func lockholdRuntime(t *testing.T, n int) *Runtime {
	t.Helper()
	var decl, calls, reads strings.Builder
	tags := []TagDef{{Name: "SeenO", Role: RoleState, Type: "REAL"}}
	for i := range n {
		fmt.Fprintf(&decl, "B%d : Lh; ", i)
		fmt.Fprintf(&calls, "B%d(I0 := 1.5);\n", i)
		fmt.Fprintf(&reads, "SeenO := B%d.O3;\n", i)
		tags = append(tags, TagDef{Name: fmt.Sprintf("B%d", i), Role: RoleState, Type: "Lh"})
	}
	lib := lockholdLib()
	rt, err := New(Options{
		Program:   "PROGRAM Main\nVAR_EXTERNAL " + decl.String() + "END_VAR\n" + calls.String() + "END_PROGRAM",
		Libraries: []string{lib},
		Driver:    nio.NewMemory(),
		Tags:      tags,
		Tasks: []Task{{Name: "reader", Scan: time.Hour, Libraries: []string{lib},
			Program: "PROGRAM Reader\nVAR_EXTERNAL " + decl.String() + "SeenO : REAL; END_VAR\n" + reads.String() + "END_PROGRAM"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return rt
}

// commitTimed is one scan of p, as Program.Run runs it, with its commit
// (the section under the store's write lock) timed.
func commitTimed(p *Program, store *Tags) time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.view.snapshot(p.exts)
	if err := ir.Run(p.prog, p.frame, p.view); err != nil {
		panic(err)
	}
	t0 := time.Now()
	p.view.commit()
	return time.Since(t0)
}

var gcCycles = []metrics.Sample{{Name: "/gc/cycles/total:gc-cycles"}}

func gcCount() uint64 {
	metrics.Read(gcCycles)
	return gcCycles[0].Value.Uint64()
}

type lhStats struct{ all, gcFree []time.Duration }

func (s *lhStats) add(d time.Duration, gc bool) {
	s.all = append(s.all, d)
	if !gc {
		s.gcFree = append(s.gcFree, d)
	}
}

func pct(ds []time.Duration) string {
	if len(ds) == 0 {
		return "n=0"
	}
	d := slices.Clone(ds)
	slices.Sort(d)
	at := func(p float64) time.Duration { return d[min(len(d)-1, int(p*float64(len(d))))] }
	return fmt.Sprintf("n=%d p50=%v p99=%v max=%v", len(d), at(.50), at(.99), d[len(d)-1])
}

func TestGlobalInstanceLockHold(t *testing.T) {
	if os.Getenv("NAUT_LOCKHOLD") == "" {
		t.Skip("prints lock-hold numbers; set NAUT_LOCKHOLD=1")
	}
	const n, period, ticks = 60, 10 * time.Millisecond, 1000
	rt := lockholdRuntime(t, n)
	main, reader, store := rt.prog, rt.TaskProgram("reader"), rt.tags
	for range 3 {
		if err := main.Run(store); err != nil {
			t.Fatal(err)
		}
		if err := reader.Run(store); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("GOMAXPROCS=%d, %d busy instances, caller and reader every %v, a SnapshotInto consumer every 100ms", gort.GOMAXPROCS(0), n, period)

	// 1. The hold alone: the caller's commit with nothing else running, on
	// the same ticker (a closed loop would spend the CPU quota and time
	// the throttle).
	var quiet lhStats
	qt := time.NewTicker(period)
	for range ticks {
		<-qt.C
		g := gcCount()
		d := commitTimed(main, store)
		quiet.add(d, gcCount() != g)
	}
	qt.Stop()
	t.Logf("commit hold, alone:            all %s", pct(quiet.all))
	t.Logf("                               GC-free %s", pct(quiet.gcFree))

	// 2. Under load: the caller, a reader task and a 10 Hz SnapshotInto
	// consumer, each on its own ticker. The caller's commit time now
	// includes any wait for the lock; the reader's jitter is how late its
	// scan starts against its tick, its scan how long the scan takes.
	var commit, jitter, scan lhStats
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		tk := time.NewTicker(period)
		defer tk.Stop()
		for range ticks {
			<-tk.C
			g := gcCount()
			d := commitTimed(main, store)
			commit.add(d, gcCount() != g)
		}
		close(stop)
	}()
	go func() {
		defer wg.Done()
		next := time.Now().Add(period)
		tm := time.NewTimer(period)
		defer tm.Stop()
		for {
			tm.Reset(time.Until(next))
			select {
			case <-stop:
				return
			case <-tm.C:
			}
			g := gcCount()
			start := time.Now()
			late := start.Sub(next)
			if err := reader.Run(store); err != nil {
				panic(err)
			}
			gc := gcCount() != g
			jitter.add(late, gc)
			scan.add(time.Since(start), gc)
			next = next.Add(period)
			for next.Before(time.Now()) {
				next = next.Add(period) // a missed tick is skipped, as a task's is
			}
		}
	}()
	go func() {
		defer wg.Done()
		var dst map[string]Sample
		tk := time.NewTicker(100 * time.Millisecond)
		defer tk.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tk.C:
				dst = store.SnapshotInto(dst)
			}
		}
	}()
	wg.Wait()
	t.Logf("commit (wait+hold), under load: all %s", pct(commit.all))
	t.Logf("                               GC-free %s", pct(commit.gcFree))
	t.Logf("reader start jitter:           all %s", pct(jitter.all))
	t.Logf("                               GC-free %s", pct(jitter.gcFree))
	t.Logf("reader scan:                   all %s", pct(scan.all))
	t.Logf("                               GC-free %s", pct(scan.gcFree))
}
