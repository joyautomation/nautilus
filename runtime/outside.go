package runtime

import (
	"slices"
	"strconv"
	"strings"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/lang/ir"
)

// Outside writes and the scan in progress (#1936).
//
// A scan runs against a copy of the store and commits what it assigned at
// its end (scanview.go). A write from outside the programs that landed in
// between was answered "done" and then overwritten by that commit wherever
// the program assigns what it wrote: an operator's setpoint on a tag the
// program clamps in place, the reset of a totalizer. The rule instead:
//
//	An outside write that lands while a scan runs stands, as if it had
//	landed just after that scan.
//
// So an accepted outside write marks, in every view that is mid-scan, the
// parts it wrote (a writeMask, as a program's assignments are recorded), and
// that view's commit leaves those parts as the store holds them. A mark
// holds no value, only "leave this part alone": whatever lands there later
// (another task's commit, a driver's delivery) is in the store and stays,
// the same as if the marked scan had ended before the write.
//
// What marks is a write by someone outside the programs: the front door
// (Tags.Write, WriteSet) and a Go host's Set, SetReal, SetBool and SetPath.
// WriteGlobal does not: it is the programs' and the runtime's side. Nor does
// a driver's delivery, a force or a substitute (layers over the value).
//
// The granularity is what the writer sent: a member, an element, or every
// part an object or a list names. A word is one part: a client can only send
// a whole word, so a bit the program set in that scan is replaced with it,
// exactly as when the client writes between two scans.

// markOutsideLocked marks what an outside write of val at path reached, in
// every view that is mid-scan. The caller has made the write (one that
// changed nothing in the store counts) and still holds t.mu, so no commit
// can come between the two.
func (t *Tags) markOutsideLocked(path string, val any) {
	var (
		key  string
		segs []string
		tv   *tagVal
	)
	for _, v := range t.views {
		if !v.scanning.Load() {
			continue
		}
		if tv == nil {
			// The tag as planPathLocked finds it: a tag whose own name
			// holds a dot before a member.
			var ok bool
			if tv, key, ok = t.lookupLocked(path); !ok {
				var root string
				root, segs = ir.SplitAddress(path)
				if tv, key, ok = t.lookupLocked(root); !ok {
					return
				}
			}
		}
		m := v.outside[key]
		if m == nil {
			m = &writeMask{}
			if v.outside == nil {
				v.outside = map[string]*writeMask{}
			}
			v.outside[key] = m
		}
		m.markWrite(tv.v, t.types[ir.NameKey(key)], segs, val)
	}
}

// markWrite marks what a write of val at path segs sets in a tag holding cur,
// declared typ: the same walk as ir.SetFieldTyped, which has accepted the
// write. An object reaches only the members it names, a list its entries
// that are not null, from the lower bound.
func (m *writeMask) markWrite(cur ir.Value, typ *ir.Type, segs []string, val any) {
	if m.all {
		return
	}
	if len(segs) > 0 {
		m.markPart(cur, typ, segs[0], segs[1:], val)
		return
	}
	switch x := val.(type) {
	case map[string]any:
		if cur.Kind == ir.TypeStruct {
			for name, v := range x {
				m.markPart(cur, typ, name, nil, v)
			}
			return
		}
	case []any:
		if cur.Kind == ir.TypeArray && len(x) <= len(cur.Arr) {
			var et *ir.Type
			if typ != nil && typ.Kind == ir.TypeArray {
				et = typ.Elem
			}
			for i, v := range x {
				if v == nil {
					continue
				}
				if k := m.kid(i, len(cur.Arr)); k != nil {
					k.markWrite(cur.Arr[i], et, nil, v)
				}
			}
			return
		}
	}
	m.all = true
}

// markPart is markWrite through one path segment: a member name, or [n]. A
// segment that resolves to nothing (the write would have been refused) marks
// the whole.
func (m *writeMask) markPart(cur ir.Value, typ *ir.Type, seg string, rest []string, val any) {
	if strings.HasPrefix(seg, "[") && strings.HasSuffix(seg, "]") && cur.Kind == ir.TypeArray {
		if n, err := strconv.Atoi(strings.TrimSpace(seg[1 : len(seg)-1])); err == nil {
			var et *ir.Type
			if typ != nil && typ.Kind == ir.TypeArray {
				n, et = n-typ.ArrLoBound, typ.Elem
			}
			if n >= 0 && n < len(cur.Arr) {
				if k := m.kid(n, len(cur.Arr)); k != nil {
					k.markWrite(cur.Arr[n], et, rest, val)
				}
				return
			}
		}
	} else if cur.Kind == ir.TypeStruct && cur.Struct != nil {
		if i, ok := cur.Struct.FieldOf(seg); ok && i < len(cur.Fld) {
			if k := m.kid(i, len(cur.Fld)); k != nil {
				k.markWrite(cur.Fld[i], cur.Struct.Fields[i].Type, rest, val)
			}
			return
		}
	}
	m.all = true
}

