package writer

import (
	"regexp"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/lang/ld"
	"github.com/joyautomation/nautilus/logix/pragma"
)

// A variable that stands for a block's .PRE (#700). Logix programs set a
// timer's or counter's preset with a data instruction (MUL(sp,1000,t.PRE)
// ahead of TON(t,?,?)), and nautilus has no .PRE to write, so the importer
// gives the preset a DINT variable of its own, marked
//
//	t_PRE : DINT := 5000; (* @logix pre-of: t *)
//
// The writer folds it back: no tag is written for the variable, every use of
// it is spelled t.PRE, and the call that runs t on it (PT := TO_TIME(t_PRE),
// PV := c_PRE) needs no MOVE ahead of its rung. The variable's value is
// the block's PRE in the tag's data, as the export had it. A use the fold
// cannot reproduce exactly (the variable feeding another block's preset)
// is refused by line, never written differently.

// preAlias is what a pre-of variable stands for.
type preAlias struct {
	inst string // t, or Ts[2]
	init int64  // the variable's initial value: the block's PRE in the tag's data
	line int
	name string // the variable's own spelling
	// bound counts the boxes of inst whose preset is this variable.
	bound int
}

// notePreOf records a variable's pre-of pragma. Nothing is declared as a
// tag for it.
func (lw *lowered) notePreOf(v ld.VarDecl, pf pragma.Found) {
	if lw.st {
		lw.diag(rulePragma, pf.Line, "", "%s: @logix pre-of: is for a ladder program (the importer never writes it in ST); an ST program sets a preset in PT or PV", v.Name)
		return
	}
	if !strings.EqualFold(strings.TrimSpace(v.Type), "DINT") {
		lw.diag(rulePragma, pf.Line, "", "%s: @logix pre-of: stands for a preset, which is a DINT; this is %s", v.Name, strings.TrimSpace(v.Type))
		return
	}
	init := int64(0)
	if s := strings.TrimSpace(v.Init); s != "" {
		n, ok := parseInt(s)
		if !ok {
			lw.diag(ruleInit, v.Line, "", "%s: initial value %q is not an integer literal; @logix pre-of: carries the block's PRE in its tag data", v.Name, s)
			return
		}
		init = n
	}
	if lw.preOf == nil {
		lw.preOf = map[string]preAlias{}
	}
	lw.preOf[strings.ToLower(v.Name)] = preAlias{inst: strings.ReplaceAll(pf.PreOf, " ", ""), init: init, line: v.Line, name: v.Name}
}

// preAliasOf is the pre-of alias a name is, if it is one.
func (lw *lowered) preAliasOf(name string) (preAlias, bool) {
	a, ok := lw.preOf[strings.ToLower(strings.TrimSpace(name))]
	return a, ok
}

// foldedPre handles a block's preset that is a pre-of variable (val is it,
// or TO_TIME of it): when the variable stands for this very block's .PRE,
// the preset is already in the block, so there is no MOVE ahead of its rung
// and the variable's value is the PRE in the tag's data. Any other pre-of
// variable feeding the preset is refused. It reports true when it dealt
// with the preset, refused or not.
func (c *rungCtx) foldedPre(e ld.Element, instBase, instIdx string, literalIdx bool, idx int, st, val string) bool {
	name := strings.TrimSpace(val)
	if st == "TIMER" {
		if v, ok := toTimeOfVar(name); ok {
			name = v
		}
	}
	a, ok := c.lw.preAliasOf(name)
	if !ok || strings.ContainsAny(name, ".[") {
		return false
	}
	if !strings.EqualFold(strings.ReplaceAll(e.Inst, " ", ""), a.inst) {
		c.lw.diag(rulePreset, c.r.Line, c.r.Name, "%s:%s: preset %q stands for the .PRE of %s (@logix pre-of, line %d), not of this block; the Logix writer carries it only on %s", e.Inst, e.Type, val, a.inst, a.line, a.inst)
		return true
	}
	tag := c.lw.findTag(instBase)
	if tag == nil {
		return false
	}
	a.bound++
	c.lw.preOf[strings.ToLower(name)] = a
	c.lw.notePreMove(preKey(instBase, literalIdx, idx)) // the PRE is in the tag's data, not a code value (CodeValues)
	switch {
	case instIdx == "":
		tag.Preset, tag.PresetLit = a.init, true
	case literalIdx:
		if tag.Presets == nil {
			tag.Presets = map[int]int64{}
		}
		tag.Presets[idx] = a.init
	}
	return true
}

// checkPreOfInstances validates every pre-of variable's instance, before
// the rungs are lowered: a declared TIMER or COUNTER (a literal, in-bounds
// element of an array of them), one variable to an instance. It writes the
// instance in its declared spelling.
func (lw *lowered) checkPreOfInstances() {
	seen := map[string]string{}
	for _, key := range lw.preOfKeys() {
		a := lw.preOf[key]
		base, rest := splitRef(a.inst)
		tag := lw.findTag(base)
		bad := func(why string) {
			lw.diag(rulePragma, a.line, "", "%s: @logix pre-of: %s: %s", a.name, a.inst, why)
		}
		if tag == nil || tag.DataType != "TIMER" && tag.DataType != "COUNTER" {
			bad("not a declared timer or counter of this program")
			continue
		}
		inst := tag.Name
		if rest == "" {
			if tag.Dim > 0 {
				bad(tag.Name + " is an array; name an element, " + tag.Name + "[0]")
				continue
			}
		} else {
			n, ok := parseInt(strings.TrimSuffix(strings.TrimPrefix(rest, "["), "]"))
			if !strings.HasPrefix(rest, "[") || !strings.HasSuffix(rest, "]") || !ok || tag.Dim == 0 || n < 0 || int(n) >= tag.Dim {
				bad(tag.Name + " has no element " + rest + " (a literal index in bounds)")
				continue
			}
			inst += rest
		}
		if other, dup := seen[strings.ToLower(inst)]; dup {
			bad("another variable (" + other + ") already stands for the .PRE of " + inst)
			continue
		}
		seen[strings.ToLower(inst)] = a.name
		a.inst = inst
		lw.preOf[key] = a
	}
}

// checkPreOfBound, after the rungs: a pre-of variable folds only when a
// box of its instance takes it as the preset (PT := TO_TIME(t_PRE), PV :=
// c_PRE). Otherwise nothing says the variable is still the block's PRE.
func (lw *lowered) checkPreOfBound() {
	for _, key := range lw.preOfKeys() {
		a := lw.preOf[key]
		if a.bound == 0 {
			lw.diag(rulePragma, a.line, "", "%s: @logix pre-of: %s, but no box of %s takes %s as its preset any more; it is no longer the block's PRE. Bind it again or drop the pragma", a.name, a.inst, a.inst, a.name)
		}
	}
}

// preAliasIn is a pre-of variable named inside text (an index, a member
// path), or "".
func (lw *lowered) preAliasIn(text string) string {
	for _, a := range lw.preOf {
		if regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(a.name) + `\b`).MatchString(text) {
			return a.name
		}
	}
	return ""
}

// preOfKeys is the pre-of variables, in the order they were declared.
func (lw *lowered) preOfKeys() []string {
	keys := make([]string, 0, len(lw.preOf))
	for k := range lw.preOf {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return lw.preOf[keys[i]].line < lw.preOf[keys[j]].line })
	return keys
}
