//go:build !js

package runtime

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/ir"
)

// RetainedLocals is the value of every VAR RETAIN variable the program
// declares at its top level, in the plain JSON form the retain store keeps
// (plainNumeric: an enumeration as its integer, a struct as a mapping, an
// array as a list). This is CODESYS's VAR RETAIN: run hours, a start count,
// an FB that totalises, survive a restart.
//
// A function-block instance declared VAR RETAIN keeps every variable, as a
// mapping by name, its hidden ones too: a CTU's or an R_TRIG's edge memory
// must come back with its count, or a count input held TRUE through the
// restart counts again. An instance that keeps time against the controller's
// clock (a TON, TOF, TP or PID: see clockFB) is not kept at all and starts
// over, since a timestamp from before the restart means nothing after it.
// A CONSTANT is never kept: its value is its declaration's.
//
// An instance not declared VAR RETAIN keeps only what its block declares
// VAR RETAIN, however deep, as a mapping of those members; in an array of
// blocks, by the element's subscript (retainedPart).
func (p *Program) RetainedLocals() map[string]any {
	p.mu.Lock()
	defer p.mu.Unlock()
	return retainedLocalsOf(p.prog, p.frame)
}

// retainedSlot reports whether a slot is a VAR RETAIN local.
func retainedSlot(s *ir.VarSlot) bool {
	return s.Retained && s.Kind == ir.VarLocal && !s.Temp && !s.Constant
}

// retainedLocalsOf is RetainedLocals of a frame of prog.
func retainedLocalsOf(prog *ir.Program, frame *ir.Frame) map[string]any {
	var out map[string]any
	for i, s := range prog.Slots {
		if s.Kind != ir.VarLocal || s.Temp || s.Constant || i >= len(frame.Slots) {
			continue
		}
		var v any
		ok := false
		if retainedSlot(&s) {
			v, ok = retainLocal(frame.Slots[i], s.Type)
		}
		if !ok { // not RETAIN, or an array of blocks, which has no whole form
			v, ok = retainedPart(frame.Slots[i], s.Type)
		}
		if !ok {
			continue
		}
		if out == nil {
			out = map[string]any{}
		}
		out[s.Name] = v
	}
	return out
}

// retainLocal is a local's retained form, and whether it has one: a
// scalar, a struct or array of scalars, or an FB instance (its visible
// variables, recursively). A struct that holds blocks is a mapping of its
// members like an instance, and an array of such structs a mapping by
// subscript; t is v's type, which gives an array its bounds.
func retainLocal(v ir.Value, t *ir.Type) (any, bool) {
	if wholeByMember(v) {
		out := map[string]any{}
		eachMember(v, t, func(key string, el ir.Value, et *ir.Type) {
			e, ok := retainLocal(el, et)
			if !ok { // an array of blocks: their RETAIN members
				e, ok = retainedPart(el, et)
			}
			if ok {
				out[key] = e
			}
		})
		return out, true
	}
	if v.Kind == ir.TypeFB {
		if v.FB == nil || v.FB.Def == nil || clockFB(v.FB.Def) {
			return nil, false
		}
		out := map[string]any{}
		for i, s := range v.FB.Def.AllSlots() {
			if i >= len(v.FB.Slots) || inOutBlockPin(v.FB.Def, i) && !mutRuntime("inout_block_retained") {
				continue // an in-out block pin holds no state of this instance's
			}
			e, ok := retainLocal(v.FB.Slots[i], s.Type)
			if !ok { // an array of blocks inside: their RETAIN members
				e, ok = retainedPart(v.FB.Slots[i], s.Type)
			}
			if ok {
				out[s.Name] = e
			}
		}
		return out, true
	}
	switch v.Kind {
	case ir.TypeArray, ir.TypeStruct:
		if !retainable(v) {
			return nil, false
		}
	case ir.TypeBool, ir.TypeReal, ir.TypeInt, ir.TypeTime, ir.TypeString:
	default:
		return nil, false
	}
	return plainNumeric(v), true
}

