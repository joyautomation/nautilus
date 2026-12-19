package l5x

import (
	"slices"
	"sort"
	"strings"

	stlang "github.com/joyautomation/nautilus/lang/st"
)

// RungRefs is what one rung's text names: the tags whose base names its
// operands use, the rack points it names directly, and the controller
// status flags it reads. A rung an import keeps as Logix text (@logix
// verbatim) lists Tags as its operands, and the Logix writer derives
// them again from the text before it sends the text back; both use this,
// so the two cannot disagree about what a name is.
type RungRefs struct {
	// Tags are the base names, in first-use order and first spelling,
	// once each (Logix names fold case). Members (.DN, .3) are not base
	// names; the identifiers of an index expression or a CPT/CMP
	// expression are.
	Tags []string
	// Modules are rack points named directly (Local:1:I.Data.3), whole.
	Modules []string
	// Status are controller status flags (S:FS, S:N), whole.
	Status []string
}

// notTag names the operand positions that hold something other than a
// tag reference: a routine, a label, a GSV/SSV class or attribute name,
// a module or task name, a file-instruction mode. Anything not listed is
// scanned, so a miss here makes a name look like a tag (an import keeps
// the rung as a comment, as it cannot resolve it) and never hides one.
var notTag = map[string][]int{
	"JSR":   {0},
	"SFR":   {0},
	"SFP":   {0},
	"JMP":   {0},
	"LBL":   {0},
	"GSV":   {0, 1, 2},
	"SSV":   {0, 1, 2},
	"FAL":   {3},
	"FSC":   {3},
	"EVENT": {0},
	"IOT":   {0},
}

// exprWords are operators and constants of a CPT/CMP expression, not
// names: matched folded.
var exprWords = map[string]bool{"AND": true, "OR": true, "XOR": true, "NOT": true, "MOD": true, "TRUE": true, "FALSE": true}

// RungOperands lists what the rung's neutral text names (see RungRefs).
func RungOperands(text string) (RungRefs, error) {
	terms, err := ParseRung(text)
	if err != nil {
		return RungRefs{}, err
	}
	var r RungRefs
	seen := map[string]bool{}
	add := func(list *[]string, s string) {
		k := strings.ToLower(s)
		if !seen[k] {
			seen[k] = true
			*list = append(*list, s)
		}
	}
	var walk func([]Term)
	walk = func(ts []Term) {
		for _, t := range ts {
			for _, leg := range t.Legs {
				walk(leg)
			}
			if t.Instr == nil {
				continue
			}
			skip := notTag[strings.ToUpper(t.Instr.Mnemonic)]
			for i, a := range t.Instr.Args {
				if slices.Contains(skip, i) {
					continue
				}
				scanOperand(a, func(kind byte, s string) {
					switch kind {
					case 't':
						add(&r.Tags, s)
					case 'm':
						add(&r.Modules, s)
					case 's':
						add(&r.Status, s)
					}
				})
			}
		}
	}
	walk(terms)
	return r, nil
}

func isIdentStart(c byte) bool { return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c == '_' }

func isIdentByte(c byte) bool { return isIdentStart(c) || c >= '0' && c <= '9' }

// scanOperand reports each name in one operand: 't' a tag's base name,
// 'm' a rack point, 's' a status flag. A string literal, a number, a
// member (.Name, .3), a function call's name and an expression keyword
// are not names.
func scanOperand(a string, emit func(kind byte, s string)) {
	i := 0
	for i < len(a) {
		c := a[i]
		switch {
		case c == '\'' || c == '"':
			j := i + 1
			for j < len(a) && a[j] != c {
				if a[j] == '$' {
					j++
				}
				j++
			}
			i = j + 1
		case c == '.' && i+1 < len(a) && isIdentByte(a[i+1]):
			// a member of what came before: .DN, .3, .Data
			i++
			for i < len(a) && isIdentByte(a[i]) {
				i++
			}
		case c >= '0' && c <= '9':
			// a number: 10, 1.5, 1.5e-3, 16#FF_FF
			i++
			for i < len(a) {
				d := a[i]
				if isIdentByte(d) || d == '#' || d == '.' && i+1 < len(a) && a[i+1] >= '0' && a[i+1] <= '9' {
					i++
					continue
				}
				if (d == '+' || d == '-') && (a[i-1] == 'e' || a[i-1] == 'E') && !strings.Contains(a[:i], "#") {
					i++
					continue
				}
				break
			}
		case isIdentStart(c):
			j := i
			for j < len(a) && isIdentByte(a[j]) {
				j++
			}
			word := a[i:j]
			if j < len(a) && a[j] == ':' {
				// A rack point or a status flag: the whole reference,
				// members and all, up to the next delimiter.
				k := j
				for k < len(a) && (isIdentByte(a[k]) || a[k] == ':' || a[k] == '.' || a[k] == '[' || a[k] == ']') {
					k++
				}
				if strings.EqualFold(word, "S") {
					emit('s', a[i:k])
				} else {
					emit('m', a[i:k])
				}
				i = k
				continue
			}
			k := j
			for k < len(a) && a[k] == ' ' {
				k++
			}
			switch {
			case k < len(a) && a[k] == '(':
				// a function: ABS(x), SQR(x)
			case exprWords[strings.ToUpper(word)]:
			default:
				emit('t', word)
			}
			i = j
		default:
			i++
		}
	}
}

