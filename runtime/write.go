package runtime

import (
	"errors"
	"fmt"

	"github.com/joyautomation/nautilus/lang/ir"
)

// The write front door: every write from outside a program — an operator's
// POST /api/tags, an OPC UA client's Write — goes through Tags.Write, so
// one set of rules decides what lands (docs/design/opcua-server-writes.md
// §3.1):
//
//   - It resolves through the same paths SetPath does and never creates a
//     tag: an unknown root or member is refused (ErrUndefined for a root).
//   - It converts to the tag's declared type, and a value lands exactly as
//     sent or is refused: ir.ErrTypeMismatch for the wrong kind,
//     ir.ErrOutOfRange for an integer outside its declared width, a NaN or
//     infinite REAL, a fraction of a millisecond, or an integer that is no
//     member of an enumeration (#421: an INT used to take 70000).
//   - It refuses a forced address (ErrForced): the force would swallow the
//     write, and answering "done" for it would be a lie.
//   - It refuses a tag only the runtime sets (ErrReadOnly): a substitute
//     companion follows the substitute table, nothing else.
//   - In a pair, it refuses everything until this runtime's takeover has
//     run for the coordinator's current term (ErrTakeoverPending, an
//     ErrNotRunning): the takeover loads the retain store over the tags, so
//     a write taken between the lease and the takeover would be answered
//     "done" and then undone (#1788). Checked first, before the lookup, so
//     a refusal is never an ErrUndefined a caller falls back from.
//   - A write of the value an output already holds asks for it again
//     (rearm.go): the next push that hands that value has a driver that is
//     an io.OutputForgetter forget what it last sent, so the value goes out
//     again (pressing STOP twice sends STOP twice). An elementary output
//     written whole and a struct wiring's to: member re-arm; a member of a
//     struct output and an array output do not. A program's assignment,
//     Set and SetPath never re-arm.
//
// A request's items apply in order under one store lock, so a scan's
// snapshot sees all of a request's accepted items or none: a Hi/Lo limit
// pair written together cannot straddle a scan. Each item stands alone —
// one refused item does not undo the others, which is how both HTTP (one
// item per request) and an OPC UA Write (a status per item) report.

// WriteOp is one item of a write: a tag or member path ("TempSP",
// "P101.Drive.Speed", "Line.Steps[2].Mode") and the value, as the protocol
// decoded it (bool, a number, a string, a map or list for a composite).
type WriteOp struct {
	Path  string
	Value any
}

var (
	// ErrUndefined: the path's tag does not exist.
	ErrUndefined = errors.New("undefined tag")
	// ErrForced: the address, a member of it or a tag containing it is
	// forced.
	ErrForced = errors.New("forced")
	// ErrReadOnly: the tag is one only the runtime sets (a substitute
	// companion, such as LS_1__Substituted).
	ErrReadOnly = errors.New("read-only")
	// ErrMoved: the tag no longer holds the value the caller expected.
	ErrMoved = errors.New("moved")
	// ErrSwitching: a planned switchover is moving the lead to the peer
	// (#710 d1c, switch.go): nothing from outside the programs lands
	// here until it ends, so the final image the standby takes over from
	// is the whole state.
	ErrSwitching = errors.New("switching: the lead is moving to the peer controller (a planned switchover); write on the new leader")
)

// ErrTakeoverPending: a pair's controller holds the lease but its runtime
// has not taken over in this term yet (#1788). The takeover, at its next
// scan, loads the retain store over the tags and drops the forces, so a
// write or force taken now would be answered "done" and then undone; it is
// refused instead, and lands when made again a moment later. It is an
// ErrNotRunning, so the servers answer it as one: 503 with Retry-After over
// HTTP, BadInvalidState over OPC UA. A standby's runtime (not leading)
// refuses the same way; its API forwards writes to the leader instead.
var ErrTakeoverPending = fmt.Errorf("this controller holds the lead but has not taken over yet (its takeover loads the retained state, which would undo a write made now): %w", ErrNotRunning)

