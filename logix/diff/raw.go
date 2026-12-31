package diff

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// The raw backstop. lang/l5x models only part of an export; whatever it
// does not read, the structured comparison cannot see, and a real
// difference there would read SAME. So every item also gets a canonical
// form of its XML (attributes sorted, whitespace collapsed, volatile export
// stamps pinned) and an item whose structured verdict is SAME or
// EQUIVALENT-TEXT but whose canonical XML differs is CHANGED. Fail closed:
// what the comparison does not examine never reads SAME.
//
// Only an explicit allowlist of parts is dropped from the canonical form:
// descriptions and comments (reported by the structured comparison as
// EQUIVALENT-TEXT), and the rung and ST text that the structured comparison
// reads itself.

type xnode struct {
	name  string
	attrs [][2]string
	text  string
	kids  []*xnode
}

func parseTree(src []byte) (*xnode, error) {
	dec := xml.NewDecoder(bytes.NewReader(src))
	dec.Strict = false
	root := &xnode{}
	stack := []*xnode{root}
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		cur := stack[len(stack)-1]
		switch t := tok.(type) {
		case xml.StartElement:
			n := &xnode{name: t.Name.Local}
			for _, a := range t.Attr {
				n.attrs = append(n.attrs, [2]string{a.Name.Local, a.Value})
			}
			sort.Slice(n.attrs, func(i, j int) bool { return n.attrs[i][0] < n.attrs[j][0] })
			cur.kids = append(cur.kids, n)
			stack = append(stack, n)
		case xml.EndElement:
			if len(stack) > 1 {
				stack = stack[:len(stack)-1]
			}
		case xml.CharData:
			cur.text += string(t)
		}
	}
	if len(root.kids) == 0 {
		return nil, fmt.Errorf("no XML element")
	}
	return root.kids[0], nil
}

func (n *xnode) attr(name string) string {
	for _, a := range n.attrs {
		if a[0] == name {
			return a[1]
		}
	}
	return ""
}

func (n *xnode) child(name string) *xnode {
	for _, k := range n.kids {
		if k.name == name {
			return k
		}
	}
	return nil
}

// cosmetic says whether child n of parent is dropped from the canonical
// form. Only the Description or Comment element itself, and only where it
// is the documentation of an item (never a Description nested elsewhere,
// which could be data), is dropped; its text goes to the cosmetic form,
// so a difference is still reported as EQUIVALENT-TEXT.
func cosmetic(parent, n *xnode) bool {
	if parent == nil {
		return false
	}
	switch n.name {
	case "Description":
		return documented[parent.name]
	case "Comment":
		return parent.name == "Rung" || parent.name == "Comments"
	case "Comments":
		return parent.name == "Tag" || parent.name == "LocalTag" || parent.name == "Parameter"
	case "Text":
		return parent.name == "Rung"
	case "Line":
		return parent.name == "STContent"
	case "FBDContent":
		return parent.name == "Routine" // read by the structured FBD comparison
	}
	return false
}

// documented are the elements whose Description child is documentation.
var documented = map[string]bool{
	"Controller": true, "Module": true, "Task": true, "Program": true, "Routine": true,
	"Tag": true, "LocalTag": true, "DataType": true, "Member": true, "Parameter": true,
	"AddOnInstructionDefinition": true, "Rung": true, "Sheet": true,
}

// text collapses whitespace outside single-quoted string data and keeps
// it exactly inside: two spaces in an L5K string are two characters.
func collapseText(s string) string {
	var b strings.Builder
	inStr, space := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inStr {
			b.WriteByte(c)
			if c == '$' && i+1 < len(s) {
				i++
				b.WriteByte(s[i])
			} else if c == '\'' {
				inStr = false
			}
			continue
		}
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' {
			space = true
			continue
		}
		// A space survives only between two word characters ("NOT a").
		if space && b.Len() > 0 && isAlnum(c) && isAlnum(b.String()[b.Len()-1]) {
			b.WriteByte(' ')
		}
		space = false
		if c == '\'' {
			inStr = true
		}
		b.WriteByte(c)
	}
	return b.String()
}

// redundantL5K: a tag's L5K data is dropped from the canonical form only
// when the data beside it provably covers it: one atomic Decorated
// DataValue of the tag's own type (a number, a bool), the same value in
// another spelling, or a string's String form whose text the L5K holds
// with nothing but $00 past LEN (l5kIsString). Any other structure, array
// or string (an Add-On Instruction instance's local members, a STRING
// with a byte past its LEN) has parts only L5K carries, so there it is
// compared exactly, and an L5K one side has and the other has not is
// REFUSED (backstop).
func redundantL5K(parent, k *xnode) bool {
	if k.name != "Data" || k.attr("Format") != "L5K" || (parent.name != "Tag" && parent.name != "LocalTag") {
		return false
	}
	for _, o := range parent.kids {
		if o.name == "Data" && o.attr("Format") == "String" {
			return l5kIsString(k, o)
		}
	}
	for _, o := range parent.kids {
		if o.name == "Data" && o.attr("Format") == "Decorated" {
			if boolBackingL5K(parent, k, o) {
				return true
			}
			dv := o.kids
			return len(dv) == 1 && dv[0].name == "DataValue" && len(dv[0].kids) == 0 &&
				strings.EqualFold(dv[0].attr("DataType"), parent.attr("DataType"))
		}
	}
	return false
}

