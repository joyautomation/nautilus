package runtime

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"time"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/lang/ir"
)

// The push rules (struct wiring, #1458 slice 4;
// docs/design/one-struct-model.md §2.3). An instance's to: and both: leaves
// go to the drivers in the same push as the output tags, each under its full
// path ("P101.Cmd.Start"), the spelling a delivery uses. A member listed whole
// (a struct or an array) is pushed leaf by leaf, so every rule below holds
// per leaf. A leaf that a rule keeps back is absent from the push, which is
// how a held output tag is kept back too: the driver is not handed it.
//
//   - A to: leaf is written per leadership. One that nothing has written in
//     this leadership is not handed over, whatever it holds: its initial
//     value is a seed for the program, and a value a takeover image carried
//     may be stale. A program's assignment, an outside write and a force
//     count as writes, even of the value the leaf already holds. A force's
//     write outlasts it: released, the leaf's own value goes out (the one it
//     holds with no force, a seed or a stale image value included), as a
//     released forced output tag's does; see forceReleasedLocked for the
//     event: and never-answered read-back exceptions.
//   - An event: leaf is never sent twice. The first value it shows after a
//     start, a takeover, a driver asking for every output (a gate that
//     reopened, a session re-established, a write it lost), a leadership
//     resumed or a driver swapped in is a baseline, and only a later change
//     goes out. On an ask, a resume or a swap the baseline is the value the
//     leaf showed at the push before, so a change made on that very scan is
//     still a change.
//     An outside write or force of an event: leaf that lands before a push
//     has shown it in this leadership would be taken as that baseline and
//     lost: it is refused with ErrNotRunning ("try again"), 503 over HTTP
//     and BadInvalidState over OPC UA.
//   - A both: leaf is the peer's. It is not handed over before it has been
//     delivered in this leadership, and then only once something has written
//     it. The push hands what was written, even if a delivery came between
//     the write and the push (no in-flight hold yet: the store shows the
//     peer's old value until the peer answers, design question 13). Once a
//     push has handed it over, a delivery of another value means the peer
//     moved off it (another client wrote it), and the leaf is the peer's
//     again: not handed over until written again, so a copy the peer has
//     moved on from is never written back, on a reopen's full push either.
//     An outside write before the first delivery is refused
//     (ErrNotDelivered); a program's assignment then is not a write, and the
//     delivery replaces it.
//   - A both: command is held in flight (#1458 slice 12, design §8). From
//     the write, the leaf shows the commanded value whatever the deliveries
//     say, until a delivery shows it (accepted: compared at the leaf's own
//     width, so a REAL compares as float32) or the bound (MemberDef.
//     AcceptWithin) has passed since a push handed it over. Then the leaf
//     is refused at that value: deliveries land again, ACCEPTED(<path>) is
//     FALSE, and the runtime logs it once. A program that assigns the
//     refused value again is no new command, and its commit does not show
//     it, so a leaf the program assigns every scan is handed over once, not
//     every scan, while the peer shows another value (the hard condition of
//     slice 12). What re-arms a refused leaf: another value, an outside
//     write (the front door: an operator's or a client's retry), the peer
//     showing the value after all, the leaf's connection coming back (its
//     companion, MemberDef.Online, FALSE to TRUE; once per return), and a
//     new leadership.
//   - A to: leaf with a readback: of the same type that nothing has written
//     in this leadership adopts the read-back's value when the read-back is
//     first delivered. The adopted value is not a command: the leaf is still
//     unwritten. An event: leaf never adopts.
//
// All of this state lives under Tags.mu.

// The in-flight hold's bound (MemberDef.AcceptWithin): DefaultAcceptWithin
// when the definition gives none, and never under MinAcceptWithin, so a
// fast poll still leaves the write its round trip. Experimental.
const (
	MinAcceptWithin     = time.Second
	DefaultAcceptWithin = 3 * time.Second
)

// acceptWithin is the bound a definition's value gives.
func acceptWithin(d time.Duration) time.Duration {
	if d == 0 {
		return DefaultAcceptWithin
	}
	return max(d, MinAcceptWithin)
}

// ErrNotDelivered: a write to a both: member before the peer's value has been
// read in this leadership. The servers answer it as any refused write.
// Experimental, as InstanceTag is.
var ErrNotDelivered = fmt.Errorf("not read from the peer yet")

// ErrNotRunning: a write to an event: member before the first scan of this
// leadership has shown it. That scan takes the member's first value as its
// baseline, so a press made now would be absorbed as the baseline and never
// sent; the write is refused instead, and the press can be made again.
// ErrTakeoverPending (write.go) wraps it: any write to a pair's new leader
// before its takeover, refused and answered the same way (#1788).
var ErrNotRunning = fmt.Errorf("not running yet, try again")

