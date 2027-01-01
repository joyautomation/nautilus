// Package sparkplug is an MQTT Sparkplug B edge node for nautilus: it
// publishes the runtime's tag store to a Sparkplug host (Ignition, a broker
// with a SCADA consumer) and accepts commands back. The runtime is the edge
// node; each io.Driver is a Sparkplug device whose birth/death tracks its
// connection health. MQTT and protobuf live only in this package — the
// runtime core's one dependency outside the standard library is
// gopkg.in/yaml.v3.
package sparkplug

import (
	"fmt"
	"math"

	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/sparkplug/spb"
	"google.golang.org/protobuf/proto"
)

// Metric is a friendly Sparkplug metric: a name (birth) or alias (data), a
// datatype, and a Go value. It wraps the generated spb types so the node code
// never touches protobuf oneofs directly.
type Metric struct {
	Name         string
	Alias        uint64
	Timestamp    uint64
	Datatype     spb.DataType
	IsNull       bool
	IsHistorical bool // replayed store-and-forward data
	// Value is bool | int64 | float64 | string | *Template for a scalar or
	// template, and []bool | []int64 | []float64 | []string for an array
	// datatype (see arrays.go).
	Value any
	// Properties are the metric's Sparkplug properties (a PropertySet), in
	// wire order. A birth carries the tag's documentation here under the
	// keys hosts look for (PropEngUnit, PropDocumentation); data messages
	// carry no documentation. An instance member that is not Good carries
	// its Quality, birth and data alike (quality.go).
	Properties []Property

	// decodeErr is why a received array's bytes_value could not be unpacked
	// (a length that is not a whole number of elements, a BooleanArray count
	// longer than its bits). The metric decodes with a nil Value instead of
	// failing the whole payload, and ValueFromMetricInto reports this.
	decodeErr error

	// wire is a received metric that stated no datatype, kept so TypedAs
	// can read its value once one is known.
	wire *spb.Payload_Metric
}

// TypedAs reads a received metric that carries no datatype as one of type dt:
// Sparkplug 3.0 says NDATA, DDATA, NCMD and DCMD SHOULD NOT state it
// [tck-id-payloads-metric-datatype-not-req], so a consumer takes it from the
// birth. It reports false, leaving m as it is, when m was not received
// without a datatype or its value is not one a dt metric is sent as. A null
// metric carries no value and takes any type.
func (m Metric) TypedAs(dt spb.DataType) (Metric, bool) {
	if m.wire == nil || dt == spb.DataType_Unknown {
		return m, false
	}
	out := m
	out.Datatype, out.Value, out.decodeErr, out.wire = dt, nil, nil, nil
	decodeValue(&out, m.wire)
	if out.IsNull {
		return out, true
	}
	// An Int64 is sent in long_value. An int_value with its top bit set is
	// then a negative number or one past 2^31, and reading it as the wrong
	// one gives a wrong value: 3000000000 would read -1294967296.
	if v, ok := m.wire.GetValue().(*spb.Payload_Metric_IntValue); ok &&
		dt == spb.DataType_Int64 && v.IntValue > math.MaxInt32 {
		return m, false
	}
	ok := false
	switch dt {
	case spb.DataType_Boolean:
		_, ok = out.Value.(bool)
	case spb.DataType_Int8, spb.DataType_Int16, spb.DataType_Int32, spb.DataType_Int64,
		spb.DataType_UInt8, spb.DataType_UInt16, spb.DataType_UInt32, spb.DataType_UInt64,
		spb.DataType_DateTime:
		_, ok = out.Value.(int64)
	case spb.DataType_Float, spb.DataType_Double:
		_, ok = out.Value.(float64)
	case spb.DataType_String, spb.DataType_Text, spb.DataType_UUID:
		_, ok = out.Value.(string)
	case spb.DataType_Template:
		_, ok = out.Value.(*Template)
	default:
		if isArrayType(dt) {
			switch m.wire.GetValue().(type) {
			case *spb.Payload_Metric_BytesValue, nil:
				ok = true
			}
		}
	}
	if !ok {
		return m, false
	}
	return out, true
}

