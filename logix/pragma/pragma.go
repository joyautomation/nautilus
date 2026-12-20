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
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/joyautomation/nautilus/lang/ld"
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
	// EnableOut, on a block's ENO output, says the output is the Add-On
	// Instruction's EnableOut: Logix presets it to the rung-in before the
	// logic runs, and the logic may clear it. The importer declares it
	// and presets it (ENO := TRUE in the body, which runs only with EN);
	// the writer writes none of that back and calls the block bare.
	EnableOut bool
	// FUNCTION_BLOCK only: an Add-On Instruction's definition fields.
	Revision, Vendor, Class string
	// VendorSet says an empty vendor was stated (vendor: "").
	VendorSet bool
	// FUNCTION_BLOCK only: the definition's header as an import carried
	// it. An unstated one is the writer's own (generated description,
	// "nautilus", 2026-01-01); Description may be stated empty.
	CreatedBy, CreatedDate, EditedBy, EditedDate, SoftwareRev string
	Description                                               string
	DescriptionSet                                            bool
	// HeaderSet says the header comes from an import: Text() then states
	// all five header keys, and an empty one means the attribute was not
	// in the export (the writer leaves it out, never invents it).
	HeaderSet bool
	// NotCarried, on a STRUCT type, names the members of the controller's
	// type that nautilus has no declaration for ("Hm : Hidden1"); on a
	// FUNCTION_BLOCK, the local tags of the
	// controller's Add-On Instruction that nautilus has no declaration for,
	// with their types: "H : Sealed1, K : Sealed2[4]". The importer states
	// it, and the writer does not write a project that would send the block
	// without them.
	NotCarried string
	// PreOf, on a DINT variable, says the variable stands for the .PRE of
	// that timer or counter instance (t, or Ts[2]): the importer made it
	// from a data instruction that writes t.PRE (#700), and the writer
	// writes t.PRE again where the variable is used, and no tag for it.
	PreOf string
	// ResetRES, on a CTU instance (reset: RES), says the counter's R is
	// written as RES, as the controller's export had it, which clears the
	// count-up bit too: the importer states it where it folds a RES; the
	// writer's own form leaves that bit as the count set it.
	ResetRES bool
	// ResetAfter, on a timer instance (reset: after), says the timer's
	// Reset (its own done bit) is written as the RES rung right after the
	// timer's rung, as the controller's export had it, not ahead of it.
	ResetAfter bool
	// Bit, on a BOOL member of a type, is the bit of the hidden SINT host
	// Studio keeps it in: ZZZZZZZZZZPanel1.0. The importer states it
	// (lang/l5x, BitHosts), and the writer puts the host back.
	Bit string
}

// Found is one pragma, bound.
type Found struct {
	Attrs
	Line int // the pragma's own line (1-based)
	Col  int
	Bind int // the declaration line it binds to
	// FB is true when it binds to a FUNCTION_BLOCK line.
	FB bool
	// Kind is what the declaration is: "fb", "type", "member", "param", "local" or
	// "tag" (a program's own VAR).
	Kind string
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
	// rungHeadRe is a RUNG header up to its header comment.
	rungHeadRe   = regexp.MustCompile(`(?i)^\s*RUNG(\s+[A-Za-z_][A-Za-z0-9_]*)?\s*$`)
	revisionRe   = regexp.MustCompile(`^[0-9]+\.[0-9]+$`)
	declRe       = regexp.MustCompile(`^\s*([A-Za-z_][A-Za-z0-9_]*(\s*,\s*[A-Za-z_][A-Za-z0-9_]*)*)\s*:([^=]|$)`)
	structOpenRe = regexp.MustCompile(`(?i)^\s*[A-Za-z_][A-Za-z0-9_]*\s*:\s*STRUCT\b`)
	fbRe         = regexp.MustCompile(`(?i)^\s*FUNCTION_BLOCK\s+[A-Za-z_]`)
	radixes      = []string{"Decimal", "Hex", "Binary", "Octal", "ASCII", "Float", "Exponential", "Date/Time", "Date/Time (ns)"}
)

