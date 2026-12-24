package runtime

import (
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"time"

	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/retain"
)

// Substitutes in the retain store (#707 PR 3a).
//
// A substitute is bounded, audited operator intent meant to run the plant
// through a bad sensor, so unlike a force it survives a restart: a deploy
// must not put the bad reading back into the logic mid-run. What is kept
// (retain.SubstituteState): every active entry with its wall-clock start,
// until and granted duration; the highest ID ever issued, so an ID is never
// issued twice; and, while a substitute runs, the wall clock rounded down
// to lastSeenStep.
//
// # A single controller's restart (no coordinator)
//
// The remainder is computed once, on the wall clock, in restart mode
// (substituteRemainder): until − now, so the downtime counts, and an entry
// whose time ran out while the controller was down expires at the load. So
// does every entry when the clock went backwards across the restart: now
// before an entry's start, or before lastSeen. lastSeen is written only
// while a substitute is active, at most once per lastSeenStep, so it costs
// one store write per 30 s while one runs and none otherwise. A step back
// during the downtime by less than the downtime (plus that 30 s) still
// reads later than last-seen, so it is not seen, and the entry runs up to
// that much longer: inherent, since nothing measures the downtime. A step
// while the entry runs does not stretch it: each save re-anchors the end
// from the monotonic remainder (retain.SubstituteRetain.DeadlineMs). From
// then on the remainder is timed on the monotonic clock, as any entry is.
//
// # A takeover from a shared store (a coordinator)
//
// The store's set REPLACES this replica's table. Every start, stop,
// replace and acknowledgement the API answered was saved before it was
// answered (substitute_durable.go), and a standby takes none, so the store
// holds every answered change. What only this replica's table can hold is
// an expiry it decided but had not saved yet, which re-deriving from until
// decides again, or a change whose save failed: a refused start (already
// undone) or a stop or acknowledgement answered as not kept (a fault was
// raised). Entries are matched by identity (ID, address and start): an ID
// is issued from the store's high-water mark, so two leaders issue the
// same one only when a start's save failed, and the identity keeps them
// apart even then. An entry in both is kept as this process holds it; one
// only here ends as a stop (reason superseded, journalled: the store may
// never have seen it, so no other leader recorded its end); one only in
// the store is applied untimed, and takeover's retimeSubstitutes computes
// its remainder once from until (remainTakeover).
//
// # Failures
//
// An entry the project no longer allows (its rule, its input or its type
// changed in a deploy) ends at the load as an expiry, reason
// refused-at-load: audited, and __Substitute_Expired pulses. A store that
// cannot be loaded leaves the table as it is and raises __Substitute_Fault
// (retain-load-failed) until a load succeeds.

// lastSeenStep is the granularity of retain.SubstituteState.LastSeenMs.
const lastSeenStep = SubstituteSkew

// retainedSubstitutesFor is the substitute section of what the controller
// retains: nil until the first substitute. pending includes the starts
// still being saved (a save writes them before they apply); a self-load
// leaves them out (selfload.go): they are not in the table.
func (r *Runtime) retainedSubstitutesFor(pending bool) *retain.SubstituteState {
	r.subMu.Lock()
	defer r.subMu.Unlock()
	t := r.tags
	wall, now := r.wallNow(), r.mono()
	t.mu.RLock()
	var es []retain.SubstituteRetain
	for _, ss := range t.subs {
		for i := range ss.entries {
			e := &ss.entries[i]
			re := retain.SubstituteRetain{
				ID: e.ID, Name: e.Name, Value: e.Value, By: e.By,
				StartMs: e.StartMs, UntilMs: e.UntilMs, GrantedMs: e.GrantedMs,
				AckOnStart: e.AckOnStart, Acked: e.Acked, RequestID: e.RequestID,
			}
			if e.timed {
				// The end as this process times it, on today's wall clock:
				// stable from save to save unless the wall clock steps.
				re.DeadlineMs = wall.Add(e.deadline - now).Truncate(time.Second).UnixMilli()
			}
			es = append(es, re)
		}
	}
	t.mu.RUnlock()
	es = append(es, r.subPending...) // still waiting for their input: kept
	if pending {
		es = r.pendingInSnapshot(es, wall, now) // starts being saved (substitute_durable.go)
	}
	if len(es) == 0 && r.subSeq == 0 {
		return nil
	}
	sort.Slice(es, func(i, j int) bool { return es[i].ID < es[j].ID })
	st := &retain.SubstituteState{Entries: es, HighID: r.subSeq}
	if len(es) > 0 {
		st.LastSeenMs = r.wallNow().Truncate(lastSeenStep).UnixMilli()
	}
	return st
}

