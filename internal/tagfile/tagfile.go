// Package tagfile renders a nautilus tag file — the bare YAML list a project
// composes through `tag-files:`.
//
// Every generator emits this shape: `naut eip import` from a live
// controller, `naut tags import-csv` from a spreadsheet export, and any
// project-shaped script that targets the published JSON Schema. The renderer
// is shared so the shipped generators cannot drift from each other, and the
// schema is what keeps everyone else honest.
package tagfile

import (
	"fmt"
	"sort"
	"strings"
)

// Tag is one entry. Empty fields are omitted, so a generator supplies only
// what its source actually knows — an importer that cannot read descriptions
// leaves Desc empty rather than inventing one.
type Tag struct {
	Name string
	Role string
	Type string
	// Init is a scalar (bool/float64/int/int64/string) for an untyped or
	// scalar tag, a map[string]any for a struct-typed tag's per-member
	// seed — nested map[string]any for a nested struct member — or a []any
	// for an array tag's elements in order (the loader pads a short list
	// with zeros, so [] seeds an all-zero array). nil omits init: entirely
	// (zero-of-type, for a Type tag).
	Init any
	Unit string
	Desc string
	// Alias is the vendor-side binding a tag carries (a Logix alias tag's
	// AliasFor: "Local:1:I.Data.3"); empty for a plain tag.
	Alias string
	// Retain keeps the tag across a restart (a state tag only; needs the
	// manifest's retain: section).
	Retain bool
	// Logix carries what a Logix tag has that the language does not: set
	// only where the upload differs from Logix's own default. nil omits it.
	Logix *LogixAttrs
}

// LogixAttrs are a Logix tag's display and access attributes, carried so a
// write-back leaves them as they were. Empty means Logix's default.
type LogixAttrs struct {
	// ExternalAccess is "Read/Write" (the default), "Read Only" or "None":
	// what an HMI or another controller may do with the tag.
	ExternalAccess string
	// Radix is how Studio displays the value (Hex, Binary, Octal, ...): never
	// what it is.
	Radix string
	// Constant is a Logix Constant tag: logic cannot write it.
	Constant bool
	// Program names the Logix program whose own tag this is (the tag is
	// named <Program>_<Tag>); empty for a controller tag.
	Program string
	// DataExchangeID is an alias tag's DataExchangeId, as uploaded.
	DataExchangeID string
	// Message is a MESSAGE tag's <MessageParameters/> element as uploaded,
	// in the canonical text lang/l5x writes: a message nautilus has no
	// READ/WRITE form for, kept whole.
	Message string
}

// Render writes the header comment (each line prefixed with "# ") followed by
// the tags, sorted by name.
//
// Sorted because the review model depends on it: a regenerated file must diff
// against the last one, showing what changed on the controller or in the
// spreadsheet, rather than reshuffling and hiding it.
func Render(header []string, tags []Tag) ([]byte, error) {
	var b strings.Builder
	for _, line := range header {
		if line == "" {
			b.WriteString("#\n")
			continue
		}
		fmt.Fprintf(&b, "# %s\n", line)
	}

	sorted := append([]Tag(nil), tags...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })

	seen := map[string]bool{}
	for _, t := range sorted {
		if t.Name == "" {
			return nil, fmt.Errorf("a tag has no name")
		}
		if seen[t.Name] {
			// The loader would reject this on load with a message about two
			// sources; catching it here names the generator instead, which is
			// where the fix is.
			return nil, fmt.Errorf("tag %q generated twice — a tag may be declared once", t.Name)
		}
		seen[t.Name] = true

		fmt.Fprintf(&b, "- { name: %s, role: %s", scalarText(t.Name), scalarText(t.Role))
		if t.Type != "" {
			fmt.Fprintf(&b, ", type: %s", scalarText(t.Type))
		}
		if t.Init != nil {
			fmt.Fprintf(&b, ", init: %s", renderInit(t.Init))
		}
		if t.Unit != "" {
			fmt.Fprintf(&b, ", unit: %s", quote(t.Unit))
		}
		if t.Alias != "" {
			fmt.Fprintf(&b, ", alias: %s", quote(t.Alias))
		}
		if t.Retain {
			b.WriteString(", retain: true")
		}
		if l := t.Logix; l != nil && (l.ExternalAccess != "" || l.Radix != "" || l.Constant || l.Program != "" || l.DataExchangeID != "" || l.Message != "") {
			var parts []string
			if l.Program != "" {
				parts = append(parts, "program: "+quote(l.Program))
			}
			if l.ExternalAccess != "" {
				parts = append(parts, "external-access: "+quote(l.ExternalAccess))
			}
			if l.Radix != "" {
				parts = append(parts, "radix: "+quote(l.Radix))
			}
			if l.Constant {
				parts = append(parts, "constant: true")
			}
			if l.DataExchangeID != "" {
				parts = append(parts, "data-exchange-id: "+quote(l.DataExchangeID))
			}
			if l.Message != "" {
				parts = append(parts, "message: "+quote(l.Message))
			}
			fmt.Fprintf(&b, ", logix: { %s }", strings.Join(parts, ", "))
		}
		if t.Desc != "" {
			fmt.Fprintf(&b, ", desc: %s", quote(t.Desc))
		}
		b.WriteString(" }\n")
	}
	return []byte(b.String()), nil
}

