// Package stgen builds IEC 61131-3 Structured Text type declarations
// functionally in Go and renders them to ST source. It is codegen, not a
// parallel type system: the output is ordinary ST text you commit and
// compile, so the compiler stays the single source of truth and generated
// types work with the LSP, online edits, and pull like any hand-written
// type. Use it to turn a schema — device UDTs, a data dictionary, a config —
// into ST programmatically.
//
//	motor := stgen.Struct("Motor",
//	    stgen.Field("Running", stgen.BOOL),
//	    stgen.Field("Speed", stgen.REAL),
//	    stgen.Field("Faults", stgen.ArrayOf(stgen.INT, 0, 9)),
//	    stgen.Field("Cmd", stgen.Ref("MotorCmd")),
//	)
//	src, err := stgen.Render(motorCmd, motor) // dependency-ordered TYPE block
//
// Render validates its output by compiling it, so a malformed name or a
// dangling type reference is a returned error, never bad ST on disk.
package stgen

import (
	"fmt"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/lang/st"
)

// Type is an ST type expression: an elementary type, an array, or a
// reference to a named type (another struct).
type Type interface{ render() string }

// elementary is a built-in scalar type name.
type elementary string

func (e elementary) render() string { return string(e) }

// Elementary IEC types.
const (
	BOOL   = elementary("BOOL")
	SINT   = elementary("SINT")
	INT    = elementary("INT")
	DINT   = elementary("DINT")
	LINT   = elementary("LINT")
	USINT  = elementary("USINT")
	UINT   = elementary("UINT")
	UDINT  = elementary("UDINT")
	ULINT  = elementary("ULINT")
	BYTE   = elementary("BYTE")
	WORD   = elementary("WORD")
	DWORD  = elementary("DWORD")
	LWORD  = elementary("LWORD")
	REAL   = elementary("REAL")
	LREAL  = elementary("LREAL")
	TIME   = elementary("TIME")
	STRING = elementary("STRING")
)

// arrayType is a fixed IEC array with explicit bounds.
type arrayType struct {
	elem   Type
	lo, hi int
}

func (a arrayType) render() string {
	return fmt.Sprintf("ARRAY [%d..%d] OF %s", a.lo, a.hi, a.elem.render())
}

// ArrayOf builds an array type over [lo..hi] (IEC arrays may start at any
// bound). For a plain 0-based array of n elements use ArrayOf(elem, 0, n-1).
func ArrayOf(elem Type, lo, hi int) Type { return arrayType{elem: elem, lo: lo, hi: hi} }

// namedRef references another declared type by name (a nested UDT).
type namedRef string

func (r namedRef) render() string { return string(r) }

// Ref references a named type — typically another struct in the same Render
// call. The reference resolves at Render time; a dangling one is an error.
func Ref(name string) Type { return namedRef(name) }

// FieldDef is one member of a struct: a name, a type, and an optional
// initial-value literal rendered verbatim (e.g. "5", "2.0", "TRUE").
// Comment, when set, is rendered as the declaration's trailing
// (* … *) comment — the IEC habit for documenting a member, and where a
// Logix UDT member's description lands on import.
type FieldDef struct {
	Name    string
	Type    Type
	Init    string
	Comment string
	// Pragma, when set, is a pragma comment on the line above the member
	// (`(* Pragma *)`), for a target that reads attributes there.
	Pragma string
}

// Field builds a struct member.
func Field(name string, t Type) FieldDef { return FieldDef{Name: name, Type: t} }

// FieldInit builds a struct member with an initial value (raw ST literal).
func FieldInit(name string, t Type, init string) FieldDef {
	return FieldDef{Name: name, Type: t, Init: init}
}

// StructDef is a named UDT under construction. Comment, when set, is
// rendered as a trailing comment on the `Name : STRUCT` line.
type StructDef struct {
	Name string
	// Base, when set, is the struct this one extends: `STRUCT EXTENDS
	// Base`. Fields are only the new members; the base's come first once
	// the compiler flattens it.
	Base    string
	Fields  []FieldDef
	Comment string
	// Pragma, when set, is a pragma comment on the line above the type
	// (`(* Pragma *)`), for a target that reads attributes there.
	Pragma string
}

// Struct builds a UDT from ordered fields.
func Struct(name string, fields ...FieldDef) *StructDef {
	return &StructDef{Name: name, Fields: fields}
}

// AddField appends a field, returning the struct for chaining — handy when
// building a struct in a loop.
func (s *StructDef) AddField(f FieldDef) *StructDef {
	s.Fields = append(s.Fields, f)
	return s
}

// renderBody renders "  Name : STRUCT ... END_STRUCT;" at two-space indent.
func (s *StructDef) renderBody() string {
	var b strings.Builder
	extends := ""
	if s.Base != "" {
		extends = " EXTENDS " + s.Base
	}
	if s.Pragma != "" {
		fmt.Fprintf(&b, "  (* %s *)\n", s.Pragma)
	}
	fmt.Fprintf(&b, "  %s : STRUCT%s%s\n", s.Name, extends, trailingComment(s.Comment, "  "))
	for _, f := range s.Fields {
		b.WriteString(f.render("    "))
	}
	b.WriteString("  END_STRUCT;\n")
	return b.String()
}

// render is the field's declaration line at the given indent.
func (f FieldDef) render(indent string) string {
	init := ""
	if f.Init != "" {
		init = " := " + f.Init
	}
	lead := ""
	if f.Pragma != "" {
		lead = indent + "(* " + f.Pragma + " *)\n"
	}
	return fmt.Sprintf("%s%s%s : %s%s;%s\n", lead, indent, f.Name, f.Type.render(), init, trailingComment(f.Comment, indent))
}

