package scl

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"strconv"
	"strings"
)

// node is one element of the export.
type node struct {
	name  string
	space string
	attrs map[string]string
	kids  []*node
	text  string
	buf   []byte // text until the element ends
}

// The namespaces of the schema versions the reader was written against
// (TIA V21). Another version may hold what this one cannot.
const (
	nsInterface = "http://www.siemens.com/automation/Openness/SW/Interface/v5"
	nsCode      = "http://www.siemens.com/automation/Openness/SW/NetworkSource/StructuredText/v4"
)

// rule says what an element may hold. TIA's export of every writer golden
// was the source of the table; an element or attribute outside it is not read.
type rule struct {
	attrs, kids string
	text        bool
}

// schema is looked up as parent/name first, then as name. The names the
// block's own AttributeList may hold are in blockAttrs.
var schema = map[string]rule{
	"Section": {attrs: "Name", kids: "Member"},
	"Member": {attrs: "Name Datatype Version Remanence Accessibility Informative",
		kids: "AttributeList Comment StartValue Subelement Sections Member"},
	"Member/AttributeList": {kids: "BooleanAttribute"},
	"Member/Comment":       {kids: "MultiLanguageText"},
	"MultiLanguageText":    {attrs: "Lang", text: true},
	"Sections":             {kids: "Section"},
	"StartValue":           {text: true},
	"Subelement":           {attrs: "Path", kids: "StartValue"},
	"BooleanAttribute":     {attrs: "Name SystemDefined UId", text: true},

	"StructuredText":    {kids: "Access Token Blank NewLine LineComment"},
	"Access":            {attrs: "Scope UId", kids: "Symbol Constant Instruction CallInfo"},
	"Symbol":            {attrs: "UId", kids: "Component Token Blank"},
	"Component":         {attrs: "Name UId", kids: "BooleanAttribute Token Access Blank NewLine LineComment"},
	"Constant":          {attrs: "Name UId", kids: "ConstantValue"},
	"ConstantValue":     {attrs: "UId", text: true},
	"Instruction":       {attrs: "Name UId", kids: "Token Parameter NamelessParameter TemplateValue Blank NewLine LineComment"},
	"TemplateValue":     {attrs: "Name Type UId", text: true},
	"CallInfo":          {attrs: "BlockType Name UId", kids: "Instance Token Parameter NamelessParameter Blank NewLine LineComment"},
	"Instance":          {attrs: "Scope UId", kids: "Component Token"},
	"Parameter":         {attrs: "Name UId", kids: "BooleanAttribute Token Access Blank NewLine LineComment"},
	"NamelessParameter": {attrs: "UId", kids: "Token Access Blank NewLine LineComment"},
	"Token":             {attrs: "Text UId"},
	"Blank":             {attrs: "Num UId"},
	"NewLine":           {attrs: "Num UId"},
	"LineComment":       {attrs: "Inserted NoClosingBracket UId", kids: "Text"},
	"LineComment/Text":  {attrs: "UId", text: true},

	"MultilingualText":     {attrs: "ID CompositionName", kids: "ObjectList"},
	"ObjectList":           {kids: "MultilingualTextItem"},
	"MultilingualTextItem": {attrs: "ID CompositionName", kids: "AttributeList"},
	"AttributeList":        {kids: "Culture Text"},
	"Culture":              {text: true},
	"Text":                 {text: true},
}

func (n *node) lookup(parent string) (rule, bool) {
	if r, ok := schema[parent+"/"+n.name]; ok {
		return r, true
	}
	r, ok := schema[n.name]
	return r, ok
}

// check refuses anything in n that the schema does not name.
func (n *node) check(parent string, line int) {
	r, ok := n.lookup(parent)
	if !ok {
		fail(line, "the export's element %s", n.name)
	}
	for a := range n.attrs {
		if !contains(r.attrs, a) {
			fail(line, "%s %s in the export", n.name, a)
		}
	}
	if !r.text {
		n.noText(line)
	}
	for _, k := range n.kids {
		if !contains(r.kids, k.name) {
			fail(line, "the export's element %s in %s", k.name, n.name)
		}
	}
}

// holds refuses an attribute of n outside attrs, and text.
func (n *node) holds(attrs string) {
	for a := range n.attrs {
		if !contains(attrs, a) {
			fail(0, "%s %s in the export", n.name, a)
		}
	}
	n.noText(0)
}

func (n *node) noText(line int) {
	if t := strings.TrimSpace(n.text); t != "" {
		fail(line, "text in the export's element %s", n.name)
	}
}

