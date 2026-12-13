package diff

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// A TIMER's scan state is masked on both sides before they are compared:
// the EN, TT and DN bits of its Decorated data, and the whole first word
// of its L5K data (the control word: EN, TT and DN in bits 31 to 29, and
// in bits 0 to 28 the controller's internal timing state). The writer
// cannot know them: they are what the logic did on the controller's last
// scans, and a download goes through Program mode, where the prescan
// resets a TON's anyway. PRE and ACC stay compared in both forms, and so
// does every other type's status (a COUNTER's CU, CD, DN, OV and UN are
// compared as they are).
//
// The mask finds a TIMER by its type wherever it is: a TIMER tag, an
// element of a TIMER array of any dimensions, or a member of a UDT (a
// TIMER member, an element of a TIMER array member, a member of a nested
// UDT). In the Decorated form the TIMER says so itself (<Structure
// DataType="TIMER">). In the L5K form only the layout says where a TIMER
// is, so the mask follows the document's own UDT definitions, in the
// layout Logix Designer exports (one element per member, in order, a BOOL
// member its own element, a struct member a nested list, an array a flat
// list of its elements). Where the L5K text is not that shape (a UDT with
// a Hidden host or a BIT member, an Add-On Instruction instance, an
// element count that does not match the type), it is left exactly as it
// is, so the comparison there is the exact one, as before.

// reTimerDecorated is one Decorated TIMER: a TIMER holds no structure of
// its own, so the first closing tag of its kind ends it.
var reTimerDecorated = regexp.MustCompile(`(?s)(<(Structure|StructureMember)\b[^>]*\bDataType="TIMER"[^>]*>)(.*?)(</(?:Structure|StructureMember)>)`)

// reTimerStatus is a TIMER's EN, TT or DN in its Decorated data.
var reTimerStatus = regexp.MustCompile(`(<DataValueMember\s+Name="(?:EN|TT|DN)"[^>]*?\bValue=")[^"]*(")`)

// maskTimerDecorated sets every Decorated TIMER's EN, TT and DN to 0.
func maskTimerDecorated(src []byte) []byte {
	return reTimerDecorated.ReplaceAllFunc(src, func(m []byte) []byte {
		return reTimerStatus.ReplaceAll(m, []byte("${1}0${2}"))
	})
}

// reL5KHolder is a tag-like element that can carry L5K data: a tag, an
// Add-On Instruction's local tag or parameter. A self-closing one has no
// data, and is not matched.
var reL5KHolder = regexp.MustCompile(`(?s)<(Tag|LocalTag|Parameter)\b([^>]*[^/])>(.*?)</(?:Tag|LocalTag|Parameter)>`)

// reL5KData is the L5K data inside one.
var reL5KData = regexp.MustCompile(`(?s)(<(?:Data|DefaultData)\s+Format="L5K"\s*>\s*<!\[CDATA\[)(.*?)(\]\]>)`)

var (
	reAttrDataType   = regexp.MustCompile(`\bDataType="([^"]*)"`)
	reAttrDimensions = regexp.MustCompile(`\bDimensions="([^"]*)"`)
)

// maskTimers masks the scan state of every TIMER in src (the Decorated
// form and, through types, the document's own UDTs, the L5K form).
func maskTimers(src []byte, types []*l5x.DataType) []byte {
	src = maskTimerDecorated(src)
	udts := map[string]*l5x.DataType{}
	for _, d := range types {
		udts[strings.ToLower(d.Name)] = d
	}
	return reL5KHolder.ReplaceAllFunc(src, func(m []byte) []byte {
		sub := reL5KHolder.FindSubmatch(m)
		dt := reAttrDataType.FindSubmatch(sub[2])
		if dt == nil {
			return m
		}
		var dims []int
		if d := reAttrDimensions.FindSubmatch(sub[2]); d != nil {
			var ok bool
			if dims, ok = dimensions(string(d[1])); !ok {
				return m
			}
		}
		return reL5KData.ReplaceAllFunc(m, func(d []byte) []byte {
			p := reL5KData.FindSubmatch(d)
			masked, ok := maskL5K(string(p[2]), string(dt[1]), dims, udts)
			if !ok {
				return d
			}
			return []byte(string(p[1]) + masked + string(p[3]))
		})
	})
}

// dimensions reads a Dimensions attribute ("4", "2 2", "2,3,4").
func dimensions(s string) ([]int, bool) {
	var out []int
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ' ' || r == ',' }) {
		n, err := strconv.Atoi(f)
		if err != nil || n < 0 {
			return nil, false
		}
		out = append(out, n)
	}
	return out, true
}

