// Package plcopen reads PLCopen XML (TC6 v2.01), the vendor-neutral exchange
// format CODESYS, Beremiz, OpenPLC Editor and others write, in pure Go. No
// IDE, no licence.
//
// The reader is faithful to the document and nothing more. It does not
// execute, translate or judge anything: a CODESYS importer sits above it
// and decides what each element becomes in nautilus. Two rules follow from
// that:
//
//   - What the reader does not understand it keeps. Every <addData> block,
//     the place vendors put their own content, is returned as the exact
//     bytes of the export (AddData.Raw), so a later writer can hand it back
//     unchanged.
//   - A document it cannot read is an error that says why (not XML, not a
//     PLCopen TC6 document, an unsupported schema version), never a partly
//     filled model.
//
// Names (POU, type, variable) keep the export's spelling. Matching is the
// importer's business, because IEC identifiers are case-insensitive.
package plcopen

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

// Namespace is the TC6 v2.01 XML namespace; Parse rejects other roots.
const Namespace = "http://www.plcopen.org/xml/tc6_0201"

// File is a parsed PLCopen XML document.
type File struct {
	Header         FileHeader
	Content        ContentHeader
	DataTypes      []DataType
	POUs           []POU
	Configurations []Configuration
	// AddData is the project-level <addData> (under <project> itself).
	AddData []AddData
}

// FileHeader is <fileHeader>: who wrote the export.
type FileHeader struct {
	CompanyName, ProductName, ProductVersion, CreationDateTime string
}

// ContentHeader is <contentHeader>.
type ContentHeader struct {
	Name, Version, ModificationDateTime, Organization, Author, Language string
	AddData                                                             []AddData
}

// AddData is one <data> element inside an <addData>: vendor content kept
// verbatim.
type AddData struct {
	// Name is the data element's name attribute, a URL for the vendor's
	// schema ("http://www.3s-software.com/plcopenxml/method" for CODESYS).
	Name string
	// HandleUnknown is the handleUnknown attribute (discard, implementation,
	// preserve), "" when absent.
	HandleUnknown string
	// Raw is the <data> element exactly as the export wrote it, start tag
	// to end tag.
	Raw string
}

// Type is a data type expression: <type>, <baseType> or <returnType>.
type Type struct {
	// Kind is "elementary" (BOOL, INT, TIME ...), "derived", "array",
	// "struct", "enum", "subrange", "string", "wstring", "pointer", or
	// "" for an empty type element.
	Kind string
	// Name is the elementary keyword (as written, e.g. "BOOL") or the name
	// of a derived type.
	Name string
	// Length is the declared length of a string, "" when none.
	Length string
	// Dims are an array's dimensions, outermost first.
	Dims []Dim
	// Base is the element type of an array, subrange or pointer, or an enum's declared base type.
	Base *Type
	// Members are a struct's variables.
	Members []Variable
	// Values are an enum's members, in declaration order.
	Values []EnumValue
	// Range is a subrange's lower and upper bound.
	Lower, Upper string
}

// Dim is one array dimension; the bounds are kept as written.
type Dim struct{ Lower, Upper string }

// EnumValue is one enum member; Value is "" when the export gave none.
type EnumValue struct{ Name, Value string }

// Value is an initial value: a simple literal, an array of values (with
// repetition counts) or a struct's members.
type Value struct {
	Simple  string
	Array   []ArrayItem
	Members []MemberValue
	// Kind is "simple", "array" or "struct".
	Kind string
}

// ArrayItem is one <value> of an arrayValue; Repeat is the repetition
// count (1 when absent).
type ArrayItem struct {
	Repeat int
	Value  Value
}

// MemberValue is one <value member="..."> of a structValue.
type MemberValue struct {
	Member string
	Value  Value
}

// Variable is a <variable>.
type Variable struct {
	Name    string
	Address string
	Type    Type
	Init    *Value
	Doc     string
	AddData []AddData
}

// DataType is a <dataType>: a named type declaration.
type DataType struct {
	Name    string
	Base    Type
	Init    *Value
	Doc     string
	AddData []AddData
}