// l5kStringRe is a string's L5K value: [LEN,'bytes'].
var l5kStringRe = regexp.MustCompile(`^\[\s*(\d+)\s*,\s*'((?:[^'$]|\$[\s\S])*)'\s*\]$`)

// l5kIsString: a string tag's L5K data says no more than its String form
// beside it when it is [LEN,'text'] with the String form's text (so LEN
// is its length) and nothing but $00 past LEN (Studio pads to the type's
// length so). A byte past LEN that is not zero is only in the L5K, so it
// is kept and compared (#1842). The String form's Length is compared with
// the rest of its node.
func l5kIsString(l5k, str *xnode) bool {
	m := l5kStringRe.FindStringSubmatch(strings.TrimSpace(l5k.text))
	if m == nil {
		return false
	}
	n, err := strconv.Atoi(m[1])
	text := l5x.DecodeASCII(strings.TrimSpace(str.text))
	bytes := l5x.DecodeASCII("'" + m[2] + "'")
	if err != nil || len(bytes) < n || bytes[:n] != text {
		return false
	}
	return strings.Trim(bytes[n:], "\x00") == ""
}

// boolBackingBits is, for the FBD backing types whose L5K Studio derives from
// the Decorated members, the members in L5K bit order: the first word holds
// the inputs (EnableIn bit 0), the second the outputs (EnableOut bit 0). The
// third element is a constant. Measured on Echo (5580 38.11, 2026-12-13) by
// importing Decorated-only tags with one member set at a time and exporting
// them again. FBD_BOOLEAN_OR was not measured and is not here.
var boolBackingBits = map[string][2][]string{
	"FBD_BOOLEAN_XOR": {{"EnableIn", "In1", "In2"}, {"EnableOut", "Out"}},
	"FBD_BOOLEAN_NOT": {{"EnableIn", "In"}, {"EnableOut", "Out"}},
	"FBD_BOOLEAN_AND": {{"EnableIn", "In1", "In2", "In3", "In4", "In5", "In6", "In7", "In8"}, {"EnableOut", "Out"}},
	"FBD_ONESHOT":     {{"EnableIn", "InputBit"}, {"EnableOut", "OutputBit"}},
}

// boolBackingL5K: the L5K of an FBD boolean backing tag is only its
// Decorated members packed into two words, so when it says exactly what the
// members say it is the same data in another spelling. Anything else (an
// unlisted type, a member missing or not 0/1, an L5K that disagrees) is not
// redundant and is compared as before.
func boolBackingL5K(tag, l5k, dec *xnode) bool {
	bits, ok := boolBackingBits[strings.ToUpper(tag.attr("DataType"))]
	if !ok || len(dec.kids) != 1 || dec.kids[0].name != "Structure" ||
		!strings.EqualFold(dec.kids[0].attr("DataType"), tag.attr("DataType")) {
		return false
	}
	vals := map[string]string{}
	for _, m := range dec.kids[0].kids {
		if m.name != "DataValueMember" || len(m.kids) > 0 || !strings.EqualFold(m.attr("DataType"), "BOOL") {
			return false
		}
		vals[m.attr("Name")] = m.attr("Value")
	}
	if len(vals) != len(bits[0])+len(bits[1]) || len(dec.kids[0].kids) != len(vals) {
		return false
	}
	var words [2]int
	for w := 0; w < 2; w++ {
		for i, name := range bits[w] {
			switch vals[name] {
			case "1":
				words[w] |= 1 << i
			case "0":
			default:
				return false
			}
		}
	}
	return strings.Join(strings.Fields(l5k.text), "") == fmt.Sprintf("[%d,%d,5.60519386e-045]", words[0], words[1])
}