// retainedPart is what the blocks' own VAR RETAIN declarations keep of a
// variable that is not kept whole: of an instance, a mapping of its RETAIN
// members (each whole) and of what the instances inside it keep; of an
// array of blocks, a mapping by subscript, so a change of bounds cannot
// move a value to another element. false when there is nothing to keep, so
// a program with no such member saves what it did before.
func retainedPart(v ir.Value, t *ir.Type) (any, bool) {
	out := map[string]any{}
	switch {
	case v.Kind == ir.TypeFB:
		if v.FB == nil || v.FB.Def == nil || clockFB(v.FB.Def) {
			return nil, false
		}
		for i, s := range v.FB.Def.AllSlots() {
			if i >= len(v.FB.Slots) || inOutBlockPin(v.FB.Def, i) || s.Constant || s.Temp {
				continue
			}
			var e any
			ok := false
			if s.Retain {
				e, ok = retainLocal(v.FB.Slots[i], s.Type)
			}
			if !ok {
				e, ok = retainedPart(v.FB.Slots[i], s.Type)
			}
			if ok {
				out[s.Name] = e
			}
		}
	case (v.Kind == ir.TypeArray || v.Kind == ir.TypeStruct) && keepsPart(t):
		eachMember(v, t, func(key string, el ir.Value, et *ir.Type) {
			if e, ok := retainedPart(el, et); ok {
				out[key] = e
			}
		})
	}
	return out, len(out) > 0
}

// keepsPart reports whether a variable of type t has a block's VAR RETAIN
// member anywhere in it.
func keepsPart(t *ir.Type) bool {
	switch {
	case t == nil:
		return false
	case t.Kind == ir.TypeArray:
		return keepsPart(t.Elem)
	case t.Kind == ir.TypeStruct && t.Struct != nil:
		return slices.ContainsFunc(t.Struct.Fields, func(f ir.StructField) bool { return keepsPart(f.Type) })
	case t.Kind == ir.TypeFB && t.FB != nil:
		for i, s := range t.FB.AllSlots() {
			if !inOutBlockPin(t.FB, i) && !s.Constant && !s.Temp && (s.Retain || keepsPart(s.Type)) {
				return true
			}
		}
	}
	return false
}

// holdsBlocks reports an array or struct with block instances in it: it is
// restored member by member, never written whole.
func holdsBlocks(v ir.Value) bool {
	var in []ir.Value
	switch v.Kind {
	case ir.TypeArray:
		in = v.Arr
	case ir.TypeStruct:
		in = v.Fld
	}
	return slices.ContainsFunc(in, func(e ir.Value) bool {
		return e.Kind == ir.TypeFB || holdsBlocks(e)
	})
}

// wholeByMember reports a struct that holds blocks, or an array of them:
// what has a form of its own member by member. An array of blocks has none
// (retainedPart).
func wholeByMember(v ir.Value) bool {
	switch v.Kind {
	case ir.TypeStruct:
		return v.Struct != nil && holdsBlocks(v)
	case ir.TypeArray:
		return slices.ContainsFunc(v.Arr, wholeByMember)
	}
	return false
}

// eachMember calls f with each field of a struct by name, or each element of
// an array by subscript.
func eachMember(v ir.Value, t *ir.Type, f func(key string, el ir.Value, et *ir.Type)) {
	switch {
	case v.Kind == ir.TypeStruct && v.Struct != nil:
		for i, fd := range v.Struct.Fields {
			if i < len(v.Fld) {
				f(fd.Name, v.Fld[i], fd.Type)
			}
		}
	case v.Kind == ir.TypeArray && t != nil:
		for i, el := range v.Arr {
			f(strconv.Itoa(t.ArrLoBound+i), el, t.Elem)
		}
	}
}