// deep checks n and everything below it.
func (n *node) deep(parent, space string) {
	if n.space != space {
		fail(0, "%s of the export schema %q", n.name, n.space)
	}
	n.check(parent, 0)
	for _, k := range n.kids {
		k.deep(n.name, space)
	}
}

func contains(list, name string) bool {
	for _, w := range strings.Fields(list) {
		if w == name {
			return true
		}
	}
	return false
}

func (n *node) all(name string) []*node {
	var out []*node
	for _, k := range n.kids {
		if k.name == name {
			out = append(out, k)
		}
	}
	return out
}

// one is the only child called name, or nil.
func (n *node) one(name string) *node {
	k := n.all(name)
	if len(k) > 1 {
		fail(0, "%d elements %s in %s", len(k), name, n.name)
	}
	if len(k) == 0 {
		return nil
	}
	return k[0]
}

// maxDepth bounds how deep an export may nest.
const maxDepth = 500

func tree(data []byte) *node {
	d := xml.NewDecoder(bytes.NewReader(bytes.TrimPrefix(data, []byte("\ufeff"))))
	top := &node{}
	open := []*node{top}
	for {
		t, err := d.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			fail(0, "the export is not XML: %v", err)
		}
		n := open[len(open)-1]
		switch t := t.(type) {
		case xml.StartElement:
			if len(open) > maxDepth {
				fail(0, "the export nests deeper than %d elements", maxDepth)
			}
			k := &node{name: t.Name.Local, space: t.Name.Space, attrs: map[string]string{}}
			for _, a := range t.Attr {
				if a.Name.Local == "xmlns" || a.Name.Space == "xmlns" {
					continue
				}
				if _, twice := k.attrs[a.Name.Local]; twice || a.Name.Space != "" {
					fail(0, "%s %s in the export", k.name, a.Name.Local)
				}
				k.attrs[a.Name.Local] = a.Value
			}
			n.kids = append(n.kids, k)
			open = append(open, k)
		case xml.EndElement:
			n.text, n.buf = string(n.buf), nil
			open = open[:len(open)-1]
		case xml.CharData:
			n.buf = append(n.buf, t...)
		case xml.Directive:
			fail(0, "a directive in the export")
		}
	}
	if len(top.kids) != 1 || top.kids[0].name != "Document" {
		fail(0, "not a TIA Portal export (no Document)")
	}
	return top.kids[0]
}

var kinds = map[string]Kind{
	"SW.Blocks.FB":         FunctionBlock,
	"SW.Blocks.FC":         Function,
	"SW.Blocks.OB":         Organization,
	"SW.Blocks.GlobalDB":   GlobalDB,
	"SW.Blocks.InstanceDB": InstanceDB,
	"SW.Types.PlcStruct":   DataType,
}

// blockAttrs are the attributes of a block. A value here is the one TIA
// gives a block the writer wrote: any other goes to Block.Attrs. "*" goes to
// Block.Info, and "" is read by name or must be empty.
var blockAttrs = map[string]string{
	"Name": "", "Interface": "", "InstanceOfName": "", "HeaderVersion": "", "ProgrammingLanguage": "",
	"UDABlockProperties": "", "Namespace": "",
	"HeaderAuthor": "", "HeaderFamily": "", "HeaderName": "",
	"Number": "*", "AutoNumber": "*", "CyclicTime": "*", "PhaseOffset": "*", "SecondaryType": "*",
	"InstanceOfType":            "FB",
	"MemoryLayout":              "Optimized",
	"MemoryReserve":             "100",
	"IsIECCheckEnabled":         "false",
	"IsRetainMemResEnabled":     "false",
	"IsOnlyStoredInLoadMemory":  "false",
	"IsWriteProtectedInAS":      "false",
	"IsFailsafeCompliant":       "false",
	"SetENOAutomatically":       "false",
	"UDAEnableTagReadback":      "false",
	"DBAccessibleFromOPCUA":     "true",
	"DBAccessibleFromWebserver": "true",
}

