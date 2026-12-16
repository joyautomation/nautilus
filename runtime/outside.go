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
			var ok bool
			if tv, key, segs, ok = t.writtenTagLocked(path); !ok {
				return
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

// writtenTagLocked is the tag an outside write at path reaches and the path
// inside it, as planPathLocked finds them: a tag whose own name holds a dot
// before a member.
func (t *Tags) writtenTagLocked(path string) (*tagVal, string, []string, bool) {
	if tv, key, ok := t.lookupLocked(path); ok {
		return tv, key, nil, true
	}
	root, segs := ir.SplitAddress(path)
	tv, key, ok := t.lookupLocked(root)
	return tv, key, segs, ok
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

// clone is a copy of the marks that later marks on m do not reach.
func (m *writeMask) clone() *writeMask {
	c := *m
	c.kids = nil
	if m.any {
		c.kids = make([]writeMask, len(m.kids))
		for i := range m.kids {
			if k := &m.kids[i]; k.marked() {
				c.kids[i] = *k.clone()
			}
		}
	}
	return &c
}

// setOutside is a Go host's write of a whole tag: the store write, and the
// mark that a scan in progress leaves it alone.
func (t *Tags) setOutside(name string, v ir.Value) {
	t.mu.Lock()
	defer t.mu.Unlock()
	was := t.beforeOutsideLocked(name)
	t.writeLocked(name, v)
	t.markOutsideLocked(name, v)
	t.holdFromPushLocked(was, name, v, false, false)
}

// heldBack is what this scan's push carries for an output tag, or for an
// instance with members the driver is handed (to: and both:), where an
// outside write stands in the store instead: val with the marked parts as
// the programs left them.
//
// The push follows the main program's commit, so without this the driver
// would be handed the outside value before the program has had a scan to look
// at it: an interlock that assigns the output on every scan would let a
// client's write out to the field for one scan. A write between two scans
// never does that. So this scan's push carries what the scan committed, and
// the next scan reads the outside value and decides.
//
// An entry comes from a write during the logic, where the program assigned
// what the write reached (keepOutsideLocked), or from any write that lands
// after the commit and before the push has read its values, the push window
// (holdFromPushLocked). What another task lands in the window replaces the
// held part (landLocked): it goes out in that push, as it would with no
// outside write before it.
type heldBack struct {
	mask *writeMask
	val  ir.Value
	// absent: nothing had written the output before the outside write
	// (tagVal.held, or no such tag yet), so this push leaves it out.
	absent bool
	// cmds are the outside writes of an instance that become commands only
	// after this push, oldest first (commandHeldBack).
	cmds []heldCmd
}

// heldCmd is one outside write of an instance: what it reached, and whether
// it came through the front door (markPathWrittenLocked).
type heldCmd struct {
	mask    *writeMask
	outside bool
}

// outsideBefore is a tag as an outside write in the push window found it.
type outsideBefore struct {
	open   bool // the push window is open
	absent bool // nothing had written it, or there was no such tag (heldBack.absent)
	val    ir.Value
}

// beforeOutsideLocked looks at the tag name ahead of an outside write, for
// holdFromPushLocked after it. Caller holds t.mu for both.
func (t *Tags) beforeOutsideLocked(name string) outsideBefore {
	if !t.pushing.Load() {
		return outsideBefore{}
	}
	tv, key, ok := t.lookupLocked(name)
	if !ok {
		return outsideBefore{open: true, absent: true}
	}
	return outsideBefore{open: true, val: t.writeBase(key, tv), absent: tv.held}
}

// holdFromPushLocked holds an outside write that landed in the push window
// back from this scan's push, and reports whether it did. The first write of
// a part decides what the push carries there; a later one changes only the
// store. command: the write commands the instance members it reached, once
// the push has gone (commandHeldBack). A write that changed nothing is held
// too, which costs a push or two that repeat the last one.
func (t *Tags) holdFromPushLocked(was outsideBefore, path string, val any, command, frontDoor bool) bool {
	if !was.open {
		return false
	}
	tv, key, segs, ok := t.writtenTagLocked(path)
	if !ok {
		return false
	}
	in := t.instanceOf(key)
	inst := in != nil && len(in.push) > 0
	if !tv.out && !inst {
		return false
	}
	h, ok := t.heldBack[key]
	if ok {
		h.val = h.mask.merge(was.val, h.val)
		h.mask = h.mask.clone() // it may be a command's (cmds) as well
	} else {
		h = heldBack{mask: &writeMask{}, val: was.val, absent: was.absent}
	}
	typ := t.types[ir.NameKey(key)]
	h.mask.markWrite(tv.v, typ, segs, val)
	if inst && command {
		m := &writeMask{}
		m.markWrite(tv.v, typ, segs, val)
		h.cmds = append(h.cmds, heldCmd{mask: m, outside: frontDoor})
	}
	t.setHeldBackLocked(key, h)
	return true
}

func (t *Tags) setHeldBackLocked(key string, h heldBack) {
	if t.heldBack == nil {
		t.heldBack = map[string]heldBack{}
	}
	t.heldBack[key] = h
	t.hasHeldBack.Store(true)
}

// landLocked is another task's commit into the tag name, about to be stored.
// val is the tag as the task has it: what it assigned (the parts under m, the
// whole tag when nil) replaces what is held back there, so a fast task's trip
// is not a scan late because a client wrote the output just before it. That
// includes the parts an outside write took from the commit (outside): the
// store keeps the client's value, and the push carries the task's, as if the
// client had written just after the task. It returns the outside writes of an
// instance that are to become commands after the push. Caller holds t.mu.
func (t *Tags) landLocked(name string, val ir.Value, m, outside *writeMask) []heldCmd {
	if !t.hasHeldBack.Load() {
		return nil
	}
	_, key, ok := t.lookupLocked(name)
	if !ok {
		return nil
	}
	h, ok := t.heldBack[key]
	if !ok {
		return nil
	}
	if in := t.instanceOf(key); in != nil {
		// The outside commands came first, so they are recorded first where
		// the task commands the same member. One that came during the task's
		// scan counts as later, and stays for after the push.
		for _, c := range h.cmds {
			t.markWrittenLocked(in, func(l *pushLeaf) bool {
				return c.mask.covers(l.idx) && (m == nil || m.covers(l.idx)) && (outside == nil || !outside.covers(l.idx))
			}, c.outside, nil)
		}
	}
	if m != nil {
		val = m.merge(h.val, val)
	}
	h.val, h.absent = val, false
	t.heldBack[key] = h
	return h.cmds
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
		v.store.setHeldBackLocked(key, heldBack{mask: m, val: val, cmds: []heldCmd{{mask: m, outside: true}}})
	}
	return kept
}

// closePush ends the push window: the push has read its values, or there is
// none on this scan. It reports whether anything was held back. Under the
// store's lock, so a write is either held back and counted here, or lands
// after the window and commands at once.
func (t *Tags) closePush() bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	t.pushing.Store(false)
	return t.hasHeldBack.Load()
}