// restoreKept restores a variable kept whole.
func restoreKept(cur ir.Value, t *ir.Type, raw any, what string) (ir.Value, []error) {
	if wholeByMember(cur) {
		return cur, restoreMembers(cur, t, raw, what, restoreKept)
	}
	if holdsBlocks(cur) {
		return cur, restorePart(cur, t, raw, what)
	}
	return restoreLocal(cur, t, raw, what)
}

// restoreMembers restores into a struct or array, in place, each member raw
// has a value for.
func restoreMembers(cur ir.Value, t *ir.Type, raw any, what string,
	restore func(ir.Value, *ir.Type, any, string) (ir.Value, []error),
) []error {
	m, ok := raw.(map[string]any)
	if !ok {
		return []error{&refusedValue{name: what, typ: t, saved: raw, keeps: cur,
			err: fmt.Errorf("retained %s: a value holding function blocks is kept as a mapping of its members", what)}}
	}
	var errs []error
	switch {
	case cur.Kind == ir.TypeStruct && cur.Struct != nil:
		for i, fd := range cur.Struct.Fields {
			if v, has := savedMember(m, fd.Name); has && i < len(cur.Fld) {
				nv, err := restore(cur.Fld[i], fd.Type, v, what+"."+fd.Name)
				errs = append(errs, err...)
				cur.Fld[i] = nv
			}
		}
	case cur.Kind == ir.TypeArray && t != nil:
		for k, v := range m {
			n, err := strconv.Atoi(k)
			if i := n - t.ArrLoBound; err == nil && i >= 0 && i < len(cur.Arr) {
				nv, errs2 := restore(cur.Arr[i], t.Elem, v, what+"["+k+"]")
				errs = append(errs, errs2...)
				cur.Arr[i] = nv
			}
		}
	}
	return errs
}

// restorePart restores into cur, in place, what retainedPart keeps of it.
// The declarations say what is taken, not the saved keys: a member saved
// that is no longer VAR RETAIN is left alone.
func restorePart(cur ir.Value, t *ir.Type, raw any, what string) []error {
	m, ok := raw.(map[string]any)
	if !ok {
		return nil // saved when the variable was something else
	}
	var errs []error
	switch {
	case cur.Kind == ir.TypeFB:
		if cur.FB == nil || cur.FB.Def == nil || clockFB(cur.FB.Def) {
			return nil
		}
		for i, s := range cur.FB.Def.AllSlots() {
			if i >= len(cur.FB.Slots) || inOutBlockPin(cur.FB.Def, i) || s.Constant || s.Temp {
				continue
			}
			v, has := savedMember(m, s.Name)
			switch {
			case !has:
			case s.Retain:
				nv, err := restoreKept(cur.FB.Slots[i], s.Type, v, what+"."+s.Name)
				errs = append(errs, err...)
				cur.FB.Slots[i] = nv
			default:
				errs = append(errs, restorePart(cur.FB.Slots[i], s.Type, v, what+"."+s.Name)...)
			}
		}
	case cur.Kind == ir.TypeArray || cur.Kind == ir.TypeStruct:
		return restoreMembers(cur, t, raw, what,
			func(v ir.Value, vt *ir.Type, saved any, w string) (ir.Value, []error) {
				return v, restorePart(v, vt, saved, w)
			})
	}
	return errs
}

// savedMember is the value saved for a member: a member renamed only in
// case is the same member.
func savedMember(m map[string]any, name string) (any, bool) {
	if v, has := m[name]; has {
		return v, true
	}
	for k, v := range m {
		if ir.SameName(k, name) {
			return v, true
		}
	}
	return nil, false
}

// inOutBlockPin reports a VAR_IN_OUT of a block, or of an array of blocks:
// the caller's instances, which the caller keeps.
func inOutBlockPin(d *ir.FBDef, i int) bool {
	if !d.IsInOut(i) {
		return false
	}
	t := d.Slot(i).Type
	for t != nil && t.Kind == ir.TypeArray {
		t = t.Elem
	}
	return t != nil && t.Kind == ir.TypeFB
}