// ReadXML reads one block or PLC data type from TIA Portal's XML export
// (SimaticML, exported with defaults).
func ReadXML(data []byte) (*Block, error) {
	return read(func(b *Block) {
		doc := tree(data)
		var n *node
		for _, k := range doc.kids {
			switch {
			case k.name == "Engineering" || k.name == "DocumentInfo": // who exported it, and when
			case n != nil:
				fail(0, "more than one object in the export")
			default:
				n = k
			}
		}
		if n == nil {
			fail(0, "an export without a block")
		}
		// The name first: every message below carries it.
		list := n.one("AttributeList")
		if list != nil {
			if name := list.one("Name"); name != nil {
				b.Name = name.text
			}
		}
		b.Kind = kinds[n.name]
		if b.Kind == "" {
			fail(0, "a %s", strings.TrimPrefix(n.name, "SW."))
		}
		if list == nil || b.Name == "" {
			fail(0, "an export without a name")
		}
		doc.holds("")
		n.holds("ID")
		b.xmlAttrs(list)
		b.xmlObjects(n)
		for _, k := range n.kids {
			if k.name != "AttributeList" && k.name != "ObjectList" {
				fail(0, "the export's element %s in %s", k.name, n.name)
			}
		}
	})
}

func (b *Block) xmlAttrs(list *node) {
	list.holds("")
	seen := map[string]bool{}
	var ifc *node
	for _, k := range list.kids {
		usual, ok := blockAttrs[k.name]
		if !ok || seen[k.name] || len(k.attrs) > 0 {
			fail(0, "the block attribute %s", k.name)
		}
		seen[k.name] = true
		if k.name == "Interface" {
			ifc = k
			continue
		}
		if len(k.kids) > 0 {
			fail(0, "the block attribute %s, which holds more than text", k.name)
		}
		switch k.name {
		case "Name":
		case "InstanceOfName":
			b.InstanceOf = k.text
		case "HeaderVersion":
			b.Version = k.text
		case "ProgrammingLanguage":
			want := "SCL"
			if b.Kind == GlobalDB || b.Kind == InstanceDB {
				want = "DB"
			}
			if k.text != want {
				fail(0, "a block written in %s", k.text)
			}
		default:
			if usual == "*" {
				b.Info[k.name] = k.text
			} else if k.text != usual {
				b.Attrs = append(b.Attrs, Attr{"", k.name, k.text})
			}
		}
	}
	if b.Kind == InstanceDB && b.InstanceOf == "" {
		fail(0, "an instance data block without its function block")
	}
	if !seen["ProgrammingLanguage"] && b.Kind != DataType {
		fail(0, "an export without its language")
	}
	if ifc == nil {
		fail(0, "an export without an Interface")
	}
	ifc.noText(0)
	sections := ifc.one("Sections")
	if sections == nil || len(ifc.kids) != 1 {
		fail(0, "an Interface without its Sections")
	}
	sections.deep("", nsInterface)
	for _, s := range sections.kids {
		name := s.attrs["Name"]
		if !contains("Input Output InOut Static Temp Constant Return None", name) {
			fail(0, "the declaration section %q", name)
		}
		if len(s.kids) == 0 {
			continue
		}
		for _, m := range s.kids {
			if m.attrs["Informative"] == "true" && b.Kind == Organization && name == "Input" {
				continue // the start information TIA itself adds to an OB's inputs
			}
			sec := b.section(name)
			sec.Members = append(sec.Members, b.xmlMember(m, ""))
		}
	}
}

func (b *Block) xmlMember(n *node, path string) Member {
	m := Member{Name: n.attrs["Name"], Type: fold(n.attrs["Datatype"]), Version: n.attrs["Version"]}
	if m.Name == "" || m.Type == "" {
		fail(0, "a member without a name or a type below %q", path)
	}
	path = join(path, m.Name)
	switch r := n.attrs["Remanence"]; r {
	case "", "NonRetain":
	case "Retain":
		m.Retain = true
	default:
		fail(0, "%s with the retain setting %s", path, r)
	}
	if a, ok := n.attrs["Accessibility"]; ok && a != "Public" {
		b.Attrs = append(b.Attrs, Attr{path, "Accessibility", a})
	}
	if i, ok := n.attrs["Informative"]; ok && i != "false" {
		fail(0, "%s with Informative %q", path, i)
	}
	if list := n.one("AttributeList"); list != nil {
		for _, a := range list.kids {
			if a.attrs["SystemDefined"] != "true" {
				fail(0, "%s with an attribute %s of its own", path, a.attrs["Name"])
			}
			usual := "true"
			switch a.attrs["Name"] {
			case "ExternalAccessible", "ExternalVisible", "ExternalWritable":
			case "SetPoint":
				// TIA marks a member of a data type or block type.
				if n.one("Sections") == nil {
					usual = "false"
				}
			default:
				fail(0, "%s with the attribute %s", path, a.attrs["Name"])
			}
			if a.text != usual {
				b.Attrs = append(b.Attrs, Attr{path, a.attrs["Name"], a.text})
			}
		}
	}
	if c := n.one("Comment"); c != nil {
		if len(c.kids) != 1 {
			fail(0, "%s with a comment in %d languages", path, len(c.kids))
		}
		m.Comment = strings.TrimSpace(c.kids[0].text)
	}
	b.xmlStarts(n, path)
	for _, k := range n.all("Member") {
		m.Members = append(m.Members, b.xmlMember(k, path))
	}
	if (len(m.Members) > 0) != isStruct(m.Type) {
		fail(0, "%s, a %s with %d members", path, m.Type, len(m.Members))
	}
	if s := n.one("Sections"); s != nil {
		b.xmlDerived(s, path)
	}
	return m
}