// trailingComment renders free text as a trailing " (* … *)" comment, ""
// for none. A comment delimiter inside the text is broken up ("* )"), so
// the text can never end the comment early or open a nested one; a
// multi-line text continues on the following lines, indented past the
// declaration, each line trimmed.
func trailingComment(text, indent string) string {
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if text == "" {
		return ""
	}
	text = strings.ReplaceAll(text, "*)", "* )")
	text = strings.ReplaceAll(text, "(*", "( *")
	lines := strings.Split(text, "\n")
	for i := range lines {
		lines[i] = strings.TrimSpace(lines[i])
		if i > 0 && lines[i] != "" {
			lines[i] = indent + "   " + lines[i]
		}
	}
	return " (* " + strings.Join(lines, "\n") + " *)"
}

// Render emits a TYPE … END_TYPE block for the given structs, ordered so a
// struct is declared before any struct that references it, then validates the
// result by compiling it. An empty input yields "". Errors on a dependency
// cycle (IEC UDTs must be acyclic) or if the generated ST fails to compile
// (bad identifier, dangling Ref).
func Render(structs ...*StructDef) (string, error) { return RenderWith(nil, structs...) }

// EnumDef is an IEC enumerated type, TYPE Mode : (Idle := 0, Run := 10);.
type EnumDef struct {
	Name    string
	Members []EnumMember
}

// EnumMember is one named value of an EnumDef.
type EnumMember struct {
	Name  string
	Value int64
}

// AliasDef is a type declared as another, elementary one: TYPE Name :
// STRING; END_TYPE. Comment, when set, is its trailing comment.
type AliasDef struct {
	Name    string
	Type    Type
	Comment string
}

// RenderWith is Render with enumerations: they are declared first, in the
// order given, so a struct's field may refer to one by Ref.
func RenderWith(enums []*EnumDef, structs ...*StructDef) (string, error) {
	return RenderAll(enums, nil, structs...)
}

// RenderAll is RenderWith with aliases, declared after the enumerations
// and before the structs, in the order given: an alias names an elementary
// type, so a struct's field may refer to one by Ref.
func RenderAll(enums []*EnumDef, aliases []*AliasDef, structs ...*StructDef) (string, error) {
	if len(structs) == 0 && len(enums) == 0 && len(aliases) == 0 {
		return "", nil
	}
	ordered, err := topoSort(structs)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("TYPE\n")
	for _, e := range enums {
		fmt.Fprintf(&b, "  %s : (", e.Name)
		for i, m := range e.Members {
			if i > 0 {
				b.WriteString(", ")
			}
			fmt.Fprintf(&b, "%s := %d", m.Name, m.Value)
		}
		b.WriteString(");\n")
	}
	for _, a := range aliases {
		fmt.Fprintf(&b, "  %s : %s;%s\n", a.Name, a.Type.render(), trailingComment(a.Comment, "  "))
	}
	for _, s := range ordered {
		b.WriteString(s.renderBody())
	}
	b.WriteString("END_TYPE\n")
	src := b.String()
	if err := validate(src); err != nil {
		return "", fmt.Errorf("stgen: generated ST is invalid: %w", err)
	}
	return src, nil
}

// VarBlock renders a variable block of the given kind (e.g. "VAR_EXTERNAL",
// "VAR") from fields. It is not validated on its own — it has meaning only
// inside a POU — but pairs with Render for a scaffold's declarations.
func VarBlock(kind string, fields ...FieldDef) string {
	var b strings.Builder
	b.WriteString(kind + "\n")
	for _, f := range fields {
		b.WriteString(f.render("  "))
	}
	b.WriteString("END_VAR\n")
	return b.String()
}

// topoSort orders structs dependencies-first by their Ref edges, alphabetical
// among independent peers for stable output. Refs to names not in the set
// (elementary-only or externally-declared) impose no ordering.
func topoSort(structs []*StructDef) ([]*StructDef, error) {
	byName := make(map[string]*StructDef, len(structs))
	for _, s := range structs {
		if _, dup := byName[s.Name]; dup {
			return nil, fmt.Errorf("stgen: duplicate struct %q", s.Name)
		}
		byName[s.Name] = s
	}
	const (
		unseen = iota
		active
		done
	)
	state := make(map[string]int, len(structs))
	var order []*StructDef
	var visit func(s *StructDef, path []string) error
	visit = func(s *StructDef, path []string) error {
		switch state[s.Name] {
		case done:
			return nil
		case active:
			return fmt.Errorf("stgen: type cycle: %s -> %s", strings.Join(path, " -> "), s.Name)
		}
		state[s.Name] = active
		var deps []string
		for n := range byName {
			if s.Base != "" && strings.EqualFold(n, s.Base) {
				deps = append(deps, n)
			}
		}
		for _, f := range s.Fields {
			for _, dep := range refNames(f.Type) {
				if _, ok := byName[dep]; ok {
					deps = append(deps, dep)
				}
			}
		}
		sort.Strings(deps)
		for _, dep := range deps {
			if err := visit(byName[dep], append(path, s.Name)); err != nil {
				return err
			}
		}
		state[s.Name] = done
		order = append(order, s)
		return nil
	}
	names := make([]string, 0, len(structs))
	for n := range byName {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if err := visit(byName[n], nil); err != nil {
			return nil, err
		}
	}
	return order, nil
}

// refNames returns the named-type references a type carries, descending
// through arrays.
func refNames(t Type) []string {
	switch v := t.(type) {
	case namedRef:
		return []string{string(v)}
	case arrayType:
		return refNames(v.elem)
	}
	return nil
}

// validate compiles the generated ST so a bad identifier or dangling Ref
// surfaces as an error instead of invalid source on disk.
func validate(src string) error {
	prog, err := st.Parse(src)
	if err != nil {
		return err
	}
	_, err = st.Lower(prog)
	return err
}
