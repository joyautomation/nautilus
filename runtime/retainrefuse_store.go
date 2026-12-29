//go:build !js

package runtime

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"

	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/retain"
)

// savedMax bounds the saved value a log line carries.
const savedMax = 80

// restoreTag puts one retained tag's saved value back, or returns why it
// does not fit, or the null members it left out (dropNulls). Not for a
// global instance (restoreInstances).
func (r *Runtime) restoreTag(name string, v any) []error {
	if v == nil {
		// Not a value: a REAL that was NaN when it was saved (JSON has
		// none), so no error, or it would come back at every restart.
		// The tag keeps what it has.
		return nil
	}
	cur, err := r.tags.ReadGlobal(name)
	if err != nil || cur.Kind == ir.TypeVoid {
		// Retained by name (Options.RetainTags) with no declaration
		// that seeds it: no type to hold the value to. A mapping or a
		// list cannot make a tag from nothing.
		if _, ok := irValue(v); !ok {
			return []error{&refusedValue{name: name, saved: v, keeps: cur, err: fmt.Errorf("tag %s: no declaration gives it a type or an initial value", name)}}
		}
		r.tags.setAny(name, v)
		return nil
	}
	// Every other value goes back through ir.SetFieldTyped, against
	// the tag's declared type, exactly like an operator's whole-tag
	// write (Tags.SetPath). JSON has one kind of number and no types,
	// so this is what brings a DINT back as a DINT, a TIME as a TIME
	// and an enumeration named, and what refuses a value of another
	// kind: a tag whose type changed between two versions of the
	// project (#2148). A struct merges member by member and an array
	// element by element from its declared lower bound, recursively, so
	// an array of structs and an ARRAY[..,..] restore the same way.
	//
	// A retained list LONGER than the declared array (the project
	// shrank it) is refused too: dropping the tail would be a guess
	// about which elements still mean what. A shorter one (the array
	// grew) restores its prefix and the new elements keep their seeds.
	//
	// A refused tag keeps the value it has, its seed at a start, and
	// costs no other tag its value (noteRefusedTags).
	t := r.tags.TypeOf(name)
	base := cur
	if t != nil && t.Kind != cur.Kind {
		base = ir.Zero(t) // a Go write gave the tag another kind meanwhile
	}
	sv, nulls := dropNulls(base, t, v, "tag "+name)
	nv, err := ir.SetFieldTyped(base, t, nil, sv, "tag "+name)
	if err != nil {
		return []error{&refusedValue{name: name, typ: t, saved: v, keeps: cur, err: err}}
	}
	// setAny: a restore puts a declared tag's own value back under its
	// own name — it is configuration, not an operator write, so it does
	// not go through Set's member-path guard.
	r.tags.setAny(name, nv)
	return nulls
}

// dropNulls is a saved value without the null members of its structs, at
// any depth, for the value cur (of type t, nil when undeclared) of name. A REAL member that
// was NaN when it was saved is a null, and as a value it would fit nothing
// and cost the whole struct its saved values; left out, only that member
// keeps what it has. A list keeps its null elements, which ir.SetFieldTyped
// skips the same way. saved is not changed.
//
// A null member of another type is left out as well, and returned to be
// logged: no save writes one, so the store was edited, and the next save
// ends it.
func dropNulls(cur ir.Value, t *ir.Type, saved any, name string) (any, []error) {
	var nulls []error
	switch x := saved.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, v := range x {
			if v != nil && !composite(v) {
				out[k] = v
				continue
			}
			var m ir.Value
			var mt *ir.Type
			if cur.Struct != nil {
				for i, f := range cur.Struct.Fields {
					if i < len(cur.Fld) && ir.SameName(f.Name, k) {
						m, mt = cur.Fld[i], f.Type
					}
				}
			}
			if v != nil {
				nv, sub := dropNulls(m, mt, v, name+"."+k)
				out[k], nulls = nv, append(nulls, sub...)
			} else if mt != nil && mt.Kind != ir.TypeReal {
				nulls = append(nulls, &refusedValue{name: name + "." + k, typ: mt, keeps: m, null: true,
					err: fmt.Errorf("%s.%s: want %s, got nothing", name, k, mt)})
			}
		}
		return out, nulls
	case []any:
		var et *ir.Type
		lo := 0
		if t != nil && t.Kind == ir.TypeArray {
			et, lo = t.Elem, t.ArrLoBound
		}
		out := slices.Clone(x)
		for i, v := range x {
			if !composite(v) {
				continue // a long table of numbers costs its copy, no more
			}
			var e ir.Value
			if i < len(cur.Arr) {
				e = cur.Arr[i]
			}
			nv, sub := dropNulls(e, et, v, fmt.Sprintf("%s[%d]", name, lo+i))
			out[i], nulls = nv, append(nulls, sub...)
		}
		return out, nulls
	}
	return saved, nil
}

// composite reports whether a saved value is a struct's or an array's.
func composite(v any) bool {
	switch v.(type) {
	case map[string]any, []any:
		return true
	}
	return false
}

