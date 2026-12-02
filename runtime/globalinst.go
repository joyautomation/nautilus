package runtime

import (
	"fmt"

	"github.com/joyautomation/nautilus/lang/ir"
)

// Global block instances: a state tag holding a function-block instance
// (lang/st/globalinst.go has the language rules).
//
// The store holds the instance as it holds any tag: an immutable value
// that every scan view, the server and the publishers read without a
// copy. One program calls the instance (checkBindings). That program
// steps a private WORKING instance, never the stored one:
//
//   - snapshot: the first time, and whenever the stored instance is not
//     the one this program last published, the working instance is
//     brought up to date from the store. If only inputs differ (another
//     program, an operator or a client wrote them), the stored inputs are
//     taken in. If anything else differs, something replaced the whole
//     instance (a retain restore, a takeover, an online edit of the
//     block), and the working instance becomes a copy of it.
//   - the scan steps the working instance and reads and writes its members
//     like a local instance's.
//   - commit: if the working instance differs from what the store held at
//     the snapshot, a deep copy of it is published, unless something
//     replaced the whole instance under the scan (then that stands). An input the caller
//     left alone this scan takes the store's value at commit, so an input
//     written by another task mid-scan survives; one the caller assigned
//     (at its call or directly) is the caller's.
//
// Readers in other tasks therefore see the instance whole, as of the
// caller's last commit, exactly as they see any other tag. The cost is a
// deep copy of the instance on each scan that changed it; a scan that
// changed nothing publishes nothing.

// ownedInst is the calling program's side of one global instance.
type ownedInst struct {
	def  *ir.FBDef
	work *ir.FBInstance
	// pub is the stored value the working instance was last brought up to
	// date with, or published as. Its pointer tells whether anyone else
	// has written the tag since.
	pub ir.Value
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
		if !ok || tv.v.Kind != ir.TypeFB || tv.v.FB == nil {
			continue
		}
		sv := tv.v
		o := v.owned[key]
		switch {
		case o == nil:
			o = &ownedInst{def: c.def}
			v.owned[key] = o
			o.reseed(sv)
		case o.pub.FB != sv.FB:
			if onlyInputsDiffer(c.def, o.pub, sv) {
				for i := range c.def.Inputs {
					o.work.Slots[i] = ir.CloneValue(sv.FB.Slots[i])
				}
				o.pub = sv
			} else {
				o.reseed(sv)
			}
		}
		o.in = append(o.in[:0], o.work.Slots[:len(c.def.Inputs)]...)
		v.vals[key] = ir.Value{Kind: ir.TypeFB, FB: o.work}
	}
}

// reseed makes the working instance a copy of the stored one: adopted
// under the program's block when the two are laid out alike, else a fresh
// instance of it (the block was edited and the store not yet migrated).
func (o *ownedInst) reseed(sv ir.Value) {
	if v, ok := ir.AdoptInstance(o.def, sv); ok {
		o.work = v.FB
	} else {
		o.work = ir.NewFBInstance(o.def)
	}
	o.pub = sv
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

// commitOwned publishes each called instance that changed this scan. The
// caller holds store.mu (write).
func (v *scanView) commitOwned() {
	for key, o := range v.owned {
		cur, k, ok := v.store.lookupLocked(key)
		if !ok || cur.v.Kind != ir.TypeFB || cur.v.FB == nil {
			continue
		}
		work := ir.Value{Kind: ir.TypeFB, FB: o.work}
		if sameValueAs(&work, &o.pub, true) {
			continue // nothing the caller did changed it
		}
		if cur.v.FB != o.pub.FB && !onlyInputsDiffer(o.def, o.pub, cur.v) && !mutRuntime("commit_over_replaced_instance") {
			// Replaced whole under this scan (a takeover's reset or
			// install, a retain restore, in another task's gate): that
			// value stands, and this scan's step of the old one is
			// dropped. The next snapshot re-seeds from it.
			continue
		}
		out := ir.CloneValue(work)
		if cur.v.FB != o.pub.FB && onlyInputsDiffer(o.def, o.pub, cur.v) {
			// Written underneath this scan: an input the caller left
			// alone keeps the newer value.
			for i := range o.def.Inputs {
				if sameValueAs(&o.work.Slots[i], &o.in[i], true) {
					out.FB.Slots[i] = cur.v.FB.Slots[i]
					// The working instance takes it too: what is
					// published is what the caller steps next.
					o.work.Slots[i] = ir.CloneValue(cur.v.FB.Slots[i])
				}
			}
		}
		v.store.writeLocked(k, out)
		if now, _, ok := v.store.lookupLocked(k); ok {
			o.pub = now.v
		}
	}
}

// instanceSwapCheck is the online-edit side of the global instance rules:
// an edited program may not start calling an instance another program
// calls, and may not bind a stored instance as a block laid out
// differently (another block, or the block edited), because every program
// that binds it reads its members by the layout it compiled, and the store
// would hand them the other one (#1661 tracks migrating it instead).
func (r *Runtime) instanceSwapCheck(self *Program) func(next *ir.Program) error {
	return func(next *ir.Program) error {
		for name := range next.GlobalInstanceCalls {
			for _, np := range r.namedPrograms() {
				if np.prog == self {
					continue
				}
				for _, c := range np.prog.InstanceCalls() {
					if ir.SameName(c, name) {
						return fmt.Errorf("global block instance %s is called by program %s (task %s); a global instance has one caller — "+
							"read its outputs here instead of calling it", name, np.prog.POU(), np.name)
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
				return fmt.Errorf("the edit changes block %s, which the global instance %s holds; an online edit does not migrate a global instance yet (#1661) — "+
					"deploy the change instead", t.FB.Name, name)
			}
		}
		return nil
	}
}
