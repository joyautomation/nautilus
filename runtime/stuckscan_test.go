package runtime

import (
	"context"
	goruntime "runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	nio "github.com/joyautomation/nautilus/io"
)

// logicHang is a Clock that can hang a scan inside its program, where
// Program.mu is held: once armed, the next reading asked for by running
// logic (a TON's) blocks until release. Every other reader goes on.
type logicHang struct {
	armed atomic.Bool
	hung  chan struct{}
	gate  chan struct{}
	once  sync.Once
}

func newLogicHang() *logicHang {
	return &logicHang{hung: make(chan struct{}), gate: make(chan struct{})}
}

func (c *logicHang) release() { c.once.Do(func() { close(c.gate) }) }

func (c *logicHang) Now() time.Time {
	if c.armed.Load() {
		pcs := make([]uintptr, 64)
		frames := goruntime.CallersFrames(pcs[:goruntime.Callers(1, pcs)])
		for {
			f, more := frames.Next()
			if strings.HasSuffix(f.Function, "lang/ir.Run") {
				if c.armed.CompareAndSwap(true, false) {
					close(c.hung)
					<-c.gate
				}
				break
			}
			if !more {
				break
			}
		}
	}
	return time.Now()
}

// callDriver hangs in the call armed for: "read" or "write".
type callDriver struct {
	call       string
	armed      atomic.Bool
	hung, gate chan struct{}
}

func (d *callDriver) at(call string) {
	if call == d.call && d.armed.CompareAndSwap(true, false) {
		close(d.hung)
		<-d.gate
	}
}
func (d *callDriver) ReadInputs() (nio.Values, error) { d.at("read"); return nio.Values{}, nil }
func (d *callDriver) WriteOutputs(nio.Values) error   { d.at("write"); return nil }

const tonProgram = `PROGRAM Main
VAR_EXTERNAL Out : DINT; END_VAR
VAR n : DINT; t : TON; END_VAR
n := n + 1;
Out := n;
t(IN := TRUE, PT := T#1H);
END_PROGRAM`

// within fails the test unless fn returns in a second.
func within(t *testing.T, what string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { fn(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatalf("%s waits for a scan that does not end", what)
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("timed out waiting for " + what)
		}
	}
}

func runUntilEnd(t *testing.T, rt *Runtime, release func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { rt.Run(ctx); close(done) }()
	t.Cleanup(func() { release(); cancel(); <-done })
}

// A program hung in its logic holds its lock, and nothing the API reads of
// it waits for that (#2098): what an install set is as it was, and the
// locals are the last ones read. The mutant locals_wait_for_the_scan turns
// it red.
func TestNoReaderWaitsForAHungProgram(t *testing.T) {
	hang := newLogicHang()
	rt, err := New(Options{Program: tonProgram, Driver: &callDriver{}, Outputs: []string{"Out"},
		Seed: nio.Values{"Out": int64(0)}, Scan: 5 * time.Millisecond, Clock: hang})
	if err != nil {
		t.Fatal(err)
	}
	p := rt.Program()
	runUntilEnd(t, rt, hang.release)
	eventually(t, "a scan", func() bool { n, _ := rt.AllLocals()["n"].(int64); return n > 0 })
	if s := rt.StuckScans(0); s != nil {
		t.Fatalf("stuck while it scans: %+v", s)
	}
	before := rt.AllLocals()["n"].(int64)
	scans := p.Status().Scans
	hang.armed.Store(true)
	<-hang.hung
	began := time.Now()

	within(t, "AllLocals", func() {
		if n, _ := rt.AllLocals()["n"].(int64); n < before {
			t.Errorf("locals during the hang: n %d, want the last read (%d or later)", n, before)
		}
	})
	// The second reader does not wait for a scan the first one gave up on.
	t0 := time.Now()
	rt.AllLocals()
	if d := time.Since(t0); d > localsWait/2 {
		t.Errorf("a second read of the locals took %v: it waited for the same scan again", d)
	}
	for what, fn := range map[string]func(){
		"Status": func() {
			if st := p.Status(); st.Scans < scans || st.CompiledAt == 0 {
				t.Errorf("status %+v, want at least %d scans and a compile time", st, scans)
			}
		},
		"Source": func() {
			if p.Source() != tonProgram {
				t.Error("source differs")
			}
		},
		"POU": func() {
			if p.POU() != "Main" {
				t.Errorf("POU %q", p.POU())
			}
		},
		"Hash":        func() { p.Hash() },
		"Dirty":       func() { p.Dirty() },
		"CanRollback": func() { p.CanRollback() },
		"TagTypes": func() {
			if rt.TagTypes()["Out"] == nil {
				t.Error("no type for Out")
			}
		},
		"LocalTypes": func() {
			if rt.LocalTypes()["n"] == nil {
				t.Error("no type for n")
			}
		},
		"Types": func() { rt.Types() }, "Quality": func() { rt.Quality() }, "Stats": func() { rt.Stats() },
		"GlobalUses": func() { rt.GlobalUses() }, "ReadBeforeWrite": func() { rt.ReadBeforeWrite() },
	} {
		within(t, what, fn)
	}

	within(t, "every reader at once", func() {
		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() {
				p.Locals()
				p.Status()
				rt.TagTypes()
				rt.LocalTypes()
				rt.Types()
				rt.GlobalUses()
				rt.ReadBeforeWrite()
				p.BindingConflicts()
				p.InstanceCalls()
			})
		}
		wg.Wait()
	})
	eventually(t, "the main task among the stuck", func() bool { return len(rt.StuckScans(0)) == 1 })
	got := rt.StuckScans(0)[0]
	if got.Task != MainTaskName || got.Late || got.Since.Sub(began).Abs() > 200*time.Millisecond {
		t.Errorf("stuck %+v, want main, in a scan since about %v", got, began)
	}
	if s := rt.StuckScans(time.Hour); s != nil {
		t.Errorf("stuck for an hour already: %+v", s)
	}
	hang.release()
	eventually(t, "the scans to go on", func() bool {
		n, _ := rt.AllLocals()["n"].(int64)
		return rt.StuckScans(0) == nil && n > before+2
	})
}

