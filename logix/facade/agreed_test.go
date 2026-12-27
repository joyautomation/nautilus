package facade

import (
	"context"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/logix/deploy"
)

// agreedStub is a ProgramPlane.Agreed the test sets: what the project's
// record says the controller holds, and when it said so.
type agreedStub struct {
	mu  sync.Mutex
	src string
	at  time.Time
	ok  bool
}

func (a *agreedStub) set(src string, at time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.src, a.at, a.ok = src, at, true
}

func (a *agreedStub) get() (string, time.Time, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.src, a.at, a.ok
}

// startAgreed serves a facade whose plane runs ladderA and reads agreed; the
// facade comes back too, for the watch's told changes.
func startAgreed(t *testing.T, agreed *agreedStub) (string, *Facade) {
	t.Helper()
	port, _ := startController(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	plane := &ProgramPlane{Source: ladderA, Agreed: agreed.get, Deploy: func(context.Context, string, func(string)) (*deploy.Report, error) {
		return &deploy.Report{Applied: deploy.Online, Replaced: 1, Verified: true, ModeAfter: "Run"}, nil
	}}
	f, err := New(ctx, Options{Host: "127.0.0.1", Port: port, TagWrites: allowWrites, Poll: 30 * time.Millisecond, Program: plane})
	if err != nil {
		t.Fatal(err)
	}
	go f.Run(ctx)
	api := httptest.NewServer(f.Handler())
	t.Cleanup(api.Close)
	return api.URL, f
}

// A change made in Studio, then pulled: the plane's source follows the pull,
// so the editor, whose file now holds the same, sees no difference; between
// the change and the pull GET says changedOutside.
func TestProgramFollowsAPullOfAChangeMadeElsewhere(t *testing.T) {
	agreed := &agreedStub{}
	url, f := startAgreed(t, agreed)
	before := getProgram(t, url)
	if before["source"] != ladderA || before["changedOutside"] != nil {
		t.Fatalf("at start: %v", before)
	}

	told := time.Now()
	f.setCodeChange(&CodeChange{ID: "1", AtMs: told.UnixMilli()})
	mid := getProgram(t, url)
	if mid["source"] != ladderA || mid["changedOutside"] != true {
		t.Fatalf("after the change, before its pull: %v", mid)
	}

	pulled := told.Add(40 * time.Second)
	agreed.set(ladderB, pulled)
	after := getProgram(t, url)
	if after["source"] != ladderB || after["changedOutside"] != nil || after["compiledAt"] != float64(pulled.UnixMilli()) {
		t.Fatalf("after the pull: %v", after)
	}
	if code, body := putProgram(t, url, ladderA, before["hash"].(string)); code != 409 {
		t.Errorf("an edit on the base from before the pull: %d %v", code, body)
	}
	if code, body := putProgram(t, url, ladderA, after["hash"].(string)); code != 200 {
		t.Errorf("an edit on the pulled base: %d %v", code, body)
	}
}

// The base an edit is checked against is the pulled one even when no GET
// came between the pull and the PUT.
func TestProgramEditChecksThePulledBase(t *testing.T) {
	agreed := &agreedStub{}
	url, _ := startAgreed(t, agreed)
	agreed.set(ladderB, time.Now())
	if code, body := putProgram(t, url, ladderA, sourceHash(ladderB)); code != 200 {
		t.Fatalf("PUT on the pulled base: %d %v", code, body)
	}
}

// A change told after the record keeps the source: the controller moved
// again since that pull.
func TestProgramKeepsItsSourceWhenTheControllerMovedAfterThePull(t *testing.T) {
	agreed := &agreedStub{}
	url, f := startAgreed(t, agreed)
	pulled := time.Now()
	agreed.set(ladderB, pulled)
	f.setCodeChange(&CodeChange{ID: "2", AtMs: pulled.Add(time.Second).UnixMilli()})
	got := getProgram(t, url)
	if got["source"] != ladderA || got["changedOutside"] != true {
		t.Fatalf("got %v", got)
	}
}

// A record older than the plane's own last deploy says nothing new.
func TestProgramKeepsItsOwnDeployOverAnOlderRecord(t *testing.T) {
	agreed := &agreedStub{}
	url, _ := startAgreed(t, agreed)
	agreed.set(ladderB, time.Now().Add(-time.Minute))
	info := getProgram(t, url)
	if code, body := putProgram(t, url, ladderA, info["hash"].(string)); code != 200 {
		t.Fatalf("PUT: %d %v", code, body)
	}
	if got := getProgram(t, url); got["source"] != ladderA {
		t.Fatalf("the older record took the place of the plane's own deploy: %v", got["source"])
	}
}

// A pull that leaves the routine file as the source already is (a change
// outside the routine, or Studio's Accept pulled, then its Assemble pulled
// again) still ends the window: changedOutside clears (review of #2184).
func TestProgramChangedOutsideClearsAfterAPullThatChangesNothing(t *testing.T) {
	agreed := &agreedStub{}
	url, f := startAgreed(t, agreed)
	told := time.Now()
	f.setCodeChange(&CodeChange{ID: "1", AtMs: told.UnixMilli()})
	agreed.set(ladderA, told.Add(40*time.Second))
	if got := getProgram(t, url); got["source"] != ladderA || got["changedOutside"] != nil {
		t.Fatalf("after a pull of the same file: %v", got)
	}
}

func TestProgramChangedOutsideClearsAfterASecondStep(t *testing.T) {
	agreed := &agreedStub{}
	url, f := startAgreed(t, agreed)
	t0 := time.Now()
	f.setCodeChange(&CodeChange{ID: "1", AtMs: t0.UnixMilli()})
	agreed.set(ladderB, t0.Add(10*time.Second))
	if got := getProgram(t, url); got["source"] != ladderB || got["changedOutside"] != nil {
		t.Fatalf("first pull: %v", got)
	}
	f.setCodeChange(&CodeChange{ID: "2", AtMs: t0.Add(20 * time.Second).UnixMilli()})
	if got := getProgram(t, url); got["changedOutside"] != true {
		t.Fatalf("the second step, not pulled: %v", got)
	}
	agreed.set(ladderB, t0.Add(30*time.Second))
	if got := getProgram(t, url); got["source"] != ladderB || got["changedOutside"] != nil {
		t.Fatalf("second pull: %v", got)
	}
}
