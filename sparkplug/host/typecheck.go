// typecheck.go holds what a node sends against what the manifest declares.
//
// The decoder coerces by the binding's kind, so without this a Double born
// for a Boolean tag read TRUE at 20.0, with Good quality. A value is taken
// only when nautilus would hold it unchanged: the same kind (every integer
// is held as 64 bits and every real as a double, so the width alone does not
// matter), or an integer of 32 bits or fewer for a Float or Double, and an
// integer within the declared type's range. Anything else is not applied:
// the tag keeps what it had and reads not Good until a value that fits
// arrives. A metric a birth does not carry at all reads not Good too.

package host

import (
	"math"
	"strings"

	"github.com/joyautomation/nautilus/sparkplug"
	"github.com/joyautomation/nautilus/sparkplug/spb"
)

// typeClass is the kind a Sparkplug datatype is held as; "" for one with no
// nautilus value.
func typeClass(dt spb.DataType) string {
	switch dt {
	case spb.DataType_Boolean:
		return "bool"
	case spb.DataType_Int8, spb.DataType_Int16, spb.DataType_Int32, spb.DataType_Int64,
		spb.DataType_UInt8, spb.DataType_UInt16, spb.DataType_UInt32, spb.DataType_UInt64,
		spb.DataType_DateTime:
		return "int"
	case spb.DataType_Float, spb.DataType_Double:
		return "real"
	case spb.DataType_String, spb.DataType_Text, spb.DataType_UUID:
		return "string"
	}
	return ""
}

// datatypeFits says every value of born is held unchanged by a want tag.
func datatypeFits(born, want spb.DataType) bool {
	b, w := typeClass(born), typeClass(want)
	if b == "int" && w == "real" {
		// A double holds 53 bits exactly, so 64-bit integers do not fit.
		return born != spb.DataType_Int64 && born != spb.DataType_UInt64 && born != spb.DataType_DateTime
	}
	return b != "" && b == w
}

// intRanges are the integer types narrower than 64 bits, by their Sparkplug
// and IEC names. A 64-bit type holds any int64 (intFits).
var intRanges = map[string][2]int64{
	"Int8": {math.MinInt8, math.MaxInt8}, "SINT": {math.MinInt8, math.MaxInt8},
	"Int16": {math.MinInt16, math.MaxInt16}, "INT": {math.MinInt16, math.MaxInt16},
	"Int32": {math.MinInt32, math.MaxInt32}, "DINT": {math.MinInt32, math.MaxInt32},
	"UInt8": {0, math.MaxUint8}, "USINT": {0, math.MaxUint8},
	"UInt16": {0, math.MaxUint16}, "UINT": {0, math.MaxUint16},
	"UInt32": {0, math.MaxUint32}, "UDINT": {0, math.MaxUint32},
}

// intFits says n, as born carried it, is a value of the declared type (its
// IEC type where the manifest names one).
func intFits(n int64, born spb.DataType, typ, iec string) bool {
	if iec == "ULINT" || iec == "LWORD" || iec == "" && (typ == "UInt64" || typ == "ULINT") {
		// Every int is held in 64 bits, so a value above 2^63 is negative
		// here. A nautilus edge sends it as Int64 with those bits, so in
		// 64 bits they are the unsigned value; a narrower signed metric's
		// negative is a real negative.
		return n >= 0 || born == spb.DataType_Int64 || born == spb.DataType_UInt64
	}
	// A UInt64 above 2^63 arrives negative: only an unsigned 64-bit holds it.
	if born == spb.DataType_UInt64 && n < 0 {
		return false
	}
	r, ok := intRanges[iec]
	if !ok {
		r, ok = intRanges[typ]
	}
	return !ok || (n >= r[0] && n <= r[1])
}

// misfit is one value that does not fit what the manifest declares: the
// metric itself (path ""), or one template member.
type misfit struct {
	path, want, born string
	// value is set when the datatype fits and this value is out of range.
	value any
}

// typeCheck is the result of holding one metric against its declaration.
type typeCheck struct {
	bad []misfit
	// fits are the paths that carried a value of the declared type.
	fits []string
}

