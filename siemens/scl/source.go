package scl

import (
	"fmt"
	"strconv"
	"strings"
)

// ReadSource reads one block or PLC data type from SCL source, in the form
// siemens/writer writes it.
func ReadSource(src []byte) (*Block, error) {
	return read(func(b *Block) {
		s := &source{b: b, lexer: lexer{src: strings.TrimPrefix(string(src), "\ufeff"), line: 1}}
		defer func() {
			// Outside the code the line is the file's, which Token.Line
			// is not: it goes into the message.
			if r := recover(); r != nil {
				if e, ok := r.(stop); ok && !s.code {
					e.err.What += fmt.Sprintf(" (line %d of the source)", e.err.Line)
					e.err.Line = 0
				}
				panic(r)
			}
		}()
		b.fromSource = true
		s.advance()
		s.block()
	})
}

type source struct {
	lexer
	b    *Block
	tok  Token // the one being looked at
	raw  string
	code bool // reading the code after BEGIN
}

func (s *source) advance() { s.tok, s.raw = s.next() }

// is reports whether the word w comes, in any case.
func (s *source) is(w string) bool {
	return s.tok.Kind != Const && s.tok.Kind != Comment && strings.EqualFold(s.raw, w)
}

func (s *source) accept(w string) bool {
	if !s.is(w) {
		return false
	}
	s.advance()
	return true
}

func (s *source) want(w string) {
	if !s.accept(w) {
		s.unexpected(w)
	}
}

func (s *source) unexpected(want string) {
	found := s.raw
	if s.tok.Kind == 0 {
		found = "the end of the source"
	}
	fail(s.tok.Line, "%s where %s should be", found, want)
}

var headers = []struct {
	word, end string
	kind      Kind
}{
	{"FUNCTION_BLOCK", "END_FUNCTION_BLOCK", FunctionBlock},
	{"FUNCTION", "END_FUNCTION", Function},
	{"ORGANIZATION_BLOCK", "END_ORGANIZATION_BLOCK", Organization},
	{"DATA_BLOCK", "END_DATA_BLOCK", GlobalDB},
	{"TYPE", "END_TYPE", DataType},
}

func (s *source) block() {
	b := s.b
	end := ""
	for _, h := range headers {
		if s.is(h.word) {
			b.Kind, end = h.kind, h.end
		}
	}
	if end == "" {
		s.unexpected("a block")
	}
	s.advance()
	b.Name = s.name()
	if b.Kind == Function {
		s.want(":")
		b.section("Return").Members = []Member{{Name: "Ret_Val", Type: s.typ()}}
	}
	s.header()
	switch b.Kind {
	case DataType:
		s.want("STRUCT")
		b.section("None").Members = s.members("", "END_STRUCT", false)
		s.want(";")
		s.want(end)
	case GlobalDB:
		if s.tok.Kind == Global {
			b.Kind, b.InstanceOf = InstanceDB, s.name()
		} else {
			s.sections()
		}
		s.want("BEGIN")
		s.starts()
		s.want(end)
	default:
		s.sections()
		if !s.is("BEGIN") {
			s.unexpected("BEGIN")
		}
		s.code = true
		s.line = 1
		s.body(end)
	}
	if s.tok.Kind != 0 {
		s.unexpected("the end of the source")
	}
	var kept []Section
	for _, sec := range b.Sections {
		if len(sec.Members) > 0 {
			kept = append(kept, sec)
		}
	}
	b.Sections = kept
}