// noteRefusedTags reports the retained tags one load refused: a line each
// in the log, one retain error for the load naming them all, and
// __Substitute_Fault, since the logic runs on another value than the one
// that was kept. That fault is the store load's own to raise (full): a
// carried image's load follows a store failure, which raised it already.
func (r *Runtime) noteRefusedTags(errs []error, full bool) {
	r.warnRefused("tag", "", errs)
	if errs = counted(errs); len(errs) == 0 {
		return
	}
	r.noteRetainError(fmt.Errorf("retained tags not restored, their saved values do not fit (%d; the values that fit were restored): %w",
		len(errs), errors.Join(errs...)))
	if full {
		r.raiseSubstituteFault(&r.tags.subValueFault, SubstituteReasonRetainValueRefused)
	}
}

// counted is errs without the null members, which are logged and no more.
func counted(errs []error) []error {
	var out []error
	for _, err := range errs {
		if e, ok := err.(*refusedValue); !ok || !e.null {
			out = append(out, err)
		}
	}
	return out
}

// warnRefused logs each value a load refused, once per value and in name
// order, so two starts on one store log the same. what is "tag" or
// "variable", task the program of a variable.
func (r *Runtime) warnRefused(what, task string, errs []error) {
	slices.SortFunc(errs, func(a, b error) int { return strings.Compare(a.Error(), b.Error()) })
	log := r.log
	if log == nil {
		log = slog.Default()
	}
	for _, err := range errs {
		var e *refusedValue
		if !errors.As(err, &e) {
			continue
		}
		args := []any{what, strings.TrimPrefix(strings.TrimPrefix(e.name, "tag "), "retained ")} // a member's path begins so
		if task != "" {
			args = append(args, "task", task)
		}
		typ := e.keeps.Kind.String()
		if e.typ != nil {
			typ = e.typ.String()
		}
		r.noteRefusedValue(what, task, e)
		log.Warn("runtime: a retained value does not fit its declared type and was not restored: it keeps the value it has, its initial value at a start; the values that fit were restored",
			append(args, "type", typ, "saved", clip(e.saved), "keeps", clip(plain(e.keeps)), "refused", len(errs), "error", e.err)...)
	}
}

// clip is a value as JSON, cut to savedMax characters.
func clip(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(err)
	}
	if s := []rune(string(b)); len(s) > savedMax {
		return string(s[:savedMax]) + "..."
	}
	return string(b)
}

// raiseSubstituteFault sets one of the two faults a retain load can leave
// (subLoadFault, subValueFault), which the next load clears. A project with
// no substitutable input has nothing to flag.
func (r *Runtime) raiseSubstituteFault(fault *bool, reason string) {
	if len(r.subRoots) == 0 {
		return
	}
	r.subMu.Lock()
	defer r.subMu.Unlock()
	t := r.tags
	t.mu.Lock()
	was := *fault
	*fault = true
	t.syncSubLocked()
	t.mu.Unlock()
	if was {
		return
	}
	evs := []SubstituteEvent{{Kind: SubstituteEventFault, Reason: reason, By: "system", AtMs: r.wallNow().UnixMilli()}}
	logSubEvents(evs)
	r.subEvents.push(evs)
}

// clearLoadFaultsLocked ends the faults the last retain load left, when a
// load has read the store, and appends their events. Caller holds t.mu.
func (t *Tags) clearLoadFaultsLocked(evs []SubstituteEvent, at int64) []SubstituteEvent {
	end := func(fault *bool, reason string) {
		if *fault {
			*fault = false
			evs = append(evs, SubstituteEvent{Kind: SubstituteEventFaultClear, Reason: reason, By: "system", AtMs: at})
		}
	}
	end(&t.subLoadFault, SubstituteReasonRetainLoadFailed)
	end(&t.subValueFault, SubstituteReasonRetainValueRefused)
	return evs
}

// warnOutOfRange says which restored values are outside their tag's or
// member's min/max. They are kept: a range refuses writes from outside and
// never clamps (a change of the range is how one gets here).
func (r *Runtime) warnOutOfRange(st retain.State) {
	names := slices.Collect(maps.Keys(st.Tags))
	for inst, members := range st.Members {
		for p := range members {
			names = append(names, inst+addrSuffix(p))
		}
	}
	slices.Sort(names)
	log := r.log
	if log == nil {
		log = slog.Default()
	}
	for _, name := range names {
		rg, ok := r.tags.Range(name)
		if !ok {
			continue
		}
		v, found := r.tags.ReadPath(name)
		if !found {
			continue
		}
		f, ok := paramNum(v)
		if !ok || !((rg.Min != nil && f < *rg.Min) || (rg.Max != nil && f > *rg.Max)) {
			continue
		}
		bound := func(b *float64) any {
			if b == nil {
				return "none"
			}
			return *b
		}
		log.Warn("runtime: a restored value is outside its tag's range; it is kept", "tag", name, "value", f, "min", bound(rg.Min), "max", bound(rg.Max))
	}
}
