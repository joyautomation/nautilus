package ld

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/joyautomation/nautilus/lang/st"
)

// Verbatim is a rung kept as another tool's text because nautilus cannot
// carry it yet: the fallback for a Logix rung the importer
// cannot map (a faithful mapping stays the goal). It sits in the RUNG
// header, the rung itself empty:
//
//	RUNG r12 (* @logix verbatim text: 'COP(Src[0],Dst[0],10);', comment: 'copy the recipe', reason: 'COP reads past its source' *)
//
// Each value is an IEC 61131-3 '…' STRING literal ($', $$, $N, …). On top
// of the standard escapes, every `(*` and `*)` in a value is written with
// its star as $2A and every @ as $40, so the value can never end or nest
// the comment it sits in, nor read as another pragma. The vendor's writer
// sends the text back unchanged; every other consumer refuses the rung.
type Verbatim struct {
	Vendor  string // "logix": whose text it is
	Text    string // the rung's text as the vendor wrote it
	Comment string // the rung's own comment there, if any
	Reason  string // why nautilus could not carry it
	// Operands are the nautilus names (base names: a tag, an instance, a
	// variable) the text reads or writes. Every analysis takes each as both
	// read and written; the vendor's writer re-derives them from the text
	// and refuses the rung when they differ, so they cannot drift.
	Operands []string
}

// verbatimKeys are the keys a verbatim pragma takes, in the order Pragma
// writes them.
var verbatimKeys = []string{"text", "operands", "comment", "reason"}

// IsVerbatim reports whether a comment is a verbatim pragma (well formed
// or not): `@logix verbatim` and then the keys, any whitespace between
// the words. It is the one recogniser: logix/pragma.Scan uses it too, so
// no spelling reads as a pragma in one place and as a comment in another.
// Logix is the one vendor whose rungs are kept.
func IsVerbatim(comment string) bool {
	vendor, rest, ok := verbatimHead(comment)
	return ok && vendor == "logix" && (rest == "" || unicode.IsSpace(rune(rest[0])))
}

// looksVerbatimRe is anything that reads as an attempt at the pragma: an
// @ and, after it, the word verbatim (`@logix-verbatim`, `@logix/verbatim`,
// `@ logix verbatim`, `@siemens verbatim`, `kept: @logix verbatim`). A
// rung header comment that matches it and is not the pragma is refused
// (ld.go), never taken for a comment on an empty rung, which every writer
// would write as an empty rung. A header comment that only mentions the
// rule (`see @allow logix/verbatim-rung`) is refused too: the price of
// failing closed.
var looksVerbatimRe = regexp.MustCompile(`(?is)@.*verbatim`)

// textKeyRe is a `text:` key, the verbatim pragma's own. An empty rung
// whose header comment has one is a pragma with a typo (`logix verbatim
// text: …` without the @, `@logix verbatm text: …`), refused (ld.go).
var textKeyRe = regexp.MustCompile(`(?i)\btext\s*:`)

// verbatimHead splits `@logix verbatim …` into the vendor and what follows
// the word verbatim.
func verbatimHead(comment string) (vendor, rest string, ok bool) {
	t := strings.TrimSpace(comment)
	if !strings.HasPrefix(t, "@") {
		return "", "", false
	}
	t = t[1:]
	i := strings.IndexFunc(t, unicode.IsSpace)
	if i <= 0 {
		return "", "", false
	}
	vendor, after := t[:i], strings.TrimLeftFunc(t[i:], unicode.IsSpace)
	if len(after) < len("verbatim") || !strings.EqualFold(after[:len("verbatim")], "verbatim") {
		return "", "", false
	}
	return strings.ToLower(vendor), after[len("verbatim"):], true
}

