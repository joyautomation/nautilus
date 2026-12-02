package sparkplug

import (
	"maps"
	"math"
	"strings"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/lang/ir"
)

// Member quality for wired instances (#1458 slice 13b, design §11.1).
//
// Every instance tag publishes at node level, so a dead connection no longer
// takes a Sparkplug device, and the instance's last values, down with it.
// Instead each member the runtime does not call Good carries a Quality
// property in its own metric, so a host is never shown a stale value as
// fresh. The convention is Ignition's (its MQTT modules read it), and these
// rules were checked against a running Ignition 8.3 with MQTT Engine:
//
//   - The property is "Quality", typed Int32. Typed Int64 the host refuses
//     it, and with it the whole metric.
//   - The value is an Ignition quality code: the level in the top two bits
//     (0 Good, 0x40000000 Uncertain, 0x80000000 Bad) and the code below. A
//     bare 516 has level bits 0 and reads as Good.
//   - A metric without the property is Good. So a healthy instance pays
//     nothing, and a message that leaves the property off a member puts that
//     member back to Good: every message that carries a member which is
//     still not Good carries its Quality again.
//   - The property counts on member metrics only. On the template-instance
//     metric itself the host ignores it, nested instances included.

// PropQuality is the metric property a member's quality rides in.
const PropQuality = "Quality"

// The Ignition quality codes the edge sends, by io.Quality.
const (
	qualityBad          int32 = -2147483136 // 0x80000000 | 512, Bad
	qualityStale        int32 = -2147483132 // 0x80000000 | 516, Bad_Stale
	qualityNotConnected int32 = -2147483126 // 0x80000000 | 522, Bad_NotConnected
	qualityUncertain    int32 = 1073742080  // 0x40000000 | 256, Uncertain
)

// wireQuality maps a runtime quality to the code a member's metric carries,
// and whether the member goes as is_null (nothing was ever delivered, so the
// seed the store holds is no reading). ok is false for Good: no property. A
// quality this build does not know is Bad, never Good.
func wireQuality(q nio.Quality) (code int32, null, ok bool) {
	switch q {
	case nio.Good:
		return 0, false, false
	case nio.Stale:
		return qualityStale, false, true
	case nio.NotConnected:
		return qualityNotConnected, true, true
	case nio.Substituted:
		// An operator's value, not the plant's: OPC UA's
		// Uncertain_SubstituteValue, as the OPC UA server says it. Ignition
		// has no substitute code; Uncertain is the nearest that is not Good.
		return qualityUncertain, false, true
	}
	return qualityBad, false, true // Bad, and anything this build does not know
}

// The quality levels, the top two bits of a code, and the codes below them
// a host maps to a quality of its own.
const (
	levelMask       uint32 = 0xC0000000
	levelGood       uint32 = 0x00000000
	levelUncertain  uint32 = 0x40000000
	levelBad        uint32 = 0x80000000
	codeMask        uint32 = 0x0000FFFF
	codeSubstitute  uint32 = 256 // Uncertain: an operator's value
	codeStale       uint32 = 516 // Bad: the last value of a source gone
	codeNotConnects uint32 = 522 // Bad: never delivered
)

// QualityOf reads a metric's Quality property (#1458 slice 14), the way
// Sparkplug hosts such as Ignition read it and our edge writes it
// (wireQuality): ok is false when the metric has none, which means Good.
//
// The level decides, and only a Good level is Good: an Uncertain level is
// Substituted when its code is the substitute's, and Bad otherwise (the
// runtime has no plain Uncertain, and a value worth doubting is not one to
// trust); a Bad level is Stale or NotConnected for those codes, and Bad for
// any other; the fourth level, which no quality code uses, is Bad. A
// property that is not an integer, or does not fit 32 bits, is Bad too: a
// host that cannot read the verdict does not call the value Good. The value
// is an Int32 in two's complement on the wire, so a Bad code arrives
// negative.
func QualityOf(m Metric) (q nio.Quality, ok bool) {
	v, has := m.Property(PropQuality)
	if !has {
		return nio.Good, false
	}
	var code uint32
	switch x := v.(type) {
	case int32:
		code = uint32(x)
	case int64:
		if x < math.MinInt32 || x > math.MaxUint32 {
			return nio.Bad, true // no quality code: never read its low word
		}
		code = uint32(x)
	case uint32:
		code = x
	case uint64:
		if x > math.MaxUint32 {
			return nio.Bad, true
		}
		code = uint32(x)
	case int:
		if int64(x) < math.MinInt32 || int64(x) > math.MaxUint32 {
			return nio.Bad, true
		}
		code = uint32(x)
	default:
		return nio.Bad, true
	}
	return qualityFromCode(code), true
}

// qualityFromCode maps a quality code to the runtime's quality (QualityOf).
func qualityFromCode(code uint32) nio.Quality {
	switch level, sub := code&levelMask, code&codeMask; {
	case level == levelGood:
		return nio.Good
	case level == levelUncertain && sub == codeSubstitute:
		return nio.Substituted
	case level == levelBad && sub == codeStale:
		return nio.Stale
	case level == levelBad && sub == codeNotConnects:
		return nio.NotConnected
	}
	return nio.Bad
}