// VarList is one variable block of a POU interface or a resource.
type VarList struct {
	// Kind is the element name: inputVars, outputVars, inOutVars,
	// localVars, tempVars, externalVars, globalVars.
	Kind string
	// Name is the name attribute of a named globalVars block (a CODESYS GVL), "" otherwise.
	Name                                    string
	Constant, Retain, NonRetain, Persistent bool
	Variables                               []Variable
	AddData                                 []AddData
}

// Interface is a POU's <interface>.
type Interface struct {
	ReturnType *Type
	Lists      []VarList
	AddData    []AddData
}

// POU is a <pou>: a program, function or function block.
type POU struct {
	Name string
	// Kind is the pouType attribute: "program", "function" or
	// "functionBlock".
	Kind      string
	Interface Interface
	// Body is nil for a POU with no body (an interface-only declaration).
	Body    *Body
	Actions []Action
	// Transitions are the named transition bodies an SFC graph refers to
	// by name (Node.ConditionRef).
	Transitions []Action
	Doc         string
	AddData     []AddData
}

// Action is an <action> of a POU: a named body (an SFC action, usually).
type Action struct {
	Name    string
	Body    Body
	AddData []AddData
}

// Body is a <body>: one language, as text or as a graph.
type Body struct {
	// Lang is "ST", "IL", "LD", "FBD" or "SFC"; "" for a body with none.
	Lang string
	// Text is the ST or IL source, with the xhtml wrapper removed.
	Text string
	// Nodes are the graphical elements of an LD, FBD or SFC body, in
	// document order.
	Nodes   []Node
	AddData []AddData
}

// Node is one graphical element of an LD, FBD or SFC body.
type Node struct {
	// Kind is the element name: leftPowerRail, rightPowerRail, contact,
	// coil, block, inVariable, outVariable, inOutVariable, connector,
	// continuation, jump, label, return, step, transition,
	// selectionDivergence, selectionConvergence, simultaneousDivergence,
	// simultaneousConvergence, jumpStep, actionBlock, macroStep, comment, error.
	Kind    string
	LocalID int
	// X and Y are the element's <position>, the order a graphical editor
	// lays it out in: ladder rungs run top to bottom by Y.
	X, Y int
	// Attrs are the element's attributes other than localId, as written
	// (name, initialStep, negated, edge, storage, typeName, instanceName,
	// targetName, executionOrderId, ...).
	Attrs map[string]string
	// Variable is a contact's or coil's <variable> text; Expression an
	// inVariable's, outVariable's or inOutVariable's.
	Variable, Expression string
	// In are the connections arriving at the element itself
	// (connectionPointIn), or at a divergence/convergence's inputs.
	In []Connection
	// InGroups is In kept per connectionPointIn element: a convergence has
	// one per branch, and the grouping says which branch a connection is on.
	InGroups [][]Connection
	// OutParams are the formalParameter names of the element's
	// connectionPointOut children, in document order. A selection
	// divergence's branch priority is that order.
	OutParams []string
	// Inputs, InOuts and Outputs are a block's pins, keyed by formalParameter.
	Inputs, InOuts, Outputs []Pin
	// Condition is a transition's condition: an inline body, or the name of
	// a transition POU in ConditionRef.
	Condition    *Body
	ConditionRef string
	// ConditionIn are the connections of a graphical condition
	// (condition/connectionPointIn), and ConditionName the inline's name.
	ConditionIn   []Connection
	ConditionName string
	// Actions are an actionBlock's associations.
	Actions []ActionAssoc
	// Text is a comment's text.
	Text    string
	AddData []AddData
}

// Connection is one <connection>: the source element, and which of its
// outputs when it has several.
type Connection struct {
	RefLocalID      int
	FormalParameter string
}

// Pin is one block input, in/out or output variable.
type Pin struct {
	FormalParameter string
	// In are the connections arriving at an input or in/out pin.
	In []Connection
	// Negated, Edge, Storage and Hidden are the pin's attributes as written.
	Negated, Edge, Storage, Hidden string
	// Expression is an output pin's connectionPointOut expression;
	// InExpression an input pin's connectionPointIn expression (a literal
	// or variable written on the pin).
	Expression, InExpression string
}