// pushLeaf is one to: or both: leaf and its push state.
type pushLeaf struct {
	key   string // "P101.Cmd.Start": the leaf's full path, as pushed
	idx   []int  // its positions below the root
	node  *knode
	event bool
	both  bool
	dkey  int // a both: leaf's delivery key (instInfo.keys), else -1
	// rbKey is the delivery key of the read-back this leaf adopts, rbIdx its
	// positions; rbKey is -1 when the leaf adopts nothing.
	rbKey int
	rbIdx []int

	written bool // in this leadership (a both: leaf: since the peer last moved off it); a force counts
	// byForce: written in this leadership by a force alone (no program or
	// outside write yet); forced: a force covers it now. Release reads both
	// (forceReleasedLocked).
	byForce, forced bool
	// A both: leaf's command: the value last written (cmd), each new command
	// numbered (wrev), and whether no push has handed it over yet (pend). The
	// push hands cmd, not what the store shows: a delivery between the write
	// and the push shows the peer's old value (the flicker of design question
	// 13) and must not cancel the command. fillRev is the wrev the push map
	// holds, so a new command of the value already in it is handed again.
	pend          bool
	cmd           ir.Value
	wrev, fillRev uint64
	// The in-flight hold (both: only): hold while the command is in flight;
	// handed and handedAt once a push handed this command over (the bound
	// runs from there); refused at rval once the bound passed without the
	// peer showing it; peer is the value the last delivery showed; online
	// names the companion whose return re-arms a refused leaf, onlineWas
	// what it held at the last look; within is the bound; f32 compares as a
	// REAL (float32).
	hold, handed, refused bool
	handedAt              time.Time
	// madeAt is when the scan's tick first saw this command in flight: a
	// command no push ever takes is refused at twice the bound from there.
	// linkLost: the connection's companion read FALSE during the flight.
	// atPeer: a refused command the peer later showed after all; a write
	// of that value is no new command while the peer still shows it.
	madeAt           time.Time
	linkLost, atPeer bool
	// unsent: refused although no push ever took the command (a driver
	// failing every write, a long takeover hold): re-armed by the first push
	// a driver takes whole, since the peer never saw it.
	unsent             bool
	rval, peer         ir.Value
	hasPeer, onlineWas bool
	online             string
	within             time.Duration
	f32                bool
	// An event leaf's baseline (based), whether it has moved off it since
	// (live), and the value a push last handed over successfully (sent,
	// hasSent): what the device holds once a driver has forgotten it.
	based, live, hasSent bool
	base, sent           ir.Value
	// pinned: a force release set the baseline at the member's own value
	// while the device holds another (forceReleasedLocked), so a rebase
	// keeps it there instead of taking sent: the own value is no press.
	// idleOnce: the next push hands over the idle value (FALSE, 0) once.
	pinned, idleOnce bool
	// inc and last are what the last evaluation put in the push.
	inc  bool
	last ir.Value
}

// buildPush lists an instance's to: and both: leaves. Caller is
// newInstInfo, after the keys are built.
func (in *instInfo) buildPush(d TagDef) {
	defs := map[*knode]MemberDef{}
	for p, m := range d.Instance.Members {
		if chain, ok := in.walk(ir.PathSegments(p)); ok {
			defs[chain[len(chain)-1]] = m
		}
	}
	keyOf := map[*knode]int{}
	for i, k := range in.keys {
		keyOf[k.node] = i
	}
	var walk func(n *knode, idx []int, entry *knode)
	walk = func(n *knode, idx []int, entry *knode) {
		if n.own != nil {
			entry = n
		}
		if !n.leaf {
			for i := range n.kids {
				walk(&n.kids[i], append(append([]int(nil), idx...), i), entry)
			}
			return
		}
		if n.kind != MemberTo && n.kind != MemberBoth {
			return
		}
		def := defs[entry]
		l := pushLeaf{key: d.Name + addrSuffix(n.path), idx: idx, node: n, dkey: -1, rbKey: -1}
		switch n.kind {
		case MemberBoth:
			l.both = true
			l.dkey = keyOf[entry]
			l.within, l.online = acceptWithin(def.AcceptWithin), def.Online
			if lt, err := memberType(in.typ, ir.PathSegments(n.path)); err == nil && lt.Kind == ir.TypeReal && lt.Name != "LREAL" {
				l.f32 = true
			}
		case MemberTo:
			l.event = def.Event
			if def.Readback != "" && entry == n && !l.event {
				in.adoptFrom(&l, def.Readback)
			}
		}
		in.push = append(in.push, l)
	}
	walk(&in.root, nil, nil)
}

