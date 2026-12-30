//go:build !js

package server

// livegrants_log.go carries the role grants changed live (#1568,
// livegrants.go) through a redundant pair's operator-intent log, so a
// takeover keeps them: a person revoked on the leader stays refused on the
// controller that takes over.
//
// What travels is the change, resolved on the controller that took it
// (liveChange, oplog.KindGrants): the name's whole grant list and the
// manifest's list it replaced, or a reset. Every controller applies it as
// it commits, held against its own manifest as a start holds the file,
// writes it to its live grants file, and ends the sessions of a person it
// took something from. The log is the record: a start replays it over the
// file. The file outlives a log history replaced by another (a person
// accepted its loss): a revoke is never undone by that.
//
// A change applies only on the state it was planned on (liveChange.Prev):
// two changes made at once, one on each controller, would otherwise each
// be computed without the other, and the later could put back what the
// earlier revoked. The log orders them; the first applies everywhere, the
// second nowhere, and its proposer answers 409.
//
// Rules:
//   - A change waits until the other controller has said, at the hello,
//     that its build applies them (node.KeepsLiveGrants): an older build
//     would keep the entry without applying it, and a takeover onto it
//     would bring a revoked role back.
//   - A change is refused, with the acknowledgements' reason, while the
//     log cannot count a majority; one passed to the log and not confirmed
//     answers "outcome unknown".
//   - At a takeover, a revoke the new leader's copy lacked (it was cut off
//     when the revoke committed) applies when the takeover's catch-up
//     brings it, and ends the sessions opened meanwhile; that apply is
//     journalled with the sessions it ended.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/joyautomation/nautilus/audit"
	"github.com/joyautomation/nautilus/auth"
	"github.com/joyautomation/nautilus/auth/users"
	"github.com/joyautomation/nautilus/oplog"
)

// grantsBus is the operator log as the grants use it. *oplog.Node is one.
type grantsBus interface {
	Propose(ctx context.Context, e oplog.Entry) (oplog.Entry, error)
	Status() oplog.Status
	Commit() uint64
	Self() string
	History() (own, to oplog.Lineage)
}

// maxGrantsResults bounds the applied changes kept for their proposers.
const maxGrantsResults = 64

// GrantsLog applies the log's live role changes to the server's grants,
// and carries the proposals.
type GrantsLog struct {
	bus   atomic.Pointer[grantsBus]
	peers atomic.Pointer[func() string]
	seen  atomic.Pointer[func(oplog.Entry)]

	mu sync.Mutex
	// srv is the server, once its live grants are in service (bind); until
	// then the changes the log applies (its replay at start) are kept in
	// replay, for the start to take.
	srv    *Server
	bound  bool
	replay []loggedChange
	// version is the log entry of the last change applied (0: none): a
	// change applies only when its Prev is it. The log alone decides it,
	// so every copy agrees.
	version uint64
	results map[uint64]*grantsResult
	order   []uint64
	// hist is the log history this copy runs (oplog.Lineage.HistoryID),
	// read from the log outside its apply path; histKnown is false until
	// then, and again from a replaced history until it is read anew.
	hist      uint64
	histKnown bool
}

// loggedChange is a change the log applied, with its entry's seq.
type loggedChange struct {
	c   liveChange
	seq uint64
}

// grantsResult is what applying one entry did, for its proposer.
type grantsResult struct {
	applied bool
	// ended is told how many of the person's sessions ended (0: none, or
	// nothing was taken away).
	ended chan int
}

// NewGrantsLog is a pair's live grants; Attach gives it the log node.
func NewGrantsLog() *GrantsLog { return &GrantsLog{results: map[uint64]*grantsResult{}} }

// Attach sets the log that proposals go to.
func (l *GrantsLog) Attach(b grantsBus) { l.bus.Store(&b) }

// SetPeers sets the mixed-build guard: "" once the other controller's
// build applies live role changes, else why a change must wait.
func (l *GrantsLog) SetPeers(f func() string) { l.peers.Store(&f) }

func (l *GrantsLog) observe(seen func(oplog.Entry)) { l.seen.Store(&seen) }

