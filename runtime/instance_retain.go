package runtime

import (
	"fmt"
	"sort"

	"github.com/joyautomation/nautilus/lang/ir"
)

// Memory members (struct wiring, #1458 slice 6;
// docs/design/one-struct-model.md §7). An instance's memory members are
// retained unless their entry says memory: initial. Only those leaves are
// saved, in the retain store's own Members section with the type each was
// saved as, never the instance whole: a restart must not bring back a
// command or an old reading. A load takes back only the leaves that are
// retained memory now. One whose member is gone, whose type changed, or
// that is no longer retained memory is discarded, starts at its initial
// value, and is logged and named (ScanStats.RetainDiscardedMembers). A
// restore is not a write: it marks no command as written in this
// leadership.
//
// The instance is not one of the retained tags (Runtime.retainTags): that
// list decides the setpoint default and what a pair's image carries in its
// rest section, which must still carry the instance's initial memory and
// its commands on a hot takeover.
//
// set: gives memory members their initial values over the TYPE's. A
// retained value wins over a changed set: or TYPE initial value on a
// redeploy; the difference shows as a parameter's drift (params.go), named
// by its path ("P102.SpeedSP").

// retLeaf is one retained memory leaf of an instance.
type retLeaf struct {
	path  string   // as the TYPE spells it: "SpeedSP", "Limits.Hi", "Levels[2]"
	canon string   // the node's canonical key
	idx   []int    // its positions below the root
	typ   *ir.Type // its declared type
	// literal: its initial value is written in the project (set:, or an
	// initializer in the TYPE), so a redeploy can bring a new one, and it
	// is a parameter (paramBook).
	literal bool
}

// buildRetained lists the retained memory leaves. Caller is newInstInfo.
func (in *instInfo) buildRetained() {
	var walk func(n *knode, idx []int)
	walk = func(n *knode, idx []int) {
		if !n.leaf {
			for i := range n.kids {
				walk(&n.kids[i], append(append([]int(nil), idx...), i))
			}
			return
		}
		if n.kind != MemberMemory || (n.initial && !mutRuntime("retain_initial_members")) {
			return
		}
		t, err := memberType(in.typ, ir.PathSegments(n.path))
		if err != nil || t == nil {
			return
		}
		in.retained = append(in.retained, retLeaf{path: n.path, canon: n.canon, idx: idx, typ: t, literal: in.typeLiteral(n.path)})
	}
	walk(&in.root, nil)
}

// typeLiteral reports whether the TYPE gives the member at path an initial
// value of its own: an initializer on it or on a struct member it lies in.
func (in *instInfo) typeLiteral(path string) bool {
	cur := in.typ
	for _, s := range ir.PathSegments(path) {
		switch {
		case cur == nil:
			return false
		case cur.Kind == ir.TypeArray:
			cur = cur.Elem
		case cur.Kind == ir.TypeStruct && cur.Struct != nil:
			i, ok := fieldIndex(cur.Struct, s)
			if !ok {
				return false
			}
			f := cur.Struct.Fields[i]
			if f.Init.Kind != ir.TypeVoid {
				return true
			}
			cur = f.Type
		default:
			return false
		}
	}
	return false
}

// applySets seeds each instance's set: values over its TYPE's initial
// values, and marks the retained leaves set: names as literal. A path that
// is not a memory leaf, or a value it cannot hold, is an error naming the
// instance and the member. Caller is New, after the seed.
func (t *Tags) applySets() error {
	for _, in := range t.instList {
		if len(in.set) == 0 {
			continue
		}
		cur, err := t.ReadGlobal(in.name)
		if err != nil {
			return fmt.Errorf("instance %s: %w", in.name, err)
		}
		paths := make([]string, 0, len(in.set))
		for p := range in.set {
			paths = append(paths, p)
		}
		sort.Strings(paths)
		canon := make(map[string]string, len(paths))
		for _, p := range paths {
			segs := ir.PathSegments(p)
			n, ok := in.nodeAt(segs)
			switch {
			case !ok || len(segs) == 0:
				return fmt.Errorf("instance %s: set: %s: type %s has no such member", in.name, p, in.typName)
			case n.hasRO || n.hasDel || !allMemory(n):
				return fmt.Errorf("instance %s: set: %s is %s, not memory: set: gives an initial value to a memory member only", in.name, p, firstNotMemory(n).kind)
			}
			if prev, dup := canon[n.canon]; dup {
				return fmt.Errorf("instance %s: set: %s and %s are one member", in.name, prev, p)
			}
			canon[n.canon] = p
			nv, err := ir.SetFieldTypedStrict(cur, in.typ, segs, in.set[p], in.name)
			if err != nil {
				return fmt.Errorf("instance %s: set: %w", in.name, err)
			}
			cur = nv
			for i := range in.retained {
				if pathUnder(in.retained[i].canon, n.canon) {
					in.retained[i].literal = true
				}
			}
		}
		if err := t.WriteGlobal(in.name, cur); err != nil {
			return fmt.Errorf("instance %s: set: %w", in.name, err)
		}
	}
	return nil
}

