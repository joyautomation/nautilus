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

// setOutside is a Go host's write of a whole tag: the store write, and the
// mark that a scan in progress leaves it alone.
func (t *Tags) setOutside(name string, v ir.Value) {
	t.mu.Lock()
	defer t.mu.Unlock()
	was := t.beforeOutsideLocked(name)
	t.writeLocked(name, v)
	t.markOutsideLocked(name, v)
	t.holdFromPushLocked(was, name, v, noCmd)
}

// heldBack is what this scan's push carries for an output tag, or for an
// instance with members the driver is handed (to: and both:), where an
// outside write stands in the store instead: val with the marked parts as
// the programs left them.
//
// Without this the driver would be handed the outside value before the main
// program has had a scan to look at it: an interlock that assigns the output
// would let a client's write out to the field for one scan. A write between
// two scans never does that. So this scan's push carries what the programs
// left there, and the next scan reads the outside value and decides.
//
// An entry comes from any outside write that lands in the push window, from
// the main program's snapshot until the push has read its values
// (holdFromPushLocked), and starts as what the output held before it. What a
// program lands in the window replaces the held part (landLocked): the main
// program's commit, as the write counts as made just after its scan, and
// another task's, as it would go out with no outside write before it.
type heldBack struct {
	mask *writeMask
	val  ir.Value
	// landed is the part of mask that another task assigned after the
	// outside write: the main program's commit comes before both, and
	// leaves it. nil until there is one.
	landed *writeMask
	// absent: nothing had written the output before the outside write
	// (tagVal.held, or no such tag yet), so this push leaves it out.
	absent bool
	// cmds are the outside writes of an instance that become commands only
	// after this push, oldest first (commandHeldBack).
	cmds []heldCmd
}

// heldCmd is one outside write of an instance: what it reached and the
// instance as it left it (under any force).
type heldCmd struct {
	mask *writeMask
	val  ir.Value
	kind cmdKind
}

// cmdKind is what an outside write commands of an instance's members.
type cmdKind uint8

const (
	noCmd   cmdKind = iota // nothing: a whole tag a Go host set
	hostCmd                // a Go host's SetPath
	doorCmd                // a write through the front door (markPathWrittenLocked)
	// idleCmd is a front door write that changed nothing. It is no command,
	// until a program's scan that was running then commits another value
	// there: the write counts as made after that scan, and changes it back.
	// A commit of the value the peer refused is none: the member goes back
	// to what the peer shows.
	idleCmd
)

// addCmd appends c. A scan can be long and a client quick, so of the earlier
// writes of the same parts in the same way only two stay: the first, and the
// first that wrote something else. With those the members were commanded anew
// whatever they held before, and from there only the last write counts.
func (h *heldBack) addCmd(c heldCmd) {
	var first *heldCmd
	second := false
	keep := make([]heldCmd, 0, len(h.cmds)+1)
	for i := range h.cmds {
		o := &h.cmds[i]
		if o.kind == c.kind && o.mask.same(c.mask) {
			if first == nil {
				first = o
			} else if v := o.mask.merge(first.val, o.val); second || sameValue(&v, &first.val) {
				continue
			} else {
				second = true
			}
		}
		keep = append(keep, *o)
	}
	h.cmds = append(keep, c)
}

