// cmdtype.go types a command metric that states no datatype, which Sparkplug
// 3.0 says NCMD and DCMD SHOULD NOT (tck-id-payloads-metric-datatype-not-req):
// it is read as what this node births that metric as. What cannot be read so
// keeps no datatype, and commandValue refuses it.

package sparkplug

import (
	"slices"
	"strings"

	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/sparkplug/spb"
)

// untypedRefusal is the reason a command with no datatype is refused.
const untypedRefusal = "no datatype, and not a value the metric is born as"

// typeCommand gives m, and each member of a template, the birth's datatype
// where it states none. m.Name is a tag or a member path ("Motor1.Speed").
func (n *Node) typeCommand(m Metric) Metric {
	if _, isTemplate := m.Value.(*Template); m.wire == nil && !isTemplate {
		return m
	}
	return typedAsBorn(m, n.bornAs(m.Name))
}

// bornAs is the metric a birth states for path now, or the zero Metric for a
// path the node has no such metric for. A declared output no scan has written
// yet is taken at its declared type, as writeCommand creates it.
func (n *Node) bornAs(path string) Metric {
	root, members, _ := strings.Cut(path, ".")
	tags := n.rt.Tags()
	v, err := tags.ReadGlobal(root)
	if err != nil {
		decl, isOut := tags.DeclaredOutput(root)
		if !isOut || tags.TypeOf(decl) == nil {
			return Metric{}
		}
		root, v = decl, ir.Zero(tags.TypeOf(decl))
	}
	born, err := n.metricFor(root, v)
	if err != nil {
		return Metric{}
	}
	if members != "" {
		for _, name := range strings.Split(members, ".") {
			born = memberOfBorn(born, name)
		}
	}
	return born
}

func memberOfBorn(born Metric, name string) Metric {
	if t, ok := born.Value.(*Template); ok && t != nil {
		k := ir.NameKey(name)
		for _, mm := range t.Metrics {
			if ir.NameKey(mm.Name) == k {
				return mm
			}
		}
	}
	return Metric{}
}

func typedAsBorn(m, born Metric) Metric {
	if m.Datatype == spb.DataType_Unknown {
		// An enumeration is born Int64 and may be commanded by its
		// member's name: read it as the String it is, and the write
		// judges it as it does a stated one.
		dt := born.Datatype
		if _, isString := m.wire.GetValue().(*spb.Payload_Metric_StringValue); isString && dt == spb.DataType_Int64 {
			dt = spb.DataType_String
		}
		typed, ok := m.TypedAs(dt)
		if !ok {
			return m
		}
		m = typed
	}
	t, ok := m.Value.(*Template)
	if !ok || t == nil {
		return m
	}
	kept := *t
	kept.Metrics = slices.Clone(t.Metrics)
	for i, mm := range kept.Metrics {
		kept.Metrics[i] = typedAsBorn(mm, memberOfBorn(born, mm.Name))
	}
	m.Value = &kept
	return m
}
