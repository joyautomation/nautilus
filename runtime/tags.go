// Package runtime is the heart of nautilus: a fixed-interval scan loop that
// hosts an IEC 61131-3 program on a virtual machine, binding field I/O and
// operator values through a shared tag store — the same model a real PLC
// uses. Pure stdlib. Bring your own I/O driver, redundancy, and HMI.
package runtime

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/joyautomation/nautilus/lang/ir"
)

// Tags is the ir.Host for the program's virtual machine: every VAR_EXTERNAL
// reference resolves here by name. The runtime writes field inputs before
// each scan and reads outputs after; operator commands write between scans.
// Safe for concurrent use.
//
// # Write generations
//
// Every stored value carries the store GENERATION at which it was last
// CHANGED — a single counter, bumped once per value-changing write, never
// per read. Two facts follow, and everything downstream is built on them:
//
//   - A write that stores a value EQUAL to the one already there is a
//     no-op: the counter does not move and the tag keeps the value (and the
//     backing arrays) it already had. The tag store holds values, not
//     deliveries, so re-delivering the same reading is not an event.
//   - Therefore "this tag's generation is the one I saw last time" means
//     "this tag has not changed since", with no comparison of the values
//     themselves — including no deep-compare of a 46-member UDT.
//
// That turns the three per-scan/per-tick sweeps that used to walk every tag
// and every member into pointer-cheap integer comparisons:
//
//	Scan()      skips WriteOutputs entirely when no output tag moved
//	Sparkplug   skips RBE's struct deep-compare for a metric that did not move
//	observers   can take a snapshot only when Generation() advanced
//
// Generations are per-STORE, not per-tag ordinals: they are comparable for
// equality (did this tag change?) and for ordering (which write came
// first?), but they are not a change count. Nothing may assume gen+1 is the
// next write to the same tag.
//
// The equality that suppresses a write is deliberately conservative — see
// sameValue: two struct values are equal only when they share the same
// StructDef, and a function-block instance is never equal to anything,
// because an FB is identity (its retained frame), not a value.
type Tags struct {
	// wallOff is SET_CLOCK's offset on the wall clock (ns); see SetWallClock.
	wallOff atomic.Int64
	// comm serves the programs' READ and WRITE blocks (channels.go); nil
	// when the runtime has no channels.
	comm *commHub
	// red is a pair's redundancy state the system functions read
	// (redstate.go); all zero outside a pair.
	red redState
	// switching: a planned switchover is under way (switch.go): writes,
	// forces and substitutes from outside the programs are refused
	// (ErrSwitching). Set under mu, read under it.
	switching atomic.Bool
	// takenOver is a pair's write gate (#1788, Runtime.takenOver): it
	// answers nil once this runtime's takeover has run for the
	// coordinator's current term and the lease is still held, else
	// ErrTakeoverPending. Nil without a coordinator (no gate). Set once by
	// New. It reads an atomic snapshot and asks the coordinator, whose
	// answers take at most a short read lock with no I/O under it
	// (leader.Elector's e.mu), never leadMu, so it is safe under mu.
	takenOver func() error
	mu        sync.RWMutex
	vals      map[string]*tagVal
	// views are the programs' scan views, for an outside write to find the
	// scans in progress; heldBack is what this scan's push carries for
	// output tags where an outside write stands in the store instead
	// (outside.go). Both under mu; hasHeldBack says, without the lock,
	// that heldBack holds something. pushing is the push window: set by
	// the main program's snapshot, cleared once the push has read its
	// values (closePush), both under mu's read lock.
	views       []*scanView
	heldBack    map[string]heldBack
	hasHeldBack atomic.Bool
	pushing     atomic.Bool
	// fold maps ir.NameKey(name) to the spelling a tag was created under.
	// Tag names are IEC identifiers, so they are case-insensitive (#197):
	// a lookup that misses vals exactly falls back here, and a write in
	// another casing lands on the existing tag. The stored spelling — the
	// manifest's, or the first program's to declare it — is what Snapshot,
	// the API and Sparkplug show. An exact hit (every program and driver
	// using the declared spelling) never touches this map.
	fold map[string]string
	// types maps ir.NameKey(tag) to the tag's declared type, for every tag
	// a program binds or the manifest types. An operator's or a test's
	// write goes through it (ir.SetFieldTyped), whole tag or member path:
	// an enumeration (#238) takes a member name ("Run") or its integer and
	// lands as the NAMED value, as a program's assignment does — at any
	// depth (#247) — and an array index counts from the declared lower
	// bound. Set once in New, read-only after.
	types map[string]*ir.Type
	// ranges maps ir.NameKey(tag) to the bounds an external write must
	// stay inside (TagMeta.Min/Max, #718). Set once in New, read-only
	// after; only Write consults it.
	ranges map[string]TagRange
	// paramNote, when set, hears each external write that landed: the
	// parameters' edit attribution (#718). Set once in New.
	paramNote func(path, by string, val any)
	// divZero counts every integer or REAL division (or MOD) by zero the
	// VM has evaluated against this store, controller-wide, since start
	// (ir.DivZeroCounter). Surfaced as ScanStats.DivZero.
	divZero atomic.Uint64
	// gen is the store's write generation: bumped once per write that
	// actually changes a value, and stamped into that tag's tagVal.
	gen uint64
	// keyGen changes whenever the SET of tag names changes (a tag is
	// created). names caches the sorted key set; namesGen records the
	// keyGen it was built from, so the sort happens once per shape change
	// rather than once per publish tick.
	keyGen   uint64
	names    []string
	namesGen uint64
	// outGen is gen as of the last change to a tag flagged as a driver
	// OUTPUT, and outNames is the flag's registry (see markOutputs). The
	// flag rides in the tagVal the write already loaded, so "did any output
	// move?" is one field read per write instead of a sweep of thousands of
	// names per scan.
	outGen   uint64
	outNames map[string]struct{}
	// clock backs NowMs. Nil = wall clock; a Runtime built with
	// Options.Clock sets it once at construction, before any scan runs.
	clock Clock
	// forces is the force table, keyed by ROOT tag (see force.go); a tag
	// in it carries tagVal.forced so the write path pays one bool read for
	// the feature. forceRev bumps on every change to the table.
	forces   map[string]*forceSet
	forceRev uint64
	// forceSeq numbers each force set, so one can be told from another (UnforceIf).
	forceSeq uint64
	// subs is the substitute table, keyed by ROOT tag (see substitute.go),
	// with tagVal.substituted beside it as for forces. subRev bumps on
	// every change to the table (under mu; atomic so SubstituteRevision,
	// read once per alarm per scan, takes no lock).
	subs   map[string]*subSet
	subRev atomic.Uint64
	// The substitute companions and the expiry pulse (substitute_expiry.go):
	// each substitutable root's __Substituted flag, the resource-wide
	// flags' stored names ("" when undeclared), the pulse, and subBusy,
	// which a scan loads to skip the substitute step when there is
	// nothing to time.
	subComp                      []subCompanion
	subUnackedTag, subExpiredTag string
	// subFaultTag is __Substitute_Fault's stored name; subLoadFault is
	// set while the last retain load failed, subValueFault while it
	// refused a tag's saved value (substitute_retain.go).
	subFaultTag   string
	subLoadFault  bool
	subValueFault bool
	// subSaveFault is set while a stop or acknowledgement the API took
	// is not yet saved (substitute_durable.go).
	subSaveFault bool
	// subSyncFault is set while a takeover's catch-up of the
	// operator-intent log has not succeeded (substitute_intent.go).
	subSyncFault       bool
	pulseOn, pulseSeen bool
	pulseAt            time.Duration
	subBusy            atomic.Bool
	// inst are the instances, by ir.NameKey of the name (instance.go). Set
	// once in New, read-only after.
	inst     map[string]*instInfo
	instList []*instInfo // inst in declaration order, for each delivery
	// instPush counts the instances' to: and both: leaves (set in New);
	// pushRev moves whenever their push state does, and pushSeen is the
	// pushRev the last push looked at (instance_push.go). Under mu.
	instPush          int
	pushRev, pushSeen uint64
	// watch counts the both: leaves in flight or refused, which the scan's
	// bothTick looks at (instance_push.go). Under mu.
	watch int
	// newCmds are the both: leaves the last push handed as new commands
	// (takeForgets). Under mu.
	newCmds []string
	// rearm are the driver outputs a front-door write asked for again at
	// the value they hold (rearm.go): the next push has the driver forget
	// what it last sent of each, so the value goes out again. A set, so
	// repeated writes before a push forget once. Under mu.
	rearm map[string]struct{}
	// rearmSeq is rearm as the mutant rearm_per_write keeps it: one entry
	// per write. Under mu.
	rearmSeq []string
}

