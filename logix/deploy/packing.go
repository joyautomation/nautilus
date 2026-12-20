package deploy

import (
	"encoding/xml"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// A kept value whose data type is packed otherwise on the two sides.
//
// An export carries a structure's value twice: packed (the L5K form, one
// element per stored member, a BOOL being a bit of a hidden host) and by
// name (the Decorated form). The import applies the packed one first and
// the named one over it. So two types with the same members, which typeSig
// calls the same, can still disagree about the packed data: a bit moved to
// another number, or the type was packed anew in Studio. A host more or
// less makes the import fail; a moved bit puts a value on the wrong one,
// and where only the packed form has it (an Add-On Instruction's locals)
// nothing corrects that.
//
// Such a tag is sent by name alone. That text is exact for what it names
// (measured with the SDK, v38: REAL and LREAL bit for bit, NaN and infinity
// included, the 64-bit integers, every radix, strings, ExternalAccess
// None). byName says what it leaves out, and what Studio does not read
// back; those tags take the project's value instead.

// packing is how a data type's own members lie in the packed data: each in
// order, a bit by its host's place and its number. A hidden host's name is
// Studio's own and not part of it.
func packing(d *l5x.DataType) string {
	at := map[string]int{}
	for i, m := range d.Members {
		at[strings.ToLower(m.Name)] = i
	}
	hosts := hostsOf(d)
	var parts []string
	for _, m := range d.Members {
		name := strings.ToLower(m.Name)
		if hosts[name] { // typeSig has compared a visible one's name
			name = "host"
		}
		p := fmt.Sprintf("%s:%s[%d]", name, strings.ToLower(m.DataType), m.Dimension)
		if m.Target != "" {
			host, ok := at[strings.ToLower(m.Target)]
			if !ok {
				host = -1
			}
			p = fmt.Sprintf("%s@%d.%d", name, host, m.BitNumber)
		}
		parts = append(parts, p)
	}
	return strings.Join(parts, ",")
}

// hostsOf are the members of d that hold bits of it, by folded name.
func hostsOf(d *l5x.DataType) map[string]bool {
	out := map[string]bool{}
	for _, m := range d.Members {
		if m.Target != "" {
			out[strings.ToLower(m.Target)] = true
		}
	}
	return out
}

func dataTypeOf(f *l5x.File, name string) *l5x.DataType {
	if f == nil || f.Controller == nil {
		return nil
	}
	for _, d := range f.Controller.DataTypes {
		if strings.EqualFold(d.Name, name) {
			return d
		}
	}
	return nil
}

// storedIn is what a value of type name stores, each part's type by its
// folded name: a data type's members, and an Add-On Instruction's parameters
// and locals, but for an InOut, which is a reference and no data of it. Of a
// source-protected one it is every type its clear part names, which says
// neither where nor whether it is stored.
func storedIn(f *l5x.File, name string) map[string]string {
	out := map[string]string{}
	if d := dataTypeOf(f, name); d != nil {
		for _, m := range d.Members {
			out[strings.ToLower(m.Name)] = m.DataType
		}
	} else if a := aoiOf(f, name); a != nil {
		for _, p := range a.Parameters {
			if !strings.EqualFold(p.Usage, "InOut") {
				out[strings.ToLower(p.Name)] = p.DataType
			}
		}
		for _, t := range a.LocalTags {
			out[strings.ToLower(t.Name)] = t.DataType
		}
	} else if e := encodedOf(f, name); e != nil {
		for _, u := range e.Uses {
			out["uses "+strings.ToLower(u)] = u
		}
	}
	return out
}

// storedTypes calls visit for typ and every type stored inside it, once each.
func storedTypes(f *l5x.File, typ string, visit func(name string)) {
	seen := map[string]bool{}
	var walk func(string)
	walk = func(name string) {
		if seen[strings.ToLower(name)] {
			return
		}
		seen[strings.ToLower(name)] = true
		visit(name)
		in := storedIn(f, name)
		for _, k := range sortedNames(in) {
			walk(in[k])
		}
	}
	walk(typ)
}

// encodedOf is the source-protected Add-On Instruction named name in f.
func encodedOf(f *l5x.File, name string) *l5x.EncodedAOI {
	if f == nil || f.Controller == nil {
		return nil
	}
	for _, e := range f.Controller.EncodedAOIs {
		if strings.EqualFold(e.Name, name) {
			return e
		}
	}
	return nil
}

// protectedParams is an instance of a source-protected block by name: its
// parameters, which its definition states in the clear, without the packed
// form that holds its locals. lost is why it cannot go that way: the
// definition states none, or the data has others than it states, or one of
// another type. The block may be another revision on the controller, which
// nothing else shows, and Studio takes no data by name that does not match the
// type member for member. EnableIn and EnableOut, which every block has, say
// nothing of its revision, stated or not.
func protectedParams(e *l5x.EncodedAOI, data []dataElem) (out []byte, lost string) {
	const short = "the controller's export does not show every parameter of it"
	var want []topMember
	dec := xml.NewDecoder(strings.NewReader(e.XML))
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, short
		}
		if se, isStart := tok.(xml.StartElement); isStart && se.Name.Local == "Parameter" && !strings.EqualFold(attrOf(se, "Usage"), "InOut") {
			want = append(want, topMember{attrOf(se, "Name"), attrOf(se, "DataType")})
		}
	}
	if len(want) == 0 {
		return nil, short
	}
	var named []dataElem
	for _, d := range data {
		if d.format != "Decorated" {
			continue
		}
		has, err := topMembers(d.raw)
		if err != nil {
			return nil, short
		}
		in := func(l []topMember, name string) int {
			return slices.IndexFunc(l, func(m topMember) bool { return strings.EqualFold(m.name, name) })
		}
		for _, n := range want {
			switch i := in(has, n.name); {
			case i < 0:
				return nil, short
			case n.typ != "" && has[i].typ != "" && !strings.EqualFold(n.typ, has[i].typ):
				return nil, fmt.Sprintf("the controller's export has %s in it as %s, which is %s in the project's block", has[i].name, has[i].typ, n.typ)
			}
		}
		for _, h := range has {
			if !strings.EqualFold(h.name, "EnableIn") && !strings.EqualFold(h.name, "EnableOut") && in(want, h.name) < 0 {
				return nil, "the controller's export has " + h.name + " in it, which is no parameter of the project's block"
			}
		}
		named = append(named, d)
	}
	if len(named) == 0 {
		return nil, short
	}
	return joinData(named), ""
}