func (s *source) header() {
	optimized := s.b.Kind == DataType
	for {
		switch {
		case s.is("TITLE"):
			// To the end of the line and as it stands: TIA keeps the quotes.
			text := s.while(func(r rune) bool { return r != '\n' })
			text, ok := strings.CutPrefix(strings.TrimSpace(text), "=")
			if !ok {
				fail(s.tok.Line, "a TITLE without =")
			}
			s.b.Title = strings.TrimSpace(text)
			s.advance()
		case s.is("VERSION"):
			s.advance()
			s.want(":")
			if s.b.Kind == DataType {
				s.b.Info["HeaderVersion"] = s.raw // TIA keeps none for a data type
			} else {
				s.b.Version = s.raw
			}
			s.advance()
		case s.is("NON_RETAIN"):
			s.advance() // what each member of the export says
		case s.is("{"):
			for _, a := range s.pragma() {
				if a[0] != "S7_Optimized_Access" || a[1] != "TRUE" {
					fail(s.tok.Line, "the attribute %s := '%s'", a[0], a[1])
				}
				optimized = true
			}
		default:
			if !optimized {
				fail(s.tok.Line, "a block without { S7_Optimized_Access := 'TRUE' }")
			}
			return
		}
	}
}

// pragma reads { name := 'value'; ... }, whose { is the current token.
func (s *source) pragma() [][2]string {
	var out [][2]string
	for _, part := range strings.Split(s.upTo("}", true, "a {"), ";") {
		k, v, ok := strings.Cut(part, ":=")
		v = strings.TrimSpace(v)
		if !ok || len(v) < 2 || v[0] != '\'' || v[len(v)-1] != '\'' {
			fail(s.tok.Line, "the attribute %s", strings.TrimSpace(part))
		}
		out = append(out, [2]string{strings.TrimSpace(k), v[1 : len(v)-1]})
	}
	s.advance()
	return out
}

var sectionWords = map[string]string{
	"VAR": "Static", "VAR_INPUT": "Input", "VAR_OUTPUT": "Output", "VAR_IN_OUT": "InOut", "VAR_TEMP": "Temp",
}

func (s *source) sections() {
	for {
		name, ok := sectionWords[strings.ToUpper(s.raw)]
		if !ok {
			return
		}
		s.advance()
		retain := false
		switch {
		case name == "Static" && s.is("CONSTANT"):
			name = "Constant"
			s.advance()
		case s.is("RETAIN"):
			retain = true
			s.advance()
		}
		sec := s.b.section(name)
		more := s.members("", "END_VAR", retain)
		sec.Members = append(sec.Members, more...)
	}
}

// name reads a declared name, in quotes or not.
func (s *source) name() string {
	n := s.raw
	switch s.tok.Kind {
	case Global:
		n = s.tok.Text
	case Ident, Keyword:
	default:
		s.unexpected("a name")
	}
	s.advance()
	return n
}

// members reads declarations up to the word end.
func (s *source) members(path, end string, retain bool) []Member {
	var out []Member
	for !s.accept(end) {
		m := Member{Retain: retain}
		m.Name = s.name()
		p := join(path, m.Name)
		var lib [][2]string
		if s.is("{") {
			lib = s.pragma()
		}
		s.want(":")
		m.Type = s.typ()
		for _, a := range lib {
			switch {
			case a[0] == "InstructionName" && strings.EqualFold(a[1], m.Type):
			case a[0] == "LibVersion":
				m.Version = a[1]
			default:
				fail(s.tok.Line, "%s with the attribute %s := '%s'", p, a[0], a[1])
			}
		}
		if isStruct(m.Type) {
			m.Members = s.members(p, "END_STRUCT", false)
			if len(m.Members) == 0 {
				fail(s.tok.Line, "%s, a STRUCT without members", p)
			}
		}
		if s.accept(":=") {
			s.initial(p, m.Type)
		}
		line := s.tok.Line
		s.want(";")
		if s.tok.Kind == Comment && s.tok.Line == line && strings.HasPrefix(s.tok.Text, "//") {
			m.Comment = strings.TrimSpace(s.tok.Text[2:])
			s.advance()
		}
		out = append(out, m)
	}
	return out
}