// tagVal is one stored tag: its value and the store generation at which
// that value was last changed. Held BY POINTER in the map: a tagVal is over
// 100 bytes, and a store with thousands of tags spent more of every scan
// copying entries in and out of the map than doing anything with them. The
// pointed-to value is mutated only under t.mu, and every reader copies what
// it needs out before releasing the lock.
type tagVal struct {
	// v is the value, but for a block instance (Kind TypeFB, FB nil) see
	// liveFB, which only instance_store.go touches.
	v      ir.Value
	liveFB *ir.FBInstance
	gen    uint64
	out    bool // this tag is bound to a driver output; see Tags.outGen
	forced bool // the tag has an entry in Tags.forces; see force.go
	// substituted: the tag has an entry in Tags.subs; see substitute.go
	substituted bool
	// owned: a substitute companion, which only the runtime sets. A write
	// to it from anyone else is refused (Tags.Write, Force) or dropped (a
	// program's), as a write to a forced tag is. See substitute_expiry.go.
	owned bool
	// releases: the takeover hold's release tag (hold.go). The program
	// writes it; a write or a force from anyone else is refused.
	releases bool
	// computed: an instance's combined companion (InstanceDef.Online), which
	// the runtime writes after each delivery. An outside write is refused; a
	// force holds it, as it holds any input, so an alarm on it can be tried.
	computed bool
	// held: an output seeded at its type's zero (no init:) that nothing has
	// written yet. The logic and every reader see the zero; readMany, the
	// driver push, leaves it out until the first write. See Tags.hold.
	held bool
}

// Sample is a tag's value together with the store generation it was written
// at — what SnapshotInto hands a consumer that wants to skip unchanged tags
// without comparing their values. See Tags' "Write generations".
type Sample struct {
	Value ir.Value
	Gen   uint64
}

func NewTags() *Tags {
	return &Tags{vals: make(map[string]*tagVal), fold: make(map[string]string)}
}

// lookupLocked finds a tag by name, case-insensitively: an exact hit first,
// then the fold index. It returns the tag and the name it is stored under.
// Caller holds t.mu (either mode).
func (t *Tags) lookupLocked(name string) (*tagVal, string, bool) {
	if tv, ok := t.vals[name]; ok {
		return tv, name, true
	}
	if k, ok := t.fold[ir.NameKey(name)]; ok {
		return t.vals[k], k, true
	}
	return nil, name, false
}

// Canonical returns the spelling a tag is stored under — the name every
// reader is shown — and whether such a tag exists. Tag names are
// case-insensitive: Canonical("level") is "Level" for a tag declared Level.
func (t *Tags) Canonical(name string) (string, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	_, k, ok := t.lookupLocked(name)
	return k, ok
}

func (t *Tags) ReadGlobal(name string) (ir.Value, error) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	v, _, ok := t.lookupLocked(name)
	if !ok {
		return ir.Value{}, &UndefinedTagError{name}
	}
	return v.value(), nil
}