// SameNames reports whether two name lists hold the same names, folded,
// order and repeats ignored.
func SameNames(a, b []string) bool {
	fold := func(l []string) []string {
		m := map[string]bool{}
		for _, s := range l {
			m[strings.ToLower(strings.TrimSpace(s))] = true
		}
		out := make([]string, 0, len(m))
		for s := range m {
			out = append(out, s)
		}
		sort.Strings(out)
		return out
	}
	x, y := fold(a), fold(b)
	if len(x) != len(y) {
		return false
	}
	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}

// RenameIdents renames whole identifiers in Logix rung or ST text: a tag's
// base name, never a member (.Name), never inside an ST string or comment.
// Identifiers are matched folded, as Logix names are.
func RenameIdents(text string, rename map[string]string, st bool) string {
	return mapIdents(text, st, false, func(word string, member bool) string {
		if to, ok := rename[strings.ToLower(word)]; ok && !member {
			return to
		}
		return word
	})
}

// mapIdents gives each identifier of Logix rung or ST text to f, with
// whether it is a member (.Name), and puts what f returns in its place.
// Strings and comments of ST text are left alone; a rung has no comments,
// and quoted says its '...' literals are left alone too.
func mapIdents(text string, st, quoted bool, f func(word string, member bool) string) string {
	var b strings.Builder
	i := 0
	for i < len(text) {
		c := text[i]
		if st {
			// Skip strings and comments whole: their text is not a name.
			switch {
			case c == '\'' || c == '"':
				j := i + 1
				for j < len(text) && text[j] != c {
					if text[j] == '$' && j+1 < len(text) {
						j++
					}
					j++
				}
				if j < len(text) {
					j++
				}
				b.WriteString(text[i:j])
				i = j
				continue
			case stlang.BlockCommentOpens(text, i):
				// "(* *)" (nested) or "/* */": text may be a whole
				// routine, so a comment can span lines.
				end, _ := stlang.BlockCommentEnd(text, i)
				b.WriteString(text[i:end])
				i = end
				continue
			case c == '/' && i+1 < len(text) && text[i+1] == '/':
				// To the end of the line: text may be a whole routine.
				end := len(text)
				if j := strings.IndexByte(text[i:], '\n'); j >= 0 {
					end = i + j
				}
				b.WriteString(text[i:end])
				i = end
				continue
			}
		}
		if !st && quoted && c == '\'' {
			j := i + 1
			for j < len(text) && text[j] != c {
				if text[j] == '$' { // $' is a quote of the string's own
					j++
				}
				j++
			}
			if j < len(text) {
				b.WriteString(text[i : j+1])
				i = j + 1
				continue
			}
		}
		if isIdentStart(c) {
			j := i + 1
			for j < len(text) && isIdentByte(text[j]) {
				j++
			}
			word := text[i:j]
			member := i > 0 && text[i-1] == '.'
			b.WriteString(f(word, member))
			i = j
			continue
		}
		if c >= '0' && c <= '9' {
			// A number (16#00FF, 1.5E3) is not a name, even where it has letters.
			j := i + 1
			for j < len(text) && (isIdentByte(text[j]) || text[j] == '#') {
				j++
			}
			b.WriteString(text[i:j])
			i = j
			continue
		}
		b.WriteByte(c)
		i++
	}
	return b.String()
}
