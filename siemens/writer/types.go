package writer

import (
	"fmt"
	"github.com/joyautomation/nautilus/lang/ir"
	"strings"

	"github.com/joyautomation/nautilus/lang/st"
)

// Expression types, as far as the writer must know them to write the
// same arithmetic as nautilus. Integer types are their IEC names; these
// are the extra classes.
const (
	tAnyInt  = "ANY_INT"  // an integer literal: takes its operand's type
	tAnyReal = "ANY_REAL" // a real literal
	// tWide is integer arithmetic. nautilus evaluates it at 64 bits and
	// wraps only when the result is stored (#800); SCL would compute at
	// the operands' width. The writer widens every operand to LINT and
	// wraps explicitly at the store, and refuses wide arithmetic anywhere
	// it cannot do that.
	tWide = "WIDE"
)

// intWidth is the width and signedness of each integer type nautilus wraps
// to on a store. LINT needs no wrap at the store (the arithmetic is 64-bit
// already); ULINT arithmetic is refused.
var intWidth = map[string]struct {
	bits   uint
	signed bool
}{
	"SINT": {8, true}, "INT": {16, true}, "DINT": {32, true}, "LINT": {64, true},
	"USINT": {8, false}, "UINT": {16, false}, "UDINT": {32, false}, "ULINT": {64, false},
}

func isInt(t string) bool { _, ok := intWidth[t]; return ok }

// bitStrings are the bit string types by width. nautilus holds one as an
// unsigned integer of its width.
var bitStrings = map[string]uint{"BYTE": 8, "WORD": 16, "DWORD": 32, "LWORD": 64}

func isBits(t string) bool { _, ok := bitStrings[t]; return ok }

// bitsFor is the bit string of an integer or bit string type's width:
// INT and UINT → WORD. SCL's bitwise operators, shifts and rotates are
// written on it, so the operation acts on exactly the type's bits.
func bitsFor(t string) string {
	if isBits(t) {
		return t
	}
	switch intWidth[t].bits {
	case 8:
		return "BYTE"
	case 16:
		return "WORD"
	case 32:
		return "DWORD"
	case 64:
		return "LWORD"
	}
	return ""
}

// unsignedOf is the unsigned integer type of a bit string's width.
func unsignedOf(t string) string {
	return map[string]string{"BYTE": "USINT", "WORD": "UINT", "DWORD": "UDINT", "LWORD": "ULINT"}[t]
}

// intOrBits is an integer or a bit string type: what nautilus's bitwise
// operators, shifts and rotates take.
func intOrBits(t string) bool { return isInt(t) || isBits(t) }

// isIntish is an integer-valued type class: a bit string is one too, an
// unsigned integer of its width in nautilus's arithmetic.
func isIntish(t string) bool { return isInt(t) || isBits(t) || t == tAnyInt || t == tWide }

// unsigned64 is a 64-bit unsigned type, whose arithmetic the writer does
// not translate: LINT, its wide type, does not hold it.
func unsigned64(t string) bool { return t == "ULINT" || t == "LWORD" }

func isReal(t string) bool { return t == "REAL" || t == "LREAL" || t == tAnyReal }

// isTime is a duration type. nautilus holds TIME and LTIME alike, as a
// 64-bit count of milliseconds; TIA's TIME is a 32-bit count of
// milliseconds and its LTIME a 64-bit count of nanoseconds (times.go).
func isTime(t string) bool { return t == "TIME" || t == "LTIME" }

// narrow is an integer type that must be widened to LINT inside wide
// arithmetic.
func narrow(t string) bool { return isInt(t) && t != "LINT" || isBits(t) && t != "LWORD" }

