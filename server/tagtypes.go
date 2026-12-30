package server

import (
	"strings"

	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/runtime"
)

// tagMetaJSON is one tag's entry in /api/meta: its HMI documentation
// (desc, unit) and, when it has one, its declared type (#246).
type tagMetaJSON struct {
	runtime.TagMeta
	typeInfo
	// Instance is present on a tag of a wired type (struct wiring, #1458).
	Instance *instanceMeta `json:"instance,omitempty"`
}

// instanceMeta is what an instance's members are: by member path as the
// TYPE spells it, the wiring's entries only. A member with no entry takes
// its nearest listed ancestor's kind ("Cmd" listed whole covers
// "Cmd.Start"), else it is memory. A member's unit and desc are its own
// tags entry ("P101.Speed"), as for any struct member.
type instanceMeta struct {
	Members map[string]memberMeta `json:"members"`
}

// memberMeta is one member entry: its kind (from, to, both, memory, expr),
// the member that shows what the device did with a to: (readback), and
// whether a to: is an event that is never sent twice.
type memberMeta struct {
	Kind     string `json:"kind"`
	Readback string `json:"readback,omitempty"`
	Event    bool   `json:"event,omitempty"`
}

// typeInfo is a declared type as a client needs it to show a value. Type
// is the type's name (`REAL`, `Motor`, `Mode`). Enum, on an enumerated
// type, lists its members in declaration order: an enumerated value streams
// as its member's name ("Run"), and without this a client cannot tell it
// from a STRING — nor offer the members when an operator sets one.
//
// Members (a struct's fields, a function block's pins and internals) and
// Elem (an array's element) are present only where an enumeration or a
// TIME sits somewhere beneath (a TIME streams as milliseconds, and without
// its type a client shows the number), so a 173-member AOI with neither
// costs one name, and
// the stream itself carries no type information at all.
type typeInfo struct {
	Type    string               `json:"type,omitempty"`
	Enum    []enumMember         `json:"enum,omitempty"`
	Members map[string]*typeInfo `json:"members,omitempty"`
	Elem    *typeInfo            `json:"elem,omitempty"`
}

// enumMember is one named value of an enumerated type.
type enumMember struct {
	Name  string `json:"name"`
	Value int64  `json:"value"`
}

// describeType renders t for /api/meta (see typeInfo).
func describeType(t *ir.Type) typeInfo {
	if t == nil {
		return typeInfo{}
	}
	ti := typeInfo{Type: t.String()}
	if t.Kind == ir.TypeFB && t.FB != nil && t.FB.Name != "" {
		ti.Type = t.FB.Name // String says FB
	}
	if t.Enum != nil {
		ti.Enum = make([]enumMember, len(t.Enum.Members))
		for i, m := range t.Enum.Members {
			ti.Enum[i] = enumMember{Name: m.Name, Value: m.Value}
		}
		return ti
	}
	member := func(name string, mt *ir.Type) {
		if !needsType(mt, 0) {
			return
		}
		if ti.Members == nil {
			ti.Members = map[string]*typeInfo{}
		}
		d := describeType(mt)
		ti.Members[name] = &d
	}
	switch t.Kind {
	case ir.TypeStruct:
		if t.Struct != nil {
			for _, f := range t.Struct.Fields {
				member(f.Name, f.Type)
			}
		}
	case ir.TypeFB:
		if t.FB != nil {
			for _, group := range [][]ir.FBSlot{t.FB.Inputs, t.FB.Outputs, t.FB.InOuts, t.FB.Internals} {
				for _, s := range group {
					if !hiddenSlot(s.Name) {
						member(s.Name, s.Type)
					}
				}
			}
		}
	case ir.TypeArray:
		if needsType(t.Elem, 0) {
			d := describeType(t.Elem)
			ti.Elem = &d
		}
	}
	return ti
}

// hiddenSlot reports a built-in block's internal, such as TON's _started:
// no frame carries it, so /api/meta need not describe it.
func hiddenSlot(name string) bool { return strings.HasPrefix(name, "_") }

// needsType reports whether an enumeration or a TIME sits in t or anywhere
// beneath it: the values a client cannot show without the type. depth bounds
// the walk; a declared type cannot nest itself, but a malformed one must not
// hang /api/meta.
func needsType(t *ir.Type, depth int) bool {
	if t == nil || depth > 32 {
		return false
	}
	if t.Enum != nil || t.Kind == ir.TypeTime {
		return true
	}
	switch t.Kind {
	case ir.TypeStruct:
		if t.Struct != nil {
			for _, f := range t.Struct.Fields {
				if needsType(f.Type, depth+1) {
					return true
				}
			}
		}
	case ir.TypeFB:
		if t.FB != nil {
			for _, group := range [][]ir.FBSlot{t.FB.Inputs, t.FB.Outputs, t.FB.InOuts, t.FB.Internals} {
				for _, s := range group {
					if !hiddenSlot(s.Name) && needsType(s.Type, depth+1) {
						return true
					}
				}
			}
		}
	case ir.TypeArray:
		return needsType(t.Elem, depth+1)
	}
	return false
}

// allLocals is the frame's program locals: the fronted controller's when
// the server fronts one (Options.Fronted), else the runtime's.
func (s *Server) allLocals() map[string]any {
	if s.fronted.Locals != nil {
		return s.fronted.Locals()
	}
	return s.rt.AllLocals()
}

// metaTags merges the runtime's tag documentation with every tag's
// declared type, keyed by the spelling the stream uses. types, when set,
// stands in for the runtime's (a fronted controller, Options.Fronted).
func metaTags(rt *runtime.Runtime, types func() map[string]*ir.Type) map[string]tagMetaJSON {
	out := map[string]tagMetaJSON{}
	for name, m := range rt.Meta() {
		out[name] = tagMetaJSON{TagMeta: m}
	}
	tt := rt.TagTypes
	if types != nil {
		tt = types
	}
	for name, t := range tt() {
		e := out[name]
		e.typeInfo = describeType(t)
		out[name] = e
	}
	for name, d := range rt.Instances() {
		im := &instanceMeta{Members: make(map[string]memberMeta, len(d.Members))}
		for p, m := range d.Members {
			im.Members[p] = memberMeta{Kind: m.Kind.String(), Readback: m.Readback, Event: m.Event}
		}
		e := out[name]
		e.Instance = im
		out[name] = e
	}
	return out
}

// metaLocals is every streamed program local's declared type; types, when
// set, stands in for the runtime's (Options.Fronted).
func metaLocals(rt *runtime.Runtime, types func() map[string]*ir.Type) map[string]typeInfo {
	out := map[string]typeInfo{}
	lt := rt.LocalTypes
	if types != nil {
		lt = types
	}
	for name, t := range lt() {
		out[name] = describeType(t)
	}
	return out
}
