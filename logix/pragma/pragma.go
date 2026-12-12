// Package pragma reads the (* @logix key: value, ... *) pragma: the Logix
// attributes a declaration has that the language does not model. It sits in
// the Logix target (the context map): the writer reads it, the importer
// writes it, `naut check` validates it. Every other writer and the runtime
// treat it as the comment it is.
//
//	Mode : DINT; (* @logix external-access: "Read Only", radix: Hex *)
//
// A pragma binds to one declaration line: the line it ends on when code
// comes before it, else the very next line. A blank line, or a line with no
// declaration, means it binds to nothing, which is an error: nothing is
// guessed. A pragma next to a multi-name declaration is an error too.
package pragma

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Attrs are the attributes one pragma states. A nil bool or empty string is
// unstated (Logix's own default).
type Attrs struct {
	ExternalAccess string // Read/Write, Read Only, None
	Radix          string
	Required       *bool
	Visible        *bool
	Hidden         *bool
	Constant       *bool
	// FUNCTION_BLOCK only: an Add-On Instruction's definition fields.
	Revision, Vendor, Class string
	// VendorSet says an empty vendor was stated (vendor: "").
	VendorSet bool
}

// Found is one pragma, bound.
type Found struct {
	Attrs
	Line int // the pragma's own line (1-based)
	Col  int
	Bind int // the declaration line it binds to
	// FB is true when it binds to a FUNCTION_BLOCK line.
	FB bool
	// Keys are the keys it states, in order.
	Keys []string
}

// Error is a pragma that cannot be used, with where it is.
type Error struct {
	Line, Col int
	Msg       string
}

func (e Error) Error() string { return fmt.Sprintf("line %d: %s", e.Line, e.Msg) }

var (
	declRe  = regexp.MustCompile(`^\s*([A-Za-z_][A-Za-z0-9_]*(\s*,\s*[A-Za-z_][A-Za-z0-9_]*)*)\s*:([^=]|$)`)
	fbRe    = regexp.MustCompile(`(?i)^\s*FUNCTION_BLOCK\s+[A-Za-z_]`)
	radixes = []string{"Decimal", "Hex", "Binary", "Octal", "ASCII", "Float", "Exponential", "Date/Time", "Date/Time (ns)"}
)

type comment struct {
	text          string
	line, col     int
	endLine       int
	codeBefore    bool // code on the pragma's own line, before it
	codeBeforeTxt string
}

// Scan reads every @logix pragma in src. Pragmas that are well formed and
// bound come back in Found; the rest are errors.
func Scan(src string) ([]Found, []Error) {
	lines := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")
	cs, code := comments(src)
	var out []Found
	var errs []Error
	for _, c := range cs {
		t := strings.TrimSpace(c.text)
		if !strings.HasPrefix(t, "@logix") || (len(t) > 6 && t[6] != ' ' && t[6] != '\t' && t[6] != '\n' && t[6] != '\r') {
			continue
		}
		body := strings.TrimSpace(t[len("@logix"):])
		if !isAttrPragma(body) {
			continue // @logix STRING 20, COPRANGE, MSG.Flags: the importer's other markers
		}
		f := Found{Line: c.line, Col: c.col}
		if err := parseBody(body, &f); err != "" {
			errs = append(errs, Error{c.line, c.col, "@logix: " + err})
			continue
		}
		// Binding: the line the comment ends on, when code comes before it,
		// else the very next line.
		bind := c.endLine
		if !c.codeBefore {
			bind = c.endLine + 1
		}
		if bind-1 >= len(lines) || strings.TrimSpace(code[bind-1]) == "" {
			errs = append(errs, Error{c.line, c.col, "@logix binds to nothing: put it after a declaration on the same line, or on the line directly above it (no blank line between)"})
			continue
		}
		decl := code[bind-1]
		switch {
		case fbRe.MatchString(decl):
			f.FB = true
		case declRe.MatchString(decl):
			if m := declRe.FindStringSubmatch(decl); strings.Contains(m[1], ",") {
				errs = append(errs, Error{c.line, c.col, "@logix next to a declaration of several names (" + strings.TrimSpace(m[1]) + "): declare one name per line to give each its own attributes"})
				continue
			}
		default:
			errs = append(errs, Error{c.line, c.col, "@logix binds to nothing: line " + fmt.Sprint(bind) + " is not a declaration (a member or variable, or FUNCTION_BLOCK)"})
			continue
		}
		f.Bind = bind
		if f.FB {
			if f.ExternalAccess != "" || f.Radix != "" || f.Required != nil || f.Visible != nil || f.Hidden != nil || f.Constant != nil {
				errs = append(errs, Error{c.line, c.col, "@logix on a FUNCTION_BLOCK takes revision, vendor and class only"})
				continue
			}
		} else if f.Revision != "" || f.Vendor != "" || f.Class != "" {
			errs = append(errs, Error{c.line, c.col, "@logix revision, vendor and class go on the FUNCTION_BLOCK line"})
			continue
		}
		out = append(out, f)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Line < out[j].Line })
	return out, errs
}

