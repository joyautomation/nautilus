package diff

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// A TIMER's internal timing state is masked on both sides before they are
// compared: bits 0 to 28 of the first word of its L5K data, the control
// word. The controller keeps them for itself while the timer times, so no
// project can say what they hold. Bits 31 to 29 are EN, TT and DN and stay
// compared, in both forms: the writer carries them from the project's
// inits, and a retentive timer keeps DN through a mode change. PRE and ACC
// stay compared, and so does every other type's control word.
//
// The mask finds a TIMER by its type wherever it is: a TIMER tag, an
// element of a TIMER array of any dimensions, or a member of a UDT (a
// TIMER member, an element of a TIMER array member, a member of a nested
// UDT). In the L5K form only the layout says where a TIMER is, so the mask
// follows the document's own UDT definitions, in the layout Logix Designer
// exports (one element per member, in order, a BOOL member its own
// element, a struct member a nested list, an array a flat list of its
// elements). Where the L5K text is not that shape (a UDT with a Hidden
// host or a BIT member, an Add-On Instruction instance, an element count
// that does not match the type, a control word that is not a 32-bit
// decimal), it is left exactly as it is, so the comparison there is the
// exact one, as before.

// timingState is the control word's bits 0 to 28.
const timingState = 1<<29 - 1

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

// maskTimers masks the timing state of every TIMER in src's L5K data,
// following types, the document's own UDTs.
func maskTimers(src []byte, types []*l5x.DataType) []byte {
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

// l5kNode is one value of L5K data, at text[start:end]: a list (its
// brackets included), or a scalar.
type l5kNode struct {
	list       bool
	kids       []*l5kNode
	start, end int
}

// maskL5K is text, a value of type dataType with dims (nil: a scalar),
// with every TIMER's timing state (its control word's bits 0 to 28) set to
// 0; ok is false when the text is not the shape the type gives, and then
// nothing is masked.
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
		v, err := strconv.ParseInt(text[w.start:w.end], 10, 32)
		if err != nil {
			return text, false
		}
		b.WriteString(text[at:w.start])
		b.WriteString(strconv.Itoa(int(int32(v) &^ timingState)))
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
			n := &l5kNode{list: true, start: i}
			i++
			skipSpace()
			if i < len(s) && s[i] == ']' {
				i++
				n.end = i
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
					n.end = i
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

// aoisOf is a document's Add-On Instructions (nil without a controller).
func aoisOf(f *l5x.File) []*l5x.AddOnInstruction {
	if f == nil || f.Controller == nil {
		return nil
	}
	return f.Controller.AOIs
}

// An Add-On Instruction instance's EnableIn and EnableOut are scan status,
// as a TIMER's timing state is: the controller sets them as the instruction
// scans (EnableIn follows the rung, EnableOut what the logic leaves), so no
// project can say what they hold. They are set to 0 on both sides, in the
// instance's Decorated data only; every other member of the instance, and
// every other type's member of that name, is compared as it is. (The L5K
// spelling of the two is not masked; the one place that reads it past them,
// an AOI local's packed default, leaves their bits out: packedSays.)

var (
	reDecoratedHolder = regexp.MustCompile(`(?s)<(Tag|LocalTag)\b([^>]*[^/])>(.*?)</(?:Tag|LocalTag)>`)
	reDecoratedToken  = regexp.MustCompile(`<(?:Structure|StructureMember)\b[^>]*[^/]>|</(?:Structure|StructureMember)>|<DataValueMember\b[^>]*>`)
	reEnableName      = regexp.MustCompile(`\bName="Enable(?:In|Out)"`)
	reValueAttr       = regexp.MustCompile(`\bValue="[^"]*"`)
)

// maskAOIEnable sets EnableIn and EnableOut to 0 in the Decorated data of
// every instance of one of aois (Add-On Instruction names, any case).
func maskAOIEnable(src []byte, aois map[string]bool) []byte {
	if len(aois) == 0 {
		return src
	}
	return reDecoratedHolder.ReplaceAllFunc(src, func(m []byte) []byte {
		sub := reDecoratedHolder.FindSubmatch(m)
		dt := reAttrDataType.FindSubmatch(sub[2])
		if dt == nil || !aois[strings.ToLower(string(dt[1]))] {
			return m
		}
		// Only the instance's own members: those directly in its top
		// <Structure> (an array's, in each <Element>). A member of a UDT
		// member of that name is data, and is compared.
		depth := 0
		return reDecoratedToken.ReplaceAllFunc(m, func(e []byte) []byte {
			switch {
			case e[1] == 'S': // <Structure…> or <StructureMember…>
				depth++
			case e[1] == '/':
				depth--
			case depth == 1 && reEnableName.Match(e):
				return reValueAttr.ReplaceAll(e, []byte(`Value="0"`))
			}
			return e
		})
	})
}

// aoiNamesOf is the Add-On Instruction names of files, lower-cased.
func aoiNamesOf(files ...*l5x.File) map[string]bool {
	out := map[string]bool{}
	for _, f := range files {
		if f == nil || f.Controller == nil {
			continue
		}
		for _, a := range f.Controller.AOIs {
			out[strings.ToLower(a.Name)] = true
		}
	}
	return out
}

// parseAOIMasked parses src with its AOI instances' EnableIn/EnableOut
// masked (maskAOIEnable), and returns the masked text too. names are the
// Add-On Instructions to mask beyond src's own.
func parseAOIMasked(src []byte, names map[string]bool) (*l5x.File, []byte, error) {
	f, err := l5x.Parse(src)
	if err != nil {
		return nil, src, err
	}
	all := aoiNamesOf(f)
	for k := range names {
		all[k] = true
	}
	masked := maskAOIEnable(src, all)
	if string(masked) == string(src) {
		return f, src, nil
	}
	f, err = l5x.Parse(masked)
	return f, masked, err
}