type comment struct {
	text       string
	line, col  int
	endLine    int
	codeBefore bool // code on the pragma's own line, before it
	codeAfter  bool // code on the line the comment ends on, after it
}

// Scan reads every @logix pragma in src. Pragmas that are well formed and
// bound come back in Found; the rest are errors.
func Scan(src string) ([]Found, []Error) {
	lines := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")
	cs, code := comments(src)
	ctxs := contexts(code)
	bound := map[int]int{}
	var out []Found
	var errs []Error
	for _, c := range cs {
		t := strings.TrimSpace(c.text)
		// A rung kept as Logix text is read in a RUNG header's comment,
		// and only there (lang/ld): anywhere else nothing reads it.
		// lang/ld's recogniser, before anything else here, so a spelling
		// (any case, any whitespace) is the pragma in both or in neither.
		if ld.IsVerbatim(t) {
			if c.line > len(lines) || !rungHeadRe.MatchString(prefixCols(lines[c.line-1], c.col-1)) {
				errs = append(errs, Error{c.line, c.col, "@logix verbatim is read only as a rung's header comment (RUNG name (* @logix verbatim … *)), the first thing after the rung's name; here nothing reads it"})
			}
			continue
		}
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
		// Binding: the line the declaration is on. Code before the comment
		// on its first line binds there; code after it on its last line
		// binds there; else the very next line. Both is ambiguous.
		var bind int
		switch {
		case c.codeBefore && c.codeAfter:
			errs = append(errs, Error{c.line, c.col, "@logix has code on both sides of it: put it after the declaration, or alone on the line above it"})
			continue
		case c.codeBefore:
			bind = c.line
		case c.codeAfter:
			bind = c.endLine
		default:
			bind = c.endLine + 1
		}
		if bind-1 >= len(lines) || strings.TrimSpace(code[bind-1]) == "" {
			errs = append(errs, Error{c.line, c.col, "@logix binds to nothing: put it after a declaration on the same line, or on the line directly above it (no blank line between)"})
			continue
		}
		decl := code[bind-1]
		if semicolons(decl) > 1 {
			errs = append(errs, Error{c.line, c.col, "@logix next to a line with more than one declaration: declare one name per line to give each its own attributes"})
			continue
		}
		var kind string // "fb", "member", "param", "local"
		switch {
		case fbRe.MatchString(decl):
			f.FB = true
			kind = "fb"
		case declRe.MatchString(decl):
			if m := declRe.FindStringSubmatch(decl); strings.Contains(m[1], ",") {
				errs = append(errs, Error{c.line, c.col, "@logix next to a declaration of several names (" + strings.TrimSpace(m[1]) + "): declare one name per line to give each its own attributes"})
				continue
			}
			kind = ctxs[bind-1]
			if kind == "" && structOpenRe.MatchString(decl) {
				kind = "type" // `Name : STRUCT`, where a TYPE begins
			}
		default:
			errs = append(errs, Error{c.line, c.col, "@logix binds to nothing: line " + fmt.Sprint(bind) + " is not a declaration (a member or variable, or FUNCTION_BLOCK)"})
			continue
		}
		if prev, dup := bound[bind]; dup {
			errs = append(errs, Error{c.line, c.col, fmt.Sprintf("a second @logix for the declaration on line %d (the first is on line %d): state every key in one pragma", bind, prev)})
			continue
		}
		f.Bind = bind
		f.Kind = kind
		if kind == "" {
			errs = append(errs, Error{c.line, c.col, "the Logix writer does not carry @logix on this declaration (it reads it on a UDT member, a function block's line, its parameters and locals, and a program's VAR); a VAR_EXTERNAL is a controller tag: set its attributes in the tag file's logix: key; remove it"})
			continue
		}
		allowed := allowedKeys[kind]
		bad := ""
		for _, k := range f.Keys {
			if !slices.Contains(allowed, k) {
				bad = k
				break
			}
		}
		if bad != "" {
			errs = append(errs, Error{c.line, c.col, fmt.Sprintf("@logix %s does not apply to %s (it takes %s)", bad, kindName[kind], strings.Join(allowed, ", "))})
			continue
		}
		bound[bind] = c.line
		out = append(out, f)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Line < out[j].Line })
	return out, errs
}