// storedPairs calls visit for typ and every type stored inside it, with its
// name on the controller and in the project, once each pair, a type before
// what it holds. The two sides have the same members (typeSig), which is why
// they are walked together: a member's or a local's type can have another name
// on each.
func storedPairs(have, project *l5x.File, typ string, visit func(ht, pt string)) {
	seen := map[[2]string]bool{}
	var walk func(ht, pt string)
	walk = func(ht, pt string) {
		pair := [2]string{strings.ToLower(ht), strings.ToLower(pt)}
		if seen[pair] {
			return
		}
		seen[pair] = true
		visit(ht, pt)
		h, p := storedIn(have, ht), storedIn(project, pt)
		for _, name := range sortedNames(p) {
			if t, ok := h[name]; ok {
				walk(t, p[name])
			}
		}
	}
	walk(typ, typ)
}

// repacked names the data types stored in a tag of type typ that the
// controller and the project pack otherwise: "Panel".
func repacked(have, project *l5x.File, typ string) []string {
	var out []string
	storedPairs(have, project, typ, func(ht, pt string) {
		if hd, pd := dataTypeOf(have, ht), dataTypeOf(project, pt); hd != nil && pd != nil && packing(hd) != packing(pd) && !slices.Contains(out, pd.Name) {
			out = append(out, pd.Name)
		}
	})
	slices.Sort(out)
	return out
}

// repackedTypes names the data types both sides have, with the same members,
// that the download packs otherwise than the controller does.
func repackedTypes(have, project *l5x.File) []string {
	if project == nil || project.Controller == nil {
		return nil
	}
	var out []string
	for _, d := range project.Controller.DataTypes {
		if h := dataTypeOf(have, d.Name); h != nil && packing(h) != packing(d) && typeSig(have, d.Name, nil) == typeSig(project, d.Name, nil) {
			out = append(out, d.Name)
		}
	}
	slices.Sort(out)
	return out
}

func packedOtherwise(types []string) string {
	if len(types) == 1 {
		return types[0] + " is packed otherwise than on the controller"
	}
	return strings.Join(types, ", ") + " are packed otherwise than on the controller"
}

