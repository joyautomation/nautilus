package server

import (
	"bytes"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/audit"
	"github.com/joyautomation/nautilus/auth/users"
	"github.com/joyautomation/nautilus/leader"
	"github.com/joyautomation/nautilus/oplog"
)

// actions is "action target" of every entry the journal took.
func (j *closingJournal) actions() []string {
	j.mu.Lock()
	defer j.mu.Unlock()
	var out []string
	for _, e := range j.got {
		out = append(out, e.Action+" "+e.Target)
	}
	return out
}

// stopWith is a stop as naut run's: the last flush, then the journal closes.
func (j *closingJournal) stopWith(srv *Server) []string {
	srv.FlushAudit()
	j.close()
	return j.actions()
}

func late() { time.Sleep(150 * time.Millisecond) }

// A stop keeps the line that resolves an "outcome unknown", written apart
// from the apply that brought the evidence: whether the commit came after
// the answer or before it, and for a proposal pushed out of the set.
func TestAStopKeepsTheResolutionOfAnUnknownOutcome(t *testing.T) {
	for name, resolve := range map[string]func(u *unknowns){
		"applied after the answer": func(u *unknowns) {
			p := proposal("r1")
			u.unknown(u.begin(p), "AUDIT1", "alarm.ack", "HiTemp")
			u.applied(committed(p, 7))
		},
		"applied before the answer": func(u *unknowns) {
			p := proposal("r1")
			tr := u.begin(p)
			u.applied(committed(p, 7))
			u.unknown(tr, "AUDIT1", "alarm.ack", "HiTemp")
		},
		"evicted": func(u *unknowns) {
			for i := 0; i <= maxUnknowns; i++ {
				u.unknown(u.begin(proposal(fmt.Sprint("r", i))), fmt.Sprint("AUDIT", i), "alarm.ack", "HiTemp")
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			j := &closingJournal{}
			srv := New(newTestRuntime(t), Options{Audit: j})
			srv.journalLateHook = late
			resolve(srv.unknowns)
			if got := j.stopWith(srv); !slices.Equal(got, []string{actionResolved + " HiTemp"}) {
				t.Errorf("the journal closed with %q, want the one resolution", got)
			}
		})
	}
}