// instMembers are the members of the instances the subset writes, by
// nautilus's types: a counter's PV and CV are nautilus's 64-bit int.
var instMembers = map[string]map[string]string{
	"TON":    {"IN": "BOOL", "PT": "TIME", "Q": "BOOL", "ET": "TIME"},
	"TOF":    {"IN": "BOOL", "PT": "TIME", "Q": "BOOL", "ET": "TIME"},
	"TP":     {"IN": "BOOL", "PT": "TIME", "Q": "BOOL", "ET": "TIME"},
	"CTU":    {"CU": "BOOL", "R": "BOOL", "PV": "LINT", "Q": "BOOL", "CV": "LINT"},
	"CTD":    {"CD": "BOOL", "LD": "BOOL", "PV": "LINT", "Q": "BOOL", "CV": "LINT"},
	"CTUD":   {"CU": "BOOL", "CD": "BOOL", "R": "BOOL", "LD": "BOOL", "PV": "LINT", "QU": "BOOL", "QD": "BOOL", "CV": "LINT"},
	"R_TRIG": {"CLK": "BOOL", "Q": "BOOL"},
	"F_TRIG": {"CLK": "BOOL", "Q": "BOOL"},
	// SR and RS have no SCL instruction: the writer keeps each instance
	// as a static STRUCT of its slots and writes the latch inline.
	"SR": {"S1": "BOOL", "R": "BOOL", "Q1": "BOOL"},
	"RS": {"S": "BOOL", "R1": "BOOL", "Q1": "BOOL"},
}

// typ returns an expression's type class, or "" when the subset cannot
// tell (the caller refuses where it matters). An enumeration is its
// integer type (enums.go); rawTyp keeps its name.
func (pw *progWriter) typ(e st.Expression) string {
	return pw.w.enumType(pw.rawTyp(e))
}

// rawTyp is typ with an enumeration named as declared (upper-cased),
// a bare member included.
func (pw *progWriter) rawTyp(e st.Expression) string {
	t := pw.typ0(e)
	if id, ok := e.(*st.IdentExpr); ok && t == "" {
		names := pw.w.lib.enumMembers[strings.ToLower(id.Name)]
		if len(names) == 1 {
			return strings.ToUpper(names[0])
		}
		for _, n := range names {
			if strings.EqualFold(n, pw.enumHint) {
				return strings.ToUpper(n)
			}
		}
	}
	return t
}

