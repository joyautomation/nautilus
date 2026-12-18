package diff

import (
	"encoding/xml"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// The presets in a tag's data that only the L5K form holds
// (logix-kept-packed-presets).
//
// An Add-On Instruction instance's Decorated data states its parameters
// alone; its local tags are in the L5K form only, packed. A kept instance
// (the import's upload data, sent back verbatim) holds each local timer's
// and counter's PRE there, and a literal preset is code (#273), so the
// kept data may go only when every such PRE is the project's own. This
// reads them, and reads nothing it cannot prove.
//
// The layout, from the reference upload (a real controller's) and Logix
// Designer's own exports: one hidden DINT first holds every BOOL, the
// parameters' then the locals', bit i the i-th BOOL in definition order;
// then each other Input and Output parameter in order (an InOut parameter
// is a reference and holds no data); then each other local in order. A
// TIMER or COUNTER is the list [control word, PRE, ACC].
//
// Proved on each tag before any PRE is read: the element count is the
// layout's, and every parameter the Decorated form states, each BOOL bit
// included, equals the packed value at its place. Anything the layout has
// not been measured for is refused, by name: more than 32 BOOLs (where a
// second host goes), an alias or array parameter, a local that is an
// array, a CONTROL (no literal to compare its LEN with), or of any type
// but an atomic one, TIMER and COUNTER (a UDT's hidden hosts, a nested
// instance).

// PackedTimer is one local timer or counter of an Add-On Instruction
// instance's packed data.
type PackedTimer struct {
	Local string // the local tag's name, as the definition spells it
	Kind  string // TIMER or COUNTER
	Pre   int64
}

// aoiSlot is one parameter or local in an instance's packed layout.
type aoiSlot struct {
	name, typ string
	param     bool
	// bit is the BOOL's bit in the host, slot the element's index (0 is
	// the host).
	bit, slot int
}

// AOILayout is an Add-On Instruction instance's packed layout: its slots,
// in order, and the element count.
type AOILayout struct {
	slots []aoiSlot
	count int
	// bools is how many BOOLs the host holds.
	bools int
}

// Equal says two layouts put the same names, of the same types, in the
// same places: the order the definitions declare them in may differ where
// it moves nothing (a BOOL local declared before or after a timer goes to
// the same bit of the host either way).
func (l *AOILayout) Equal(o *AOILayout) bool {
	if l == nil || o == nil || l.count != o.count || len(l.slots) != len(o.slots) {
		return false
	}
	at := map[string]aoiSlot{}
	for _, s := range o.slots {
		at[strings.ToLower(s.name)] = s
	}
	for _, s := range l.slots {
		t, ok := at[strings.ToLower(s.name)]
		if !ok || !strings.EqualFold(s.typ, t.typ) || s.param != t.param || s.bit != t.bit || s.slot != t.slot {
			return false
		}
	}
	return true
}

// atomicL5K are the scalar types whose L5K spelling is one number.
var atomicL5K = map[string]bool{
	"SINT": true, "INT": true, "DINT": true, "LINT": true,
	"USINT": true, "UINT": true, "UDINT": true, "ULINT": true,
	"REAL": true, "LREAL": true,
}

// PositionsOf is where an instance of a holds each parameter and local in
// its packed data, whatever their types: a BOOL a bit of the host, any
// other member one element (an array or a structure a nested list; the
// reference upload's instances bear this out, arrays included). Two
// definitions with equal positions read the same packed data alike: the
// test before kept data goes with a definition the project writes. An
// error says what is not measured (more than 32 BOOLs, an alias
// parameter).
func PositionsOf(a *l5x.AddOnInstruction) (*AOILayout, error) {
	l := &AOILayout{count: 1}
	bools := 0
	add := func(name, typ, dims string, param bool) error {
		t := strings.ToUpper(typ)
		if t == "BOOL" && dims == "" {
			if bools == 32 {
				return fmt.Errorf("%s holds more than 32 BOOLs, and where a second host goes is not measured", a.Name)
			}
			l.slots = append(l.slots, aoiSlot{name: name, typ: t, param: param, bit: bools})
			bools++
			return nil
		}
		if dims != "" {
			t += "[" + dims + "]"
		}
		l.slots = append(l.slots, aoiSlot{name: name, typ: t, param: param, bit: -1, slot: l.count})
		l.count++
		return nil
	}
	for _, p := range a.Parameters {
		if strings.EqualFold(p.Usage, "InOut") {
			continue
		}
		if p.TagType != "" && !strings.EqualFold(p.TagType, "Base") {
			return nil, fmt.Errorf("%s parameter %s is an %s parameter, whose packed layout is not measured", a.Name, p.Name, p.TagType)
		}
		dims := ""
		if p.Dimension > 0 {
			dims = strconv.Itoa(p.Dimension)
		}
		if err := add(p.Name, p.DataType, dims, true); err != nil {
			return nil, err
		}
	}
	for _, t := range a.LocalTags {
		dims := strings.TrimSpace(t.Dimensions)
		if dims == "0" {
			dims = ""
		}
		if err := add(t.Name, t.DataType, dims, false); err != nil {
			return nil, err
		}
	}
	l.bools = bools
	return l, nil
}

// LayoutOf is the packed layout of an instance of a, to read its timers
// from (AOITimers): PositionsOf, and only of types whose packed form is
// known element by element. An error says what of it is not measured.
func LayoutOf(a *l5x.AddOnInstruction) (*AOILayout, error) {
	l := &AOILayout{count: 1}
	bools := 0
	add := func(name, typ string, param bool) error {
		t := strings.ToUpper(typ)
		switch {
		case t == "BOOL":
			if bools == 32 {
				return fmt.Errorf("%s holds more than 32 BOOLs, and where a second host goes is not measured", a.Name)
			}
			l.slots = append(l.slots, aoiSlot{name: name, typ: t, param: param, bit: bools})
			bools++
		case atomicL5K[t], !param && (t == "TIMER" || t == "COUNTER"):
			l.slots = append(l.slots, aoiSlot{name: name, typ: t, param: param, bit: -1, slot: l.count})
			l.count++
		case t == "CONTROL":
			return fmt.Errorf("%s local %s is a CONTROL, whose length the project states no literal for", a.Name, name)
		default:
			return fmt.Errorf("%s %s is a %s, whose packed layout is not measured", a.Name, name, typ)
		}
		return nil
	}
	for _, p := range a.Parameters {
		if strings.EqualFold(p.Usage, "InOut") {
			continue
		}
		if p.TagType != "" && !strings.EqualFold(p.TagType, "Base") {
			return nil, fmt.Errorf("%s parameter %s is an %s parameter, whose packed layout is not measured", a.Name, p.Name, p.TagType)
		}
		if p.Dimension > 0 {
			return nil, fmt.Errorf("%s parameter %s is an array, whose packed layout is not measured", a.Name, p.Name)
		}
		if err := add(p.Name, p.DataType, true); err != nil {
			return nil, err
		}
	}
	for _, t := range a.LocalTags {
		if strings.TrimSpace(t.Dimensions) != "" && strings.TrimSpace(t.Dimensions) != "0" {
			return nil, fmt.Errorf("%s local %s is an array, whose packed layout is not measured", a.Name, t.Name)
		}
		if err := add(t.Name, t.DataType, false); err != nil {
			return nil, err
		}
	}
	if bools == 0 {
		return nil, fmt.Errorf("%s has no EnableIn", a.Name)
	}
	l.bools = bools
	return l, nil
}

// AOITimers reads the local timers' and counters' presets from data, a
// tag's <Data> elements, an instance of the Add-On Instruction laid out as
// l. An error says why the data cannot be read with certainty.
func AOITimers(data string, l *AOILayout) ([]PackedTimer, error) {
	text, ok := l5kText(data)
	if !ok {
		return nil, fmt.Errorf("its data has no L5K form")
	}
	root, ok := parseL5K(text)
	if !ok || !root.list || len(root.kids) != l.count {
		return nil, fmt.Errorf("its L5K data is not the %d elements its definition lays out", l.count)
	}
	scalar := func(n *l5kNode) (string, bool) {
		if n.list {
			return "", false
		}
		return text[n.start:n.end], true
	}
	host, ok := scalar(root.kids[0])
	if !ok {
		return nil, fmt.Errorf("its BOOL host is not a number")
	}
	hostV, err := strconv.ParseInt(host, 10, 64)
	if err != nil || hostV < math.MinInt32 || hostV > math.MaxUint32 {
		return nil, fmt.Errorf("its BOOL host %q is not a DINT", host)
	}
	if l.strayBits(hostV) {
		return nil, fmt.Errorf("its BOOL host %s sets a bit above the %d BOOLs its definition lays out", host, l.bools)
	}
	dec, err := decoratedMembers(data)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []PackedTimer
	for _, s := range l.slots {
		var packed string
		if s.bit >= 0 {
			packed = strconv.FormatInt(int64(uint32(hostV)>>s.bit&1), 10)
		} else if s.typ == "TIMER" || s.typ == "COUNTER" {
			n := root.kids[s.slot]
			if !n.list || len(n.kids) != 3 {
				return nil, fmt.Errorf("local %s is not the 3 elements of a %s", s.name, s.typ)
			}
			pre, ok := scalar(n.kids[1])
			if !ok {
				return nil, fmt.Errorf("local %s has no PRE", s.name)
			}
			for _, k := range n.kids {
				if k.list {
					return nil, fmt.Errorf("local %s is not the 3 elements of a %s", s.name, s.typ)
				}
			}
			v, err := strconv.ParseInt(pre, 10, 32)
			if err != nil {
				return nil, fmt.Errorf("local %s's PRE %q is not a DINT", s.name, pre)
			}
			out = append(out, PackedTimer{Local: s.name, Kind: s.typ, Pre: v})
			continue
		} else {
			v, ok := scalar(root.kids[s.slot])
			if !ok {
				return nil, fmt.Errorf("%s is not one value", s.name)
			}
			packed = v
		}
		if !s.param {
			continue
		}
		k := strings.ToLower(s.name)
		d, has := dec[k]
		if !has {
			return nil, fmt.Errorf("its Decorated data does not state parameter %s", s.name)
		}
		seen[k] = true
		if !sameScalar(s.typ, packed, d) {
			return nil, fmt.Errorf("parameter %s is %s in its Decorated data and %s where its definition lays it out in the L5K form", s.name, d.Value, packed)
		}
	}
	for k, d := range dec {
		if !seen[k] {
			return nil, fmt.Errorf("its Decorated data states %s, which its definition does not lay out", d.Name)
		}
	}
	return out, nil
}

// SetInput is data, the <Data> elements of an instance of a, with the BOOL,
// integer or REAL parameter name at value (a decimal literal, 0 or 1 for a
// BOOL) in both its forms, and everything else as it is. Data with no L5K
// form takes it in the Decorated one alone. An error says why the
// parameter's place is not certain; nothing is changed then.
func SetInput(data string, a *l5x.AddOnInstruction, name, value string) (string, error) {
	dec, err := decoratedMembers(data)
	if err != nil {
		return "", err
	}
	d, ok := dec[strings.ToLower(name)]
	if !ok {
		return "", fmt.Errorf("its Decorated data does not state %s", name)
	}
	if d.Radix != "" && d.Radix != "Decimal" && d.Radix != "Float" {
		return "", fmt.Errorf("%s is shown in %s, which is not written here", name, d.Radix)
	}
	if text, has := l5kText(data); has {
		l, err := PositionsOf(a)
		if err != nil {
			return "", err
		}
		root, ok := parseL5K(text)
		if !ok || !root.list || len(root.kids) != l.count || root.kids[0].list {
			return "", fmt.Errorf("its L5K data is not the %d elements its definition lays out", l.count)
		}
		i := slices.IndexFunc(l.slots, func(s aoiSlot) bool { return s.param && strings.EqualFold(s.name, name) })
		if i < 0 {
			return "", fmt.Errorf("its definition has no parameter %s", name)
		}
		s := l.slots[i]
		n := root.kids[max(s.slot, 0)]
		if n.list {
			return "", fmt.Errorf("%s is not one value in its L5K data", name)
		}
		if s.typ == "LREAL" {
			return "", fmt.Errorf("%s is an LREAL, whose L5K spelling is not measured", name)
		}
		packed, set := text[n.start:n.end], value
		if s.typ == "REAL" {
			f, err := strconv.ParseFloat(value, 64)
			if err != nil {
				return "", fmt.Errorf("%q is not a REAL", value)
			}
			set = L5KReal(f)
		}
		if s.bit >= 0 {
			host, err := strconv.ParseInt(packed, 10, 64)
			if err != nil || host < math.MinInt32 || host > math.MaxUint32 || l.strayBits(host) {
				return "", fmt.Errorf("its BOOL host %q is not the %d BOOLs its definition lays out", packed, l.bools)
			}
			word := uint32(host) &^ (1 << s.bit)
			if value == "1" {
				word |= 1 << s.bit
			}
			packed, set = strconv.Itoa(int(uint32(host)>>s.bit&1)), strconv.FormatInt(int64(int32(word)), 10)
		}
		if !sameScalar(s.typ, packed, d) {
			return "", fmt.Errorf("%s is %s in its Decorated data and %s in its L5K form", name, d.Value, packed)
		}
		at := reL5KData.FindStringSubmatchIndex(data)[4] // the text's offset
		data = data[:at+n.start] + set + data[at+n.end:]
	}
	re := regexp.MustCompile(`(?i)(<DataValueMember\s+Name="` + regexp.QuoteMeta(name) + `"[^>]*?\sValue=")[^"]*(")`)
	if len(re.FindAllStringIndex(data, -1)) != 1 {
		return "", fmt.Errorf("its Decorated data does not state %s once", name)
	}
	return re.ReplaceAllString(data, "${1}"+value+"${2}"), nil
}

// L5KReal spells a REAL as Studio's L5K does: 7.25000000e+000.
func L5KReal(f float64) string {
	s := strconv.FormatFloat(f, 'e', 8, 64)
	mant, exp, _ := strings.Cut(s, "e")
	sign := exp[:1]
	n, _ := strconv.Atoi(exp[1:])
	return fmt.Sprintf("%se%s%03d", mant, sign, n)
}

// FBDTimerPreset is an FBD_TIMER's PRE in data, a tag's <Data> elements:
// the Decorated member, which must equal the L5K form's third element.
func FBDTimerPreset(data string) (int64, error) {
	dec, err := decoratedMembers(data)
	if err != nil {
		return 0, err
	}
	d, ok := dec["pre"]
	if !ok || !strings.EqualFold(d.DataType, "DINT") {
		return 0, fmt.Errorf("its Decorated data states no PRE")
	}
	pre, ok := intOf(d.Value, d.Radix, 32, true)
	if !ok {
		return 0, fmt.Errorf("its PRE %q does not read", d.Value)
	}
	text, ok := l5kText(data)
	if !ok {
		return 0, fmt.Errorf("its data has no L5K form")
	}
	root, ok := parseL5K(text)
	if !ok || !root.list || len(root.kids) != 12 || root.kids[2].list {
		return 0, fmt.Errorf("its L5K data is not the 12 elements of an FBD_TIMER")
	}
	packed := text[root.kids[2].start:root.kids[2].end]
	if v, err := strconv.ParseInt(packed, 10, 32); err != nil || v != pre {
		return 0, fmt.Errorf("its PRE is %d in its Decorated data and %s in its L5K form", pre, packed)
	}
	return pre, nil
}

// l5kText is the L5K form in a tag's <Data> elements.
func l5kText(data string) (string, bool) {
	m := reL5KData.FindStringSubmatch(data)
	if m == nil || strings.Count(data, `Format="L5K"`) != 1 {
		return "", false
	}
	return m[2], true
}

// decMember is one top-level member of a Decorated structure.
type decMember struct {
	Name     string `xml:"Name,attr"`
	DataType string `xml:"DataType,attr"`
	Radix    string `xml:"Radix,attr"`
	Value    string `xml:"Value,attr"`
}

// decoratedMembers are the scalar members of the Decorated structure in a
// tag's <Data> elements, by folded name; an error for anything else (a
// nested structure or array member, a repeated name).
func decoratedMembers(data string) (map[string]decMember, error) {
	type structure struct {
		Members []decMember `xml:"DataValueMember"`
		Nested  []struct{}  `xml:"StructureMember"`
		Arrays  []struct{}  `xml:"ArrayMember"`
	}
	type dataEl struct {
		Format    string     `xml:"Format,attr"`
		Structure *structure `xml:"Structure"`
	}
	type doc struct {
		Data []dataEl `xml:"Data"`
	}
	var d doc
	if err := xml.Unmarshal([]byte("<d>"+data+"</d>"), &d); err != nil {
		return nil, fmt.Errorf("its data does not read: %v", err)
	}
	var st *structure
	for _, el := range d.Data {
		if el.Format == "Decorated" {
			if st != nil || el.Structure == nil {
				return nil, fmt.Errorf("its data has no single Decorated structure")
			}
			st = el.Structure
		}
	}
	if st == nil {
		return nil, fmt.Errorf("its data has no Decorated form")
	}
	if len(st.Nested) > 0 || len(st.Arrays) > 0 {
		return nil, fmt.Errorf("its Decorated data holds a structure or array member")
	}
	out := map[string]decMember{}
	for _, m := range st.Members {
		k := strings.ToLower(m.Name)
		if _, dup := out[k]; dup {
			return nil, fmt.Errorf("its Decorated data states %s twice", m.Name)
		}
		out[k] = m
	}
	return out, nil
}

// sameScalar says a packed L5K value and a Decorated member are the same
// value of type typ. A spelling it cannot read is not the same.
func sameScalar(typ, packed string, d decMember) bool {
	if !strings.EqualFold(d.DataType, typ) {
		return false
	}
	switch typ {
	case "REAL", "LREAL":
		bits := 64
		if typ == "REAL" {
			bits = 32
		}
		a, err1 := strconv.ParseFloat(packed, bits)
		b, err2 := strconv.ParseFloat(strings.ReplaceAll(d.Value, "_", ""), bits)
		if err1 != nil || err2 != nil || math.IsNaN(a) || math.IsNaN(b) {
			return false
		}
		if bits == 32 {
			return float32(a) == float32(b)
		}
		return a == b
	}
	widths := map[string]int{"BOOL": 1, "SINT": 8, "INT": 16, "DINT": 32, "LINT": 64, "USINT": 8, "UINT": 16, "UDINT": 32, "ULINT": 64}
	w, ok := widths[typ]
	if !ok {
		return false
	}
	a, err := strconv.ParseInt(packed, 10, 64)
	if err != nil {
		return false
	}
	b, ok := intOf(d.Value, d.Radix, w, !strings.HasPrefix(typ, "U") && typ != "BOOL")
	return ok && a == b
}

// intOf reads a Decorated integer of w bits, in its radix, as the value
// the L5K form spells: signed, 16#FFFF_FFFF is -1 for a DINT. ASCII and
// any other spelling do not read.
func intOf(v, radix string, w int, signed bool) (int64, bool) {
	v = strings.ReplaceAll(strings.TrimSpace(v), "_", "")
	base := 10
	for _, p := range []struct {
		prefix string
		base   int
	}{{"16#", 16}, {"8#", 8}, {"2#", 2}} {
		if strings.HasPrefix(v, p.prefix) {
			v, base = strings.TrimPrefix(v, p.prefix), p.base
		}
	}
	if base == 10 {
		if radix != "" && !strings.EqualFold(radix, "Decimal") {
			return 0, false
		}
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || (w < 64 && (n < -(1<<(w-1)) || n >= 1<<w)) {
			return 0, false
		}
		return n, true
	}
	u, err := strconv.ParseUint(v, base, w)
	if err != nil {
		return 0, false
	}
	if signed && w < 64 && u >= 1<<(w-1) {
		return int64(u) - 1<<w, true
	}
	return int64(u), true
}

// ReadsAlike says data, a tag's <Data> elements laid out as up (the
// upload's definition), gives every member the same value read as l (the
// definition a write sends): the same names and types, and each member's
// value where l puts it is the value where up puts it. Two definitions
// that declare the same members in another order still read a given
// instance alike when the members they move hold equal values.
func (l *AOILayout) ReadsAlike(up *AOILayout, data string) bool {
	if l == nil || up == nil || l.count != up.count || len(l.slots) != len(up.slots) {
		return false
	}
	text, ok := l5kText(data)
	if !ok {
		return false
	}
	root, ok := parseL5K(text)
	if !ok || !root.list || len(root.kids) != l.count || root.kids[0].list {
		return false
	}
	host, err := strconv.ParseInt(text[root.kids[0].start:root.kids[0].end], 10, 64)
	if err != nil || host < math.MinInt32 || host > math.MaxUint32 || l.strayBits(host) || up.strayBits(host) {
		return false
	}
	value := func(s aoiSlot) string {
		if s.bit >= 0 {
			return strconv.FormatInt(int64(uint32(host)>>s.bit&1), 10)
		}
		n := root.kids[s.slot]
		return strings.Join(strings.Fields(text[n.start:n.end]), "")
	}
	at := map[string]aoiSlot{}
	for _, s := range up.slots {
		at[strings.ToLower(s.name)] = s
	}
	for _, s := range l.slots {
		u, ok := at[strings.ToLower(s.name)]
		if !ok || !strings.EqualFold(s.typ, u.typ) || s.param != u.param || (s.bit >= 0) != (u.bit >= 0) || value(s) != value(u) {
			return false
		}
	}
	return true
}

// strayBits says host sets a bit above the BOOLs l lays out: then l is not
// the layout of the instance (a second host, another bit order).
func (l *AOILayout) strayBits(host int64) bool {
	return l.bools < 32 && uint32(host)>>l.bools != 0
}

// MemberOrder is a's parameters and locals as it declares them, in order,
// one line each (parameter or local, name, type, dimensions, usage), with
// no model of the packed layout: two definitions with the same member order
// read any instance's data alike.
func MemberOrder(a *l5x.AddOnInstruction) string {
	var b strings.Builder
	for _, p := range a.Parameters {
		fmt.Fprintf(&b, "parameter %s %s [%d] %s %s\n", strings.ToLower(p.Name), strings.ToUpper(p.DataType), p.Dimension, strings.ToLower(p.Usage), strings.ToLower(p.TagType))
	}
	for _, t := range a.LocalTags {
		fmt.Fprintf(&b, "local %s %s [%s]\n", strings.ToLower(t.Name), strings.ToUpper(t.DataType), t.Dimensions)
	}
	return b.String()
}
