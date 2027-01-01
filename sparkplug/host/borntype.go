// borntype.go remembers each metric's datatype as its birth stated it. Data
// messages SHOULD NOT repeat it (Sparkplug 3.0,
// tck-id-payloads-metric-datatype-not-req), so a metric without one is read,
// and held against the manifest, as what it was born.

package host

import (
	"slices"

	"github.com/joyautomation/nautilus/sparkplug"
	"github.com/joyautomation/nautilus/sparkplug/spb"
)

// bornType is one metric's birth datatype, and a template instance's members'.
type bornType struct {
	datatype spb.DataType
	members  map[string]bornType
}

func bornTypeOf(m sparkplug.Metric) bornType {
	b := bornType{datatype: m.Datatype}
	if t, ok := m.Value.(*sparkplug.Template); ok && t != nil && !t.IsDefinition {
		b.members = make(map[string]bornType, len(t.Metrics))
		for _, mm := range t.Metrics {
			b.members[mm.Name] = bornTypeOf(mm)
		}
	}
	return b
}

// recordBornLocked replaces what is known of one birth's scope (the node, or
// one device). Caller holds d.mu.
func (ns *nodeState) recordBornLocked(device string, ms []sparkplug.Metric) {
	if ns.born == nil {
		ns.born = map[metricRef]bornType{}
	}
	for ref := range ns.born {
		if ref.Device == device {
			delete(ns.born, ref)
		}
	}
	for _, m := range ms {
		if m.Name != "" {
			ns.born[metricRef{Device: device, Metric: m.Name}] = bornTypeOf(m)
		}
	}
}

// typedByBirth gives m, and each member of a template instance, the birth's
// datatype where it states none. What cannot be typed (never born, or a value
// its born type is not sent as) keeps none, and fit refuses it. A datatype m
// does state is left alone.
func typedByBirth(m sparkplug.Metric, b bornType) sparkplug.Metric {
	if m.Datatype == spb.DataType_Unknown {
		typed, ok := m.TypedAs(b.datatype)
		if !ok {
			return m
		}
		m = typed
	}
	t, ok := m.Value.(*sparkplug.Template)
	if !ok || t == nil || t.IsDefinition {
		return m
	}
	kept := *t
	kept.Metrics = slices.Clone(t.Metrics)
	for i, mm := range kept.Metrics {
		kept.Metrics[i] = typedByBirth(mm, b.members[mm.Name])
	}
	m.Value = &kept
	return m
}
