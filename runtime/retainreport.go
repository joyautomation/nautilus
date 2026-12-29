//go:build !js

package runtime

import (
	"cmp"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/ir"
)

// What the last retain load did not restore, for ScanStats (#2190).

// resetRetainReport empties the list: each load has its own.
func (r *Runtime) resetRetainReport(unread bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stats.RetainRefused, r.stats.RetainRefusedCount, r.stats.RetainUnread = nil, 0, unread
	r.refusedSeen = nil
}

func compareRefused(a, b RetainRefused) int {
	return cmp.Or(cmp.Compare(a.Tag, b.Tag), cmp.Compare(a.Task, b.Task),
		cmp.Compare(a.Variable, b.Variable), cmp.Compare(a.Member, b.Member), cmp.Compare(a.Kind, b.Kind))
}

// noteRefused adds a row, once per kind and name in a load, keeping the
// first retainRefusedMax in name order and counting all. keeps is nil for
// none. A value JSON cannot carry (a NaN) is left out of its row: in it,
// it would cost the whole of /api/state.
func (r *Runtime) noteRefused(row RetainRefused, saved, keeps any) {
	row.Saved, row.Keeps = rawJSON(saved), nil
	if keeps != nil {
		row.Keeps = rawJSON(keeps)
	}
	key := strings.Join([]string{row.Kind, row.Tag, row.Task, row.Variable, row.Member}, "\x00")
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.refusedSeen[key] {
		return
	}
	if r.refusedSeen == nil {
		r.refusedSeen = map[string]bool{}
	}
	r.refusedSeen[key] = true
	r.stats.RetainRefusedCount++
	i, _ := slices.BinarySearchFunc(r.stats.RetainRefused, row, compareRefused)
	r.stats.RetainRefused = slices.Insert(r.stats.RetainRefused, i, row)
	if len(r.stats.RetainRefused) > retainRefusedMax {
		r.stats.RetainRefused = r.stats.RetainRefused[:retainRefusedMax]
	}
}

func rawJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}

// noteRefusedValue is noteRefused for a value that did not fit: what is
// "tag" or "variable", task the program of a variable.
func (r *Runtime) noteRefusedValue(what, task string, e *refusedValue) {
	name := strings.TrimPrefix(strings.TrimPrefix(e.name, "tag "), "retained ")
	row := RetainRefused{Kind: RetainRefusedType, Type: e.keeps.Kind.String()}
	if e.typ != nil {
		row.Type = e.typ.String()
	}
	if what == "tag" {
		row.Tag = name
	} else {
		row.Task, row.Variable = task, name
	}
	r.noteRefused(row, e.saved, plain(e.keeps))
}

// noteRefusedSubstitutes adds the substitutes a load ended because the
// project no longer allows them. Not under t.mu.
func (r *Runtime) noteRefusedSubstitutes(evs []SubstituteEvent) {
	for _, ev := range evs {
		if ev.Reason != SubstituteReasonRefusedAtLoad {
			continue
		}
		row := RetainRefused{Kind: RetainRefusedSubstitute, Tag: ev.Entry.Name}
		root, segs := ir.SplitAddress(ev.Entry.Name)
		if t := r.tags.TypeOf(root); t != nil {
			if mt, err := memberType(t, segs); err == nil {
				row.Type = mt.String()
			}
		}
		keeps, _ := r.tags.ReadPath(ev.Entry.Name)
		if v, ok := keeps.(ir.Value); ok {
			keeps = plain(v)
		}
		r.noteRefused(row, ev.Entry.Value, keeps)
	}
}

// noteGoneTag adds a saved tag the project no longer declares. Gone values
// are state only: no retain error, no fault.
func (r *Runtime) noteGoneTag(name string, saved any) {
	if r.declaredTags[ir.NameKey(name)] {
		return
	}
	if v, err := r.tags.ReadGlobal(name); err == nil && v.Kind != ir.TypeVoid {
		return
	}
	r.noteRefused(RetainRefused{Kind: RetainRefusedGone, Tag: name}, saved, nil)
}

// noteGoneLocals adds the saved locals of a task, and the saved members of
// their block instances, that its program no longer has.
func (r *Runtime) noteGoneLocals(task string, p *Program, vals map[string]any) {
	found := map[string]any{}
	gone := func(path string, saved any) { found[path] = saved }
	if p == nil {
		for name, raw := range vals {
			gone(name, raw)
		}
	} else {
		p.mu.Lock()
		for name, raw := range vals {
			i := slices.IndexFunc(p.prog.Slots, func(s ir.VarSlot) bool { return ir.SameName(s.Name, name) })
			if i < 0 || i >= len(p.frame.Slots) {
				gone(name, raw)
				continue
			}
			s := p.prog.Slots[i]
			goneMembers(p.frame.Slots[i], s.Type, raw, name, retainedSlot(&s), gone)
		}
		p.mu.Unlock()
	}
	for path, saved := range found {
		r.noteRefused(RetainRefused{Kind: RetainRefusedGone, Task: task, Variable: path}, saved, nil)
	}
}

// goneMembers calls gone for each saved member of a block instance or of a
// struct, and each saved subscript of an array, that a variable of type t no
// longer has and that restoring it passes over in silence. whole says cur is
// restored by restoreKept: a struct or array with no blocks is then written
// as one value, and refused out loud, so it is not listed here too.
func goneMembers(cur ir.Value, t *ir.Type, raw any, path string, whole bool, gone func(string, any)) {
	m, ok := raw.(map[string]any)
	if !ok {
		return
	}
	switch cur.Kind {
	case ir.TypeFB:
		if cur.FB == nil || cur.FB.Def == nil || clockFB(cur.FB.Def) {
			return
		}
		slots := cur.FB.Def.AllSlots()
		for k, v := range m {
			i := slices.IndexFunc(slots, func(s ir.FBSlot) bool { return ir.SameName(s.Name, k) })
			if i < 0 || i >= len(cur.FB.Slots) {
				gone(path+"."+k, v)
				continue
			}
			goneMembers(cur.FB.Slots[i], slots[i].Type, v, path+"."+k, whole || slots[i].Retain, gone)
		}
	case ir.TypeStruct:
		if cur.Struct == nil || whole && !holdsBlocks(cur) {
			return
		}
		for k, v := range m {
			i := slices.IndexFunc(cur.Struct.Fields, func(f ir.StructField) bool { return ir.SameName(f.Name, k) })
			if i < 0 || i >= len(cur.Fld) {
				gone(path+"."+k, v)
				continue
			}
			goneMembers(cur.Fld[i], cur.Struct.Fields[i].Type, v, path+"."+k, whole && wholeByMember(cur), gone)
		}
	case ir.TypeArray:
		if t == nil || whole && !holdsBlocks(cur) {
			return
		}
		for k, v := range m {
			n, err := strconv.Atoi(k)
			if i := n - t.ArrLoBound; err != nil || i < 0 || i >= len(cur.Arr) {
				gone(path+"["+k+"]", v)
			} else {
				goneMembers(cur.Arr[i], t.Elem, v, path+"["+k+"]", whole && wholeByMember(cur), gone)
			}
		}
	}
}
