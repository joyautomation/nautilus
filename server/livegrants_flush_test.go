package server

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/audit"
)

// closingJournal is a journal that refuses every entry once closed.
type closingJournal struct {
	mu     sync.Mutex
	closed bool
	got    []audit.Entry
}

func (j *closingJournal) Record(e audit.Entry) (audit.Entry, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed {
		return e, errors.New("the journal is closed")
	}
	j.got = append(j.got, e)
	return e, nil
}

func (j *closingJournal) close() {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.closed = true
}

func (j *closingJournal) has(action string) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, e := range j.got {
		if e.Action == action && e.Target == "user:jsmith" {
			return true
		}
	}
	return false
}

// revokeOnStandby is a controller with a journal, jsmith signed in, that
// has just applied the other controller's revoke of her role; hook runs
// before the change is journalled.
func revokeOnStandby(t *testing.T, hook func()) (*Server, *closingJournal) {
	t.Helper()
	j, gl := &closingJournal{}, NewGrantsLog()
	srv := liveServer(t, t.TempDir(), liveSettings(), map[string]string{}, Options{GrantsLog: gl, Audit: j})
	srv.grantsJournalHook = hook
	signIn(t, srv, "jsmith")
	if done, err := gl.Apply(grantsEntry(t, 1, "http://192.0.2.1:9400", liveChange{V: liveChangeVersion, Name: "jsmith", By: "token"})); !done || err != nil {
		t.Fatalf("the revoke did not apply: %v, %v", done, err)
	}
	if n := sessionsOf(srv, "user:jsmith"); n != 0 {
		t.Fatalf("jsmith has %d sessions after the revoke", n)
	}
	return srv, j
}

// A stop right after a pair's log applied a revoke keeps both of its
// journal entries: they are written apart from the apply, and FlushAudit
// waits for them before the journal closes.
func TestAStopKeepsTheEntriesOfALiveChangeJustApplied(t *testing.T) {
	srv, j := revokeOnStandby(t, func() { time.Sleep(150 * time.Millisecond) })
	srv.FlushAudit()
	j.close()
	for _, a := range []string{"auth.grants-applied", "auth.grants-sessions-ended"} {
		if !j.has(a) {
			t.Errorf("the journal closed without %s", a)
		}
	}
}

// An entry that cannot be written in time does not hold the stop: it goes
// on, and the log names the change whose entries it left.
func TestAStopDoesNotHangOnALiveChangesEntries(t *testing.T) {
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	release := make(chan struct{})
	srv, _ := revokeOnStandby(t, func() { <-release })
	flushed := make(chan struct{})
	go func() { srv.FlushAudit(); close(flushed) }()
	select {
	case <-flushed:
	case <-time.After(10 * grantsFlushWait):
		t.Error("the stop hangs on an entry that is never written")
	}
	close(release)
	<-flushed
	if left := srv.grantsOwed.wait(10 * time.Second); len(left) != 0 {
		t.Errorf("still owed once written: %v", left)
	}
	if out := logs.String(); !strings.Contains(out, "seq 1 user:jsmith") || !strings.Contains(out, "level=ERROR") {
		t.Errorf("the log does not name the change left behind: %q", out)
	}
}

// Entries that come after the journal closed are each named in the log, the
// ones after the first too, and none is kept for a later that never comes.
func TestEveryEntryAfterTheJournalClosedIsNamed(t *testing.T) {
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	j, err := audit.OpenFile(t.TempDir(), audit.FileOptions{})
	if err != nil {
		t.Fatal(err)
	}
	a := newAuditor(j, nil)
	// one kept from before, while the journal could not be written
	a.keepLocked(audit.Entry{User: "system", Action: "tag.write", Target: "Kept", Result: audit.ResultOK}, errors.New("disk full"))
	j.Close()
	for _, target := range []string{"Late1", "Late2", "Late3"} {
		a.record(audit.Entry{User: "system", Action: "tag.write", Target: target, Result: audit.ResultOK})
	}
	a.recordBatch([]audit.Entry{{User: "system", Action: "tag.write", Target: "Late4", Result: audit.ResultOK},
		{User: "system", Action: "tag.write", Target: "Late5", Result: audit.ResultOK}})
	for _, target := range []string{"Kept", "Late1", "Late2", "Late3", "Late4", "Late5"} {
		if n := strings.Count(logs.String(), "target="+target+" "); n != 1 {
			t.Errorf("the log names %s %d times, want once", target, n)
		}
	}
	if strings.Contains(logs.String(), "writable again") {
		t.Error("the log calls a closed journal writable again")
	}
	if len(a.pending) != 0 {
		t.Errorf("%d entries kept for a closed journal", len(a.pending))
	}
}
