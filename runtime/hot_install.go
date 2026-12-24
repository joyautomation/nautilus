//go:build !js

package runtime

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/retain"
)

// The hot install (hot.go): only a controller's build has it. The
// playground's wasm runs no pair (hot_js.go).

// hotTakeover decides a pair's takeover and, when it goes hot, installs
// the candidate: by value into fresh frames of the programs running now,
// timers moved to this clock, host handles forgotten, FIRST_SCAN FALSE
// (the state goes on); then its tags over the retain load. It reports either
// way. why is the flush's reason when it handed over no candidate, had
// whether the standby held an image all the same (a failed or late
// flush): a refused image is warned of, a plain start is not. Called
// by takeover under leadMu, after the retain load, before any frame
// reset: false means takeover resets them (cold).
func (r *Runtime) hotTakeover(h *HotImage, why string, had bool) bool {
	rep := TakeoverReport{At: time.Now(), ImageAge: -1, OldestFrameAge: -1, Term: r.strm.doneTerm}
	rep.RetainFromSelf = r.strm.selfLoaded && !mutRuntime("self_load_unreported")
	if t, ok := r.coord.(Termed); ok && rep.Term == 0 {
		rep.Term = t.Term()
	}
	nohb := r.handBackWhy() // the edge's: why its lead was not handed back
	defer func() {
		if !rep.Hot {
			rep.NoHandBack = nohb
		}
		r.strm.pending = &rep // noted once takeover() is done (reportTakeover)
	}()
	cold := func(reason string) bool {
		rep.Reason = reason
		slog.Warn("runtime: cold takeover: frames reset, timers and counters start over", "reason", reason)
		return false
	}
	if h == nil {
		if why != "" {
			rep.Image = had
			return cold(why)
		}
		rep.Reason = hotColdOf(nil, "")
		slog.Info("runtime: cold takeover with no state image")
		return false
	}
	rep.Image, rep.ImageAge = true, h.electionAge()
	if c := hotColdOf(h, why); c != "" {
		return cold(c)
	}
	// This controller's own store could not be read (#710 S2 Q3): a hot
	// takeover's retained values come from the image, which is the newer
	// state. Only a hot one's (naut-lead): every check is made first, on
	// the source the image's retain would run, and a takeover that fails
	// one is the plain cold one, on initial values and held, with nothing
	// of the image's.
	if r.strm.loadFailed.Load() && h.Retain != nil {
		var lead retain.State
		if err := json.Unmarshal(h.Retain, &lead); err != nil {
			return cold("the image's retain section: " + err.Error())
		}
		if !mutRuntime("hot_retain_before_checks") {
			if bad := r.hotPrecheck(h, lead); bad != "" {
				return cold(bad)
			}
		}
		if err := r.applyRetainedCarried(retain.Carry(retain.State{}, lead)); err != nil {
			r.noteRetainError(err)
		}
		r.strm.loadFailed.Store(false)
		if !mutRuntime("retain_memory_only_forgotten") {
			r.strm.memOnly.Store(true)
		}
		rep.RetainFromImage = true
		slog.Error("runtime: this controller's retain store could not be read: its retained values are the state image's, held only in memory until a save succeeds")
	}
	progs := r.namedPrograms()
	for _, np := range progs {
		np.prog.mu.Lock()
	}
	if rep.RetainFromImage {
		// Checked already, on the source the image's retain runs (above);
		// a check that fails only now (its online edit did not swap in) is
		// cold, with the image's values in memory and said so.
		defer func() {
			if !rep.Hot {
				slog.Error("runtime: a takeover that loaded the state image's retained values went cold after all: they stay, only in memory")
			}
		}()
	}
	unlock := func() {
		for _, np := range progs {
			np.prog.mu.Unlock()
		}
	}
	if len(h.tasks) != len(progs) && !mutRuntime("hot_partial_tasks") {
		unlock()
		return cold(fmt.Sprintf("the image has %d tasks, this controller runs %d", len(h.tasks), len(progs)))
	}
	frames := make([]*ir.Frame, len(progs))
	now := r.now(time.Now())
	since := now.Sub(h.arrived).Milliseconds()
	if mutRuntime("hot_age_not_elapsed") {
		since = 0
	}
	nowMs := r.tags.NowMs()
	for i, np := range progs {
		p := np.prog
		t, ok := h.tasks[np.name]
		var bad string
		switch {
		case !ok:
			bad = "the image has no frame of task " + np.name
		case p.prog.Layout() != t.layout:
			bad = "task " + np.name + " runs a program of another layout than the image's"
		case sourceHash(p.source) != t.source && !mutRuntime("hot_source_unchecked"):
			bad = "task " + np.name + " runs another source than the image's (an online edit not streamed yet?)"
		}
		if bad == "" {
			f := ir.NewFrame(p.prog)
			if err := ir.ApplyLeaves(f, t.leaves); err != nil {
				bad = fmt.Sprintf("task %s: %v", np.name, err)
			} else {
				// The image's leader time, carried to now on this clock:
				// the time since it arrived (age at the election plus the
				// inputs wait) counts as elapsed (design §4.2 step 4). One
				// leader reference for every task, the image's latest: a
				// task that copied its frame earlier ran on until then on
				// the leader (a fast task beside a slow one), and that
				// gap counts as elapsed too (Fable, #1342).
				ref := h.refMs
				if mutRuntime("hot_rebase_per_task") || ref == 0 {
					ref = t.nowMs
				}
				if age := time.Duration(ref-t.nowMs+since) * time.Millisecond; age > rep.OldestFrameAge {
					rep.OldestFrameAge = age
				}
				if !mutRuntime("hot_timer_not_rebased") {
					ir.RebaseFrame(f, nowMs-(ref+since))
				}
				if !mutRuntime("hot_ticket_carried") {
					ir.ForgetHost(f)
				}
				frames[i] = f
			}
		}
		if bad != "" && !mutRuntime("hot_partial_tasks") {
			unlock()
			return cold(bad)
		}
	}
	for i, np := range progs {
		p := np.prog
		if frames[i] == nil {
			continue // only under hot_partial_tasks: this one keeps its frame
		}
		p.frame = frames[i]
		// The old leader's state goes on: this is no start, so the next
		// scan's FIRST_SCAN() is FALSE, also on a standby that never led
		// (#710 (b)); HOT_TAKEOVER() says what happened.
		p.ran = !mutRuntime("hot_first_scan_true")
		// A frame copy made before the install is of the old frame: never
		// this leadership's to send (as ResetFrame).
		p.dropCopies()
		p.img.mu.Lock()
		p.img.ready = false
		p.img.mu.Unlock()
	}
	unlock()
	// The frames carry their VAR RETAIN locals by value.
	r.pendingLocals = nil
	// The image's tags go in after the retain load, so they win over it:
	// they are as of the image, the retain file at best as of the same.
	if h.tags != nil && !mutRuntime("hot_globals_not_carried") {
		cs := r.carried
		for i, ok := range h.tags.have {
			if !ok {
				continue
			}
			v := h.tags.vals[i]
			if v.Kind == ir.TypeFB {
				// A global block instance goes on as a local one does:
				// its clock slots moved to this clock by the frames' one
				// leader reference, and no ticket of the old host's.
				v = ir.CloneValue(v)
				ref := h.refMs
				if ref == 0 {
					ref = h.tags.at[i]
				}
				f := &ir.Frame{Slots: []ir.Value{v}}
				if !mutRuntime("hot_global_instance_not_rebased") {
					ir.RebaseFrame(f, nowMs-(ref+since))
				}
				if !mutRuntime("hot_global_instance_ticket_carried") {
					ir.ForgetHost(f)
				}
				v = f.Slots[0]
			}
			r.tags.installCarried(cs.keys[i], v)
		}
	}
	// A global instance the image does not hold (nothing carried it this
	// image) is never this controller's own: it goes back to its
	// declaration and, retained, to its retained value, as on a cold
	// takeover. The image's are as of the image, the retain file's at best
	// as of the same.
	if !mutRuntime("hot_missing_instance_kept") {
		rep.InstancesReset = r.resetMissingInstances(func(name string) bool {
			if h.tags == nil || r.carried == nil {
				return false
			}
			i, ok := r.carried.index[ir.NameKey(name)]
			return ok && h.tags.have[i]
		})
		if mutRuntime("hot_instance_reset_unreported") {
			rep.InstancesReset = nil
		}
		for _, l := range rep.InstancesReset {
			slog.Warn("runtime: hot takeover: a global block instance did not go on: " + l)
		}
	}
	r.pendingInsts = nil
	r.keepInstalled()
	rep.Hot = true
	slog.Info("runtime: hot takeover: the old leader's frames and tags go on from its newest image",
		"term", h.Term, "seq", h.Seq, "age", h.Age.Round(time.Millisecond), "since_arrival", time.Duration(since)*time.Millisecond)
	return true
}

