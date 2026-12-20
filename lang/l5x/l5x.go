// Package l5x reads Rockwell L5X exports — the XML form of a Logix project
// — in pure Go. No Studio 5000, no licensing, no Windows.
//
// An L5X is what Logix Designer writes on File → Export, and what the
// Studio 5000 SDK writes from `partial_export_to_xml_file`. It carries the
// whole offline project: UDTs, tags (with the descriptions a live CIP
// browse cannot recover), programs, and routine bodies as text. Reading it
// lights up nautilus's existing tooling on Allen-Bradley code:
//
//	Parse      → the document model, faithful to the export
//	Types      → lang/stgen structs → IEC ST type declarations
//	TagsYAML   → a nautilus tag file, descriptions included
//	Ladder     → the lang/ld render model, so the ladder viewer and the
//	             revision diff work on Logix rungs
//	Normalize  → the volatile attributes pinned, so two exports of an
//	             unchanged project compare equal
//
// Nothing here executes Logix semantics. The reader renders; it does not
// claim equivalence. That is the whole reason it carries no risk.
package l5x

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
)

// File is a parsed L5X export: the <RSLogix5000Content> envelope and the
// controller it wraps.
//
// TargetType distinguishes a whole-project export ("Controller") from a
// partial one ("Program", "Routine", "DataType", …) — the shape a partial
// import takes. Both parse the same way: a partial export still nests its
// target inside a Controller marked Use="Context".
type File struct {
	SchemaRevision   string
	SoftwareRevision string
	TargetName       string
	TargetType       string
	ExportDate       string
	ExportOptions    string
	ContainsContext  bool

	Controller *Controller
}

// Partial reports whether this is a partial export — a fragment exported
// for re-import, not the whole project.
func (f *File) Partial() bool {
	return f.TargetType != "" && f.TargetType != "Controller"
}

// Detailed reports whether this is a DETAILED export — the one Logix writes
// with Context and ProductDefinedTypes, carrying every module- and
// product-defined type the project references. A detailed export of a small
// project runs to megabytes; the basic export of the same project is a few
// kilobytes, because it omits those types entirely.
//
// The two are not comparable. Anything that exports a project in order to
// compare it against one on disk — drift detection, most obviously — has to
// ask for the same kind the file on disk already is, or it will report a
// difference of 1.8MB where there is no difference at all.
func (f *File) Detailed() bool {
	return strings.Contains(f.ExportOptions, "ProductDefinedTypes")
}

// Controller is the <Controller> element: the project's contents.
type Controller struct {
	Name          string
	ProcessorType string
	MajorRev      string
	MinorRev      string
	Description   string
	// Attrs are every attribute of the <Controller> element, as exported
	// (AutoDiagsEnabled, DataExchangeId, ...).
	Attrs map[string]string

	DataTypes []*DataType
	AOIs      []*AddOnInstruction
	// EncodedAOIs are the source-protected Add-On Instructions, whose
	// definitions nothing but Logix reads. They are not in AOIs.
	EncodedAOIs []*EncodedAOI
	Tags        []*Tag // controller-scoped
	Programs    []*Program
	// EncodedPrograms are the source-protected programs, which are not in
	// Programs.
	EncodedPrograms []*EncodedProgram
	Tasks           []*Task

	// Modules are the project's I/O configuration, in the export's order:
	// the controller's own Local module, the modules in its chassis, and
	// adapters and the modules under them. ModulesXML is the <Modules>
	// element exactly as the export has it, "" when there is none.
	Modules    []*Module
	ModulesXML string
	// EthernetNetworkXML is the controller's <EthernetNetwork> (a
	// CompactLogix 5370's Device Level Ring supervisor settings) exactly
	// as the export has it, "" when there is none.
	EthernetNetworkXML string
}

// Module is one <Module>: its identity (the CIP key Logix Designer
// matches the catalog on — Vendor, ProductType, ProductCode — and the
// revision) and where it sits. Only what naming a rack point needs is
// modelled; the configuration, connections and module tags stay in the
// raw XML (Controller.ModulesXML).
type Module struct {
	Name          string
	CatalogNumber string
	Vendor        string
	ProductType   string
	ProductCode   string
	Major, Minor  string
	// ParentModule and ParentModPortID are the module it hangs off and
	// that module's port: the Local module for a module in the
	// controller's chassis, an adapter for a module in a remote one.
	ParentModule    string
	ParentModPortID string
	Inhibited       bool
	Ports           []ModulePort
	Line            int // 1-based line of <Module> in the source
}

// ModulePort is one of a module's ports. The upstream port is the one
// toward the controller; its Address is the slot on a backplane or the
// IP address on a network.
type ModulePort struct {
	ID, Address, Type string
	Upstream          bool
}

// Slot is the address of the module's upstream port: its slot in the
// parent's chassis, or its IP address on the parent's network; "" for a
// module with no upstream port (the controller itself).
func (m *Module) Slot() string {
	for _, p := range m.Ports {
		if p.Upstream {
			return p.Address
		}
	}
	return ""
}

// Task is one <Task>: how the controller schedules its programs. A
// brownfield import needs it to give each imported program a scan.
type Task struct {
	Name string
	Type string // "CONTINUOUS" | "PERIODIC" | "EVENT"
	// RateMs is the period of a PERIODIC task in milliseconds (the
	// export's Rate attribute); 0 for the other kinds.
	RateMs float64
	// Programs are the scheduled programs, in scan order.
	Programs []string
	// Inhibited says the controller never runs the task (InhibitTask).
	Inhibited bool
}

