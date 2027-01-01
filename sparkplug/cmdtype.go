// cmdtype.go types a command metric that states no datatype, which Sparkplug
// 3.0 says NCMD and DCMD SHOULD NOT (tck-id-payloads-metric-datatype-not-req):
// it is read as what this node births that metric as. What cannot be read so
// keeps no datatype, and commandValue refuses it.
//
// Every integer is born Int64, whatever its declared width, but hosts such as
// Tahu pack an 8, 16 or 32 bit integer into int_value. So the declared type
// says how int_value's 32 bits read: as an int32 for a signed type that
// narrow (and an enumeration), else as the unsigned number, which a 64 bit
// type holds as it is (a negative LINT comes in long_value). The write front
// door then checks the type's range. An integer also fills a REAL that holds
// it exactly.

package sparkplug

import (
	"math"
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
	born, declared := n.bornAs(m.Name)
	return typedAsBorn(m, born, declared)
}

// bornAs is the metric a birth states for path now, and the type path is
// declared as (nil for none); the zero Metric for a path the node has no such
// metric for. A declared output no scan has written yet is taken at its
// declared type, as writeCommand creates it.
func (n *Node) bornAs(path string) (Metric, *ir.Type) {
	root, members, _ := strings.Cut(path, ".")
	tags := n.rt.Tags()
	v, err := tags.ReadGlobal(root)
	if err != nil {
		decl, isOut := tags.DeclaredOutput(root)
		if !isOut || tags.TypeOf(decl) == nil {
			return Metric{}, nil
		}
		root, v = decl, ir.Zero(tags.TypeOf(decl))
	}
	born, err := n.metricFor(root, v)
	if err != nil {
		return Metric{}, nil
	}
	declared := tags.TypeOf(root)
	if members != "" {
		for _, name := range strings.Split(members, ".") {
			born, declared = memberOfBorn(born, name), memberType(declared, name)
		}
	}
	return born, declared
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

func memberType(t *ir.Type, name string) *ir.Type {
	if t != nil && t.Struct != nil {
		k := ir.NameKey(name)
		for _, f := range t.Struct.Fields {
			if ir.NameKey(f.Name) == k {
				return f.Type
			}
		}
	}
	return nil
}

// signedNarrow says int_value's bits are an int32 for a tag of type t.
func signedNarrow(t *ir.Type) bool {
	if t == nil {
		return false
	}
	if t.Enum != nil {
		return true
	}
	return t.Kind == ir.TypeInt && (t.Name == "SINT" || t.Name == "INT" || t.Name == "DINT")
}

// exactReal is the largest magnitude a double holds every integer up to.
const exactReal = 1 << 53

// typedValue reads the untyped scalar m as born, a tag declared as declared;
// false when it cannot be.
func typedValue(m, born Metric, declared *ir.Type) (Metric, bool) {
	if born.Datatype == spb.DataType_Unknown {
		return m, false
	}
	as := func(dt spb.DataType, v any) (Metric, bool) {
		m.Datatype, m.Value, m.wire = dt, v, nil
		return m, true
	}
	// A REAL by its birth or by its declaration: one holding an integer is
	// born Int64, and one no program declares has only its birth.
	isReal := born.Datatype == spb.DataType_Double || declared != nil && declared.Kind == ir.TypeReal
	switch w := m.wire.GetValue().(type) {
	case *spb.Payload_Metric_StringValue:
		// An enumeration is born Int64 and may be commanded by its
		// member's name: the write judges the String as a stated one.
		if born.Datatype == spb.DataType_Int64 {
			return as(spb.DataType_String, w.StringValue)
		}
	case *spb.Payload_Metric_IntValue:
		switch {
		case born.Datatype == spb.DataType_Int64 && signedNarrow(declared):
			return as(born.Datatype, int64(int32(w.IntValue)))
		// For a REAL nothing says whether a top bit is a sign.
		case isReal && w.IntValue > math.MaxInt32:
			return m, false
		case born.Datatype == spb.DataType_Int64:
			return as(born.Datatype, int64(w.IntValue))
		case born.Datatype == spb.DataType_Double:
			return as(born.Datatype, float64(w.IntValue))
		}
	case *spb.Payload_Metric_LongValue:
		if n := int64(w.LongValue); born.Datatype == spb.DataType_Double {
			if n < -exactReal || n > exactReal {
				return m, false
			}
			return as(born.Datatype, float64(n))
		}
	}
	return m.TypedAs(born.Datatype)
}

func typedAsBorn(m, born Metric, declared *ir.Type) Metric {
	if m.Datatype == spb.DataType_Unknown {
		typed, ok := typedValue(m, born, declared)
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
		kept.Metrics[i] = typedAsBorn(mm, memberOfBorn(born, mm.Name), memberType(declared, mm.Name))
	}
	m.Value = &kept
	return m
}
