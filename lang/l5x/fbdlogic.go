package l5x

import (
	"bytes"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// The logic of an FBD routine, for LogicOf and LogicDiff: its sheets,
// each sheet's elements and the wires between them, without Studio's
// element IDs and element order (an import renumbers the IDs and sorts
// the elements by kind; measured on Echo, 2026-12-02). An element is
// known by what it is and where it is drawn: its kind, instruction or
// connector, operand and position. A wire is known by the elements and
// pins at its ends.
//
// VisiblePins is left out: it says which pins a box shows, not what the
// routine does (a wired pin is in the wires). A numeric operand is
// compared by value (Studio's 3 is the writer's 3.0).

// fbdLogic is an FBD routine's logic, one line per sheet, element and
// wire, sorted within each sheet. A body that does not read is its own
// raw text, so two of them still compare.
func fbdLogic(r *Routine) string {
	rr := *r
	rr.Type = "FBD"
	body, err := ParseFBD(&rr)
	if err != nil {
		return "unreadable FBD body: " + string(bytes.TrimSpace(r.Raw))
	}
	var b strings.Builder
	for _, sh := range body.Sheets {
		fmt.Fprintf(&b, "sheet %d", sh.Number)
		if sh.Description != "" {
			fmt.Fprintf(&b, " %q", sh.Description)
		}
		b.WriteByte('\n')
		// Two of the same element at the same place are two lines, which
		// fbdDiff counts. They are not numbered: which twin a wire ends
		// on changes nothing, and Studio's import reorders them.
		key := map[string]string{}
		var els, wires []string
		for _, el := range sh.Elements {
			k := fbdElementKey(el)
			key[el.ID] = k
			els = append(els, k)
		}
		for _, w := range sh.Wires {
			l := fmt.Sprintf("%s.%s -> %s.%s", endKey(key, w.FromID), w.FromParam, endKey(key, w.ToID), w.ToParam)
			if w.Feedback {
				l = "feedback " + l
			}
			wires = append(wires, l)
		}
		sort.Strings(els)
		sort.Strings(wires)
		for _, e := range els {
			fmt.Fprintf(&b, "  %s\n", e)
		}
		for _, w := range wires {
			fmt.Fprintf(&b, "  wire %s\n", w)
		}
	}
	return b.String()
}

// fbdElementKey names an element by what it is and where it is drawn.
func fbdElementKey(el FBDElement) string {
	k := el.Kind
	for _, s := range []string{el.Type, el.Name, fbdOperand(el.Operand), el.Routine} {
		if s != "" {
			k += " " + s
		}
	}
	if el.Kind == "TextBox" {
		k += " " + strconv.Quote(el.Text)
	}
	return fmt.Sprintf("[%s @%d,%d]", k, el.X, el.Y)
}

// endKey is a wire end's element; an ID no element has is kept as is, so
// a dangling wire still differs from a wired one.
func endKey(key map[string]string, id string) string {
	if k, ok := key[id]; ok {
		return k
	}
	return "[ID " + id + "]"
}

// fbdOperand compares a numeric operand by value. Only a number literal
// is one: a tag named Inf or NaN is a tag.
func fbdOperand(op string) string {
	if !numberRe.MatchString(op) {
		return op
	}
	if f, err := strconv.ParseFloat(op, 64); err == nil {
		return strconv.FormatFloat(f, 'g', -1, 64)
	}
	return op
}

// fbdFold is an FBD logic line as Logix compares it: names without
// case (an operand START is tag Start), quoted text (a text box's, a
// sheet's description) exactly.
func fbdFold(s string) string {
	var b strings.Builder
	quoted, esc := false, false
	for _, r := range s {
		switch {
		case esc:
			esc = false
		case quoted && r == '\\':
			esc = true
		case r == '"':
			quoted = !quoted
		case !quoted:
			r = unicode.ToLower(r)
		}
		b.WriteRune(r)
	}
	return b.String()
}

// numberRe is a decimal number literal as an IRef carries it.
var numberRe = regexp.MustCompile(`^[+-]?([0-9]+\.?[0-9]*|\.[0-9]+)([eE][+-]?[0-9]+)?$`)

// isFBDBody says whether a routine's body is <FBDContent>: a partial
// export carries its target routine without the Type attribute.
func isFBDBody(r *Routine) bool {
	return r.Type == "FBD" || (r.Type == "" && bytes.HasPrefix(bytes.TrimSpace(r.Raw), []byte("<FBDContent")))
}

// fbdDiff lists the lines of two FBD logics that only one side has.
func fbdDiff(k, a, b string) []string {
	count := func(s string) map[string]int {
		m := map[string]int{}
		sheet := ""
		for _, l := range strings.Split(strings.TrimRight(s, "\n"), "\n") {
			if !strings.HasPrefix(l, "  ") {
				sheet = l
			}
			m[sheet+": "+strings.TrimSpace(l)]++
		}
		return m
	}
	ca, cb := count(a), count(b)
	// Matched without case (fbdFold), shown as each side spells it.
	fa, fb := map[string]int{}, map[string]int{}
	for l, n := range ca {
		fa[fbdFold(l)] += n
	}
	for l, n := range cb {
		fb[fbdFold(l)] += n
	}
	var out []string
	for l, n := range ca {
		if fb[fbdFold(l)] < fa[fbdFold(l)] && n > 0 {
			out = append(out, fmt.Sprintf("routine %s %s: only on the first side", k, l))
		}
	}
	for l, n := range cb {
		if fa[fbdFold(l)] < fb[fbdFold(l)] && n > 0 {
			out = append(out, fmt.Sprintf("routine %s %s: only on the second side", k, l))
		}
	}
	sort.Strings(out)
	return out
}
