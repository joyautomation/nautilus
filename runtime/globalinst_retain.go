package runtime

import (
	"errors"
	"fmt"
	"slices"

	"github.com/joyautomation/nautilus/lang/ir"
)

// A global block instance across a restart and a takeover keeps what a
// local instance keeps (#1661):
//
//   - a cold takeover (a start included) resets it to its declaration, as
//     it resets every program's frame: a timer, a counter and an edge
//     start over. Without this a controller that led before would go on
//     from its own last leadership's instance, a TON from a start time an
//     outage ago.
//   - retained (retain: or VAR_GLOBAL RETAIN), it is then restored as a
//     VAR RETAIN local instance is (retainLocal/restoreLocal): every
//     variable by name, the hidden edge memory too; a block that keeps time
//     against the clock (TON, TOF, TP, PID) is not kept and starts over. A
//     variable the block no longer has is dropped; a new or retyped one
//     keeps its declaration's value (its initializer included).
//   - a hot takeover carries it in the image instead (hot_install.go); one
//     the image does not hold is reset and restored as on a cold one.

// seedInstances is New's: each global instance as seeded, kept to reset to.
func (r *Runtime) seedInstances() {
	for _, name := range r.GlobalInstances() {
		v, err := r.tags.ReadGlobal(name)
		if err != nil || v.Kind != ir.TypeFB || v.FB == nil {
			continue
		}
		if r.instSeeds == nil {
			r.instSeeds = map[string]ir.Value{}
		}
		r.instSeeds[name] = ir.CloneValue(v)
	}
}

// isInstance reports whether name is a global instance (any case).
func (r *Runtime) isInstance(name string) (string, bool) {
	r.tags.mu.RLock()
	defer r.tags.mu.RUnlock()
	for n := range r.instSeeds {
		if ir.SameName(n, name) {
			return n, true
		}
	}
	return "", false
}

// retainedInstance is a retained global instance's saved form, and whether
// it has one (a clock block has none).
func retainedInstance(v ir.Value) (any, bool) {
	if v.Kind != ir.TypeFB {
		return nil, false
	}
	return retainLocal(v, nil)
}

// resetInstances writes each global instance back to its seed: a cold
// takeover's, beside the frames' reset. Each write is a fresh copy, so the
// calling program's working instance re-seeds from it (snapshotOwned).
func (r *Runtime) resetInstances() {
	if mutRuntime("cold_global_instance_kept") {
		return
	}
	r.resetInstancesExcept(func(string) bool { return false })
}

// resetMissingInstances is a hot takeover's: each global instance the
// image did not hold (have says which it did) is reset to its seed, and a
// retained one then restored. It returns a line per instance for the
// takeover report, sorted.
func (r *Runtime) resetMissingInstances(have func(name string) bool) []string {
	var lines []string
	for _, name := range r.instanceNames() {
		if have(name) {
			continue
		}
		what := "reset to its declaration"
		if _, ok := r.pendingInsts[name]; ok {
			what = "reset and restored from retain"
		}
		lines = append(lines, name+" "+what+": the image held no copy of it (it gained a caller while the image was taken)")
	}
	slices.Sort(lines)
	r.resetInstancesExcept(have)
	if err := r.restoreInstances(); err != nil {
		r.noteRetainError(err)
	}
	return lines
}

// resetInstancesExcept is resetInstances, leaving out each instance keep
// says to keep, and the retained value pending for it with it: a hot
// takeover's, for the instances its image carried.
func (r *Runtime) resetInstancesExcept(keep func(name string) bool) {
	for _, name := range r.instanceNames() {
		if keep(name) {
			delete(r.pendingInsts, name)
			continue
		}
		// The seed is read and written in one hold: a group swap may
		// replace it (swapgroup.go), and the store must never get the
		// seed of a layout no program binds any more.
		r.tags.mu.Lock()
		if _, key, ok := r.tags.lookupLocked(name); ok {
			r.tags.writeLocked(key, ir.CloneValue(r.instSeeds[name]))
		}
		r.tags.mu.Unlock()
	}
}

// instanceNames is the global instances' tag names, sorted.
func (r *Runtime) instanceNames() []string {
	r.tags.mu.RLock()
	defer r.tags.mu.RUnlock()
	out := make([]string, 0, len(r.instSeeds))
	for n := range r.instSeeds {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

// restoreInstances writes the retained instances loadRetained held back
// over their seeds, after resetInstances.
func (r *Runtime) restoreInstances() error {
	pending := r.pendingInsts
	r.pendingInsts = nil
	errs := r.restoreInstancesFrom(pending)
	r.warnRefused("tag", "", errs)
	if errs = counted(errs); len(errs) == 0 {
		return nil
	}
	return fmt.Errorf("retained global instances: %w", errors.Join(errs...))
}

// restoreInstancesFrom writes each retained instance in pending over its
// seed. LoadRetained runs it as soon as it has read the store, so the API
// shows a retained instance before the first scan, and keeps pending for
// the takeover, which resets and restores again.
func (r *Runtime) restoreInstancesFrom(pending map[string]any) []error {
	var errs []error
	type goneMember struct {
		path  string
		saved any
	}
	var gone []goneMember
	defer func() {
		for _, g := range gone {
			r.noteRefused(RetainRefused{Kind: RetainRefusedGone, Tag: g.path}, g.saved, nil)
		}
	}()
	for name, raw := range pending {
		// Over the seed as it is now, in the hold that writes it (see
		// resetInstancesExcept).
		r.tags.mu.Lock()
		seed, ok := r.instSeeds[name]
		if !ok {
			r.tags.mu.Unlock()
			continue
		}
		nv, err := restoreLocal(ir.CloneValue(seed), nil, raw, "tag "+name)
		errs = append(errs, err...)
		goneMembers(seed, nil, raw, name, true, func(path string, saved any) {
			gone = append(gone, goneMember{path, saved})
		})
		if _, key, ok := r.tags.lookupLocked(name); ok {
			r.tags.writeLocked(key, nv)
		}
		r.tags.mu.Unlock()
	}
	return errs
}