// adoptFrom sets up l's read-back adoption: only from a delivered leaf of the
// same type (an expr: read-back is not delivered, and a read-back of another
// type is what WRITTEN() is for, §10).
func (in *instInfo) adoptFrom(l *pushLeaf, readback string) {
	segs := ir.PathSegments(readback)
	chain, ok := in.walk(segs)
	if !ok {
		return
	}
	rb := chain[len(chain)-1]
	if !rb.leaf || !rb.kind.delivered() {
		return
	}
	lt, err1 := memberType(in.typ, ir.PathSegments(l.node.path))
	rt, err2 := memberType(in.typ, segs)
	if err1 != nil || err2 != nil || !lt.Equal(rt) {
		return
	}
	var entry *knode
	idx := make([]int, 0, len(segs))
	n := &in.root
	for _, s := range segs {
		i, _ := n.child(s)
		idx = append(idx, i)
		n = &n.kids[i]
		if n.own != nil {
			entry = n
		}
	}
	for i, k := range in.keys {
		if k.node == entry {
			l.rbKey, l.rbIdx = i, idx
			return
		}
	}
}

// markWrittenLocked records a write of every push leaf under picks, after
// the store took it. A both: leaf counts only once its peer value has been
// delivered in this leadership; its command is what the write left under any
// force, and a write that repeats the command it holds is no new command,
// nor is one of the value it was refused at, unless it came through the
// front door (outside: an explicit retry). A new command is held in flight.
// wrote, when not nil, is the instance as the writer left it, where the store
// holds something else by now (markMaskWrittenLocked). Caller holds t.mu.
func (t *Tags) markWrittenLocked(in *instInfo, under func(*pushLeaf) bool, outside bool, wrote *ir.Value) {
	var root ir.Value
	looked := false
	if wrote != nil {
		root, looked = *wrote, true
	}
	for i := range in.push {
		l := &in.push[i]
		if !under(l) {
			continue
		}
		if !l.both {
			if !l.written || l.byForce {
				l.written, l.byForce = true, false
				t.pushRev++
			}
			continue
		}
		if !in.lead[l.dkey] {
			continue
		}
		if !looked {
			tv, name, ok := t.lookupLocked(in.name)
			if !ok {
				return
			}
			root, looked = t.liveLocked(name, tv), true
		}
		c, ok := valueAt(root, l.idx)
		if !ok {
			continue
		}
		if !l.written || !sameValue(&c, &l.cmd) {
			if l.refused && !outside && l.accepts(c, l.rval) {
				continue // refused at this value: no new command
			}
			if l.atPeer && !outside && l.accepts(c, l.cmd) {
				continue // the peer took it late and shows it: nothing to send
			}
			l.written, l.pend, l.cmd = true, true, c
			l.wrev++
			t.pushRev++
			t.watchLeaf(l, true, false)
			l.handed, l.madeAt, l.linkLost, l.atPeer, l.unsent = false, time.Time{}, false, false, false
		}
	}
}

// accepts says whether a, as the peer shows it, is the command c: equal at
// the leaf's own width (a REAL as float32, as the peer holds it).
func (l *pushLeaf) accepts(a, c ir.Value) bool {
	if l.f32 && a.Kind == ir.TypeReal && c.Kind == ir.TypeReal {
		return float32(a.F) == float32(c.F) || (math.IsNaN(a.F) && math.IsNaN(c.F))
	}
	return sameValue(&a, &c)
}

// refusedAt reports whether l is refused at the value it has in root.
func (l *pushLeaf) refusedAt(root ir.Value) bool {
	c, ok := valueAt(root, l.idx)
	return ok && l.refused && l.accepts(c, l.rval)
}

// watchLeaf sets l's hold and refused, keeping t.watch (the leaves the
// scan's tick must look at) in step. Caller holds t.mu.
func (t *Tags) watchLeaf(l *pushLeaf, hold, refused bool) {
	was := l.hold || l.refused
	l.hold, l.refused = hold, refused
	switch now := hold || refused; {
	case now && !was:
		t.watch++
	case !now && was:
		t.watch--
	}
}

// markForcedLocked records a force at path of value: a to: leaf it names
// goes out with the forced value, as a forced output does, for as long as
// the force holds, and with the member's own value once it is released:
// the force counted as a write, as a forced output tag's does, so the
// device does not keep the forced value while the member reads another
// (naut-lead's ruling, 11-29). The release re-stores the root
// (releaseLocked), so the push looks again. A leaf nothing ever forced or
// wrote is still never sent. An object names only its members:
// the ones it leaves out are held at what they were, not commanded. A both:
// leaf is the peer's memory, and a force of it is the logic's view, as a
// force of an input is: never a command. Caller holds t.mu.
func (t *Tags) markForcedLocked(path string, value any) {
	root, segs := ir.SplitAddress(path)
	in := t.instanceOf(root)
	if in == nil || len(in.push) == 0 {
		return
	}
	var targets []string
	for _, p := range writtenPaths(value) {
		if chain, ok := in.walk(append(append([]string(nil), segs...), ir.PathSegments(p)...)); ok {
			targets = append(targets, chain[len(chain)-1].canon)
		}
	}
	for i := range in.push {
		l := &in.push[i]
		if l.both {
			continue
		}
		for _, c := range targets {
			if c == "" || pathUnder(l.node.canon, c) {
				l.forced = true
				if !l.written {
					l.written, l.byForce = true, true
				}
				t.pushRev++
				break
			}
		}
	}
}