// loadSubstitutes applies the store's substitute section (see above).
// Called from loadRetained once the store has loaded.
func (r *Runtime) loadSubstitutes(st *retain.SubstituteState) {
	if st == nil && r.tags.SubstituteCount() == 0 && !r.subLoadFaulted() && r.subPendingN.Load() == 0 && r.intentLog() == nil {
		return
	}
	r.subMu.Lock()
	defer r.subMu.Unlock()
	wall, now := r.wallNow(), r.mono()
	at := wall.UnixMilli()
	var entries []retain.SubstituteRetain
	var lastSeen time.Time
	if st != nil {
		entries = st.Entries
		if st.HighID > r.subSeq {
			r.subSeq = st.HighID
		}
		if st.LastSeenMs > 0 {
			lastSeen = time.UnixMilli(st.LastSeenMs)
		}
	}
	// A takeover times what it loads from until in takeover mode (its
	// retimeSubstitutes, right after this); a restart in restart mode,
	// with last-seen. Entries still waiting for their input are derived
	// the same way when they apply.
	r.subPending, r.subPendingLastSeen = nil, lastSeen
	r.subPendingMode = remainTakeover
	if r.coord == nil {
		r.subPendingMode = remainRestart
	}
	var evs []SubstituteEvent
	t := r.tags
	t.mu.Lock()
	if t.subLoadFault {
		t.subLoadFault = false
		evs = append(evs, SubstituteEvent{Kind: SubstituteEventFaultClear, Reason: SubstituteReasonRetainLoadFailed, By: "system", AtMs: at})
	}
	if r.intentLog() != nil {
		// The log wins; the store fills in only what a failed catch-up
		// could not deliver (substitute_intent.go).
		evs = append(evs, r.loadIntentFallback(entries, now, at)...)
		t.syncSubLocked()
		t.mu.Unlock()
		r.subPendingN.Store(int32(len(r.subPending)))
		r.publishSub(evs)
		return
	}
	if r.coord != nil {
		// By identity, not ID alone: two leaders each issue IDs from the
		// store's high-water mark, so one that started an entry and lost
		// the lease before saving it may share an ID with an entry the
		// next leader started.
		var gone []uint64
		for _, ss := range t.subs {
			for i := range ss.entries {
				e := &ss.entries[i]
				if !slices.ContainsFunc(entries, func(re retain.SubstituteRetain) bool { return sameEntry(e.Substitution, re) }) {
					gone = append(gone, e.ID)
				}
			}
		}
		sort.Slice(gone, func(i, j int) bool { return gone[i] < gone[j] })
		for _, id := range gone {
			if s, ok := t.unsubstituteLocked(id); ok {
				evs = append(evs, SubstituteEvent{Kind: SubstituteEventStop, Reason: SubstituteReasonSuperseded, Entry: s, By: "system", AtMs: at})
				evs = append(evs, faultCleared(s, at)...)
			}
		}
	}
	evs = append(evs, r.installLocked(entries, now, at)...)
	if r.coord == nil {
		// A restart: the remainder from until, downtime counted, and a
		// clock that went back across the restart expires the entry.
		evs = append(evs, t.rederiveLocked(wall, lastSeen, now, remainRestart)...)
	}
	t.syncSubLocked()
	t.mu.Unlock()
	r.subPendingN.Store(int32(len(r.subPending)))
	logSubEvents(evs)
	r.subEvents.push(evs)
}

