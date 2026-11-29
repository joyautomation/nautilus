//go:build !js

package wirebind

import (
	"fmt"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/eip"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/wiring"
)

// EtherNet/IP sources of struct wiring (#1458 slice 12). A source shares the
// controller connection of the drivers: entry it names (an eip entry by
// name, or the project's one eip driver), so its bindings join that driver's
// manifest, each named by the member's key, and its companion is that
// driver's <name>__Online. The driver itself does not change:
//
//   - a fill reads the peer's tag whole, one struct read, under the fill's
//     key (the instance's name for an extended type, which the runtime takes
//     as a value of the base; the wrapped member's key for a wrap);
//   - a both: member the fill brings is written through a write-only
//     (NoPoll) scalar binding of its own, the tag's member path, since the
//     fill's read already delivers it;
//   - a member outside the fill names its tag: a from: is read, a to: is a
//     write-only binding (its read-back is a from: member), a both: is read
//     and written, at the tag its write: names if it gives one.

// The keys an EtherNet/IP member and fill take: the controller tag, and the
// scan class it is read in.
var eipMemberKeys = []string{"tag", "scan-class"}

// EIPManifest is what the EtherNet/IP instances add to the eip driver owns
// says their sources name: a binding per fill, per both: member a fill
// brings, and per member outside one. have is that driver's own manifest
// (from `naut eip import`), which holds the peer's UDTs: a fill's type must
// be one of them.
func (s *Set) EIPManifest(owns func(driver string) bool, have eip.Manifest) ([]eip.TagBinding, []wiring.Problem) {
	var out []eip.TagBinding
	var probs []wiring.Problem
	add := func(pos wiring.Pos, format string, a ...any) {
		probs = append(probs, wiring.Problem{Pos: pos, Msg: fmt.Sprintf(format, a...)})
	}
	if s == nil {
		return nil, nil
	}
	byIEC := map[string]eip.TypeDef{}   // by the TYPE the import generated
	byLogix := map[string]eip.TypeDef{} // by the controller's template name
	for _, td := range have.Types {
		byIEC[ir.NameKey(eip.Ident(td.Name))] = td
		byLogix[td.Name] = td
	}
	for _, in := range s.Instances {
		for _, c := range in.Conns {
			if c.DriverType != "eip" || !owns(c.Driver) {
				continue
			}
			if f := in.Fill; f != nil && f.Source == c.Source {
				bs, err := eipFill(in, f, byIEC, byLogix)
				if err != nil {
					add(f.Pos, "instance %s: fill: %v", in.Name, err)
				}
				out = append(out, bs...)
			}
			for _, m := range in.Members {
				if m.Source != c.Source || m.InFill || (m.Kind != wiring.From && m.Kind != wiring.To && m.Kind != wiring.Both) {
					continue
				}
				b, err := eipBinding(in.Key(m), m, byIEC)
				if err != nil {
					add(m.Pos, "instance %s: member %s: %v", in.Name, m.Path, err)
					continue
				}
				out = append(out, b)
			}
		}
	}
	// One controller tag written by two bindings would fight: the imported
	// manifest's writable tag and a wired member, or two wired members.
	writer := map[string]string{}
	for _, b := range append(append([]eip.TagBinding(nil), have.Tags...), out...) {
		if !b.Writable {
			continue
		}
		dev := b.Device
		if b.WriteDevice != "" {
			dev = b.WriteDevice
		}
		k := strings.ToUpper(dev)
		if prev, dup := writer[k]; dup {
			probs = append(probs, wiring.Problem{Msg: fmt.Sprintf("%s and %s both write the controller tag %s: two writers of one tag fight, and the controller keeps whichever came last; write it from one", prev, b.Name, dev)})
			continue
		}
		writer[k] = b.Name
	}
	return out, probs
}

