package runtime

import (
	"fmt"

	"github.com/joyautomation/nautilus/lang/ir"
)

// Global block instances: a state tag holding a function-block instance
// (lang/st/globalinst.go has the language rules).
//
// The store holds the instance live, one per tag, and copies every write
// into it in place (instance_store.go): every reader outside the store
// gets a copy, a scan view its own one refreshed only when the tag moved.
// One program calls the instance (checkBindings). That program steps a
// private WORKING instance, never the stored one:
//
//   - snapshot: the first time, and whenever the tag's generation is not
//     the one this program last saw or published, the working instance is
//     brought up to date from the store. If only inputs differ (another
//     program, an operator or a client wrote them), the stored inputs are
//     taken in. If anything else differs, something replaced the whole
//     instance (a retain restore, a takeover, an online edit of the
//     block), and the working instance becomes a copy of it.
//   - the scan steps the working instance and reads and writes its members
//     like a local instance's.
//   - commit: if the working instance differs from what the store held at
//     the snapshot, it is copied into the stored one, unless something
//     replaced the whole instance under the scan (then that stands). An
//     input the caller left alone this scan takes the store's value at
//     commit, so an input written by another task mid-scan survives; one
//     the caller assigned (at its call or directly) is the caller's.
//
// Readers in other tasks therefore see the instance whole, as of the
// caller's last commit, exactly as they see any other tag. The cost is a
// copy of the instance on each scan that changed it, into storage the
// store and each reading view keep, so no allocation; a scan that changed
// nothing copies nothing.

// ownedInst is the calling program's side of one global instance.
type ownedInst struct {
	def  *ir.FBDef
	work *ir.FBInstance
	// pub is a copy of what the store held when the working instance was
	// last brought up to date with it or published, and pubGen the tag's
	// generation then: a later generation is someone else's write.
	pub    *ir.FBInstance
	pubGen uint64
	// in holds the working instance's input slots as the snapshot left
	// them, to tell an input the caller assigned this scan from one it
	// left alone.
	in []ir.Value
}

// setCalls tells the view which global instances its program calls, with
// each one's block as the program compiled it. A changed set (an online
// edit) starts over: the next snapshot re-seeds each working instance from
// the store, which holds everything the old one published.
func (v *scanView) setCalls(names []string, defs map[string]*ir.FBDef) {
	v.calls = v.calls[:0]
	for k := range v.owned {
		delete(v.owned, k)
	}
	for _, n := range names {
		if def := defs[n]; def != nil {
			v.calls = append(v.calls, ownedCall{name: n, def: def})
		}
	}
}

type ownedCall struct {
	name string
	def  *ir.FBDef
}

// snapshotOwned brings each called instance's working copy up to date
// with the store and puts it in the view. The caller holds store.mu
// (read).
func (v *scanView) snapshotOwned() {
	for _, c := range v.calls {
		key := v.storeKeyLocked(c.name)
		tv, ok := v.store.vals[key]
		if !ok || !tv.isInst() {
			continue
		}
		o := v.owned[key]
		switch {
		case o == nil:
			o = &ownedInst{def: c.def}
			v.owned[key] = o
			delete(v.insts, key) // read as another's before the calls were known
			o.reseedLocked(tv)
		case o.pubGen != tv.gen && !mutRuntime("instance_change_by_pointer"):
			if o.onlyInputsMovedLocked(tv) {
				o.takeInputsLocked(tv)
			} else {
				o.reseedLocked(tv)
			}
		}
		o.in = append(o.in[:0], o.work.Slots[:len(c.def.Inputs)]...)
		v.vals[key] = ir.Value{Kind: ir.TypeFB, FB: o.work}
	}
}

// onlyInputsDiffer reports whether b is a as far as every slot but the
// inputs goes: what a write by a non-caller (which writes inputs only)
// leaves behind.
func onlyInputsDiffer(def *ir.FBDef, a, b ir.Value) bool {
	if a.FB == nil || b.FB == nil || len(a.FB.Slots) != len(b.FB.Slots) ||
		!ir.SameName(a.FB.Def.Name, b.FB.Def.Name) || len(a.FB.Slots) < len(def.Inputs) {
		return false
	}
	for i := len(def.Inputs); i < len(a.FB.Slots); i++ {
		if !sameValueAs(&a.FB.Slots[i], &b.FB.Slots[i], true) {
			return false
		}
	}
	return true
}

