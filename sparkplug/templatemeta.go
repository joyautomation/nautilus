package sparkplug

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/sparkplug/spb"
)

// What a Template definition says beyond its members' names and datatypes
// (design §11.1, #1458 slice 13a): a version, parameters, and a property set
// on each member. The project hands the node the part only the wirings know
// (TemplateMeta); the rest comes from the TYPE and from the runtime's
// instances.

// TemplateMeta is what the project's wirings add to the Template definitions
// and instances the node publishes. The zero value adds nothing.
type TemplateMeta struct {
	// Types is keyed by ir.NameKey of the type's name.
	Types map[string]TypeMeta
	// Instances are each instance's param values, keyed by ir.NameKey of
	// the tag: a name the type publishes (TypeMeta.Params), its value.
	Instances map[string]map[string]any
}

// TypeMeta is one type's wiring facts.
type TypeMeta struct {
	// Version, when set, replaces the content hash.
	Version string
	// Params are the type's published params, in the order the definition
	// lists them.
	Params []TemplateParam
}

// TemplateParam is one published param of a type. Default is nil where the
// type's wirings give none or disagree.
type TemplateParam struct {
	Name    string
	Default any
}

// WithTemplateMeta gives the node the wirings' Template version and params.
func WithTemplateMeta(m TemplateMeta) Option {
	return func(n *Node) { n.tmeta = m }
}

// Property keys a definition member carries (design §11.1). A host that does
// not read properties ignores them; the wire datatypes do not change.
const (
	// PropKind is where the member's value comes from: from, to, both,
	// memory or expr.
	PropKind = "kind"
	// PropIECType is the IEC type the wire datatype loses: INT, DINT, REAL,
	// TIME, or an enumeration's name.
	PropIECType = "iecType"
	// PropEnum lists an enumeration's members, "Idle=0,Run=10".
	PropEnum = "enum"
	// PropBounds is an array's bounds, "0..9".
	PropBounds = "bounds"
)

// kindAcc is the kind the instances of one type give one definition member:
// "" when none had a say, conflict when two wirings disagree (the member then
// carries none, since one definition cannot say two).
type kindAcc struct {
	kind     string
	conflict bool
}

// defKinds collects, for every type reachable from the instance tags in
// snap, each definition member's kind as the instances wire it:
// ir.NameKey(type) → member name → kind. Caller holds n.mu.
func (n *Node) defKinds(snap map[string]ir.Value) map[string]map[string]*kindAcc {
	if len(n.instDefs) == 0 {
		return nil
	}
	acc := map[string]map[string]*kindAcc{}
	for name, def := range n.instDefs {
		v, ok := snap[name]
		if !ok || v.Kind != ir.TypeStruct || v.Struct == nil {
			continue
		}
		collectKinds(v.Struct, "", def, acc)
	}
	return acc
}

func collectKinds(sd *ir.StructDef, prefix string, def runtime.InstanceDef, acc map[string]map[string]*kindAcc) {
	tk := ir.NameKey(sd.Name)
	for _, f := range sd.Fields {
		if !publishable(f.Type) {
			continue
		}
		path := prefix + f.Name
		if f.Type.Kind == ir.TypeStruct && f.Type.Struct != nil {
			collectKinds(f.Type.Struct, path+".", def, acc)
			continue
		}
		kinds := []string{memberKindOf(def, path)}
		if f.Type.Kind == ir.TypeArray {
			// An element may be wired apart from its array.
			for i := 0; i < f.Type.ArrLen; i++ {
				kinds = append(kinds, memberKindOf(def, path+"["+strconv.Itoa(f.Type.ArrLoBound+i)+"]"))
			}
		}
		if acc[tk] == nil {
			acc[tk] = map[string]*kindAcc{}
		}
		a := acc[tk][f.Name]
		if a == nil {
			a = &kindAcc{}
			acc[tk][f.Name] = a
		}
		for _, k := range kinds {
			switch {
			case a.kind == "":
				a.kind = k
			case a.kind != k:
				a.conflict = true
			}
		}
	}
}

// memberKindOf is the kind a path has in an instance: its own entry's, else
// its nearest listed ancestor's, else memory (runtime.InstanceDef).
func memberKindOf(def runtime.InstanceDef, path string) string {
	for p := path; p != ""; {
		if md, ok := def.Members[p]; ok {
			return md.Kind.String()
		}
		i := strings.LastIndexAny(p, ".[")
		if i < 0 {
			break
		}
		p = p[:i]
	}
	return runtime.MemberMemory.String()
}

// memberProps is the property set of one definition member: its kind, and
// what its wire datatype loses.
func memberProps(f ir.StructField, kinds map[string]*kindAcc) []Property {
	var props []Property
	if a := kinds[f.Name]; a != nil && !a.conflict && a.kind != "" {
		props = append(props, Property{PropKind, a.kind})
	}
	t := f.Type
	if t != nil && t.Kind == ir.TypeArray {
		props = append(props, Property{PropBounds, fmt.Sprintf("%d..%d", t.ArrLoBound, t.ArrLoBound+t.ArrLen-1)})
		t = t.Elem
	}
	if t == nil {
		return props
	}
	if iec := iecType(t); iec != "" {
		props = append(props, Property{PropIECType, iec})
	}
	if t.Enum != nil {
		var b strings.Builder
		for i, m := range t.Enum.Members {
			if i > 0 {
				b.WriteByte(',')
			}
			fmt.Fprintf(&b, "%s=%d", m.Name, m.Value)
		}
		props = append(props, Property{PropEnum, b.String()})
	}
	return props
}