// eipFill is a fill's bindings: the struct read, and a write-only scalar per
// leaf of each both: member it brings.
func eipFill(in *Instance, f *Fill, byIEC, byLogix map[string]eip.TypeDef) ([]eip.TagBinding, error) {
	tag, class, err := eipKeys(f.Keys, "fill")
	if err != nil {
		return nil, err
	}
	td, ok := byIEC[ir.NameKey(f.Base)]
	if !ok {
		return nil, fmt.Errorf("the type it fills, %s, is no UDT of the driver's manifest: import it from the controller (naut eip import) so the driver knows its members", f.Base)
	}
	out := []eip.TagBinding{{Name: in.FillKey(), Device: tag, Type: td.Name, ScanClass: class}}
	for _, m := range in.Members {
		if !m.InFill || m.Kind != wiring.Both {
			continue
		}
		rel := m.Path
		if f.Member != "" {
			rel = strings.TrimPrefix(strings.TrimPrefix(m.Path, f.Member), ".")
		}
		for _, lf := range leavesOf(rel, m.Type) {
			dev, typ, err := eipDevicePath(td, byLogix, lf)
			if err != nil {
				return out, fmt.Errorf("both: member %s: %v", m.Path, err)
			}
			full := lf
			if f.Member != "" {
				full = joinPath(f.Member, lf)
			}
			out = append(out, eip.TagBinding{Name: in.Name + "." + full, Device: tag + dev, Type: typ, Writable: true, ScanClass: eip.NoPoll})
		}
	}
	return out, nil
}

// joinPath appends a member path or an index to a path.
func joinPath(p, rel string) string {
	if rel == "" {
		return p
	}
	if strings.HasPrefix(rel, "[") {
		return p + rel
	}
	return p + "." + rel
}

// leavesOf lists the leaf paths at and below path in a value of type t.
func leavesOf(path string, t *ir.Type) []string {
	switch {
	case t != nil && t.Kind == ir.TypeStruct && t.Struct != nil:
		var out []string
		for _, f := range t.Struct.Fields {
			out = append(out, leavesOf(joinPath(path, f.Name), f.Type)...)
		}
		return out
	case t != nil && t.Kind == ir.TypeArray && t.Elem != nil:
		var out []string
		for i := range t.ArrLen {
			out = append(out, leavesOf(fmt.Sprintf("%s[%d]", path, t.ArrLoBound+i), t.Elem)...)
		}
		return out
	}
	return []string{path}
}

// eipDevicePath walks rel (a leaf's path below the peer's UDT) through the
// manifest's types: the controller's spelling (".Member", "[2]") and the
// leaf's elementary Logix type.
func eipDevicePath(td eip.TypeDef, byLogix map[string]eip.TypeDef, rel string) (string, string, error) {
	var b strings.Builder
	cur := td
	var field *eip.FieldDef
	segs := ir.PathSegments(rel)
	for i := 0; i < len(segs); i++ {
		seg := segs[i]
		if strings.HasPrefix(seg, "[") {
			return "", "", fmt.Errorf("%s: an index where the UDT %s has a member", rel, cur.Name)
		}
		field = nil
		for j := range cur.Fields {
			if ir.SameName(cur.Fields[j].Name, seg) {
				field = &cur.Fields[j]
				break
			}
		}
		if field == nil {
			return "", "", fmt.Errorf("%s: the UDT %s has no member %s (re-import it if the controller changed)", rel, cur.Name, seg)
		}
		b.WriteString("." + field.DeviceName())
		if field.ArrayLen > 0 {
			if i+1 >= len(segs) || !strings.HasPrefix(segs[i+1], "[") {
				return "", "", fmt.Errorf("%s: %s is an array: make its elements both: one by one", rel, field.Name)
			}
			i++
			b.WriteString(segs[i])
		}
		if i+1 < len(segs) {
			sub, ok := byLogix[field.Type]
			if !ok {
				return "", "", fmt.Errorf("%s: %s is a %s, which has no members", rel, field.Name, field.Type)
			}
			cur = sub
		}
	}
	if field == nil {
		return "", "", fmt.Errorf("an empty path")
	}
	if _, isStruct := byLogix[field.Type]; isStruct || field.Type == "STRING" {
		return "", "", fmt.Errorf("%s is a %s: EtherNet/IP writes a member of an elementary type, so make its members both: one by one", rel, field.Type)
	}
	return b.String(), field.Type, nil
}

