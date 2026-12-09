package writer

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/lang/st"
)

// A timer's PT and a counter's PV are a Logix structure's PRE, a DINT
// (milliseconds for a timer). What is bound to one is folded as nautilus
// folds it (st.ConstExpr): a constant is written as its value, so Logix
// never computes it in DINT arithmetic where nautilus computes in 64
// bits, and a constant no PRE can hold is refused by line (#1817, #1814).
// An expression that reads a variable is the run time's, written as is.

// constScope is what a POU's constant expressions may name: the parsed
// source, the POU's VAR blocks and the project's libraries.
type constScope struct {
	file   *st.Program
	blocks []st.VarBlock
	libs   []*st.Program
}

// scope is the POU's constScope; a ladder POU's holds the libraries'
// constants only.
func (lw *lowered) scope() constScope {
	if lw.cs != nil {
		return *lw.cs
	}
	lw.cs = &constScope{file: &st.Program{}, libs: parsedLibs(lw.opts.Libs, "")}
	return *lw.cs
}

// presetKind names the preset target is, "TIMER" for inst.PT and
// "COUNTER" for inst.PV (inst a TON, TOF, TONR or CTU, or an element of
// an array of them), or "".
func (lw *lowered) presetKind(target string) string {
	i := strings.LastIndex(target, ".")
	if i < 0 {
		return ""
	}
	base, _ := splitRef(target[:i])
	v, ok := lw.vars[strings.ToLower(base)]
	if !ok {
		return ""
	}
	typ := strings.ToUpper(strings.TrimSpace(v.Type))
	if j := strings.LastIndex(typ, " OF "); strings.HasPrefix(typ, "ARRAY") && j >= 0 {
		typ = strings.TrimSpace(typ[j+4:])
	}
	member := strings.ToUpper(strings.TrimSpace(target[i+1:]))
	switch lw.blockType(typ) {
	case "TIMER", "FBD_TIMER":
		if member == "PT" {
			return "TIMER"
		}
	case "COUNTER", "FBD_COUNTER":
		if member == "PV" {
			return "COUNTER"
		}
	}
	return ""
}

// presetConst folds e, bound to a preset of kind ("TIMER" or "COUNTER").
// text is the folded value for a constant, "" for an expression the run
// time computes; why is set when it is refused.
func (lw *lowered) presetConst(e st.Expression, kind string) (text, why string) {
	cs := lw.scope()
	hint := "TIME"
	if kind == "COUNTER" {
		hint = "LINT"
	}
	v, folded, err := st.ConstExpr(cs.file, cs.blocks, e, hint, cs.libs...)
	if err != nil {
		if le, ok := st.AsLowerError(err); ok {
			err = le.Err
		}
		return "", err.Error()
	}
	if !folded || v.Kind != ir.TypeInt && v.Kind != ir.TypeTime {
		return "", ""
	}
	if why := presetRangeWhy(kind, v.I); why != "" {
		return "", why
	}
	return strconv.FormatInt(v.I, 10), ""
}

// presetRangeWhy says why a constant preset n is no Logix PRE, or "".
func presetRangeWhy(kind string, n int64) string {
	if kind == "TIMER" {
		switch {
		case n < 0:
			return fmt.Sprintf("PT is %d ms, negative, which a Logix timer preset cannot be", n)
		case n > math.MaxInt32:
			return fmt.Sprintf("PT is %d ms, beyond the DINT of milliseconds a Logix timer preset holds (about 24.8 days)", n)
		}
		return ""
	}
	switch {
	case n < math.MinInt32 || n > math.MaxInt32:
		return fmt.Sprintf("PV is %d, beyond the DINT a Logix counter preset holds", n)
	case n < 0:
		// A nautilus CTU's Q is CV >= PV from the first call and after a
		// reset; a Logix counter's DN is cleared by its reset and set as
		// it counts. For a negative preset they are not shown to agree.
		return fmt.Sprintf("PV is %d: the Logix writer doesn't write a negative counter preset yet (#1814)", n)
	}
	return ""
}
