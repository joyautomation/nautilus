package runtime

import (
	"sync/atomic"
	"time"

	"github.com/joyautomation/nautilus/lang/ir"
)

// scanView is one program's private window onto the shared tag store for
// the duration of a scan: its VAR_EXTERNAL set is copied in under one read
// lock (snapshot), the VM runs against the copy with no locking at all,
// and the values it changed are written back under one write lock
// (commit). Two things follow:
//
//   - A scan still sees one consistent store — every external as of one
//     instant — and lands its results as one unit, which is what the old
//     global scan lock bought. But two tasks now run CONCURRENTLY, and a
//     fast task never waits behind a slow one; the only shared sections
//     are the two copies, microseconds each.
//   - The store only ever holds committed scans. A reader (observer,
//     server, Sparkplug) can never see a scan half-done, though it can see
//     task A's commit and then task B's between two reads of its own.
//
// A commit lands what the program ASSIGNED, at member and bit granularity:
// a tag the program wrote one member (or one bit of a word) of keeps every
// other member (or bit) as the store holds it at commit, so another task's
// commit of a sibling member or another bit that lands mid-scan survives
// (#578; see membermerge.go). Where an outside write (an operator's, a
// client's) landed mid-scan, the commit leaves what it wrote alone, even
// where the program assigned it too: the write stands as if made just after
// the scan (#1936; see outside.go). Two tasks assigning the same tag or the
// same member resolve by commit order, last wins — the same rule a
// scan-serialised runtime had, now at commit instead of scan granularity; and a
// read-modify-write of one member from two tasks can lose an update,
// exactly as on any PLC where tasks share globals. A program that needs an
// atomic cross-task counter owns the tag in one task.
//
// Stored values are immutable by convention (the VM copies before it
// mutates an aggregate, see ir.CopyValue), so the snapshot is a shallow
// copy with no allocation per scalar. A global block instance is the
// exception: the store keeps it live and copies writes into it, so the
// snapshot takes the view's own copy of it, refreshed only when it moved
// (instance_store.go), and the program that calls it steps a working
// instance of its own (globalinst.go).
type scanView struct {
	store *Tags
	vals  map[string]ir.Value
	// dirty is every tag the scan assigned: nil for a whole-tag assignment,
	// else the tag's writeMask (the members it assigned). masks keeps each
	// tag's mask from scan to scan, so marking allocates only the first
	// time a tag's member is written.
	dirty map[string]*writeMask
	masks map[string]*writeMask
	// snapGen is the store generation at the snapshot: a tag whose
	// generation is still at or below it has not changed since, so the
	// program's copy of its untouched members is current and it commits
	// whole, with no merge.
	snapGen uint64
	// alias maps a program's spelling of a tag to the store's when the two
	// differ only in case (#197: `VAR_EXTERNAL level` binds the manifest's
	// Level). vals and dirty are keyed by the store's spelling, so two POUs
	// that case one tag differently share one value within the scan. Empty
	// — and never consulted — while every program uses the declared
	// spelling, which keeps the scan path to the one map read it was.
	alias map[string]string
	// firstScan answers ir.ScanInfo for the scan in progress (Program.Run).
	firstScan bool
	// The ir.RedundancyInfo answers for the scan in progress (redstate.go).
	takeoverScan, hotTakeover, peerReady, hold bool
	takeovers                                  int64
	// calls are the global block instances the program calls, and owned
	// their working instances keyed by the store's spelling
	// (globalinst.go).
	calls []ownedCall
	owned map[string]*ownedInst
	// insts are the view's copies of the instances it reads but does not
	// call (instance_store.go), keyed by the store's spelling.
	insts map[string]*viewInst
	// scanning is set from the snapshot to the commit; outside is what
	// outside writes reached meanwhile, keyed by the store's spelling,
	// which the commit leaves as the store holds it (outside.go). Set, and
	// outside cleared, under the snapshot's read lock; outside is
	// otherwise only touched under the store's write lock.
	scanning atomic.Bool
	outside  map[string]*writeMask
	// pushed: this is the main program's view, whose commit the scan's
	// output push follows (heldBack, outside.go).
	pushed bool
}

func newScanView(store *Tags) *scanView {
	v := &scanView{store: store, vals: map[string]ir.Value{}, dirty: map[string]*writeMask{}, masks: map[string]*writeMask{}, alias: map[string]string{},
		owned: map[string]*ownedInst{}, insts: map[string]*viewInst{}}
	store.mu.Lock()
	store.views = append(store.views, v)
	store.mu.Unlock()
	return v
}

