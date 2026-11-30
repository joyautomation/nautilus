//go:build !js

package runtime

import (
	"strings"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/lang/ir"
)

// A driver's word on the members below an instance's delivery keys (#1458
// slice 14): a Sparkplug host filling an instance from one Template metric
// knows each member's own quality from the edge. The controller's drivers
// only: no driver of the playground says it (instance_subq_js.go), so the
// browser build carries none of this.

// saidBelow indexes the dotted names a driver said something about by
// their root (ir.NameKey), so rollInstance finds the paths said below an
// instance's keys without walking the whole map for each instance. nil
// when there are none.
func saidBelow(said map[string]nio.Quality) map[string][]string {
	var out map[string][]string
	for name := range said {
		root, rest, dotted := strings.Cut(name, ".")
		if !dotted || rest == "" {
			continue
		}
		if out == nil {
			out = map[string][]string{}
		}
		k := ir.NameKey(root)
		out[k] = append(out[k], name)
	}
	return out
}

// subsSaid sorts what the driver said below in's root that is no exact key
// spelling: a key spelled another way (alsoSaid, by key, nil when none;
// foreign, those names) or a member below a key (raw, with the deepest key
// covering it). A name the
// type lacks, or below no key, is left out.
func (in *instInfo) subsSaid(said map[string]nio.Quality, below map[string][]string) (alsoSaid []nio.Quality, raw []subQ, foreign []string) {
	if names := below[ir.NameKey(in.name)]; len(names) > 0 && !mutRuntime("sub_quality_ignored") {
		for _, name := range names {
			_, segs := ir.SplitAddress(name)
			n, ok := in.nodeAt(segs)
			if !ok || len(segs) == 0 {
				continue
			}
			at := -1
			for i, k := range in.keys {
				if k.node == n {
					at = -2 - i // the key itself
					break
				}
				if pathUnder(n.canon, k.node.canon) && (at < 0 || len(k.node.canon) > len(in.keys[at].node.canon)) {
					at = i // the deepest key covering it
				}
			}
			switch {
			case at <= -2:
				i := -2 - at
				if name == in.keys[i].key {
					continue // rollInstance reads it under its own spelling
				}
				if alsoSaid == nil {
					alsoSaid = make([]nio.Quality, len(in.keys))
				}
				alsoSaid[i] = worstQ(alsoSaid[i], said[name])
				foreign = append(foreign, name)
			case at >= 0:
				raw = append(raw, subQ{name: name, node: n, key: at, q: said[name]})
			}
		}
	}
	return alsoSaid, raw, foreign
}

// withSubs folds the subs into the quality of the member at path p ("" for
// the whole instance), whose keys' qualities are qs: a sub below p rolls up
// with them (instanceQuality, as keys beneath a member do), and one at or
// above p is the worse of the two.
func (roll instRoll) withSubs(p string, qs []nio.Quality) nio.Quality {
	var over []nio.Quality
	for _, s := range roll.subs {
		c := s.node.canon
		switch {
		case p != "" && pathUnder(p, c):
			over = append(over, s.q)
		case p == "" || pathUnder(c, p):
			qs = append(qs, s.q)
		}
	}
	q, _ := instanceQuality(qs)
	for _, o := range over {
		q = worstQ(q, o)
	}
	return q
}