// ByLine maps a declaration line to the pragma bound to it.
func ByLine(fs []Found) map[int]Found {
	m := map[int]Found{}
	for _, f := range fs {
		m[f.Bind] = f
	}
	return m
}

var attrStartRe = regexp.MustCompile(`^[a-z][a-z-]*(\s*:|\s*$)`)

// isAttrPragma tells this pragma (lower-case key first: `radix: Hex`) from
// the importer's older @logix markers (STRING 20, COPRANGE 0 4, MSG.Flags),
// which the writer reads elsewhere.
func isAttrPragma(body string) bool {
	if attrStartRe.MatchString(body) {
		return true
	}
	first := body
	if i := strings.IndexAny(body, " \t"); i > 0 {
		first = body[:i]
	}
	return knownKeys[first]
}

var knownKeys = map[string]bool{"external-access": true, "radix": true, "required": true, "visible": true, "hidden": true, "constant": true, "revision": true, "vendor": true, "class": true}

// parseBody reads `key: value, key: value`. A value is a bare word or a
// "quoted string".
func parseBody(body string, f *Found) string {
	if body == "" {
		return "needs at least one key (external-access, radix, required, visible, hidden, constant, revision, vendor, class)"
	}
	seen := map[string]bool{}
	for _, part := range splitTop(body) {
		k, v, ok := strings.Cut(part, ":")
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if !ok || k == "" || v == "" {
			return fmt.Sprintf("%q is not key: value", strings.TrimSpace(part))
		}
		if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
			v = v[1 : len(v)-1]
		}
		if seen[k] {
			return "the key " + k + " is given twice"
		}
		seen[k] = true
		f.Keys = append(f.Keys, k)
		switch k {
		case "external-access":
			if v != "Read/Write" && v != "Read Only" && v != "None" {
				return fmt.Sprintf("external-access %q: use Read/Write, Read Only or None", v)
			}
			f.ExternalAccess = v
		case "radix":
			good := false
			for _, r := range radixes {
				good = good || r == v
			}
			if !good {
				return fmt.Sprintf("radix %q: use %s", v, strings.Join(radixes, ", "))
			}
			f.Radix = v
		case "required", "visible", "hidden", "constant":
			b, ok := parseBool(v)
			if !ok {
				return fmt.Sprintf("%s %q: use true or false", k, v)
			}
			switch k {
			case "required":
				f.Required = &b
			case "visible":
				f.Visible = &b
			case "hidden":
				f.Hidden = &b
			case "constant":
				f.Constant = &b
			}
		case "revision":
			f.Revision = v
		case "vendor":
			f.Vendor, f.VendorSet = v, true
		case "class":
			if v != "Standard" && v != "Safety" {
				return fmt.Sprintf("class %q: use Standard or Safety", v)
			}
			f.Class = v
		default:
			return fmt.Sprintf("unknown key %q (known: external-access, radix, required, visible, hidden, constant, revision, vendor, class)", k)
		}
	}
	return ""
}