// renderInit renders a tag's init value: a scalar as before, a flow-style
// YAML sequence for an array's elements, or — for a struct-typed tag's
// per-member seed (internal/project's `init:` mapping) — a flow-style YAML
// mapping, recursively for a nested struct member. This is
// what lets a generator emit `init: { RAWMIN: 6553.0, LVL: { HSP: 85.0 } }`
// instead of only ever seeding zero-of-type, and it is the same shape the
// loader (`ir.SeedFromInit`) accepts back — round-tripping a manifest tag
// through `naut eip tags` / `naut tags import-csv` and back.
//
// Keys are sorted for the same reason the tag list itself is: a regenerated
// file must diff cleanly, not reshuffle.
func renderInit(v any) string {
	if v == nil {
		return "~" // an array element with nothing to seed
	}
	if list, ok := v.([]any); ok {
		parts := make([]string, len(list))
		for i, e := range list {
			parts[i] = renderInit(e)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	}
	m, ok := v.(map[string]any)
	if !ok {
		return scalar(v)
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprintf("%s: %s", k, renderInit(m[k]))
	}
	return "{ " + strings.Join(parts, ", ") + " }"
}

// scalar renders a leaf init value. Floats keep a decimal point so YAML
// decodes them as float64 and not int — the tag store distinguishes DINT
// from REAL, and "0" instead of "0.0" would silently retype a tag.
func scalar(v any) string {
	switch x := v.(type) {
	case bool:
		return fmt.Sprintf("%t", x)
	case float64:
		if x == float64(int64(x)) {
			return fmt.Sprintf("%.1f", x)
		}
		return fmt.Sprintf("%v", x)
	case int, int64:
		return fmt.Sprintf("%d", x)
	case string:
		return quote(x)
	}
	return quote(fmt.Sprintf("%v", v))
}

// scalarText renders a name, role or type: bare when it is a plain
// identifier YAML reads back as that same string (Pump1, BOOL,
// Analog_Input), quoted otherwise. Generators pass these through from
// their source (a spreadsheet's Name column, an L5X type), so a bare
// value can be anything: an array type's brackets open a flow sequence
// inside the tag's flow mapping (`type: ARRAY [0..3] OF REAL` made the
// whole file unparseable), a comma ends the field early, and `null`,
// `true` or `false` decode as something other than the text.
func scalarText(s string) string {
	if s == "" {
		return quote(s)
	}
	for i, r := range s {
		ok := r == '_' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || i > 0 && r >= '0' && r <= '9'
		if !ok {
			return quote(s)
		}
	}
	switch strings.ToLower(s) {
	case "null", "true", "false":
		return quote(s)
	}
	return s
}

// quote emits a double-quoted YAML scalar. Flow mappings make bare strings
// ambiguous the moment they contain a comma or a brace, and units are full
// of neither-quite-safe characters ("°C", "%", "L/s"). Control characters
// are escaped: an L5X description ends lines in CRLF.
func quote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			// Any other control character is a parse error, or a folded
			// line, inside a double-quoted scalar: escape it.
			if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
				// A C1 character (U+0085 NEL among them) is a line break to
				// YAML, which folds it to a space, or not printable at all.
				fmt.Fprintf(&b, `\x%02x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}