// WriteGlobal stores a whole tag as a program's assignment would: it is the
// programs' and the runtime's side of the store. A Go host that writes a tag
// from outside (a button handler, a web form) uses Set, SetReal, SetBool,
// SetPath or Write instead: those stand when they land while a scan runs,
// where a WriteGlobal is overwritten if that scan's program assigns the tag.
func (t *Tags) WriteGlobal(name string, v ir.Value) error {
	t.lockWrite()
	t.landLocked(name, v, nil, nil, false)
	t.writeLocked(name, v)
	t.mu.Unlock()
	return nil
}

// writeLocked is the single point every store write funnels through: it
// suppresses a write that would not change the value, and otherwise stamps
// the new value with a fresh generation. Reports whether the store changed.
// Caller holds t.mu.
func (t *Tags) writeLocked(name string, v ir.Value) bool {
	if cur, key, ok := t.lookupLocked(name); ok {
		name = key
		if cur.owned {
			return false
		}
		if cur.substituted {
			// A substituted input: what the writer delivered becomes its
			// LIVE value, and the substitutes are laid over it, under any
			// force (the force's actual is the substituted view). See
			// substitute.go.
			ss := t.subs[name]
			ss.live, ss.wrote = v, true
			v = ss.apply(v)
		}
		if cur.forced {
			// A forced tag: what the writer asked for becomes the tag's
			// ACTUAL value, and the forces are laid back over it — see
			// force.go. Re-applying the same forced value is a no-op below,
			// like any other unchanged write.
			fs := t.forces[name]
			fs.actual, fs.wrote = v, true
			v = fs.apply(v)
		}
		return t.storeLocked(name, cur, v)
	}
	t.keyGen++
	_, out := t.outNames[name] // a tag registered before it existed
	t.gen++
	if out {
		t.outGen = t.gen
	}
	t.vals[name] = newTagVal(v, t.gen, out)
	if t.fold == nil {
		t.fold = map[string]string{}
	}
	t.fold[ir.NameKey(name)] = name
	return true
}

// storeLocked stores v into an existing tag unless it equals what is there,
// stamping a fresh generation when it changes. Caller holds t.mu.
func (t *Tags) storeLocked(name string, cur *tagVal, v ir.Value) bool {
	if inst, changed := storeInstLocked(cur, v); inst {
		if !changed {
			return false
		}
	} else {
		if cur.held {
			// The first write of a held output, whatever it writes — the
			// zero it already holds included — is what the driver has
			// been waiting for: it was absent from every push until now,
			// so it is a change.
			cur.held = false
		} else if sameStoredValue(&cur.v, &v) {
			if cur.out && mutRuntime("rearm_program_writes") {
				t.addRearmLocked(name)
			}
			return false
		}
		cur.v = v
	}
	t.gen++
	cur.gen = t.gen
	if cur.out {
		t.outGen = t.gen
	}
	return true
}

// DeclaredOutputName is the declared spelling of an output named name in
// any case ("cmd" for the declared "Cmd"), or name unchanged. A write that
// creates an output no scan has written yet stores it under this spelling,
// so the tag keeps its declared name and its output flag (outNames is keyed
// by the declared spelling) whatever case the writer used.
func (t *Tags) DeclaredOutputName(name string) string {
	if d, ok := t.DeclaredOutput(name); ok {
		return d
	}
	return name
}

// DeclaredOutput is the declared spelling of an output named name in any
// case, and whether name names one. Names are folded with ir.NameKey, as
// every other lookup in the store folds them: strings.EqualFold does not
// see the dotless ı of "Pumpınlet" as the I of pumpInlet, which NameKey
// does, so a write could create the output under the writer's spelling
// and drop its output flag (#619).
func (t *Tags) DeclaredOutput(name string) (string, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if _, ok := t.outNames[name]; ok {
		return name, true
	}
	k := ir.NameKey(name)
	for n := range t.outNames {
		if ir.NameKey(n) == k {
			return n, true
		}
	}
	return "", false
}

// markOutputs registers the tags the runtime hands to the driver, so a write
// to one of them can stamp outGen without anyone sweeping the output list.
// Names that do not exist yet are remembered and flagged when created.
func (t *Tags) markOutputs(names []string) {
	if len(names) == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.outNames == nil {
		t.outNames = make(map[string]struct{}, len(names))
	}
	for _, n := range names {
		t.outNames[n] = struct{}{}
		if tv, ok := t.vals[n]; ok && !tv.out {
			tv.out = true
			// Whatever it holds now is a value the driver has not been told
			// about, so the first scan after registration must send it.
			t.outGen = t.gen
		}
	}
}

// hold marks seeded outputs as not yet the driver's: each exists at the
// seed it was given, the logic reads and writes it like any tag, and
// readMany leaves it out of the driver push until its first write — by the
// logic, an operator, a force — clears the mark (storeLocked). The seed is
// the zero an IEC variable starts at, not a command: an output with no
// init: used to be absent until the logic wrote it, and a driver is handed
// it no earlier now (nautilus#696). Names that do not exist are ignored.
func (t *Tags) hold(names []string) {
	if len(names) == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, n := range names {
		// Folded: a seed may have landed under another spelling of the name.
		if tv, _, ok := t.lookupLocked(n); ok {
			tv.held = true
		}
	}
}

// outputGeneration returns the store generation as of the last change to any
// registered output tag — the whole "does the driver already hold this?"
// question, in one integer read.
func (t *Tags) outputGeneration() uint64 {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.outGen
}

// Generation returns the store's current write generation — a counter that
// advances on every write that changes a value and on no other event. A
// consumer that recorded it earlier knows, by comparing, whether ANY tag has
// changed since, which is enough to skip a whole snapshot. See Tags' "Write
// generations" for the guarantees.
func (t *Tags) Generation() uint64 {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.gen
}

