//go:build !js

package runtime

import (
	"strings"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/lang/ir"
)

// InstanceMemberQualities is TagQuality for every leaf member of every
// instance at once: instance tag (its stored name) → leaf path ("P101.Speed",
// "P101.Status.Code", as the type spells it) → quality, the non-Good ones
// only. A leaf is a member that is not itself a struct (an array is one
// leaf), which is exactly the member metric a Sparkplug Template carries, so
// the edge can put each member's quality on its own metric (sparkplug
// quality.go).
//
// Each answer is TagQuality's for that path, so a leaf under a key that
// covers more than it (a fill delivering the whole instance, a member entry
// naming a sub-struct) takes that key's quality, and an array takes its
// elements' worst. The driver is asked once and each instance rolled once,
// and an instance with nothing wrong (every key Good, every expression Good,
// no substitute) is passed over without walking its members, so a healthy
// plant pays one roll per instance. nil when nothing is wrong.
//
// Controller only (the Sparkplug edge is not in the playground). Called on
// demand, never from the scan, like Quality. Experimental, as InstanceTag
// is.
func (r *Runtime) InstanceMemberQualities() map[string]map[string]nio.Quality {
	if len(r.tags.instList) == 0 {
		return nil
	}
	readOK := r.readOK.Load() // before driverSaid reads held (#1502)
	standby := r.standby()
	said := r.driverSaid(standby)
	below := saidBelow(said)
	rolls := make(map[*instInfo]instRoll, len(r.tags.instList))
	rollOf := func(in *instInfo) instRoll {
		if v, ok := rolls[in]; ok {
			return v
		}
		v := r.rollInstance(in, said, below, standby, readOK)
		rolls[in] = v
		return v
	}
	ex := r.prog.ex
	var x *exprQual
	if ex != nil {
		x = ex.newQual(rollOf, r.TagQuality, standby)
	}
	var subbed map[string]bool // instances with a member substitute
	if !standby {
		for _, name := range r.tags.instanceSubstitutedNames() {
			if subbed == nil {
				subbed = map[string]bool{}
			}
			root, _, _ := strings.Cut(name, ".")
			subbed[ir.NameKey(root)] = true
		}
	}
	var out map[string]map[string]nio.Quality
	for _, in := range r.tags.instList {
		roll := rollOf(in)
		var ix *exprQual
		if x != nil && len(ex.byInst[in]) > 0 {
			ix = x
		}
		if !instanceAnyWrong(in, roll, ix, ex, standby) && !subbed[ir.NameKey(in.name)] {
			continue
		}
		var walk func(n *knode, segs []string)
		walk = func(n *knode, segs []string) {
			if n.names == nil { // not a struct: one leaf
				if q := r.memberQuality(in, segs, roll, ix, standby); q != nio.Good {
					if out == nil {
						out = map[string]map[string]nio.Quality{}
					}
					if out[in.name] == nil {
						out[in.name] = map[string]nio.Quality{}
					}
					out[in.name][in.name+"."+n.path] = q
				}
				return
			}
			for i := range n.kids {
				walk(&n.kids[i], append(segs[:len(segs):len(segs)], n.names[i]))
			}
		}
		walk(&in.root, nil)
	}
	return out
}

// instanceAnyWrong reports whether some member of in could read other than
// Good without a substitute: a delivery key that is not Good, an expression
// that is not, or, on a standby, a command or an expression (each Stale
// there).
func instanceAnyWrong(in *instInfo, roll instRoll, x *exprQual, ex *exprSet, standby bool) bool {
	if standby && in.root.hasCarry {
		return true
	}
	for _, q := range roll.members {
		if q != nio.Good {
			return true
		}
	}
	if len(roll.subs) > 0 {
		return true // a member's own word (subs are non-Good only)
	}
	if x != nil {
		for _, i := range ex.byInst[in] {
			if x.of(i) != nio.Good {
				return true
			}
		}
	}
	return false
}