// snapshot copies the named externals in. A name the store does not hold
// yet is left out; a read of it falls through to the store (and an
// UndefinedTagError, as before).
func (v *scanView) snapshot(names []string) {
	if v.pushed && (v.store.pushing.Load() || v.store.hasHeldBack.Load()) {
		// The last scan never came to its push: a panic, or a Program.Run
		// outside a scan.
		v.store.closePush()
		v.store.commandHeldBack()
	}
	for k := range v.vals {
		delete(v.vals, k)
	}
	v.store.mu.RLock()
	v.snapGen = v.store.gen
	clear(v.outside)
	v.scanning.Store(true)
	for _, name := range names {
		if tv, ok := v.store.vals[name]; ok {
			if tv.isInst() {
				v.vals[name] = v.instanceLocked(name, tv)
			} else {
				v.vals[name] = tv.v
			}
			continue
		}
		key, ok := v.alias[name]
		if !ok {
			// Resolved once, then remembered: a tag never changes the
			// spelling it is stored under.
			if key, ok = v.store.fold[ir.NameKey(name)]; ok {
				v.alias[name] = key
			}
		}
		if ok {
			if tv := v.store.vals[key]; tv.isInst() {
				v.vals[key] = v.instanceLocked(key, tv)
			} else {
				v.vals[key] = tv.v
			}
		}
	}
	if len(v.calls) > 0 {
		v.snapshotOwned()
	}
	v.store.mu.RUnlock()
}

// storeKeyLocked is the store's spelling of name (#197), as snapshot
// resolves it. The caller holds store.mu.
func (v *scanView) storeKeyLocked(name string) string {
	if _, ok := v.store.vals[name]; ok {
		return name
	}
	if key, ok := v.alias[name]; ok {
		return key
	}
	if key, ok := v.store.fold[ir.NameKey(name)]; ok {
		v.alias[name] = key
		return key
	}
	return name
}

// commit writes every assigned external back as one unit. Equal values are
// suppressed and generations stamped by writeLocked, exactly as a direct
// write would be. A tag the program assigned only members of is merged
// onto what the store holds now when it changed since the snapshot, or is
// forced or substituted (merged onto its live value, so the forced or
// substituted members do not leak into what the tag returns to when the
// force or substitute ends); see membermerge.go and substitute.go.
func (v *scanView) commit() {
	if len(v.dirty) == 0 && len(v.owned) == 0 {
		if v.pushed {
			// Under the lock, so no outside write looks at one of the two
			// before this and at the other after it.
			v.store.mu.RLock()
			v.store.pushing.Store(true)
			v.scanning.Store(false)
			v.store.mu.RUnlock()
		}
		return // Run closes the view to outside writes
	}
	v.store.mu.Lock()
	if v.pushed {
		v.store.pushing.Store(true)
	}
	v.scanning.Store(false)
	if len(v.owned) > 0 {
		v.commitOwned()
	}
	for name, m := range v.dirty {
		val := v.vals[name]
		if in := v.store.instanceOf(name); in != nil {
			// An instance always merges onto the stored value, and its
			// read-only members keep what the store holds whatever the
			// program assigned (instance.go).
			if cur, key, ok := v.store.lookupLocked(name); ok {
				base := v.store.writeBase(key, cur)
				if m != nil && !m.all {
					val = m.merge(base, val)
				}
				val = in.stripReadOnly(val, base)
			}
			prog, outside := val, (*writeMask)(nil)
			if len(v.outside) > 0 {
				if _, key, ok := v.store.lookupLocked(name); ok {
					outside = v.outside[key]
				}
				val = v.keepOutsideLocked(name, val)
			}
			var later []heldCmd
			if !v.pushed {
				later = v.store.landLocked(name, prog, m, outside)
			}
			v.store.writeLocked(name, val)
			// What the program assigned is written in this leadership,
			// the value it already held included (instance_push.go).
			v.store.markMaskWrittenLocked(in, m, prog, outside, v.pushed, later)
			v.store.keepRefusedLocked(in)
			if m != nil {
				m.reset()
			}
			delete(v.dirty, name)
			continue
		}
		if m != nil && !m.all {
			if cur, key, ok := v.store.lookupLocked(name); ok && (cur.gen > v.snapGen || cur.forced || cur.substituted) {
				val = m.merge(v.store.writeBase(key, cur), val)
			}
		}
		prog, outside := val, (*writeMask)(nil)
		if len(v.outside) > 0 {
			if _, key, ok := v.store.lookupLocked(name); ok {
				outside = v.outside[key]
			}
			val = v.keepOutsideLocked(name, val)
		}
		if !v.pushed {
			v.store.landLocked(name, prog, m, outside)
		}
		if m != nil {
			m.reset()
		}
		v.store.writeLocked(name, val)
		delete(v.dirty, name)
	}
	v.store.mu.Unlock()
}