// iecType names the IEC type a member's wire datatype (Int64, Double) does
// not say: INT, DINT, ..., REAL, TIME, or an enumeration's name. "" for what
// the datatype already says (LINT, LREAL, BOOL, STRING).
func iecType(t *ir.Type) string {
	switch {
	case t.Enum != nil:
		return t.Enum.Name
	case t.Kind == ir.TypeTime:
		return "TIME"
	case t.Kind == ir.TypeReal && t.Name == "":
		return "REAL" // the canonical real is the 32-bit REAL; LREAL is named
	case t.Kind == ir.TypeInt || t.Kind == ir.TypeReal:
		if t.Name == "LINT" || t.Name == "LREAL" {
			return ""
		}
		return t.Name
	}
	return ""
}

// definitionVersion is the Version a definition carries: the wiring's own
// when it gave one, else a short hash of what defines the type — its
// members' names, wire and IEC types, order and kinds, and the published
// param names — so a change a host must notice changes it.
func definitionVersion(sd *ir.StructDef, ms []Metric, tm TypeMeta, params []Parameter) string {
	if tm.Version != "" {
		return tm.Version
	}
	h := sha256.New()
	fmt.Fprintf(h, "type %s\n", sd.Name)
	for _, m := range ms {
		fmt.Fprintf(h, "member %s %d", m.Name, m.Datatype)
		if t, ok := m.Value.(*Template); ok && t != nil {
			fmt.Fprintf(h, " ref %s", t.TemplateRef)
		}
		for _, p := range m.Properties {
			fmt.Fprintf(h, " %s=%v", p.Key, p.Value)
		}
		h.Write([]byte("\n"))
	}
	names := make([]string, 0, len(params))
	for _, p := range params {
		names = append(names, p.Name)
	}
	sort.Strings(names)
	fmt.Fprintf(h, "params %s\n", strings.Join(names, ","))
	return hex.EncodeToString(h.Sum(nil))[:8]
}

// paramType is the wire datatype a param of a type goes as: what every value
// it has (its default and each instance's) agrees on, else String.
func paramType(vals []any) spb.DataType {
	dt, set := spb.DataType_String, false
	for _, v := range vals {
		var d spb.DataType
		switch v.(type) {
		case nil:
			continue
		case bool:
			d = spb.DataType_Boolean
		case int, int32, int64, uint, uint32, uint64:
			d = spb.DataType_Int64
		case float32, float64:
			d = spb.DataType_Double
		default:
			d = spb.DataType_String
		}
		switch {
		case !set:
			dt, set = d, true
		case dt == d:
		case dt == spb.DataType_Int64 && d == spb.DataType_Double, dt == spb.DataType_Double && d == spb.DataType_Int64:
			dt = spb.DataType_Double
		default:
			return spb.DataType_String
		}
	}
	return dt
}

// paramValue converts a param value to dt's Go type; nil stays nil.
func paramValue(dt spb.DataType, v any) any {
	if v == nil {
		return nil
	}
	switch dt {
	case spb.DataType_Boolean:
		b, _ := v.(bool)
		return b
	case spb.DataType_Int64:
		switch x := v.(type) {
		case int:
			return int64(x)
		case int32:
			return int64(x)
		case int64:
			return x
		case uint:
			return int64(x)
		case uint32:
			return int64(x)
		case uint64:
			return int64(x)
		}
	case spb.DataType_Double:
		switch x := v.(type) {
		case float32:
			return float64(x)
		case float64:
			return x
		case int:
			return float64(x)
		case int32:
			return float64(x)
		case int64:
			return float64(x)
		}
	}
	return fmt.Sprint(v)
}

// typeParams is a type's Template parameters: the published names, each
// typed by its default and every instance's value, with the default where
// the wirings agree on one. nil for a type with none published.
func (n *Node) typeParams(typeKey string) []Parameter {
	tm, ok := n.tmeta.Types[typeKey]
	if !ok || len(tm.Params) == 0 {
		return nil
	}
	out := make([]Parameter, 0, len(tm.Params))
	for _, p := range tm.Params {
		vals := []any{p.Default}
		for _, tag := range n.instOfType[typeKey] {
			vals = append(vals, n.tmeta.Instances[tag][p.Name])
		}
		dt := paramType(vals)
		out = append(out, Parameter{Name: p.Name, Datatype: dt, Value: paramValue(dt, p.Default)})
	}
	return out
}

// instanceParams is an instance's Template parameters: the type's names,
// each with the instance's own value (its default where it gave none).
func (n *Node) instanceParams(typeKey, tag string) []Parameter {
	defs := n.typeParams(typeKey)
	if len(defs) == 0 {
		return nil
	}
	vals := n.tmeta.Instances[tag]
	out := make([]Parameter, len(defs))
	for i, d := range defs {
		out[i] = d
		if v, ok := vals[d.Name]; ok && v != nil {
			out[i].Value = paramValue(d.Datatype, v)
		}
	}
	return out
}