// same reports whether two masks mark the same parts.
func (m *writeMask) same(o *writeMask) bool {
	if m.all || o.all {
		return m.all == o.all
	}
	if m.bits != o.bits || m.any != o.any {
		return false
	}
	return !m.any || slices.EqualFunc(m.kids, o.kids, func(a, b writeMask) bool { return a.same(&b) })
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
// store. kind: what the write commands of the instance members it reached,
// once the push has gone (commandHeldBack). A write that changed nothing is held
// too, which costs a push or two that repeat the last one.
func (t *Tags) holdFromPushLocked(was outsideBefore, path string, val any, kind cmdKind) bool {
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
	} else {
		h = heldBack{mask: &writeMask{}, val: was.val, absent: was.absent}
	}
	typ := t.types[ir.NameKey(key)]
	h.mask.markWrite(tv.v, typ, segs, val)
	if inst && kind != noCmd {
		m := &writeMask{}
		m.markWrite(tv.v, typ, segs, val)
		h.addCmd(heldCmd{mask: m, val: t.liveLocked(key, tv), kind: kind})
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

// landLocked is a program's commit into the tag name, about to be stored.
// val is the tag as the program has it: what it assigned (the parts under m,
// the whole tag when nil) replaces what is held back there. That includes the
// parts an outside write took from the commit (outside): the store keeps the
// client's value, and the push carries the program's, as if the client had
// written just after that scan.
//
// So a fast task's trip is not a scan late because a client wrote the output
// just before it. A part such a task landed after the client's write stays
// the task's until the push: the main program's commit (main), which comes
// before the client's write however long the scan took, does not take it back.
//
// It returns, for an instance, the outside writes that are to become commands
// after the push and, for the main program, the parts another task's command
// stands in. Caller holds t.mu.
func (t *Tags) landLocked(name string, val ir.Value, m, outside *writeMask, main bool) (later []heldCmd, taken *writeMask) {
	if !t.hasHeldBack.Load() {
		return nil, nil
	}
	_, key, ok := t.lookupLocked(name)
	if !ok {
		return nil, nil
	}
	h, ok := t.heldBack[key]
	if !ok {
		return nil, nil
	}
	if m != nil {
		val = m.merge(h.val, val)
	}
	in := t.instanceOf(key)
	for i := range h.cmds {
		if c := &h.cmds[i]; c.kind == idleCmd && outside != nil && slices.ContainsFunc(in.push, func(l pushLeaf) bool {
			return c.mask.covers(l.idx) && (m == nil || m.covers(l.idx)) && outside.covers(l.idx) && !l.refusedAt(val)
		}) {
			c.kind = doorCmd
		}
	}
	if main {
		if h.landed != nil {
			val = h.landed.merge(val, h.val)
		}
		h.val, h.absent = val, false
		t.heldBack[key] = h
		return nil, h.landed
	}
	if in != nil {
		// The outside commands came first, so they are recorded first where
		// the task commands the same member. One that came during the task's
		// scan counts as later, and stays for after the push.
		for i := range h.cmds {
			c := &h.cmds[i]
			if c.kind == idleCmd {
				continue
			}
			t.markWrittenLocked(in, func(l *pushLeaf) bool {
				return c.mask.covers(l.idx) && (m == nil || m.covers(l.idx)) && (outside == nil || !outside.covers(l.idx))
			}, c.kind == doorCmd, &c.val)
			// Recorded: after the push the task's value stands there.
			was := c.val
			if c.val = val; m != nil {
				c.val = m.merge(was, val)
			}
			if outside != nil {
				c.val = outside.merge(c.val, was)
			}
		}
	}
	if h.landed == nil {
		h.landed = &writeMask{}
	}
	h.landed.addWithin(m, h.mask, outside)
	h.val, h.absent = val, false
	t.heldBack[key] = h
	return h.cmds, nil
}

// wholeMask marks everything beneath it, noMask nothing. Neither is written.
var wholeMask, noMask = writeMask{all: true}, writeMask{}

// addWithin adds to m what src (nil for the whole) and within both mark and
// not (nil for nothing) does not. It allocates only where m reaches a part for
// the first time.
func (m *writeMask) addWithin(src, within, not *writeMask) {
	if src == nil {
		src = &wholeMask
	}
	if not != nil && !not.marked() {
		not = nil
	}
	if m.all || !src.marked() || !within.marked() || not != nil && not.all {
		return
	}
	if not == nil {
		switch {
		case src.all && within.all:
			m.all = true
			return
		case src.bits != 0 && within.all:
			m.bits |= src.bits
			return
		}
	}
	n := 0
	for _, x := range []*writeMask{src, within, not} {
		if x != nil && x.any {
			n = len(x.kids)
			break
		}
	}
	for i := range n {
		s, w := src.at(i), within.at(i)
		var o *writeMask
		if not != nil {
			o = not.at(i)
		}
		if !s.marked() || !w.marked() || o != nil && o.all {
			continue
		}
		if k := m.kid(i, n); k != nil {
			k.addWithin(s, w, o)
		}
	}
}

// at is the mask of part i: the whole of it where the mask is whole, and
// nothing where the value has no such part under these marks.
func (m *writeMask) at(i int) *writeMask {
	switch {
	case m.all:
		return &wholeMask
	case m.any && i < len(m.kids):
		return &m.kids[i]
	}
	return &noMask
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
	return m.merge(val, v.store.writeBase(key, cur))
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
	t.commandHeldBackLocked()
}

// lockWrite takes t.mu for a write from outside. The push window shuts before
// the driver is handed the push, and the commands that wait for it are issued
// after that: a write that lands in between comes after them, so they are
// issued first. Before the writer looks at the store, as issuing them can put
// a refused member back to what the peer shows. A force and another task's
// commit need no such order: neither is undone by those commands.
func (t *Tags) lockWrite() {
	t.mu.Lock()
	if t.hasHeldBack.Load() && !t.pushing.Load() {
		t.commandHeldBackLocked()
	}
}

func (t *Tags) commandHeldBackLocked() {
	held := t.heldBack
	t.heldBack = nil
	t.hasHeldBack.Store(false)
	for name, h := range held {
		in := t.instanceOf(name)
		if in == nil {
			continue
		}
		goHost := false
		for _, c := range h.cmds {
			if c.kind == idleCmd {
				continue
			}
			t.markWrittenLocked(in, func(l *pushLeaf) bool { return c.mask.covers(l.idx) }, c.kind == doorCmd, &c.val)
			goHost = goHost || c.kind == hostCmd
		}
		if goHost {
			// As setPathLocked does, but after the last of them: a client's
			// retry that came later is in the store already.
			t.keepRefusedLocked(in)
		}
	}
}

// endPushWindow ends a push window whose push never came: a panic in the main
// program that a host recovered from, or a Program.Run outside a scan.
func (t *Tags) endPushWindow() {
	if t.pushing.Load() || t.hasHeldBack.Load() {
		t.closePush()
		t.commandHeldBack()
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