// ActionAssoc is one <action> of an SFC actionBlock.
type ActionAssoc struct {
	Qualifier, Duration, Indicator string
	// Reference names an action or boolean variable; Inline is a body
	// written in place.
	Reference string
	Inline    *Body
}

// Configuration is a <configuration> of <instances>.
type Configuration struct {
	Name       string
	Resources  []Resource
	GlobalVars []VarList
	AddData    []AddData
}

// Resource is a <resource>.
type Resource struct {
	Name       string
	Tasks      []Task
	GlobalVars []VarList
	// Instances are pouInstance elements directly under the resource (not
	// under a task).
	Instances []PouInstance
	AddData   []AddData
}

// Task is a <task>: its schedule and the program instances it runs.
type Task struct {
	Name      string
	Interval  string
	Priority  string
	Single    string
	Instances []PouInstance
	AddData   []AddData
}

// PouInstance is a <pouInstance>: a program instance bound to a task.
type PouInstance struct{ Name, TypeName string }

// ParseFile reads and parses a PLCopen XML file.
func ParseFile(path string) (*File, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(b)
}

// Parse parses a PLCopen XML (TC6 v2.01) document.
func Parse(src []byte) (*File, error) {
	src = bytes.TrimPrefix(src, []byte("\xef\xbb\xbf"))
	root, err := readTree(src)
	if err != nil {
		return nil, err
	}
	if root.Name != "project" {
		return nil, fmt.Errorf("plcopen: not a PLCopen document: the root element is <%s>, not <project>", root.Name)
	}
	if root.Space != Namespace {
		if strings.HasPrefix(root.Space, "http://www.plcopen.org/xml/") {
			return nil, fmt.Errorf("plcopen: unsupported PLCopen schema %q: only TC6 v2.01 (%s) is read", root.Space, Namespace)
		}
		return nil, fmt.Errorf("plcopen: not a PLCopen TC6 v2.01 document: the root namespace is %q, not %q", root.Space, Namespace)
	}
	f := &File{}
	if h := root.child("fileHeader"); h != nil {
		f.Header = FileHeader{
			CompanyName: h.attr("companyName"), ProductName: h.attr("productName"),
			ProductVersion: h.attr("productVersion"), CreationDateTime: h.attr("creationDateTime"),
		}
	}
	if h := root.child("contentHeader"); h != nil {
		f.Content = ContentHeader{
			Name: h.attr("name"), Version: h.attr("version"),
			ModificationDateTime: h.attr("modificationDateTime"),
			Organization:         h.attr("organization"), Author: h.attr("author"), Language: h.attr("language"),
			AddData: addData(h),
		}
	}
	if t := root.child("types"); t != nil {
		if dts := t.child("dataTypes"); dts != nil {
			for _, d := range dts.children("dataType") {
				dt := DataType{Name: d.attr("name"), Doc: docText(d), AddData: addData(d)}
				if b := d.child("baseType"); b != nil {
					dt.Base = readType(b)
				}
				dt.Init = readInitial(d)
				f.DataTypes = append(f.DataTypes, dt)
			}
		}
		if ps := t.child("pous"); ps != nil {
			for _, p := range ps.children("pou") {
				pou, err := readPOU(p)
				if err != nil {
					return nil, err
				}
				f.POUs = append(f.POUs, pou)
			}
		}
	}
	if in := root.child("instances"); in != nil {
		if cs := in.child("configurations"); cs != nil {
			for _, c := range cs.children("configuration") {
				f.Configurations = append(f.Configurations, readConfiguration(c))
			}
		}
	}
	f.AddData = addData(root)
	return f, nil
}

