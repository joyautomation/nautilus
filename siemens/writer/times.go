package writer

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/st"
)

// TIME and LTIME (#1304).
//
// nautilus holds TIME and LTIME alike, as one 64-bit count of
// milliseconds (lang/ir conversions.go), and they assign freely to each
// other. TIA's TIME is a 32-bit count of milliseconds (about 24.8 days
// either way), its LTIME a 64-bit count of nanoseconds (about 292 years).
// So:
//
//   - A TIME is written as TIA's TIME and an LTIME as TIA's LTIME. Every
//     value the writer puts in an LTIME is a whole number of milliseconds,
//     1000000 nanoseconds each.
//   - Arithmetic on durations (+ - * / MOD, unary -, and MIN, MAX, SEL or
//     LIMIT mixing TIME with LTIME) is written as nautilus computes it:
//     LINT arithmetic on the milliseconds. A TIME reads as TIME_TO_LINT(t),
//     an LTIME as LTIME_TO_LINT(l) / 1000000 (exact: whole milliseconds),
//     a literal as its milliseconds. / and MOD go through the guarded
//     functions, so x / 0 is 0 as in nautilus. With a REAL the
//     milliseconds are converted to it, as nautilus reads them.
//   - TIME compared with TIME, or LTIME with LTIME, is native and exact.
//     A comparison with arithmetic in it, or of an LTIME with anything
//     else, compares the milliseconds.
//   - A store into a TIME or an LTIME saturates at the CPU's range.
//     nautilus keeps counting past it and no value the CPU holds equals
//     nautilus's, so the writer keeps the one that leaves every comparison
//     with a value in range as nautilus has it (a 25-day sum still compares
//     greater than T#24d); TIA's own overflow would wrap it negative. A
//     store into a TIME of anything but a constant is warned
//     (TimeRangeRule), a constant beyond it refused. An LTIME
//     saturates past about 292 years, which no plant duration reaches,
//     and is not warned.
//   - A TIME bound by reference to an LTIME (an in-out) is refused: one
//     store cannot hold both scales.

// lintMs is the LINT milliseconds of an LTIME expression s.
func lintMs(s string) string { return "(LTIME_TO_LINT(" + s + ") / LINT#1000000)" }

// wideExpr prints e as nautilus computes it at 64 bits: a duration as its
// milliseconds, integer arithmetic in LINT.
func (pw *progWriter) wideExpr(e st.Expression) string {
	wide := pw.wide
	pw.wide = true
	defer func() { pw.wide = wide }()
	return pw.expr(e, 0)
}

// timeStore prints the value of a store into a TIME or an LTIME (tt) the
// way nautilus stores it: its milliseconds, saturated where the CPU's
// type cannot hold them.
func (pw *progWriter) timeStore(v st.Expression, tt string, line int) string {
	if lit, why, ok := durationConst(v, tt); ok {
		if why != "" {
			pw.diag("siemens/time", line, why)
			return ""
		}
		return lit
	}
	vt := pw.typ(v)
	switch {
	case vt == tt:
		return pw.expr(v, 0)
	case vt == "TIME" && tt == "LTIME":
		// Every TIME is an LTIME's value: no saturation.
		return "LINT_TO_LTIME(TIME_TO_LINT(" + pw.expr(v, 0) + ") * LINT#1000000)"
	case tt == "TIME" && (isInt(vt) || isBits(vt) || vt == tAnyInt):
		// An integer as milliseconds (an FB's PT := 5000, which nautilus
		// warns about): native where every value of its type is a DINT
		// (#1802), else limited as any other store.
		if n, ok := pw.fold(v); ok {
			if n > maxTimeMs || n < -maxTimeMs-1 {
				pw.diag("siemens/time", line, fmt.Sprintf("%d milliseconds is beyond the CPU's TIME (32-bit milliseconds, about 24.8 days either way; an LTIME holds it)", n))
				return ""
			}
			return pw.expr(v, 0)
		}
		if vt == tAnyInt || dintMs(vt) {
			return pw.expr(v, 0)
		}
		if unsigned64(vt) {
			pw.gap("siemens/int-width", line, gapOther, "a "+vt+" stored into a TIME", "")
			return ""
		}
		return pw.saturate(toLINT(vt, pw.expr(v, 0)), "TIME", line)
	case vt == tWide, vt == "LTIME", tt == "LTIME" && (isIntish(vt) || vt == tAnyInt):
		s := pw.wideExpr(v)
		if s == "" {
			return ""
		}
		if tt == "LTIME" && (hasMul(v) || pw.has64(v)) {
			pw.ltimeWarned(line)
		}
		return pw.saturate(s, tt, line)
	}
	return pw.expr(v, 0)
}