// kid is the mask of part i of n, or nil when the whole is marked already
// (or is now, because the value changed shape under its marks).
func (m *writeMask) kid(i, n int) *writeMask {
	if m.all {
		return nil
	}
	if len(m.kids) != n {
		if m.any {
			m.all = true
			return nil
		}
		m.kids = make([]writeMask, n)
	}
	m.any = true
	return &m.kids[i]
}

// setOutside is a Go host's write of a whole tag: the store write, and the
// mark that a scan in progress leaves it alone.
func (t *Tags) setOutside(name string, v ir.Value) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.writeLocked(name, v)
	t.markOutsideLocked(name, v)
}

// heldBack is what the main program assigned to an output tag, or to an
// instance with members the driver is handed (to: and both:), in the scan
// that just committed, where an outside write stands in the store instead:
// val with the marked parts the program's.
//
// The push follows the commit, so without this the driver would be handed
// the outside value before the program has had a scan to look at it: an
// interlock that assigns the output on every scan would let a client's write
// out to the field for one scan. A write between two scans never does that.
// So this scan's push carries the program's value, and the next scan reads
// the outside one and decides.
type heldBack struct {
	mask *writeMask
	val  ir.Value
}

// keepOutsideLocked is what the commit of val into the tag name stores: val,
// with the parts an outside write reached during the scan as the store holds
// them. Caller holds store.mu; the view has marks.
func (v *scanView) keepOutsideLocked(name string, val ir.Value) ir.Value {
	cur, key, ok := v.store.lookupLocked(name)
	if !ok {
		return val
	}
	m := v.outside[key]
	if m == nil {
		return val
	}
	kept := m.merge(val, v.store.writeBase(key, cur))
	in := v.store.instanceOf(key)
	pushes := cur.out || in != nil && len(in.push) > 0
	if v.pushed && pushes && !sameValue(&kept, &val) {
		if v.store.heldBack == nil {
			v.store.heldBack = map[string]heldBack{}
		}
		v.store.heldBack[key] = heldBack{mask: m, val: val}
		v.store.hasHeldBack.Store(true)
	}
	return kept
}

// takeHeldBack returns, and clears, what the main program's last commit held
// back from the store. Every scan takes it, whether or not it pushes, so no
// later push ever carries a value from an earlier scan.
func (t *Tags) takeHeldBack() map[string]heldBack {
	if !t.hasHeldBack.Load() {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	h := t.heldBack
	t.heldBack = nil
	t.hasHeldBack.Store(false)
	return h
}

// pushHeldBack lays the program's values over a push readMany filled: the
// parts an outside write took from the program, under whatever substitute or
// force is on the tag now.
func (t *Tags) pushHeldBack(names []string, held map[string]heldBack, out nio.Values) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	for _, name := range names {
		tv, key, ok := t.lookupLocked(name)
		if !ok {
			continue
		}
		h, ok := held[key]
		if !ok {
			continue
		}
		v := t.underHeldBackLocked(key, tv, h)
		if v.Kind == ir.TypeStruct || v.Kind == ir.TypeArray {
			out[name] = v
		} else {
			out[name] = plain(v)
		}
	}
}

// underHeldBackLocked is what the tag name holds with the held-back parts
// the program's. Caller holds t.mu.
func (t *Tags) underHeldBackLocked(name string, tv *tagVal, h heldBack) ir.Value {
	v := h.mask.merge(t.writeBase(name, tv), h.val)
	if tv.substituted {
		v = t.subs[name].apply(v)
	}
	if tv.forced {
		v = t.forces[name].apply(v)
	}
	return v
}

// commandHeldBack makes the outside writes that stood against the main
// program's commit the commands of their both: members (instance_push.go),
// once that scan's push has carried the program's, or has not come: the
// order of a write made just after the scan.
func (t *Tags) commandHeldBack(held map[string]heldBack) {
	if len(held) == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for name, h := range held {
		if in := t.instanceOf(name); in != nil {
			t.markWrittenLocked(in, func(l *pushLeaf) bool { return h.mask.covers(l.idx) }, true, nil)
		}
	}
}

// dropView forgets a view its program no longer uses, so outside writes stop
// looking at it.
func (t *Tags) dropView(v *scanView) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if i := slices.Index(t.views, v); i >= 0 {
		t.views = slices.Delete(t.views, i, i+1)
	}
}