// DataType is one <DataType>: a UDT, or one of the module-defined and
// product-defined shapes an export carries alongside them (Class tells
// them apart — "User" is the hand-authored kind).
type DataType struct {
	Name        string
	Family      string
	Class       string
	Description string
	Members     []Member
	// XML is the <DataType> element as the export has it, byte for byte,
	// for a writer that carries a definition unchanged.
	XML string
}

// User reports whether this is a hand-authored UDT rather than a
// module-defined or product-defined shape.
func (d *DataType) User() bool { return d.Class == "User" || d.Class == "" }

// Member is one UDT member.
//
// Logix has no BOOL member in a UDT's layout: an authored BOOL becomes a
// Hidden host (SINT/INT/DINT) plus a visible Member of DataType "BIT" that
// Targets it at a BitNumber. Rendering the authored type back means
// dropping the hosts and treating the BIT members as BOOL — see Types.
type Member struct {
	Name      string
	DataType  string
	Dimension int // 0 = scalar, n = ARRAY [0..n-1]
	Radix     string
	Hidden    bool
	// ExternalAccess is "Read/Write" (the default), "Read Only" or "None".
	ExternalAccess string
	Target         string // the host member a BIT overlays
	BitNumber      int
	Description    string
}

// AddOnInstruction is one <AddOnInstructionDefinition>. The reader carries
// its identity, parameters and routines so an AOI call in a rung can be
// explained; it does not attempt to inline the AOI's logic.
type AddOnInstruction struct {
	Name     string
	Revision string
	Vendor   string
	// HasVendor says the export states a Vendor (possibly empty).
	HasVendor   bool
	Class       string
	Description string
	// The definition's header as the export states it ("" when it does
	// not): who made and last edited it, when, and the Logix Designer
	// version.
	CreatedBy, CreatedDate, EditedBy, EditedDate, SoftwareRevision string
	Parameters                                                     []Parameter
	LocalTags                                                      []*Tag
	Routines                                                       []*Routine
	// The scan hooks the definition turns on: the controller runs the
	// Prescan, Postscan and EnableInFalse routines only when these are set.
	ExecutePrescan, ExecutePostscan, ExecuteEnableInFalse bool
	// XML is the <AddOnInstructionDefinition> element as the export has
	// it, byte for byte (DataType.XML).
	XML string
}

// EncodedAOI is a source-protected Add-On Instruction (<EncodedData>).
type EncodedAOI struct {
	Name string
	// Uses are the types and instructions the part in clear text names.
	Uses []string
	// After is how many of Controller.AOIs the export has ahead of it.
	After int
	// XML is the <EncodedData> element as the export has it, byte for byte.
	XML string
}

// usesIn reads to the end of the current element, and returns the types its
// descendants are declared with and the definitions its <Dependencies> name.
func usesIn(dec *xml.Decoder) ([]string, error) {
	var uses []string
	for depth := 1; depth > 0; {
		tok, err := dec.Token()
		if err == io.EOF {
			return nil, io.ErrUnexpectedEOF
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			name := attr(t, "DataType")
			if t.Name.Local == "Dependency" {
				name = attr(t, "Name")
			}
			if name != "" {
				uses = append(uses, name)
			}
		case xml.EndElement:
			depth--
		}
	}
	return uses, nil
}

// Parameter is one AOI parameter.
type Parameter struct {
	Name      string
	DataType  string
	Dimension int
	Usage     string // "Input" | "Output" | "InOut"
	TagType   string // "Base" | "Alias" (an alias of a local tag)
	// AliasFor is the local tag (or its member) an Alias parameter names.
	AliasFor string
	Required bool
	Visible  bool
	Radix    string
	// ExternalAccess is "Read/Write", "Read Only" or "None" ("" when the
	// export does not state it).
	ExternalAccess string
	Description    string
	// Default is the parameter's <DefaultData Format="Decorated"> as
	// parseDecorated gives it (nil when the export carries none). A new
	// instance starts at it, so an instance whose stored value differs
	// from it has configuration worth carrying.
	Default any
}

// Tag is one <Tag>, controller- or program-scoped.
//
// Description is the payload a live browse cannot reach: Logix keeps tag
// documentation in the offline project, so `naut eip import` has to
// leave desc: empty (eip/codegen/tags.go). Reading the L5X recovers it.
type Tag struct {
	Name           string
	TagType        string // "Base" | "Alias" | "Produced" | "Consumed"
	DataType       string
	Dimensions     string // "10", or "2 3" for a multi-dimensional tag
	Radix          string
	AliasFor       string
	Constant       bool
	ExternalAccess string
	// DataExchangeID is the tag's DataExchangeId, as the export has it
	// ("" for none): Logix Designer keeps one on an alias tag only.
	DataExchangeID string
	Description    string
	// Comments are per-operand descriptions: a comment on a member or bit
	// of this tag, keyed by the operand suffix (".DN", "[3].MEMBER").
	Comments map[string]string
	// Value is the decoded <Data Format="Decorated"> initial value:
	// bool/int64/float64/string for a scalar, map[string]any for a
	// structure, []any for an array. nil when the export carries none.
	Value any
	// Scope is "" for a controller-scoped tag, else the owning program or
	// AOI name.
	Scope string
	// Message is a MESSAGE tag's <MessageParameters>, attribute by
	// attribute in export order (MessageType, RemoteElement, ...): what an
	// MSG instruction on the tag sends, and where. nil on any other tag.
	Message []xml.Attr
}