// memberQualities is the runtime's non-Good leaf-member qualities of each
// instance this node publishes: instance key (ir.NameKey of the tag) →
// member path key (ir.NameKey of "P101.Speed") → quality. Each is the
// runtime's TagQuality for that leaf (Runtime.InstanceMemberQualities), so
// a leaf under a delivery key that covers more than it (a fill delivering
// the whole instance) takes that key's quality. nil when the node has no
// instances or nothing is wrong.
//
// It asks the runtime (computed on demand, never from the scan), so a
// caller calls it outside n.mu, once per tick or birth.
func (n *Node) memberQualities() map[string]map[string]nio.Quality {
	var out map[string]map[string]nio.Quality
	// A member the source refuses to serve (io.RefusalReporter: a Logix AOI
	// or UDT member with External Access None) is published Bad on any
	// tag, plain or instance: the zero the driver assembles in its place is
	// no reading (#1629). Only a refusal — a plain tag's other qualities
	// stay its device's business (TestPlainTagsCarryNoQuality).
	if n.rt.RefusedRevision() != 0 {
		for _, path := range n.rt.RefusedMembers() {
			root, _ := ir.SplitAddress(path)
			rk := ir.NameKey(root)
			if out == nil {
				out = map[string]map[string]nio.Quality{}
			}
			if out[rk] == nil {
				out[rk] = map[string]nio.Quality{}
			}
			out[rk][ir.NameKey(path)] = nio.Bad
		}
	}
	if len(n.instances) == 0 {
		return out
	}
	for inst, members := range n.rt.InstanceMemberQualities() {
		root := ir.NameKey(inst)
		if !n.instances[root] {
			continue
		}
		m := out[root] // a refusal under the instance, already Bad
		if m == nil {
			m = make(map[string]nio.Quality, len(members))
		}
		for path, q := range members {
			if _, refused := m[ir.NameKey(path)]; !refused {
				m[ir.NameKey(path)] = q
			}
		}
		if out == nil {
			out = map[string]map[string]nio.Quality{}
		}
		out[root] = m
	}
	return out
}

// attachQuality puts each non-Good member's Quality on its own metric in an
// instance's template, at any depth: path is the tag's name, and qs its
// member qualities (memberQualities' inner map). The template metric itself
// and every nested template metric get none. A NotConnected member goes as
// is_null.
func attachQuality(m *Metric, path string, qs map[string]nio.Quality) {
	if len(qs) == 0 {
		return
	}
	t, ok := m.Value.(*Template)
	if !ok || t == nil {
		return
	}
	for i := range t.Metrics {
		member := &t.Metrics[i]
		mp := path + "." + member.Name
		if _, nested := member.Value.(*Template); nested {
			attachQuality(member, mp, qs)
			continue
		}
		code, null, ok := wireQuality(qualityOf(qs, mp))
		if !ok {
			continue
		}
		member.Properties = append(member.Properties, Property{PropQuality, code})
		if null {
			member.IsNull, member.Value = true, nil
		}
	}
}

// qualityOf is a member's quality in qs: its own entry, else that of the
// nearest member it lies under ("Tank.St" covers "Tank.St.Code": a
// refused struct member takes its leaves with it), Good without one.
func qualityOf(qs map[string]nio.Quality, path string) nio.Quality {
	if len(qs) == 0 {
		return nio.Good
	}
	key := ir.NameKey(path)
	for {
		if q, ok := qs[key]; ok {
			return q
		}
		i := strings.LastIndexAny(key, ".[")
		if i <= 0 {
			return nio.Good
		}
		key = key[:i]
	}
}

// qualityMoved reports whether an instance's member qualities differ from
// those it last published with: a member going stale, or coming back, is a
// change a host must see even when no value moved. live is whether this
// tick can deliver: one that cannot leaves an unsure state for the next
// that can, so a primary host that stays offline is not handed the same
// instance every tick.
func qualityMoved(st *rbeState, qs map[string]nio.Quality, live bool) bool {
	return st.qUnsure && live || !maps.Equal(st.q, qs)
}

// unsureLocked marks every instance a record carries as not known to the
// host (rbeState.qUnsure): flattened members name their instance by the
// part before the first "/". Caller holds n.mu.
func (n *Node) unsureLocked(recs []sfRecord) {
	for _, r := range recs {
		for _, m := range r.metrics {
			name := m.Name
			if n.flatten {
				name, _, _ = strings.Cut(name, "/")
			}
			_, inst := n.instName[name]
			if _, carried := n.qName[name]; !inst && !carried {
				continue
			}
			if st := n.rbeState[name]; st != nil {
				st.qUnsure = true
			}
		}
	}
}

// restateLocked marks every instance unsure (rbeState.qUnsure), so the
// next tick that can deliver states each one live: after a store-and-forward
// replay, whose history may carry an older quality than the host must show.
// Caller holds n.mu.
func (n *Node) restateLocked() {
	for name := range n.instName {
		if st := n.rbeState[name]; st != nil {
			st.qUnsure = true
		}
	}
	for name := range n.qName {
		if st := n.rbeState[name]; st != nil {
			st.qUnsure = true
		}
	}
}