// dropPackedDefaults: the L5K default of an Add-On Instruction's local that
// is itself an instance, when it says exactly what the Decorated default
// beside it says (the packed layout's own check, AOILayout.params), is the
// same data in another spelling; the writer sends the Decorated form alone
// (#2187). Kept, and so compared: a block with local tags of its own (the
// Decorated form does not state their values), an array local, and anything
// the check does not bear out.
func dropPackedDefaults(ctrl *xnode, src []byte, more []*l5x.AddOnInstruction) error {
	defs := ctrl.child("AddOnInstructionDefinitions")
	if defs == nil {
		return nil
	}
	f, err := l5x.Parse(src)
	if err != nil {
		return err
	}
	blocks := map[string]*l5x.AddOnInstruction{}
	for _, a := range append(slices.Clone(more), f.Controller.AOIs...) {
		blocks[fold(a.Name)] = a // its own last, so it wins
	}
	for _, a := range defs.kids {
		locals := a.child("LocalTags")
		if locals == nil {
			continue
		}
		for _, t := range locals.kids {
			b := blocks[fold(t.attr("DataType"))]
			if b == nil || len(b.LocalTags) > 0 || t.attr("Dimensions") != "" {
				continue
			}
			at, dec := -1, map[string]*xnode{}
			for i, d := range t.kids {
				if d.name == "DefaultData" {
					dec[d.attr("Format")] = d
					if d.attr("Format") == "L5K" {
						at = i
					}
				}
			}
			if at >= 0 && dec["Decorated"] != nil && packedSays(b, dec["L5K"].text, dec["Decorated"]) {
				t.kids = slices.Delete(t.kids, at, at+1)
			}
		}
	}
	return nil
}

// packedSays says text, the L5K form of an instance of b, holds what dec,
// its Decorated form, states. EnableIn and EnableOut are scan status, masked
// in the Decorated form (maskAOIEnable), so their bits are not compared.
func packedSays(b *l5x.AddOnInstruction, text string, dec *xnode) bool {
	l, err := PositionsOf(b)
	if err != nil || len(dec.kids) != 1 || dec.kids[0].name != "Structure" {
		return false
	}
	text = strings.TrimSpace(text)
	root, ok := parseL5K(text)
	if !ok || !root.list || len(root.kids) != l.count || root.kids[0].list {
		return false
	}
	host, err := strconv.ParseInt(text[root.kids[0].start:root.kids[0].end], 10, 64)
	if err != nil {
		return false
	}
	members := map[string]decMember{}
	for _, m := range dec.kids[0].kids {
		k := strings.ToLower(m.attr("Name"))
		if _, dup := members[k]; dup || m.name != "DataValueMember" || len(m.kids) > 0 {
			return false
		}
		members[k] = decMember{Name: m.attr("Name"), DataType: m.attr("DataType"), Radix: m.attr("Radix"), Value: m.attr("Value")}
	}
	for _, s := range l.slots {
		k := strings.ToLower(s.name)
		if m, ok := members[k]; ok && s.bit >= 0 && (k == "enablein" || k == "enableout") {
			m.Value = strconv.FormatInt(host>>s.bit&1, 10)
			members[k] = m
		}
	}
	_, err = l.params(text, root, members)
	return err == nil
}

// keptL5K says whether a tag-like node keeps L5K data in its canonical form.
func keptL5K(n *xnode) bool {
	if n.name != "Tag" && n.name != "LocalTag" {
		return false
	}
	for _, k := range n.kids {
		if k.name == "Data" && k.attr("Format") == "L5K" && !redundantL5K(n, k) {
			return true
		}
	}
	return false
}

// subtreeText is all the text under n, for the cosmetic form.
func subtreeText(n *xnode) string {
	t := strings.Join(strings.Fields(n.text), " ")
	for _, a := range n.attrs {
		t += " " + a[0] + "=" + a[1]
	}
	for _, k := range n.kids {
		t += " " + subtreeText(k)
	}
	return strings.TrimSpace(t)
}

// canon is the canonical text of n, one element per line, minus the
// children named in skip and the cosmetic parts, and the cosmetic parts
// themselves as a second string. root's own Name is left out (the item is
// keyed by it).
//
// off are the attributes and elements of studioOff: in the first string as
// they stand, left out of bare.
func canon(n *xnode, skip map[string]bool) (full, bare, cosmetics string, off []string) {
	var b, bb, cos strings.Builder
	both := func(s string) {
		b.WriteString(s)
		bb.WriteString(s)
	}
	var walk func(parent, n *xnode, depth int, root bool)
	walk = func(parent, n *xnode, depth int, root bool) {
		both(strings.Repeat(" ", depth) + "<" + n.name)
		for _, a := range n.attrs {
			if a[0] == "Radix" && (n.name == "Tag" || n.name == "LocalTag" || n.name == "Member") {
				continue // the structured pass compares it (an unstated radix is the type's default)
			}
			if (root && a[0] == "Name") || a[0] == "Use" { // Use: Context/Target, a property of the export
				continue
			}
			if n.name == "Parameter" && (a[0] == "Required" || a[0] == "Visible") && a[1] == "false" && systemParam(n) {
				continue // Logix writes false on EnableIn and EnableOut (the SDK ignores both, and the writer does not send them); any other value is a difference
			}
			if root && n.name == "Controller" && a[0] == "DataExchangeId" {
				continue // judged on its own (ctrlIDKey)
			}
			s := fmt.Sprintf(" %s=%q", a[0], a[1])
			if root && n.name == "Tag" && a[0] == "DataExchangeId" && n.attr("TagType") == "Alias" {
				b.WriteString(s) // judged on its own (rawItems.id)
				continue
			}
			if v, ok := studioOff[n.name+" "+a[0]]; ok && v == a[1] {
				b.WriteString(s)
				off = append(off, strings.TrimSpace(s))
				continue
			}
			both(s)
		}
		both(">")
		t := collapseText(strings.TrimSpace(n.text))
		if n.name == "Data" && n.attr("Format") == "String" {
			// The text, not its spelling: $0D and $R are one.
			t = strconv.Quote(l5x.DecodeASCII(strings.TrimSpace(n.text)))
		}
		if t != "" {
			both(" " + t)
		}
		both("\n")
		for _, k := range n.kids {
			if root && skip[k.name] {
				continue
			}
			if redundantL5K(n, k) || root && derivedDependencies(n, k) {
				continue
			}
			if emptyStringData(k) || zeroScalarData(n, k) {
				continue
			}
			if cosmetic(n, k) {
				if k.name == "Description" || k.name == "Comment" || k.name == "Comments" {
					cos.WriteString(k.name + ": " + subtreeText(k) + "\n")
				}
				continue
			}
			if n.name == "Controller" && opcUaOff(k) {
				b.WriteString(strings.Repeat(" ", depth+1) + "<OpcUaInfo>\n")
				off = append(off, "an empty OpcUaInfo")
				continue
			}
			walk(n, k, depth+1, false)
		}
	}
	walk(nil, n, 0, true)
	return b.String(), bb.String(), cos.String(), off
}