// A scan hung in a driver call is listed too, and so is an additional task
// on its own, beside a main task that scans.
func TestStuckScansNamesTheTask(t *testing.T) {
	for _, call := range []string{"read", "write"} {
		t.Run(call, func(t *testing.T) {
			t.Parallel()
			d := &callDriver{call: call, hung: make(chan struct{}), gate: make(chan struct{})}
			rt, err := New(Options{Program: tonProgram, Driver: d, Outputs: []string{"Out"},
				Seed: nio.Values{"Out": int64(0)}, Scan: 5 * time.Millisecond})
			if err != nil {
				t.Fatal(err)
			}
			runUntilEnd(t, rt, sync.OnceFunc(func() { close(d.gate) }))
			d.armed.Store(true)
			<-d.hung
			eventually(t, "main among the stuck", func() bool {
				s := rt.StuckScans(0)
				return len(s) == 1 && s[0].Task == MainTaskName
			})
			within(t, "AllLocals", func() { rt.AllLocals() })
		})
	}
	t.Run("side task", func(t *testing.T) {
		t.Parallel()
		hang := newLogicHang()
		rt, err := New(Options{Program: "PROGRAM Main\nVAR n : DINT; END_VAR\nn := n + 1;\nEND_PROGRAM", Scan: 5 * time.Millisecond, Clock: hang,
			Seed:  nio.Values{"Out": int64(0)},
			Tasks: []Task{{Name: "side", Program: strings.Replace(tonProgram, "Main", "Side", 1), Scan: 5 * time.Millisecond}}})
		if err != nil {
			t.Fatal(err)
		}
		runUntilEnd(t, rt, hang.release)
		// Past the start pass, which runs side's first scan on main's loop.
		eventually(t, "side on its own loop", func() bool { return rt.Stats().Tasks[0].Count > 1 })
		hang.armed.Store(true)
		<-hang.hung
		eventually(t, "side among the stuck", func() bool {
			s := rt.StuckScans(0)
			return len(s) == 1 && s[0].Task == "side"
		})
		n := rt.Stats().Count
		eventually(t, "main to scan on", func() bool { return rt.Stats().Count > n+2 })
	})
}