// Property is one entry of a metric's PropertySet: a key and a scalar value
// (bool | int32 | int64 | float64 | string). An int32 goes on the wire typed
// Int32 and an int64 typed Int64: a host may insist on the width, as
// Ignition's MQTT Engine does for Quality (quality.go).
type Property struct {
	Key   string
	Value any
}

// The property keys Ignition / Cirrus Link hosts map onto tag properties, and
// the ones a nautilus birth states for a tag that has a unit or description.
const (
	PropEngUnit       = "engUnit"
	PropDocumentation = "documentation"
)

// Property returns the value of the property named key, if the metric has it.
func (m Metric) Property(key string) (any, bool) {
	for _, p := range m.Properties {
		if p.Key == key {
			return p.Value, true
		}
	}
	return nil, false
}

// PropertyString returns the property named key when it is a string; "" when
// absent or of another type.
func (m Metric) PropertyString(key string) string {
	v, _ := m.Property(key)
	s, _ := v.(string)
	return s
}

// Template is a Sparkplug template value — a UDT definition (IsDefinition) or
// an instance (TemplateRef set to the definition name).
type Template struct {
	IsDefinition bool
	TemplateRef  string
	Version      string
	Metrics      []Metric
	// Parameters are a definition's Template parameters (Sparkplug 3.0
	// §6.4.14): a name, a datatype and a default. An instance carries the
	// same names with its own values. Value is bool | int32 | int64 |
	// float64 | string; nil is a parameter with no value.
	Parameters []Parameter
}

// Parameter is one Template parameter: Datatype is Boolean, Int32, Int64,
// Float, Double or String, Value the matching Go value.
type Parameter struct {
	Name     string
	Datatype spb.DataType
	Value    any
}

// Payload is a friendly NBIRTH/NDATA/etc. payload. OmitSeq drops the seq field
// entirely — required for NDEATH, which must carry only bdSeq and no seq.
type Payload struct {
	Timestamp uint64
	Seq       uint64
	OmitSeq   bool
	Metrics   []Metric
}

// Encode marshals a Payload to Sparkplug B protobuf wire bytes.
func (p Payload) Encode() ([]byte, error) {
	pb := &spb.Payload{Timestamp: proto.Uint64(p.Timestamp)}
	if !p.OmitSeq {
		pb.Seq = proto.Uint64(p.Seq)
	}
	for _, m := range p.Metrics {
		em, err := encodeMetric(m)
		if err != nil {
			return nil, err
		}
		pb.Metrics = append(pb.Metrics, em)
	}
	return proto.Marshal(pb)
}

// DecodePayload parses Sparkplug B wire bytes into a friendly Payload.
func DecodePayload(b []byte) (Payload, error) {
	var pb spb.Payload
	if err := proto.Unmarshal(b, &pb); err != nil {
		return Payload{}, err
	}
	out := Payload{Timestamp: pb.GetTimestamp(), Seq: pb.GetSeq()}
	for _, m := range pb.GetMetrics() {
		out.Metrics = append(out.Metrics, decodeMetric(m))
	}
	return out, nil
}

func encodeMetric(m Metric) (*spb.Payload_Metric, error) {
	em := &spb.Payload_Metric{Datatype: proto.Uint32(uint32(m.Datatype))}
	if m.Name != "" {
		em.Name = proto.String(m.Name)
	}
	if m.Alias != 0 {
		em.Alias = proto.Uint64(m.Alias)
	}
	if m.Timestamp != 0 {
		em.Timestamp = proto.Uint64(m.Timestamp)
	}
	if m.IsHistorical {
		em.IsHistorical = proto.Bool(true)
	}
	if len(m.Properties) > 0 {
		ps, err := encodeProperties(m.Properties)
		if err != nil {
			return nil, fmt.Errorf("metric %q: %w", m.Name, err)
		}
		em.Properties = ps
	}
	if m.IsNull {
		em.IsNull = proto.Bool(true)
		return em, nil
	}
	if err := setMetricValue(em, m.Datatype, m.Value); err != nil {
		return nil, fmt.Errorf("metric %q: %w", m.Name, err)
	}
	return em, nil
}

