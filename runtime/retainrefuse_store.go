//go:build !js

package runtime

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/joyautomation/nautilus/lang/ir"
)

// savedMax bounds the saved value a log line carries.
const savedMax = 80

// restoreTag puts one retained tag's saved value back, or returns why it
// does not fit. Not for a global instance (restoreInstances).
func (r *Runtime) restoreTag(name string, v any) *refusedValue {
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
			return &refusedValue{name: name, saved: v, keeps: cur, err: fmt.Errorf("tag %s: no declaration gives it a type or an initial value", name)}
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
	nv, err := ir.SetFieldTyped(base, t, nil, dropNulls(v), "tag "+name)
	if err != nil {
		return &refusedValue{name: name, typ: t, saved: v, keeps: cur, err: err}
	}
	// setAny: a restore puts a declared tag's own value back under its
	// own name — it is configuration, not an operator write, so it does
	// not go through Set's member-path guard.
	r.tags.setAny(name, nv)
	return nil
}

// dropNulls is a saved value without the null members of its mappings, at
// any depth. A REAL member that was NaN when it was saved is a null, and as
// a value it would fit nothing and cost the whole struct its saved values;
// left out, only that member keeps what it has. A list keeps its null
// elements, which ir.SetFieldTyped skips the same way. raw is not changed.
func dropNulls(raw any) any {
	switch x := raw.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, v := range x {
			if v != nil {
				out[k] = dropNulls(v)
			}
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, v := range x {
			out[i] = dropNulls(v)
		}
		return out
	}
	return raw
}

// noteRefusedTags reports the retained tags one load refused: a line each
// in the log, one retain error for the load naming them all, and
// __Substitute_Fault, since the logic runs on another value than the one
// that was kept. That fault is the store load's own to raise (full): a
// carried image's load follows a store failure, which raised it already.
func (r *Runtime) noteRefusedTags(refused []*refusedValue, full bool) {
	slices.SortFunc(refused, func(a, b *refusedValue) int { return strings.Compare(a.name, b.name) })
	errs := make([]error, len(refused))
	for i, e := range refused {
		errs[i] = e
	}
	r.warnRefused("tag", "", errs)
	r.noteRetainError(fmt.Errorf("retained tags not restored, their saved values do not fit (%d; the values that fit were restored): %w",
		len(errs), errors.Join(errs...)))
	if full {
		r.substituteLoadFailed()
	}
}

// warnRefused logs each value a load refused, once per value. what is
// "tag" or "variable", task the program of a variable.
func (r *Runtime) warnRefused(what, task string, errs []error) {
	log := r.log
	if log == nil {
		log = slog.Default()
	}
	for _, err := range errs {
		var e *refusedValue
		if !errors.As(err, &e) {
			continue
		}
		args := []any{what, strings.TrimPrefix(e.name, "tag ")} // an instance's path begins "tag "
		if task != "" {
			args = append(args, "task", task)
		}
		typ := e.keeps.Kind.String()
		if e.typ != nil {
			typ = e.typ.String()
		}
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