// A slow task between two scans is not late, whatever its period; one
// whose slot is overdue by more than its bound is.
func TestStuckScansBetweenScans(t *testing.T) {
	rt, err := New(Options{Program: "PROGRAM Main\nEND_PROGRAM", Scan: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	l := rt.live.loops[0]
	if rt.StuckScans(0) != nil {
		t.Error("stuck before Run")
	}
	rt.live.state.Store(runRunning)
	if rt.StuckScans(0) != nil {
		t.Error("stuck before its first scan")
	}
	l.edges.Store(2)
	ago := func(d time.Duration) { l.edgeAt.Store(int64(processNow() - d)) }
	ago(11 * time.Second)
	if s := rt.StuckScans(0); s != nil {
		t.Errorf("1 s past its slot, with a bound of 2 s: %+v", s)
	}
	ago(13 * time.Second)
	s := rt.StuckScans(0)
	if len(s) != 1 || !s[0].Late || (time.Since(s[0].Since)-3*time.Second).Abs() > time.Second {
		t.Errorf("3 s past its slot: %+v, want it late since then", s)
	}
	if s := rt.StuckScans(5 * time.Second); s != nil {
		t.Errorf("3 s late counts for 5: %+v", s)
	}
	l.exited.Store(true)
	if s := rt.StuckScans(0); s != nil {
		t.Errorf("a loop that returned: %+v", s)
	}
}

// A reader that always comes during a scan still gets values: at most a
// scan behind, not the first ones for ever.
func TestLocalsOfAnAlwaysBusyProgramMoveOn(t *testing.T) {
	p, err := Compile("PROGRAM Main\nVAR n : DINT; END_VAR\nn := n + 1;\nEND_PROGRAM")
	if err != nil {
		t.Fatal(err)
	}
	tags := NewTags()
	_ = p.Run(tags)
	if n := p.Locals()["n"]; n != int64(1) {
		t.Fatalf("n %v", n)
	}
	p.mu.Lock() // the scan in progress
	p.runs.Add(1)
	if n := p.Locals()["n"]; n != int64(1) {
		t.Fatalf("n %v during a scan, want the last value", n)
	}
	p.mu.Unlock()
	_ = p.Run(tags) // its end
	p.mu.Lock()     // and the next already in progress
	defer p.mu.Unlock()
	if n := p.Locals()["n"]; n != int64(2) {
		t.Errorf("n %v, want 2: the scan that ended left no copy", n)
	}
}

// An install takes the last copy with it: it is another program's.
func TestLocalsCopyEndsWithItsProgram(t *testing.T) {
	p, err := Compile("PROGRAM Main\nVAR old : DINT; END_VAR\nold := 1;\nEND_PROGRAM")
	if err != nil {
		t.Fatal(err)
	}
	p.Locals()
	if _, err := p.SwapWarm("PROGRAM Main\nVAR new : DINT; END_VAR\nnew := 1;\nEND_PROGRAM"); err != nil {
		t.Fatal(err)
	}
	if !p.CanRollback() || !p.Dirty() {
		t.Error("an edit is not published: no rollback, or not dirty")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if l := p.Locals(); len(l) != 0 {
		t.Errorf("locals %v, want none before the new program was read", l)
	}
}

// Locals read long before a hang are answered during it with their own time,
// not the hang's (#2098): nobody reads them in between, and the scans go on.
// The mutant locals_age_unsaid turns it red.
func TestLocalsOfAHungProgramAreDated(t *testing.T) {
	hang := newLogicHang()
	rt, err := New(Options{Program: tonProgram, Driver: &callDriver{}, Outputs: []string{"Out"},
		Seed: nio.Values{"Out": int64(0)}, Scan: 5 * time.Millisecond, Clock: hang})
	if err != nil {
		t.Fatal(err)
	}
	runUntilEnd(t, rt, hang.release)
	eventually(t, "a scan", func() bool { return rt.Program().Status().Scans > 0 })
	read := rt.AllLocals()["n"]
	readAt := time.Now()
	time.Sleep(time.Second)
	hang.armed.Store(true)
	<-hang.hung
	hungAt := time.Now()
	if n := rt.AllLocals()["n"]; n != read {
		t.Fatalf("n %v, want the last read, %v", n, read)
	}
	eventually(t, "main among the stuck", func() bool { return len(rt.StuckScans(0)) == 1 })
	s := rt.StuckScans(0)[0]
	if s.LocalsAt.Sub(readAt).Abs() > 300*time.Millisecond || s.Since.Sub(hungAt).Abs() > 300*time.Millisecond {
		t.Errorf("locals of %v, hung since %v; read at %v, hung at %v", s.LocalsAt, s.Since, readAt, hungAt)
	}
}

// A chart read during a scan that does not end says as of when it is, or
// that it is not known: no step active would be a claim of its own.
func TestSFCOfAHungProgramIsDated(t *testing.T) {
	rt := newChart(t)
	p := rt.Program()
	chart := func(what string, active, dated, unknown bool) {
		t.Helper()
		info, err := p.SFC()
		if err != nil {
			t.Fatal(err)
		}
		if info.Steps[0].Active != active || info.Unknown != unknown || (info.AsOfMs != 0) != dated ||
			(dated && info.AsOfMs != p.valuesAt.UnixMilli()) {
			t.Errorf("%s: %+v", what, info)
		}
	}
	rt.Scan()
	p.mu.Lock() // the scan in progress
	p.runs.Add(1)
	chart("never read", false, false, true)
	p.mu.Unlock()
	chart("between scans", true, false, false)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.runs.Add(1)
	chart("read before", true, true, false)
}
