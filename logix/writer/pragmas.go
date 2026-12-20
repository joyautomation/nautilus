package writer

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/lang/ld"
	"github.com/joyautomation/nautilus/logix/pragma"
)

// pragmaAt is the (* @logix ... *) pragma bound to the declaration on line
// of src (1-based), if any. A source's pragmas are read once, and what is
// wrong with them is reported once, at the first declaration that asks.
func (lw *lowered) pragmaAt(src string, line int) (pragma.Found, bool) {
	root := lw.top()
	if root.pragmas == nil {
		root.pragmas = map[string]map[int]pragma.Found{}
	}
	by, seen := root.pragmas[src]
	if !seen {
		fs, errs := pragma.Scan(src)
		by = pragma.ByLine(fs)
		root.pragmas[src] = by
		for _, e := range errs {
			lw.diag(rulePragma, e.Line, "", "%s", e.Msg)
		}
	}
	f, ok := by[line]
	return f, ok
}

var pragArrayRe = regexp.MustCompile(`(?i)^\s*ARRAY\s*\[[^\]]*\]\s*OF\s+`)

// pragElemType is the element type of an ARRAY type text, else the text.
func pragElemType(t string) string {
	return strings.TrimSpace(pragArrayRe.ReplaceAllString(t, ""))
}

// pragmaRadixOK reports whether Logix lets a tag of this type show the radix.
func pragmaRadixOK(dataType, radix string) bool {
	switch strings.ToUpper(dataType) {
	case "BOOL", "SINT", "INT", "DINT":
		switch radix {
		case "Decimal", "Hex", "Binary", "Octal", "ASCII":
			return true
		}
	case "LINT":
		switch radix {
		case "Decimal", "Hex", "Binary", "Octal", "ASCII", "Date/Time", "Date/Time (ns)":
			return true
		}
	case "REAL", "LREAL":
		return radix == "Float" || radix == "Exponential"
	}
	return false
}

// checkPragmaFor refuses an attribute the declaration's type or kind cannot
// take; what holds returns true. what names the declaration for the message.
//
// valued says the declaration is written with a value (a local tag, a
// parameter's default, a UDT member in the data of a tag of that type), which this writer spells only in decimal, float and
// exponential, hex, octal and binary: an ASCII or Date/Time radix on one is
// our gap, refused rather than written with a value Studio would not read
// the same. dataType may be an ARRAY type text: the radix is the element's.
func (lw *lowered) checkPragmaFor(f pragma.Found, dataType, what string, structured, valued bool, allowed ...string) bool {
	ok := true
	dataType = pragElemType(dataType)
	for _, k := range f.Keys {
		has := false
		for _, a := range allowed {
			has = has || a == k
		}
		if !has {
			lw.diag(rulePragma, f.Line, "", "%s: @logix %s does not apply here (it takes %s; line %d of the file that declares it)", what, k, strings.Join(allowed, ", "), f.Line)
			ok = false
		}
	}
	if f.Radix != "" {
		if structured {
			lw.diag(rulePragma, f.Line, "", "%s: a structure, timer or string has no display radix; remove radix", what)
			ok = false
		} else if !pragmaRadixOK(dataType, f.Radix) {
			lw.diag(rulePragma, f.Line, "", "%s: radix %s is not one Logix lets a %s show (@logix on line %d of the file that declares it)", what, f.Radix, dataType, f.Line)
			ok = false
		} else if valued && (f.Radix == "ASCII" || strings.HasPrefix(f.Radix, "Date/Time")) {
			lw.diag(rulePragma, f.Line, "", "%s: nautilus does not write a value in the %s radix yet (our gap); the @logix on line %d of the file that declares it cannot be carried here: remove radix, or set it on the tag in Studio after download", what, f.Radix, f.Line)
			ok = false
		}
	}
	return ok
}

var fbNameRe = regexp.MustCompile(`(?i)^\s*FUNCTION_BLOCK\s+([A-Za-z_][A-Za-z0-9_]*)`)

// aoiPragma is the @logix pragma on the FUNCTION_BLOCK line of block name.
func (lw *lowered) aoiPragma(src, name string) (pragma.Found, bool) {
	lines := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")
	for i, l := range lines {
		if m := fbNameRe.FindStringSubmatch(l); m != nil && strings.EqualFold(m[1], name) {
			f, ok := lw.pragmaAt(src, i+1)
			return f, ok && f.FB
		}
	}
	return pragma.Found{}, false
}

func boolText(b bool) string { return fmt.Sprint(b) }