// prefixCols is the first n bytes of line (all of it when shorter).
func prefixCols(line string, n int) string {
	if n < len(line) {
		return line[:n]
	}
	return line
}

// ByLine maps a declaration line to the pragma bound to it.
func ByLine(fs []Found) map[int]Found {
	m := map[int]Found{}
	for _, f := range fs {
		m[f.Bind] = f
	}
	return m
}

// olderMarkers are the importer's other @logix comments (STRING 20,
// COPRANGE 0 4, MSG.Flags, SIZE arr, edge-rung r3, en-rung r3, CPT and the other boxes of
// logix/writer/box.go, and a rung kept as Logix text,
// `@logix verbatim …`, which lang/ld reads), which are read elsewhere.
// Anything else after @logix is this pragma, and must parse.
var olderMarkers = map[string]bool{"STRING": true, "COP": true, "CPS": true, "COPRANGE": true, "CPSRANGE": true, "SIZE": true, "MSG.FLAGS": true, "VERBATIM": true, "LIMIT": true, "OSR": true, "OSF": true, "ONS": true, "EDGE-RUNG": true, "EN-RUNG": true,
	"CPT": true, "CLR": true, "NEG": true, "MOD": true}

func isAttrPragma(body string) bool {
	first := body
	if i := strings.IndexAny(body, " \t\r\n"); i > 0 {
		first = body[:i]
	}
	return !olderMarkers[strings.ToUpper(first)]
}

var allowedKeys = map[string][]string{
	"fb":     {"revision", "vendor", "class", "description", "created-by", "created-date", "edited-by", "edited-date", "software-revision", "not-carried"},
	"type":   {"not-carried"},
	"member": {"external-access", "radix", "hidden", "bit"},
	"param":  {"external-access", "radix", "required", "visible", "enable-out"},
	"local":  {"external-access", "radix", "pre-of", "reset"},
	"tag":    {"external-access", "radix", "constant", "pre-of", "reset"},
}