// A stop keeps the entries of an operator's acks that lapsed, one for each
// alarm, written apart from the apply of the lapse.
func TestAStopKeepsTheEntriesOfALapse(t *testing.T) {
	al := NewAlarmLog(newTestAlarms(t, map[string]any{"HiTempAlm": true}), func() bool { return true }, noTerm)
	n, err := oplog.New(oplog.Options{Self: "a"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { n.Close() })
	al.Attach(n)
	j := &closingJournal{}
	srv := New(newTestRuntime(t), Options{Audit: j, AlarmLog: al})
	srv.journalLateHook = late
	al.Apply(oplog.Entry{Seq: 5, Kind: oplog.KindAck, IDs: []string{"HiTemp", "LoFlow"}, By: "akhan", Origin: "b", Lapsed: true})
	al.Apply(oplog.Entry{Seq: 9, Kind: oplog.KindLapse, Refs: []uint64{5}, Origin: "a"})
	if got := j.stopWith(srv); !slices.Equal(got, []string{"alarm.lapse HiTemp", "alarm.lapse LoFlow"}) {
		t.Errorf("the journal closed with %q, want both lapses", got)
	}
}

// savedBox is one controller of a pair whose log is the test's: entries
// are applied by hand, and the log's history id is what the test says.
type savedBox struct {
	t    *testing.T
	dir  string
	toks map[string]string
	bus  *histBus
	gl   *GrantsLog
	srv  *Server
}

// start starts the controller, its log replaying replay first.
func (b *savedBox) start(replay ...oplog.Entry) {
	b.t.Helper()
	b.gl = NewGrantsLog()
	b.gl.Attach(b.bus)
	b.apply(replay...)
	b.srv = liveServer(b.t, b.dir, liveSettings(), b.toks, Options{GrantsLog: b.gl,
		Cluster: fakeCluster{status: leader.Status{Mode: "quorum", Pod: "a", IsLeader: true}}})
}

func newSavedBox(t *testing.T) *savedBox {
	t.Helper()
	n, err := oplog.New(oplog.Options{Self: "http://self"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { n.Close() })
	b := &savedBox{t: t, dir: t.TempDir(), toks: map[string]string{}, bus: &histBus{Node: n}}
	b.start()
	return b
}

func (b *savedBox) apply(es ...oplog.Entry) {
	b.t.Helper()
	for _, e := range es {
		if _, err := b.gl.Apply(e); err != nil {
			b.t.Fatal(err)
		}
	}
}

func (b *savedBox) reads() int {
	return call(b.t, b.srv, "GET", "/api/state", "", bearer(b.toks["jsmith"])).Code
}

// stopAndStart stops the controller while a save is slow (lock is held for
// a while across change and the stop) and starts it again on the file the
// stop left, whatever the old process would have written after.
func (b *savedBox) stopAndStart(lock interface {
	Lock()
	Unlock()
}, change func(), replay ...oplog.Entry) {
	b.t.Helper()
	b.srv.live.saved()
	lock.Lock()
	released := make(chan struct{})
	time.AfterFunc(150*time.Millisecond, func() { lock.Unlock(); close(released) })
	change()
	b.srv.FlushLiveGrants()
	path := b.srv.live.path
	left, err := os.ReadFile(path)
	if err != nil {
		b.t.Fatal(err)
	}
	<-released
	// the old process ended at the stop: what it writes after is undone
	if out := b.srv.live.owed.wait(10 * time.Second); len(out) > 0 {
		b.t.Fatalf("still owed: %v", out)
	}
	b.srv.live.saved()
	if err := os.WriteFile(path, left, 0o600); err != nil {
		b.t.Fatal(err)
	}
	b.start(replay...)
}

// jsmithRevoke takes every role from jsmith, planned on version prev.
func jsmithRevoke(prev uint64) liveChange {
	c := jsmithGrant(prev)
	c.Grants = []users.LiveGrant{}
	return c
}

// A log emptied in process (another box identity) may start again under the
// history id the file carries: the file's marks must go before the stop, or
// the restarted controller takes the new log's first changes for ones it
// already holds, and a revoke among them never applies here.
func TestAStopKeepsTheMarksOfAnEmptiedLog(t *testing.T) {
	b := newSavedBox(t)
	b.apply(grantsEntry(t, 5, "http://other", jsmithGrant(0)))
	if b.reads() != http.StatusOK {
		t.Fatal("jsmith cannot read before the log is emptied")
	}
	b.stopAndStart(&b.srv.live.mu, func() { b.gl.EndSuperseded() })
	b.apply(grantsEntry(t, 1, "http://other", jsmithRevoke(0)))
	if code := b.reads(); code != http.StatusForbidden {
		t.Errorf("after the restart the new log's revoke did not apply: jsmith reads %d", code)
	}
}

// A vouch that keeps the log restamps the file under the new history: a
// stop right after keeps that, or the restarted controller holds the
// changes as its own alone, takes the lesser of each and raises the alarm.
func TestAStopKeepsTheLiveChangesSharedAfterAVouch(t *testing.T) {
	b := newSavedBox(t)
	log := []oplog.Entry{grantsEntry(t, 1, "http://other", jsmithRevoke(0)), grantsEntry(t, 2, "http://other", jsmithGrant(1))}
	b.apply(log...)
	b.stopAndStart(&b.srv.live.saveMu, func() {
		b.bus.mu.Lock()
		b.bus.id = 1000 // the vouch's new history
		b.bus.mu.Unlock()
		b.gl.Refresh()
	}, log...)
	if code := b.reads(); code != http.StatusOK {
		t.Errorf("after the restart jsmith lost the role the log carries: reads %d", code)
	}
	if b.srv.LiveGrantsTrouble() {
		t.Error("after the restart an alarm stands for changes the log carries")
	}
}

// A save that cannot be written in time does not hold the stop, and the log
// names the file.
func TestAStopDoesNotHangOnTheLiveGrantsFile(t *testing.T) {
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	b := newSavedBox(t)
	b.srv.live.saveMu.Lock()
	b.apply(grantsEntry(t, 1, "http://other", jsmithRevoke(0)))
	flushed := make(chan struct{})
	go func() { b.srv.FlushLiveGrants(); close(flushed) }()
	select {
	case <-flushed:
	case <-time.After(10 * owedFlushWait):
		t.Error("the stop hangs on a file that is never written")
	}
	b.srv.live.saveMu.Unlock()
	<-flushed
	if out := logs.String(); !strings.Contains(out, users.LiveGrantsName) || !strings.Contains(out, "level=ERROR") {
		t.Errorf("the log does not name the file left behind: %q", out)
	}
}

var _ audit.Recorder = (*closingJournal)(nil)
