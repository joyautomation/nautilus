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
func nestSet(set map[string]any, lo func(path string) int) (map[string]any, error) {
	root := &setNode{fields: map[string]*setNode{}}
	// In byte order a path comes before every path it is a prefix of, so a
	// member given whole and then by member is met inside the walk.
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
			if cur.isLeaf {
				return nil, fmt.Errorf("%s: %s is given whole and by member", p, prefix)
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
			if cur.fields[seg] == nil {
				cur.fields[seg] = &setNode{}
			}
			if prefix != "" {
				prefix += "."
			}
			cur, prefix = cur.fields[seg], prefix+seg
		}
		cur.leaf, cur.isLeaf = v, true
	}
	return root.value().(map[string]any), nil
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