// ParseVerbatim reads a rung header comment. ok is false when it is not a
// verbatim pragma at all; err says what is wrong with one that is.
func ParseVerbatim(comment string) (v Verbatim, ok bool, err error) {
	if !IsVerbatim(comment) {
		return Verbatim{}, false, nil
	}
	vendor, rest, _ := verbatimHead(comment)
	v.Vendor = vendor
	seen := map[string]bool{}
	s := strings.TrimSpace(rest)
	for s != "" {
		k, after, found := strings.Cut(s, ":")
		k = strings.TrimSpace(k)
		if !found || k == "" {
			return v, true, fmt.Errorf("@logix verbatim: %q is not key: 'value'", s)
		}
		after = strings.TrimLeftFunc(after, unicode.IsSpace)
		if after == "" || after[0] != '\'' {
			return v, true, fmt.Errorf("@logix verbatim: the %s value must be a '…' string", k)
		}
		end := stringEnd(after)
		if end < 0 {
			return v, true, fmt.Errorf("@logix verbatim: the %s value has no closing quote", k)
		}
		if strings.ContainsAny(after[:end], "\r\n") {
			// A header comment's lines are joined with a space, which
			// would change the value: a line break in one is $N.
			return v, true, fmt.Errorf("@logix verbatim: the %s value runs over a line break; write a line break in it as $N", k)
		}
		val := st.UnquoteString(after[1:end], '\'')
		s = strings.TrimSpace(after[end+1:])
		if s != "" {
			if s[0] != ',' {
				return v, true, fmt.Errorf("@logix verbatim: expected a comma after the %s value, found %q", k, s)
			}
			s = strings.TrimSpace(s[1:])
			if s == "" {
				return v, true, fmt.Errorf("@logix verbatim: a trailing comma after the %s value", k)
			}
		}
		if seen[k] {
			return v, true, fmt.Errorf("@logix verbatim: the key %s is given twice", k)
		}
		seen[k] = true
		switch k {
		case "text":
			v.Text = val
		case "operands":
			ops, oerr := parseOperands(val)
			if oerr != nil {
				return v, true, oerr
			}
			v.Operands = ops
		case "comment":
			v.Comment = val
		case "reason":
			v.Reason = val
		default:
			return v, true, fmt.Errorf("@logix verbatim: unknown key %q (the keys are %s)", k, strings.Join(verbatimKeys, ", "))
		}
	}
	switch {
	case strings.TrimSpace(v.Text) == "":
		return v, true, fmt.Errorf("@logix verbatim needs text: '…', the rung as Logix wrote it")
	case strings.TrimSpace(v.Reason) == "":
		return v, true, fmt.Errorf("@logix verbatim needs reason: '…', why nautilus could not carry the rung")
	}
	return v, true, nil
}

// Uses says whether the rung names name: as an operand, or as a name in
// its text (case ignored, as IEC names are).
func (v Verbatim) Uses(name string) bool {
	for _, op := range v.Operands {
		if strings.EqualFold(op, name) {
			return true
		}
	}
	t := v.Text
	for i := 0; i < len(t); {
		if !isIdentStart(t[i]) || (i > 0 && (isIdentPart(t[i-1]) || t[i-1] == '#')) {
			i++
			continue
		}
		j := i + 1
		for j < len(t) && isIdentPart(t[j]) {
			j++
		}
		if strings.EqualFold(t[i:j], name) {
			return true
		}
		i = j
	}
	return false
}

// parseOperands reads `A, B, C`: identifiers, each once (case ignored, as
// IEC names are).
func parseOperands(s string) ([]string, error) {
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	var out []string
	seen := map[string]bool{}
	for _, part := range strings.Split(s, ",") {
		name := strings.TrimSpace(part)
		if !isIdent(name) {
			return nil, fmt.Errorf("@logix verbatim: operand %q is not a name (operands: 'A, B, C' lists the base names the rung reads or writes)", name)
		}
		k := strings.ToUpper(name)
		if seen[k] {
			return nil, fmt.Errorf("@logix verbatim: operand %s is listed twice", name)
		}
		seen[k] = true
		out = append(out, name)
	}
	return out, nil
}

func isIdent(s string) bool {
	if s == "" || !isIdentStart(s[0]) {
		return false
	}
	for i := 1; i < len(s); i++ {
		if !isIdentPart(s[i]) {
			return false
		}
	}
	return true
}

// stringEnd is the index of the quote that closes the '…' literal s opens,
// or -1.
func stringEnd(s string) int {
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '$':
			i++
		case '\'':
			return i
		}
	}
	return -1
}