// installLocked lays retained entries into the table, untimed (the caller
// derives their remainders). An entry whose input does not exist yet (an
// input with no initial value exists from its first read) is kept in
// subPending for applyPendingSubstitutes; one the project no longer allows
// ends as a refused-at-load expiry, with the pulse. Caller holds subMu and
// t.mu.
func (r *Runtime) installLocked(entries []retain.SubstituteRetain, now time.Duration, at int64) []SubstituteEvent {
	t := r.tags
	var evs []SubstituteEvent
	refused := false
	for _, re := range entries {
		if held, ok := t.entryLocked(re.ID); ok && sameEntry(held, re) {
			// This process holds it already, timed. An acknowledgement on
			// either copy counts: the leader since then may have taken one.
			if re.Acked && !held.Acked {
				t.markAckedLocked(re.ID)
			}
			continue
		}
		until := re.UntilMs
		if re.DeadlineMs > 0 && re.DeadlineMs < until {
			until = re.DeadlineMs // re-anchored at the save: see retain.SubstituteRetain
		}
		s := Substitution{
			ID: re.ID, Name: re.Name, Value: re.Value, By: re.By,
			StartMs: re.StartMs, UntilMs: until, GrantedMs: re.GrantedMs,
			AckOnStart: re.AckOnStart, Acked: re.Acked, RequestID: re.RequestID,
		}
		if t.addressActiveLocked(re.Name) || t.hasIDLocked(re.ID) {
			// Only without a coordinator (with one, the table was just
			// cut to the store's set): a substitute started before the
			// load, by an embedder that never called LoadRetained, is
			// the newer intent, as a replace would be, and keeps its ID.
			evs = append(evs, SubstituteEvent{Kind: SubstituteEventStop, Reason: SubstituteReasonSuperseded, Entry: s, By: "system", AtMs: at})
			continue
		}
		root, err := r.loadableLocked(re)
		if err == nil {
			if _, _, exists := t.lookupLocked(root); !exists {
				r.subPending = append(r.subPending, re)
				continue
			}
			_, _, err = t.substituteLocked(re.Name, re.Value, subEntry{Substitution: s})
		}
		if err != nil {
			slog.Warn("runtime: retained substitute not restored; it ends here and the live value is back",
				"substitute", re.Name, "id", re.ID, "error", err)
			evs = append(evs, SubstituteEvent{Kind: SubstituteEventExpire, Reason: SubstituteReasonRefusedAtLoad, Entry: s, By: "system", AtMs: at})
			refused = true
		}
	}
	if refused {
		t.armPulseLocked(now)
	}
	return evs
}

// applyPendingSubstitutes lays the retained entries that waited for their
// input, once the main read has created it: in the scan's substitute step,
// after the read and before the logic, so the first scan that has the
// input runs on its substitute. Their remainder is derived as the load
// would have (restart or takeover mode). Caller holds subMu.
func (r *Runtime) applyPendingSubstitutes() []SubstituteEvent {
	pending := r.subPending
	r.subPending = nil
	wall, now := r.wallNow(), r.mono()
	t := r.tags
	t.mu.Lock()
	evs := r.installLocked(pending, now, wall.UnixMilli())
	if len(r.subPending) < len(pending) {
		evs = append(evs, t.rederiveLocked(wall, r.subPendingLastSeen, now, r.subPendingMode)...)
		evs = append(evs, r.markUnconfirmedLocked(wall.UnixMilli())...)
	}
	t.syncSubLocked()
	t.mu.Unlock()
	r.subPendingN.Store(int32(len(r.subPending)))
	return evs
}

