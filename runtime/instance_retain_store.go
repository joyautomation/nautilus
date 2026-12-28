//go:build !js

package runtime

import (
	"log/slog"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/retain"
)

// Saving and loading an instance's retained memory members
// (instance_retain.go): the controller's. The playground's wasm keeps no
// retain store (instance_retain_js.go).

// retainedMembers is what a save writes for the instances: each retained
// memory leaf's actual value (a force is not retained) and its type. The
// second result is the same values by full path ("P102.SpeedSP"), for the
// parameters' bases.
func (r *Runtime) retainedMembers(read func(string) (ir.Value, error)) (map[string]map[string]retain.Member, map[string]any) {
	var out map[string]map[string]retain.Member
	var flat map[string]any
	for _, in := range r.tags.instList {
		if len(in.retained) == 0 {
			continue
		}
		v, err := read(in.name)
		if err != nil {
			continue
		}
		m := make(map[string]retain.Member, len(in.retained))
		for _, l := range in.retained {
			lv, ok := valueAt(v, l.idx)
			if !ok {
				continue
			}
			pv := plainNumeric(lv)
			m[l.path] = retain.Member{Type: typeKey(l.typ), Value: pv}
			if flat == nil {
				flat = map[string]any{}
			}
			flat[in.name+addrSuffix(l.path)] = pv
		}
		if out == nil {
			out = map[string]map[string]retain.Member{}
		}
		out[in.name] = m
	}
	return out, flat
}

// applyMembers restores the retained memory members a store or an image
// holds, leaf by leaf onto each instance's live value. What it cannot take
// is discarded and named (noteDiscardedMember). It is not a write: no
// command is marked written by it.
func (r *Runtime) applyMembers(members map[string]map[string]retain.Member) {
	names := make([]string, 0, len(members))
	for name := range members {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		saved := members[name]
		in := r.tags.instanceOf(name)
		if in == nil {
			for _, p := range sortedPaths(saved) {
				r.noteDiscardedMember(name+addrSuffix(p), "the project has no instance "+name+" any more")
				r.noteRefused(RetainRefused{Kind: RetainRefusedGone, Member: name + addrSuffix(p)}, saved[p].Value, nil)
			}
			continue
		}
		r.tags.mu.Lock()
		cur, key, ok := r.tags.lookupLocked(in.name)
		if !ok {
			r.tags.mu.Unlock()
			continue
		}
		nv := r.tags.writeBase(key, cur)
		changed := false
		var discards [][2]string
		var rows []RetainRefused
		var values []any
		drop := func(kind, typ, full, why string, saved any) {
			discards = append(discards, [2]string{full, why})
			rows = append(rows, RetainRefused{Kind: kind, Member: full, Type: typ})
			values = append(values, saved)
		}
		for _, p := range sortedPaths(saved) {
			sm := saved[p]
			full := in.name + addrSuffix(p)
			segs := ir.PathSegments(p)
			n, found := in.nodeAt(segs)
			if !found || !n.leaf {
				drop(RetainRefusedGone, "", full, "type "+in.typName+" has no such member any more", sm.Value)
				continue
			}
			if (n.kind != MemberMemory || n.initial) && !mutRuntime("retain_load_any_member") {
				what := "is " + n.kind.String() + " now"
				if n.kind == MemberMemory {
					what = "is memory: initial now"
				}
				drop(RetainRefusedGone, "", full, "it "+what+", not retained memory", sm.Value)
				continue
			}
			mt, err := memberType(in.typ, segs)
			if err != nil {
				drop(RetainRefusedType, "", full, err.Error(), sm.Value)
				continue
			}
			if sm.Type != "" && !strings.EqualFold(sm.Type, typeKey(mt)) && !mutRuntime("retain_member_type_converted") {
				drop(RetainRefusedType, typeKey(mt), full, "its type changed from "+sm.Type+" to "+typeKey(mt), sm.Value)
				continue
			}
			set := ir.SetFieldTyped
			if mt.Enum != nil && !mutRuntime("retain_enum_any_value") {
				set = ir.SetFieldTypedStrict // only a member of the enumeration
			}
			v, err := set(nv, in.typ, segs, sm.Value, in.name)
			if err != nil {
				drop(RetainRefusedType, typeKey(mt), full, strings.TrimPrefix(err.Error(), full+": "), sm.Value)
				continue
			}
			nv, changed = v, true
		}
		if changed {
			r.tags.writeLocked(key, nv)
		}
		r.tags.mu.Unlock()
		for _, d := range discards {
			r.noteDiscardedMember(d[0], d[1])
		}
		for i, row := range rows {
			var keeps any
			if row.Kind == RetainRefusedType {
				keeps, _ = r.tags.ReadPath(row.Member)
			}
			r.noteRefused(row, values[i], keeps)
		}
	}
}

func sortedPaths(m map[string]retain.Member) []string {
	out := make([]string, 0, len(m))
	for p := range m {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// noteDiscardedMember logs a retained member a load did not take, once per
// member, and names it in the retain diagnostics. The member starts at its
// initial value.
func (r *Runtime) noteDiscardedMember(path, why string) {
	line := path + ": " + why
	r.mu.Lock()
	seen := slices.Contains(r.stats.RetainDiscardedMembers, line)
	if !seen {
		r.stats.RetainDiscardedMembers = append(r.stats.RetainDiscardedMembers, line)
	}
	r.mu.Unlock()
	if !seen {
		slog.Warn("runtime: a retained member was discarded; it starts at its initial value", "member", path, "why", why)
	}
}

// typeKey is the type a retained member is saved as, and compared by on a
// load: its IEC name, and for an enumeration its members in order, so a
// redeploy that reorders or changes them discards the value rather than
// giving the same number a new meaning (Fable on #1527).
func typeKey(t *ir.Type) string {
	if t == nil || t.Enum == nil || mutRuntime("retain_enum_any_value") {
		return t.String()
	}
	names := make([]string, len(t.Enum.Members))
	for i, m := range t.Enum.Members {
		names[i] = m.Name + "=" + strconv.FormatInt(m.Value, 10)
	}
	return t.String() + "(" + strings.Join(names, ",") + ")"
}