// hotPrecheck is the hot checks before a takeover over an unreadable own
// store loads the image's retain section (lead): the image has every task
// this controller runs, and each runs the image's source once lead's
// online edits are applied as loadRetained would apply them (an edit
// made on this build swaps in; the shadow's layout check covers the
// layout of what ran the image). "" when all pass, else why not. Called
// before any program lock is taken.
func (r *Runtime) hotPrecheck(h *HotImage, lead retain.State) string {
	progs := r.namedPrograms()
	if len(h.tasks) != len(progs) {
		return fmt.Sprintf("the image has %d tasks, this controller runs %d", len(h.tasks), len(progs))
	}
	replay := map[string]string{}
	for _, np := range progs {
		t, ok := h.tasks[np.name]
		if !ok {
			return "the image has no frame of task " + np.name
		}
		// What will run once the retain load is done, as applyRetained
		// decides it: an edit made on this build swaps in, unless the
		// build already holds it or this process already runs it.
		run, build := np.prog.Hash(), np.prog.BootHash()
		src, edited := lead.Programs[np.name]
		swaps := edited && lead.ProgramBases[np.name] == build && sourceHash(src) != build && sourceHash(src) != run
		if swaps {
			run = sourceHash(src)
			replay[np.name] = src
		}
		if run != t.source && !mutRuntime("hot_source_unchecked") {
			return "task " + np.name + " runs another source than the image's (an online edit not streamed yet?)"
		}
		if !swaps && np.prog.layout() != t.layout {
			return "task " + np.name + " runs a program of another layout than the image's"
		}
		if swaps {
			// It must compile here to the image's layout, or the swap
			// (or the install after it) would fail once the image's
			// values are in.
			layout, err := np.prog.layoutOf(src)
			switch {
			case err != nil:
				return "task " + np.name + ": the image's online edit does not compile here: " + err.Error()
			case layout != t.layout:
				return "task " + np.name + ": the image's online edit compiles here to another layout than the image's"
			}
		}
	}
	// The edits go in as one group, as loadRetained will put them in: it
	// must take them all (a call moved between two of them included).
	if len(replay) > 0 && !mutRuntime("hot_replay_unchecked") {
		// A switchover of an earlier leadership may still be marked here
		// (a hand-back's check runs before the takeover ends it): the
		// replay itself runs after, so it is no reason to refuse.
		if _, err := r.swapGroupAs(replay, false, true, true); err != nil && !errors.Is(err, ErrSwitching) {
			return "the image's online edits do not go in here together: " + err.Error()
		}
	}
	return ""
}

// layout is the running program's layout.
func (p *Program) layout() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.prog.Layout()
}

// layoutOf is the layout src compiles to in this program's context.
func (p *Program) layoutOf(src string) (string, error) {
	p.mu.Lock()
	opts := p.opts
	p.mu.Unlock()
	prog, err := lowerSource(src, opts)
	if err != nil {
		return "", err
	}
	// The edit's expressions must compile too, or the swap after the
	// image's values are in would fail.
	if _, err := p.compileExprs(src, opts); err != nil {
		return "", err
	}
	return prog.Layout(), nil
}