func readConfiguration(c *element) Configuration {
	cfg := Configuration{Name: c.attr("name"), AddData: addData(c)}
	for _, g := range c.children("globalVars") {
		cfg.GlobalVars = append(cfg.GlobalVars, readVarList(g))
	}
	for _, r := range c.children("resource") {
		res := Resource{Name: r.attr("name"), AddData: addData(r)}
		for _, g := range r.children("globalVars") {
			res.GlobalVars = append(res.GlobalVars, readVarList(g))
		}
		for _, t := range r.children("task") {
			tk := Task{Name: t.attr("name"), Interval: t.attr("interval"), Priority: t.attr("priority"),
				Single: t.attr("single"), AddData: addData(t)}
			for _, pi := range t.children("pouInstance") {
				tk.Instances = append(tk.Instances, PouInstance{pi.attr("name"), pi.attr("typeName")})
			}
			res.Tasks = append(res.Tasks, tk)
		}
		for _, pi := range r.children("pouInstance") {
			res.Instances = append(res.Instances, PouInstance{pi.attr("name"), pi.attr("typeName")})
		}
		cfg.Resources = append(cfg.Resources, res)
	}
	return cfg
}

func readPOU(p *element) (POU, error) {
	pou := POU{Name: p.attr("name"), Kind: p.attr("pouType"), Doc: docText(p), AddData: addData(p)}
	if pou.Name == "" {
		return pou, fmt.Errorf("plcopen: a <pou> has no name")
	}
	if i := p.child("interface"); i != nil {
		pou.Interface.AddData = addData(i)
		if rt := i.child("returnType"); rt != nil {
			t := readType(rt)
			pou.Interface.ReturnType = &t
		}
		for _, l := range i.elems {
			switch l.Name {
			case "inputVars", "outputVars", "inOutVars", "localVars", "tempVars", "externalVars", "globalVars":
				pou.Interface.Lists = append(pou.Interface.Lists, readVarList(l))
			}
		}
	}
	if b := p.child("body"); b != nil {
		body, err := readBody(b)
		if err != nil {
			return pou, fmt.Errorf("plcopen: pou %s: %w", pou.Name, err)
		}
		pou.Body = &body
	}
	if as := p.child("actions"); as != nil {
		for _, a := range as.children("action") {
			act, err := readNamedBody(a)
			if err != nil {
				return pou, fmt.Errorf("plcopen: pou %s action %s: %w", pou.Name, act.Name, err)
			}
			pou.Actions = append(pou.Actions, act)
		}
	}
	if ts := p.child("transitions"); ts != nil {
		for _, a := range ts.children("transition") {
			tr, err := readNamedBody(a)
			if err != nil {
				return pou, fmt.Errorf("plcopen: pou %s transition %s: %w", pou.Name, tr.Name, err)
			}
			pou.Transitions = append(pou.Transitions, tr)
		}
	}
	return pou, nil
}

func readNamedBody(a *element) (Action, error) {
	act := Action{Name: a.attr("name"), AddData: addData(a)}
	if b := a.child("body"); b != nil {
		body, err := readBody(b)
		if err != nil {
			return act, err
		}
		act.Body = body
	}
	return act, nil
}

func readVarList(l *element) VarList {
	vl := VarList{
		Kind: l.Name, Name: l.attr("name"), Constant: l.attr("constant") == "true", Retain: l.attr("retain") == "true",
		NonRetain: l.attr("nonretain") == "true", Persistent: l.attr("persistent") == "true",
		AddData: addData(l),
	}
	for _, v := range l.children("variable") {
		vl.Variables = append(vl.Variables, readVariable(v))
	}
	return vl
}

func readVariable(v *element) Variable {
	out := Variable{Name: v.attr("name"), Address: v.attr("address"), Doc: docText(v), AddData: addData(v)}
	if t := v.child("type"); t != nil {
		out.Type = readType(t)
	}
	out.Init = readInitial(v)
	return out
}

func readInitial(e *element) *Value {
	iv := e.child("initialValue")
	if iv == nil {
		return nil
	}
	for _, c := range iv.elems {
		if v, ok := readValue(c); ok {
			return &v
		}
	}
	return nil
}