// NameGeneration returns a counter that changes whenever the SET of tag
// names changes — i.e. when a tag is created. It does NOT move when a tag's
// value changes.
//
// A consumer that caches anything derived from the tag set — a sorted name
// list, a per-tag rule table, metric-to-device buckets — rebuilds that cache
// exactly when this number moves, and never once per tick "just in case".
func (t *Tags) NameGeneration() uint64 {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.keyGen
}

// TagGeneration returns the generation at which one tag last changed, and
// whether the tag exists. Equal generations mean the tag holds the very same
// value — no comparison of the values needed.
func (t *Tags) TagGeneration(name string) (uint64, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if v, _, ok := t.lookupLocked(name); ok {
		return v.gen, true
	}
	return 0, false
}

// setMany applies one driver delivery under a SINGLE lock: for each name in
// order, the value the driver delivered, coerced exactly as setAny does.
// Names absent from in are left alone. Returns the store generation after
// the batch.
//
// The batching is the point: a 560-input controller used to take and release
// the store's write lock 560 times per scan, and the writes that changed
// nothing (most of them, most scans) still paid a map assignment of a
// 100-byte value. Now it is one lock, and an unchanged input costs one map
// lookup and a comparison.
// held, when set, is a partial read's held inputs by ir.NameKey: a
// combined companion over one of them is FALSE (writeOnlineLocked).
func (t *Tags) setMany(names []string, in map[string]any, held map[string]struct{}) uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, name := range names {
		v, ok := in[name]
		if !ok {
			continue
		}
		if iv, isIR := irValue(v); isIR {
			t.writeLocked(name, iv)
		}
	}
	for _, inst := range t.instList {
		t.deliverLocked(inst, in)
	}
	for _, inst := range t.instList {
		if len(inst.sets) > 0 {
			t.writeOnlineLocked(inst, held)
		}
	}
	return t.gen
}

// instancesOffline writes every instance's combined companions FALSE (its
// subsets too): the read failed, so whether its connections answer is
// unknown.
func (t *Tags) instancesOffline() {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, in := range t.instList {
		for _, s := range in.sets {
			t.writeLocked(s.Name, ir.BoolVal(false))
		}
	}
}

// writeOnlineLocked writes an instance's combined companions: each TRUE
// while every connection companion it reads holds TRUE (InstanceDef.Online,
// InstanceDef.Subsets). Caller holds t.mu, right after a delivery.
func (t *Tags) writeOnlineLocked(in *instInfo, held map[string]struct{}) {
	for _, s := range in.sets {
		all := true
		for _, c := range s.Of {
			if held != nil {
				if _, h := held[ir.NameKey(c)]; h {
					all = false // its value is the last one read, not news
					break
				}
			}
			tv, _, ok := t.lookupLocked(c)
			if !ok || tv.v.Kind != ir.TypeBool || !tv.v.B {
				all = false
				break
			}
		}
		t.writeLocked(s.Name, ir.BoolVal(all))
	}
}

// readMany fills dst with the named tags' driver-facing values under a
// SINGLE lock — compound values (UDTs, arrays) as ir.Value so typed drivers
// keep field names and integer widths, scalars as plain Go values. Names
// that do not exist, or are held (Tags.hold), are skipped, and dst is
// cleared of anything stale.
func (t *Tags) readMany(names []string, dst map[string]any) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	for _, name := range names {
		tv, _, ok := t.lookupLocked(name)
		if !ok || tv.held {
			delete(dst, name)
			continue
		}
		if tv.v.Kind == ir.TypeStruct || tv.v.Kind == ir.TypeArray {
			dst[name] = tv.v
		} else {
			dst[name] = plain(tv.value())
		}
	}
}

// irValue coerces one driver/config value to the ir.Value the store holds,
// with the same kind mapping setAny applies. ok is false for a Go type the
// store has no representation for, which is dropped rather than stored.
func irValue(v any) (ir.Value, bool) {
	switch x := v.(type) {
	case bool:
		return ir.BoolVal(x), true
	case float64:
		return ir.RealVal(x), true
	case int:
		return ir.RealVal(float64(x)), true
	case int64:
		return ir.IntVal(x), true
	case string:
		return ir.StringVal(x), true
	case ir.Value:
		return x, true
	}
	return ir.Value{}, false
}

// sameValue reports whether storing b over a would be a no-op — the
// comparison that decides whether the write generation advances.
//
// Conservative by construction: anything it cannot compare cheaply and
// exactly it calls DIFFERENT, so the only error it can make is to report a
// change that did not happen (a redundant publish, a redundant driver
// write), never to hide one. Two struct values must share the same
// StructDef pointer — equal field values under a different definition are a
// different tag shape, and keeping the old definition would silently rename
// members, and two function-block instances by their slots (one instance
// is never equal to itself: it may have changed in place).
func sameValue(a, b *ir.Value) bool { return sameValueAs(a, b, false) }

// sameStoredValue is the store's no-change test for a write: sameValue,
// except that between two different instances a shared nested block is
// unchanged. (A tag holding a block instance takes the same test in
// storeInstLocked, instance_store.go.)
func sameStoredValue(cur, v *ir.Value) bool {
	if cur.Kind == ir.TypeFB && v.Kind == ir.TypeFB && cur.FB != v.FB {
		return sameValueAs(cur, v, true)
	}
	return sameValue(cur, v)
}