// xmlStarts reads the start values of one member: its own, and an array's
// by index.
func (b *Block) xmlStarts(n *node, path string) {
	if v := n.one("StartValue"); v != nil {
		b.setStart(path, constant(v.text, path))
	}
	for _, s := range n.all("Subelement") {
		v := s.one("StartValue")
		idx := s.attrs["Path"]
		if v == nil || idx == "" || strings.Trim(idx, "0123456789-,") != "" {
			fail(0, "%s with the array element %q", path, idx)
		}
		b.setStart(path+"["+idx+"]", constant(v.text, path))
	}
}

// xmlDerived reads the start values below a member of a data type or block
// type. The names and types repeat the type's own declaration, which its own
// export holds; anything else set there is not read.
func (b *Block) xmlDerived(n *node, path string) {
	for _, k := range n.kids {
		switch k.name {
		case "Section":
			b.xmlDerived(k, path)
		case "Member":
			p := join(path, k.attrs["Name"])
			for a := range k.attrs {
				if a != "Name" && a != "Datatype" && a != "Version" {
					fail(0, "%s with %s of its own, below its type", p, a)
				}
			}
			for _, x := range k.kids {
				if x.name == "Comment" || x.name == "AttributeList" {
					fail(0, "%s with its own %s, below its type", p, x.name)
				}
			}
			b.xmlStarts(k, p)
			b.xmlDerived(k, p)
		case "Sections":
			b.xmlDerived(k, path)
		}
	}
}

// constant reads a start value: one constant, with a sign or without.
func constant(s, path string) string {
	l := &lexer{src: s}
	sign := ""
	t, _ := l.next()
	if t.is(Op, "-") {
		sign = "-"
		t, _ = l.next()
	}
	if end, _ := l.next(); t.Kind != Const || end.Kind != 0 {
		fail(0, "%s with the start value %s", path, s)
	}
	return sign + t.Text
}

func isStruct(typ string) bool { return typ == "STRUCT" || strings.HasSuffix(typ, " OF STRUCT") }

func (b *Block) xmlObjects(n *node) {
	list := n.one("ObjectList")
	if list == nil {
		fail(0, "an export without an ObjectList")
	}
	list.holds("")
	code := b.Kind == FunctionBlock || b.Kind == Function || b.Kind == Organization
	var unit *node
	for _, k := range list.kids {
		switch {
		case k.name == "MultilingualText":
			b.xmlText(k, "")
		case k.name == "SW.Blocks.CompileUnit" && code:
			if unit != nil {
				fail(0, "a block with more than one network")
			}
			unit = k
		default:
			fail(0, "the export's element %s in %s", k.name, n.name)
		}
	}
	if !code {
		return
	}
	if unit == nil {
		fail(0, "an export without the block's code (is it protected?)")
	}
	unit.holds("ID CompositionName")
	if unit.attrs["CompositionName"] != "CompileUnits" {
		fail(0, "a network as %q", unit.attrs["CompositionName"])
	}
	if unit.one("AttributeList") == nil || unit.one("ObjectList") == nil {
		fail(0, "a network without its attributes or its texts")
	}
	for _, k := range unit.kids {
		switch k.name {
		case "AttributeList":
			b.xmlUnit(k)
		case "ObjectList":
			k.holds("")
			for _, t := range k.kids {
				if t.name != "MultilingualText" {
					fail(0, "the export's element %s in the network", t.name)
				}
				b.xmlText(t, "network ")
			}
		default:
			fail(0, "the export's element %s in the network", k.name)
		}
	}
}