// derivedDependencies: the <Dependencies> of a data type or an Add-On
// Instruction, when it says no more than the definition beside it: every
// entry names a type one of the definition's own members, parameters or
// local tags is of (an instruction it calls is the type of a local tag or
// parameter too). Logix makes the list itself: a document imported without
// one comes back with it (measured on a 5580, 38.11, 2026-12-16), and the
// writer sends none. An entry the definition does not account for, an
// attribute or a kind not known here, or a definition with encoded parts
// leaves the element in the comparison.
func derivedDependencies(def, deps *xnode) bool {
	if deps.name != "Dependencies" || (def.name != "DataType" && def.name != "AddOnInstructionDefinition") ||
		len(deps.attrs) > 0 || strings.TrimSpace(deps.text) != "" {
		return false
	}
	types, encoded := map[string]bool{}, false
	var walk func(n *xnode)
	walk = func(n *xnode) {
		switch n.name {
		case "Member", "Parameter", "LocalTag":
			types[fold(n.attr("DataType"))] = true
		case "EncodedData":
			encoded = true
		}
		for _, k := range n.kids {
			walk(k)
		}
	}
	walk(def)
	if encoded {
		return false
	}
	for _, d := range deps.kids {
		kind, name := d.attr("Type"), d.attr("Name")
		if d.name != "Dependency" || len(d.attrs) != 2 || len(d.kids) > 0 || strings.TrimSpace(d.text) != "" ||
			(kind != "DataType" && kind != "AddOnInstructionDefinition") || name == "" || !types[fold(name)] {
			return false
		}
	}
	return true
}

// studioOff are attributes newer versions of Logix Designer write into every
// export at the value that means off, whether or not the project it imported
// had them (measured on a 5580, 38.11, 2026-12-16). The writer sends none,
// so an item that differs in their presence alone is the same item. Any
// other value is a difference.
var studioOff = map[string]string{
	"Tag OpcUaAccess":                        "None",
	"Task SynchronizeRedundancyDataDisabled": "false",
}

// opcUaOff is the controller's OpcUaInfo with OPC UA on for no port: what an
// export has for a project without the element (studioOff).
func opcUaOff(n *xnode) bool {
	if n.name != "OpcUaInfo" || len(n.kids) > 0 || strings.TrimSpace(n.text) != "" {
		return false
	}
	for _, a := range n.attrs {
		if a[0] != "EnabledPorts" || a[1] != "" {
			return false
		}
	}
	return true
}

// radixes are the display radixes under n that canon leaves to the
// structured comparison, in order.
func radixes(n *xnode) string {
	var b strings.Builder
	var walk func(n *xnode)
	walk = func(n *xnode) {
		if n.name == "Tag" || n.name == "LocalTag" || n.name == "Member" {
			fmt.Fprintf(&b, "%q ", n.attr("Radix"))
		}
		for _, k := range n.kids {
			walk(k)
		}
	}
	walk(n)
	return b.String()
}

// held names what n's lists hold, in no order: each part is an item of its
// own, but only n's fingerprint can say that one is new.
func held(n *xnode, lists ...string) string {
	var out []string
	for _, name := range lists {
		if l := n.child(name); l != nil {
			for _, k := range l.kids {
				out = append(out, name+"/"+fold(k.attr("Name")))
			}
		}
	}
	slices.Sort(out)
	return strings.Join(out, "\n")
}