// sameValueAs is sameValue; with stored set, one function-block instance
// IS equal to itself: between copies that may share a nested block neither
// changed (a global block instance's working and published copies,
// globalinst.go).
func sameValueAs(a, b *ir.Value, stored bool) bool {
	if a.Kind != b.Kind {
		return false
	}
	switch a.Kind {
	case ir.TypeBool:
		return a.B == b.B
	case ir.TypeReal:
		return a.F == b.F
	case ir.TypeInt, ir.TypeTime:
		// S is an enumeration member's name: a named value over the same
		// integer unnamed is a change (the name is what the HMI shows).
		return a.I == b.I && a.S == b.S
	case ir.TypeString:
		return a.S == b.S
	case ir.TypeArray:
		if len(a.Arr) != len(b.Arr) {
			return false
		}
		if sameBacking(a.Arr, b.Arr) {
			return true
		}
		for i := range a.Arr {
			if !sameValueAs(&a.Arr[i], &b.Arr[i], stored) {
				return false
			}
		}
		return true
	case ir.TypeStruct:
		if a.Struct != b.Struct || len(a.Fld) != len(b.Fld) {
			return false
		}
		if sameBacking(a.Fld, b.Fld) {
			return true
		}
		for i := range a.Fld {
			if !sameValueAs(&a.Fld[i], &b.Fld[i], stored) {
				return false
			}
		}
		return true
	case ir.TypeFB:
		// One instance stored again may have been changed in place by a
		// Go caller that holds it, so it counts as a change. Two
		// instances (a global block instance's copies, globalinst.go)
		// are equal when their slots are.
		if a.FB == b.FB {
			return stored
		}
		if a.FB == nil || b.FB == nil || len(a.FB.Slots) != len(b.FB.Slots) ||
			a.FB.Def == nil || b.FB.Def == nil || !ir.SameName(a.FB.Def.Name, b.FB.Def.Name) {
			return false
		}
		for i := range a.FB.Slots {
			if !sameValueAs(&a.FB.Slots[i], &b.FB.Slots[i], stored) {
				return false
			}
		}
		return true
	}
	return false // anything unmodelled is never equal
}

// sameBacking reports whether two same-length slices are the same storage,
// which makes them element-for-element equal without looking at a single
// element. A driver that holds its last delivery and re-hands it (the common
// shape: cache the decoded UDT, deliver until the field changes it) turns a
// 46-member walk into one pointer comparison; a driver that decodes a fresh
// value every poll simply falls through to the walk.
func sameBacking(a, b []ir.Value) bool {
	return len(a) > 0 && &a[0] == &b[0]
}

// NowMs is the millisecond base every IEC timer counts from (ir.Host). It
// follows the runtime's Clock so TON/TOF/TP elapse in virtual time under
// test; production leaves the clock nil and reads the wall.
func (t *Tags) NowMs() int64 {
	if t.clock != nil {
		return t.clock.Now().UnixMilli()
	}
	return time.Now().UnixMilli()
}

// Now is the runtime's clock as a calendar instant (ir.WallClock, read by
// LOCAL_TIME): the injected clock as it reports itself (the acceptance
// harness's is UTC), otherwise the machine's local time.
func (t *Tags) Now() time.Time {
	off := time.Duration(t.wallOff.Load())
	if t.clock != nil {
		return t.clock.Now().Add(off)
	}
	return time.Now().Add(off)
}

// SetWallClock sets the calendar Now reports (ir.WallClockSetter, SET_CLOCK):
// an offset on the wall clock only. The millisecond base the timers count
// from (NowMs) is untouched, so a timer never jumps, and the offset is not
// kept past the process.
func (t *Tags) SetWallClock(at time.Time) error {
	var base time.Time
	if t.clock != nil {
		base = t.clock.Now()
	} else {
		base = time.Now()
	}
	t.wallOff.Store(int64(at.Sub(base)))
	return nil
}

// UndefinedTagError is returned when a program reads a tag that was never set.
type UndefinedTagError struct{ Name string }

func (e *UndefinedTagError) Error() string { return "undefined tag " + e.Name }

// Is makes errors.Is(err, ErrUndefined) true.
func (e *UndefinedTagError) Is(target error) bool { return target == ErrUndefined }

// Typed accessors (zero value if absent).

func (t *Tags) Real(name string) float64 {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if v, _, ok := t.lookupLocked(name); ok {
		return v.v.F
	}
	return 0
}

func (t *Tags) Bool(name string) bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if v, _, ok := t.lookupLocked(name); ok {
		return v.v.B
	}
	return false
}

// SetReal and SetBool are Set for one kind: writes from outside the
// programs, which stand when they land while a scan runs.

func (t *Tags) SetReal(name string, v float64) { t.setOutside(name, ir.RealVal(v)) }
func (t *Tags) SetBool(name string, v bool)    { t.setOutside(name, ir.BoolVal(v)) }

// Set writes a Go value to a tag, choosing the tag kind. Scalars accept
// bool/float64/int/int64/string; drivers with typed values (integer widths,
// UDT structs, arrays) pass an ir.Value directly and it is stored as-is.
// It is a write from outside the programs: made while a scan runs it stands,
// as if made just after that scan (outside.go).
//
// A name containing a "." is a MEMBER address, never a new tag: it is
// resolved through SetPath, and a path that resolves to nothing is dropped
// rather than stored. That is the whole point — a flat assignment of
// "P101.Speed" used to CREATE a top-level tag by that literal name, which no
// program reads and which a Sparkplug edge would then publish as a bogus
// metric. Callers that need to know WHY a write went nowhere (the HTTP API)
// call SetPath and report its error; the runtime's own paths — seeding,
// the per-scan driver copy, a retained restore — go through setAny, which
// creates tags by their configured name and never guesses at members.
func (t *Tags) Set(name string, v any) {
	if _, isMap := v.(map[string]any); isMap || strings.ContainsAny(name, ".[") {
		_ = t.SetPath(name, v)
		return
	}
	if ev, isEnum, err := t.enumWrite(t.TypeOf(name), name, v); isEnum {
		if err == nil {
			t.setOutside(name, ev)
		}
		return
	}
	if iv, ok := irValue(v); ok {
		t.setOutside(name, iv)
	}
}