// setMetricValue writes the value into the correct protobuf oneof for the
// datatype. Integer widths all ride IntValue/LongValue per the Sparkplug
// spec's field packing.
func setMetricValue(em *spb.Payload_Metric, dt spb.DataType, v any) error {
	switch dt {
	case spb.DataType_Boolean:
		b, ok := v.(bool)
		if !ok {
			return typeErr("Boolean", v)
		}
		em.Value = &spb.Payload_Metric_BooleanValue{BooleanValue: b}
	case spb.DataType_Int8, spb.DataType_Int16, spb.DataType_Int32,
		spb.DataType_UInt8, spb.DataType_UInt16, spb.DataType_UInt32:
		n, ok := toInt64(v)
		if !ok {
			return typeErr("integer", v)
		}
		em.Value = &spb.Payload_Metric_IntValue{IntValue: uint32(n)}
	case spb.DataType_Int64, spb.DataType_UInt64, spb.DataType_DateTime:
		n, ok := toInt64(v)
		if !ok {
			return typeErr("long", v)
		}
		em.Value = &spb.Payload_Metric_LongValue{LongValue: uint64(n)}
	case spb.DataType_Float:
		f, ok := toFloat64(v)
		if !ok {
			return typeErr("Float", v)
		}
		em.Value = &spb.Payload_Metric_FloatValue{FloatValue: float32(f)}
	case spb.DataType_Double:
		f, ok := toFloat64(v)
		if !ok {
			return typeErr("Double", v)
		}
		em.Value = &spb.Payload_Metric_DoubleValue{DoubleValue: f}
	case spb.DataType_String, spb.DataType_Text, spb.DataType_UUID:
		s, ok := v.(string)
		if !ok {
			return typeErr("String", v)
		}
		em.Value = &spb.Payload_Metric_StringValue{StringValue: s}
	case spb.DataType_Template:
		t, ok := v.(*Template)
		if !ok {
			return typeErr("Template", v)
		}
		et, err := encodeTemplate(t, em.GetTimestamp())
		if err != nil {
			return err
		}
		em.Value = &spb.Payload_Metric_TemplateValue{TemplateValue: et}
	default:
		if !isArrayType(dt) {
			return fmt.Errorf("unsupported datatype %v", dt)
		}
		b, err := encodeArray(dt, v)
		if err != nil {
			return err
		}
		em.Value = &spb.Payload_Metric_BytesValue{BytesValue: b}
	}
	return nil
}

// encodeProperties writes a PropertySet. Each value's type rides in the
// PropertyValue's own datatype field, so a host can read a property back
// without knowing the key.
func encodeProperties(props []Property) (*spb.Payload_PropertySet, error) {
	ps := &spb.Payload_PropertySet{}
	for _, p := range props {
		pv := &spb.Payload_PropertyValue{}
		switch v := p.Value.(type) {
		case bool:
			pv.Type = proto.Uint32(uint32(spb.DataType_Boolean))
			pv.Value = &spb.Payload_PropertyValue_BooleanValue{BooleanValue: v}
		case int32:
			// int_value carries the two's complement: -2147483132 is
			// 0x80000204 on the wire, and a host reads it back as Int32.
			pv.Type = proto.Uint32(uint32(spb.DataType_Int32))
			pv.Value = &spb.Payload_PropertyValue_IntValue{IntValue: uint32(v)}
		case int64:
			pv.Type = proto.Uint32(uint32(spb.DataType_Int64))
			pv.Value = &spb.Payload_PropertyValue_LongValue{LongValue: uint64(v)}
		case float64:
			pv.Type = proto.Uint32(uint32(spb.DataType_Double))
			pv.Value = &spb.Payload_PropertyValue_DoubleValue{DoubleValue: v}
		case string:
			pv.Type = proto.Uint32(uint32(spb.DataType_String))
			pv.Value = &spb.Payload_PropertyValue_StringValue{StringValue: v}
		default:
			return nil, fmt.Errorf("property %q: unsupported value %T", p.Key, p.Value)
		}
		ps.Keys = append(ps.Keys, p.Key)
		ps.Values = append(ps.Values, pv)
	}
	return ps, nil
}