// systemParam is an Add-On Instruction's EnableIn or EnableOut: the two
// parameters Logix gives every definition itself.
func systemParam(n *xnode) bool {
	name := n.attr("Name")
	return strings.EqualFold(name, "EnableIn") && n.attr("Usage") == "Input" ||
		strings.EqualFold(name, "EnableOut") && n.attr("Usage") == "Output"
}

// emptyStringData is a STRING tag's data when the string is empty: the
// writer sends such a tag without data (#1842), which Logix reads as empty,
// so the two are one.
func emptyStringData(n *xnode) bool {
	if n.name != "Data" || len(n.kids) > 0 || collapseText(strings.TrimSpace(n.text)) != "''" {
		return false
	}
	for _, a := range n.attrs {
		if a[0] == "Format" && a[1] == "String" {
			return true
		}
	}
	return false
}

// rawItems is what an export holds, item by item.
type rawItems struct {
	canon map[string]string   // "kind name" (folded) -> canonical text
	cos   map[string]string   // the same, the documentation text only
	bare  map[string]string   // canon without what studioOff leaves out
	off   map[string][]string // what that is
	id    map[string]string   // an alias tag's DataExchangeId, left out of bare too
	rest  map[string]string   // what else canon leaves out and a fingerprint needs: radixes, the names of an Add-On Instruction's routines and local tags
	l5k   map[string]bool     // tags whose canonical form holds L5K data (not covered by atomic Decorated)
	// refuse lists items the diff cannot judge, with the reason: an
	// online-edit marker, or source-protected code. Items are
	// {kind, name, reason}.
	refuse []Item
	// protected are the source-protected ones among them.
	protected []ProtectedItem
}

// ProtectedItem is an item of an export that is source-protected
// (EncodedData). Clear is a hash of what stands in the clear of it: the
// header (an Add-On Instruction's revision and edit date), a block's
// parameters, its texts. Another one is another item; the same one does not
// say the code is the same. The encoded text is left out, since it says
// nothing: the SDK encodes it anew at every export, so one unchanged
// controller uploaded twice has another text of the same length (measured,
// v38, password protection), and a routine's change shows nowhere else.
// Size is that text's length, white space left out.
type ProtectedItem struct {
	Kind, Name, Clear string
	Size              int
}

// Protected are an export's source-protected items. A comparison speaks for
// the upload's side of them only (a project nautilus writes has none).
func Protected(doc []byte) ([]ProtectedItem, error) {
	raw, err := rawOf(doc)
	if err != nil {
		return nil, err
	}
	return raw.protected, nil
}

// protect refuses n, source-protected code, as the item named.
func (r *rawItems) protect(kind, name string, n *xnode) {
	r.refuse = append(r.refuse, Item{Kind: kind, Name: name, Verdict: Refused,
		Details: []string{"source-protected (EncodedData): its code cannot be read, so nothing is claimed about it"}})
	open := *n
	size := len(strings.Join(strings.Fields(n.text), ""))
	open.text = "" // the encoded text
	full, _, cos, _ := canon(&open, nil)
	sum := sha256.Sum256([]byte(full + "\x00" + cos))
	r.protected = append(r.protected, ProtectedItem{Kind: kind, Name: name, Clear: hex.EncodeToString(sum[:16]), Size: size})
}

// only keeps the items one part of a split render speaks for.
func (r *rawItems) only(part string) *rawItems {
	if part == PartAll {
		return r
	}
	out := newRawItems()
	out.l5k, out.refuse = r.l5k, r.refuse
	for k, v := range r.canon {
		kind, name, _ := strings.Cut(k, " ")
		keep := inProgramPart(kind, name) == (part == PartProgram)
		switch part {
		case PartRoutine:
			keep = kind == "routine"
		case PartSchedule:
			keep = kind == "program" || kind == "task" || kind == "routine"
		case PartDefinitions:
			switch kind {
			case "udt", "udt-member", "aoi", "aoi-param":
				keep = true
			case "tag", "routine":
				keep = strings.HasPrefix(name, "aoi:")
			default:
				keep = false
			}
		}
		if keep {
			out.canon[k] = v
			out.take(r, k)
		}
	}
	return out
}

func newRawItems() *rawItems {
	return &rawItems{canon: map[string]string{}, cos: map[string]string{}, bare: map[string]string{}, off: map[string][]string{}, id: map[string]string{}, rest: map[string]string{}, l5k: map[string]bool{}}
}

// take copies what stands beside an item's canonical form.
func (r *rawItems) take(from *rawItems, k string) {
	r.cos[k], r.bare[k], r.off[k], r.id[k], r.rest[k] = from.cos[k], from.bare[k], from.off[k], from.id[k], from.rest[k]
}