// pendingRestore ends a retained entry still waiting for its input, for
// Restore. Caller holds subMu.
func (r *Runtime) pendingRestore(id uint64) (Substitution, bool) {
	for i, re := range r.subPending {
		if re.ID != id {
			continue
		}
		r.subPending = append(r.subPending[:i:i], r.subPending[i+1:]...)
		r.subPendingN.Store(int32(len(r.subPending)))
		return Substitution{
			ID: re.ID, Name: re.Name, Value: re.Value, By: re.By,
			StartMs: re.StartMs, UntilMs: re.UntilMs, GrantedMs: re.GrantedMs,
			AckOnStart: re.AckOnStart, Acked: re.Acked, RequestID: re.RequestID,
		}, true
	}
	return Substitution{}, false
}

// subLoadFaulted reports whether the last retain load failed.
func (r *Runtime) subLoadFaulted() bool {
	r.tags.mu.RLock()
	defer r.tags.mu.RUnlock()
	return r.tags.subLoadFault
}

// substituteLoadFailed raises __Substitute_Fault for a retain store that
// could not be loaded: substitutes it held may be missing, and the table
// runs on as it is. Also for a retained tag whose saved value did not fit
// (noteRefusedTags): the logic runs on another value than the operator's. A project with no substitutable input has nothing to
// flag.
func (r *Runtime) substituteLoadFailed() {
	if len(r.subRoots) == 0 {
		return
	}
	r.subMu.Lock()
	defer r.subMu.Unlock()
	t := r.tags
	t.mu.Lock()
	was := t.subLoadFault
	t.subLoadFault = true
	t.syncSubLocked()
	t.mu.Unlock()
	if was {
		return
	}
	evs := []SubstituteEvent{{Kind: SubstituteEventFault, Reason: SubstituteReasonRetainLoadFailed, By: "system", AtMs: r.wallNow().UnixMilli()}}
	logSubEvents(evs)
	r.subEvents.push(evs)
}

// loadableLocked reports whether a retained entry may run here (its root
// is a substitutable input), and its root. The value's type check is substituteLocked's.
// Caller holds t.mu.
func (r *Runtime) loadableLocked(re retain.SubstituteRetain) (string, error) {
	root, _ := ir.SplitAddress(re.Name)
	if _, key, whole := r.tags.lookupLocked(re.Name); whole {
		root = key
	}
	if !r.substitutableAt(re.Name, root) {
		return root, fmt.Errorf("%s is no longer a driver-bound input or a member an instance reads from a device", re.Name)
	}
	if !r.substitutable(root) {
		return root, fmt.Errorf("%s is no longer substitutable (no substitutes: rule names it)", root)
	}
	return root, nil
}

// sameEntry reports whether an active entry and a retained one are the
// same substitute: the same ID, address and start.
func sameEntry(s Substitution, re retain.SubstituteRetain) bool {
	return s.ID == re.ID && s.StartMs == re.StartMs && ir.SameName(s.Name, re.Name)
}

// entryLocked is the active entry with this ID. Caller holds t.mu.
func (t *Tags) entryLocked(id uint64) (Substitution, bool) {
	for _, ss := range t.subs {
		for i := range ss.entries {
			if ss.entries[i].ID == id {
				return ss.entries[i].Substitution, true
			}
		}
	}
	return Substitution{}, false
}

// markAckedLocked records an acknowledgement of the entry id. Caller holds
// t.mu and calls syncSubLocked after.
func (t *Tags) markAckedLocked(id uint64) {
	for _, ss := range t.subs {
		for i := range ss.entries {
			if ss.entries[i].ID == id {
				ss.entries[i].Acked = true
				t.subRev.Add(1)
			}
		}
	}
}

// hasIDLocked reports whether an entry with this ID is active. Caller
// holds t.mu.
func (t *Tags) hasIDLocked(id uint64) bool {
	for _, ss := range t.subs {
		for i := range ss.entries {
			if ss.entries[i].ID == id {
				return true
			}
		}
	}
	return false
}

// addressActiveLocked reports whether an entry holds exactly this
// address. Caller holds t.mu.
func (t *Tags) addressActiveLocked(name string) bool {
	for _, ss := range t.subs {
		for i := range ss.entries {
			if ir.SameName(ss.entries[i].Name, name) {
				return true
			}
		}
	}
	return false
}