// hasMul reports a multiplication anywhere in e: a product of durations
// passes even an LTIME's range quickly (51 min times 51 min).
func hasMul(e st.Expression) bool {
	switch x := e.(type) {
	case *st.BinaryExpr:
		return x.Op == "*" || hasMul(x.Left) || hasMul(x.Right)
	case *st.UnaryExpr:
		return hasMul(x.Operand)
	case *st.TypedLit:
		return hasMul(x.Inner)
	case *st.CallExpr:
		for _, a := range x.Args {
			if hasMul(a) {
				return true
			}
		}
		for _, a := range x.NamedArgs {
			if hasMul(a.Value) {
				return true
			}
		}
	}
	return false
}

// has64 reports a 64-bit integer or a REAL anywhere in e: TO_LTIME(li - 1)
// reads a LINT as milliseconds as LINT_TO_LTIME(li) does.
func (pw *progWriter) has64(e st.Expression) bool {
	if t := pw.typ(e); intWidth[t].bits == 64 || isReal(t) {
		return true
	}
	switch x := e.(type) {
	case *st.BinaryExpr:
		return pw.has64(x.Left) || pw.has64(x.Right)
	case *st.UnaryExpr:
		return pw.has64(x.Operand)
	case *st.CallExpr:
		for _, a := range x.Args {
			if pw.has64(a) {
				return true
			}
		}
		for _, a := range x.NamedArgs {
			if pw.has64(a.Value) {
				return true
			}
		}
	}
	return false
}

// ltimeWarned warns a store into an LTIME that can pass the CPU's range:
// one that multiplies, or converts a 64-bit integer or a REAL (a
// microsecond timestamp read as milliseconds passes it).
func (pw *progWriter) ltimeWarned(line int) {
	pw.w.warnings = append(pw.w.warnings, Diag{Rule: TimeRangeRule, Path: pw.path, Line: line,
		Message: "an LTIME stored here can differ if the value is beyond the CPU's LTIME (64-bit nanoseconds, about 106751 days either way): nautilus keeps counting (64-bit milliseconds); the CPU saturates at LT#106751d23h47m16s854ms (or its negative)"})
}

// saturate stores the LINT milliseconds s into a TIME or an LTIME,
// limited to the CPU's range (see above); a TIME is warned.
func (pw *progWriter) saturate(s, tt string, line int) string {
	if tt == "LTIME" {
		return "LINT_TO_LTIME(LIMIT(MN := LINT#-" + strconv.FormatInt(maxLTimeMs, 10) + ", IN := " + s + ", MX := LINT#" + strconv.FormatInt(maxLTimeMs, 10) + ") * LINT#1000000)"
	}
	pw.w.warnings = append(pw.w.warnings, Diag{Rule: TimeRangeRule, Path: pw.path, Line: line,
		Message: "a TIME stored here can differ if the value is beyond the CPU's TIME (32-bit milliseconds, about 24.8 days either way): nautilus keeps counting (64-bit milliseconds); the CPU saturates at T#24d20h31m23s647ms (or T#-24d20h31m23s648ms)"})
	return "LINT_TO_TIME(LIMIT(MN := LINT#-2147483648, IN := " + s + ", MX := LINT#2147483647))"
}

// timeAsReal prints a duration operand of REAL arithmetic: its
// milliseconds as the REAL (or LREAL) nautilus reads them as.
func (pw *progWriter) timeAsReal(e st.Expression) string {
	ft := "REAL"
	if pw.lreal {
		ft = "LREAL"
	}
	s := pw.wideExpr(e)
	if s == "" {
		return ""
	}
	return "LINT_TO_" + ft + "(" + s + ")"
}