// decodeProperties reads a PropertySet back into key/value pairs. Nested
// property sets and lists have no scalar reading and are skipped; a null
// value decodes as a key with a nil value. An Int32 decodes as int32, every
// other integer as int64.
func decodeProperties(ps *spb.Payload_PropertySet) []Property {
	if ps == nil || len(ps.GetKeys()) == 0 {
		return nil
	}
	keys, vals := ps.GetKeys(), ps.GetValues()
	out := make([]Property, 0, len(keys))
	for i, k := range keys {
		if i >= len(vals) {
			break
		}
		pv := vals[i]
		p := Property{Key: k}
		switch v := pv.GetValue().(type) {
		case *spb.Payload_PropertyValue_BooleanValue:
			p.Value = v.BooleanValue
		case *spb.Payload_PropertyValue_IntValue:
			if spb.DataType(pv.GetType()) == spb.DataType_Int32 {
				// Kept an int32, so a decoded payload re-encodes it typed
				// Int32 (the store-and-forward journal does just that), as
				// a host may insist on (quality.go).
				p.Value = int32(v.IntValue)
			} else {
				p.Value = intValue(spb.DataType(pv.GetType()), v.IntValue)
			}
		case *spb.Payload_PropertyValue_LongValue:
			p.Value = int64(v.LongValue)
		case *spb.Payload_PropertyValue_FloatValue:
			p.Value = float64(v.FloatValue)
		case *spb.Payload_PropertyValue_DoubleValue:
			p.Value = v.DoubleValue
		case *spb.Payload_PropertyValue_StringValue:
			p.Value = v.StringValue
		case *spb.Payload_PropertyValue_PropertysetValue, *spb.Payload_PropertyValue_PropertysetsValue:
			continue
		}
		out = append(out, p)
	}
	return out
}

// encodeTemplate writes a Template. A member with no timestamp of its own
// takes ts, the enclosing metric's: Sparkplug 3.0
// [tck-id-payloads-name-birth-data-requirement] wants one on every metric in
// a BIRTH or DATA, members included, and Cirrus Link's MQTT Engine fails the
// whole NBIRTH on a member without one (NPE in updateUdtTag).
func encodeTemplate(t *Template, ts uint64) (*spb.Payload_Template, error) {
	et := &spb.Payload_Template{IsDefinition: proto.Bool(t.IsDefinition)}
	if t.TemplateRef != "" {
		et.TemplateRef = proto.String(t.TemplateRef)
	}
	if t.Version != "" {
		et.Version = proto.String(t.Version)
	}
	for _, m := range t.Metrics {
		if m.Timestamp == 0 {
			m.Timestamp = ts
		}
		em, err := encodeMetric(m)
		if err != nil {
			return nil, err
		}
		et.Metrics = append(et.Metrics, em)
	}
	for _, p := range t.Parameters {
		ep, err := encodeParameter(p)
		if err != nil {
			return nil, err
		}
		et.Parameters = append(et.Parameters, ep)
	}
	return et, nil
}

// encodeParameter writes one Template parameter, its value in the oneof
// field its datatype names.
func encodeParameter(p Parameter) (*spb.Payload_Template_Parameter, error) {
	ep := &spb.Payload_Template_Parameter{Name: proto.String(p.Name), Type: proto.Uint32(uint32(p.Datatype))}
	if p.Value == nil {
		return ep, nil
	}
	switch p.Datatype {
	case spb.DataType_Boolean:
		b, ok := p.Value.(bool)
		if !ok {
			return nil, fmt.Errorf("parameter %q: %w", p.Name, typeErr("bool", p.Value))
		}
		ep.Value = &spb.Payload_Template_Parameter_BooleanValue{BooleanValue: b}
	case spb.DataType_Int32:
		i, ok := p.Value.(int32)
		if !ok {
			return nil, fmt.Errorf("parameter %q: %w", p.Name, typeErr("int32", p.Value))
		}
		ep.Value = &spb.Payload_Template_Parameter_IntValue{IntValue: uint32(i)}
	case spb.DataType_Int64:
		i, ok := p.Value.(int64)
		if !ok {
			return nil, fmt.Errorf("parameter %q: %w", p.Name, typeErr("int64", p.Value))
		}
		ep.Value = &spb.Payload_Template_Parameter_LongValue{LongValue: uint64(i)}
	case spb.DataType_Double:
		f, ok := p.Value.(float64)
		if !ok {
			return nil, fmt.Errorf("parameter %q: %w", p.Name, typeErr("float64", p.Value))
		}
		ep.Value = &spb.Payload_Template_Parameter_DoubleValue{DoubleValue: f}
	case spb.DataType_String:
		str, ok := p.Value.(string)
		if !ok {
			return nil, fmt.Errorf("parameter %q: %w", p.Name, typeErr("string", p.Value))
		}
		ep.Value = &spb.Payload_Template_Parameter_StringValue{StringValue: str}
	default:
		return nil, fmt.Errorf("parameter %q: datatype %v is not a parameter type", p.Name, p.Datatype)
	}
	return ep, nil
}

