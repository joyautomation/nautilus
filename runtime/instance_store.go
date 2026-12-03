package runtime

import (
	"github.com/joyautomation/nautilus/lang/ir"
)

// The store's side of a global block instance (globalinst.go): the one
// file that touches the live instance (TestOnlyTheStoreFileTouchesTheLiveInstance).
//
// A tag holding a block instance keeps it LIVE, in tagVal.liveFB: one
// instance per tag, which a write copies into in place (ir.CopyInto) under
// the store's write lock. So a busy instance's commit, scan after scan,
// allocates nothing (#1661's cost gate). The price is that the stored
// instance is no longer immutable, so no reader may keep it past the
// lock:
//
//   - a reader that keeps the value (ReadGlobal, Snapshot, SnapshotInto,
//     ChangedSince, All, ReadPath, a force's or retain's actual) gets a
//     deep copy: value, sampleOver, fieldAtLocked;
//   - a scan view that reads an instance it does not call copies it into
//     its own buffer at the snapshot, only when the tag's generation
//     moved (instanceLocked), and a caller tells another writer's change
//     by the generation, not by a pointer (globalinst.go);
//   - the image flattens it under the lock (appendLeavesLocked).
//
// tv.v holds Kind TypeFB with a nil FB, so a reader that skips these sees
// no instance, never the live one. A write never keeps the writer's
// instance either: it is copied, so a writer may go on changing its own.

// isInst reports whether the tag holds a block instance.
func (tv *tagVal) isInst() bool { return tv.liveFB != nil }

// instDef is the block the stored instance is an instance of, nil for a
// tag that holds none.
func (tv *tagVal) instDef() *ir.FBDef {
	if tv.liveFB == nil {
		return nil
	}
	return tv.liveFB.Def
}

// value is the tag's value for a reader that keeps it past the lock: tv.v,
// or for a block instance a deep copy of the live one.
func (tv *tagVal) value() ir.Value {
	if tv.liveFB == nil {
		return tv.v
	}
	live := ir.Value{Kind: ir.TypeFB, FB: tv.liveFB}
	if mutRuntime("instance_reader_gets_live") {
		return live
	}
	return ir.CloneValue(live)
}

// sampleOver is SnapshotInto's sample of an instance tag: prev, the copy
// handed out last time, while the generation has not moved; else a new
// copy. Caller holds t.mu.
func (tv *tagVal) sampleOver(prev Sample) Sample {
	if prev.Gen == tv.gen && prev.Value.Kind == ir.TypeFB && prev.Value.FB != nil && prev.Value.FB.Def == tv.liveFB.Def {
		return prev
	}
	return Sample{Value: tv.value(), Gen: tv.gen}
}

// fieldAtLocked is ReadPath's member of a tag: walked under the lock, and
// for a block instance a copy of the member only. Caller holds t.mu.
func (tv *tagVal) fieldAtLocked(typ *ir.Type, segs []string, root string) (ir.Value, error) {
	if tv.liveFB == nil {
		v, _, err := ir.FieldAt(tv.v, typ, segs, root)
		return v, err
	}
	v, _, err := ir.FieldAt(ir.Value{Kind: ir.TypeFB, FB: tv.liveFB}, typ, segs, root)
	if err != nil {
		return ir.Value{}, err
	}
	return ir.CloneValue(v), nil
}

// appendLeavesLocked appends the instance's leaves to dst, for the image
// (imagetags_carry.go). Caller holds t.mu.
func (tv *tagVal) appendLeavesLocked(dst []ir.Leaf) []ir.Leaf {
	live := ir.Value{Kind: ir.TypeFB, FB: tv.liveFB}
	return ir.FlattenValueInto(dst, &live)
}

// newTagVal is a new stored tag: an instance written is copied in.
func newTagVal(v ir.Value, gen uint64, out bool) *tagVal {
	tv := &tagVal{v: v, gen: gen, out: out}
	if v.Kind == ir.TypeFB && v.FB != nil {
		tv.liveFB = ir.CloneValue(v).FB
		tv.v = ir.Value{Kind: ir.TypeFB}
	}
	return tv
}

// adoptInstLocked makes fb the instance the tag name holds, with no copy:
// fb is a new instance its caller made for the store alone (a group swap
// restarting the instance as an edited block, swapgroup.go), so no
// reader holds it. It is a change, with a new generation. Caller holds
// t.mu (write).
func (t *Tags) adoptInstLocked(name string, fb *ir.FBInstance) {
	cur, _, ok := t.lookupLocked(name)
	if !ok || cur.liveFB == nil {
		return
	}
	cur.liveFB, cur.held = fb, false
	cur.v = ir.Value{Kind: ir.TypeFB}
	t.gen++
	cur.gen = t.gen
	if cur.out {
		t.outGen = t.gen
	}
}