// takeReset takes a CTU instance's reset: RES (resetRES), or a timer's
// reset: after (resetAfter), off its pragma f and reports whether f states
// anything else. On another type it is refused.
func (lw *lowered) takeReset(f *pragma.Found, v ld.VarDecl) bool {
	if !f.ResetRES && !f.ResetAfter {
		return true
	}
	typ := strings.ToUpper(pragElemType(v.Type))
	switch {
	case f.ResetRES && typ != "CTU":
		lw.diag(rulePragma, f.Line, "", "%s: @logix reset: RES is for a CTU (it keeps an imported counter's RES); on a %s, say reset: after (a TON) or remove it", v.Name, typ)
		return false
	case f.ResetAfter && typ != "TON" && typ != "TONR":
		lw.diag(rulePragma, f.Line, "", "%s: @logix reset: after is for a TON (it keeps an imported timer's RES right after it); on a %s, say reset: RES (a CTU) or remove it", v.Name, typ)
		return false
	case f.ResetAfter && v.Type != pragElemType(v.Type):
		lw.diag(rulePragma, f.Line, "", "%s: @logix reset: after is for one timer, not an array of them; remove it", v.Name)
		return false
	}
	if lw.resetRES == nil {
		lw.resetRES, lw.resetAfter = map[string]int{}, map[string]bool{}
	}
	lw.resetRES[strings.ToLower(v.Name)] = v.Line
	lw.resetAfter[strings.ToLower(v.Name)] = f.ResetAfter
	f.Keys = slices.DeleteFunc(f.Keys, func(k string) bool { return k == "reset" })
	return len(f.Keys) > 0
}

// hasResetRES reports that counter base's pragma says reset: RES.
func (lw *lowered) hasResetRES(base string) bool {
	_, ok := lw.resetRES[strings.ToLower(base)]
	return ok && !lw.resetAfter[strings.ToLower(base)]
}

// hasResetAfter reports that timer base's pragma says reset: after.
func (lw *lowered) hasResetAfter(base string) bool { return lw.resetAfter[strings.ToLower(base)] }

// checkResetBound, after the rungs, warns of a reset: RES whose counter no
// rung resets (its R := gone): the pragma has nothing to write.
func (lw *lowered) checkResetBound() {
	lw.checkResetReaders()
	top := lw.top()
	for _, name := range slices.Sorted(maps.Keys(lw.resetRES)) {
		line := lw.resetRES[name]
		if line < 0 || lw.opts.Quiet[ruleResetUnused] || allowed(lw.allows, ruleResetUnused, line) {
			continue
		}
		msg := fmt.Sprintf("%s: @logix reset: RES, but no rung binds its R: the pragma has nothing to write; remove it", name)
		if lw.resetAfter[name] {
			msg = fmt.Sprintf("%s: @logix reset: after, but no rung binds its Reset: the pragma has nothing to write; remove it", name)
		}
		if lw != top {
			msg, line = fmt.Sprintf("block %s, line %d of its source: %s", lw.opts.Program, line, msg), 0
		}
		top.warns = append(top.warns, Diag{Rule: ruleResetUnused, Line: line, Message: msg})
		if top.opts.Warn != nil {
			top.opts.Warn(tagged(ruleResetUnused, msg))
		}
	}
}

// checkResetReaders refuses a timer with @logix reset: after that a rung
// reads outside its own rung after the call (or ahead of the call): the
// controller resets it at the RES right after, nautilus at the next call,
// so such a rung would see the done bit where the controller never does.
func (lw *lowered) checkResetReaders() {
	reads := func(text, t string) bool {
		for _, b := range operandBases(text) {
			if i := strings.IndexAny(b, ".["); strings.EqualFold(b, t) || i > 0 && strings.EqualFold(b[:i], t) {
				return true
			}
		}
		return false
	}
	for t, on := range lw.resetAfter {
		// no RES is written (the mark's Reset is gone: the unused warning
		// says so), so nothing is reset after the TON and no rung can see it
		if !on || lw.resetRES[t] != -1 {
			continue
		}
		calls := 0
		for _, r := range lw.rungs {
			call := strings.Index(strings.ToLower(r.Text), "ton("+t+",")
			if call >= 0 {
				if calls++; calls > 1 {
					lw.diag(ruleResetAfter, r.Line, r.Source, "%s: @logix reset: after, but %s calls the timer too: it is reset by the RES right after its one TON; call it once, or delete the mark", t, r.Source)
				}
			}
			if call >= 0 && !reads(r.Text[:call], t) {
				// the TON's rung: what follows the call may read the timer,
				// not write it (t.DN or t.ACC would be set where the RES,
				// on the controller, never lets it be seen)
				if terms, err := l5x.ParseRung(r.Text + ";"); err == nil {
					ins := l5x.Instrs(terms)
					at := slices.IndexFunc(ins, func(in *l5x.Instr) bool {
						return strings.EqualFold(in.Mnemonic, "TON") && len(in.Args) > 0 && strings.EqualFold(in.Args[0], t)
					})
					if at >= 0 {
						if w := l5x.NamesTag(ins[at+1:], t, lw.aliasOf, lw.stores); w != nil {
							lw.diag(ruleResetAfter, r.Line, r.Source, "%s: @logix reset: after, but %s writes the timer after its TON (%s): the controller resets it at the RES right after, so only the TON writes it; move the write onto another rung, or delete the mark (then the RES goes ahead of the TON, nautilus's own order)", t, r.Source, w)
						}
					}
				}
			}
			if !reads(r.Text, t) || r.reset != "" && strings.EqualFold(r.reset, t) || call >= 0 && !reads(r.Text[:call], t) {
				continue
			}
			lw.diag(ruleResetAfter, r.Line, r.Source, "%s: @logix reset: after, but %s reads it outside the TON's own rung after the call: the controller resets it at the RES right after, so there the done bit is on only between the two; move the read onto the TON's rung after it, or delete the mark (then the RES goes ahead of the TON, nautilus's own order)", t, r.Source)
		}
	}
}