func (pw *progWriter) typ0(e st.Expression) string {
	switch e := e.(type) {
	case *st.NumberLit:
		if e.Base == 10 || e.Base == 0 {
			if strings.ContainsAny(e.Value, ".eE") {
				return tAnyReal
			}
		}
		return tAnyInt
	case *st.BoolLit:
		return "BOOL"
	case *st.TimeLit:
		return "TIME"
	case *st.StringLit:
		return "STRING"
	case *st.TypedLit:
		return strings.ToUpper(e.TypeName)
	case *st.IdentExpr:
		if l, ok := pw.locals[strings.ToLower(e.Name)]; ok {
			return l.typ
		}
		if g, ok := pw.w.globals[strings.ToLower(e.Name)]; ok {
			return pw.w.canonArray(strings.ToUpper(strings.TrimSpace(g.Type)), nil)
		}
		if d, ok := pw.w.lib.constDecls[strings.ToLower(e.Name)]; ok {
			return strings.ToUpper(strings.TrimSpace(d.Datatype))
		}
	case *st.MemberExpr:
		if obj, w, _, ok := partOf(e); ok && intOrBits(pw.typ(obj)) {
			return partType(w)
		}
		ot := pw.typ(e.Object)
		if ms, ok := instMembers[ot]; ok {
			return ms[strings.ToUpper(e.Member)]
		}
		// A pin or static of the project's block: its declared type.
		if p := pw.w.userFB(ot); p != nil {
			if pn, ok := p.pins()[strings.ToUpper(e.Member)]; ok {
				// An array pin's bounds as its block folds them.
				return pw.w.canonArray(pn.typ, pw.w.localConsts(p.vbs))
			}
			return ""
		}
		// A struct's member: its declared type (#1299).
		if sd := pw.w.structOf(pw.typ(e.Object)); sd != nil {
			if f, ok := sd.fieldOf(e.Member); ok {
				return pw.w.canonArray(strings.ToUpper(strings.TrimSpace(f.Datatype)), nil)
			}
		}
	case *st.IndexExpr:
		// An element: the array's element type, or the rest of the array
		// for a partial index of more dimensions (arrays.go).
		a, _ := pw.arrayOf(pw.rawTyp(e.Array))
		if a == nil {
			return ""
		}
		if n := len(e.Indices); n < len(a.dims) {
			return a.typeString(n)
		} else if n == len(a.dims) {
			return strings.ToUpper(strings.TrimSpace(a.elem))
		}
	case *st.UnaryExpr:
		t := pw.typ(e.Operand)
		if strings.EqualFold(e.Op, "NOT") {
			if t == "BOOL" || t == "" {
				return t
			}
			// nautilus complements the 64-bit value: a result only its
			// store cuts back to a width (lang/st lowerUnary).
			return tWide
		}
		if _, _, lit := durationConst(e, "TIME"); lit {
			return "TIME" // a negative literal: a constant, not arithmetic
		}
		if isIntish(t) || isTime(t) {
			return tWide
		}
		return t
	case *st.BinaryExpr:
		op := strings.ToUpper(e.Op)
		l, r := pw.typ(e.Left), pw.typ(e.Right)
		switch op {
		case "=", "<>", "<", ">", "<=", ">=":
			return "BOOL"
		case "AND", "OR", "XOR", "&":
			if l == "BOOL" && r == "BOOL" {
				return "BOOL"
			}
			if t, ok := sameWidthOf(e, l, r); ok {
				return t
			}
			if (intOrBits(l) || isIntish(l)) && (intOrBits(r) || isIntish(r)) {
				return tWide
			}
			return ""
		}
		if l == "LREAL" || r == "LREAL" {
			return "LREAL"
		}
		if isReal(l) || isReal(r) {
			return "REAL"
		}
		if isTime(l) || isTime(r) {
			// TIME arithmetic is nautilus's 64-bit milliseconds: written
			// as LINT arithmetic on them (times.go).
			return tWide
		}
		if isIntish(l) && isIntish(r) {
			if l == tAnyInt && r == tAnyInt {
				return tAnyInt
			}
			return tWide
		}
		return ""
	case *st.CallExpr:
		if p := pw.w.userFC(e.Name); p != nil {
			return strings.ToUpper(strings.TrimSpace(p.ret))
		}
		name := strings.ToUpper(e.Name)
		if ir.IsSystemFunction(name) {
			if name == "TAKEOVERS" {
				return "DINT"
			}
			return "BOOL"
		}
		args, _ := pw.positional(e)
		if _, ok := stringFuncs[name]; ok {
			if name == "LEN" || name == "FIND" {
				return "INT" // 0 … 254: TIA's Int holds every value
			}
			return "STRING"
		}
		if _, to, ok := strings.Cut(name, "_TO_"); ok {
			return to
		}
		switch name {
		case "TRUNC":
			return "LINT"
		case "SHL", "SHR", "ROL", "ROR":
			if len(args) > 0 {
				if t := pw.typ(args[0]); intOrBits(t) {
					return t
				}
			}
			return ""
		case "MUX":
			if len(args) > 1 {
				return commonType(pw, args[1:])
			}
			return ""
		}
		if strings.HasPrefix(name, "TRUNC_") || strings.Contains(name, "_TRUNC_") {
			_, to, _ := strings.Cut(name, "TRUNC_")
			return to
		}
		if to, ok := strings.CutPrefix(name, "TO_"); ok {
			return to
		}
		if name == "ABS" && len(args) == 1 {
			// nautilus types ABS of an integer as computed (lang/ir
			// builtins.go): ABS of an INT at -32768 is 32768, cut back
			// only by its store, like integer arithmetic.
			if t := pw.typ(args[0]); isIntish(t) || t == tWide {
				return tWide
			}
		}
		if name == "ATAN2" {
			for _, a := range args {
				if pw.typ(a) == "LREAL" {
					return "LREAL"
				}
			}
			return "REAL"
		}
		if mathFuncs[name] || name == "EXPT" {
			if len(args) > 0 && pw.typ(args[0]) == "LREAL" {
				return "LREAL"
			}
			return "REAL"
		}
		if (namedFuncs[name] != nil || name == "MIN" || name == "MAX") && len(args) > 0 {
			if name == "SEL" && len(args) == 3 {
				args = args[1:]
			}
			return commonType(pw, args)
		}
	}
	return ""
}