// inProgramPart: programs, their routines and their tags (scoped
// "Program.Tag"; an Add-On Instruction's own are "AOI:Name...").
func inProgramPart(kind, name string) bool {
	switch kind {
	case "program":
		return true
	case "routine", "tag":
		return !strings.HasPrefix(name, "aoi:") && (kind == "routine" || strings.Contains(name, "."))
	}
	return false
}

// reProjectSN is the project serial number, pinned: the writer sends none
// (16#0000_0000), and the controller's is its own.
var reProjectSN = regexp.MustCompile(`(?i)(\sProjectSN=")[^"]*(")`)

// ctrlIDKey holds, in rawItems.canon, the controller's DataExchangeId: not
// part of the controller's canonical form, but judged on its own
// (backstop), since Logix Designer gives a project one when it imports a
// project that has none. An alias tag's is judged so too (rawItems.id); a
// module's is compared as it is, value and all.
const ctrlIDKey = "controller-id -"

// more are Add-On Instruction definitions for a document that names a block
// without defining it (a render's piece): the upload's.
func rawOf(xmlSrc []byte, more ...*l5x.AddOnInstruction) (*rawItems, error) {
	// DataExchangeIds are not pinned: two of them differ when the GUIDs do.
	src := reProjectSN.ReplaceAll(l5x.Normalize(xmlSrc, l5x.NormalizeOptions{}), []byte("${1}"+l5x.Pinned+"${2}"))
	root, err := parseTree(src)
	if err != nil {
		return nil, err
	}
	r := newRawItems()
	handled := map[*xnode]bool{}
	ctrl := root.child("Controller")
	if ctrl == nil {
		return r, nil
	}
	if err := dropPackedDefaults(ctrl, src, more); err != nil {
		return nil, err
	}
	put := func(kind, name string, n *xnode, skip ...string) {
		sk := map[string]bool{}
		for _, s := range skip {
			sk[s] = true
		}
		k := kind + " " + fold(name)
		r.canon[k], r.bare[k], r.cos[k], r.off[k] = canon(n, sk)
		if kind == "tag" && n.attr("TagType") == "Alias" {
			r.id[k] = n.attr("DataExchangeId")
		}
		if kind == "tag" || kind == "udt" {
			r.rest[k] = radixes(n)
		}
		if keptL5K(n) {
			r.l5k[k] = true
		}
	}
	put("controller", ctrl.attr("Name"), ctrl, "Tasks", "Programs", "Tags", "DataTypes", "AddOnInstructionDefinitions", "Modules")
	if id := ctrl.attr("DataExchangeId"); id != "" {
		r.canon[ctrlIDKey] = id
	}
	tags := func(scope string, list *xnode) {
		if list == nil {
			return
		}
		for _, t := range list.kids {
			if t.name == "Tag" || t.name == "LocalTag" {
				put("tag", scopeName(scope, t.attr("Name")), t)
			}
		}
	}
	routines := func(owner string, list *xnode) {
		if list == nil {
			return
		}
		for _, rt := range list.kids {
			name := owner + "/" + rt.attr("Name")
			switch rt.name {
			case "Routine":
				put("routine", name, rt)
				if why := bodyMismatch(rt); why != "" {
					r.refuse = append(r.refuse, Item{Kind: "routine", Name: name, Verdict: Refused, Details: []string{why}})
				}
				if why := editMarker(rt); why != "" {
					r.refuse = append(r.refuse, Item{Kind: "routine", Name: name, Verdict: Refused, Details: []string{why}})
				}
			case "EncodedData":
				handled[rt] = true
				r.protect("routine", name, rt)
			}
		}
	}
	if l := ctrl.child("Tasks"); l != nil {
		for _, t := range l.kids {
			if t.name == "Task" {
				put("task", t.attr("Name"), t)
			}
		}
	}
	if l := ctrl.child("Modules"); l != nil {
		for _, m := range l.kids {
			if m.name == "Module" {
				// Its I/O data is scan state, never compared (moduleconfig.go).
				put("module", m.attr("Name"), scanStateMasked(m, false))
			}
		}
	}
	if l := ctrl.child("DataTypes"); l != nil {
		for _, d := range l.kids {
			if d.name == "DataType" {
				put("udt", d.attr("Name"), d)
			}
		}
	}
	tags("", ctrl.child("Tags"))
	if l := ctrl.child("AddOnInstructionDefinitions"); l != nil {
		for _, a := range l.kids {
			if a.name != "AddOnInstructionDefinition" {
				continue
			}
			put("aoi", a.attr("Name"), a, "Routines", "LocalTags")
			r.rest["aoi "+fold(a.attr("Name"))] = held(a, "Routines", "LocalTags")
			tags("AOI:"+a.attr("Name"), a.child("LocalTags"))
			routines("AOI:"+a.attr("Name"), a.child("Routines"))
		}
	}
	if l := ctrl.child("Programs"); l != nil {
		for _, p := range l.kids {
			switch p.name {
			case "Program":
				put("program", p.attr("Name"), p, "Tags", "Routines")
				tags(p.attr("Name"), p.child("Tags"))
				routines(p.attr("Name"), p.child("Routines"))
			case "EncodedData":
				handled[p] = true
				r.protect("program", p.attr("Name"), p)
			}
		}
	}
	// Source-protected code anywhere else (an AOI, a data type...) is just as
	// unreadable: refuse it as its kind, not skip it.
	kinds := map[string]string{"DataTypes": "udt", "AddOnInstructionDefinitions": "aoi", "Modules": "module",
		"Tasks": "task", "Tags": "tag", "Programs": "program", "Routines": "routine"}
	var walk func(parent, n *xnode)
	walk = func(parent, n *xnode) {
		if n.name == "EncodedData" && parent != nil && !handled[n] {
			kind := kinds[parent.name]
			if kind == "" {
				kind = "encoded"
			}
			r.protect(kind, n.attr("Name"), n)
		}
		for _, k := range n.kids {
			walk(n, k)
		}
	}
	walk(nil, ctrl)
	return r, nil
}