// markMaskWrittenLocked records a program's commit: every push leaf its
// write mask covers (a nil mask is the whole tag). Caller holds t.mu, after
// the commit's write.
//
// outside, when not nil, is what outside writes reached during the scan: the
// store keeps those parts, and prog is the instance as the program has it
// (outside.go). The main program's commit (pushed) is followed by its push,
// which carries the program's command, and the outside one is recorded after
// that (commandHeldBack). Any other task's assignment there commands nothing:
// the outside write came after it, and its command is the one recorded. But
// where that command still waits for the push (later, from landLocked), the
// task's is recorded ahead of it and goes out with the push. taken, when not
// nil, is what another task landed after a client's write during the main
// program's scan: its command is recorded already, and stays.
func (t *Tags) markMaskWrittenLocked(in *instInfo, m *writeMask, prog ir.Value, outside *writeMask, pushed bool, later []heldCmd, taken *writeMask) {
	if len(in.push) == 0 {
		return
	}
	var wrote *ir.Value
	if outside != nil && (pushed || len(later) > 0) {
		wrote = &prog
	}
	t.markWrittenLocked(in, func(l *pushLeaf) bool {
		return (m == nil || m.covers(l.idx)) && (taken == nil || !taken.covers(l.idx)) && (outside == nil || pushed || !outside.covers(l.idx) ||
			commanded(later, l))
	}, false, wrote)
}

// commanded reports whether one of the outside writes reached l.
func commanded(cmds []heldCmd, l *pushLeaf) bool {
	return slices.ContainsFunc(cmds, func(c heldCmd) bool { return c.kind != idleCmd && c.mask.covers(l.idx) })
}

// covers reports whether the mask assigned the leaf at idx.
func (m *writeMask) covers(idx []int) bool {
	n := m
	for _, i := range idx {
		if n.all || n.bits != 0 {
			return true
		}
		if !n.any || i >= len(n.kids) {
			return false
		}
		n = &n.kids[i]
	}
	return n.marked()
}

// markPathWrittenLocked records a write at path (a SetPath, the front door,
// a force), value being what was written there: an object names its members.
// outside: it came through the front door (Tags.Write and WriteSet: the API,
// OPC UA, Sparkplug). Caller holds t.mu.
func (t *Tags) markPathWrittenLocked(path string, value any, outside bool) {
	in, under := t.writtenLeavesLocked(path, value)
	if in == nil {
		return
	}
	t.markWrittenLocked(in, under, outside, nil)
}

// writtenLeavesLocked is the instance a write to path reaches, if it has
// members the driver is handed, and which of its push leaves the write sets.
// Caller holds t.mu.
func (t *Tags) writtenLeavesLocked(path string, value any) (*instInfo, func(*pushLeaf) bool) {
	return t.leavesUnderLocked(path, writtenPaths(value))
}

// leavesUnderLocked is writtenLeavesLocked for the member paths rel, relative
// to path, that a write sets. Caller holds t.mu.
func (t *Tags) leavesUnderLocked(path string, rel []string) (*instInfo, func(*pushLeaf) bool) {
	root, segs := ir.SplitAddress(path)
	in := t.instanceOf(root)
	if in == nil || len(in.push) == 0 {
		return nil, nil
	}
	var targets []string
	for _, p := range rel {
		chain, ok := in.walk(append(append([]string(nil), segs...), ir.PathSegments(p)...))
		if ok {
			targets = append(targets, chain[len(chain)-1].canon)
		}
	}
	return in, func(l *pushLeaf) bool {
		for _, c := range targets {
			if c == "" || pathUnder(l.node.canon, c) {
				return true
			}
		}
		return false
	}
}

// writtenPaths lists the member paths a write sets, relative to where it is
// written: "" for a value that is not an object, each leaf an object names
// (an empty object names nothing).
func writtenPaths(value any) []string {
	m, ok := value.(map[string]any)
	if !ok {
		return []string{""}
	}
	var out []string
	var walk func(prefix string, m map[string]any)
	walk = func(prefix string, m map[string]any) {
		for k, v := range m {
			p := k
			if prefix != "" {
				p = prefix + "." + k
			}
			if sub, ok := v.(map[string]any); ok {
				walk(p, sub)
				continue
			}
			out = append(out, p)
		}
	}
	walk("", m)
	sort.Strings(out)
	return out
}