// writeOwned lands an assignment to a member of a called instance in the
// working instance itself: val is the VM's copy of the whole instance with
// the member changed. ok is false when name is not a called instance.
func (v *scanView) writeOwned(name string, val ir.Value) bool {
	o := v.owned[name]
	if o == nil {
		return false
	}
	if val.Kind == ir.TypeFB && val.FB != nil && val.FB != o.work && len(val.FB.Slots) == len(o.work.Slots) {
		// A shallow copy, and safe: val is always the VM's private
		// CloneValue of the instance (writeGlobalChain and the in-out
		// copy-back clone it; a whole-instance assignment is refused by
		// the lowerer, noWholeInstance), so no slot here is shared with
		// the store or with another program.
		copy(o.work.Slots, val.FB.Slots)
	}
	v.vals[name] = ir.Value{Kind: ir.TypeFB, FB: o.work}
	return true
}

// commitOwned copies each called instance that changed this scan into the
// store. The caller holds store.mu (write).
func (v *scanView) commitOwned() {
	for key, o := range v.owned {
		cur, k, ok := v.store.lookupLocked(key)
		if !ok || !cur.isInst() {
			continue
		}
		work, pub := ir.Value{Kind: ir.TypeFB, FB: o.work}, ir.Value{Kind: ir.TypeFB, FB: o.pub}
		if sameValueAs(&work, &pub, true) {
			continue // nothing the caller did changed it
		}
		moved := cur.gen != o.pubGen && !mutRuntime("instance_change_by_pointer")
		only := moved && o.onlyInputsMovedLocked(cur)
		if moved && !only && !mutRuntime("commit_over_replaced_instance") {
			// Replaced whole under this scan (a takeover's reset or
			// install, a retain restore, in another task's gate): that
			// value stands, and this scan's step of the old one is
			// dropped. The next snapshot re-seeds from it.
			continue
		}
		if only {
			// Written underneath this scan: an input the caller left
			// alone keeps the newer value, in the working instance too:
			// what is published is what the caller steps next.
			o.keepTheirInputsLocked(cur)
		}
		v.store.writeLocked(k, work)
		o.publishedLocked(cur)
	}
}

// instanceSwapCheck is the global instance rules for a Rollback, which
// puts the program it kept back as it was: it may not bring back a call
// another program has taken over since, nor bind a stored instance as a
// block laid out otherwise than the one it holds now (an edit since
// restarted it as the edited block, swapgroup.go). An edit, a group of
// one or of many, is checked by checkGroup instead.
func (r *Runtime) instanceSwapCheck(self *Program) func(next *ir.Program) error {
	return func(next *ir.Program) error {
		for name := range next.GlobalInstanceCalls {
			for _, np := range r.namedPrograms() {
				if np.prog == self {
					continue
				}
				for _, c := range np.prog.InstanceCalls() {
					if ir.SameName(c, name) {
						return fmt.Errorf("global block instance %s is called by program %s (task %s) now; a global instance has one caller — "+
							"roll back task %s first, or activate the previous commit, which moves the call back in one step", name, np.prog.POU(), np.name, np.name)
					}
				}
			}
		}
		for name, t := range next.GlobalsDeep() {
			if t == nil || t.Kind != ir.TypeFB || t.FB == nil {
				continue
			}
			v, err := r.tags.ReadGlobal(name)
			if err != nil || v.Kind != ir.TypeFB || v.FB == nil {
				continue
			}
			if !ir.SameBlockLayout(t.FB, v.FB.Def) {
				return fmt.Errorf("the edit changed block %s, which the global instance %s holds, and restarted the instance as the edited block; "+
					"a rollback does not change it back — download the previous source (or activate the previous commit) instead, which restarts it again",
					t.FB.Name, name)
			}
		}
		return nil
	}
}