// typ reads a data type.
func (s *source) typ() string {
	if s.accept("ARRAY") {
		s.want("[")
		dims := ""
		for {
			lo := s.constant()
			s.want("..")
			dims += lo + ".." + s.constant()
			if s.accept("]") {
				break
			}
			s.want(",")
			dims += ", "
		}
		s.want("OF")
		return "ARRAY[" + dims + "] OF " + s.typ()
	}
	if s.tok.Kind == Global {
		return `"` + s.name() + `"`
	}
	t := strings.ToUpper(s.name())
	if s.accept("[") {
		t += "[" + s.constant() + "]"
		s.want("]")
	}
	return t
}

func (s *source) constant() string {
	sign := ""
	if s.accept("-") {
		sign = "-"
	}
	if s.tok.Kind != Const {
		s.unexpected("a constant")
	}
	v := s.tok.Text
	s.advance()
	return sign + v
}

// maxElements bounds the array a start value is spread over.
const maxElements = 100_000

// initial reads the start value in a declaration: a constant, or for an
// array a list, [1, 2(5)], which TIA's export gives element by element.
func (s *source) initial(path, typ string) {
	if !s.accept("[") {
		s.b.setStart(path, s.constant())
		return
	}
	idx := s.elements(path, typ)
	n := 0
	put := func(v string) {
		if n == len(idx) {
			fail(s.tok.Line, "%s with more start values than elements", path)
		}
		s.b.setStart(path+"["+idx[n]+"]", v)
		n++
	}
	for {
		v := s.constant()
		if s.accept("(") {
			times, err := strconv.Atoi(v)
			if err != nil || times < 1 || times > maxElements {
				fail(s.tok.Line, "%s with %s start values", path, v)
			}
			v = s.constant()
			s.want(")")
			for ; times > 0; times-- {
				put(v)
			}
		} else {
			put(v)
		}
		if s.accept("]") {
			return
		}
		s.want(",")
	}
}

// elements lists the indices of an array type, the last one fastest.
func (s *source) elements(path, typ string) []string {
	dims, _, ok := strings.Cut(strings.TrimPrefix(typ, "ARRAY["), "] OF ")
	if !ok {
		fail(s.tok.Line, "%s, a %s with a list of start values", path, typ)
	}
	out := []string{""}
	for _, d := range strings.Split(dims, ", ") {
		a, z, _ := strings.Cut(d, "..")
		lo, err1 := strconv.ParseInt(a, 10, 32)
		hi, err2 := strconv.ParseInt(z, 10, 32)
		if err1 != nil || err2 != nil || hi < lo || hi-lo+1 > int64(maxElements/len(out)) {
			fail(s.tok.Line, "%s with start values for %s", path, typ)
		}
		var next []string
		for _, o := range out {
			for i := lo; i <= hi; i++ {
				sep := ","
				if o == "" {
					sep = ""
				}
				next = append(next, o+sep+strconv.FormatInt(i, 10))
			}
		}
		out = next
	}
	return out
}

// starts reads a data block's BEGIN part: member := constant;
func (s *source) starts() {
	for s.tok.Kind == Ident || s.tok.Kind == Global || s.tok.Kind == Keyword {
		if s.is("END_DATA_BLOCK") {
			return
		}
		path, idx := "", ""
		for {
			path = join(path, s.name())
			if s.accept("[") {
				for {
					if idx != "" {
						idx += ","
					}
					idx += s.constant()
					if s.accept("]") {
						break
					}
					s.want(",")
				}
			}
			if !s.accept(".") {
				break
			}
		}
		if idx != "" {
			path += "[" + idx + "]"
		}
		s.want(":=")
		s.b.setStart(path, s.constant())
		s.want(";")
	}
}

func (s *source) body(end string) {
	for s.advance(); !s.is(end); s.advance() {
		if s.tok.Kind == 0 {
			s.unexpected(end)
		}
		s.b.Body = append(s.b.Body, s.tok)
	}
	s.b.Stmts = parse(s.b.Body)
	s.advance()
}
