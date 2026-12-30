//go:build !js

package server

// owed.go is what this controller still writes apart from the operator
// log's apply path when it stops. An apply runs under the log node's lock,
// so the journal entries and the file saves it causes are written by
// goroutines of their own; a stop waits for them, bounded, before the
// journal closes and the process ends.

import (
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/joyautomation/nautilus/audit"
)

// owedFlushWait bounds how long FlushAudit waits for entries still on their
// way to the audit seam, and liveSaveWait how long FlushLiveGrants waits for
// the live grants file: a stop never hangs on either. The file's is longer:
// it is synced to disk, which takes over a second on a loaded one, and
// losing it can lose a revoke.
const (
	owedFlushWait = time.Second
	liveSaveWait  = 5 * time.Second
)

// owedEntries is what is still being written apart from the caller. Not a
// WaitGroup: more can come while a stop waits. Its lock is a leaf: nothing
// else is locked under it, so add may be called with any lock held.
type owedEntries struct {
	mu   sync.Mutex
	next uint64
	what map[uint64]string // by number: what is owed, for the log line
	idle chan struct{}     // closed when none is owed; nil with no waiter
}

// add counts what as owed until the func it returns is called. Call it
// before the goroutine that writes starts, never in it.
func (o *owedEntries) add(what string) (written func()) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.what == nil {
		o.what = map[uint64]string{}
	}
	o.next++
	n := o.next
	o.what[n] = what
	return func() {
		o.mu.Lock()
		defer o.mu.Unlock()
		delete(o.what, n)
		if len(o.what) == 0 && o.idle != nil {
			close(o.idle)
			o.idle = nil
		}
	}
}

// wait waits up to d for none to be owed, and returns what still is.
func (o *owedEntries) wait(d time.Duration) []string {
	o.mu.Lock()
	if len(o.what) == 0 {
		o.mu.Unlock()
		return nil
	}
	if o.idle == nil {
		o.idle = make(chan struct{})
	}
	idle := o.idle
	o.mu.Unlock()
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-idle:
		return nil
	case <-t.C:
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	left := make([]string, 0, len(o.what))
	for _, w := range o.what {
		left = append(left, w)
	}
	sort.Strings(left)
	return left
}

// writeLate runs write, a goroutine's journal entries, then written.
func (s *Server) writeLate(written, write func()) {
	defer written()
	if s.journalLateHook != nil {
		s.journalLateHook()
	}
	write()
}

// recordLater journals e, the resolution of an "outcome unknown", apart
// from its caller, which may hold the log's locks or the tracker's.
func (s *Server) recordLater(e audit.Entry) {
	written := func() {}
	if !mutServer("resolution_flush_unwaited") {
		resolves, _ := e.Detail["resolves"].(string)
		written = s.journalOwed.add(e.Action + " " + e.Target + " (resolves " + resolves + ")")
	}
	go s.writeLate(written, func() { s.audit.record(e) })
}

// recordLapses journals es, the operators' acks and shelves one lapse
// named, apart from the log's apply path.
func (s *Server) recordLapses(es []audit.Entry) {
	written := func() {}
	if !mutServer("lapse_flush_unwaited") {
		targets := make([]string, len(es))
		for i, e := range es {
			targets[i] = e.Target
		}
		written = s.journalOwed.add("alarm.lapse " + strings.Join(targets, ", "))
	}
	go s.writeLate(written, func() { s.audit.recordBatch(es) })
}

// waitOwedJournal waits, within owedFlushWait, for the entries still being
// written to reach the audit seam. What does not in time is named: it may
// be lost.
func (s *Server) waitOwedJournal() {
	if mutServer("grants_flush_unwaited") {
		return
	}
	if left := s.journalOwed.wait(owedFlushWait); len(left) > 0 {
		slog.Error("audit journal: stopping without entries that were not written in time; what they tell of stands as it is",
			"waited", owedFlushWait, "entries", left)
	}
}

// FlushLiveGrants waits, for up to five seconds, for the live grants file to
// hold the role changes, and the log history they belong to, that a pair's
// operator log applied: they are written apart from the apply. Call it on
// shutdown, once the log applies nothing more. What is not written in time
// is named in the log.
func (s *Server) FlushLiveGrants() { s.flushLiveGrants(liveSaveWait) }

func (s *Server) flushLiveGrants(d time.Duration) {
	if s.live == nil || mutServer("grants_save_unwaited") {
		return
	}
	if left := s.live.owed.wait(d); len(left) > 0 {
		slog.Error("live grants: stopping before the live grants file was written; the next start takes the changes from the operator log, but may hold a name's grants as this controller's alone, or miss a change of a replaced log: check naut auth status then",
			"waited", d, "file", s.live.path, "owed", left)
	}
}