// l5kNode is one value of L5K data: a list, or a scalar at text[start:end].
type l5kNode struct {
	list       bool
	kids       []*l5kNode
	start, end int
}

// maskL5K is text, a value of type dataType with dims (nil: a scalar),
// with every TIMER's control word set to 0; ok is false when the text is
// not the shape the type gives, and then nothing is masked.
func maskL5K(text, dataType string, dims []int, udts map[string]*l5x.DataType) (string, bool) {
	root, ok := parseL5K(text)
	if !ok {
		return text, false
	}
	var words []*l5kNode
	if !timerWords(root, dataType, dims, udts, &words, 0) {
		return text, false
	}
	if len(words) == 0 {
		return text, true
	}
	var b strings.Builder
	at := 0
	for _, w := range words {
		b.WriteString(text[at:w.start])
		b.WriteString("0")
		at = w.end
	}
	b.WriteString(text[at:])
	return b.String(), true
}

// timerWords collects, in text order, the control word of every TIMER in
// n, a value of dataType with dims; false when n is not that shape.
func timerWords(n *l5kNode, dataType string, dims []int, udts map[string]*l5x.DataType, out *[]*l5kNode, depth int) bool {
	if depth > 32 {
		return false
	}
	if len(dims) > 0 {
		count := 1
		for _, d := range dims {
			count *= d
		}
		if !n.list || len(n.kids) != count {
			return false
		}
		for _, k := range n.kids {
			if !timerWords(k, dataType, nil, udts, out, depth+1) {
				return false
			}
		}
		return true
	}
	if strings.EqualFold(dataType, "TIMER") {
		if !n.list || len(n.kids) != 3 {
			return false
		}
		for _, k := range n.kids {
			if k.list {
				return false
			}
		}
		*out = append(*out, n.kids[0])
		return true
	}
	u := udts[strings.ToLower(dataType)]
	if u == nil {
		// An atomic, or a type whose layout is not here (a predefined
		// type, an Add-On Instruction): nothing of it is masked.
		return true
	}
	if !n.list || len(n.kids) != len(u.Members) {
		return false
	}
	for i, m := range u.Members {
		if m.Hidden || strings.EqualFold(m.DataType, "BIT") {
			return false
		}
		var md []int
		if m.Dimension > 0 {
			md = []int{m.Dimension}
		}
		if !timerWords(n.kids[i], m.DataType, md, udts, out, depth+1) {
			return false
		}
	}
	return true
}

// parseL5K reads L5K data: lists in [ ], scalars between commas, strings
// in ' ' with $ escapes. ok is false for anything else.
func parseL5K(s string) (*l5kNode, bool) {
	i := 0
	skipSpace := func() {
		for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\r' || s[i] == '\n') {
			i++
		}
	}
	var value func(depth int) (*l5kNode, bool)
	value = func(depth int) (*l5kNode, bool) {
		if depth > 64 {
			return nil, false
		}
		skipSpace()
		if i >= len(s) {
			return nil, false
		}
		if s[i] == '[' {
			i++
			n := &l5kNode{list: true}
			skipSpace()
			if i < len(s) && s[i] == ']' {
				i++
				return n, true
			}
			for {
				k, ok := value(depth + 1)
				if !ok {
					return nil, false
				}
				n.kids = append(n.kids, k)
				skipSpace()
				if i >= len(s) {
					return nil, false
				}
				if s[i] == ',' {
					i++
					continue
				}
				if s[i] == ']' {
					i++
					return n, true
				}
				return nil, false
			}
		}
		start := i
		if s[i] == '\'' {
			i++
			for i < len(s) && s[i] != '\'' {
				if s[i] == '$' {
					i++
				}
				i++
			}
			if i >= len(s) {
				return nil, false
			}
			i++
			return &l5kNode{start: start, end: i}, true
		}
		for i < len(s) && s[i] != ',' && s[i] != ']' && s[i] != '[' && s[i] != ' ' && s[i] != '\t' && s[i] != '\r' && s[i] != '\n' {
			i++
		}
		if i == start {
			return nil, false
		}
		return &l5kNode{start: start, end: i}, true
	}
	n, ok := value(0)
	if !ok {
		return nil, false
	}
	skipSpace()
	return n, ok && i == len(s)
}

// typesOf is a document's UDTs (nil for one without a controller).
func typesOf(f *l5x.File) []*l5x.DataType {
	if f == nil || f.Controller == nil {
		return nil
	}
	return f.Controller.DataTypes
}