// fit holds m against the declared type (a datatype name or a types: name)
// and returns m without the members that do not fit; ok is false when the
// metric as a whole does not. A null carries no value, and a metric with no
// datatype is left to the decoder, so neither is judged.
func (d *Driver) fit(m sparkplug.Metric, typ string, arrayLen int, iec, path string, c *typeCheck) (sparkplug.Metric, bool) {
	if m.IsNull || m.Datatype == spb.DataType_Unknown {
		return m, true
	}
	want := typ
	if _, narrower := intRanges[iec]; narrower {
		want = iec
	}
	if arrayLen > 0 {
		want += "[]"
	}
	refuse := func(value any) (sparkplug.Metric, bool) {
		c.bad = append(c.bad, misfit{path: path, want: want, born: m.Datatype.String(), value: value})
		return m, false
	}

	if td, isStruct := d.typeDefs[typ]; isStruct {
		t, ok := m.Value.(*sparkplug.Template)
		if m.Datatype != spb.DataType_Template || !ok || t == nil || arrayLen > 0 {
			return refuse(nil)
		}
		kept := *t
		kept.Metrics = make([]sparkplug.Metric, 0, len(t.Metrics))
		for _, mm := range t.Metrics {
			f, declared := fieldNamed(td, mm.Name)
			if !declared {
				kept.Metrics = append(kept.Metrics, mm) // the decoder reports it
				continue
			}
			p := mm.Name
			if path != "" {
				p = path + "." + mm.Name
			}
			if fm, ok := d.fit(mm, f.Type, f.ArrayLen, f.IECType, p, c); ok {
				kept.Metrics = append(kept.Metrics, fm)
			}
		}
		c.fits = append(c.fits, path)
		m.Value = &kept
		return m, true
	}

	wantType, known := datatypeOf(typ)
	if !known {
		return m, true
	}
	born, isArray := m.Datatype, false
	if elem, ok := sparkplug.ArrayElem(born); ok {
		born, isArray = elem, true
	}
	if isArray != (arrayLen > 0) || !datatypeFits(born, wantType) {
		return refuse(nil)
	}
	if typeClass(wantType) == "int" {
		switch v := m.Value.(type) {
		case int64:
			if !intFits(v, born, typ, iec) {
				return refuse(v)
			}
		case []int64:
			for _, n := range v {
				if !intFits(n, born, typ, iec) {
					return refuse(n)
				}
			}
		}
	}
	c.fits = append(c.fits, path)
	return m, true
}

func fieldNamed(td TypeDef, name string) (FieldDef, bool) {
	for _, f := range td.Fields {
		if f.Name == name {
			return f, true
		}
	}
	return FieldDef{}, false
}

// judgeLocked records what c found about a binding and says so once per tag
// and cause, not once per sample. Caller holds d.mu.
func (d *Driver) judgeLocked(b Binding, c typeCheck) {
	for _, p := range c.fits {
		delete(d.misfits[b.Name], p)
	}
	for _, f := range c.bad {
		if d.misfits[b.Name] == nil {
			if d.misfits == nil {
				d.misfits = map[string]map[string]bool{}
			}
			d.misfits[b.Name] = map[string]bool{}
		}
		d.misfits[b.Name][f.path] = true
		tag, metric := b.Name, b.Metric
		if f.path != "" {
			tag, metric = tag+"."+f.path, metric+"."+f.path
		}
		if f.value != nil {
			d.warnOnceLocked("range:"+tag,
				"sparkplug host: value is outside the tag's type; the tag is not updated",
				"tag", tag, "node", b.Node, "metric", metric, "manifest", f.want, "born", f.born, "value", f.value)
			continue
		}
		d.warnOnceLocked("type:"+tag+":"+f.born,
			"sparkplug host: metric's type does not fit the manifest's; the tag is not updated",
			"tag", tag, "node", b.Node, "metric", metric, "manifest", f.want, "born", f.born)
	}
}

// misfitUnder says path, or a template it is inside, does not fit.
func (d *Driver) misfitUnder(name, path string) bool {
	bad := d.misfits[name]
	for {
		if bad[path] {
			return true
		}
		i := strings.LastIndexByte(path, '.')
		if i < 0 {
			return bad[""]
		}
		path = path[:i]
	}
}

// checkBirthLocked marks every binding of the birth's scope (the node, or
// one device) whose metric the birth does not carry. Caller holds d.mu.
func (d *Driver) checkBirthLocked(ns *nodeState, device string, ms []sparkplug.Metric) {
	born := make(map[string]bool, len(ms))
	for _, m := range ms {
		born[m.Name] = true
	}
	for key, b := range d.byMetric {
		if key.EdgeNode != ns.edge || key.Device != device {
			continue
		}
		if born[key.Metric] {
			delete(d.absent, b.Name)
			continue
		}
		if d.absent == nil {
			d.absent = map[string]bool{}
		}
		d.absent[b.Name] = true
		d.warnOnceLocked("absent:"+b.Name,
			"sparkplug host: the birth does not carry this tag's metric",
			"tag", b.Name, "node", b.Node, "metric", b.Metric, "manifest", b.Type, "born", "none")
	}
}
