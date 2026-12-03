package runtime

import (
	"os"
	gort "runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// How long a group swap stops the tasks it edits (#1661 PR3): its wait for
// their locks (the slowest scan in flight) and its hold of them (the
// instances migrated, the programs installed). Not a pass/fail test: it
// prints numbers, with NAUT_GROUPSTALL=1, for the PR. Run it on a
// Verdin-like budget, as the lock-hold measurement (instance_lockhold_test.go):
//
//	go test -c -o groupstall.test ./runtime/
//	taskset -c 0 env GOMAXPROCS=1 NAUT_GROUPSTALL=1 systemd-run --user --scope \
//	  -p CPUQuota=10% -p CPUQuotaPeriodSec=1ms ./groupstall.test -test.run GroupStall -test.v
//
// 60 busy global instances, their caller and a reader of all 60 scanning
// every 10 ms. Each activation swaps both programs:
//
//   - NAUT_GROUPSTALL_MODE=layout (the default): the block's layout
//     changes, so all 60 restart (the worst case);
//   - NAUT_GROUPSTALL_MODE=body: only the block's body changes, so nothing
//     migrates (what an activation installed before PR3, program by
//     program).
//
// NAUT_GROUPSTALL_N activations (60), NAUT_GROUPSTALL_GAP apart (50ms). A
// stall during which a GC cycle ran is also counted apart (GC-free).
func TestGroupStall(t *testing.T) {
	if os.Getenv("NAUT_GROUPSTALL") == "" {
		t.Skip("prints group-swap stall numbers; set NAUT_GROUPSTALL=1")
	}
	const n, period = 60, 10 * time.Millisecond
	activations, gap, mode := 60, 50*time.Millisecond, os.Getenv("NAUT_GROUPSTALL_MODE")
	if v, err := strconv.Atoi(os.Getenv("NAUT_GROUPSTALL_N")); err == nil {
		activations = v
	}
	if v, err := time.ParseDuration(os.Getenv("NAUT_GROUPSTALL_GAP")); err == nil {
		gap = v
	}
	if mode == "" {
		mode = "layout"
	}
	rt := lockholdRuntime(t, n)
	main, reader, store := rt.prog, rt.TaskProgram("reader"), rt.tags
	mainSrc, readerSrc := main.Source(), reader.Source()
	lib := lockholdLib()
	lib2 := strings.Replace(lib, "L0 : DINT;", "L0 : DINT;\nZ : DINT;", 1)
	want := n
	if mode == "body" {
		lib2, want = strings.Replace(lib, "L0 := L0 + 1;", "L0 := L0 + 2;", 1), 0
	}
	if lib2 == lib {
		t.Fatal("the edited block is the block")
	}
	edits := []map[string]string{
		{MainTaskName: strings.Replace(mainSrc, lib, lib2, 1), "reader": strings.Replace(readerSrc, lib, lib2, 1)},
		{MainTaskName: mainSrc, "reader": readerSrc},
	}

	var mu sync.Mutex
	var wait, hold, stall lhStats
	var t0, t1 time.Time
	var g0 uint64
	groupMark = func(stage int) {
		switch stage {
		case 0:
			t0, g0 = time.Now(), gcCount()
		case 1:
			t1 = time.Now()
		case 2:
			gc := gcCount() != g0
			mu.Lock()
			wait.add(t1.Sub(t0), gc)
			hold.add(time.Since(t1), gc)
			stall.add(time.Since(t0), gc)
			mu.Unlock()
		}
	}
	defer func() { groupMark = nil }()

	stop := make(chan struct{})
	var wg sync.WaitGroup
	var lateMain, lateReader lhStats
	task := func(p *Program, late *lhStats) {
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
			mu.Lock()
			late.add(time.Since(next), false)
			mu.Unlock()
			if err := p.Run(store); err != nil {
				panic(err)
			}
			next = next.Add(period)
			for next.Before(time.Now()) {
				next = next.Add(period)
			}
		}
	}
	wg.Add(2)
	go task(main, &lateMain)
	go task(reader, &lateReader)
	t.Logf("GOMAXPROCS=%d, %d busy instances, caller and reader every %v; %d %s activations %v apart, each restarting %d",
		gort.GOMAXPROCS(0), n, period, activations, mode, gap, want)
	for i := range activations {
		time.Sleep(gap)
		rep, err := rt.SwapWarmGroup(edits[i%2])
		if err != nil {
			close(stop)
			wg.Wait()
			t.Fatalf("activation %d: %v", i, err)
		}
		if len(rep.InstanceResets) != want {
			t.Fatalf("activation %d restarted %d instances, want %d", i, len(rep.InstanceResets), want)
		}
	}
	close(stop)
	wg.Wait()
	t.Logf("lock wait (slowest scan in flight): all %s", pct(wait.all))
	t.Logf("                                    GC-free %s", pct(wait.gcFree))
	t.Logf("lock hold (migrate + install):      all %s", pct(hold.all))
	t.Logf("                                    GC-free %s", pct(hold.gcFree))
	t.Logf("stall per activation (wait + hold): all %s", pct(stall.all))
	t.Logf("                                    GC-free %s", pct(stall.gcFree))
	t.Logf("caller scan start lateness:         %s", pct(lateMain.all))
	t.Logf("reader scan start lateness:         %s", pct(lateReader.all))
}