// pushHeldBack lays what is held back over a push readMany filled: the parts
// an outside write took, under whatever substitute or force is on the tag now.
func (t *Tags) pushHeldBack(names []string, out nio.Values) {
	if !t.hasHeldBack.Load() {
		return
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	for _, name := range names {
		tv, key, ok := t.lookupLocked(name)
		if !ok {
			continue
		}
		h, ok := t.heldBack[key]
		if !ok {
			continue
		}
		if h.absent && !tv.forced && !tv.substituted {
			delete(out, name)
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

// commandHeldBack clears what was held back, and makes the outside writes
// behind it the commands of their to: and both: members (instance_push.go),
// once that scan's push has carried the programs', or has not come: the order
// of a write made just after the scan. Every scan does it, whether or not it
// pushes, so no later push ever carries a value from an earlier scan.
func (t *Tags) commandHeldBack() {
	if !t.hasHeldBack.Load() {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	held := t.heldBack
	t.heldBack = nil
	t.hasHeldBack.Store(false)
	for name, h := range held {
		in := t.instanceOf(name)
		if in == nil {
			continue
		}
		goHost := false
		// Each is judged by the value that stands now: a Go host's 70 and then
		// the refused 50 in one window command nothing, unlike just after the scan.
		for _, c := range h.cmds {
			t.markWrittenLocked(in, func(l *pushLeaf) bool { return c.mask.covers(l.idx) }, c.outside, nil)
			goHost = goHost || !c.outside
		}
		if goHost {
			// As setPathLocked does, but after the last of them: a client's
			// retry that came later is in the store already.
			t.keepRefusedLocked(in)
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