// takenOver is a pair's write gate (Tags.takenOver): nil once this
// runtime's takeover has run for the coordinator's current term and it
// still holds the lease, else ErrTakeoverPending. It reads the lock-free
// snapshot (LeadingTerm) and asks the coordinator (IsLeader, Term), never
// leadMu, which a takeover holds through its retain-store load. The
// coordinator's answers are short: a quorum elector's are atomics, and
// leader.Elector's take its e.mu read lock, which nothing holds across I/O
// or a call out, so asking under Tags.mu is safe.
func (r *Runtime) takenOver() error {
	if mutRuntime("write_before_takeover") {
		return nil
	}
	term, leading := r.LeadingTerm()
	if !leading {
		return ErrTakeoverPending
	}
	// The lease lost, and no scan since to stand the runtime down: the
	// snapshot still says leading, but the takeover the next leadership
	// runs would load the store over a write taken now. With the scans
	// stalled nothing else closes this gate.
	if !r.coord.IsLeader() && !mutRuntime("write_gate_ignores_lease") {
		return ErrTakeoverPending
	}
	// A lease lost and regained between two scans leaves leading set on the
	// last term: the takeover for this one is still to run.
	if termed, ok := r.coord.(Termed); ok && termed.Term() != term && !mutRuntime("write_gate_ignores_term") {
		return ErrTakeoverPending
	}
	return nil
}

// TakenOver is the pair's write gate for the changes the API makes through
// a program rather than the store (an online edit, an activation, a
// rollback, an SFC command): nil without a coordinator, else
// ErrTakeoverPending until this runtime's takeover has run for the
// coordinator's current term (the takeover replays the store's programs
// and resets the frames, #1788). The servers check it at those routes; the
// runtime's own program methods do not, since a standby's are set up
// through them.
func (r *Runtime) TakenOver() error {
	if r.tags.takenOver == nil {
		return nil
	}
	return r.tags.takenOver()
}

// notTakenOverLocked is the pair's write gate (takenOver): nil without a
// coordinator. Caller holds t.mu.
func (t *Tags) notTakenOverLocked() error {
	if t.takenOver == nil {
		return nil
	}
	return t.takenOver()
}

// switchingLocked is ErrSwitching while a switchover is under way, else
// nil. Caller holds t.mu (BeginSwitch sets the flag under it, so a write
// that took the lock first landed before the switchover's image).
func (t *Tags) switchingLocked() error {
	if t.switching.Load() && !mutRuntime("switch_writes_allowed") {
		return ErrSwitching
	}
	return nil
}

// MovedError says what a guarded write expected and what the tag holds.
type MovedError struct {
	Path     string
	Expected any
	Actual   any
}

func (e *MovedError) Error() string {
	return fmt.Sprintf("%s changed since you looked: you saw %v, it holds %v", e.Path, e.Expected, e.Actual)
}

// Is makes errors.Is(err, ErrMoved) true.
func (e *MovedError) Is(target error) bool { return target == ErrMoved }

// readOnlyLocked returns ErrReadOnly, named, when path is (in) a tag only
// the runtime sets. Caller holds t.mu.
func (t *Tags) readOnlyLocked(path string) error {
	tv, key, ok := t.lookupLocked(path)
	if !ok {
		root, _ := ir.SplitAddress(path)
		tv, key, ok = t.lookupLocked(root)
	}
	if ok && tv.owned {
		return fmt.Errorf("tag %s is set by the runtime from the substitute table: %w", key, ErrReadOnly)
	}
	if ok && tv.releases {
		return fmt.Errorf("tag %s releases the takeover hold: only the program sets it: %w", key, ErrReadOnly)
	}
	if ok && tv.computed {
		return fmt.Errorf("tag %s is computed by the runtime, the AND of its instance's connection companions: %w", key, ErrReadOnly)
	}
	return nil
}

// ForcedError names the force a write was refused for.
type ForcedError struct {
	Path  string // what was written
	Force string // the forced address that overlaps it
}

func (e *ForcedError) Error() string {
	return "tag " + e.Force + " is forced — change the force value or remove the force first"
}

// Is makes errors.Is(err, ErrForced) true.
func (e *ForcedError) Is(target error) bool { return target == ErrForced }

// Write applies ops in order under one lock and returns one error per op,
// nil where it landed. See the front door's rules above.
func (t *Tags) Write(ops []WriteOp) []error { return t.WriteAs(ops, "") }