// keyNames is every key the parser takes, for its messages: the union of
// what each declaration kind accepts (allowedKeys). Sorted, derived, never
// typed.
var keyNames = func() []string {
	seen := map[string]bool{}
	for _, ks := range allowedKeys {
		for _, k := range ks {
			seen[k] = true
		}
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}()

var kindName = map[string]string{"fb": "a FUNCTION_BLOCK", "type": "a STRUCT type", "member": "a UDT member", "param": "a block parameter", "local": "a block local", "tag": "a program tag"}

var (
	sectionRe = regexp.MustCompile(`(?i)^\s*(VAR(?:_[A-Z_]+)?)\b`)
	endVarRe  = regexp.MustCompile(`(?i)^\s*END_VAR\b`)
	endFBRe   = regexp.MustCompile(`(?i)^\s*END_FUNCTION_BLOCK\b`)
	structRe  = regexp.MustCompile(`(?i)\bSTRUCT\b`)
	endStruct = regexp.MustCompile(`(?i)\bEND_STRUCT\b`)
	strLitRe  = regexp.MustCompile(`'(?:\$.|[^'$])*'|"(?:\$.|[^"$])*"`)
)

// semicolons counts the ; outside string literals.
func semicolons(line string) int {
	return strings.Count(strLitRe.ReplaceAllString(line, "''"), ";")
}

// contexts says, per line, what kind of declaration a line would be where
// the writer reads a pragma: "member" (in a STRUCT), "param", "local" (in a
// function block), "tag" (a program's VAR), or "" (nowhere it is read:
// VAR_EXTERNAL, a statement).
func contexts(code []string) []string {
	out := make([]string, len(code))
	inFB, structs := false, 0
	section := ""
	for i, ln := range code {
		switch {
		case structs > 0:
			out[i] = "member"
		case inFB:
			switch strings.ToUpper(section) {
			case "VAR_INPUT", "VAR_OUTPUT", "VAR_IN_OUT":
				out[i] = "param"
			case "VAR", "VAR_TEMP":
				out[i] = "local"
			}
		case strings.EqualFold(section, "VAR"):
			out[i] = "tag"
		}
		// STRUCT and END_STRUCT tokens on the line, outside string literals.
		bare := strLitRe.ReplaceAllString(ln, "''")
		structs = max(0, structs+len(structRe.FindAllString(bare, -1))-len(endStruct.FindAllString(bare, -1)))
		switch {
		case fbRe.MatchString(ln):
			inFB, section = true, ""
		case endFBRe.MatchString(ln):
			inFB, section = false, ""
		case endVarRe.MatchString(ln):
			section = ""
		case sectionRe.MatchString(ln):
			section = sectionRe.FindStringSubmatch(ln)[1]
		}
	}
	return out
}

// parseBody reads `key: value, key: value`. A value is a bare word or a
// "quoted string".
func parseBody(body string, f *Found) string {
	if body == "" {
		return "needs at least one key (" + strings.Join(keyNames, ", ") + ")"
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
		case "required", "visible", "hidden", "constant", "enable-out":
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
			case "enable-out":
				f.EnableOut = b
			}
		case "revision":
			if !revisionRe.MatchString(v) {
				return fmt.Sprintf("revision %q: use major.minor, like 1.0", v)
			}
			f.Revision = v
		case "description":
			f.Description, f.DescriptionSet = Unescape(v), true
		case "created-by":
			f.CreatedBy = v
		case "created-date", "edited-date":
			if v != "" && !dateRe.MatchString(v) {
				return fmt.Sprintf("%s %q: use the shape Logix writes, 2026-01-01T00:00:00.000Z", k, v)
			}
			if k == "created-date" {
				f.CreatedDate = v
			} else {
				f.EditedDate = v
			}
		case "edited-by":
			f.EditedBy = v
		case "software-revision":
			if v != "" && !softwareRevRe.MatchString(v) {
				return fmt.Sprintf("software-revision %q: use v<major>.<minor>, like v38.01", v)
			}
			f.SoftwareRev = v
		case "not-carried":
			if v == "" {
				return "not-carried: name the local tags and their types, like \"H : Sealed1\""
			}
			f.NotCarried = v
		case "pre-of":
			if !preOfRe.MatchString(v) {
				return fmt.Sprintf("pre-of %q: use a timer or counter instance, t or Ts[2]", v)
			}
			f.PreOf = v
		case "reset":
			if v != "RES" && v != "after" {
				return fmt.Sprintf("reset %q: RES on a CTU, after on a timer", v)
			}
			f.ResetRES, f.ResetAfter = v == "RES", v == "after"
		case "bit":
			if !bitRe.MatchString(v) {
				return fmt.Sprintf("bit %q: use the host and the bit, like ZZZZZZZZZZPanel1.0 (bits 0 to 7)", v)
			}
			f.Bit = v
		case "vendor":
			f.Vendor, f.VendorSet = v, true
		case "class":
			if v != "Standard" && v != "Safety" && v != "none" {
				return fmt.Sprintf("class %q: use Standard, Safety, or none (the export had no Class attribute)", v)
			}
			f.Class = v
		default:
			return fmt.Sprintf("unknown key %q (known: %s)", k, strings.Join(keyNames, ", "))
		}
	}
	return ""
}