// bodyMismatch says why a routine's declared Type does not match its body
// (Type="ST" with an RLLContent): which is the routine, the name or the
// body, cannot be told, so nothing is claimed about it.
func bodyMismatch(rt *xnode) string {
	want := map[string]string{"RLL": "RLLContent", "ST": "STContent", "FBD": "FBDContent", "SFC": "SFCContent"}[rt.attr("Type")]
	var bodies []string
	for _, k := range rt.kids {
		switch k.name {
		case "RLLContent", "STContent", "FBDContent", "SFCContent":
			bodies = append(bodies, k.name)
		}
	}
	if want == "" {
		return fmt.Sprintf("routine Type %q is not one this comparison knows: nothing is claimed about it", rt.attr("Type"))
	}
	if len(bodies) == 0 {
		return fmt.Sprintf("routine Type %q has no %s body: nothing is claimed about it", rt.attr("Type"), want)
	}
	if len(bodies) > 1 {
		return fmt.Sprintf("routine has %d bodies: the parser keeps one, so nothing is claimed about it", len(bodies))
	}
	for _, b := range bodies {
		if b != want {
			return fmt.Sprintf("routine Type %q does not match its body %s: nothing is claimed about it", rt.attr("Type"), b)
		}
	}
	return ""
}

// editMarker says why a routine is an online-edit in progress: its body
// carries OnlineEditType (pending or test edits next to the original, so
// "the running body" is not what the file says), or a rung is in an edit
// zone. "" when it is a plain routine.
func editMarker(n *xnode) string {
	var why string
	var walk func(*xnode)
	walk = func(n *xnode) {
		if why != "" {
			return
		}
		if v := n.attr("OnlineEditType"); v != "" {
			why = fmt.Sprintf("carries online-edit markers (OnlineEditType=%q): the running body is not the last one in the file, so nothing is claimed about it", v)
			return
		}
		if n.name == "Rung" {
			if t := n.attr("Type"); t != "" && t != "N" {
				why = fmt.Sprintf("has a rung in an online-edit zone (Type=%q): nothing is claimed about it", t)
				return
			}
		}
		for _, k := range n.kids {
			walk(k)
		}
	}
	walk(n)
	return why
}