// eipBinding is the binding of a member outside a fill.
func eipBinding(key string, m Member, byIEC map[string]eip.TypeDef) (eip.TagBinding, error) {
	tag, class, err := eipKeys(m.Addr, "member")
	if err != nil && !(m.Kind == wiring.Both && m.Read != nil && m.Addr["tag"] == nil) {
		return eip.TagBinding{}, err
	}
	b := eip.TagBinding{Name: key, Device: tag, ScanClass: class}
	typ, n, err := eipType(m.Type, byIEC)
	if err != nil {
		return b, err
	}
	b.Type, b.ArrayLen = typ, n
	switch m.Kind {
	case wiring.To, wiring.Both:
		if n > 0 || byIEC[ir.NameKey(typ)].Name != "" || m.Type.Kind == ir.TypeStruct {
			return b, fmt.Errorf("a %s member of EtherNet/IP is written one elementary value at a time, and this one is %s: wire its members one by one", m.Kind, m.Type)
		}
		b.Writable = true
		if m.Kind == wiring.To {
			b.ScanClass = eip.NoPoll // its read-back is a from: member
		}
	}
	if m.Read != nil {
		r, err := eipTagOf(m.Read, "read")
		if err != nil {
			return b, err
		}
		b.Device = r
	}
	if m.Write != nil {
		w, err := eipTagOf(m.Write, "write")
		if err != nil {
			return b, err
		}
		b.WriteDevice = w
	}
	if b.Device == "" {
		return b, fmt.Errorf("give its controller tag (tag:)")
	}
	return b, nil
}

// eipKeys reads tag: and scan-class: from an EtherNet/IP member's or fill's
// keys, refusing any other.
func eipKeys(keys map[string]any, what string) (tag, class string, err error) {
	var bad []string
	for k := range keys {
		if k != "tag" && k != "scan-class" {
			bad = append(bad, k)
		}
	}
	if len(bad) > 0 {
		sort.Strings(bad)
		return "", "", fmt.Errorf("an EtherNet/IP %s takes %s, not %s", what, strings.Join(eipMemberKeys, " and "), strings.Join(bad, ", "))
	}
	if v, ok := keys["scan-class"]; ok {
		class = fmt.Sprint(v)
	}
	v, ok := keys["tag"]
	if !ok || fmt.Sprint(v) == "" {
		return "", class, fmt.Errorf("give its controller tag (tag:)")
	}
	return fmt.Sprint(v), class, nil
}

// eipTagOf is the tag a read: or write: names: the scalar form, or tag:.
func eipTagOf(a map[string]any, what string) (string, error) {
	for k := range a {
		if k != "" && k != "tag" {
			return "", fmt.Errorf("%s: on EtherNet/IP gives the controller tag (%s: Line1.SpeedFb, or %s: { tag: ... }), not %s", what, what, what, k)
		}
	}
	v, ok := a[""]
	if !ok {
		v = a["tag"]
	}
	return fmt.Sprint(v), nil
}

// eipType is the Logix type a member of IEC type t is read as: an
// elementary name, STRING, or a UDT of the driver's manifest; n is the
// array length for an array of one of those.
func eipType(t *ir.Type, byIEC map[string]eip.TypeDef) (string, int, error) {
	n := 0
	if t != nil && t.Kind == ir.TypeArray && t.Elem != nil {
		n, t = t.ArrLen, t.Elem
	}
	switch {
	case t == nil:
		return "", 0, fmt.Errorf("no type")
	case t.Kind == ir.TypeBool:
		return "BOOL", n, nil
	case t.Kind == ir.TypeString:
		return "STRING", n, nil
	case t.Kind == ir.TypeReal:
		if t.Name == "LREAL" {
			return "LREAL", n, nil
		}
		return "REAL", n, nil
	case t.Kind == ir.TypeInt && t.Enum == nil && t.Name != "":
		return t.Name, n, nil
	case t.Kind == ir.TypeStruct && t.Struct != nil:
		if td, ok := byIEC[ir.NameKey(t.Struct.Name)]; ok {
			return td.Name, n, nil
		}
		return "", 0, fmt.Errorf("its type %s is no UDT of the driver's manifest: import it from the controller (naut eip import)", t.Struct.Name)
	}
	return "", 0, fmt.Errorf("EtherNet/IP has no type for %s", t)
}