func allMemory(n *knode) bool {
	return firstNotMemory(n) == nil
}

func firstNotMemory(n *knode) *knode {
	if n.leaf {
		if n.kind != MemberMemory {
			return n
		}
		return nil
	}
	for i := range n.kids {
		if f := firstNotMemory(&n.kids[i]); f != nil {
			return f
		}
	}
	return nil
}

// RetainedMembers lists, per instance, the member paths that are retained
// memory, as the TYPE spells them. Experimental, as InstanceTag is.
func (r *Runtime) RetainedMembers() map[string][]string {
	var out map[string][]string
	for _, in := range r.tags.instList {
		if len(in.retained) == 0 {
			continue
		}
		if out == nil {
			out = map[string][]string{}
		}
		ps := make([]string, len(in.retained))
		for i, l := range in.retained {
			ps[i] = l.path
		}
		out[in.name] = ps
	}
	return out
}

// noteParamWriteLocked tells the parameter book about an outside write
// that landed: a flat tag's value, or each retained member parameter at or
// under a member the write set (an object names its members). Caller holds
// t.mu.
func (t *Tags) noteParamWriteLocked(path string, value any, by string) {
	root, segs := ir.SplitAddress(path)
	if in := t.instanceOf(root); in != nil {
		cur, key, ok := t.lookupLocked(in.name)
		if !ok {
			return
		}
		var targets []string // canonical paths the write set
		at := func(segs []string) {
			if n, found := in.nodeAt(segs); found {
				targets = append(targets, n.canon)
			}
		}
		if m, isMap := value.(map[string]any); isMap && !mutRuntime("param_note_every_member") {
			for _, p := range flattenWrite(m) {
				at(append(append([]string(nil), segs...), ir.PathSegments(p)...))
			}
		} else {
			at(segs)
		}
		v := t.liveLocked(key, cur)
		for _, l := range in.retained {
			hit := false
			for _, c := range targets {
				hit = hit || c == "" || pathUnder(l.canon, c)
			}
			if !hit {
				continue
			}
			if lv, ok := valueAt(v, l.idx); ok {
				t.paramNote(in.name+addrSuffix(l.path), by, plainNumeric(lv))
			}
		}
		return
	}
	if tv, name, ok := t.lookupLocked(path); ok {
		t.paramNote(path, by, plainNumeric(t.liveLocked(name, tv)))
	}
}

// memberParam is a retained member that is a parameter: where its value
// lives.
type memberParam struct {
	in  *instInfo
	idx []int
}

// initMemberParams records each retained memory leaf with a literal
// initial value as a parameter, named by its full path, with the value it
// was seeded at (set:, else the TYPE's) as its init. Caller is New, after
// applySets and before any retained value is loaded.
func (r *Runtime) initMemberParams() {
	for _, in := range r.tags.instList {
		if len(in.retained) == 0 {
			continue
		}
		v, err := r.tags.ReadGlobal(in.name)
		if err != nil {
			continue
		}
		for _, l := range in.retained {
			if !l.literal && !mutRuntime("param_every_member") {
				continue
			}
			lv, ok := valueAt(v, l.idx)
			if !ok {
				continue
			}
			name := in.name + addrSuffix(l.path)
			b := &r.params
			if b.inits == nil {
				b.inits = map[string]any{}
			}
			b.inits[name] = plainNumeric(lv)
			if b.byKey == nil {
				b.byKey = map[string]string{}
			}
			b.byKey[ir.NameKey(name)] = name
			if b.members == nil {
				b.members = map[string]memberParam{}
			}
			b.members[name] = memberParam{in: in, idx: l.idx}
			if !scalarParamType(l.typ.String()) {
				if b.manual == nil {
					b.manual = map[string]string{}
				}
				b.manual[name] = manualWhy(l.typ)
			}
		}
	}
}

// manualWhy says why a member parameter of type t is not pulled or reset
// by the tools yet, and what to do instead.
func manualWhy(t *ir.Type) string {
	return "a " + t.String() + " member is not pulled or reset by naut params yet: change its set: in the project, or write the value on the controller, by hand"
}

// readParam is a parameter's live value: a flat tag's, or a member's.
func (r *Runtime) readParam(name string, mp memberParam, isMember bool) (any, bool) {
	if !isMember {
		v, err := r.tags.readActual(name)
		if err != nil {
			return nil, false
		}
		return plainNumeric(v), true
	}
	v, err := r.tags.readActual(mp.in.name)
	if err != nil {
		return nil, false
	}
	lv, ok := valueAt(v, mp.idx)
	if !ok {
		return nil, false
	}
	return plainNumeric(lv), true
}