func decodeParameter(p *spb.Payload_Template_Parameter) Parameter {
	out := Parameter{Name: p.GetName(), Datatype: spb.DataType(p.GetType())}
	switch v := p.GetValue().(type) {
	case *spb.Payload_Template_Parameter_BooleanValue:
		out.Value = v.BooleanValue
	case *spb.Payload_Template_Parameter_IntValue:
		out.Value = int32(v.IntValue)
	case *spb.Payload_Template_Parameter_LongValue:
		out.Value = int64(v.LongValue)
	case *spb.Payload_Template_Parameter_FloatValue:
		out.Value = float64(v.FloatValue)
	case *spb.Payload_Template_Parameter_DoubleValue:
		out.Value = v.DoubleValue
	case *spb.Payload_Template_Parameter_StringValue:
		out.Value = v.StringValue
	}
	return out
}

// intValue reads the 32-bit int_value field the way its datatype means it
// (Sparkplug B §6.4.16): Int8/16/32 are sign-extended, UInt8/16/32 are the
// unsigned value. Sign-extending every one turned a UInt32 3000000000
// into -1294967296.
func intValue(dt spb.DataType, raw uint32) int64 {
	switch dt {
	case spb.DataType_UInt8, spb.DataType_UInt16, spb.DataType_UInt32, spb.DataType_UInt64:
		return int64(raw)
	}
	return int64(int32(raw))
}

func decodeMetric(m *spb.Payload_Metric) Metric {
	out := Metric{
		Name:      m.GetName(),
		Alias:     m.GetAlias(),
		Timestamp: m.GetTimestamp(),
		Datatype:  spb.DataType(m.GetDatatype()),
		IsNull:    m.GetIsNull(),

		IsHistorical: m.GetIsHistorical(),
		Properties:   decodeProperties(m.GetProperties()),
	}
	if out.Datatype == spb.DataType_Unknown {
		out.wire = m
	}
	decodeValue(&out, m)
	return out
}

// decodeValue reads m's value field the way out.Datatype means it.
func decodeValue(out *Metric, m *spb.Payload_Metric) {
	switch v := m.GetValue().(type) {
	case *spb.Payload_Metric_BooleanValue:
		out.Value = v.BooleanValue
	case *spb.Payload_Metric_IntValue:
		out.Value = intValue(out.Datatype, v.IntValue)
	case *spb.Payload_Metric_LongValue:
		out.Value = int64(v.LongValue)
	case *spb.Payload_Metric_FloatValue:
		out.Value = float64(v.FloatValue)
	case *spb.Payload_Metric_DoubleValue:
		out.Value = v.DoubleValue
	case *spb.Payload_Metric_StringValue:
		out.Value = v.StringValue
	case *spb.Payload_Metric_TemplateValue:
		out.Value = decodeTemplate(v.TemplateValue)
	case *spb.Payload_Metric_BytesValue:
		if isArrayType(out.Datatype) {
			out.Value, out.decodeErr = decodeArray(out.Datatype, v.BytesValue)
		}
	case nil:
		// An array with no bytes_value at all, and not null, is an empty
		// array — what Tahu's decoder reads from it.
		if isArrayType(out.Datatype) && !out.IsNull {
			out.Value, out.decodeErr = decodeArray(out.Datatype, nil)
		}
	}
}

func decodeTemplate(t *spb.Payload_Template) *Template {
	out := &Template{
		IsDefinition: t.GetIsDefinition(),
		TemplateRef:  t.GetTemplateRef(),
		Version:      t.GetVersion(),
	}
	for _, m := range t.GetMetrics() {
		out.Metrics = append(out.Metrics, decodeMetric(m))
	}
	for _, p := range t.GetParameters() {
		out.Parameters = append(out.Parameters, decodeParameter(p))
	}
	return out
}