// enumWrite converts a write to an enumerated tag into its named value: a
// member name (optionally Type#-qualified) or the member's integer, by the
// same rule as a member write (ir.EnumFromAny). isEnum reports whether
// name is such a tag at all; et is its type (TypeOf, or t.types under t.mu).
func (t *Tags) enumWrite(et *ir.Type, name string, v any) (ir.Value, bool, error) {
	if et == nil || et.Enum == nil {
		return ir.Value{}, false, nil
	}
	if _, ok := v.(string); !ok {
		if _, ok := v.(ir.Value); !ok {
			iv, ok := irValue(v)
			if !ok {
				return ir.Value{}, true, fmt.Errorf("tag %s: want a member of %s, got %T", name, et.Enum.Name, v)
			}
			v = iv
		}
	}
	ev, err := ir.EnumFromAny(et, v, "tag "+name)
	return ev, true, err
}

// TypeOf is the declared type of a tag (any spelling), nil when neither a
// program nor the manifest declares one. A group of online edits that
// changes the block a global instance holds changes its type
// (swapgroup.go), so types is read under t.mu like the values.
func (t *Tags) TypeOf(name string) *ir.Type {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.types[ir.NameKey(name)]
}

// setAny is Set without the member-path guard: the flat, tag-creating store
// write the runtime uses for values that come from configuration (seeds,
// declared inputs, retained state) rather than from an operator.
func (t *Tags) setAny(name string, v any) {
	if iv, ok := irValue(v); ok {
		_ = t.WriteGlobal(name, iv)
	}
}

// SetPath writes an operator value to a tag, or to ONE MEMBER of a struct
// tag, addressed by a dotted path — the write-path counterpart of the dotted
// paths a test's `expect:` and the HMI's tag bindings already use:
//
//	SetPath("TempSP", 65.0)                                    // whole tag
//	SetPath("P101.Drive.Speed", 60.0)                          // one member
//	SetPath("P101", map[string]any{"Cmd": true, "Speed": 60})  // partial merge
//	SetPath("Line.Steps[2].Mode", "Run")                        // array element, enum by name
//
// The whole struct is read, modified and written back under one lock, so a
// member write is atomic against the scan and against another writer: the
// store holds whole tags, and a partial write is not a thing it can do.
//
// A map merges: members it names are set, every other member keeps its
// CURRENT value (unlike `init:` seeding, which zero-fills what it omits —
// see ir.SetField). Leaves are coerced to the member's own type and never
// retype it. Errors name the tag and the member path:
//
//	undefined tag ZONE15_PMP_015
//	tag ZONE15_PMP_015: unknown member STRAT (did you mean START?)
//	tag ZONE15_PMP_015.START: want BOOL, got a number
//	tag TempSP is a REAL, not a struct — it has no member Hi
//
// No path ever creates a tag: an unknown root is an error, which is what
// keeps a typo out of the tag store (and off the Sparkplug wire).
func (t *Tags) SetPath(path string, v any) error {
	t.lockWrite()
	defer t.mu.Unlock()
	return t.setPathLocked(path, v, false)
}

// setPathLocked is SetPath under a lock the caller holds. strict holds
// every leaf to its declared type's range and an enumeration to its
// members (ir.SetFieldTypedStrict): the front door's rule, not SetPath's.
func (t *Tags) setPathLocked(path string, v any, strict bool) error {
	key, nv, err := t.planPathLocked(path, v, strict)
	if err != nil {
		return err
	}
	was := t.beforeOutsideLocked(key)
	changed := t.writeLocked(key, nv)
	t.markOutsideLocked(path, v)
	if !changed && (strict || mutRuntime("rearm_nonstrict")) {
		t.rearmLocked(key, path, v)
	}
	kind := hostCmd
	if strict {
		kind = doorCmd
	}
	if t.holdFromPushLocked(was, path, v, kind) {
		return nil // a command once this scan's push has gone (commandHeldBack)
	}
	t.markPathWrittenLocked(path, v, strict) // strict: the front door's write
	if !strict {
		// A Go write of a refused value is no new command: the member
		// keeps showing the peer's value, as after a program's commit.
		if root, _ := ir.SplitAddress(path); t.watch > 0 {
			if in := t.instanceOf(root); in != nil {
				t.keepRefusedLocked(in)
			}
		}
	}
	return nil
}

// planPathLocked is setPathLocked without the store: the tag a write would
// set and the value it would give it, or the error the write would answer.
// Caller holds t.mu.
func (t *Tags) planPathLocked(path string, v any, strict bool) (string, ir.Value, error) {
	if path == "" {
		return "", ir.Value{}, fmt.Errorf("no tag name")
	}
	// A tag whose own NAME contains a dot wins over member resolution.
	// Nothing in nautilus creates one today, but a driver is free to name a
	// tag after the field symbol it was read from, and such a tag must stay
	// writable as a whole.
	if cur, key, ok := t.lookupLocked(path); ok {
		if ev, isEnum, err := t.enumWrite(t.types[ir.NameKey(key)], key, v); isEnum {
			if err == nil && strict {
				err = ir.EnumMemberOnly(t.types[ir.NameKey(key)], v, "tag "+key)
			}
			if err != nil {
				return "", ir.Value{}, err
			}
			return key, ev, nil
		}
		nv, err := t.planFieldLocked(key, t.writeBase(key, cur), nil, v, strict)
		return key, nv, err
	}
	root, segs := ir.SplitAddress(path)
	if len(segs) == 0 {
		return "", ir.Value{}, &UndefinedTagError{root}
	}
	cur, root, ok := t.lookupLocked(root)
	if !ok {
		return "", ir.Value{}, &UndefinedTagError{root}
	}
	nv, err := t.planFieldLocked(root, t.writeBase(root, cur), segs, v, strict)
	return root, nv, err
}

// writeBase is the value a member write edits: the stored value, or for a
// forced or substituted tag its LIVE value — editing the stored one would
// copy the forced or substituted members into what the tag returns to when
// they end.
func (t *Tags) writeBase(root string, cur *tagVal) ir.Value {
	return t.liveLocked(root, cur)
}

