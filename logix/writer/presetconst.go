package writer

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/lang/ld"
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
	// opaque: the POU's declarations are not in blocks, so an expression
	// naming one of them is the run time's, never a library constant.
	opaque bool
	// tags are the manifest tags an ST PROGRAM names undeclared: implicit
	// globals that win over a library constant of the name, as in
	// nautilus, so an expression naming one is the run time's. (A ladder
	// POU's are among its declarations, declBlocks.)
	tags []string
}

// scope is the POU's constScope. An ST POU's is set where it is parsed;
// a ladder POU's is its declarations (declBlocks) and the libraries, so
// a local shadows a library constant of its name, as in nautilus.
func (lw *lowered) scope() constScope {
	if lw.cs != nil {
		return *lw.cs
	}
	lw.cs = &constScope{file: &st.Program{}, libs: parsedLibs(lw.opts.Libs, "")}
	if blocks, ok := lw.declBlocks(); ok {
		lw.cs.blocks = blocks
	} else {
		lw.cs.opaque = true
	}
	return *lw.cs
}

// declBlocks are a ladder POU's VAR blocks, rebuilt from its declarations
// in source order (deterministic; the Logix writer refuses a ladder VAR
// CONSTANT, so no fold here depends on it); ok is false when they do not
// parse back, and the scope is then opaque.
func (lw *lowered) declBlocks() ([]st.VarBlock, bool) {
	vars := make([]ld.VarDecl, 0, len(lw.vars))
	for _, v := range lw.vars {
		vars = append(vars, v)
	}
	return declBlocksOf(vars)
}

// declBlocksOf is declBlocks for any POU's declarations (an FBD
// routine's too).
func declBlocksOf(vars []ld.VarDecl) ([]st.VarBlock, bool) {
	sort.SliceStable(vars, func(i, j int) bool {
		if vars[i].Line != vars[j].Line {
			return vars[i].Line < vars[j].Line
		}
		return strings.ToLower(vars[i].Name) < strings.ToLower(vars[j].Name)
	})
	var b strings.Builder
	b.WriteString("PROGRAM nautilus_decls\n")
	sec := ""
	for _, v := range vars {
		s := strings.ToUpper(strings.TrimSpace(v.Section))
		if s == "" {
			s = "VAR"
		}
		if s != sec {
			if sec != "" {
				b.WriteString("END_VAR\n")
			}
			b.WriteString(s + "\n")
			sec = s
		}
		b.WriteString(v.Name + " : " + v.Type)
		if strings.TrimSpace(v.Init) != "" {
			b.WriteString(" := " + v.Init)
		}
		b.WriteString(";\n")
	}
	if sec != "" {
		b.WriteString("END_VAR\n")
	}
	b.WriteString("END_PROGRAM\n")
	p, err := st.Parse(b.String())
	if err != nil {
		return nil, false
	}
	return p.VarBlocks, true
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
	return foldPreset(lw.scope(), func(n string) bool { _, ok := lw.vars[strings.ToLower(n)]; return ok }, e, kind)
}

// foldPreset is presetConst over a scope; declared says whether a name
// is one of the POU's declarations.
func foldPreset(cs constScope, declared func(string) bool, e st.Expression, kind string) (text, why string) {
	hint := "TIME"
	if kind == "COUNTER" {
		hint = "LINT"
	}
	for _, r := range st.ExprRefs(e) {
		if declared(r.Root) && cs.opaque {
			return "", ""
		}
		for _, tag := range cs.tags {
			if strings.EqualFold(tag, r.Root) {
				return "", "" // a manifest tag, not a library constant
			}
		}
	}
	v, folded, err := st.ConstExpr(cs.file, cs.blocks, e, hint, cs.libs...)
	if err != nil {
		if le, ok := st.AsLowerError(err); ok {
			err = le.Err
		}
		return "", err.Error()
	}
	if !folded {
		return "", ""
	}
	if v.Kind != ir.TypeInt && v.Kind != ir.TypeTime {
		// Nautilus refuses it too: no IEC conversion makes a REAL (or a
		// BOOL, a STRING) a TIME or an integer implicitly.
		if kind == "TIMER" {
			return "", fmt.Sprintf("PT is a %s constant; nautilus doesn't pass a %s as TIME", v.Kind, v.Kind)
		}
		return "", fmt.Sprintf("PV is a %s constant; nautilus doesn't pass a %s as an integer", v.Kind, v.Kind)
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