// backstop raises any item the structured pass found SAME or
// EQUIVALENT-TEXT to CHANGED where the canonical XML differs, and adds the
// upload's refused items.
func (c *cmp) backstop(up, pr *rawItems) {
	for _, r := range up.refuse {
		replaced := false
		for i, it := range c.items {
			if it.Kind == r.Kind && fold(it.Name) == fold(r.Name) {
				c.items[i] = r
				replaced = true
			}
		}
		if !replaced {
			c.items = append(c.items, r)
		}
	}
	if pr == nil {
		return
	}
	for _, r := range pr.refuse {
		for i, it := range c.items {
			if it.Kind == r.Kind && fold(it.Name) == fold(r.Name) && it.Verdict != Refused {
				r.Details = []string{"project side: " + r.Details[0]}
				c.items[i] = r
			}
		}
	}
	// The controller's DataExchangeId: the same GUID on both sides, or a
	// change. One the upload alone has is Logix Designer's own, made when
	// it imported a project that had none: the same project.
	uid, uok := up.canon[ctrlIDKey]
	pid, pok := pr.canon[ctrlIDKey]
	for i, it := range c.items {
		if it.Kind != "controller" || it.Verdict == Refused {
			continue
		}
		switch {
		case uok && pok && uid != pid:
			c.items[i].Verdict = Changed
			c.items[i].Details = append(c.items[i].Details, fmt.Sprintf("DataExchangeId: upload %s, project %s", uid, pid))
		case uok && !pok:
			if it.Verdict == Same {
				c.items[i].Verdict = EquivalentText
			}
			c.items[i].Details = append(c.items[i].Details, "DataExchangeId only in the upload: Logix Designer gives a project one when it imports a project that has none")
		case pok && !uok:
			c.items[i].Verdict = Changed
			c.items[i].Details = append(c.items[i].Details, "DataExchangeId only in the project: "+pid)
		}
	}
	for i, it := range c.items {
		if it.Verdict >= Changed {
			continue
		}
		if it.Kind == "udt-member" || it.Kind == "aoi-param" {
			continue // examined inside its udt / aoi
		}
		key := it.Kind + " " + fold(it.Name)
		u, uok := up.canon[key]
		p, pok := pr.canon[key]
		if !uok || !pok {
			// A kind the raw pass forgot would otherwise fail open.
			c.items[i].Verdict = Changed
			c.items[i].Details = append(c.items[i].Details, "not examined: no canonical form for it on one side, so it cannot be called the same")
			continue
		}
		if up.l5k[key] != pr.l5k[key] {
			c.items[i].Verdict = Refused
			c.items[i].Details = append(c.items[i].Details,
				"value only in L5K on one side: the Decorated data does not cover it, so nothing is claimed")
			continue
		}
		// An alias's DataExchangeId is as the controller's: one the upload
		// alone has is the one Logix gave it, any other difference is one.
		uid, pid := up.id[key], pr.id[key]
		if pid != "" && uid != pid {
			c.items[i].Verdict = Changed
			c.items[i].Details = append(c.items[i].Details, fmt.Sprintf("DataExchangeId: upload %q, project %q", uid, pid))
			continue
		}
		if ub, pb := up.bare[key], pr.bare[key]; u != p && ub == pb {
			if it.Verdict == Same {
				c.items[i].Verdict, c.items[i].OnlyOff = EquivalentText, true
			}
			if uid != pid {
				c.items[i].Details = append(c.items[i].Details, "DataExchangeId only in the upload: Logix gives an alias one when it imports it without. A write or download of the whole project gives the alias another one; importing again (naut logix import) records the one it has")
			}
			side, what := "upload", strings.Join(up.off[key], ", ")
			if len(up.off[key]) < len(pr.off[key]) {
				side, what = "project", strings.Join(pr.off[key], ", ")
			}
			if len(up.off[key]) != len(pr.off[key]) {
				c.items[i].Details = append(c.items[i].Details, fmt.Sprintf("only in the %s: %s, which Logix Designer writes into its exports and which is off without it too", side, what))
			}
			u = p
		} else {
			u, p = ub, pb
		}
		if u == p {
			// Same structure: documentation text the structured pass does not
			// read (a task's or module's description) is still reported.
			if uc, pc := up.cos[key], pr.cos[key]; uc != pc && it.Verdict == Same {
				c.items[i].Verdict, c.items[i].OnlyOff = EquivalentText, false
				c.items[i].Details = append(c.items[i].Details,
					fmt.Sprintf("documentation text differs: upload %q, project %q", clip(uc), clip(pc)))
			}
			continue
		}
		c.items[i].Verdict = Changed
		c.items[i].Details = append(c.items[i].Details,
			"differs in parts this comparison does not examine: "+firstDifference(u, p))
	}
}

// firstDifference quotes the first canonical line where two items differ.
func firstDifference(a, b string) string {
	al, bl := strings.Split(a, "\n"), strings.Split(b, "\n")
	for i := 0; i < len(al) || i < len(bl); i++ {
		var x, y string
		if i < len(al) {
			x = strings.TrimSpace(al[i])
		}
		if i < len(bl) {
			y = strings.TrimSpace(bl[i])
		}
		if x != y {
			return fmt.Sprintf("upload %s | project %s", clipN(x, 90), clipN(y, 90))
		}
	}
	return "(no line differs)"
}

func clipN(s string, n int) string {
	if s == "" {
		return "(nothing)"
	}
	if len(s) > n {
		return s[:n-3] + "..."
	}
	return s
}

// zeroScalarData is a scalar tag's Decorated data when its one value is
// zero: the FBD routine partial sends such a tag without data, which Logix
// reads as zero, so the two are one. A value in another radix (16#0, 2#0) is
// not read, and stays compared.
func zeroScalarData(parent, n *xnode) bool {
	if (parent.name != "Tag" && parent.name != "LocalTag") || n.name != "Data" || n.attr("Format") != "Decorated" ||
		len(n.kids) != 1 || n.kids[0].name != "DataValue" || len(n.kids[0].kids) != 0 {
		return false
	}
	dv := n.kids[0]
	if !strings.EqualFold(dv.attr("DataType"), parent.attr("DataType")) {
		return false
	}
	switch strings.ToUpper(parent.attr("DataType")) {
	case "BOOL", "SINT", "INT", "DINT", "REAL":
	default:
		return false
	}
	if f, err := strconv.ParseFloat(strings.TrimSpace(dv.attr("Value")), 64); err == nil {
		return f == 0 && !math.Signbit(f)
	}
	return false
}