// commonType is the type MIN/MAX/LIMIT/SEL return for these arguments: the
// widest integer or real among them.
func commonType(pw *progWriter, args []st.Expression) string {
	best := ""
	times := map[string]bool{}
	for _, a := range args {
		t := pw.typ(a)
		if isTime(t) {
			times[t] = true
		}
		switch {
		case t == tWide, len(times) == 2:
			// TIME beside LTIME: the two scales meet only as nautilus's
			// milliseconds (times.go).
			return tWide
		case t == "LREAL":
			best = "LREAL"
		case isReal(t) && best != "LREAL":
			best = "REAL"
		case isInt(t) && !isReal(best) && (best == "" || best == tAnyInt || intWidth[t].bits > intWidth[best].bits):
			best = t
		case t == tAnyInt && best == "":
			best = tAnyInt
		case isBits(t) && best == "":
			best = t
		case t != "" && !isIntish(t) && !isReal(t):
			best = t
		}
	}
	return best
}

// wrap returns v (a LINT expression) wrapped to the integer type t the way
// nautilus wraps a store: two's complement for a signed type, modulo for
// an unsigned one. The result is converted to t, and is always in range.
func wrap(v, t string) string {
	w := intWidth[t]
	if t == "LINT" {
		return v
	}
	m := uint64(1) << w.bits
	v = "(" + v + ")" // MOD binds tighter than + and -
	if w.signed {
		h := m / 2
		return fmt.Sprintf("LINT_TO_%s(((%s + LINT#%d) MOD LINT#%d + LINT#%d) MOD LINT#%d - LINT#%d)", t, v, h, m, m, m, h)
	}
	return fmt.Sprintf("LINT_TO_%s((%s MOD LINT#%d + LINT#%d) MOD LINT#%d)", t, v, m, m, m)
}

// zero is the SCL start value of a type, for re-initialising temps.
func zero(t string) (string, bool) {
	switch {
	case t == "BOOL":
		return "FALSE", true
	case isInt(t), t == "BYTE", t == "WORD", t == "DWORD":
		return "0", true
	case t == "REAL", t == "LREAL":
		return "0.0", true
	case t == "TIME":
		return "T#0ms", true
	case t == "LTIME":
		return "LT#0ms", true
	}
	return "", false
}

// inRange reports whether n fits the integer type t.
func inRange(n int64, t string) bool {
	w := intWidth[t]
	if w.bits == 64 {
		return w.signed || n >= 0
	}
	if w.signed {
		h := int64(1) << (w.bits - 1)
		return n >= -h && n < h
	}
	return n >= 0 && n < int64(1)<<w.bits
}

// The CPU's duration ranges, in milliseconds: TIA's TIME is a 32-bit count
// of milliseconds, its LTIME a 64-bit count of nanoseconds.
const (
	maxTimeMs  = 2147483647
	maxLTimeMs = 9223372036854 // 9223372036854775807 ns, whole milliseconds
)

// timeLit prints a time literal for TIA's TIME, which is a 32-bit count of
// milliseconds, or says why it cannot be written exactly: a spelling the
// writer does not read exactly yet (a sub-millisecond unit, a fraction)
// or a value beyond the CPU's TIME, which is a limit of the CPU.
func timeLit(raw string) (string, string) {
	return durationLit(raw, "T#", "TIME", maxTimeMs, "32-bit milliseconds, about 24.8 days either way; an LTIME holds it")
}