// WriteAs is Write by a named principal (a journal user such as
// "user:akhan", or a system writer such as "sparkplug"), which a
// parameter's edit attribution records; "" is recorded as "external".
func (t *Tags) WriteAs(ops []WriteOp, by string) []error {
	errs := make([]error, len(ops))
	t.lockWrite()
	defer t.mu.Unlock()
	// The pair's gate is asked once for the whole request, so a request is
	// never half refused because the gate opened or closed between two of
	// its items (an OPC UA Write is whole or nothing, opcua/server).
	gate := t.notTakenOverLocked()
	for i, op := range ops {
		if i > 0 && mutRuntime("write_gate_per_op") {
			gate = t.notTakenOverLocked()
		}
		if gate != nil {
			errs[i] = gate
			continue
		}
		if err := t.switchingLocked(); err != nil {
			errs[i] = err
			continue
		}
		if f := t.forcedOverlapLocked(op.Path); f != "" {
			errs[i] = &ForcedError{Path: op.Path, Force: f}
			continue
		}
		if err := t.readOnlyLocked(op.Path); err != nil {
			errs[i] = err
			continue
		}
		if err := t.instanceWritable(op.Path, op.Value); err != nil {
			errs[i] = err
			continue
		}
		if err := t.rangeCheck(op); err != nil {
			errs[i] = err
			continue
		}
		errs[i] = t.setPathLocked(op.Path, op.Value, true)
		if errs[i] == nil && t.paramNote != nil {
			// The value as the store now holds it, for the attribution to
			// tell later a program's write from this one: a tag's, or each
			// instance member parameter the write reached.
			t.noteParamWriteLocked(op.Path, op.Value, by)
		}
	}
	return errs
}

// SetOutcome is one op of WriteSet: what the tag held, what it holds (or,
// on a dry run, would hold) after, and the refusal if there was one.
type SetOutcome struct {
	Path      string
	From, To  any
	Unchanged bool // the write would not change the value; it is not made
	Err       error
}

// WriteSet applies ops all or nothing, under one hold of the store's lock:
// every op is checked first (a force, a read-only tag, a range, and the
// strict conversion to the tag's declared type, which is what a write
// answers 400 or 422 for), and if any is refused NOTHING is written and the
// refusals are in the outcomes. An op that would not change the value is
// reported Unchanged and not written, so it takes no attribution. dry
// checks and reports and writes nothing. From and To are read inside the
// lock, as the store holds them (To after conversion), so they cannot
// disagree with what the controller holds.
//
// Ops name distinct parameters: whole scalar tags, or scalar members of an
// instance by path, each planned on its tag as the ops before it left it. A
// composite value is not compared. The import route guarantees this.
func (t *Tags) WriteSet(ops []WriteOp, by string, dry bool) []SetOutcome {
	return t.WriteSetGuarded(ops, nil, by, dry)
}

// WriteSetGuarded is WriteSet with an expected value per tag (expect is keyed
// by ir.NameKey of the op's path; a tag with no entry is not guarded). A tag
// that no longer holds its expected value is refused with ErrMoved, which
// refuses the whole set, so a change made since the caller looked is never
// overwritten unseen (#718). The comparison is made inside the store's lock,
// in the same step as the write.
func (t *Tags) WriteSetGuarded(ops []WriteOp, expect map[string]any, by string, dry bool) []SetOutcome {
	out := make([]SetOutcome, len(ops))
	type plan struct {
		key string
		nv  ir.Value
	}
	plans := make([]plan, len(ops))
	t.lockWrite()
	defer t.mu.Unlock()
	refused := false
	// A member path ("P102.SpeedSP", an instance's member parameter) is
	// planned on its tag as the ops before it in this set left it, so two
	// members of one instance both land; From and To are the member's.
	planned := map[string]ir.Value{}
	type member struct {
		key  string
		segs []string
		base ir.Value
	}
	memberOf := func(path string) (member, bool) {
		if _, _, flat := t.lookupLocked(path); flat {
			return member{}, false
		}
		root, segs := ir.SplitAddress(path)
		cur, key, ok := t.lookupLocked(root)
		if !ok || len(segs) == 0 {
			return member{}, false
		}
		base, had := planned[key]
		if !had || mutRuntime("writeset_members_from_store") {
			base = t.writeBase(key, cur)
		}
		return member{key, segs, base}, true
	}
	leaf := func(m member, v ir.Value) (any, bool) {
		lv, _, err := ir.FieldAt(v, t.types[ir.NameKey(m.key)], m.segs, m.key)
		if err != nil {
			return nil, false
		}
		return plainNumeric(lv), true
	}
	gate := t.notTakenOverLocked() // once for the set, as in WriteAs
	for i, op := range ops {
		out[i].Path = op.Path
		mem, isMember := memberOf(op.Path)
		if cur, key, ok := t.lookupLocked(op.Path); ok {
			out[i].From = plainNumeric(t.liveLocked(key, cur))
		} else if isMember {
			out[i].From, _ = leaf(mem, mem.base)
		}
		if gate != nil {
			out[i].Err = gate
		} else if err := t.switchingLocked(); err != nil {
			out[i].Err = err
		} else if want, guarded := expect[ir.NameKey(op.Path)]; guarded && !paramEq(out[i].From, want) {
			out[i].Err = &MovedError{Path: op.Path, Expected: want, Actual: out[i].From}
		} else if f := t.forcedOverlapLocked(op.Path); f != "" {
			out[i].Err = &ForcedError{Path: op.Path, Force: f}
		} else if err := t.readOnlyLocked(op.Path); err != nil {
			out[i].Err = err
		} else if err := t.instanceWritable(op.Path, op.Value); err != nil {
			out[i].Err = err
		} else if err := t.rangeCheck(op); err != nil {
			out[i].Err = err
		} else if isMember {
			if nv, err := t.planFieldLocked(mem.key, mem.base, mem.segs, op.Value, true); err != nil {
				out[i].Err = err
			} else {
				plans[i] = plan{mem.key, nv}
				planned[mem.key] = nv
				out[i].To, _ = leaf(mem, nv)
				out[i].Unchanged = paramEq(out[i].From, out[i].To)
			}
		} else if key, nv, err := t.planPathLocked(op.Path, op.Value, true); err != nil {
			out[i].Err = err
		} else {
			plans[i] = plan{key, nv}
			out[i].To = plainNumeric(nv)
			out[i].Unchanged = paramEq(out[i].From, out[i].To)
		}
		if out[i].Err != nil {
			refused = true
		}
	}
	if refused || dry {
		return out
	}
	for i, op := range ops {
		t.markOutsideLocked(op.Path, op.Value) // unchanged too: a scan in progress may have assigned it
		was := t.beforeOutsideLocked(plans[i].key)
		if out[i].Unchanged {
			// Held from the push all the same, so that what a task assigned
			// in the scan this marked still goes out.
			t.holdFromPushLocked(was, op.Path, op.Value, idleCmd)
			continue
		}
		t.writeLocked(plans[i].key, plans[i].nv)
		if !t.holdFromPushLocked(was, op.Path, op.Value, doorCmd) {
			t.markPathWrittenLocked(op.Path, op.Value, true)
		}
		if t.paramNote != nil {
			if tv, name, ok := t.lookupLocked(op.Path); ok {
				out[i].To = plainNumeric(t.liveLocked(name, tv))
			} else if v, ok := t.readPathLocked(op.Path); ok {
				out[i].To = v
			}
			t.noteParamWriteLocked(op.Path, op.Value, by)
		}
	}
	return out
}

