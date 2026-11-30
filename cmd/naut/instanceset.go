package main

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/runtime"
)

// A memory-only instance (#1458 slice 17, one-struct-model §14, Q15) is
// written to a Logix or Siemens target as the tag of its type it is: the
// same controller tag as a tags: row of that type whose init: is the
// instance's set:. These helpers give the writers that init:.

// instanceInits are the instances' set: values, by instance name, in the
// nested shape a tag's init: has. lo gives an array's lower bound by the
// instance and the array's member path (a set: path's index is the TYPE's
// own; an init: list is by position). An instance with no set: has no
// entry: it starts at its TYPE's initial values, as a tag with no init:
// does.
func instanceInits(defs []runtime.TagDef, lo func(instance, path string) int) (map[string]any, error) {
	out := map[string]any{}
	for _, d := range defs {
		if d.Instance == nil || len(d.Instance.Set) == 0 {
			continue
		}
		n, err := nestSet(d.Instance.Set, func(p string) int { return lo(d.Name, p) })
		if err != nil {
			return nil, fmt.Errorf("instance %s: set: %w", d.Name, err)
		}
		out[d.Name] = n
	}
	return out, nil
}

// setNode is one member path while a set: is nested: a leaf value, or
// members by name, or array elements by position.
type setNode struct {
	leaf   any
	isLeaf bool
	fields map[string]*setNode
	elems  map[int]*setNode
}

// nestSet turns a resolved set: (wirebind's canonical member paths:
// "SpeedSP", "Lim.Hi", "Spare[1].Hi", an array named whole as a list) into
// nested maps, with a list for an array indexed by position: the index
// less the array's lower bound, lo(<the array's path>). Positions no path
// names are nil, which the writers read as "the TYPE's initial value".
//
// The paths are applied in byte order, as the runtime applies them
// (runtime/instance_retain.go applySets): an array given whole comes
// before its elements, and an element given too overrides that element of
// the list (Hist: [1, 2, 3] with "Hist[1]": 9 starts at 1, 9, 3).
func nestSet(set map[string]any, lo func(path string) int) (map[string]any, error) {
	root := &setNode{fields: map[string]*setNode{}}
	paths := make([]string, 0, len(set))
	for p := range set {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		v := set[p]
		cur := root
		prefix := ""
		for _, seg := range ir.PathSegments(p) {
			if cur.isLeaf && !cur.expand() {
				return nil, fmt.Errorf("%s: %s is a single value, not an array or a structure", p, prefix)
			}
			if strings.HasPrefix(seg, "[") {
				n, err := strconv.Atoi(strings.TrimSpace(strings.Trim(seg, "[]")))
				if err != nil || cur.fields != nil {
					return nil, fmt.Errorf("%s: %s is not an array", p, prefix)
				}
				pos := n - lo(prefix)
				if pos < 0 {
					return nil, fmt.Errorf("%s: index %d is below the array's lower bound", p, n)
				}
				if cur.elems == nil {
					cur.elems = map[int]*setNode{}
				}
				if cur.elems[pos] == nil {
					cur.elems[pos] = &setNode{}
				}
				cur, prefix = cur.elems[pos], prefix+seg
				continue
			}
			if cur.elems != nil {
				return nil, fmt.Errorf("%s: %s is not a structure", p, prefix)
			}
			if cur.fields == nil {
				cur.fields = map[string]*setNode{}
			}
			if prefix != "" {
				prefix += "."
			}
			cur, prefix = cur.field(seg), prefix+seg
		}
		cur.leaf, cur.isLeaf = v, true
	}
	return root.value().(map[string]any), nil
}

// field is the member named name, matched as the runtime matches a
// member (ir.SameName: case-insensitive), so a member a whole value spelled
// "HI" and a later path's "Hi" are one member; it takes the path's
// spelling, which is the TYPE's.
func (n *setNode) field(name string) *setNode {
	if f := n.fields[name]; f != nil {
		return f
	}
	for k, f := range n.fields {
		if ir.SameName(k, name) {
			delete(n.fields, k)
			n.fields[name] = f
			return f
		}
	}
	f := &setNode{}
	n.fields[name] = f
	return f
}

// expand turns a leaf holding a whole array (a list) or structure (a map)
// into nodes, so a later path can override one element or member of it
// (a null is an empty one). false for a scalar leaf.
func (n *setNode) expand() bool {
	switch v := n.leaf.(type) {
	case nil:
		// An element a list leaves null: the TYPE's start, which a later
		// path fills in as it goes.
	case []any:
		n.elems = map[int]*setNode{}
		for i, e := range v {
			n.elems[i] = &setNode{leaf: e, isLeaf: true}
		}
	case map[string]any:
		n.fields = map[string]*setNode{}
		for k, e := range v {
			n.fields[k] = &setNode{leaf: e, isLeaf: true}
		}
	default:
		return false
	}
	n.leaf, n.isLeaf = nil, false
	return true
}

func (n *setNode) value() any {
	switch {
	case n == nil:
		return nil
	case n.isLeaf:
		return n.leaf
	case n.elems != nil:
		size := 0
		for i := range n.elems {
			if i+1 > size {
				size = i + 1
			}
		}
		l := make([]any, size)
		for i, e := range n.elems {
			l[i] = e.value()
		}
		return l
	}
	m := make(map[string]any, len(n.fields))
	for k, f := range n.fields {
		m[k] = f.value()
	}
	return m
}