// Pragma is v as a rung header comment's text (without `(*` and `*)`).
// ParseVerbatim reads it back as v, whatever the text holds.
func (v Verbatim) Pragma() string {
	vendor := v.Vendor
	if vendor == "" {
		vendor = "logix"
	}
	parts := []string{"text: " + quoteVerbatim(v.Text)}
	if len(v.Operands) > 0 {
		parts = append(parts, "operands: "+quoteVerbatim(strings.Join(v.Operands, ", ")))
	}
	if v.Comment != "" {
		parts = append(parts, "comment: "+quoteVerbatim(v.Comment))
	}
	parts = append(parts, "reason: "+quoteVerbatim(v.Reason))
	return "@" + vendor + " verbatim " + strings.Join(parts, ", ")
}

// quoteVerbatim is s as a '…' literal that is safe inside a (* … *)
// comment: no line break, no `(*` or `*)`, no @.
func quoteVerbatim(s string) string {
	q := st.QuoteString(s)
	q = strings.ReplaceAll(q, "(*", "($2A")
	q = strings.ReplaceAll(q, "*)", "$2A)")
	return strings.ReplaceAll(q, "@", "$40")
}

// analysisStmts are what an analysis takes the rung for: each operand
// read and written (`Src := Src`), unconditionally, but a constant of its
// POU only read, which a write would not compile; so it is left out.
func (v Verbatim) analysisStmts(pou string, consts map[string]bool) []string {
	var out []string
	for _, op := range v.Operands {
		if consts[strings.ToUpper(pou)+"\x00"+strings.ToUpper(op)] {
			continue
		}
		out = append(out, op+" := "+op)
	}
	return out
}

// constantNames are the VAR CONSTANT names each POU of src declares, keyed
// by upper-case POU ("" for the PROGRAM) and name.
func constantNames(src string) map[string]bool {
	out := map[string]bool{}
	for _, d := range scanVars(src) {
		if strings.HasSuffix(d.Section, " CONSTANT") {
			out[strings.ToUpper(d.POU)+"\x00"+strings.ToUpper(d.Name)] = true
		}
	}
	return out
}

// AnalysisSource is src with each well-formed verbatim rung written as the
// rung an analysis takes it for: one that reads and writes each operand
// (`RUNG keep { Src := Src; Dst := Dst }`), or an empty rung when it names
// none. Lines and their numbers stay where they were. It is for analysis
// only (`naut check` composing a Logix project's runtime to analyse it),
// never a program anything runs or writes: what the rung does is not this.
// A verbatim pragma that does not parse is left as it is, for Transpile to
// refuse with its reason. changed says whether any rung was rewritten.
func AnalysisSource(src string) (out string, changed bool) {
	if !strings.Contains(strings.ToLower(src), "verbatim") {
		return src, false
	}
	lines := strings.Split(src, "\n")
	stripped := strings.Split(stripComments(src), "\n")
	consts := constantNames(src)
	inLD, pou := false, ""
	for i := 0; i < len(lines); i++ {
		switch {
		case !inLD && fbStartRe.MatchString(stripped[i]):
			pou = fbStartRe.FindStringSubmatch(stripped[i])[1]
		case !inLD && fbEndRe.MatchString(stripped[i]):
			pou = ""
		case !inLD && ldStartRe.MatchString(stripped[i]):
			inLD = true
		case inLD && ldEndRe.MatchString(stripped[i]):
			inLD = false
		case inLD && rungRe.MatchString(stripped[i]):
			hdr, err := parseRungHeader(lines, i)
			if err != nil {
				// Left for Transpile to refuse, as a pragma that does not
				// parse is: the other kept rungs must not be refused first.
				continue
			}
			v, ok, verr := ParseVerbatim(hdr.raw)
			if !ok || verr != nil || hdr.tail != "" {
				i = hdr.endLine
				continue
			}
			loc := rungNameRe.FindStringIndex(lines[i])
			head := strings.TrimRight(lines[i][:loc[1]], " \t")
			if hdr.name == "" {
				// An unnamed rung is named for its line: keep that line's name.
				head += fmt.Sprintf(" rung%d", i+1)
			}
			if as := v.analysisStmts(pou, consts); len(as) > 0 {
				head += " { " + strings.Join(as, "; ") + " }"
			}
			lines[i] = head
			for j := i + 1; j <= hdr.endLine; j++ {
				lines[j] = ""
			}
			changed = true
			i = hdr.endLine
		}
	}
	return strings.Join(lines, "\n"), changed
}