func (l *GrantsLog) tell(e oplog.Entry) {
	b := l.bus.Load()
	if f := l.seen.Load(); f != nil && b != nil && e.Origin == (*b).Self() {
		(*f)(e)
	}
}

// readHistory reads this copy's log history from the log. Never on the
// log's apply path, nor under the live grants' lock: it takes the node's.
func (l *GrantsLog) readHistory() {
	b := l.bus.Load()
	if b == nil {
		return
	}
	own, _ := (*b).History()
	l.mu.Lock()
	l.hist, l.histKnown = own.HistoryID, true
	l.mu.Unlock()
}

// history is the log history this copy runs, and whether it is known.
func (l *GrantsLog) history() (uint64, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.hist, l.histKnown
}

// Version is the log entry of the last change applied (0: none).
func (l *GrantsLog) Version() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.version
}

// EndSuperseded is told when this copy's log history is replaced by
// another (a person accepted its loss): the new history's changes are
// replayed from its start. The live grants file is kept, and every entry
// in it is this controller's alone from now (the alarm stands): a change
// the new history carries onto one can only take from it, so what the old
// history revoked stays revoked until a reset settles it.
func (l *GrantsLog) EndSuperseded() {
	cleared := !mutServer("grants_emptied_not_cleared")
	l.mu.Lock()
	l.version = 0
	if cleared {
		l.histKnown = false // Refresh restamps nothing until it is read anew
	}
	l.results, l.order = map[uint64]*grantsResult{}, nil // seqs start again
	srv := l.srv
	l.mu.Unlock()
	// The log's own path calls this: the entries are marked this
	// controller's alone, the history read again and the alarm
	// reconsidered apart from it. Marked whatever the new history's id: a
	// log emptied for another box identity may start again at history 0,
	// the id the entries already carry.
	go func() {
		if srv != nil && srv.live != nil && cleared && !mutServer("grants_emptied_kept_shared") {
			st := srv.live
			st.mu.Lock()
			if st.file != nil {
				nf := cloneLiveFile(st.file)
				nf.Seq, nf.Hist = 0, 0
				for _, set := range []map[string]users.LiveEntry{nf.Users, nf.OIDC} {
					for n, e := range set {
						e.Seq, e.Hist = 0, 0
						set[n] = e
					}
				}
				st.file = nf
				st.save()
			}
			st.mu.Unlock()
		}
		l.readHistory()
		if srv != nil && srv.live != nil {
			st := srv.live
			st.mu.Lock()
			st.settle()
			st.mu.Unlock()
		}
	}()
}

// Refresh reads this copy's log history again (the pair's log loop, every
// tick, never on the apply path). A copy whose history changed in place,
// keeping its log (a person's vouch overrode the other copies), restamps
// the entries it applied under the older history: the log it keeps still
// carries them, so they stay shared.
func (l *GrantsLog) Refresh() {
	b := l.bus.Load()
	if b == nil {
		return
	}
	own, _ := (*b).History()
	l.mu.Lock()
	srv, known, old := l.srv, l.histKnown, l.hist
	l.mu.Unlock()
	if !known || own.HistoryID == old {
		if !known {
			l.mu.Lock()
			if !l.histKnown {
				l.hist, l.histKnown = own.HistoryID, true
			}
			l.mu.Unlock()
		}
		return
	}
	var st *liveState
	if srv != nil {
		st = srv.live
	}
	if st != nil {
		st.mu.Lock()
		defer st.mu.Unlock()
	}
	l.mu.Lock()
	if !l.histKnown || l.hist != old {
		l.mu.Unlock()
		return // emptied, or read again, meanwhile
	}
	l.hist = own.HistoryID
	l.mu.Unlock()
	if st == nil || st.file == nil || mutServer("grants_vouch_not_restamped") {
		return
	}
	nf := cloneLiveFile(st.file)
	if nf.Hist == old {
		nf.Hist = own.HistoryID
	}
	for _, set := range []map[string]users.LiveEntry{nf.Users, nf.OIDC} {
		for n, e := range set {
			if e.Seq != 0 && e.Hist == old {
				e.Hist = own.HistoryID
				set[n] = e
			}
		}
	}
	st.file = nf
	st.save()
	st.settle()
}