// setFieldLocked applies one member write to a tag already read under the
// lock, and stores the result. Caller holds t.mu.
func (t *Tags) setFieldLocked(root string, cur ir.Value, path []string, v any, strict bool) error {
	nv, err := t.planFieldLocked(root, cur, path, v, strict)
	if err != nil {
		return err
	}
	t.writeLocked(root, nv)
	return nil
}

// planFieldLocked is setFieldLocked without the store.
func (t *Tags) planFieldLocked(root string, cur ir.Value, path []string, v any, strict bool) (ir.Value, error) {
	set := ir.SetFieldTyped
	if strict {
		set = ir.SetFieldTypedStrict
	}
	return set(cur, t.types[ir.NameKey(root)], path, v, "tag "+root)
}

// ReadPath resolves a tag or a member path — "Tag" or "Tag.Member.Sub" — the
// read counterpart of SetPath's address space, and the walk the acceptance
// harness's `expect:`/`given:` and ST expressions already do to reach a
// struct field like RTU9_ZONE15_FIT_001.HH. As SetPath does, a tag whose own
// NAME contains a dot wins over member resolution; failing that, the first
// segment names the tag and every remaining segment steps into one struct
// field or, written [n], one array element (ir.PathSegments).
//
// A leaf value comes back as a plain Go scalar — bool, int64, float64, or
// string, the same collapse All() applies to a whole tag — so a caller
// compares against a literal without importing ir. TIME collapses to its
// int64 milliseconds like INT does; nothing here needs to tell them apart
// (see All's `plain`). A struct, array, or FB sub-tree comes back as
// ir.Value, since there is no lossless plain form for one and a caller that
// wants a single field deeper just extends the path.
//
// ok is false for an unknown tag, an unknown member at any step, or a step
// into a non-struct — never an error, because this is meant to be tried
// speculatively (is "X.Y" a tag or a field?) far more often than SetPath's
// descriptive errors are wanted. Goroutine-safe: one RLock for the whole
// walk, the same guarantee ReadGlobal gives a single tag.
func (t *Tags) ReadPath(path string) (any, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.readPathLocked(path)
}

// readPathLocked is ReadPath for a caller that holds t.mu.
func (t *Tags) readPathLocked(path string) (any, bool) {
	if v, _, ok := t.lookupLocked(path); ok {
		return plainLeaf(v.value()), true
	}
	root, segs := ir.SplitAddress(path)
	if len(segs) == 0 {
		return nil, false
	}
	tv, root, ok := t.lookupLocked(root)
	if !ok {
		return nil, false
	}
	v, err := tv.fieldAtLocked(t.types[ir.NameKey(root)], segs, root)
	if err != nil {
		return nil, false
	}
	return plainLeaf(v), true
}

// plainLeaf collapses a scalar ir.Value to its plain Go form; a composite
// value (struct/array/FB) comes back as-is, since ReadPath's contract only
// promises a plain form for leaves.
func plainLeaf(v ir.Value) any {
	switch v.Kind {
	case ir.TypeBool:
		return v.B
	case ir.TypeReal:
		return v.F
	case ir.TypeInt, ir.TypeTime:
		if v.Kind == ir.TypeInt && v.S != "" {
			return v.S // an enumeration member, by name (#238)
		}
		return v.I
	case ir.TypeString:
		return v.S
	default:
		return v
	}
}

// Snapshot returns a typed copy of every tag as ir.Value — for consumers
// that need the kind (e.g. the Sparkplug node's faithful datatype mapping),
// where All()'s plain-JSON collapse would lose int-vs-real.
//
// A consumer that runs on a tick — a publish interval, an SSE frame — should
// prefer SnapshotInto, which reuses its map and carries each tag's write
// generation so unchanged tags need no comparison at all.
func (t *Tags) Snapshot() map[string]ir.Value {
	t.mu.RLock()
	defer t.mu.RUnlock()
	out := make(map[string]ir.Value, len(t.vals))
	for k, v := range t.vals {
		out[k] = v.value()
	}
	return out
}

// SnapshotInto refills dst with every tag as a Sample — value plus write
// generation — and returns it (allocating when dst is nil). Reusing one map
// across ticks is the point: a 550-tag store is ~140 kB of map per
// Snapshot(), and a publish loop at 10 Hz was handing the GC 1.4 MB/s to
// look at values that mostly had not moved.
//
// The generations are what make the reuse worth having: a consumer keeps the
// Gen it last acted on per tag and skips everything whose Gen still matches,
// with no value comparison — see Tags' "Write generations".
//
// dst is left holding exactly the current tag set: names that disappeared
// are removed. A block instance's Value is a copy made for the consumer,
// kept from the dst passed in while its Gen has not moved: pass back only
// what this store's SnapshotInto returned, unchanged.
func (t *Tags) SnapshotInto(dst map[string]Sample) map[string]Sample {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if dst == nil {
		dst = make(map[string]Sample, len(t.vals))
	}
	for k, v := range t.vals {
		if v.isInst() {
			// A copy of a block instance, made again only when it moved.
			dst[k] = v.sampleOver(dst[k])
			continue
		}
		dst[k] = Sample{Value: v.v, Gen: v.gen}
	}
	// vals ⊆ dst now, so equal lengths already prove the key sets match;
	// only a REMOVED tag can make them differ, and that is the rare path.
	if len(dst) != len(t.vals) {
		for k := range dst {
			if _, ok := t.vals[k]; !ok {
				delete(dst, k)
			}
		}
	}
	return dst
}

// Change is one tag that moved: its name, its new value, and the store
// generation it moved at. What ChangedSince appends.
type Change struct {
	Name  string
	Value ir.Value
	Gen   uint64
}