// ── ir.Value → Sparkplug ─────────────────────────────────────────────────

// MetricFromValue builds a metric for a tag from its ir.Value, mapping types
// faithfully: BOOL→Boolean, integer→Int64, REAL→Double, STRING→String,
// STRUCT→Template, and an ARRAY of one of those scalars to the matching
// Sparkplug array (BooleanArray, Int64Array, DoubleArray, StringArray).
// Nautilus's IR collapses integer widths to int64 and reals to float64, so
// Int64/Double are the honest targets, for an array's elements as for a
// scalar. name and timestamp are applied by the caller as appropriate for
// birth vs data.
//
// An array's element kind is read from its elements, so an empty array has
// none: MetricFromTypedValue takes the declared type that settles it.
func MetricFromValue(name string, v ir.Value, tmplRef string) (Metric, error) {
	return MetricFromTypedValue(name, v, nil, tmplRef)
}

// MetricFromTypedValue is MetricFromValue with the tag's declared type, when
// the caller has one. It is consulted only where a value cannot say for
// itself — an array's element kind, and the members of a struct whose value
// carries no StructDef — and may be nil.
func MetricFromTypedValue(name string, v ir.Value, t *ir.Type, tmplRef string) (Metric, error) {
	switch v.Kind {
	case ir.TypeBool:
		return Metric{Name: name, Datatype: spb.DataType_Boolean, Value: v.B}, nil
	case ir.TypeInt, ir.TypeTime:
		return Metric{Name: name, Datatype: spb.DataType_Int64, Value: v.I}, nil
	case ir.TypeReal:
		return Metric{Name: name, Datatype: spb.DataType_Double, Value: v.F}, nil
	case ir.TypeString:
		return Metric{Name: name, Datatype: spb.DataType_String, Value: v.S}, nil
	case ir.TypeStruct:
		tmpl, err := templateInstance(v, tmplRef)
		if err != nil {
			return Metric{}, err
		}
		return Metric{Name: name, Datatype: spb.DataType_Template, Value: tmpl}, nil
	case ir.TypeArray:
		dt, val, err := arrayMetricValue(v, t)
		if err != nil {
			return Metric{}, fmt.Errorf("sparkplug: tag %q: %w", name, err)
		}
		return Metric{Name: name, Datatype: dt, Value: val}, nil
	default:
		return Metric{}, fmt.Errorf("sparkplug: tag %q has unpublishable kind %v", name, v.Kind)
	}
}

// arrayDatatype is the Sparkplug array datatype for an array whose elements
// are of kind elem — the scalar mapping, element-wise. ok is false for an
// element kind Sparkplug has no array of: a struct (there is no array of
// templates), a nested array (multi-dimensional), a function block.
func arrayDatatype(elem ir.TypeKind) (spb.DataType, bool) {
	switch elem {
	case ir.TypeBool:
		return spb.DataType_BooleanArray, true
	case ir.TypeInt, ir.TypeTime:
		return spb.DataType_Int64Array, true
	case ir.TypeReal:
		return spb.DataType_DoubleArray, true
	case ir.TypeString:
		return spb.DataType_StringArray, true
	}
	return spb.DataType_Unknown, false
}