func parseBool(v string) (bool, bool) {
	switch strings.ToLower(v) {
	case "true":
		return true, true
	case "false":
		return false, true
	}
	return false, false
}

// splitTop splits on commas outside double quotes.
func splitTop(s string) []string {
	var out []string
	in := false
	start := 0
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '"':
			in = !in
		case s[i] == ',' && !in:
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return append(out, s[start:])
}

// comments returns every comment in src with its position, and the source
// per line with comments and string contents blanked (code[i] is line i+1).
func comments(src string) ([]comment, []string) {
	var cs []comment
	var code []string
	var cur strings.Builder
	line, col := 1, 0
	flush := func() { code = append(code, cur.String()); cur.Reset() }
	hasCode := false
	i := 0
	for i < len(src) {
		ch := src[i]
		switch {
		case ch == '\n':
			flush()
			line++
			col = 0
			hasCode = false
			i++
		case ch == '\'':
			// A string literal is code; skip to its end.
			j := i + 1
			for j < len(src) && src[j] != '\'' && src[j] != '\n' {
				if src[j] == '$' && j+1 < len(src) {
					j++
				}
				j++
			}
			if j < len(src) && src[j] == '\'' {
				j++
			}
			cur.WriteString(src[i:j])
			col += j - i
			hasCode = true
			i = j
		case strings.HasPrefix(src[i:], "//"):
			j := i
			for j < len(src) && src[j] != '\n' {
				j++
			}
			cs = append(cs, comment{text: src[i+2 : j], line: line, col: col + 1, endLine: line, codeBefore: hasCode})
			cur.WriteString(strings.Repeat(" ", j-i))
			col += j - i
			i = j
		case strings.HasPrefix(src[i:], "(*"):
			depth, j := 1, i+2
			startLine, startCol, before := line, col+1, hasCode
			var tb strings.Builder
			for j < len(src) && depth > 0 {
				switch {
				case strings.HasPrefix(src[j:], "(*"):
					depth++
					tb.WriteString("(*")
					j += 2
					continue
				case strings.HasPrefix(src[j:], "*)"):
					depth--
					if depth > 0 {
						tb.WriteString("*)")
					}
					j += 2
					continue
				}
				if src[j] == '\n' {
					flush()
					line++
					col = 0
					hasCode = false
				}
				tb.WriteByte(src[j])
				j++
			}
			cs = append(cs, comment{text: tb.String(), line: startLine, col: startCol, endLine: line, codeBefore: before})
			if line == startLine {
				cur.WriteString(strings.Repeat(" ", j-i))
				col += j - i
			}
			i = j
		default:
			cur.WriteByte(ch)
			col++
			if ch != ' ' && ch != '\t' && ch != '\r' {
				hasCode = true
			}
			i++
		}
	}
	flush()
	return cs, code
}

// Text is the pragma's text (inside the comment) for the attributes stated,
// "" when none is. Keys come in a fixed order, so a re-import is identical.
func (a Attrs) Text() string {
	var parts []string
	q := func(s string) string {
		if s == "" || strings.ContainsAny(s, " ,:\"/") {
			return `"` + s + `"`
		}
		return s
	}
	if a.ExternalAccess != "" {
		parts = append(parts, "external-access: "+q(a.ExternalAccess))
	}
	if a.Radix != "" {
		parts = append(parts, "radix: "+q(a.Radix))
	}
	for _, b := range []struct {
		k string
		v *bool
	}{{"required", a.Required}, {"visible", a.Visible}, {"hidden", a.Hidden}, {"constant", a.Constant}} {
		if b.v != nil {
			parts = append(parts, fmt.Sprintf("%s: %t", b.k, *b.v))
		}
	}
	if a.Revision != "" {
		parts = append(parts, "revision: "+q(a.Revision))
	}
	if a.Vendor != "" || a.VendorSet {
		parts = append(parts, "vendor: "+q(a.Vendor))
	}
	if a.Class != "" {
		parts = append(parts, "class: "+q(a.Class))
	}
	if len(parts) == 0 {
		return ""
	}
	return "@logix " + strings.Join(parts, ", ")
}