// TagRange is the bound a setpoint's external writes must stay inside
// (#718). A nil side is open.
type TagRange struct {
	Name     string
	Min, Max *float64
}

// rangeCheck refuses a whole-tag write of a number outside the tag's
// declared min/max with ir.ErrOutOfRange and a message that names the range.
// Only this front door applies it: a program's own assignment never comes
// through here, so a range never changes control behaviour. A value that is
// not a number is left to the type rules.
func (t *Tags) rangeCheck(op WriteOp) error {
	r, ok := t.ranges[ir.NameKey(op.Path)]
	if !ok {
		return nil
	}
	var f float64
	switch x := op.Value.(type) {
	case float64:
		f = x
	case float32:
		f = float64(x)
	case int:
		f = float64(x)
	case int32:
		f = float64(x)
	case int64:
		f = float64(x)
	case uint32:
		f = float64(x)
	case uint64:
		f = float64(x)
	case ir.Value:
		switch x.Kind {
		case ir.TypeReal:
			f = x.F
		case ir.TypeInt, ir.TypeTime:
			f = float64(x.I)
		default:
			return nil
		}
	default:
		// A text or boolean value for a ranged tag (a TIME literal such as
		// T#99h would otherwise slip past the numeric bound): a range
		// applies to numbers.
		return fmt.Errorf("tag %s has the range %s: write a number inside it: %w", r.Name, r.String(), ir.ErrTypeMismatch)
	}
	if (r.Min != nil && f < *r.Min) || (r.Max != nil && f > *r.Max) {
		return fmt.Errorf("tag %s: %v is outside its range %s — write a value inside it (the range is the tag's min:/max: in the manifest): %w",
			r.Name, f, r.String(), ir.ErrOutOfRange)
	}
	return nil
}

// String renders the range as "[min, max]", with ".." for an open side.
func (r TagRange) String() string {
	lo, hi := "..", ".."
	if r.Min != nil {
		lo = fmt.Sprint(*r.Min)
	}
	if r.Max != nil {
		hi = fmt.Sprint(*r.Max)
	}
	return "[" + lo + ", " + hi + "]"
}

// Range reports a tag's declared bounds, for the parameter listing.
func (t *Tags) Range(name string) (TagRange, bool) {
	r, ok := t.ranges[ir.NameKey(name)]
	return r, ok
}