// ltimeLit prints a time literal for TIA's LTIME. nautilus's LTIME counts
// milliseconds like its TIME, and TIA's LT# literal reads the same
// spelling as the same duration, nanoseconds underneath.
func ltimeLit(raw string) (string, string) {
	return durationLit(raw, "LT#", "LTIME", maxLTimeMs, "64-bit nanoseconds, about 292 years either way")
}

// durationLit is timeLit and ltimeLit: raw (a leading - allowed) as a
// literal with prefix, or why not.
func durationLit(raw, prefix, typ string, max int64, holds string) (string, string) {
	r := strings.TrimSpace(raw)
	body := strings.TrimPrefix(r, "-")
	ms, err := st.ParseTime(body)
	if err != nil {
		return "", err.Error()
	}
	if ms > max {
		return "", fmt.Sprintf("the time literal %s is beyond the CPU's %s (%s)", raw, typ, holds)
	}
	if strings.HasPrefix(r, "-") {
		ms = -ms
	}
	if tiaSpelled(body) {
		return prefix + r, "" // as written
	}
	// Respelled in whole d, h, m, s and ms, which TIA reads exactly:
	// T#1.5s is T#1s500ms, T#1_000ms is T#1s, T#2000us is T#2ms.
	return prefix + strings.TrimPrefix(ir.FormatDuration(ms), "T#"), ""
}

// tiaSpelled reports whether a duration is written in whole d, h, m, s
// and ms only (no fraction, no underscore, no us or ns), a spelling TIA
// takes as it stands.
func tiaSpelled(body string) bool {
	for i := 0; i < len(body); {
		j := i
		for j < len(body) && body[j] >= '0' && body[j] <= '9' {
			j++
		}
		k := j
		for k < len(body) && (body[k] < '0' || body[k] > '9') {
			k++
		}
		switch strings.ToLower(body[j:k]) {
		case "d", "h", "m", "s", "ms":
		default:
			return false
		}
		if j == i {
			return false
		}
		i = k
	}
	return body != ""
}

// durationConst prints a constant duration (a time literal, or a negated
// one) for a TIME or an LTIME, or says why the CPU cannot hold it; ok is
// false when e is not one.
func durationConst(e st.Expression, tt string) (lit, why string, ok bool) {
	neg := false
	if u, isU := e.(*st.UnaryExpr); isU && u.Op == "-" {
		neg, e = true, u.Operand
	}
	if tl, isTL := e.(*st.TypedLit); isTL && isTime(strings.ToUpper(tl.TypeName)) {
		e = tl.Inner
	}
	tl, isT := e.(*st.TimeLit)
	if !isT {
		return "", "", false
	}
	raw := tl.Raw
	if neg {
		raw = "-" + raw
	}
	if tt == "LTIME" {
		lit, why = ltimeLit(raw)
	} else {
		lit, why = timeLit(raw)
	}
	return lit, why, true
}

// timeMs is a time literal's milliseconds, or why the writer does not
// read the spelling exactly yet.
func timeMs(raw string) (int64, string) {
	if _, why := ltimeLit(raw); why != "" {
		return 0, why
	}
	r := strings.TrimSpace(raw)
	ms := st.ParseTimeMs(strings.TrimPrefix(r, "-"))
	if strings.HasPrefix(r, "-") {
		ms = -ms
	}
	return ms, ""
}

// holds reports whether every value of integer type from is a value of
// integer type to: then a conversion between them is exact and needs no
// wrap.
func holds(to, from string) bool {
	t, f := intWidth[to], intWidth[from]
	switch {
	case t.signed && f.signed:
		return t.bits >= f.bits
	case t.signed && !f.signed:
		return t.bits > f.bits
	case !t.signed && !f.signed:
		return t.bits >= f.bits
	}
	return false
}