// textTypes are the types Logix has of its own whose text is measured to be
// whole. A TIMER's, COUNTER's and CONTROL's is but for the bits of the
// status word that have no name.
var textTypes = map[string]bool{
	"bool": true, "bit": true, "sint": true, "int": true, "dint": true, "lint": true,
	"usint": true, "uint": true, "udint": true, "ulint": true, "real": true, "lreal": true,
	"string": true, "timer": true, "counter": true, "control": true, "pid": true,
}

// byName is a structure's data without its packed form. why is the reason
// it cannot go that way, when the text does not carry the whole value or
// Studio would not read it back; left is what it leaves out that no member
// names.
func byName(have, project *l5x.File, typ string, data []dataElem) (out []byte, left []string, why string) {
	unnamed := false
	for _, f := range []*l5x.File{have, project} {
		storedTypes(f, typ, func(name string) {
			switch d := dataTypeOf(f, name); {
			case why != "":
			case d != nil:
				hosts := hostsOf(d)
				for _, m := range d.Members {
					switch host := hosts[strings.ToLower(m.Name)]; {
					case why != "" || m.Hidden == host:
					case host:
						why = fmt.Sprintf("%s.%s holds bits and is a member of its own", d.Name, m.Name)
					case f == have:
						why = fmt.Sprintf("%s.%s is hidden, so the controller's export has it in the packed data alone", d.Name, m.Name)
					default:
						// Whether Logix takes data by name that lacks one is
						// not measured.
						why = fmt.Sprintf("the project's %s has the hidden member %s, which the controller's has not", d.Name, m.Name)
					}
				}
			case aoiOf(f, name) != nil:
				why = fmt.Sprintf("the controller's export has the locals of the %s in it in the packed data alone", name)
			case !textTypes[strings.ToLower(name)]:
				why = fmt.Sprintf("it holds %s data, which is not known to be whole by name", name)
			}
			switch strings.ToLower(name) {
			case "timer", "counter", "control":
				unnamed = true
			}
		})
	}
	if why != "" {
		return nil, nil, why
	}
	var named []dataElem
	for _, d := range data {
		if d.format == "Decorated" {
			named = append(named, d)
		}
	}
	if len(named) == 0 {
		return nil, nil, "the controller's export has it in the packed data alone"
	}
	out = joinData(named)
	if why := unreadable(out); why != "" {
		return nil, nil, why
	}
	if cutText(data) {
		left = append(left, "the characters past a string's length")
	}
	if unnamed {
		left = append(left, "the status bits of a timer, counter or control that have no name")
	}
	return out, left, ""
}

var (
	// A value that is a message, not a value: `&lt;Date/Time value is out
	// of range>`, which the SDK writes for a date it cannot spell.
	noValue = regexp.MustCompile(`\bValue="(?:&lt;|<)`)
	// "]]>" in a string's text, which the export spells as two CDATA
	// sections. Studio reads only a text that is one.
	splitText = regexp.MustCompile(`\]\]><!\[CDATA\[`)
)

// unreadable is why Studio would not read a Decorated form back that it
// wrote itself, "" when it does. It then drops the whole tag's data with a
// warning, and the packed form is not there to stand in.
func unreadable(decorated []byte) string {
	switch {
	case noValue.Match(decorated):
		return "it holds a date out of range, which the controller's export does not spell"
	case splitText.Match(decorated):
		return `a string in it holds "]]>", which Studio does not read back`
	}
	return ""
}

var (
	packedText = regexp.MustCompile(`'(?:[^'$]|\$.)*'`)
	namedText  = regexp.MustCompile(`(?s)<DataValueMember Name="DATA"[^>]*Radix="ASCII"[^>]*>\s*<!\[CDATA\[(.*?)\]\]>`)
)

// cutText reports whether a string of the packed form has characters past
// its length: the Decorated form ends there.
func cutText(data []dataElem) bool {
	trim := func(s string) string {
		s = strings.NewReplacer("\r", "", "\n", "", "\t", "").Replace(s)
		s = strings.TrimSuffix(strings.TrimPrefix(s, "'"), "'")
		for strings.HasSuffix(s, "$00") {
			s = strings.TrimSuffix(s, "$00")
		}
		return s
	}
	var packed, named []string
	for _, d := range data {
		switch d.format {
		case "L5K":
			for _, s := range packedText.FindAllString(string(d.raw), -1) {
				packed = append(packed, trim(s))
			}
		case "Decorated":
			for _, m := range namedText.FindAllStringSubmatch(string(d.raw), -1) {
				named = append(named, trim(m[1]))
			}
		}
	}
	return len(packed) > 0 && !slices.Equal(packed, named)
}