func notRunningErr(key string) error {
	return fmt.Errorf("%s is an event: member and no scan has shown it in this leadership yet, so a write now could be taken as its baseline and lost: %w", key, ErrNotRunning)
}

// eventNotRunningErr is the force's counterpart: a force of an event: leaf
// before a scan has shown it is absorbed the same way. Caller holds t.mu.
func (t *Tags) eventNotRunningErr(path string, value any) error {
	root, segs := ir.SplitAddress(path)
	in := t.instanceOf(root)
	if in == nil || len(in.push) == 0 {
		return nil
	}
	for _, p := range writtenPaths(value) {
		chain, ok := in.walk(append(append([]string(nil), segs...), ir.PathSegments(p)...))
		if !ok {
			continue
		}
		c := chain[len(chain)-1].canon
		for i := range in.push {
			l := &in.push[i]
			if l.event && (!l.based || in.eventHold) && (c == "" || pathUnder(l.node.canon, c)) {
				return notRunningErr(l.key)
			}
		}
	}
	return nil
}

// holdEvents marks every instance's event: baselines stale: the controller
// stepped down, and a later write is not safe until a push has looked again.
func (t *Tags) holdEvents() {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, in := range t.instList {
		if len(in.push) > 0 {
			in.eventHold = true
		}
	}
}

// notDeliveredErr refuses an outside write that would set a both: leaf whose
// peer value has not been read in this leadership. Caller holds t.mu.
func (in *instInfo) notDeliveredErr(segs []string, value any) error {
	for _, p := range writtenPaths(value) {
		chain, ok := in.walk(append(append([]string(nil), segs...), ir.PathSegments(p)...))
		if !ok {
			continue
		}
		c := chain[len(chain)-1].canon
		for i := range in.push {
			l := &in.push[i]
			if l.both && !in.lead[l.dkey] && (c == "" || pathUnder(l.node.canon, c)) {
				return fmt.Errorf("%s has not been read from the peer yet: a both: member takes a write once its driver has delivered it: %w", l.key, ErrNotDelivered)
			}
			if l.event && (!l.based || in.eventHold) && (c == "" || pathUnder(l.node.canon, c)) {
				return notRunningErr(l.key)
			}
		}
	}
	return nil
}

// deliveredLocked is what a delivery did to the push state: the keys it
// delivered (now) and the value it leaves (nv). A both: leaf in flight that
// the peer now shows at its command is accepted, and one the peer shows
// otherwise keeps showing the command; a refused leaf the peer shows at the
// refused value is accepted after all; a both: leaf whose command was handed
// over and accepted and which the peer now shows otherwise is the peer's
// again, so it is unwritten; a read-back delivered for the first time in this
// leadership is adopted. Returns the value with any adoption or hold, and
// whether either was made. Caller holds t.mu.
func (t *Tags) deliveredLocked(in *instInfo, now []bool, nv ir.Value) (ir.Value, bool) {
	adopted := false
	first := in.firstNow[:0]
	for i, d := range now {
		if d && !in.lead[i] {
			in.lead[i] = true
			first = append(first, i)
		}
	}
	in.firstNow = first
	for i := range in.push {
		l := &in.push[i]
		if l.both && now[l.dkey] {
			a, ok := valueAt(nv, l.idx)
			if !ok {
				continue
			}
			l.peer, l.hasPeer = a, true
			switch {
			case l.hold:
				if l.accepts(a, l.cmd) {
					t.watchLeaf(l, false, false)
					continue
				}
				if m, ok := setAt(nv, l.idx, l.cmd); ok {
					nv, adopted = m, true // in flight: the leaf shows the command
				}
			case l.refused:
				if l.accepts(a, l.rval) {
					t.watchLeaf(l, false, false) // the peer took it after all
					l.cmd, l.atPeer = l.rval, true
				}
			case l.atPeer && !l.accepts(a, l.cmd):
				l.atPeer = false // the peer moved off it
			case l.written && !l.pend && !l.accepts(a, l.cmd):
				l.written = false
				t.pushRev++
			}
			continue
		}
		switch {
		case l.rbKey >= 0 && !l.written && containsInt(first, l.rbKey):
			rv, ok := valueAt(nv, l.rbIdx)
			if !ok {
				continue
			}
			if m, ok := setAt(nv, l.idx, rv); ok {
				nv, adopted = m, true
			}
		}
	}
	return nv, adopted
}