func readValue(e *element) (Value, bool) {
	switch e.Name {
	case "simpleValue":
		return Value{Kind: "simple", Simple: e.attr("value")}, true
	case "arrayValue":
		v := Value{Kind: "array"}
		for _, it := range e.children("value") {
			item := ArrayItem{Repeat: 1}
			if r := it.attr("repetitionValue"); r != "" {
				if n, err := strconv.Atoi(r); err == nil {
					item.Repeat = n
				}
			}
			for _, c := range it.elems {
				if x, ok := readValue(c); ok {
					item.Value = x
				}
			}
			v.Array = append(v.Array, item)
		}
		return v, true
	case "structValue":
		v := Value{Kind: "struct"}
		for _, it := range e.children("value") {
			m := MemberValue{Member: it.attr("member")}
			for _, c := range it.elems {
				if x, ok := readValue(c); ok {
					m.Value = x
				}
			}
			v.Members = append(v.Members, m)
		}
		return v, true
	}
	return Value{}, false
}

// readType reads the one type child of a <type>, <baseType> or <returnType>.
func readType(e *element) Type {
	for _, c := range e.elems {
		switch c.Name {
		case "addData", "documentation":
			continue
		case "derived":
			return Type{Kind: "derived", Name: c.attr("name")}
		case "array":
			t := Type{Kind: "array"}
			for _, d := range c.children("dimension") {
				t.Dims = append(t.Dims, Dim{d.attr("lower"), d.attr("upper")})
			}
			if b := c.child("baseType"); b != nil {
				base := readType(b)
				t.Base = &base
			}
			return t
		case "struct":
			t := Type{Kind: "struct"}
			for _, v := range c.children("variable") {
				t.Members = append(t.Members, readVariable(v))
			}
			return t
		case "enum":
			t := Type{Kind: "enum"}
			if b := c.child("baseType"); b != nil {
				base := readType(b)
				t.Base = &base
			}
			if vs := c.child("values"); vs != nil {
				for _, v := range vs.children("value") {
					t.Values = append(t.Values, EnumValue{v.attr("name"), v.attr("value")})
				}
			}
			return t
		case "subrangeSigned", "subrangeUnsigned":
			t := Type{Kind: "subrange", Name: c.Name}
			if r := c.child("range"); r != nil {
				t.Lower, t.Upper = r.attr("lower"), r.attr("upper")
			}
			if b := c.child("baseType"); b != nil {
				base := readType(b)
				t.Base = &base
			}
			return t
		case "string", "wstring":
			return Type{Kind: c.Name, Name: strings.ToUpper(c.Name), Length: c.attr("length")}
		case "pointer":
			t := Type{Kind: "pointer"}
			if b := c.child("baseType"); b != nil {
				base := readType(b)
				t.Base = &base
			}
			return t
		default:
			return Type{Kind: "elementary", Name: c.Name}
		}
	}
	return Type{}
}

func readBody(b *element) (Body, error) {
	body := Body{AddData: addData(b)}
	for _, c := range b.elems {
		switch c.Name {
		case "ST", "IL":
			body.Lang, body.Text = c.Name, xhtmlText(c)
			return body, nil
		case "LD", "FBD", "SFC":
			body.Lang = c.Name
			// addData directly under the graph element (CODESYS puts layout
			// and CFC data there) belongs to the body.
			body.AddData = append(body.AddData, addData(c)...)
			for _, n := range c.elems {
				if n.Name == "addData" || n.Name == "documentation" {
					continue
				}
				node, err := readNode(n)
				if err != nil {
					return body, fmt.Errorf("%s: %w", c.Name, err)
				}
				body.Nodes = append(body.Nodes, node)
			}
			return body, nil
		}
	}
	return body, nil
}