// xmlText reads a title or a comment of the block or of its network.
func (b *Block) xmlText(n *node, of string) {
	n.deep("", "")
	text := ""
	for _, l := range n.kids {
		for _, item := range l.kids {
			if item.attrs["CompositionName"] != "Items" {
				fail(0, "a text as %q", item.attrs["CompositionName"])
			}
			for _, a := range item.kids {
				t := a.one("Text")
				if t == nil || t.text == "" {
					continue
				}
				if text != "" {
					fail(0, "a title or comment in more than one language")
				}
				text = t.text
			}
		}
	}
	what := n.attrs["CompositionName"]
	switch {
	case what != "Title" && what != "Comment":
		fail(0, "the text %q of the block", what)
	case text == "":
	case what == "Title" && of == "":
		b.Title = text
	default:
		b.Attrs = append(b.Attrs, Attr{"", of + what, text})
	}
}

func (b *Block) xmlUnit(list *node) {
	list.holds("")
	found := false
	if list.one("ProgrammingLanguage") == nil {
		fail(0, "a network without its language")
	}
	for _, k := range list.kids {
		switch k.name {
		case "ProgrammingLanguage":
			if k.text != "SCL" || len(k.attrs)+len(k.kids) > 0 {
				fail(0, "a network written in %s", k.text)
			}
		case "NetworkSource":
			if found || len(k.kids) > 1 {
				fail(0, "a network with more than one source")
			}
			found = true
			k.holds("")
			if len(k.kids) == 0 {
				continue // a block without code
			}
			st := k.kids[0]
			if st.name != "StructuredText" || st.space != nsCode {
				fail(0, "code as %s of the export schema %q", st.name, st.space)
			}
			c := &code{line: 1}
			c.walk(st, "")
			b.Body = c.toks
		default:
			fail(0, "the network attribute %s", k.name)
		}
	}
	if !found {
		fail(0, "an export without the block's code (is it protected?)")
	}
	b.Stmts = parse(b.Body)
}

// code turns StructuredText into tokens.
type code struct {
	toks []Token
	line int
}

func (c *code) add(k TokenKind, text string) {
	c.toks = append(c.toks, Token{k, text, c.line})
}

func (c *code) kids(n *node) {
	for _, k := range n.kids {
		c.walk(k, n.name)
	}
}

func (c *code) count(n *node) int {
	i, err := strconv.Atoi(n.attrs["Num"])
	if err != nil || i < 1 || i > 1e6 {
		fail(c.line, "%s %q", n.name, n.attrs["Num"])
	}
	return i
}

func (c *code) walk(n *node, parent string) {
	if n.space != nsCode {
		fail(c.line, "%s of the export schema %q", n.name, n.space)
	}
	n.check(parent, c.line)
	switch n.name {
	case "StructuredText", "NamelessParameter":
		c.kids(n)
	case "Blank":
		c.count(n)
	case "NewLine":
		c.line += c.count(n)
	case "Token":
		c.token(n.attrs["Text"])
	case "LineComment":
		c.comment(n)
	case "Access":
		c.access(n)
	case "Instruction":
		c.instruction(n)
	case "CallInfo":
		c.call(n)
	case "Parameter":
		if n.attrs["Name"] == "" {
			fail(c.line, "a parameter without a name")
		}
		c.add(Ident, n.attrs["Name"])
		c.quotes(n)
		for _, k := range n.kids {
			if k.name != "BooleanAttribute" {
				c.walk(k, n.name)
			}
		}
	default:
		fail(c.line, "the export's element %s in %s", n.name, parent)
	}
}

func (c *code) token(text string) {
	u := strings.ToUpper(text)
	switch {
	case keywords[u]:
		c.add(Keyword, u)
	case wordOps[u] || slice(u):
		c.add(Op, u)
	default:
		for _, op := range ops {
			if text == op {
				c.add(Op, text)
				return
			}
		}
		fail(c.line, "the word %q", text)
	}
}

func (c *code) comment(n *node) {
	t := n.one("Text")
	if t == nil || len(n.kids) != 1 {
		fail(c.line, "a comment without its text")
	}
	t.check(n.name, c.line)
	if n.attrs["NoClosingBracket"] != "false" {
		fail(c.line, "a comment without its end")
	}
	switch n.attrs["Inserted"] {
	case "false":
		if strings.Contains(t.text, "\n") {
			fail(c.line, "a // comment of more than one line")
		}
		c.add(Comment, "//"+t.text)
	case "true":
		if strings.Contains(t.text, "*)") {
			fail(c.line, "a (* *) comment that holds *)")
		}
		c.add(Comment, "(*"+t.text+"*)")
		c.line += strings.Count(t.text, "\n")
	default:
		fail(c.line, "a comment with Inserted %q", n.attrs["Inserted"])
	}
}

