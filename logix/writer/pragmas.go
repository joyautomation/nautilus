package writer

import (
	"fmt"
	"regexp"
	"strings"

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
func (lw *lowered) checkPragmaFor(f pragma.Found, dataType, what string, structured bool, allowed ...string) bool {
	ok := true
	for _, k := range f.Keys {
		has := false
		for _, a := range allowed {
			has = has || a == k
		}
		if !has {
			lw.diag(rulePragma, f.Line, "", "%s: @logix %s does not apply here (it takes %s)", what, k, strings.Join(allowed, ", "))
			ok = false
		}
	}
	if f.Radix != "" {
		if structured {
			lw.diag(rulePragma, f.Line, "", "%s: a structure, timer or string has no display radix; remove radix", what)
			ok = false
		} else if !pragmaRadixOK(dataType, f.Radix) {
			lw.diag(rulePragma, f.Line, "", "%s: radix %s is not one Logix lets a %s show", what, f.Radix, dataType)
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