func readNode(e *element) (Node, error) {
	n := Node{Kind: e.Name, Attrs: map[string]string{}, AddData: addData(e)}
	for _, a := range e.attrs {
		if a.Name.Local == "localId" {
			id, err := strconv.Atoi(a.Value)
			if err != nil {
				return n, fmt.Errorf("<%s> has localId %q, not a number", e.Name, a.Value)
			}
			n.LocalID = id
			continue
		}
		n.Attrs[a.Name.Local] = a.Value
	}
	if e.attr("localId") == "" && e.Name != "comment" && e.Name != "error" {
		return n, fmt.Errorf("<%s> has no localId", e.Name)
	}
	if v := e.child("variable"); v != nil {
		n.Variable = strings.TrimSpace(v.text())
	}
	if x := e.child("expression"); x != nil {
		n.Expression = strings.TrimSpace(x.text())
	}
	if pos := e.child("position"); pos != nil {
		n.X, _ = strconv.Atoi(pos.attr("x"))
		n.Y, _ = strconv.Atoi(pos.attr("y"))
	}
	for _, c := range e.children("connectionPointIn") {
		cs := readConnections(c)
		n.In = append(n.In, cs...)
		n.InGroups = append(n.InGroups, cs)
	}
	for _, c := range e.children("connectionPointOut") {
		n.OutParams = append(n.OutParams, c.attr("formalParameter"))
	}
	n.Inputs = readPins(e.child("inputVariables"))
	n.InOuts = readPins(e.child("inOutVariables"))
	n.Outputs = readPins(e.child("outputVariables"))
	if c := e.child("condition"); c != nil {
		if r := c.child("reference"); r != nil {
			n.ConditionRef = r.attr("name")
		}
		for _, cp := range c.children("connectionPointIn") {
			n.ConditionIn = append(n.ConditionIn, readConnections(cp)...)
		}
		if in := c.child("inline"); in != nil {
			body, err := readBody(in)
			if err != nil {
				return n, err
			}
			n.Condition = &body
			n.ConditionName = in.attr("name")
		}
	}
	for _, a := range e.children("action") {
		as := ActionAssoc{Qualifier: a.attr("qualifier"), Duration: a.attr("duration"), Indicator: a.attr("indicator")}
		if r := a.child("reference"); r != nil {
			as.Reference = r.attr("name")
		}
		if in := a.child("inline"); in != nil {
			body, err := readBody(in)
			if err != nil {
				return n, err
			}
			as.Inline = &body
		}
		n.Actions = append(n.Actions, as)
	}
	if e.Name == "comment" {
		n.Text = strings.TrimSpace(xhtmlText(e.child("content")))
	}
	return n, nil
}

func readConnections(cp *element) []Connection {
	var out []Connection
	for _, c := range cp.children("connection") {
		id, _ := strconv.Atoi(c.attr("refLocalId"))
		out = append(out, Connection{RefLocalID: id, FormalParameter: c.attr("formalParameter")})
	}
	return out
}

func readPins(group *element) []Pin {
	if group == nil {
		return nil
	}
	var out []Pin
	for _, v := range group.children("variable") {
		p := Pin{FormalParameter: v.attr("formalParameter"), Negated: v.attr("negated"), Edge: v.attr("edge"),
			Storage: v.attr("storage"), Hidden: v.attr("hidden")}
		for _, cp := range v.children("connectionPointIn") {
			p.In = append(p.In, readConnections(cp)...)
			if x := cp.child("expression"); x != nil {
				p.InExpression = strings.TrimSpace(x.text())
			}
		}
		if co := v.child("connectionPointOut"); co != nil {
			if x := co.child("expression"); x != nil {
				p.Expression = strings.TrimSpace(x.text())
			}
		}
		out = append(out, p)
	}
	return out
}

// addData returns the <data> elements of every <addData> child of e.
func addData(e *element) []AddData {
	var out []AddData
	for _, a := range e.children("addData") {
		for _, d := range a.children("data") {
			out = append(out, AddData{Name: d.attr("name"), HandleUnknown: d.attr("handleUnknown"), Raw: d.raw})
		}
	}
	return out
}

func docText(e *element) string {
	if d := e.child("documentation"); d != nil {
		return strings.TrimSpace(xhtmlText(d))
	}
	return ""
}

// xhtmlText returns the text of an ST/IL/documentation element. PLCopen
// wraps it in XHTML, and exporters differ: Beremiz writes <xhtml:p>text</xhtml:p>,
// CODESYS writes <xhtml xmlns="...">text</xhtml>. Both are read the same
// way: the text of the first child element and everything under it; an
// element with no child element gives its own text.
func xhtmlText(e *element) string {
	if e == nil {
		return ""
	}
	for _, c := range e.elems {
		if c.Name != "addData" {
			return c.allText()
		}
	}
	return e.text()
}