// storeInstLocked is storeLocked for a tag that holds or receives a block
// instance: the instance is copied into the live one, in place when it is
// laid out alike. inst is false for any other write (the tag, if it held an
// instance, no longer does), which storeLocked stores as usual. changed is
// false when the instance equals what the tag holds (a held tag's first
// write is always a change). Caller holds t.mu (write).
func storeInstLocked(cur *tagVal, v ir.Value) (inst, changed bool) {
	if v.Kind != ir.TypeFB || v.FB == nil {
		cur.liveFB = nil
		return false, false
	}
	if cur.liveFB != nil && !cur.held {
		live := ir.Value{Kind: ir.TypeFB, FB: cur.liveFB}
		if sameValueAs(&live, &v, true) {
			return true, false
		}
	}
	cur.held = false
	copyOrClone(&cur.liveFB, v.FB)
	cur.v = ir.Value{Kind: ir.TypeFB}
	return true, true
}

// copyOrClone makes *dst a deep copy of src, in place when *dst is an
// instance of src's block laid out alike, else a new one.
func copyOrClone(dst **ir.FBInstance, src *ir.FBInstance) {
	if *dst == src || !ir.CopyInto(*dst, src) {
		*dst = ir.CloneValue(ir.Value{Kind: ir.TypeFB, FB: src}).FB
	}
}

// viewInst is a scan view's copy of an instance it reads but does not
// call, and the tag's generation it was copied at.
type viewInst struct {
	fb  *ir.FBInstance
	gen uint64
}

// instanceLocked is what the view's snapshot takes of the instance tag tv:
// its own copy, refreshed only when the tag's generation moved. An
// instance the program calls is left to snapshotOwned, which puts the
// working instance there. Caller holds store.mu.
func (v *scanView) instanceLocked(key string, tv *tagVal) ir.Value {
	if v.owned[key] != nil {
		return tv.v
	}
	if mutRuntime("instance_reader_gets_live") {
		return ir.Value{Kind: ir.TypeFB, FB: tv.liveFB}
	}
	b := v.insts[key]
	if b == nil {
		b = &viewInst{}
		v.insts[key] = b
	}
	if b.fb == nil || b.gen != tv.gen {
		copyOrClone(&b.fb, tv.liveFB)
		b.gen = tv.gen
	}
	return ir.Value{Kind: ir.TypeFB, FB: b.fb}
}

// reseedLocked makes the working instance a copy of the stored one:
// adopted under the program's block when the two are laid out alike, else
// a fresh instance of it (a group edit restarted the stored instance as
// the edited block, swapgroup.go, and this program runs the edit now).
// Caller holds store.mu.
func (o *ownedInst) reseedLocked(tv *tagVal) {
	sv := ir.CloneValue(ir.Value{Kind: ir.TypeFB, FB: tv.liveFB})
	if v, ok := ir.AdoptInstance(o.def, sv); ok {
		o.work = v.FB // AdoptInstance copies: sv stays o.pub's alone
	} else {
		o.work = ir.NewFBInstance(o.def)
	}
	o.pub, o.pubGen = sv.FB, tv.gen
}

// onlyInputsMovedLocked reports whether the stored instance differs from
// what the caller last saw (o.pub) in its inputs at most: what a write by
// a non-caller leaves behind. Caller holds store.mu.
func (o *ownedInst) onlyInputsMovedLocked(tv *tagVal) bool {
	return onlyInputsDiffer(o.def, ir.Value{Kind: ir.TypeFB, FB: o.pub}, ir.Value{Kind: ir.TypeFB, FB: tv.liveFB})
}

// takeInputsLocked takes the stored instance's inputs into the working
// instance and o.pub. Caller holds store.mu.
func (o *ownedInst) takeInputsLocked(tv *tagVal) {
	for i := range o.def.Inputs {
		o.work.Slots[i] = ir.CloneValue(tv.liveFB.Slots[i])
		o.pub.Slots[i] = ir.CloneValue(tv.liveFB.Slots[i])
	}
	o.pubGen = tv.gen
}

// keepTheirInputsLocked gives each input the caller left alone this scan
// the stored value, written by another under the scan, in the working
// instance (and so in what it publishes). Caller holds store.mu (write).
func (o *ownedInst) keepTheirInputsLocked(tv *tagVal) {
	for i := range o.def.Inputs {
		if sameValueAs(&o.work.Slots[i], &o.in[i], true) {
			o.work.Slots[i] = ir.CloneValue(tv.liveFB.Slots[i])
		}
	}
}

// publishedLocked records what the store holds after the caller's commit:
// the working instance, at the tag's generation now. Caller holds
// store.mu (write).
func (o *ownedInst) publishedLocked(tv *tagVal) {
	copyOrClone(&o.pub, o.work)
	o.pubGen = tv.gen
}
