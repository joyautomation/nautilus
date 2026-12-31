package acceptance

import (
	"testing"
	"time"

	"github.com/joyautomation/nautilus/runtime"
)

// startRig is a 100 ms main with a 1 s and a 30 ms task. N counts every
// scan, and each task keeps the N of its first.
func startRig(t *testing.T) (*runtime.Runtime, *Scheduler) {
	t.Helper()
	prog := func(n string) string {
		return "PROGRAM P" + n + " VAR_EXTERNAL N : DINT; " + n + " : DINT; END_VAR\nN := N + 1;\nIF " + n + " = 0 THEN " + n + " := N; END_IF;\nEND_PROGRAM"
	}
	tag := func(n string) runtime.TagDef {
		return runtime.TagDef{Name: n, Role: runtime.RoleState, Init: int64(0)}
	}
	rt, s, err := NewRuntime(runtime.Options{
		Program: prog("First"), Scan: 100 * time.Millisecond,
		Tags: []runtime.TagDef{tag("N"), tag("First"), tag("Slow"), tag("Fast")},
		Tasks: []runtime.Task{
			{Name: "slow", Scan: time.Second, Program: prog("Slow")},
			{Name: "fast", Scan: 30 * time.Millisecond, Program: prog("Fast")},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return rt, s
}

func wantScans(t *testing.T, s *Scheduler, main, slow, fast int) {
	t.Helper()
	if m, sl, f := s.ScanCount("main"), s.ScanCount("slow"), s.ScanCount("fast"); m != main || sl != slow || f != fast {
		t.Fatalf("at %s: main %d, slow %d, fast %d scans; want %d, %d, %d", s.Elapsed(), m, sl, f, main, slow, fast)
	}
}

// naut test starts as Run does: nothing before main's first slot, then
// every task once in list order, then each on the slots it always had.
func TestStartPassInVirtualTime(t *testing.T) {
	rt, s := startRig(t)
	s.Advance(99 * time.Millisecond)
	wantScans(t, s, 0, 0, 0)
	s.Advance(time.Millisecond)
	wantScans(t, s, 1, 1, 1)
	for i, n := range []string{"First", "Slow", "Fast"} {
		if v, _ := rt.Tags().ReadGlobal(n); v.I != int64(i+1) {
			t.Errorf("%s scanned at %d; want %d", n, v.I, i+1)
		}
	}
	s.Advance(19 * time.Millisecond)
	wantScans(t, s, 1, 1, 1)
	s.Advance(time.Millisecond) // 120 ms: fast's fourth slot
	wantScans(t, s, 1, 1, 2)
	s.Advance(879 * time.Millisecond)
	wantScans(t, s, 9, 1, 31)
	s.Advance(time.Millisecond) // 1 s: slow's first slot of its own
	wantScans(t, s, 10, 2, 31)
}

// A suspended task has no part in the pass, and a suspended main leaves the
// others their own slots.
func TestStartPassLeavesSuspendedTasksOut(t *testing.T) {
	_, s := startRig(t)
	if err := s.Suspend("slow"); err != nil {
		t.Fatal(err)
	}
	s.Advance(100 * time.Millisecond)
	wantScans(t, s, 1, 0, 1)

	_, s = startRig(t)
	if err := s.Suspend("main"); err != nil {
		t.Fatal(err)
	}
	s.Advance(100 * time.Millisecond)
	wantScans(t, s, 0, 0, 3)
}