// bind is the server's live grants taking the log: it returns the changes
// the log applied before (its replay at start), in order, for the start
// to fold into the file. A server with no live grants in service takes
// none, and the log keeps none from then on. Called once the server's
// liveState is locked, or with none.
func (l *GrantsLog) bind(s *Server) []loggedChange {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.bound {
		return nil
	}
	l.srv, l.bound = s, true
	out := l.replay
	l.replay = nil
	return out
}

// Apply takes a committed entry if it is a live role change, and reports
// whether it was (an Applier composed of several hands the others on). It
// runs on the log's apply path, under the node's lock: the sessions it
// ends end apart from it.
func (l *GrantsLog) Apply(e oplog.Entry) (bool, error) {
	if e.Kind != oplog.KindGrants {
		return false, nil
	}
	var c liveChange
	if err := json.Unmarshal(e.Value, &c); err != nil || c.V != liveChangeVersion || c.Name == "" {
		// a change no copy can read is applied by none, loudly
		l.mu.Lock()
		l.resultLocked(e.Seq, false)
		l.mu.Unlock()
		return true, fmt.Errorf("live role change %d carries no readable change (version %d: %v)", e.Seq, c.V, err)
	}
	l.mu.Lock()
	srv := l.srv
	if srv == nil || srv.live == nil {
		ok := l.takeLocked(c, e.Seq)
		if ok && !l.bound {
			l.replay = append(l.replay, loggedChange{c: c, seq: e.Seq})
		}
		l.mu.Unlock()
		if ok {
			l.tell(e)
		}
		return true, nil
	}
	l.mu.Unlock()
	st := srv.live
	st.mu.Lock() // the order a proposer takes them in: st.mu, then l.mu
	l.mu.Lock()
	ok := l.takeLocked(c, e.Seq)
	res := l.results[e.Seq]
	stamp := logStamp{seq: e.Seq, hist: l.hist, known: l.histKnown}
	l.mu.Unlock()
	if ok {
		srv.applyLogged(st, c, e, stamp, res)
	}
	st.mu.Unlock()
	if ok || mutServer("grants_tell_refused") {
		// only a change that applied resolves an "outcome unknown": one
		// that lost to an earlier change applied nowhere
		l.tell(e)
	}
	return true, nil
}

// takeLocked decides whether the change at seq applies (its Prev is the
// version) and records the result. l.mu held.
func (l *GrantsLog) takeLocked(c liveChange, seq uint64) bool {
	ok := c.Prev == l.version || mutServer("grants_prev_unchecked")
	if ok {
		l.version = seq
	}
	l.resultLocked(seq, ok)
	return ok
}

func (l *GrantsLog) resultLocked(seq uint64, applied bool) {
	r := &grantsResult{applied: applied, ended: make(chan int, 1)}
	if !applied {
		r.ended <- 0
	}
	if _, had := l.results[seq]; !had {
		l.order = append(l.order, seq)
	}
	l.results[seq] = r
	for len(l.order) > maxGrantsResults {
		delete(l.results, l.order[0])
		l.order = l.order[1:]
	}
}