// element is the generic XML tree the typed model is read from. raw is the
// element's exact bytes in the source.
type element struct {
	Name  string
	Space string
	attrs []xml.Attr
	elems []*element
	chars strings.Builder
	raw   string
}

func (e *element) attr(name string) string {
	for _, a := range e.attrs {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

func (e *element) child(name string) *element {
	for _, c := range e.elems {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func (e *element) children(name string) []*element {
	var out []*element
	for _, c := range e.elems {
		if c.Name == name {
			out = append(out, c)
		}
	}
	return out
}

func (e *element) text() string { return e.chars.String() }

// allText is the character data of the element and everything under it.
// Text before and after a child is not interleaved in order: an XHTML
// wrapper holds one run of text, which is all PLCopen puts there.
func (e *element) allText() string {
	var b strings.Builder
	b.WriteString(e.chars.String())
	for _, c := range e.elems {
		b.WriteString(c.allText())
	}
	return b.String()
}

func readTree(src []byte) (*element, error) {
	dec := xml.NewDecoder(bytes.NewReader(src))
	dec.Strict = true
	var root *element
	var stack []*element
	var starts []int64
	for {
		off := dec.InputOffset()
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("plcopen: not well-formed XML: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			e := &element{Name: t.Name.Local, Space: t.Name.Space, attrs: t.Attr}
			if len(stack) == 0 {
				if root != nil {
					return nil, fmt.Errorf("plcopen: more than one root element")
				}
				root = e
			} else {
				p := stack[len(stack)-1]
				p.elems = append(p.elems, e)
			}
			stack = append(stack, e)
			starts = append(starts, off)
		case xml.EndElement:
			e := stack[len(stack)-1]
			e.raw = string(src[starts[len(starts)-1]:dec.InputOffset()])
			stack, starts = stack[:len(stack)-1], starts[:len(starts)-1]
		case xml.CharData:
			if len(stack) > 0 {
				stack[len(stack)-1].chars.Write(t)
			}
		}
	}
	if root == nil {
		return nil, fmt.Errorf("plcopen: not a PLCopen document: no root element")
	}
	return root, nil
}

// CountAddData counts every vendor <data> block in the document, at every
// level the model carries them: file, content header, data types, POUs and
// their interfaces, variables, var lists, bodies, graph nodes, actions,
// transitions, configurations, resources and tasks.
func (f *File) CountAddData() int {
	n := len(f.AddData) + len(f.Content.AddData)
	vars := func(vs []Variable) {
		for _, v := range vs {
			n += len(v.AddData)
		}
	}
	lists := func(ls []VarList) {
		for _, l := range ls {
			n += len(l.AddData)
			vars(l.Variables)
		}
	}
	var typ func(t Type)
	typ = func(t Type) {
		vars(t.Members)
		if t.Base != nil {
			typ(*t.Base)
		}
	}
	var body func(b *Body)
	body = func(b *Body) {
		if b == nil {
			return
		}
		n += len(b.AddData)
		for _, nd := range b.Nodes {
			n += len(nd.AddData)
			body(nd.Condition)
		}
	}
	for _, d := range f.DataTypes {
		n += len(d.AddData)
		typ(d.Base)
	}
	for _, p := range f.POUs {
		n += len(p.AddData) + len(p.Interface.AddData)
		lists(p.Interface.Lists)
		body(p.Body)
		for _, a := range append(append([]Action{}, p.Actions...), p.Transitions...) {
			n += len(a.AddData)
			body(&a.Body)
		}
	}
	for _, c := range f.Configurations {
		n += len(c.AddData)
		lists(c.GlobalVars)
		for _, r := range c.Resources {
			n += len(r.AddData)
			lists(r.GlobalVars)
			for _, t := range r.Tasks {
				n += len(t.AddData)
			}
		}
	}
	return n
}