// clockFB reports a built-in that keeps time against the controller's clock:
// a hidden TIME variable (TON's _started, TOF's _stopped, PID's _lastMs).
// User variables do not begin with an underscore, so a user FB's own TIME
// variable does not count.
func clockFB(d *ir.FBDef) bool {
	for _, s := range d.AllSlots() {
		if strings.HasPrefix(s.Name, "_") && s.Type != nil && s.Type.Kind == ir.TypeTime {
			return true
		}
	}
	return false
}

// RestoreLocals writes retained values back into the program's VAR RETAIN
// variables, by name: the load side of RetainedLocals, before the first
// scan. A name the program no longer declares RETAIN is skipped (the
// variable was renamed or is no longer retained); a value that no longer
// fits its variable's type is an error and the variable keeps its initial
// value, as a warm online edit resets a variable whose type changed.
func (p *Program) RestoreLocals(vals map[string]any) []error {
	p.mu.Lock()
	defer p.mu.Unlock()
	var errs []error
	for name, raw := range vals {
		i := -1
		for j, s := range p.prog.Slots {
			if s.Kind == ir.VarLocal && !s.Temp && !s.Constant && ir.SameName(s.Name, name) {
				i = j
				break
			}
		}
		if i < 0 || i >= len(p.frame.Slots) {
			continue
		}
		s := p.prog.Slots[i]
		if !retainedSlot(&s) {
			errs = append(errs, restorePart(p.frame.Slots[i], s.Type, raw, s.Name)...)
			continue
		}
		nv, err := restoreKept(p.frame.Slots[i], s.Type, raw, s.Name)
		errs = append(errs, err...)
		p.frame.Slots[i] = nv
	}
	return errs
}

// restoreLocal assigns raw onto cur, an FB instance variable by variable,
// anything else through ir.SetFieldTyped (each leaf coerced to the kind it
// has, so a DINT stays a DINT and an enumeration comes back named). It
// returns the value to keep: a variable that fits takes its retained value,
// one that does not keeps cur and is reported, so one bad member of an FB
// does not cost the others theirs. A REAL kept as null was NaN (JSON has
// none) and comes back NaN; inside a struct or an array it keeps its
// initial value (dropNulls).
func restoreLocal(cur ir.Value, t *ir.Type, raw any, what string) (ir.Value, []error) {
	if cur.Kind != ir.TypeFB {
		if raw == nil && cur.Kind == ir.TypeReal {
			cur.F = math.NaN()
			return cur, nil
		}
		sv, nulls := dropNulls(cur, t, raw, "retained "+what)
		nv, err := ir.SetFieldTyped(cur, t, nil, sv, "retained "+what)
		if err != nil {
			return cur, []error{&refusedValue{name: what, typ: t, saved: raw, keeps: cur, err: err}}
		}
		return nv, nulls
	}
	if cur.FB == nil || cur.FB.Def == nil || clockFB(cur.FB.Def) {
		return cur, nil // a clock-based instance was never kept: it starts over
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return cur, []error{&refusedValue{name: what, typ: t, saved: raw, keeps: cur,
			err: fmt.Errorf("retained %s: a function-block instance is kept as a mapping of its variables", what)}}
	}
	var errs []error
	for i, s := range cur.FB.Def.AllSlots() {
		if i >= len(cur.FB.Slots) || inOutBlockPin(cur.FB.Def, i) {
			continue
		}
		v, has := savedMember(m, s.Name)
		if !has {
			continue
		}
		nv, err := restoreKept(cur.FB.Slots[i], s.Type, v, what+"."+s.Name)
		errs = append(errs, err...)
		cur.FB.Slots[i] = nv
	}
	return cur, errs
}