func containsInt(s []int, v int) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// setAt returns v with the leaf at idx replaced, copying the containers on
// the way; ok is false when v has no such leaf.
func setAt(v ir.Value, idx []int, leaf ir.Value) (ir.Value, bool) {
	if len(idx) == 0 {
		return leaf, true
	}
	i := idx[0]
	switch v.Kind {
	case ir.TypeStruct:
		if i >= len(v.Fld) {
			return v, false
		}
		k, ok := setAt(v.Fld[i], idx[1:], leaf)
		if !ok {
			return v, false
		}
		out := v
		out.Fld = append([]ir.Value(nil), v.Fld...)
		out.Fld[i] = k
		return out, true
	case ir.TypeArray:
		if i >= len(v.Arr) {
			return v, false
		}
		k, ok := setAt(v.Arr[i], idx[1:], leaf)
		if !ok {
			return v, false
		}
		out := v
		out.Arr = append([]ir.Value(nil), v.Arr...)
		out.Arr[i] = k
		return out, true
	}
	return v, false
}

// forceReleasedLocked: forces on root went away and fs holds what remains
// (fs.actual: the value with no force at all). Each to: leaf a released
// force covered, and no remaining force does, goes back to its own value,
// the one it would hold with no force: the force counted as a write, so
// that value is sent, as a released forced output tag's is (naut-lead's
// rulings, 11-29). Two exceptions, decided here before the push looks:
//
//   - A leaf with a read-back that only a force wrote, while no read-back
//     has ever been delivered (its device offline since the start): its
//     own value is a placeholder seed, so it is unwritten again and nothing
//     is sent, now or when the device answers.
//   - An event: leaf (releaseEvent): never an unpressed event, never a
//     forced value latched in the device.
//
// Caller holds t.mu.
func (t *Tags) forceReleasedLocked(root string, fs *forceSet) {
	in := t.instanceOf(root)
	if in == nil || len(in.push) == 0 {
		return
	}
	var held []string
	whole := false
	for _, e := range fs.entries {
		if len(e.path) == 0 {
			whole = true
			break
		}
		if ec, ok := in.walk(e.path); ok {
			held = append(held, ec[len(ec)-1].canon)
		}
	}
	for i := range in.push {
		l := &in.push[i]
		if !l.forced || whole {
			continue
		}
		covered := false
		for _, c := range held {
			covered = covered || pathUnder(l.node.canon, c)
		}
		if covered {
			continue
		}
		l.forced = false
		t.pushRev++
		if l.byForce && l.rbKey >= 0 && !in.got[l.rbKey].Load() {
			l.written, l.byForce = false, false
			continue
		}
		if !l.event {
			continue
		}
		own, ok := valueAt(fs.actual, l.idx)
		if !ok {
			continue
		}
		at := ir.Value{Kind: own.Kind} // what the device holds of ours: idle if nothing was handed over
		if l.hasSent {
			at = l.sent
		}
		switch releaseEvent(own, at) {
		case eventRebase:
			l.based, l.base, l.live, l.pinned = true, own, false, true
		case eventIdle:
			l.idleOnce = true
			l.based, l.base, l.live, l.pinned = true, own, false, true
		}
	}
}

// eventRelease is what releasing a force does to an event: leaf.
type eventRelease uint8

const (
	eventSendOwn eventRelease = iota // the push sends the own value, if it differs from what was sent
	eventRebase                      // nothing is sent: the baseline is pinned at the own value
	eventIdle                        // the idle value is sent once, then the baseline is pinned at the own value
)

// releaseEvent decides an event: leaf's release from its own value and
// what the device holds of ours (at), by two properties (naut-lead,
// 11-29), idle being FALSE for a BOOL and 0 for anything else:
//
//   - no latched force: a release never leaves a forced non-idle value in
//     the device that differs from the own value;
//   - no unpressed event: a release never sends a non-idle value.
//
// So: an idle own value, the push sends it if the device holds another (one
// falling edge); a non-idle own value is never sent: over an idle device or
// one holding that same value the baseline moves to it and nothing is sent,
// over another non-idle value idle is sent and the baseline moves to it.
// at is the last value a driver confirmed taking, so a forced value still
// in flight (or a push that failed) is no reason to send the own value
// again (Fable's re-check of #1537).
func releaseEvent(own, at ir.Value) eventRelease {
	switch {
	case isIdle(own):
		return eventSendOwn
	case isIdle(at), sameValue(&own, &at):
		return eventRebase
	}
	return eventIdle
}

// isIdle reports whether v is its type's idle value: FALSE, or 0.
func isIdle(v ir.Value) bool {
	z := ir.Value{Kind: v.Kind}
	return sameValue(&v, &z)
}