// preOfRe is an instance a variable can stand for the preset of: a name,
// or a name at a literal index.
var preOfRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\[[0-9]+\])?$`)

// bitRe is a bit of a hidden SINT host.
var bitRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,39}\.[0-7]$`)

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
		case s[i] == '$' && in && i+1 < len(s):
			i++ // $" and $$ inside a quoted value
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
		case ch == '\'' || ch == '"':
			// A string literal (STRING or WSTRING) is code; skip to its end.
			j := i + 1
			for j < len(src) && src[j] != ch && src[j] != '\n' {
				if src[j] == '$' && j+1 < len(src) {
					j++
				}
				j++
			}
			if j < len(src) && src[j] == ch {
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
			// Code after it on its last line: other comments after it do
			// not count, whatever follows them does.
			after := false
			for k := j; k < len(src) && src[k] != '\n'; k++ {
				if src[k] == ' ' || src[k] == '\t' || src[k] == '\r' {
					continue
				}
				if strings.HasPrefix(src[k:], "(*") {
					end := strings.Index(src[k:], "*)")
					if nl := strings.IndexByte(src[k:], '\n'); end < 0 || (nl >= 0 && nl < end) {
						break // runs past the line: nothing on this line after it
					}
					k += end + 1
					continue
				}
				after = !strings.HasPrefix(src[k:], "//")
				break
			}
			cs = append(cs, comment{text: tb.String(), line: startLine, col: startCol, endLine: line, codeBefore: before, codeAfter: after})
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
	if a.EnableOut {
		parts = append(parts, "enable-out: true")
	}
	if a.Bit != "" {
		parts = append(parts, "bit: "+q(a.Bit))
	}
	if a.PreOf != "" {
		parts = append(parts, "pre-of: "+q(a.PreOf))
	}
	if a.ResetRES {
		parts = append(parts, "reset: RES")
	}
	if a.ResetAfter {
		parts = append(parts, "reset: after")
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
	for _, h := range []struct{ k, v string }{{"created-by", a.CreatedBy}, {"created-date", a.CreatedDate}, {"edited-by", a.EditedBy}, {"edited-date", a.EditedDate}, {"software-revision", a.SoftwareRev}} {
		if h.v != "" || a.HeaderSet {
			parts = append(parts, h.k+": "+q(h.v))
		}
	}
	if a.NotCarried != "" {
		parts = append(parts, "not-carried: "+q(a.NotCarried))
	}
	if a.DescriptionSet {
		parts = append(parts, `description: "`+Escape(a.Description)+`"`)
	}
	if len(parts) == 0 {
		return ""
	}
	return "@logix " + strings.Join(parts, ", ")
}

var (
	dateRe        = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?Z$`)
	softwareRevRe = regexp.MustCompile(`^v\d+\.\d+$`)
)

// LogixDate is an Add-On Instruction's created or edited date as a
// created-date or edited-date takes it, the shape Logix writes
// (2026-01-01T00:00:00.000Z): as it is in that shape, or read from the
// shape some other tools write an export in (Sat Aug 22 00:00:00 2026,
// UTC). ok is false for a date in neither, "" then.
func LogixDate(v string) (date string, ok bool) {
	if v == "" || dateRe.MatchString(v) {
		return v, true
	}
	if t, err := time.Parse(time.ANSIC, v); err == nil {
		return t.UTC().Format("2006-01-02T15:04:05.000Z"), true
	}
	return "", false
}

// LogixSoftwareRevision is an Add-On Instruction's software revision as
// a software-revision takes it, the shape Logix writes (v38.01): as it is
// in that shape, or with its v put back where an export has none (33.00).
// ok is false for a revision in neither, "" then.
func LogixSoftwareRevision(v string) (rev string, ok bool) {
	switch {
	case v == "" || softwareRevRe.MatchString(v):
		return v, true
	case softwareRevRe.MatchString("v" + v):
		return "v" + v, true
	}
	return "", false
}

// Escape spells text as a pragma's quoted value: $ is the escape, so a
// quote, a line break and the `*)` or `(*` that would end or nest the
// comment all survive.
func Escape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '$':
			b.WriteString("$$")
		case c == '"':
			b.WriteString("$\"")
		case c == '\n':
			b.WriteString("$N")
		case c == '\r':
			b.WriteString("$R")
		case c == ')' && i > 0 && s[i-1] == '*':
			b.WriteString("$)")
		case c == '*' && i > 0 && s[i-1] == '(':
			b.WriteString("$*")
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// Unescape reads Escape's spelling back.
func Unescape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '$' || i+1 == len(s) {
			b.WriteByte(s[i])
			continue
		}
		i++
		switch s[i] {
		case 'N':
			b.WriteByte('\n')
		case 'R':
			b.WriteByte('\r')
		default: // $$, $" and $)
			b.WriteByte(s[i])
		}
	}
	return b.String()
}