// timeConversion writes a conversion to or from an LTIME, or between TIME
// and LTIME: through the milliseconds, as nautilus converts. ok is false
// for one it leaves to the caller (TIME with anything else).
func (pw *progWriter) timeConversion(name, from, to string, arg st.Expression, args []string, line int) (string, bool) {
	if to == "TIME" && (isInt(from) || isBits(from)) && !dintMs(from) && len(args) == 1 {
		// More than a DINT of milliseconds: limited as a store is.
		if unsigned64(from) {
			pw.gap("siemens/int-width", line, gapOther, name, "")
			return "", true
		}
		if n, ok := pw.fold(arg); ok {
			if n > maxTimeMs || n < -maxTimeMs-1 {
				pw.diag("siemens/time", line, fmt.Sprintf("%s of %d milliseconds, beyond the CPU's TIME (32-bit milliseconds, about 24.8 days either way; an LTIME holds it)", name, n))
				return "", true
			}
			return "", false
		}
		return pw.saturate(toLINT(from, args[0]), "TIME", line), true
	}
	if from != "LTIME" && to != "LTIME" {
		return "", false
	}
	if len(args) != 1 {
		pw.diag("siemens/call", line, fmt.Sprintf("%s takes one argument", name))
		return "", true
	}
	a := args[0]
	switch {
	case from == to:
		return a, true
	case from == "STRING" || to == "STRING":
		pw.gap("siemens/function", line, gapStringConv, name, "")
		return "", true
	case from == "TIME":
		return "LINT_TO_LTIME(TIME_TO_LINT(" + a + ") * LINT#1000000)", true
	case to == "TIME":
		return pw.saturate(lintMs(a), "TIME", line), true
	case from == "LTIME" && to == "BOOL":
		// The milliseconds, as nautilus reads them: an LTIME of 0.5 ms
		// written from outside is FALSE in both.
		return "(" + lintMs(a) + " <> 0)", true
	case from == "LTIME" && to == "LINT":
		return lintMs(a), true
	case from == "LTIME" && (isInt(to) || isBits(to) || isReal(to)):
		// The milliseconds, converted as a LINT is (an integer wraps).
		return pw.conversion("LINT_TO_"+to, "LINT", to, nil, []string{lintMs(a)}, line), true
	case to == "LTIME" && from == "BOOL":
		return "SEL(G := " + a + ", IN0 := LT#0ms, IN1 := LT#1ms)", true
	case to == "LTIME" && (isInt(from) || isBits(from)):
		if unsigned64(from) {
			pw.gap("siemens/int-width", line, gapOther, name, "")
			return "", true
		}
		if intWidth[from].bits == 64 {
			pw.ltimeWarned(line)
			return pw.saturate(toLINT(from, a), "LTIME", line), true
		}
		// At most 32 bits of milliseconds: every one is an LTIME's value.
		return "LINT_TO_LTIME(" + toLINT(from, a) + " * LINT#1000000)", true
	case to == "LTIME" && isReal(from):
		// nautilus rounds to the millisecond, half to even, and faults
		// the scan past its range or on NaN; the CPU's REAL_TO_LINT rounds
		// the same way (TIA's documentation) and sets ENO FALSE.
		if !realConstFits(arg, "LINT", math.RoundToEven) {
			pw.divergesAs(ConversionRangeRule, line, name, "the value is beyond the 64-bit range of milliseconds (or is NaN)", from+"_TO_LINT sets ENO FALSE")
		}
		if !isNumberConst(arg) {
			pw.ltimeWarned(line)
		}
		return pw.saturate(from+"_TO_LINT("+a+")", "LTIME", line), true
	}
	pw.gap("siemens/function", line, gapOther, name, "")
	return "", true
}

// beyondTime reports a constant duration the CPU's TIME cannot hold: in a
// comparison it is compared as milliseconds, not written as a TIME.
func (pw *progWriter) beyondTime(e st.Expression) bool {
	lit, why, ok := durationConst(e, "LTIME")
	if !ok || why != "" {
		return false
	}
	ms, why := timeMs(strings.TrimPrefix(lit, "LT#"))
	return why == "" && (ms > maxTimeMs || ms < -maxTimeMs-1)
}

// timeScaleDiffers reports whether a and b are TIME and LTIME, or arrays
// whose elements are: one TIA copies (or passes by reference) bit for bit,
// milliseconds into nanoseconds or back. (nautilus refuses a STRUCT
// assigned to another STRUCT type.)
func timeScaleDiffers(a, b string) bool {
	a, b = strings.ToUpper(strings.TrimSpace(a)), strings.ToUpper(strings.TrimSpace(b))
	if isTime(a) && isTime(b) {
		return a != b
	}
	if isArrayType(a) && isArrayType(b) {
		ea, eb := a[strings.LastIndex(a, " OF ")+4:], b[strings.LastIndex(b, " OF ")+4:]
		return isTime(ea) && isTime(eb) && ea != eb
	}
	return false
}

// timeArrayRefused refuses a whole array copied between TIME and LTIME
// elements (an assignment, a by-value input): TIA copies the bits, a
// millisecond count into a nanosecond one.
func (pw *progWriter) timeArrayRefused(from, to string, line int) {
	pw.diag("siemens/time", line, fmt.Sprintf("an %s is copied into an %s: TIA copies an array as it is, and its TIME counts milliseconds where its LTIME counts nanoseconds; copy it element by element", from, to))
}

// dintMs reports whether every value of integer or bit-string type t is a
// DINT: as milliseconds, a TIME the CPU holds.
func dintMs(t string) bool {
	if isBits(t) {
		t = unsignedOf(t)
	}
	return holds("DINT", t)
}