// ir.Host — what the VM sees during the scan.

func (v *scanView) ReadGlobal(name string) (ir.Value, error) {
	if len(v.alias) > 0 {
		if key, ok := v.alias[name]; ok {
			name = key
		}
	}
	if val, ok := v.vals[name]; ok {
		return val, nil
	}
	return v.store.ReadGlobal(name)
}

func (v *scanView) WriteGlobal(name string, val ir.Value) error {
	if len(v.alias) > 0 {
		if key, ok := v.alias[name]; ok {
			name = key
		}
	}
	if len(v.owned) > 0 && v.writeOwned(name, val) {
		return nil
	}
	v.vals[name] = val
	if m := v.dirty[name]; m != nil {
		m.all = true // keep the mask: commit resets what it marked
	} else {
		v.dirty[name] = nil
	}
	return nil
}

// WriteGlobalMember is the VM's optional ir.MemberWriter: an assignment
// into part of a global — a member, an element, or bits of an integer
// (path.Bits). The view holds the new whole value, as for WriteGlobal, and
// records the path, so commit lands only what the program assigned.
func (v *scanView) WriteGlobalMember(name string, val ir.Value, path ir.MemberPath) error {
	if len(v.alias) > 0 {
		if key, ok := v.alias[name]; ok {
			name = key
		}
	}
	if len(v.owned) > 0 && v.writeOwned(name, val) {
		return nil
	}
	v.vals[name] = val
	m, ok := v.dirty[name]
	if ok && m == nil {
		return nil // the whole tag is already the program's this scan
	}
	if !ok {
		if m = v.masks[name]; m == nil {
			m = &writeMask{}
			v.masks[name] = m
		}
		v.dirty[name] = m
	}
	m.mark(val, path)
	return nil
}

// WriteGlobalInOut is the VM's optional ir.InOutWriter: the copy-back of a
// VAR_IN_OUT pin bound to a global, with what the block assigned on this
// call. For a struct instance (instance.go) only those parts are the
// program's this scan, so a block that only reads the instance commands
// nothing and an operator's mid-scan write to a member it did not assign
// survives (docs/design/one-struct-model.md §2.4). Every other global keeps
// the old rule, the pin's part whole, which is what the VM does for a host
// without this method (design question 7: plain structs are unchanged).
func (v *scanView) WriteGlobalInOut(name string, whole ir.Value, base ir.MemberPath, assigned []ir.MemberPath, all bool) error {
	pinWhole := func() error {
		if base.Len() == 0 && base.Bits() == 0 {
			return v.WriteGlobal(name, whole)
		}
		return v.WriteGlobalMember(name, whole, base)
	}
	if v.store.instanceOf(name) == nil || all {
		return pinWhole()
	}
	for _, p := range assigned {
		j, ok := base.Join(p)
		if !ok {
			return pinWhole()
		}
		if err := v.WriteGlobalMember(name, whole, j); err != nil {
			return err
		}
	}
	return nil
}

func (v *scanView) NowMs() int64 { return v.store.NowMs() }

// DivZero forwards the VM's optional ir.DivZeroCounter to the store, so a
// division by zero inside a task still shows in ScanStats.DivZero. Any
// optional Host extension the VM looks for must be forwarded here: the
// view is the Host now, and a type assertion on it finds only what it
// implements.
func (v *scanView) DivZero() { v.store.DivZero() }

// Now forwards the VM's optional ir.WallClock: LOCAL_TIME.
func (v *scanView) Now() time.Time { return v.store.Now() }

// SetWallClock forwards the optional ir.WallClockSetter: SET_CLOCK.
func (v *scanView) SetWallClock(t time.Time) error { return v.store.SetWallClock(t) }

// PostRead, PostWrite and Poll forward the VM's optional ir.Channels: the
// READ and WRITE blocks. A store without channels refuses every post with
// ir.CommNoChannel.
func (v *scanView) PostRead(channel, variable string, shape ir.Value, elem string) (int64, int) {
	return v.store.comm.PostRead(channel, variable, shape, elem)
}

func (v *scanView) PostWrite(channel, variable string, data ir.Value, elem string) (int64, int) {
	return v.store.comm.PostWrite(channel, variable, data, elem)
}

func (v *scanView) Poll(ticket int64) (ir.CommResult, bool) { return v.store.comm.Poll(ticket) }

// FirstScan is the VM's optional ir.ScanInfo: FIRST_SCAN().
func (v *scanView) FirstScan() bool { return v.firstScan }
