// Package scl reads one block of an S7-1500 program into declarations and
// statements: from TIA Portal's XML export of it (SimaticML, ReadXML), or
// from SCL source as siemens/writer writes it (ReadSource). Diff says
// whether two blocks are the same, whichever way each was read
// (docs/design/context-map.md, the Siemens target).
//
// The rule is "read it all, or say what was not read". An element, an
// attribute or a construct the reader does not know is a *NotReadError
// that names the block and the line, and no block comes with it: a change
// someone made in TIA is never dropped in silence. What is left out on
// purpose is little, and each rule says so where it is applied:
//
//   - layout (blanks, line breaks), the export's own ids and dates, and
//     the language TIA files a declaration's comment under;
//   - what TIA derives: the members of a data type or a block repeated
//     below each use of it, and the start information an OB's own system
//     adds to its inputs. Start values set there are read;
//   - the spelling TIA does not keep (Diff).
//
// The words stay Siemens'. Turning a statement back into ST is not done
// here, and expressions stay tokens.
//
// The package imports only the standard library: it judges the Siemens side
// as TIA has it, never through the writer it is compared with.
package scl

import (
	"fmt"
	"strings"
)

// Kind is what a block is.
type Kind string

const (
	FunctionBlock Kind = "FB"
	Function      Kind = "FC"
	Organization  Kind = "OB"
	GlobalDB      Kind = "DB"
	InstanceDB    Kind = "instance DB"
	DataType      Kind = "PLC data type"
)

// Block is one block or PLC data type.
type Block struct {
	Kind    Kind
	Name    string
	Version string
	// Title is the block's title as TIA holds it. TIA keeps the quotes of
	// an SCL source's TITLE line as part of the text.
	Title string
	// InstanceOf names an instance DB's function block.
	InstanceOf string
	// Sections are the declarations, empty sections left out. An instance
	// DB read from source has none: its members are its function block's.
	Sections []Section
	// Starts are the start values, by member. In an instance DB they are
	// the ones set in the DB itself: TIA's export does not repeat the
	// function block's.
	Starts []Start
	// Attrs are the attributes at a value the writer never writes (an
	// author, a member hidden from HMI). Diff compares them.
	Attrs []Attr
	// Info is what TIA holds and SCL source cannot say: the block number,
	// an OB's cycle in microseconds. Diff does not compare it.
	Info map[string]string
	// Body is the code, layout left out and comments kept.
	Body []Token
	// Stmts is Body as statements: every token is in exactly one.
	Stmts []Stmt

	starts     map[string]int // where a path is in Starts, while reading
	fromSource bool
}

// Section is one declaration section, named as TIA's export names it: Input,
// Output, InOut, Static, Temp, Constant, Return, or None for a PLC data type.
type Section struct {
	Name    string
	Members []Member
}

// Member is one declared name.
type Member struct {
	Name string
	// Type is the data type, letters outside quotes in capitals:
	// ARRAY[1..3] OF "naut_Motor".
	Type string
	// Version is the library version of an instruction's instance type
	// (TON_TIME, 1.0), or "" where the source does not say.
	Version string
	Retain  bool
	Comment string
	Members []Member // a STRUCT's
}

// Start is one start value. Path is the member's, its array indices last
// and together: r[1].hist[2] is r.hist[1,2], as TIA's export gives them.
type Start struct {
	Path, Value string
}

// Attr is an attribute at a value the writer never writes. Path is the
// member's, or "" for the block's own.
type Attr struct {
	Path, Name, Value string
}

// TokenKind is what a token is.
type TokenKind int

const (
	Local   TokenKind = iota + 1 // #name, a variable or constant of the block
	Global                       // "name", a block or data block
	Ident                        // a member, a parameter, an instruction
	Const                        // a constant; a sign before it is an Op, but not one after a type (LINT#-5)
	Op                           // an operator, bracket, separator or slice (%X3)
	Keyword                      // IF, THEN, ...
	Comment                      // //text or (*text*), its marks included
)

// Token is one word of the code. Text has no # or quotes for a name, and
// keywords and constants in capitals (text in a string as it is).
type Token struct {
	Kind TokenKind
	Text string
	// Line counts as TIA's editor and its compile messages do: 1 is the
	// line after BEGIN's own, which SCL source leaves empty when BEGIN
	// stands alone. So it is one more than the lines counted below BEGIN.
	Line int
}

func (t Token) String() string {
	switch t.Kind {
	case Local:
		return "#" + quoted(t.Text)
	case Global:
		return `"` + t.Text + `"`
	}
	return t.Text
}

func (t Token) is(k TokenKind, text string) bool { return t.Kind == k && t.Text == text }

// NotReadError says what the reader could not read, and where. The block it
// was found in is not read at all.
type NotReadError struct {
	Block string
	Line  int    // the line of the code (Token.Line), or 0 outside it
	What  string // what was found
}

func (e *NotReadError) Error() string {
	where := "the block"
	if e.Block != "" {
		where = fmt.Sprintf("%q", e.Block)
	}
	if e.Line > 0 {
		where += fmt.Sprintf(" line %d", e.Line)
	}
	return "scl: not read: " + where + ": " + e.What
}

// stop carries a *NotReadError up to ReadXML or ReadSource.
type stop struct{ err *NotReadError }

func fail(line int, format string, a ...any) {
	panic(stop{&NotReadError{Line: line, What: fmt.Sprintf(format, a...)}})
}

// read runs f on a new block and returns the block, or what stopped it.
func read(f func(b *Block)) (b *Block, err error) {
	b = &Block{Info: map[string]string{}}
	defer func() {
		if r := recover(); r != nil {
			s, ok := r.(stop)
			if !ok {
				panic(r)
			}
			s.err.Block = b.Name
			b, err = nil, s.err
		}
	}()
	f(b)
	b.starts = nil
	return b, nil
}

func (b *Block) section(name string) *Section {
	for i := range b.Sections {
		if b.Sections[i].Name == name {
			return &b.Sections[i]
		}
	}
	b.Sections = append(b.Sections, Section{Name: name})
	return &b.Sections[len(b.Sections)-1]
}

// setStart gives path a start value, in place of one it had: a data block's
// BEGIN part comes after its declarations.
func (b *Block) setStart(path, value string) {
	if i, ok := b.starts[path]; ok {
		b.Starts[i].Value = value
		return
	}
	if b.starts == nil {
		b.starts = map[string]int{}
	}
	b.starts[path] = len(b.Starts)
	b.Starts = append(b.Starts, Start{path, value})
}

// fold puts s in capitals, except what stands in quotes: text in '...'
// ($ escapes the next character), names in "...".
func fold(s string) string {
	var b strings.Builder
	var in rune
	esc := false
	for _, r := range s {
		switch {
		case esc:
			esc = false
		case in == '\'' && r == '$':
			esc = true
		case in != 0:
			if r == in {
				in = 0
			}
		case r == '\'' || r == '"':
			in = r
		case r >= 'a' && r <= 'z':
			r -= 'a' - 'A'
		}
		b.WriteRune(r)
	}
	return b.String()
}

// quoted puts a name that is not a plain identifier in quotes.
func quoted(s string) string {
	for i, r := range s {
		if !(letter(r) || i > 0 && digit(r)) {
			return `"` + s + `"`
		}
	}
	return s
}

func join(path, name string) string {
	if path == "" {
		return quoted(name)
	}
	return path + "." + quoted(name)
}