// ChangedSince appends to dst every tag whose value changed AFTER gen, and
// returns dst along with the store's current generation — which the caller
// passes back next time to get the next batch. Pass 0 to get every tag.
//
// This is the whole delta mechanism, and it is only possible because
// generations are per-STORE and monotonic (see Tags' "Write generations"):
// "changed since the client last heard from us" is one integer comparison
// per tag, with no per-tag bookkeeping on the consumer's side and no
// comparison of the values themselves. An SSE client's entire delta state is
// therefore ONE uint64, not a 10,000-entry map of what it was last sent.
//
// The sweep is O(tags) but touches nothing but two integers per tag, and it
// appends only what moved — which for a plant at steady state is a handful
// of names out of ten thousand. Passing dst[:0] back each tick reuses the
// caller's buffer and allocates nothing.
//
// Deletions are NOT reported: a tag that vanished has no generation to
// compare. NameGeneration moves when the tag SET changes, so a consumer
// that cares takes the (rare) full snapshot then — see the server's
// resync-on-shape-change rule.
func (t *Tags) ChangedSince(gen uint64, dst []Change) ([]Change, uint64) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if t.gen == gen {
		return dst, t.gen // nothing moved; the common tick
	}
	for k, v := range t.vals {
		if v.gen > gen {
			dst = append(dst, Change{Name: k, Value: v.value(), Gen: v.gen})
		}
	}
	return dst, t.gen
}

// Plain renders one tag value in the plain-JSON form All() and the HTTP
// frame use — scalars collapsed to Go primitives, a struct or FB to a map
// of its members, an array to a slice. Exported so a consumer that renders
// tags INCREMENTALLY (the server's delta frames re-render only what moved)
// gets byte-identical output to the whole-store rendering, rather than a
// second, subtly different copy of these rules.
func Plain(v ir.Value) any { return plain(v) }

// AppendNames appends every tag name, in sorted order, to dst and returns
// it. The sort is cached and redone only when a tag is CREATED, so a caller
// that needs deterministic order every tick (Sparkplug's metric order) pays
// a slice copy rather than a 550-element string sort ten times a second.
//
// The returned names are appended to the caller's own slice, so the cache
// can never be mutated from outside; passing dst[:0] back each time reuses
// the caller's buffer and allocates nothing.
func (t *Tags) AppendNames(dst []string) []string {
	t.mu.Lock() // cache fill mutates; the sort is rare, the lock is cheap
	defer t.mu.Unlock()
	if t.names == nil || t.namesGen != t.keyGen {
		t.names = make([]string, 0, len(t.vals))
		for k := range t.vals {
			t.names = append(t.names, k)
		}
		sort.Strings(t.names)
		t.namesGen = t.keyGen
	}
	return append(dst, t.names...)
}

// All returns a plain-JSON snapshot of every tag — for an HMI's live watch.
func (t *Tags) All() map[string]any {
	t.mu.RLock()
	defer t.mu.RUnlock()
	out := make(map[string]any, len(t.vals))
	for k, v := range t.vals {
		out[k] = plain(v.value())
	}
	return out
}

func plain(v ir.Value) any { return render(v, true) }

// plainNumeric is plain with an enumeration as its integer — the form
// retain persists, because the reload writes it back as a number.
func plainNumeric(v ir.Value) any { return render(v, false) }

// render is plain's walk. names: an enumeration value (#238) renders as its
// member name ("Run"), the form /api/state, the stream and an editor's live
// values show; otherwise as its integer.
func render(v ir.Value, names bool) any {
	switch v.Kind {
	case ir.TypeBool:
		return v.B
	case ir.TypeReal:
		// JSON has no NaN or infinity, and encoding/json refuses the whole
		// document that holds one — so a single open-sensor channel (an
		// Opto ICTD input with nothing wired reads NaN) would blank
		// /api/state and every stream frame. Render it as null: the
		// honest JSON for "not a number". The driver says why via quality.
		if math.IsNaN(v.F) || math.IsInf(v.F, 0) {
			return nil
		}
		return v.F
	case ir.TypeInt, ir.TypeTime:
		if names && v.Kind == ir.TypeInt && v.S != "" {
			return v.S
		}
		return v.I
	case ir.TypeString:
		return v.S
	case ir.TypeArray:
		out := make([]any, len(v.Arr))
		for i, e := range v.Arr {
			out[i] = render(e, names)
		}
		return out
	case ir.TypeStruct:
		out := make(map[string]any, len(v.Fld))
		for i, f := range v.Fld {
			name := ""
			if v.Struct != nil && i < len(v.Struct.Fields) {
				name = v.Struct.Fields[i].Name
			}
			if name == "" {
				name = "_" + strconv.Itoa(i)
			}
			out[name] = render(f, names)
		}
		return out
	case ir.TypeFB:
		// A function-block instance renders like a struct of its pins, so a
		// watch (editor inline values, HMI) can show t1.Q and t1.ET live.
		// Internals with the built-ins' underscore prefix stay hidden.
		if v.FB == nil || v.FB.Def == nil {
			return nil
		}
		slots := v.FB.Def.AllSlots()
		out := make(map[string]any, len(slots))
		for i, s := range slots {
			if i >= len(v.FB.Slots) || strings.HasPrefix(s.Name, "_") || v.FB.Def.IsInOutBlock(i) && !mutRuntime("inout_block_reported") {
				continue // an in-out block pin is the caller's instance, never this one's
			}
			out[s.Name] = render(v.FB.Slots[i], names)
		}
		return out
	default:
		return nil
	}
}

// DivZero implements ir.DivZeroCounter: the VM calls it once per division
// by zero. Atomic, because tasks scan on their own goroutines.
func (t *Tags) DivZero() { t.divZero.Add(1) }

// DivZeroCount is the number of divisions by zero evaluated since start.
func (t *Tags) DivZeroCount() uint64 { return t.divZero.Load() }
