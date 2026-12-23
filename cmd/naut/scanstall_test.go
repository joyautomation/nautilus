package main

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/internal/project"
	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/leader"
	"github.com/joyautomation/nautilus/runtime"
)

// The scan-stall text names each task, how it stalled and its own limit,
// and says to raise the lease only where the project sets its time.
func TestScanStallText(t *testing.T) {
	el := leader.NewLocal("p", 4*time.Second)
	proj := func(r *project.RedundancyConfig) *project.Project {
		return &project.Project{Redundancy: r, Runtime: runtime.Options{Coordinator: el}}
	}
	pair := newScanStall(proj(&project.RedundancyConfig{Lease: "2s", Peers: map[string]string{"a": "x", "b": "y"}}), nil)
	k8s := newScanStall(proj(&project.RedundancyConfig{Lease: "line1"}), nil)
	slow := runtime.StalledTask{Name: "main", Bound: time.Second}
	late := runtime.StalledTask{Name: "side", Bound: 500 * time.Millisecond, Starved: true}
	for _, c := range []struct {
		s     *scanStall
		tasks []runtime.StalledTask
		want  string
	}{
		{pair, nil, ""},
		{pair, []runtime.StalledTask{slow, late}, "Redundancy: outputs are not being sent: a scan of task main took longer than 1s, task side started a scan more than 500ms late, which shuts this controller's write gate. Shorten the scan or raise redundancy.lease, now 2s (the witness takes the same --lease)"},
		{k8s, []runtime.StalledTask{slow}, "Redundancy: outputs are not being sent: a scan of task main took longer than 1s, which shuts this controller's write gate. Shorten the scan (a Kubernetes lease's time is fixed)"},
	} {
		if got := c.s.text(c.tasks); got != c.want {
			t.Errorf("got  %q\nwant %q", got, c.want)
		}
	}
	if s := newScanStall(&project.Project{}, nil); s != nil || s.alarms() != nil {
		t.Error("a controller without redundancy watches scan stalls: it sends its outputs when the scan ends")
	}
}

// A project without an alarms: section has the warning all the same.
func TestScanStallWarnsWithoutAlarms(t *testing.T) {
	const lease = 400 * time.Millisecond
	el := leader.NewLocal("p", lease)
	d := slowDriver{read: &atomic.Int64{}, hot: &atomic.Bool{}, sent: &atomic.Int64{}}
	d.read.Store(int64(2 * lease))
	rt, err := runtime.New(runtime.Options{Program: "PROGRAM Main\nVAR_EXTERNAL Out : DINT; END_VAR\nOut := Out + 1;\nEND_PROGRAM\n",
		Driver: d, Outputs: []string{"Out"}, Seed: nio.Values{"Out": int64(0)}, Scan: 10 * time.Millisecond, Coordinator: el})
	if err != nil {
		t.Fatal(err)
	}
	el.SetHealth(rt.Liveness)
	s := newScanStall(&project.Project{Redundancy: &project.RedundancyConfig{Lease: "line1"}, Runtime: runtime.Options{Coordinator: el}}, rt)
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() { rt.Run(ctx) })
	wg.Go(func() { el.Run(ctx) })
	wg.Go(func() { s.run(ctx, el, nil) })
	defer wg.Wait()
	defer cancel()
	pairWait(t, "the warning", 20*time.Second, func() bool {
		w := el.Status().Warnings
		return len(w) == 1 && strings.Contains(w[0], "outputs are not being sent")
	})
}

// A Kubernetes lease's elector shows the warning in its status too.
func TestLeaseElectorShowsConditions(t *testing.T) {
	el := leader.NewLocal("p", 4*time.Second)
	el.SetCondition("scan-stall", "slow")
	if w := el.Status().Warnings; len(w) != 1 || w[0] != "slow" {
		t.Errorf("warnings %q, want the condition", w)
	}
	el.SetCondition("scan-stall", "")
	if w := el.Status().Warnings; len(w) != 0 {
		t.Errorf("warnings %q after it cleared", w)
	}
}
