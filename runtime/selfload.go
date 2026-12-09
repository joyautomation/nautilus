//go:build !js

package runtime

import (
	"encoding/json"
	"log/slog"

	"github.com/joyautomation/nautilus/retain"
)

// A quorum box's own re-takeover (#1801).
//
// A pair member that loses its lease and wins it back in a new term, the
// peer having led nothing it saw, used to take over by loading its own
// retain file: its last save, up to a saver period (and the lapse) old. A
// write it had acknowledged since, and the program's own retained progress
// since, were lost.
//
// A pair member's retain file has one writer: this process's saver, which
// makes both its saves as leader and its carries of the peer's images
// (stream.go). So the runtime knows, in memory, whether the file still
// holds exactly its own last save: ownSaved, set by a save that succeeded,
// cleared by any carry, any failed save and any load of the store that is
// not a self-load. With it set, nobody wrote the file since this process
// saved it, so the file holds nothing newer than this process's memory,
// and a takeover goes on from memory instead: it applies what a save of
// memory followed by a load would give (retainState encoded and decoded,
// without the substitute starts still being saved), through the same
// applyRetained as a store load. Everything else in the takeover is
// unchanged.
//
// Only a pair member's own file (a takeover flush registered, a "file"
// store): a k8s Lease's ConfigMap is shared, and the store can stay
// unchanged while another replica led (soleWriterStore). Not after a
// restart either: the flag is this process's, so a new process loads the
// store. Not when this edge could not read the store: that takeover is the
// cold one it was.

// selfMarshal and selfUnmarshal encode and decode a self-load's state; a
// test makes one fail.
var (
	selfMarshal   = json.Marshal
	selfUnmarshal = json.Unmarshal
)

// selfLoadHook, when set, sees the state a self-load applies (a test's).
var selfLoadHook func(retain.State)

// soleWriterStore reports whether this runtime's saver is its retain
// store's only writer: a pair member's own file. A runtime with no
// takeover flush (a k8s Lease's replica, a lone controller) or another
// store (a ConfigMap, shared) is not.
func (r *Runtime) soleWriterStore() bool {
	if mutRuntime("self_load_any_store") {
		return r.retainStore != nil
	}
	return r.strm.flush.Load() != nil && r.retainStore != nil && r.retainStore.Kind() == "file"
}

// ownSaveLanded is a save of the store that succeeded, made by a saver
// that passed its guard leading in term, with the stream mark it wrote:
// the store holds this process's own save. The mark is recorded always
// (it is what the file holds now). The flag is set only while this
// runtime still leads in term (Fable N1): a save in flight across a
// takeover that loaded the store holds a memory that takeover replaced,
// older than memory now, so it is not this process's own last save. Left
// as it is then: a takeover in between that went on from memory kept the
// flag, and memory is newer than the save. Not while an edge waits for
// its flush either: that edge holds leadMu, and its carry runs in this
// saver goroutine (saveRetainedErr's own check); a takeover is under way,
// and it decides the flag.
func (r *Runtime) ownSaveLanded(term uint64, mark *retain.StreamPos) {
	if mark != nil {
		m := *mark
		mark = &m
	}
	r.strm.ownMark.Store(mark)
	if mutRuntime("own_saved_after_lapse") {
		r.strm.ownSaved.Store(r.soleWriterStore())
		return
	}
	if r.flushWait.Load() {
		return
	}
	r.leadMu.Lock()
	defer r.leadMu.Unlock()
	if r.leading && r.ledTerm == term {
		r.strm.ownSaved.Store(r.soleWriterStore())
	}
}

// sameMark reports whether two stream marks are the same position: a
// pair leader's own save writes {Term} alone, a carry {Term, Seq, At}.
func sameMark(a, b *retain.StreamPos) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Term == b.Term && a.Seq == b.Seq && a.At.Equal(b.At)
}