func (c *code) access(n *node) {
	if len(n.kids) != 1 {
		fail(c.line, "an Access with %d elements", len(n.kids))
	}
	k := n.kids[0]
	k.check(n.name, c.line)
	scope := n.attrs["Scope"]
	switch {
	case scope == "Call" && (k.name == "Instruction" || k.name == "CallInfo"):
		c.walk(k, n.name)
	case (scope == "LocalVariable" || scope == "GlobalVariable") && k.name == "Symbol":
		c.symbol(k, scope)
	case (scope == "LiteralConstant" || scope == "TypedConstant") && k.name == "Constant" && len(k.kids) == 1 && k.attrs["Name"] == "":
		v := k.kids[0]
		v.check(k.name, c.line)
		s := v.text
		if strings.HasPrefix(s, "-") { // TIA folds a sign into some constants
			c.add(Op, "-")
			s = s[1:]
		}
		l := &lexer{src: s, line: c.line}
		t, raw := l.next()
		if t.Kind != Const || raw != s {
			fail(c.line, "the constant %s", v.text)
		}
		c.add(Const, t.Text)
	case scope == "LocalConstant" && k.name == "Constant" && len(k.kids) == 0 && k.attrs["Name"] != "":
		c.add(Local, k.attrs["Name"])
	default:
		fail(c.line, "a %s of the scope %s", k.name, scope)
	}
}

// symbol reads a name and the members, indices and slices after it.
func (c *code) symbol(n *node, scope string) {
	first := true
	for _, k := range n.kids {
		if k.name != "Component" {
			c.walk(k, n.name)
			continue
		}
		k.check(n.name, c.line)
		name := k.attrs["Name"]
		if name == "" {
			fail(c.line, "a name that is empty")
		}
		q := c.quotes(k)
		switch {
		case !first:
			c.add(Ident, name)
		case scope == "LocalVariable":
			c.add(Local, name)
		case !q && n.name != "Instance": // TIA leaves the mark off a function it calls
			// TIA shows an address (%I0.0) as a name it made up, without quotes.
			fail(c.line, "%s, a global name without quotes: a direct address, which has no name", name)
		default:
			c.add(Global, name)
		}
		first = false
		for _, i := range k.kids {
			if i.name != "BooleanAttribute" {
				c.walk(i, k.name)
			}
		}
	}
	if first {
		fail(c.line, "a symbol without a name")
	}
}

// quotes reads HasQuotes, the only attribute a name has.
func (c *code) quotes(n *node) bool {
	q := false
	for _, a := range n.all("BooleanAttribute") {
		a.check(n.name, c.line)
		if a.attrs["Name"] != "HasQuotes" || a.text != "true" && a.text != "false" {
			fail(c.line, "%s with %s %q", n.attrs["Name"], a.attrs["Name"], a.text)
		}
		q = a.text == "true"
	}
	return q
}

func (c *code) instruction(n *node) {
	name := n.attrs["Name"]
	for _, t := range n.all("TemplateValue") {
		t.check(n.name, c.line)
		// TRUNC_DINT is TRUNC with the type of its result beside it.
		if name != "TRUNC" || t.attrs["Name"] != "dest_type" || t.attrs["Type"] != "Type" || t.text == "" {
			fail(c.line, "%s with %s %s", name, t.attrs["Name"], t.text)
		}
		name += "_" + strings.ToUpper(t.text)
	}
	if name != "" { // none for an instance called by its name
		c.add(Ident, name)
	}
	for _, k := range n.kids {
		if k.name != "TemplateValue" {
			c.walk(k, n.name)
		}
	}
}

// call reads a call of a block. An FB's own name (CallInfo Name) is not in
// the code: the instance's declaration says it.
func (c *code) call(n *node) {
	if t := n.attrs["BlockType"]; t != "FB" && t != "FC" {
		fail(c.line, "a call of a %s", t)
	}
	if n.one("Instance") == nil {
		fail(c.line, "a call of %s without its instance", n.attrs["Name"])
	}
	for _, k := range n.kids {
		if k.name == "Instance" {
			k.check(n.name, c.line)
			if s := k.attrs["Scope"]; s != "GlobalVariable" && s != "LocalVariable" {
				fail(c.line, "a call of the scope %s", s)
			}
			c.symbol(k, k.attrs["Scope"])
			continue
		}
		c.walk(k, n.name)
	}
}