// MessageParam is the value of one <MessageParameters> attribute of a
// MESSAGE tag, "" when the export does not carry it.
func (t *Tag) MessageParam(name string) string {
	for _, a := range t.Message {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

// Program is one <Program> and its routines.
type Program struct {
	Name            string
	MainRoutineName string
	Disabled        bool
	Description     string
	Tags            []*Tag
	Routines        []*Routine
	// EncodedRoutines are the program's source-protected routines
	// (<EncodedData> in <Routines>), which nothing but Logix reads. They are
	// not in Routines. They may name any tag of the program or the controller.
	EncodedRoutines []*EncodedRoutine
}

// EncodedRoutine is a source-protected routine (<EncodedData>). The element
// is assumed to read <EncodedData EncodedType="Routine" Name="R" Type="RLL"
// ...> as a protected Add-On Instruction's does; no export of one has been
// seen yet, so the parser takes any <EncodedData> inside <Routines> for one.
type EncodedRoutine struct {
	Name string
	Type string // the export's Type attribute, "" when it has none
	// After is how many of the program's Routines the export has ahead of it.
	After int
	// XML is the <EncodedData> element as the export has it, byte for byte.
	XML string
}

// EncodedProgram is a source-protected program (<EncodedData> in <Programs>):
// its tags, routines and what it names are unknown.
type EncodedProgram struct {
	Name string
	// After is how many of Controller.Programs the export has ahead of it.
	After int
	// XML is the <EncodedData> element as the export has it, byte for byte.
	XML string
}

// Routine is one <Routine>. Rungs is populated for Type "RLL"; Text holds
// the verbatim body of an "ST" routine. FBD and SFC bodies are kept as raw
// XML in Raw so nothing is lost, but are not modelled yet.
type Routine struct {
	Name        string
	Type        string // "RLL" | "ST" | "FBD" | "SFC"
	Description string
	Rungs       []Rung
	// RLLBodies counts the <RLLContent> bodies Rungs were read from: more
	// than one is a routine with an online edit in it, and Rungs has both.
	RLLBodies int
	Text      string
	Raw       []byte
	// TestEditsRaw is the body's pending test edits (OnlineEditType
	// "TestEdits"), nil when there are none. Raw stays the original.
	TestEditsRaw []byte
	// Owner is the program or AOI the routine belongs to.
	Owner string
	Line  int // 1-based line of <Routine> in the source
}

// Rung is one ladder rung: the neutral-text body Logix exports, its
// comment, and where it sits in the file.
type Rung struct {
	Number  int
	Type    string // "N" normal, "I"/"D"/"R"/"e" for edit zones
	Comment string
	Text    string
	Line    int // 1-based line of <Rung> in the source
}

// ParseFile reads and parses the L5X at path.
func ParseFile(path string) (*File, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	f, err := Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return f, nil
}

// Parse parses an L5X document.
//
// It walks the document rather than unmarshalling it wholesale, so every
// routine and rung carries the line it came from: the ladder viewer's
// click-to-source and the revision diff both address rungs by line, and an
// L5X is as legitimate a source file as a .ld.
func Parse(src []byte) (*File, error) {
	src = bytes.TrimPrefix(src, []byte("\xef\xbb\xbf"))
	lines := newLineIndex(src)
	dec := xml.NewDecoder(bytes.NewReader(src))

	f := &File{}
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		if se.Name.Local != "RSLogix5000Content" {
			return nil, fmt.Errorf("not an L5X: root element is <%s>", se.Name.Local)
		}
		f.SchemaRevision = attr(se, "SchemaRevision")
		f.SoftwareRevision = attr(se, "SoftwareRevision")
		f.TargetName = attr(se, "TargetName")
		f.TargetType = attr(se, "TargetType")
		f.ExportDate = attr(se, "ExportDate")
		f.ExportOptions = attr(se, "ExportOptions")
		f.ContainsContext = attr(se, "ContainsContext") == "true"
		ctrl, err := parseController(dec, src, lines)
		if err != nil {
			return nil, err
		}
		f.Controller = ctrl
		break
	}
	if f.Controller == nil {
		return nil, fmt.Errorf("not an L5X: no <RSLogix5000Content> root")
	}
	return f, nil
}

// parseController consumes the children of <RSLogix5000Content> up to its
// end, filling the controller it finds.
func parseController(dec *xml.Decoder, src []byte, lines *lineIndex) (*Controller, error) {
	c := &Controller{}
	seen := false
	err := walk(dec, func(se xml.StartElement) error {
		if se.Name.Local != "Controller" {
			return skip(dec)
		}
		seen = true
		c.Name = attr(se, "Name")
		c.ProcessorType = attr(se, "ProcessorType")
		c.MajorRev = attr(se, "MajorRev")
		c.MinorRev = attr(se, "MinorRev")
		c.Attrs = map[string]string{}
		for _, a := range se.Attr {
			c.Attrs[a.Name.Local] = a.Value
		}
		return walk(dec, func(se xml.StartElement) error {
			switch se.Name.Local {
			case "Description":
				txt, err := text(dec, se)
				c.Description = txt
				return err
			case "DataTypes":
				return walk(dec, func(se xml.StartElement) error {
					if se.Name.Local != "DataType" {
						return skip(dec)
					}
					start := bytes.LastIndex(src[:dec.InputOffset()], []byte("<DataType"))
					dt, err := parseDataType(dec, se)
					if err != nil {
						return err
					}
					if start >= 0 {
						dt.XML = string(src[start:dec.InputOffset()])
					}
					c.DataTypes = append(c.DataTypes, dt)
					return nil
				})
			case "AddOnInstructionDefinitions":
				return walk(dec, func(se xml.StartElement) error {
					if se.Name.Local == "EncodedData" {
						start := bytes.LastIndex(src[:dec.InputOffset()], []byte("<EncodedData"))
						uses, err := usesIn(dec)
						if err != nil {
							return err
						}
						e := &EncodedAOI{Name: attr(se, "Name"), Uses: uses, After: len(c.AOIs)}
						if start >= 0 {
							e.XML = string(src[start:dec.InputOffset()])
						}
						c.EncodedAOIs = append(c.EncodedAOIs, e)
						return nil
					}
					if se.Name.Local != "AddOnInstructionDefinition" {
						return skip(dec)
					}
					start := bytes.LastIndex(src[:dec.InputOffset()], []byte("<AddOnInstructionDefinition"))
					aoi, err := parseAOI(dec, se, lines)
					if err != nil {
						return err
					}
					if start >= 0 {
						aoi.XML = string(src[start:dec.InputOffset()])
					}
					c.AOIs = append(c.AOIs, aoi)
					return nil
				})
			case "EthernetNetwork":
				start := bytes.LastIndex(src[:dec.InputOffset()], []byte("<EthernetNetwork"))
				if err := skip(dec); err != nil {
					return err
				}
				if start >= 0 {
					c.EthernetNetworkXML = string(src[start:dec.InputOffset()])
				}
				return nil
			case "Modules":
				// The element is kept as the export has it, for a writer
				// that carries the I/O configuration unchanged (#275).
				start := bytes.LastIndex(src[:dec.InputOffset()], []byte("<Modules"))
				err := walk(dec, func(se xml.StartElement) error {
					if se.Name.Local != "Module" {
						return skip(dec)
					}
					m, err := parseModule(dec, se, lines.at(dec.InputOffset()))
					if err != nil {
						return err
					}
					c.Modules = append(c.Modules, m)
					return nil
				})
				if err == nil && start >= 0 {
					c.ModulesXML = string(src[start:dec.InputOffset()])
				}
				return err
			case "Tags":
				tags, err := parseTags(dec, "")
				c.Tags = append(c.Tags, tags...)
				return err
			case "Programs":
				return walk(dec, func(se xml.StartElement) error {
					if se.Name.Local == "EncodedData" {
						start := bytes.LastIndex(src[:dec.InputOffset()], []byte("<EncodedData"))
						e := &EncodedProgram{Name: attr(se, "Name"), After: len(c.Programs)}
						if err := skip(dec); err != nil {
							return err
						}
						if start >= 0 {
							e.XML = string(src[start:dec.InputOffset()])
						}
						c.EncodedPrograms = append(c.EncodedPrograms, e)
						return nil
					}
					if se.Name.Local != "Program" {
						return skip(dec)
					}
					p, err := parseProgram(dec, se, lines, src)
					if err != nil {
						return err
					}
					c.Programs = append(c.Programs, p)
					return nil
				})
			case "Tasks":
				return walk(dec, func(se xml.StartElement) error {
					if se.Name.Local != "Task" {
						return skip(dec)
					}
					t := &Task{Name: attr(se, "Name"), Type: attr(se, "Type"), Inhibited: attr(se, "InhibitTask") == "true"}
					if r := attr(se, "Rate"); r != "" {
						t.RateMs, _ = strconv.ParseFloat(r, 64)
					}
					err := walk(dec, func(se xml.StartElement) error {
						if se.Name.Local != "ScheduledPrograms" {
							return skip(dec)
						}
						return walk(dec, func(se xml.StartElement) error {
							if se.Name.Local == "ScheduledProgram" {
								t.Programs = append(t.Programs, attr(se, "Name"))
							}
							return skip(dec)
						})
					})
					if err != nil {
						return err
					}
					c.Tasks = append(c.Tasks, t)
					return nil
				})
			default:
				return skip(dec)
			}
		})
	})
	if err != nil {
		return nil, err
	}
	if !seen {
		return nil, fmt.Errorf("L5X has no <Controller> element")
	}
	return c, nil
}

func parseModule(dec *xml.Decoder, se xml.StartElement, line int) (*Module, error) {
	m := &Module{
		Name:            attr(se, "Name"),
		CatalogNumber:   attr(se, "CatalogNumber"),
		Vendor:          attr(se, "Vendor"),
		ProductType:     attr(se, "ProductType"),
		ProductCode:     attr(se, "ProductCode"),
		Major:           attr(se, "Major"),
		Minor:           attr(se, "Minor"),
		ParentModule:    attr(se, "ParentModule"),
		ParentModPortID: attr(se, "ParentModPortId"),
		Inhibited:       attr(se, "Inhibited") == "true",
		Line:            line,
	}
	err := walk(dec, func(se xml.StartElement) error {
		if se.Name.Local != "Ports" {
			return skip(dec)
		}
		return walk(dec, func(se xml.StartElement) error {
			if se.Name.Local == "Port" {
				m.Ports = append(m.Ports, ModulePort{ID: attr(se, "Id"), Address: attr(se, "Address"),
					Type: attr(se, "Type"), Upstream: attr(se, "Upstream") == "true"})
			}
			return skip(dec)
		})
	})
	return m, err
}

func parseDataType(dec *xml.Decoder, se xml.StartElement) (*DataType, error) {
	dt := &DataType{
		Name:   attr(se, "Name"),
		Family: attr(se, "Family"),
		Class:  attr(se, "Class"),
	}
	err := walk(dec, func(se xml.StartElement) error {
		switch se.Name.Local {
		case "Description":
			txt, err := text(dec, se)
			dt.Description = txt
			return err
		case "Members":
			return walk(dec, func(se xml.StartElement) error {
				if se.Name.Local != "Member" {
					return skip(dec)
				}
				m := Member{
					Name:           attr(se, "Name"),
					DataType:       attr(se, "DataType"),
					Dimension:      atoi(attr(se, "Dimension")),
					Radix:          attr(se, "Radix"),
					Hidden:         attr(se, "Hidden") == "true",
					ExternalAccess: attr(se, "ExternalAccess"),
					Target:         attr(se, "Target"),
					BitNumber:      atoi(attr(se, "BitNumber")),
				}
				err := walk(dec, func(se xml.StartElement) error {
					if se.Name.Local != "Description" {
						return skip(dec)
					}
					txt, err := text(dec, se)
					m.Description = txt
					return err
				})
				dt.Members = append(dt.Members, m)
				return err
			})
		default:
			return skip(dec)
		}
	})
	return dt, err
}

func parseAOI(dec *xml.Decoder, se xml.StartElement, lines *lineIndex) (*AddOnInstruction, error) {
	aoi := &AddOnInstruction{
		Name:      attr(se, "Name"),
		Revision:  attr(se, "Revision"),
		Vendor:    attr(se, "Vendor"),
		HasVendor: hasAttr(se, "Vendor"),
		Class:     attr(se, "Class"),

		CreatedBy: attr(se, "CreatedBy"), CreatedDate: attr(se, "CreatedDate"),
		EditedBy: attr(se, "EditedBy"), EditedDate: attr(se, "EditedDate"),
		SoftwareRevision: attr(se, "SoftwareRevision"),

		ExecutePrescan:       attr(se, "ExecutePrescan") == "true",
		ExecutePostscan:      attr(se, "ExecutePostscan") == "true",
		ExecuteEnableInFalse: attr(se, "ExecuteEnableInFalse") == "true",
	}
	err := walk(dec, func(se xml.StartElement) error {
		switch se.Name.Local {
		case "Description":
			txt, err := text(dec, se)
			aoi.Description = txt
			return err
		case "Parameters":
			return walk(dec, func(se xml.StartElement) error {
				if se.Name.Local != "Parameter" {
					return skip(dec)
				}
				p := Parameter{
					Name:           attr(se, "Name"),
					DataType:       attr(se, "DataType"),
					Dimension:      paramDim(se),
					Usage:          attr(se, "Usage"),
					TagType:        attr(se, "TagType"),
					AliasFor:       attr(se, "AliasFor"),
					Required:       attr(se, "Required") == "true",
					Visible:        attr(se, "Visible") == "true",
					Radix:          attr(se, "Radix"),
					ExternalAccess: attr(se, "ExternalAccess"),
				}
				err := walk(dec, func(se xml.StartElement) error {
					switch se.Name.Local {
					case "Description":
						txt, err := text(dec, se)
						p.Description = txt
						return err
					case "DefaultData":
						if attr(se, "Format") != "Decorated" {
							return skip(dec)
						}
						v, err := parseDecorated(dec)
						p.Default = v
						return err
					}
					return skip(dec)
				})
				aoi.Parameters = append(aoi.Parameters, p)
				return err
			})
		case "LocalTags":
			tags, err := parseTags(dec, aoi.Name)
			aoi.LocalTags = append(aoi.LocalTags, tags...)
			return err
		case "Routines":
			rs, _, err := parseRoutines(dec, aoi.Name, lines, nil, 0)
			aoi.Routines = append(aoi.Routines, rs...)
			return err
		default:
			return skip(dec)
		}
	})
	return aoi, err
}

func parseProgram(dec *xml.Decoder, se xml.StartElement, lines *lineIndex, src []byte) (*Program, error) {
	p := &Program{
		Name:            attr(se, "Name"),
		MainRoutineName: attr(se, "MainRoutineName"),
		Disabled:        attr(se, "Disabled") == "true",
	}
	err := walk(dec, func(se xml.StartElement) error {
		switch se.Name.Local {
		case "Description":
			txt, err := text(dec, se)
			p.Description = txt
			return err
		case "Tags":
			tags, err := parseTags(dec, p.Name)
			p.Tags = append(p.Tags, tags...)
			return err
		case "Routines":
			rs, enc, err := parseRoutines(dec, p.Name, lines, src, len(p.Routines))
			p.Routines = append(p.Routines, rs...)
			p.EncodedRoutines = append(p.EncodedRoutines, enc...)
			return err
		case "EncodedData":
			// Protected code anywhere else below a program is counted too.
			e := &EncodedRoutine{Name: attr(se, "Name"), Type: attr(se, "Type"), After: len(p.Routines)}
			start := -1
			if src != nil {
				start = bytes.LastIndex(src[:dec.InputOffset()], []byte("<EncodedData"))
			}
			err := skip(dec)
			if start >= 0 {
				e.XML = string(src[start:dec.InputOffset()])
			}
			p.EncodedRoutines = append(p.EncodedRoutines, e)
			return err
		default:
			return skip(dec)
		}
	})
	return p, err
}

func parseTags(dec *xml.Decoder, scope string) ([]*Tag, error) {
	var out []*Tag
	err := walk(dec, func(se xml.StartElement) error {
		if se.Name.Local != "Tag" && se.Name.Local != "LocalTag" {
			return skip(dec)
		}
		t := &Tag{
			Name:           attr(se, "Name"),
			TagType:        attr(se, "TagType"),
			DataType:       attr(se, "DataType"),
			Dimensions:     attr(se, "Dimensions"),
			Radix:          attr(se, "Radix"),
			AliasFor:       attr(se, "AliasFor"),
			Constant:       attr(se, "Constant") == "true",
			ExternalAccess: attr(se, "ExternalAccess"),
			DataExchangeID: attr(se, "DataExchangeId"),
			Scope:          scope,
		}
		err := walk(dec, func(se xml.StartElement) error {
			switch se.Name.Local {
			case "Description":
				txt, err := text(dec, se)
				t.Description = txt
				return err
			case "Comments":
				return walk(dec, func(se xml.StartElement) error {
					if se.Name.Local != "Comment" {
						return skip(dec)
					}
					operand := attr(se, "Operand")
					txt, err := text(dec, se)
					if operand != "" && txt != "" {
						if t.Comments == nil {
							t.Comments = map[string]string{}
						}
						t.Comments[operand] = txt
					}
					return err
				})
			case "Data", "DefaultData":
				// Every value is carried twice — once as L5K CDATA and
				// once Decorated. Decorated is the typed one; the L5K
				// copy is redundant (see Normalize's DropL5K). An Add-On
				// Instruction's local tag carries its value as
				// DefaultData, the same shape.
				if attr(se, "Format") == "Message" {
					return walk(dec, func(se xml.StartElement) error {
						if se.Name.Local == "MessageParameters" {
							t.Message = append([]xml.Attr(nil), se.Attr...)
						}
						return skip(dec)
					})
				}
				if attr(se, "Format") == "String" {
					// A string tag's value (v38 writes it as L5K and
					// String, not Decorated): its text, as written.
					txt, err := text(dec, se)
					if t.Value == nil && err == nil {
						t.Value = decodeASCII(txt)
					}
					return err
				}
				if attr(se, "Format") != "Decorated" {
					return skip(dec)
				}
				v, err := parseDecorated(dec)
				t.Value = v
				return err
			default:
				return skip(dec)
			}
		})
		out = append(out, t)
		return err
	})
	return out, err
}

// parseRoutines reads a <Routines> element: the routines, and (with src, the
// document, given) the source-protected ones, after routines already read.
func parseRoutines(dec *xml.Decoder, owner string, lines *lineIndex, src []byte, before int) ([]*Routine, []*EncodedRoutine, error) {
	var out []*Routine
	var enc []*EncodedRoutine
	err := walk(dec, func(se xml.StartElement) error {
		if se.Name.Local == "EncodedData" && src != nil {
			start := bytes.LastIndex(src[:dec.InputOffset()], []byte("<EncodedData"))
			e := &EncodedRoutine{Name: attr(se, "Name"), Type: attr(se, "Type"), After: before + len(out)}
			if err := skip(dec); err != nil {
				return err
			}
			if start >= 0 {
				e.XML = string(src[start:dec.InputOffset()])
			}
			enc = append(enc, e)
			return nil
		}
		if se.Name.Local != "Routine" {
			return skip(dec)
		}
		r := &Routine{
			Name:  attr(se, "Name"),
			Type:  attr(se, "Type"),
			Owner: owner,
			Line:  lines.at(dec.InputOffset()),
		}
		first, hid := -1, false
		if src != nil {
			first = bytes.LastIndex(src[:dec.InputOffset()], []byte("<Routine"))
		}
		err := walk(dec, func(se xml.StartElement) error {
			switch se.Name.Local {
			case "Description":
				txt, err := text(dec, se)
				r.Description = txt
				return err
			case "EncodedData":
				// A <Routine> that holds its code encoded is a protected one.
				if src != nil {
					hid = true
					return skip(dec)
				}
				raw, err := rawElement(dec, se)
				r.Raw = raw
				return err
			case "RLLContent":
				r.RLLBodies++
				return walk(dec, func(se xml.StartElement) error {
					if se.Name.Local != "Rung" {
						return skip(dec)
					}
					rung := Rung{
						Number: atoi(attr(se, "Number")),
						Type:   attr(se, "Type"),
						Line:   lines.at(dec.InputOffset()),
					}
					err := walk(dec, func(se xml.StartElement) error {
						switch se.Name.Local {
						case "Comment":
							txt, err := text(dec, se)
							rung.Comment = txt
							return err
						case "Text":
							txt, err := text(dec, se)
							rung.Text = txt
							return err
						default:
							return skip(dec)
						}
					})
					r.Rungs = append(r.Rungs, rung)
					return err
				})
			case "STContent":
				var b strings.Builder
				err := walk(dec, func(se xml.StartElement) error {
					if se.Name.Local != "Line" {
						return skip(dec)
					}
					txt, err := lineText(dec, se)
					b.WriteString(txt)
					b.WriteString("\n")
					return err
				})
				r.Text = b.String()
				return err
			default:
				// FBD and SFC bodies are kept verbatim rather than
				// dropped: modelling them is future work, losing them
				// silently would not be.
				//
				// A routine with pending test edits carries its body twice,
				// OnlineEditType "Original" and "TestEdits". The controller
				// runs the original unless edits are being tested, so Raw is
				// the original and the test edits wait in TestEditsRaw.
				raw, err := rawElement(dec, se)
				if attr(se, "OnlineEditType") == "TestEdits" {
					r.TestEditsRaw = raw
					if r.Raw == nil {
						r.Raw = raw // until (unless) an original follows
					}
				} else {
					r.Raw = raw
				}
				return err
			}
		})
		if hid && err == nil {
			e := &EncodedRoutine{Name: r.Name, Type: r.Type, After: before + len(out)}
			if first >= 0 {
				e.XML = string(src[first:dec.InputOffset()])
			}
			enc = append(enc, e)
			return nil
		}
		out = append(out, r)
		return err
	})
	return out, enc, err
}

// parseDecorated decodes a <Data Format="Decorated"> body into a Go value:
// bool/int64/float64/string for a scalar, map[string]any for a structure,
// []any for an array.
func parseDecorated(dec *xml.Decoder) (any, error) {
	var out any
	err := walk(dec, func(se xml.StartElement) error {
		v, err := decodedValue(dec, se)
		if err != nil {
			return err
		}
		out = v
		return nil
	})
	return out, err
}

func decodedValue(dec *xml.Decoder, se xml.StartElement) (any, error) {
	switch se.Name.Local {
	case "DataValue", "DataValueMember":
		v := scalarValue(attr(se, "DataType"), attr(se, "Radix"), attr(se, "Value"))
		return v, skip(dec)
	case "Element":
		// An element of an array of atomics carries its Value; an element
		// of an array of structures (TIMER[3], a UDT[]) carries a
		// <Structure> child.
		if attr(se, "Value") != "" || attr(se, "DataType") != "" {
			v := scalarValue(attr(se, "DataType"), attr(se, "Radix"), attr(se, "Value"))
			return v, skip(dec)
		}
		var inner any
		err := walk(dec, func(child xml.StartElement) error {
			v, err := decodedValue(dec, child)
			if err != nil {
				return err
			}
			inner = v
			return nil
		})
		return inner, err
	case "Structure", "StructureMember":
		// A Logix STRING is a structure of LEN + a SINT array; the useful
		// form of it is the string.
		if s, ok, err := stringStructure(dec, se); ok || err != nil {
			return s, err
		}
		return nil, nil
	case "Array", "ArrayMember":
		// An element of an array of atomics carries only its Value; its
		// type and radix are the array's (a BOOL[32]'s set bit is TRUE,
		// not the number 1).
		elemType, elemRadix := attr(se, "DataType"), attr(se, "Radix")
		var elems []any
		err := walk(dec, func(se xml.StartElement) error {
			if se.Name.Local == "Element" && attr(se, "Value") != "" && attr(se, "DataType") == "" {
				radix := attr(se, "Radix")
				if radix == "" {
					radix = elemRadix
				}
				elems = append(elems, scalarValue(elemType, radix, attr(se, "Value")))
				return skip(dec)
			}
			v, err := decodedValue(dec, se)
			if err != nil {
				return err
			}
			elems = append(elems, v)
			return nil
		})
		return elems, err
	default:
		return nil, skip(dec)
	}
}

// stringStructure decodes a <Structure>. It returns the decoded members as
// a map, except for a Logix STRING — LEN plus a DATA array of SINT — which
// decodes to the Go string it represents. A string type of the project's
// own (STRING12) is one too, as the export marks it: its DATA member is a
// DataValueMember of the structure's own type, ASCII radix (a user type's
// DATA member is of an element type, never the structure's).
func stringStructure(dec *xml.Decoder, se xml.StartElement) (any, bool, error) {
	structType := attr(se, "DataType")
	isString := strings.EqualFold(structType, "STRING")
	members := map[string]any{}
	var data string
	ascii := false
	err := walk(dec, func(se xml.StartElement) error {
		name := attr(se, "Name")
		if name == "DATA" && (isString || se.Name.Local == "DataValueMember" && strings.EqualFold(attr(se, "Radix"), "ASCII") && strings.EqualFold(attr(se, "DataType"), structType)) {
			ascii = true
			// The export writes a STRING's DATA as its literal characters
			// when the radix says ASCII, and as per-element SINTs
			// otherwise.
			txt, err := text(dec, se)
			data = decodeASCII(txt)
			return err
		}
		v, err := decodedValue(dec, se)
		if err != nil {
			return err
		}
		if name != "" {
			members[name] = v
		}
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	if isString || ascii && len(members) == 1 && members["LEN"] != nil {
		return data, true, nil
	}
	return members, true, nil
}

// DecodeASCII is decodeASCII, for a caller that compares string values
// (logix/diff).
func DecodeASCII(s string) string { return decodeASCII(s) }

// decodeASCII turns a Logix ASCII literal ("PUMP$27S") into plain text.
// Logix escapes with '$': $$ is a dollar, $' a quote, $N a new line, which
// Logix stores as a carriage return and a line feed (measured on an
// emulator, #1842: 'a$Nb' reads back LEN 4, "a\r\nb"), $R a carriage
// return, $L a line feed, $T a tab, $P a form feed, and $xx a hex byte.
func decodeASCII(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "'")
	s = strings.TrimSuffix(s, "'")
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '$' || i+1 >= len(s) {
			b.WriteByte(s[i])
			continue
		}
		i++
		switch s[i] {
		case '$':
			b.WriteByte('$')
		case '\'':
			b.WriteByte('\'')
		case 'N', 'n':
			b.WriteString("\r\n")
		case 'R', 'r':
			b.WriteByte('\r')
		case 'T', 't':
			b.WriteByte('\t')
		case 'L', 'l': // line feed, as st.UnquoteString reads it
			b.WriteByte('\n')
		case 'P', 'p': // page: form feed
			b.WriteByte('\f')
		default:
			if i+1 < len(s) {
				if n, err := strconv.ParseUint(s[i:i+2], 16, 8); err == nil {
					// A Logix STRING is SINTs: $hh is the byte hh, as a
					// live read of the tag gives it (eip/logix decode).
					b.WriteByte(byte(n))
					i++
					continue
				}
			}
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// scalarValue types a Value attribute the way the tag store needs it: a
// BOOL is a bool, a Float radix is a float64, everything else an int64.
// Radix Binary/Octal/Hex values carry their base as a 16#/8#/2# prefix.
func scalarValue(dataType, radix, raw string) any {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	switch strings.ToUpper(dataType) {
	case "BOOL", "BIT":
		return raw != "0" && !strings.EqualFold(raw, "false")
	case "REAL", "LREAL":
		if v, err := strconv.ParseFloat(raw, 64); err == nil {
			return v
		}
		return raw
	}
	if strings.EqualFold(radix, "Float") {
		if v, err := strconv.ParseFloat(raw, 64); err == nil {
			return v
		}
	}
	if v, ok := parseRadix(raw); ok {
		// A negative value in Hex, Octal or Binary is its two's-complement
		// pattern at the type's width: 16#ffff_fffe is -2 in a DINT.
		if strings.Contains(raw, "#") {
			if bits := signedBits(dataType); bits > 0 && bits < 64 && v >= 1<<uint(bits-1) && v < 1<<uint(bits) {
				v -= 1 << uint(bits)
			}
		}
		return v
	}
	if v, err := strconv.ParseFloat(raw, 64); err == nil {
		return v
	}
	return raw
}

// signedBits is a signed integer type's width, 0 for any other type.
func signedBits(dataType string) int {
	switch strings.ToUpper(dataType) {
	case "SINT":
		return 8
	case "INT":
		return 16
	case "DINT":
		return 32
	case "LINT":
		return 64
	}
	return 0
}

// parseRadix reads a Logix integer literal: plain decimal, or base#digits
// with the underscore grouping the exporter writes (16#0000_0000).
func parseRadix(raw string) (int64, bool) {
	base := 10
	digits := raw
	if i := strings.Index(raw, "#"); i > 0 {
		b, err := strconv.Atoi(raw[:i])
		if err != nil {
			return 0, false
		}
		base, digits = b, raw[i+1:]
	}
	digits = strings.ReplaceAll(digits, "_", "")
	v, err := strconv.ParseInt(digits, base, 64)
	if err != nil {
		// Logix writes a negative-valued word as its unsigned pattern.
		if u, uerr := strconv.ParseUint(digits, base, 64); uerr == nil {
			return int64(u), true
		}
		return 0, false
	}
	return v, true
}

// --- decoder plumbing ---------------------------------------------------

// walk calls fn for each child StartElement of the element currently open,
// stopping at its EndElement. fn must consume its element — with skip,
// text, or another walk.
//
// EOF before that EndElement means the document is truncated. It is an
// error, not a short read: drift detection compares whole exports, and a
// file that silently parsed as "half a project" would read as a very large
// change rather than as the corruption it is.
func walk(dec *xml.Decoder, fn func(xml.StartElement) error) error {
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return io.ErrUnexpectedEOF
		}
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if err := fn(t); err != nil {
				return err
			}
		case xml.EndElement:
			return nil
		}
	}
}

// skip consumes the element currently open, discarding it.
func skip(dec *xml.Decoder) error {
	depth := 1
	for depth > 0 {
		tok, err := dec.Token()
		if err == io.EOF {
			return io.ErrUnexpectedEOF
		}
		if err != nil {
			return err
		}
		switch tok.(type) {
		case xml.StartElement:
			depth++
		case xml.EndElement:
			depth--
		}
	}
	return nil
}

// lineText is text for one <Line> of ST: the export puts the CDATA on a
// line of its own, so the newlines around it are formatting, but the
// spaces at its start are the author's indentation and are kept.
func lineText(dec *xml.Decoder, se xml.StartElement) (string, error) {
	var b strings.Builder
	depth := 1
	for depth > 0 {
		tok, err := dec.Token()
		if err == io.EOF {
			return "", io.ErrUnexpectedEOF
		}
		if err != nil {
			return "", err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
		case xml.EndElement:
			depth--
		case xml.CharData:
			if depth == 1 {
				b.Write(t)
			}
		}
	}
	return strings.TrimRight(strings.TrimLeft(b.String(), "\r\n"), " \t\r\n"), nil
}

// text consumes the element currently open and returns its character data,
// trimmed. L5X wraps documentation in CDATA, usually on its own line.
func text(dec *xml.Decoder, se xml.StartElement) (string, error) {
	var b strings.Builder
	depth := 1
	for depth > 0 {
		tok, err := dec.Token()
		if err == io.EOF {
			return "", io.ErrUnexpectedEOF
		}
		if err != nil {
			return "", err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
		case xml.EndElement:
			depth--
		case xml.CharData:
			if depth == 1 {
				b.Write(t)
			}
		}
	}
	return strings.TrimSpace(b.String()), nil
}

// rawElement consumes the element currently open and returns it re-encoded,
// so a body the reader does not model yet survives round-tripping.
func rawElement(dec *xml.Decoder, se xml.StartElement) ([]byte, error) {
	var buf bytes.Buffer
	enc := xml.NewEncoder(&buf)
	if err := enc.EncodeToken(se.Copy()); err != nil {
		return nil, err
	}
	depth := 1
	for depth > 0 {
		tok, err := dec.Token()
		if err == io.EOF {
			return nil, io.ErrUnexpectedEOF
		}
		if err != nil {
			return nil, err
		}
		switch tok.(type) {
		case xml.StartElement:
			depth++
		case xml.EndElement:
			depth--
		}
		if depth == 0 {
			break
		}
		if err := enc.EncodeToken(xml.CopyToken(tok)); err != nil {
			return nil, err
		}
	}
	if err := enc.EncodeToken(xml.EndElement{Name: se.Name}); err != nil {
		return nil, err
	}
	if err := enc.Flush(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func hasAttr(se xml.StartElement, name string) bool {
	for _, a := range se.Attr {
		if a.Name.Local == name {
			return true
		}
	}
	return false
}

func attr(se xml.StartElement, name string) string {
	for _, a := range se.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

func atoi(s string) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return 0
	}
	return n
}

// lineIndex maps a byte offset in the source to a 1-based line number, so
// routines and rungs report where they came from.
type lineIndex struct{ nl []int }

func newLineIndex(src []byte) *lineIndex {
	var nl []int
	for i, b := range src {
		if b == '\n' {
			nl = append(nl, i)
		}
	}
	return &lineIndex{nl: nl}
}

func (l *lineIndex) at(off int64) int {
	if l == nil {
		return 0
	}
	return sort.SearchInts(l.nl, int(off)) + 1
}

// paramDim is a Parameter's array size. A Parameter carries it as
// Dimensions, as a Tag does (and as the Logix writer writes it); a
// Member as Dimension. Either is read.
func paramDim(se xml.StartElement) int {
	if d := attr(se, "Dimensions"); d != "" {
		return atoi(d)
	}
	return atoi(attr(se, "Dimension"))
}