// ownSavedFailed is a save of the store that failed: what the store holds
// is not known now, so a later takeover loads it.
func (r *Runtime) ownSavedFailed() {
	if !mutRuntime("own_saved_kept_on_failure") {
		r.strm.ownSaved.Store(false)
	}
}

// loadTakeover is a takeover's load of the retained state: from memory on
// a pair member's own re-takeover (selfState), else the store as the edge
// read it (loadStore). Under leadMu.
func (r *Runtime) loadTakeover() error {
	r.strm.selfLoaded = false
	st, err := r.loadStore()
	if err != nil {
		return r.loadRetainedFailed(err)
	}
	if self, ok := r.selfState(st); ok {
		if hook := selfLoadHook; hook != nil {
			hook(self)
		}
		r.strm.selfLoaded = true
		if !mutRuntime("self_load_unreported") {
			// The values the takeover goes on from are memory's, newer than
			// the file: only in memory until the saver's next write. A
			// pair's save marks the file with the term it leads in
			// (st.Stream), new since this takeover, so that write is the
			// saver's next pass: nudged below, not left to its tick.
			r.strm.memOnly.Store(true)
		}
		if !mutRuntime("self_load_no_kick") {
			r.kickSaver()
		}
		slog.Info("runtime: took over from this controller's own memory: its retain file holds its own last save, written by nothing since, so writes acknowledged after that save are kept")
		if mutRuntime("self_load_bare_skip") {
			return nil // memory left as it is: the frame reset drops VAR RETAIN
		}
		return r.applyRetained(self)
	}
	r.strm.ownSaved.Store(false) // memory is the store's now
	return r.applyRetained(st)
}

// selfState is the state a self-load applies, and whether this takeover
// self-loads: a pair member's own file (soleWriterStore), which holds this
// process's own last save and nothing since (ownSaved), read at this edge
// (read, the edge's own read of the store). The state is memory's,
// encoded and decoded as a save and a load would, without the substitute
// starts still being saved (they are not in the table; a start refused
// after its save stays refused, #1800). Its I/O configuration is the
// edge's read's, which the edge has re-applied (ioReady). An encode or
// decode that fails falls back to the store. Under leadMu.
func (r *Runtime) selfState(read retain.State) (retain.State, bool) {
	// loadFailed: a read of the store failed since the last takeover
	// (StreamPosition, a hand-back's read, the edge's I/O read retried):
	// an unreadable file stays the cold start it was (a follow-up).
	failed := r.strm.loadFailed.Load() && !mutRuntime("self_load_ignores_load_failed")
	if mutRuntime("self_load_never") || !r.soleWriterStore() || !r.strm.ownSaved.Load() || failed {
		return retain.State{}, false
	}
	// The edge's read must carry this process's own last save's mark
	// (Fable N4): a leader's save writes {Term} alone, a carry {Term, Seq,
	// At}. The flag already says nothing else wrote the file; a file that
	// says otherwise is loaded, not overridden.
	if own := r.strm.ownMark.Load(); !sameMark(read.Stream, own) && !mutRuntime("self_load_ignores_mark") {
		slog.Info("runtime: this controller's retain file does not carry its own last save's stream mark; loading it rather than going on from memory", "file", read.Stream, "own", own)
		return retain.State{}, false
	}
	if mutRuntime("self_load_rereads_store") {
		if st, err := r.retainStore.Load(); err == nil {
			read = st
		}
	}
	st := r.retainStateFor(mutRuntime("self_snapshot_keeps_pending"))
	st.IO = read.IO
	enc, err := selfMarshal(st)
	if err != nil {
		slog.Warn("runtime: this controller's own memory could not be encoded for its takeover; loading its retain file instead", "error", err)
		return retain.State{}, false
	}
	var out retain.State
	if err := selfUnmarshal(enc, &out); err != nil {
		slog.Warn("runtime: this controller's own memory could not be decoded for its takeover; loading its retain file instead", "error", err)
		return retain.State{}, false
	}
	return out, true
}
