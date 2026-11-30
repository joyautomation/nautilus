package host

import "github.com/joyautomation/nautilus/lang/ir"

// nameEnums gives each enumerated member of v its member's name. The wire
// carries an enumeration as an integer, and sparkplug.ValueFromMetricInto
// coerces by kind, so a value arrives without the name that rides with it
// in the tag store (ir.EnumDef). v is not mutated; a slice that changes is
// copied.
func nameEnums(v ir.Value, t *ir.Type) ir.Value {
	switch {
	case t == nil:
		return v
	case t.Enum != nil:
		if v.Kind == ir.TypeInt {
			v.S = t.Enum.NameOf(v.I)
		}
	case t.Kind == ir.TypeStruct && t.Struct != nil && v.Kind == ir.TypeStruct && len(v.Fld) == len(t.Struct.Fields):
		var out []ir.Value
		for i, f := range t.Struct.Fields {
			nv := nameEnums(v.Fld[i], f.Type)
			if nv.S != v.Fld[i].S || nv.I != v.Fld[i].I || len(nv.Fld) > 0 || len(nv.Arr) > 0 {
				if out == nil {
					out = append([]ir.Value(nil), v.Fld...)
				}
				out[i] = nv
			}
		}
		if out != nil {
			v.Fld = out
		}
	case t.Kind == ir.TypeArray && t.Elem != nil && v.Kind == ir.TypeArray:
		if !hasEnum(t.Elem) {
			return v
		}
		out := make([]ir.Value, len(v.Arr))
		for i := range v.Arr {
			out[i] = nameEnums(v.Arr[i], t.Elem)
		}
		v.Arr = out
	}
	return v
}

func hasEnum(t *ir.Type) bool {
	switch {
	case t == nil:
		return false
	case t.Enum != nil:
		return true
	case t.Kind == ir.TypeArray:
		return hasEnum(t.Elem)
	}
	return false
}