// arrayMetricValue converts an ir array to its Sparkplug datatype and slice.
// t, when it is an array type, names the element kind; otherwise the first
// element does, and an empty array with no declared type is an error — its
// datatype would be a guess.
func arrayMetricValue(v ir.Value, t *ir.Type) (spb.DataType, any, error) {
	var elem ir.TypeKind
	switch {
	case t != nil && t.Kind == ir.TypeArray && t.Elem != nil:
		elem = t.Elem.Kind
	case len(v.Arr) > 0:
		elem = v.Arr[0].Kind
	default:
		return spb.DataType_Unknown, nil, fmt.Errorf("empty array with no declared element type")
	}
	dt, ok := arrayDatatype(elem)
	if !ok {
		return spb.DataType_Unknown, nil, fmt.Errorf("an array of %v has no Sparkplug array datatype", elem)
	}
	mismatch := func(i int, e ir.Value) error {
		return fmt.Errorf("array element %d is %v in an array of %v", i, e.Kind, elem)
	}
	switch dt {
	case spb.DataType_BooleanArray:
		out := make([]bool, len(v.Arr))
		for i, e := range v.Arr {
			if e.Kind != ir.TypeBool {
				return dt, nil, mismatch(i, e)
			}
			out[i] = e.B
		}
		return dt, out, nil
	case spb.DataType_Int64Array:
		out := make([]int64, len(v.Arr))
		for i, e := range v.Arr {
			if e.Kind != ir.TypeInt && e.Kind != ir.TypeTime {
				return dt, nil, mismatch(i, e)
			}
			out[i] = e.I
		}
		return dt, out, nil
	case spb.DataType_DoubleArray:
		out := make([]float64, len(v.Arr))
		for i, e := range v.Arr {
			switch e.Kind {
			case ir.TypeReal:
				out[i] = e.F
			case ir.TypeInt:
				out[i] = float64(e.I) // an integer literal in a REAL array
			default:
				return dt, nil, mismatch(i, e)
			}
		}
		return dt, out, nil
	default: // StringArray
		out := make([]string, len(v.Arr))
		for i, e := range v.Arr {
			if e.Kind != ir.TypeString {
				return dt, nil, mismatch(i, e)
			}
			out[i] = e.S
		}
		return dt, out, nil
	}
}

// publishable reports whether a value of type t can be a Sparkplug metric (or
// template member): a scalar, a struct, or an array of scalars. An array of
// structs, a multi-dimensional array and a function block cannot — Sparkplug
// has no datatype for them — and are left out of births, definitions and
// instances alike, so the three always agree.
func publishable(t *ir.Type) bool {
	if t == nil {
		return false
	}
	switch t.Kind {
	case ir.TypeBool, ir.TypeInt, ir.TypeTime, ir.TypeReal, ir.TypeString, ir.TypeStruct:
		return true
	case ir.TypeArray:
		if t.Elem == nil {
			return false
		}
		_, ok := arrayDatatype(t.Elem.Kind)
		return ok
	}
	return false
}

// publishableValue is publishable for a value with no declared type: what
// the value itself shows.
func publishableValue(v ir.Value) bool {
	switch v.Kind {
	case ir.TypeBool, ir.TypeInt, ir.TypeTime, ir.TypeReal, ir.TypeString, ir.TypeStruct:
		return true
	case ir.TypeArray:
		if len(v.Arr) == 0 {
			return false
		}
		_, ok := arrayDatatype(v.Arr[0].Kind)
		return ok
	}
	return false
}

// templateInstance builds a Template instance metric tree from a struct value,
// recursing into nested structs. Field names come from the value's StructDef.
// A member Sparkplug cannot carry (see publishable) is left out, exactly as
// definitionTemplate leaves it out of the type's definition.
func templateInstance(v ir.Value, ref string) (*Template, error) {
	t := &Template{TemplateRef: ref}
	for i, fv := range v.Fld {
		name := fmt.Sprintf("m%d", i)
		var ft *ir.Type
		if v.Struct != nil && i < len(v.Struct.Fields) {
			name = v.Struct.Fields[i].Name
			ft = v.Struct.Fields[i].Type
		}
		if ft != nil && !publishable(ft) || ft == nil && !publishableValue(fv) {
			continue
		}
		nestedRef := ""
		if fv.Kind == ir.TypeStruct && fv.Struct != nil {
			nestedRef = fv.Struct.Name
		}
		m, err := MetricFromTypedValue(name, fv, ft, nestedRef)
		if err != nil {
			return nil, err
		}
		t.Metrics = append(t.Metrics, m)
	}
	return t, nil
}

func typeErr(want string, v any) error { return fmt.Errorf("expected %s, got %T", want, v) }

func toInt64(v any) (int64, bool) {
	switch x := v.(type) {
	case int64:
		return x, true
	case int:
		return int64(x), true
	case float64:
		return int64(x), true
	case bool:
		if x {
			return 1, true
		}
		return 0, true
	}
	return 0, false
}

func toFloat64(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case int64:
		return float64(x), true
	case int:
		return float64(x), true
	}
	return 0, false
}

// unmarshal is a test seam for inspecting raw wire payloads.
func unmarshal(b []byte, p *spb.Payload) error { return proto.Unmarshal(b, p) }