// newPushLeadership forgets every leaf's push state: a takeover's new
// leadership has written nothing and been delivered nothing.
func (t *Tags) newPushLeadership() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.instPush == 0 {
		return
	}
	for key, h := range t.heldBack {
		h.cmds = nil // the value stands; the last leadership's write commands nothing
		t.heldBack[key] = h
	}
	for _, in := range t.instList {
		for i := range in.lead {
			in.lead[i] = false
		}
		for i := range in.push {
			l := &in.push[i]
			l.written, l.byForce, l.forced, l.pend = false, false, false, false
			l.based, l.live, l.hasSent, l.pinned, l.idleOnce = false, false, false, false, false
			l.hold, l.refused, l.handed, l.hasPeer = false, false, false, false
			l.linkLost, l.atPeer, l.unsent = false, false, false
		}
	}
	t.watch = 0
	t.pushRev++
}

// rebaseEvents starts a new baseline for every event leaf (a driver asked for
// every output, a leadership resumed, a driver swapped in): what the device
// holds, the value last handed over successfully, or the baseline it had if
// none was. A change from there, on this very scan too, still goes out; a
// push that failed is no hand-over, so its change goes out again.
func (t *Tags) rebaseEvents() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.instPush == 0 {
		return
	}
	for _, in := range t.instList {
		for i := range in.push {
			if l := &in.push[i]; l.event && l.based {
				if l.hasSent && !l.pinned {
					l.base = l.sent
				}
				l.live = false
			}
		}
	}
	t.pushRev++
}

// instancePush brings the instance part of out (the push's map, which keeps
// what the last call put there) up to date and reports whether it changed.
// An instance is looked at again only when its value or the push state moved.
// Where an outside write is held back from this push (heldBack, outside.go),
// it carries what the programs left there, and the next one looks again.
func (t *Tags) instancePush(out nio.Values) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.instPush == 0 {
		return false
	}
	all := t.pushRev != t.pushSeen
	t.pushSeen = t.pushRev
	changed := false
	for _, in := range t.instList {
		if len(in.push) == 0 {
			continue
		}
		tv, key, ok := t.lookupLocked(in.name)
		if !ok {
			continue
		}
		root := tv.v
		h, kept := t.heldBack[key]
		if kept {
			root = t.underHeldBackLocked(key, tv, h)
			t.pushRev++
		}
		if !all && in.pushLooked && tv.gen == in.pushGen && !in.eventHold && !kept {
			continue
		}
		in.pushLooked, in.pushGen = true, tv.gen
		in.eventHold = false
		for i := range in.push {
			l := &in.push[i]
			cur, ok := valueAt(root, l.idx)
			inc := ok && l.written // a both: leaf is written only once delivered
			if l.both {
				cur = l.cmd
			}
			if l.event && ok {
				if l.idleOnce {
					// A release's idle (releaseEvent): handed over once,
					// then the pinned baseline holds the own value back.
					l.idleOnce = false
					idle := ir.Value{Kind: cur.Kind}
					out[l.key] = plain(idle)
					changed = true
					l.inc, l.last = true, idle
					continue
				}
				switch {
				case !l.based:
					l.based, l.base, l.live = true, cur, false
				case !l.live && !sameValue(&cur, &l.base):
					l.live, l.pinned = true, false
				}
				inc = inc && l.live
			}
			switch {
			case !inc:
				if l.inc {
					delete(out, l.key)
					changed = true
				}
			case !l.inc || !sameValue(&cur, &l.last) || (l.both && l.fillRev != l.wrev):
				if cur.Kind == ir.TypeStruct || cur.Kind == ir.TypeArray {
					out[l.key] = cur
				} else {
					out[l.key] = plain(cur)
				}
				changed = true
			}
			if inc && l.both && l.fillRev != l.wrev {
				// A new command: the driver is to send it even if it
				// repeats the value last sent (the peer may have moved
				// off it since).
				t.newCmds = append(t.newCmds, l.key)
			}
			l.inc, l.last = inc, cur
			if inc && l.both {
				l.fillRev = l.wrev
			}
		}
	}
	return changed
}

// instancePushed: the push instancePush filled was handed over. A both:
// command in it is no longer pending, unless a newer one came while the
// driver had it; an event leaf in it is what the device now holds. taken,
// when not nil, says which keys were handed over: a push some children of
// an io.Multi failed was still taken by the others (#1497), and only the
// failing children's leaves stay unhanded.
//
// A both: command handed over for the first time starts its in-flight
// bound at now: the moment the driver's WriteOutputs returned (the
// runtime's clock), not the scan's start.
func (t *Tags) instancePushed(taken func(key string) bool, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, in := range t.instList {
		for i := range in.push {
			l := &in.push[i]
			if l.refused && l.unsent && taken == nil {
				// A driver takes pushes again: the command no push took
				// gets its go (the next write of it is a command).
				t.watchLeaf(l, false, false)
				l.unsent = false
				t.pushRev++
				continue
			}
			if !l.inc || taken != nil && !taken(l.key) {
				continue
			}
			if l.both && l.fillRev == l.wrev {
				l.pend = false
				if l.hold && !l.handed {
					l.handed, l.handedAt = true, now
				}
			}
			if l.event {
				l.sent, l.hasSent = l.last, true
			}
		}
	}
}