// waitResult waits, within ctx, for this copy to apply the entry at seq.
func (l *GrantsLog) waitResult(ctx context.Context, seq uint64) (*grantsResult, bool) {
	for {
		l.mu.Lock()
		r := l.results[seq]
		l.mu.Unlock()
		if r != nil {
			return r, true
		}
		select {
		case <-ctx.Done():
			return nil, false
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// applyLogged applies c, committed at e, st.mu held: the policy at once,
// and the person's sessions out of the store, here, in log order. The
// file, the journal and what the ended sessions owe (their streams, their
// end in the log) go apart from the log's apply path, which runs under the
// node's lock: a users lock held elsewhere must not stall replication.
func (s *Server) applyLogged(st *liveState, c liveChange, e oplog.Entry, stamp logStamp, res *grantsResult) {
	key := grantsKey(c.OIDC, c.Name)
	if st.err != nil {
		// no local user or OIDC name holds anything here until the file is
		// fixed and the controller restarted; the log has the change
		res.ended <- 0
		return
	}
	if stamp.known && st.file.Hist == stamp.hist && e.Seq <= st.file.Seq && !mutServer("grants_replay_over_newer") {
		res.ended <- 0 // the file holds it, or a later change, already
		return
	}
	pr := liveName(c.OIDC, c.Name)
	was := s.policy.Describe(pr)
	n := s.foldLive(st, c, &stamp)
	st.install(s, n)
	lost := auth.Lost(was, s.policy.Describe(pr))
	s.grantsWake.fire()
	var ended []session
	if lost && s.sessions != nil && !mutServer("revoke_keeps_sessions") {
		// Out of the store here, in log order: a session end the log
		// commits next (the old leader's own, at a takeover's catch-up)
		// then finds it gone, and this apply is what ended it.
		ended = s.sessions.takePrincipal(key)
	}
	res.ended <- len(ended)
	b := s.grantsLog.bus.Load()
	mine := b != nil && e.Origin == (*b).Self()
	st.save()
	if mine && len(ended) == 0 {
		return // nothing to journal here
	}
	written := s.grantsOwed.add(fmt.Sprintf("seq %d %s", e.Seq, key))
	go func() {
		defer written()
		if s.grantsJournalHook != nil {
			s.grantsJournalHook()
		}
		if !mine {
			// the request was journalled where it was taken; here, that it
			// reached this controller
			s.audit.record(audit.Entry{User: "system", Source: audit.SourceSystem, Action: "auth.grants-applied", Target: key,
				Result: audit.ResultOK, Detail: map[string]any{"seq": e.Seq, "by": c.By, "now": liveChangeText(c), "from": e.Origin}})
		}
		if len(ended) == 0 {
			return
		}
		s.sessions.told(ended)
		list := make([]map[string]any, 0, len(ended))
		for _, se := range ended {
			list = append(list, map[string]any{"session": sessionRef(se.hash), "created": se.created.UTC().Format(time.RFC3339), "local": se.local})
		}
		sort.Slice(list, func(i, j int) bool { return list[i]["created"].(string) < list[j]["created"].(string) })
		s.audit.record(audit.Entry{User: "system", Source: audit.SourceSystem, Action: "auth.grants-sessions-ended", Target: key,
			Result: audit.ResultOK, Detail: map[string]any{"seq": e.Seq, "by": c.By, "sessions": list}})
	}()
}

// grantsFlushWait bounds how long FlushAudit waits for the live role
// changes' journal entries still being written: a stop never hangs on one.
const grantsFlushWait = time.Second

// owedEntries is the live role changes applied whose journal entries are
// still being written, apart from the apply path (applyLogged). Not a
// WaitGroup: a change can apply while a stop waits.
type owedEntries struct {
	mu   sync.Mutex
	next uint64
	what map[uint64]string // by number: which change, for the log line
	idle chan struct{}     // closed when none is owed; nil with no waiter
}

// add counts one change's entries as owed until the func it returns is
// called.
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

// wait waits up to d for none to be owed, and returns the changes that
// still are.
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

// waitGrantsJournal waits, within grantsFlushWait, for the entries of the
// live role changes applied so far to reach the audit seam. What does not
// in time is named: its entries may be lost, the change itself holds.
func (s *Server) waitGrantsJournal() {
	if mutServer("grants_flush_unwaited") {
		return
	}
	if left := s.grantsOwed.wait(grantsFlushWait); len(left) > 0 {
		slog.Error("audit journal: stopping without the entries of live role changes this controller applied: they were not written in time; the changes hold, and the operator log carries them",
			"waited", grantsFlushWait, "changes", left)
	}
}

// saved waits until no save is owed (tests: before the directory goes).
func (st *liveState) saved() {
	for {
		st.saveMu.Lock()
		st.mu.Lock()
		owed := st.pending != nil
		st.mu.Unlock()
		st.saveMu.Unlock()
		if !owed {
			return
		}
		time.Sleep(time.Millisecond)
	}
}

// save writes the file as it now is, apart from the caller, st.mu held:
// one writer at a time, each writing the newest.
func (st *liveState) save() {
	st.pending = cloneLiveFile(st.file) // the save fills nil lists in its own copy
	go func() {
		st.saveMu.Lock()
		defer st.saveMu.Unlock()
		st.mu.Lock()
		f := st.pending
		st.pending = nil
		st.mu.Unlock()
		if f == nil {
			return // a later save wrote it
		}
		if err := users.SaveLiveGrants(st.path, f); err != nil {
			// in service all the same: the log brings it back at the next start
			slog.Error("live grants: role changes from the operator log apply, but the file could not be written", "file", st.path, "err", err)
		}
	}()
}

// sessionRef names a session in the journal: the first 12 hex digits of
// its id's hash (the log already carries the hash; never the id).
func sessionRef(hash string) string {
	if len(hash) > 12 {
		return hash[:12]
	}
	return hash
}

func liveChangeText(c liveChange) string {
	if c.Reset {
		return "the manifest's (reset)"
	}
	return auth.GrantsText(fromLive(c.Grants))
}

// liveLogRefused is why a pair takes no live change now, "" when it does.
func (s *Server) liveLogRefused() string {
	if f := s.grantsLog.peers.Load(); f != nil && !mutServer("grants_peer_unchecked") {
		if why := (*f)(); why != "" {
			return why
		}
	}
	return ""
}

// PairNoMajorityGrants is a pair's no-majority refusal for a live role
// change.
const PairNoMajorityGrants = "operator-intent log has no majority: neither the other controller nor the witness answers; roles cannot be changed until one of them returns"

// changeThroughLog proposes c, planned on the state at c.Prev, and answers
// once this controller has applied it.
func (s *Server) changeThroughLog(w http.ResponseWriter, r *http.Request, gl *GrantsLog, c liveChange, ans grantAnswer) {
	b := gl.bus.Load()
	if b == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "the operator-intent log is not running yet: try again"})
		return
	}
	bus := *b
	if st := bus.Status(); !st.Writable {
		msg := PairNoMajorityGrants
		switch {
		case st.NotSynced:
			msg = LogNotSynced
		case st.Uncounted:
			msg = LogCopiesNotSynced
		}
		if st.Reason != "" {
			msg += " (" + st.Reason + ")"
		}
		w.Header().Set(outcomeHeader, "refused")
		w.Header().Set(journalAsHeader, audit.ResultRefused)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": msg})
		return
	}
	body, err := json.Marshal(c)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), substituteProposeWait)
	defer cancel()
	out, err := s.proposeFor(ctx, r, oplog.Entry{Kind: oplog.KindGrants, Value: body, By: c.By}, true, bus.Propose)
	if err != nil {
		if errors.Is(err, oplog.ErrNoLeader) || errors.Is(err, oplog.ErrTooLarge) {
			w.Header().Set(outcomeHeader, "refused")
			w.Header().Set(journalAsHeader, audit.ResultRefused)
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "nothing was changed: " + err.Error()})
			return
		}
		w.Header().Set(outcomeHeader, "unknown")
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "outcome unknown: the change was passed to the replicated log but not confirmed, so it may still apply; read naut auth status --host to see (" + err.Error() + ")"})
		return
	}
	res, ok := gl.waitResult(ctx, out.Seq)
	if !ok {
		w.Header().Set(outcomeHeader, "unknown")
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "outcome unknown: the change committed but this controller has not applied it yet; read naut auth status --host to see"})
		return
	}
	if !res.applied {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "the roles changed on the pair while this change was on its way (another grant, revoke or reset came first), so it was applied nowhere: look again (naut auth status --host) and repeat it"})
		return
	}
	select {
	case ans.SessionsEnded = <-res.ended:
	case <-ctx.Done():
	}
	if st := s.live; st != nil {
		st.mu.Lock()
		set := st.file.Users
		if c.OIDC {
			set = st.file.OIDC
		}
		_, ans.Live = set[c.Name]
		st.mu.Unlock()
	}
	writeJSON(w, http.StatusOK, ans)
}