// Refusal is one both: command the peer did not show within its bound, for
// the runtime's once-per-refusal log line.
type Refusal struct {
	Key    string        // "P101.SpeedSP"
	Asked  any           // the command
	Shows  any           // what the peer showed last; nil if nothing yet
	Within time.Duration // the bound
	// Unsent: no push took the command at all (twice the bound passed
	// with every push failing or held back).
	Unsent bool
}

// bothTick is the scan's look at the both: leaves in flight or refused, at
// now (the runtime's clock), before the scan's read. A hold whose bound has
// passed since its hand-over (or twice the bound since the command, when no
// push ever took it) ends: if its connection dropped during the flight and
// is back, the write may have been lost to the outage, so the leaf is
// re-armed (unwritten: the next write goes out); otherwise it is refused at
// its command (the leaf shows the peer's value again; returned for the
// log). A refused leaf whose connection companion goes FALSE to TRUE is
// re-armed, once per return.
func (t *Tags) bothTick(now time.Time) []Refusal {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.watch == 0 {
		return nil
	}
	var out []Refusal
	for _, in := range t.instList {
		var root ir.Value
		var name string
		looked, moved := false, false
		for i := range in.push {
			l := &in.push[i]
			if !l.both || !l.hold && !l.refused {
				continue
			}
			if l.hold {
				on := l.online == "" || t.companionLocked(l.online)
				if !on {
					l.linkLost = true
				}
				if l.madeAt.IsZero() {
					l.madeAt = now
				}
				due := l.handed && now.Sub(l.handedAt) >= l.within ||
					!l.handed && now.Sub(l.madeAt) >= 2*l.within
				if !due {
					continue
				}
				lost := l.linkLost && on
				l.unsent = !l.handed
				l.written, l.pend = false, false
				t.pushRev++
				var r *Refusal
				if lost {
					t.watchLeaf(l, false, false) // lost to the outage: re-armed
				} else {
					t.watchLeaf(l, false, true)
					l.rval, l.onlineWas = l.cmd, on && l.online != ""
					r = &Refusal{Key: l.key, Asked: plain(l.cmd), Within: l.within, Unsent: l.unsent}
				}
				if l.hasPeer {
					if r != nil {
						r.Shows = plain(l.peer)
					}
					if !looked {
						if tv, n, ok := t.lookupLocked(in.name); ok {
							root, name, looked = t.liveLocked(n, tv), n, true
						}
					}
					if looked {
						if m, ok := setAt(root, l.idx, l.peer); ok {
							root, moved = m, true
						}
					}
				}
				if r != nil {
					out = append(out, *r)
				}
				continue
			}
			if l.online == "" {
				continue
			}
			on := t.companionLocked(l.online)
			if on && !l.onlineWas {
				t.watchLeaf(l, false, false) // the connection is back: re-armed, once
			}
			l.onlineWas = on
		}
		if moved {
			t.writeLocked(name, root)
		}
	}
	return out
}

// companionLocked reads a connection companion: TRUE only for a BOOL tag
// holding TRUE. Caller holds t.mu.
func (t *Tags) companionLocked(name string) bool {
	if name == "" {
		return false
	}
	tv, n, ok := t.lookupLocked(name)
	if !ok {
		return false
	}
	v := t.liveLocked(n, tv)
	return v.Kind == ir.TypeBool && v.B
}

// keepRefusedLocked: a program's commit of instance in just landed. A
// refused leaf it set to the refused value made no new command
// (markWrittenLocked), so the leaf shows what the peer showed, not the
// program's wish. A leaf whose outside write is still to become a command
// (heldBack.cmds) keeps that write: it is what the command will be. Caller
// holds t.mu, after markMaskWrittenLocked.
func (t *Tags) keepRefusedLocked(in *instInfo) {
	if t.watch == 0 {
		return
	}
	var root ir.Value
	var name string
	var waiting []heldCmd
	looked, moved := false, false
	for i := range in.push {
		l := &in.push[i]
		if !l.refused || !l.hasPeer {
			continue
		}
		if !looked {
			tv, n, ok := t.lookupLocked(in.name)
			if !ok {
				return
			}
			root, name, looked = t.liveLocked(n, tv), n, true
			waiting = t.heldBack[n].cmds
		}
		c, ok := valueAt(root, l.idx)
		if !ok || !l.accepts(c, l.rval) || l.accepts(c, l.peer) || commanded(waiting, l) {
			continue
		}
		if m, ok := setAt(root, l.idx, l.peer); ok {
			root, moved = m, true
		}
	}
	if moved {
		t.writeLocked(name, root)
	}
}
