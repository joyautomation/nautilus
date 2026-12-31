package writer

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/fbcatalog"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/lang/ld"
	"github.com/joyautomation/nautilus/lang/st"
)

// Structured Text routines (logix-authoring.md §7, Phase D). Logix ST is
// close to IEC ST, and the writer keeps it close: assignments, IF / CASE /
// FOR / WHILE / REPEAT, EXIT, the operators, the maths functions, member
// and index access all come out as written. The places the dialects part:
//
//	BOOL literals            TRUE / FALSE → 1 / 0
//	TIME                     a DINT of milliseconds, everywhere in ST
//	t(IN := x, PT := T#2S)   t is an FBD_TIMER; the call becomes
//	                         t.PRE := 2000; t.TimerEnable := x;
//	                         t.Reset := NOT x; TONR(t);
//	                         (Reset mirrors IEC TON: ET and Q clear the
//	                         scan IN drops; TONR alone would hold ACC)
//	t:TOF                    TOFR(t), no Reset — TOFR already restarts
//	                         from the input's rising edge
//	c(CU := x, PV := 3, R := r)   c is an FBD_COUNTER; CUEnable, PRE,
//	                         Reset, then CTUD(c); with R, an undo of
//	                         the recount of a CU held as R drops
//	t.Q t.ET t.IN c.CV c.CU  t.DN t.ACC t.TimerEnable c.ACC c.CUEnable
//	Q => y                   y := t.DN; after the call
//	EXPT(a, b)               a ** b
//	X_TO_Y(v), TO_Y(v)       Logix that computes the same, or refused
//	                         (logix/conversion): narrowing as a wrap in
//	                         integer arithmetic, int → REAL as v or
//	                         (v * 1.0), BOOL → number as an IF; REAL →
//	                         integer as a plain store of the whole
//	                         right-hand side (convert.go)
//	Run, Mode#Run            the enumeration member's value (enum.go)
//
// Strings are strings.go's: the string instructions as the whole
// right-hand side, LEN(s) as s.LEN, compares as written (#1842).
//
// Refused by name: the other string functions, MIN / MAX / LIMIT /
// SEL / MUX (no Logix ST function; write the IF), ATAN2, user FUNCTIONs
// and FUNCTION_BLOCKs (Phase D step 3: AOIs), RETURN, CONTINUE, and a
// positional FB argument.

// stBlockTypes are the Logix structures an ST routine drives.
var stBlockTypes = map[string]string{"TON": "FBD_TIMER", "TOF": "FBD_TIMER", "CTU": "FBD_COUNTER", "TONR": "FBD_TIMER"}

var stMemberRewrite = map[string]map[string]string{
	"FBD_TIMER":   {"Q": "DN", "ET": "ACC", "IN": "TimerEnable", "PT": "PRE"},
	"FBD_COUNTER": {"Q": "DN", "CV": "ACC", "CU": "CUEnable", "PV": "PRE"},
}

// stOutputs are the outputs an ST call can capture with =>.
var stOutputs = map[string]string{"FBD_TIMER": "Q and ET", "FBD_COUNTER": "Q and CV"}

// stMembersOf lists the members an ST routine reads, and their Logix names.
func stMembersOf(structType string) string {
	if structType == "FBD_TIMER" {
		return "Q (DN), ET (ACC), IN (TimerEnable), PT (PRE)"
	}
	return "Q (DN), CV (ACC), CU (CUEnable), PV (PRE)"
}

// stFuncs are the functions Logix ST spells the same way.
var stFuncs = map[string]bool{"ABS": true, "SQRT": true, "LN": true, "LOG": true, "EXP": true, "SIN": true, "COS": true, "TAN": true, "TRUNC": true}

// stRejected names the functions with no Logix ST equivalent.
var stRejected = map[string]string{
	"MIN": "write the IF", "MAX": "write the IF", "LIMIT": "write the IFs", "SEL": "write the IF", "MUX": "write the CASE",
	"ATAN2": "Logix ST has ATAN only", "LEFT": "no Logix string instruction is mapped to it (#1842)",
	"RIGHT": "no Logix string instruction is mapped to it (#1842)", "MID": "not mapped until measured on a controller (#1842)",
	"CONCAT": "CONCAT is written only as the whole right-hand side of an assignment of two string tags into a string, d := CONCAT(a, b) (#1842: no temporary tag is made for a nested call)",
	"INSERT": "not mapped until measured on a controller (#1842)", "DELETE": "not mapped until measured on a controller (#1842)",
	"REPLACE": "no Logix string instruction is mapped to it (#1842)", "FIND": "not mapped until measured on a controller (#1842)",
}

// WriteST lowers an ST PROGRAM to an L5X controller export with one ST
// routine. Diagnostics are returned with a nil document when any rule
// fires.
func WriteST(src string, opts Options) ([]byte, []Diag, error) {
	if err := refuseIncomplete(src, opts.Libs...); err != nil {
		return nil, nil, err
	}
	if err := errUploadNotFBD(opts); err != nil {
		return nil, nil, err
	}
	lw, err := lowerST(src, opts)
	if err != nil {
		return nil, nil, err
	}
	lw.refuseUnsendable()
	if len(lw.diags) > 0 {
		return nil, lw.diags, nil
	}
	if err := errControllerAttrs(lw.opts); err != nil {
		return nil, nil, err
	}
	return emit(lw, lw.opts), nil, nil
}

// CheckST runs the ST rules over source.
func CheckST(src string, libs ...string) ([]Diag, error) {
	lw, err := lowerST(src, Options{Libs: libs})
	if err != nil {
		return nil, err
	}
	return lw.diags, nil
}

func lowerST(src string, opts Options) (*lowered, error) {
	prog, err := st.Parse(src)
	if err != nil {
		return nil, err
	}
	if prog.Name == "" || !strings.EqualFold(prog.TopKeyword, "PROGRAM") {
		return nil, fmt.Errorf("logix writer: source declares no PROGRAM")
	}
	opts = opts.withDefaults(prog.Name)
	allows, _ := logixAllows(src)
	m := &ld.Model{Name: prog.Name}
	var unfolded []Diag
	libs := parsedLibs(opts.Libs, src)
	for _, vb := range prog.VarBlocks {
		for _, v := range vb.Variables {
			init, why := declInit(prog, prog.VarBlocks, v, libs)
			if why != "" {
				// Refused below; still declared, so the body's uses of
				// it say nothing more.
				unfolded = append(unfolded, Diag{Line: v.Pos.Line, Message: v.Name + ": " + why})
			}
			m.Vars = append(m.Vars, ld.VarDecl{Name: v.Name, Type: v.Datatype, Init: init, Section: vb.Kind, Line: v.Pos.Line})
		}
	}
	lw := &lowered{model: m, opts: opts, allows: allows, vars: map[string]ld.VarDecl{},
		presetVars: map[string]bool{}, genNames: map[string]string{}, st: true, aois: map[string]*aoiDef{}, src: src,
		clocks: map[string]bool{}, clockUsed: map[string]bool{}}
	if len(prog.FBDecls) > 0 || len(prog.TypeDecls) > 0 {
		// Blocks and types declared beside an ST program are its own
		// library.
		lw.opts.Libs = append([]string{src}, lw.opts.Libs...)
	}
	for _, d := range unfolded {
		lw.diag(ruleInit, d.Line, "", "%s", d.Message)
	}
	lw.cs = &constScope{file: prog, blocks: prog.VarBlocks, libs: libs}
	lw.loadTypes()
	for _, vb := range prog.VarBlocks {
		for _, v := range vb.Variables {
			if _, ok := v.Initial.(*st.StructInit); ok && !lw.blockSourceExists(v.Datatype) {
				// Dropped silently, the tag would start at zero on the
				// controller where nautilus starts it at the initializer.
				// An Add-On Instruction instance's is its data (aoidata.go).
				lw.diag(ruleInit, v.Pos.Line, "", "%s: a structured initial value (Name := ...) has no Logix form yet; set the members in code", v.Name)
			}
		}
	}
	for _, v := range m.Vars {
		lw.vars[strings.ToLower(v.Name)] = v
	}
	// The manifest tags the body names undeclared are controller tags
	// too (uses.go); they join the scope before the body is written, as
	// the declared ones do.
	implicit := lw.implicitFrom(prog, func(n int) int { return n })
	for _, v := range implicit {
		lw.vars[strings.ToLower(v.Name)] = v
		lw.cs.tags = append(lw.cs.tags, v.Name)
	}
	for _, fn := range prog.FuncDecls {
		lw.diag(ruleFunctionBlock, fn.Pos.Line, "", "FUNCTION %s: user functions are not in the Logix v1 subset; inline it", fn.Name)
	}
	cs := fbcatalog.NewCommentSrc(src)
	for _, v := range append(m.Vars, implicit...) {
		lw.declName, lw.declDesc = "", ""
		if v.Line > 0 && v.Line <= cs.Lines() && !slices.Contains(implicit, v) {
			lw.declName, lw.declDesc = strings.ToLower(v.Name), lw.declDescription(cs, m.Vars, v)
		}
		lw.declare(v)
	}
	lw.declName, lw.declDesc = "", ""
	lw.declareUnnamed()
	lw.declareCarriedMessages()
	lw.checkControllerScoped()
	lw.checkHardware()
	lw.checkConstantWritesST(prog)
	lw.checkCounterCU(prog.Statements)
	w := &stWriter{lw: lw, src: newSTSource(src, prog)}
	w.block(prog.Statements, 0)
	lw.stLines = w.finishSource(prog.Name, src)
	lw.stTree = w.tree
	lw.stSrc = w.src
	lw.checkCarriedMessages()
	lw.programTagsBack()
	lw.side()
	lw.namesForLogix()
	return lw, nil
}

// declInit is the initial value a declaration carries to declare(): the
// value nautilus folds it to (st.ConstInit), as literal text, so the tag
// starts where nautilus starts it (#1816; an expression read as text was
// "", and the tag started at 0) and a literal nautilus refuses (INT :=
// 40000) is refused here too. A structured initializer keeps its text
// (aoidata.go reads its fields). why says why an initializer has no value
// the writer can carry: nautilus refuses it, or it folds to a value no
// Logix tag holds (a negative TIME, a REAL that is not finite).
func declInit(file *st.Program, blocks []st.VarBlock, v st.VarDecl, libs []*st.Program) (init, why string) {
	e := v.Initial
	if e == nil {
		return "", ""
	}
	if _, ok := e.(*st.StructInit); ok {
		return exprText(e), ""
	}
	if _, ok := e.(*st.ArrayInit); ok {
		if m := arrayRe.FindStringSubmatch(strings.TrimSpace(v.Datatype)); m == nil || m[3] != "" || scalarTypes[strings.ToUpper(m[4])] == "" {
			return "[]", "" // no list the writer carries: declare() refuses it
		}
	}
	val, err := st.ConstInit(file, blocks, v, libs...)
	if err != nil {
		if le, ok := st.AsLowerError(err); ok {
			err = le.Err
		}
		why := err.Error()
		if !strings.HasPrefix(why, "initial value") {
			why = "initial value: " + why
		}
		return "", why
	}
	if val.Kind == ir.TypeArray {
		m := arrayRe.FindStringSubmatch(strings.TrimSpace(v.Datatype))
		parts := make([]string, len(val.Arr))
		for i, x := range val.Arr {
			if parts[i], why = initValueText(x, m[4]); why != "" {
				return "", fmt.Sprintf("element %d: %s", i, why)
			}
		}
		return "[" + strings.Join(parts, ", ") + "]", ""
	}
	return initValueText(val, v.Datatype)
}

// initValueText is one folded value as literal text, or why no Logix tag
// of IEC type typ holds it.
func initValueText(val ir.Value, typ string) (init, why string) {
	switch val.Kind {
	case ir.TypeBool:
		if val.B {
			return "TRUE", ""
		}
		return "FALSE", ""
	case ir.TypeInt:
		if val.S != "" {
			return val.S, "" // an enumeration member (enum.go)
		}
		return strconv.FormatInt(val.I, 10), ""
	case ir.TypeReal:
		if why := realWhy(val.F, typ); why != "" {
			return "", "initial value folds to " + why
		}
		return strconv.FormatFloat(val.F, 'g', -1, 64), ""
	case ir.TypeTime:
		if val.I < 0 {
			return "", fmt.Sprintf("initial value folds to %d ms, a negative TIME, which a Logix timer preset cannot be", val.I)
		}
		if val.I > math.MaxInt32 {
			return "", fmt.Sprintf("initial value folds to %d ms, beyond the DINT of milliseconds Logix keeps a TIME in (about 24.8 days)", val.I)
		}
		return "T#" + strconv.FormatInt(val.I, 10) + "ms", ""
	case ir.TypeString:
		return st.QuoteString(val.S), ""
	}
	return "", fmt.Sprintf("initial value folds to a %v, which the Logix writer does not carry (#1816)", val.Kind)
}

// realWhy says why f is no value a Logix tag of IEC type typ (REAL or
// LREAL) holds, or "": not a number, infinite, or past a REAL's float32.
func realWhy(f float64, typ string) string {
	switch {
	case math.IsNaN(f):
		return "NaN, which a Logix " + strings.ToUpper(typ) + " tag does not start at"
	case math.IsInf(f, 0):
		return strconv.FormatFloat(f, 'g', -1, 64) + ", which a Logix " + strings.ToUpper(typ) + " tag does not start at"
	case strings.EqualFold(strings.TrimSpace(typ), "REAL") && math.Abs(f) > math.MaxFloat32:
		return strconv.FormatFloat(f, 'g', -1, 64) + ", beyond a REAL (about ±3.4e38)"
	}
	return ""
}

// parsedLibs parses the library sources an initializer may name a
// constant or TYPE of, all but skip (the source being written, when the
// library list carries it too); one that does not parse is left out
// (the writer reports it where it reads it).
func parsedLibs(srcs []string, skip string) []*st.Program {
	var out []*st.Program
	for _, src := range srcs {
		if src == skip {
			continue
		}
		if p, err := st.Parse(src); err == nil {
			out = append(out, p)
		}
	}
	return out
}

// exprText renders an initializer the way the declaration carries it.
func exprText(e st.Expression) string {
	switch v := e.(type) {
	case *st.NumberLit:
		return numberText(v)
	case *st.BoolLit:
		if v.Value {
			return "TRUE"
		}
		return "FALSE"
	case *st.TimeLit:
		return "T#" + v.Raw
	case *st.TypedLit:
		if id, ok := v.Inner.(*st.IdentExpr); ok {
			return v.TypeName + "#" + id.Name // an enumeration member
		}
		return exprText(v.Inner)
	case *st.IdentExpr:
		return v.Name // an enumeration member (enum.go)
	case *st.UnaryExpr:
		return v.Op + exprText(v.Operand)
	case *st.StringLit:
		return st.QuoteString(v.Value)
	case *st.StructInit:
		// An instance's initializer, read back by ParseInit; a value with
		// no text here (an expression) is "", which ParseInit refuses.
		parts := make([]string, len(v.Fields))
		for i, f := range v.Fields {
			parts[i] = f.Name + " := " + exprText(f.Value)
		}
		return "(" + strings.Join(parts, ", ") + ")"
	}
	return ""
}

// numberRefusal is why n has no value the compiler reads, "" when it has.
func numberRefusal(n *st.NumberLit) string {
	err := st.NumberError(n)
	switch {
	case err == nil:
		return ""
	case !errors.Is(err, strconv.ErrRange):
		return "not a number literal nautilus reads"
	case (n.Base == 0 || n.Base == 10) && strings.ContainsAny(n.Value, ".eE"):
		return "past what a REAL holds"
	}
	return "past the 63 bits nautilus holds (9223372036854775807)"
}

func numberText(n *st.NumberLit) string {
	if n.Base == 10 || n.Base == 0 {
		return n.Value
	}
	if v, err := strconv.ParseInt(strings.ReplaceAll(n.Value, "_", ""), n.Base, 64); err == nil {
		return strconv.FormatInt(v, 10)
	}
	return n.Value
}

// stWriter renders statements.
type stWriter struct {
	lw    *lowered
	lines []string
	// tree is the same lines as the tree renders them, whatever srcStmt put
	// in lines in their place: what the finished text is checked against
	// (stcheck.go).
	tree []string
	line int // source line being rendered, for diagnostics
	// src, when set, is the routine's own text: statements and comments go
	// out as written where that says what the tree says (stsource.go).
	src *stSource
	// rhs is the assignment's right-hand side being rendered and dest
	// its target's type; realCtx marks an expression Logix may compute
	// in REAL; beside an operand whose sibling is a REAL reference or
	// literal; depth counts nested expr calls (convert.go). realKnown
	// is realCtx for a REAL the writer can see: an integer / there is
	// refused (#361).
	rhs       st.Expression
	dest      string
	realCtx   bool
	realKnown bool
	beside    bool
	depth     int
}

func (w *stWriter) emitf(depth int, format string, a ...any) {
	line := strings.Repeat("  ", depth) + fmt.Sprintf(format, a...)
	w.lines = append(w.lines, line)
	w.tree = append(w.tree, line)
}

// finishSource is the routine's finished lines: the whole body as written,
// statement by statement, or the tree's own text: the first whose lines
// read as the tree's tokens (stcheck.go). The last is warned of when the
// source had comments.
func (w *stWriter) finishSource(name, src string) []string {
	lines := w.lines
	x := w.src
	if x == nil {
		return lines
	}
	if x.all {
		if body := x.wholeBody(); stCheckSame(body, w.tree) {
			return body
		}
		x.all = false
	}
	for _, c := range x.tail {
		lines = append(lines, x.commentLines(c, 0)...)
	}
	if !stCheckSame(lines, w.tree) {
		lines = w.tree
		w.lw.warnSTSource(name, 1+strings.Count(src[:x.b0], "\n"), len(x.coms) > 0, src)
	}
	return lines
}

func (w *stWriter) diag(rule string, line int, format string, a ...any) {
	w.lw.diag(rule, line, "", format, a...)
}

func (w *stWriter) block(stmts []st.Statement, depth int) {
	for _, s := range stmts {
		if w.src == nil {
			w.stmt(s, depth)
			continue
		}
		w.srcStmt(s, depth)
	}
}

// srcStmt writes one statement with the comments that belong with it, as
// the source's own text when that says what the tree says (stsource.go).
func (w *stWriter) srcStmt(s st.Statement, depth int) {
	x := w.src
	top := depth == 0
	start, treeStart := len(w.lines), len(w.tree)
	w.stmt(s, depth)
	body := append([]string(nil), w.lines[start:]...)
	qualified := x.qualifies(s, body)
	if qualified {
		body = x.verbatim(s, depth)
	} else if top {
		x.all = false
	}
	// The comments in front of it, but not the ones inside its own text
	// when that goes as written: they are in the text.
	var lead []string
	for _, c := range x.lead[s] {
		if qualified && x.inside(s, c) {
			continue
		}
		lead = append(lead, x.commentLines(c, depth)...)
	}
	w.lines = append(append(w.lines[:start], lead...), body...)
	mark := start + len(lead)
	if c, ok := x.sameLine[s]; ok && len(w.lines) > mark {
		if text := sendable(x.src[c.off:c.end]); text != "" {
			gap := x.gap[s]
			if gap == "" {
				gap = "  "
			}
			w.lines[len(w.lines)-1] += gap + text
		} else {
			x.dropped++
		}
	}
	for _, c := range x.trail[s] {
		w.lines = append(w.lines, x.commentLines(c, depth)...)
	}
	if top && !stCheckSame(w.lines[start:], w.tree[treeStart:]) {
		// The statement as the source wrote it is not what the tree says
		// (or is text Logix reads another way): the tree's text, with the
		// comments on lines of their own in front.
		x.all = false
		x.rejected++
		w.lines = append(w.lines[:start], x.ownLineComments(s, depth)...)
		w.lines = append(w.lines, w.tree[treeStart:]...)
	}
}

func (w *stWriter) stmt(s st.Statement, depth int) {
	switch v := s.(type) {
	case *st.AssignStmt:
		w.line = v.Pos.Line
		lhs := v.Target
		if v.TargetExpr != nil {
			lhs = w.expr(v.TargetExpr)
		} else {
			lhs = w.ref(lhs)
		}
		var target st.Expression = &st.IdentExpr{Name: v.Target}
		if v.TargetExpr != nil {
			target = v.TargetExpr
		}
		if w.stringAssign(lhs, target, v.Value, depth) {
			break
		}
		// A whole array or structure: Logix ST assigns neither; COP does
		// (copy.go).
		if n, ok, bad := w.wholeCopy(target, v.Value); ok {
			w.emitf(depth, "COP(%s, %s, %d);", w.expr(v.Value), lhs, n)
			break
		} else if bad != "" {
			w.lw.diag(ruleDataOp, w.line, "", "%s := …: %s has no Logix copy", lhs, bad)
			break
		}
		if w.boolAssign(lhs, v.Value, depth) {
			break
		}
		if m, ok := target.(*st.MemberExpr); ok {
			obj := m.Object
			if ix, ok := obj.(*st.IndexExpr); ok {
				obj = ix.Array // ts[1].PT: an element of an array of timers
			}
			if base, ok := obj.(*st.IdentExpr); ok {
				if kind := w.lw.presetKind(base.Name + "." + m.Member); kind != "" {
					text, why := w.lw.presetConst(v.Value, kind)
					if why != "" {
						label := base.Name
						if obj != m.Object {
							label = w.expr(m.Object) // ts[1], with its index
						}
						w.diag(rulePreset, w.line, "%s.%s: %s", label, m.Member, why)
						break
					}
					if text != "" {
						w.emitf(depth, "%s := %s;", lhs, text)
						break
					}
				}
			}
		}
		w.rhs, w.dest = v.Value, w.typeOf(target)
		rhs := w.expr(v.Value)
		w.rhs, w.dest = nil, ""
		w.emitf(depth, "%s := %s;", lhs, rhs)
	case *st.IfStmt:
		w.line = v.Pos.Line
		w.emitf(depth, "IF %s THEN", w.expr(v.Condition))
		w.block(v.Then, depth+1)
		for _, e := range v.ElsIfs {
			w.emitf(depth, "ELSIF %s THEN", w.expr(e.Condition))
			w.block(e.Body, depth+1)
		}
		if len(v.Else) > 0 {
			w.emitf(depth, "ELSE")
			w.block(v.Else, depth+1)
		}
		w.emitf(depth, "END_IF;")
	case *st.CaseStmt:
		w.line = v.Pos.Line
		w.emitf(depth, "CASE %s OF", w.expr(v.Expression))
		for _, c := range v.Cases {
			var labels []string
			for _, x := range c.Values {
				labels = append(labels, w.expr(x))
			}
			for _, r := range c.Ranges {
				labels = append(labels, w.expr(r.Lo)+".."+w.expr(r.Hi))
			}
			w.emitf(depth+1, "%s:", strings.Join(labels, ", "))
			w.block(c.Body, depth+2)
		}
		if len(v.Else) > 0 {
			w.emitf(depth, "ELSE")
			w.block(v.Else, depth+1)
		}
		w.emitf(depth, "END_CASE;")
	case *st.ForStmt:
		w.line = v.Pos.Line
		step := ""
		if v.Step != nil {
			step = " BY " + w.expr(v.Step)
		}
		w.emitf(depth, "FOR %s := %s TO %s%s DO", w.ref(v.Variable), w.expr(v.Start), w.expr(v.End), step)
		w.block(v.Body, depth+1)
		w.emitf(depth, "END_FOR;")
	case *st.WhileStmt:
		w.line = v.Pos.Line
		w.emitf(depth, "WHILE %s DO", w.expr(v.Condition))
		w.block(v.Body, depth+1)
		w.emitf(depth, "END_WHILE;")
	case *st.RepeatStmt:
		w.line = v.Pos.Line
		w.emitf(depth, "REPEAT")
		w.block(v.Body, depth+1)
		w.emitf(depth, "UNTIL %s", w.expr(v.Condition))
		w.emitf(depth, "END_REPEAT;")
	case *st.CallStmt:
		w.line = v.Pos.Line
		w.call(v.Call, depth)
	case *st.ExitStmt:
		w.emitf(depth, "EXIT;")
	case *st.ReturnStmt:
		w.diag(ruleST, v.Pos.Line, "RETURN is not in the Logix ST subset; restructure with IF")
	case *st.ContinueStmt:
		w.diag(ruleST, v.Pos.Line, "CONTINUE has no Logix ST equivalent; restructure the loop with IF")
	default:
		w.diag(ruleST, w.line, "statement %T is not in the Logix ST subset", s)
	}
}

// call lowers a block call: the instance's structure members are set,
// then the Logix instruction runs, then output bindings are copied out.
func (w *stWriter) call(c *st.CallExpr, depth int) {
	v, ok := w.lw.vars[strings.ToLower(c.Name)]
	if !ok {
		w.diag(ruleST, w.line, "%s(...): a call statement must invoke a declared block instance", c.Name)
		return
	}
	typ := strings.ToUpper(strings.TrimSpace(v.Type))
	if typ == localTimeType {
		if len(c.Args) > 0 || len(c.NamedArgs) > 0 {
			w.diag(ruleFBPin, w.line, "%s: LOCAL_TIME takes no inputs", c.Name)
			return
		}
		if len(c.OutputBindings) > 0 {
			w.diag(ruleFBPin, w.line, "%s: LOCAL_TIME's output binding %s => is not copied in an ST routine; assign it after the call (target := %s.%s;)", c.Name, c.OutputBindings[0].Name, c.Name, c.OutputBindings[0].Name)
			return
		}
		w.lw.clockUsed[strings.ToLower(c.Name)] = true
		w.emitf(depth, "%s;", gsvLocalTime(c.Name+"[0]"))
		return
	}
	structType := stBlockTypes[typ]
	if structType == "" {
		if w.lw.blockSourceExists(v.Type) {
			w.aoiCall(c, v.Type, depth)
			return
		}
		w.diag(ruleFB, w.line, "%s:%s: not in the Logix v1 subset; the v1 blocks are TON, TOF, CTU and user FUNCTION_BLOCKs declared in a library", c.Name, v.Type)
		return
	}
	if len(c.Args) > 0 {
		w.diag(ruleST, w.line, "%s: bind the block's inputs by name (IN :=, PT :=)", c.Name)
		return
	}
	inputs := map[string]string{}
	for _, a := range c.NamedArgs {
		pin := strings.ToUpper(a.Name)
		if kind := w.lw.presetKind(c.Name + "." + pin); kind != "" {
			text, why := w.lw.presetConst(a.Value, kind)
			if why != "" {
				w.diag(rulePreset, w.line, "%s:%s: %s", c.Name, typ, why)
				return
			}
			if text != "" {
				inputs[pin] = text // nautilus's value, not Logix's DINT arithmetic
				continue
			}
		}
		inputs[pin] = w.expr(a.Value)
	}
	inst := c.Name
	switch typ {
	case "TON", "TOF", "TONR":
		for pin := range inputs {
			if pin == "RESET" && typ == "TONR" {
				continue
			}
			if pin != "IN" && pin != "PT" {
				w.diag(ruleFBPin, w.line, "%s:%s: pin %s has no Logix mapping (timers take IN and PT)", inst, typ, pin)
				return
			}
		}
		if pt, ok := inputs["PT"]; ok {
			w.emitf(depth, "%s.PRE := %s;", inst, pt)
		}
		// A pin the call leaves out keeps its last value in nautilus
		// (`t.IN := x; t(PT := T#1S);` runs the timer), so no line writes
		// it: the member holds what an earlier statement put there.
		in := inputs["IN"]
		if in == "" {
			in = inst + ".TimerEnable"
		} else {
			w.emitf(depth, "%s.TimerEnable := %s;", inst, in)
		}
		switch typ {
		case "TON":
			w.emitf(depth, "%s.Reset := NOT (%s);", inst, in)
			w.emitf(depth, "TONR(%s);", inst)
		case "TONR":
			// The dialect's resettable timer: its Reset pin, or IN dropping.
			reset := inputs["RESET"]
			if reset == "" {
				reset = "0"
			}
			w.emitf(depth, "%s.Reset := NOT (%s) OR (%s);", inst, in, reset)
			w.emitf(depth, "TONR(%s);", inst)
		default:
			w.emitf(depth, "TOFR(%s);", inst)
		}
	case "CTU":
		for pin := range inputs {
			if pin != "CU" && pin != "PV" && pin != "R" {
				w.diag(ruleFBPin, w.line, "%s:CTU: pin %s has no Logix mapping (counters take CU, PV and R)", inst, pin)
				return
			}
		}
		if pv, ok := inputs["PV"]; ok {
			w.emitf(depth, "%s.PRE := %s;", inst, pv)
		}
		cu, r := inputs["CU"], inputs["R"]
		if r != "" {
			// A Reset clears CTUD's edge memory (Echo E3): a CU held as it
			// drops counts again, which nautilus's CTU does not. So a call
			// with Reset off counts once on that scan (the members still hold
			// the last call's CUEnable and Reset), and a rising CDEnable has
			// the next call count it back down; an HMI, a MSG or another
			// task could read ACC 1 between them (DN 1 too, PV <= 1). CU and
			// R are read once each, before either call; a k.CU write outside
			// a call is refused (checkCounterCU). CDEnable (and CD) stay 1
			// after: only its rise counts, and the next call with R writes
			// it again before CTUD.
			w.emitf(depth, "%s.CDEnable := %s.Reset AND %s.CUEnable;", inst, inst, inst)
		}
		if cu != "" { // left out: it keeps its last value, as above
			w.emitf(depth, "%s.CUEnable := %s;", inst, cu)
		}
		// R left out keeps its last value too: after a call that passed
		// R := TRUE it stays reset in nautilus, and a line writing 0 would
		// let the controller count again. A counter nothing ever resets
		// has the member's own 0, which is nautilus's R of FALSE.
		if r != "" {
			w.emitf(depth, "%s.Reset := %s;", inst, r)
			w.emitf(depth, "%s.CDEnable := %s.CDEnable AND %s.CUEnable AND NOT %s.Reset;", inst, inst, inst, inst)
			w.emitf(depth, "IF %s.CDEnable THEN", inst)
			w.emitf(depth+1, "%s.CDEnable := 0;", inst)
			w.emitf(depth+1, "CTUD(%s);", inst)
			w.emitf(depth+1, "%s.CDEnable := 1;", inst)
			w.emitf(depth, "END_IF;")
		}
		w.emitf(depth, "CTUD(%s);", inst)
	}
	for _, ob := range c.OutputBindings {
		member, ok := stMemberRewrite[structType][strings.ToUpper(ob.Name)]
		if !ok {
			w.diag(ruleFBPin, w.line, "%s:%s: output %s has no Logix member; the outputs are %s", inst, typ, ob.Name, stOutputs[structType])
			return
		}
		w.emitf(depth, "%s := %s.%s;", w.expr(ob.Target), inst, member)
	}
}

// checkCounterCU refuses k.CU written outside a call of k, a CTU some call
// resets or a global one: the call's undo of a recount reads k.CUEnable as
// k's last CU.
func (lw *lowered) checkCounterCU(stmts []st.Statement) {
	resets, writes := map[string]bool{}, []st.IdentExpr{} // the counters written, in source order
	cuWrite := func(e st.Expression, pos st.Pos) {
		if m, ok := e.(*st.MemberExpr); ok && strings.EqualFold(m.Member, "CU") {
			if id, ok := m.Object.(*st.IdentExpr); ok {
				writes = append(writes, st.IdentExpr{Name: strings.ToLower(id.Name), Pos: pos})
			}
		}
	}
	(&useWalker{note: func(string, st.Pos) {}, each: func(s st.Statement) {
		switch v := s.(type) {
		case *st.AssignStmt:
			cuWrite(v.TargetExpr, v.Pos)
		case *st.CallStmt:
			k := strings.ToLower(v.Call.Name)
			resets[k] = resets[k] || slices.ContainsFunc(v.Call.NamedArgs, func(a st.NamedArg) bool { return strings.EqualFold(a.Name, "R") })
			for _, b := range v.Call.OutputBindings {
				cuWrite(b.Target, b.Pos)
			}
		}
	}}).stmts(stmts)
	for _, k := range writes {
		v, ok := lw.vars[k.Name]
		if !ok || !strings.EqualFold(strings.TrimSpace(v.Type), "CTU") {
			continue
		}
		switch {
		case resets[k.Name]:
			lw.diag(ruleFBPin, k.Pos.Line, "", "%s.CU: written outside a call of %s, which a call resets (R :=); the Logix counter undoes the recount of a CU held through the reset only from the CU of its last call: pass CU in the call (%s(CU := x, R := r))", v.Name, v.Name, v.Name)
		case strings.EqualFold(v.Section, "VAR_EXTERNAL"):
			// another program's call may reset it, out of this check's sight
			lw.diag(ruleFBPin, k.Pos.Line, "", "%s.CU: written outside a call of %s, a global counter another program's call may reset (R :=); the Logix counter undoes the recount of a CU held through the reset only from the CU of its last call: pass CU in the call that counts it (%s(CU := x))", v.Name, v.Name, v.Name)
		}
	}
}

// ref renders a plain variable reference in its declared spelling
// (lang/ir/names.go: a name is compared folded, shown as declared), so
// `level` reads Level on the controller as it does in nautilus.
func (w *stWriter) ref(name string) string {
	if v, ok := w.lw.vars[strings.ToLower(name)]; ok {
		return v.Name
	}
	return name
}

// expr renders an expression. Every binary operation is parenthesized so
// precedence never depends on the dialect.
func (w *stWriter) expr(e st.Expression) string {
	if w.depth == 0 {
		// A statement's expression: REAL when it mixes one in, or when
		// it is stored into one.
		stored := e == w.rhs && isRealType(w.dest)
		w.realCtx = w.numReal(e) || stored
		w.realKnown = w.knownReal(e) || stored
	}
	w.depth++
	defer func() { w.depth-- }()
	beside := w.beside // for this node only
	w.beside = false
	switch v := e.(type) {
	case *st.NumberLit:
		if why := numberRefusal(v); why != "" {
			// The digits alone are not the value.
			w.diag(ruleST, w.line, "%s: %s", v.Value, why)
			return "0"
		}
		return numberText(v)
	case *st.BoolLit:
		if v.Value {
			return "1"
		}
		return "0"
	case *st.StringLit:
		w.diag(ruleType, w.line, "'%s': a string literal is not in the Logix ST subset; give the text a string tag (#1842)", v.Value)
		return "0"
	case *st.TimeLit:
		ms, ok := parseTime("T#" + v.Raw)
		if why := timeWhy("T#" + v.Raw); why != "" {
			w.diag(ruleInit, w.line, "%s", why)
			return "0"
		}
		if !ok {
			w.diag(ruleInit, w.line, "T#%s is not a TIME literal the writer reads; write T#10S, T#1h30m or T#500ms", v.Raw)
			return "0"
		}
		return strconv.FormatInt(ms, 10)
	case *st.TypedLit:
		if id, ok := v.Inner.(*st.IdentExpr); ok && w.lw.enumOf(v.TypeName) != nil {
			n, ok := w.lw.enumLiteral(v.TypeName + "#" + id.Name)
			if !ok {
				w.diag(ruleST, w.line, "%s#%s: %s has no member %s (members: %s)", v.TypeName, id.Name, w.lw.enumOf(v.TypeName).Name, id.Name, enumMembers(w.lw.enumOf(v.TypeName)))
				return "0"
			}
			return strconv.FormatInt(n, 10)
		}
		out := w.expr(v.Inner)
		tn := strings.ToUpper(v.TypeName)
		if n, ok := v.Inner.(*st.NumberLit); ok && n.Base != 0 && n.Base != 10 && (tn == "REAL" || tn == "LREAL") {
			// REAL#16#FF is 255.0; spelled 16#FF it would be an integer.
			if i, err := strconv.ParseInt(n.Value, n.Base, 64); err == nil {
				return strconv.FormatInt(i, 10) + ".0"
			}
		}
		if (tn == "REAL" || tn == "LREAL") && wholeNumberRe.MatchString(out) {
			// REAL#7 is a real: keep it one in Logix ST (7.0), or 7 / 2
			// there is an integer division where nautilus computes 3.5.
			return out + ".0"
		}
		return out
	case *st.IdentExpr:
		if _, declared := w.lw.vars[strings.ToLower(v.Name)]; !declared {
			// Not a variable: an enumeration member is its value (enum.go).
			if n, ok, ambiguous := w.lw.enumMember(v.Name); ok {
				return strconv.FormatInt(n, 10)
			} else if ambiguous {
				w.diag(ruleST, w.line, "%s: several enumerations have a member %s with different values; write Type#%s", v.Name, v.Name, v.Name)
				return "0"
			}
		}
		return w.ref(v.Name)
	case *st.MemberExpr:
		return w.member(v)
	case *st.IndexExpr:
		if len(v.Indices) != 1 {
			w.diag(ruleArrayShape, w.line, "multi-dimensional arrays are not in the v1 subset; declare one array per dimension")
			return "0"
		}
		arr := w.expr(v.Array)
		saved, savedKnown := w.realCtx, w.realKnown
		w.realCtx = w.numReal(v.Indices[0]) // an index is a computation of its own
		w.realKnown = w.knownReal(v.Indices[0])
		idx := w.expr(v.Indices[0])
		w.realCtx, w.realKnown = saved, savedKnown
		return arr + "[" + idx + "]"
	case *st.BinaryExpr:
		if isCompare(v.Op) && (w.isStringExpr(v.Left) || w.isStringExpr(v.Right)) {
			return w.stringCompare(v)
		}
		saved, savedKnown := w.realCtx, w.realKnown
		if isCompare(v.Op) {
			// So are a comparison's operands.
			w.realCtx = w.numReal(v.Left) || w.numReal(v.Right)
			w.realKnown = w.knownReal(v.Left) || w.knownReal(v.Right)
		}
		if w.intDivision(v) {
			w.realCtx, w.realKnown = saved, savedKnown
			return "0"
		}
		mixes := isCompare(v.Op) || v.Op == "+" || v.Op == "-" || v.Op == "*" || v.Op == "/"
		w.beside = mixes && w.realLeaf(v.Right)
		l := w.expr(v.Left)
		w.beside = mixes && w.realLeaf(v.Left)
		r := w.expr(v.Right)
		w.realCtx, w.realKnown = saved, savedKnown
		return "(" + l + " " + v.Op + " " + r + ")"
	case *st.UnaryExpr:
		return v.Op + " (" + w.expr(v.Operand) + ")"
	case *st.CallExpr:
		if x, ok := w.conversion(v, beside); ok {
			return x
		}
		return w.callExpr(v)
	}
	w.diag(ruleST, w.line, "expression %T is not in the Logix ST subset", e)
	return "0"
}

// member renders a dotted path, renaming timer and counter members.
func (w *stWriter) member(m *st.MemberExpr) string {
	if ix, ok := m.Object.(*st.IndexExpr); ok {
		// An element of an array of timers or counters (ts[1].PT): its
		// members are renamed as a single instance's are (#1819).
		if base, ok := ix.Array.(*st.IdentExpr); ok {
			if v, declared := w.lw.vars[strings.ToLower(base.Name)]; declared {
				typ := strings.ToUpper(strings.TrimSpace(v.Type))
				if j := strings.LastIndex(typ, " OF "); strings.HasPrefix(typ, "ARRAY") && j >= 0 {
					if structType := stBlockTypes[strings.TrimSpace(typ[j+4:])]; structType != "" {
						if to, ok := stMemberRewrite[structType][strings.ToUpper(m.Member)]; ok {
							return w.expr(m.Object) + "." + to
						}
						w.diag(ruleMember, w.line, "%s[…].%s: %s has no %s member the Logix %s carries; the readable members are %s", base.Name, m.Member, strings.TrimSpace(typ[j+4:]), m.Member, structType, stMembersOf(structType))
						return w.expr(m.Object) + "." + m.Member
					}
				}
			}
		}
	}
	base, ok := m.Object.(*st.IdentExpr)
	if ok {
		if v, declared := w.lw.vars[strings.ToLower(base.Name)]; declared {
			if strings.EqualFold(strings.TrimSpace(v.Type), setClockType) {
				w.diag(ruleMember, w.line, "%s.%s: SET_CLOCK is written as an SSV, which has no outputs", base.Name, m.Member)
				return "0"
			}
			if isLocalTime(v.Type) {
				if s, ok := w.lw.localTimeMember(base.Name, m.Member, w.line, ""); ok {
					return s
				}
				return "0"
			}
			if structType := stBlockTypes[strings.ToUpper(strings.TrimSpace(v.Type))]; structType != "" {
				if to, ok := stMemberRewrite[structType][strings.ToUpper(m.Member)]; ok {
					return w.ref(base.Name) + "." + to
				}
				w.diag(ruleMember, w.line, "%s.%s: %s has no %s member the Logix %s carries; the readable members are %s", base.Name, m.Member, v.Type, m.Member, structType, stMembersOf(structType))
				return base.Name + "." + m.Member
			}
			// The ENO marked @logix enable-out is no parameter, as the
			// ladder writer has it (rung.go).
			if strings.EqualFold(m.Member, "ENO") && w.lw.blockSourceExists(v.Type) {
				if a, ok := w.lw.resolveAOI(strings.TrimSpace(v.Type), w.line); ok && a.enableOut {
					w.diag(ruleMember, w.line, "%s.%s: %s has no parameter %s (parameters: %s)", base.Name, m.Member, v.Type, m.Member, a.paramNames(""))
				}
			}
		}
	}
	return w.expr(m.Object) + "." + m.Member
}

func (w *stWriter) callExpr(c *st.CallExpr) string {
	name := strings.ToUpper(c.Name)
	if name == "LEN" && c.Callee == nil {
		return w.lenOf(c)
	}
	var args []string
	for _, a := range c.Args {
		args = append(args, w.expr(a))
	}
	switch {
	case isFirstScan(name, strings.Join(args, "")):
		return firstScanFlag
	case ir.IsSystemFunction(name) && len(args) == 0:
		// A nautilus pair's state (#710 (b)): a Logix controller runs no
		// nautilus pair, so never a takeover, no peer, no hold, 0
		// takeovers. (A Logix redundancy system's own status is in its
		// redundancy module, which nautilus does not map.) Logic gated on
		// it is dead code here: a warning says so.
		w.lw.pairStateUsed(w.line)
		return "0"
	case stFuncs[name]:
		return name + "(" + strings.Join(args, ", ") + ")"
	case name == "EXPT" && len(args) == 2:
		return "(" + args[0] + " ** " + args[1] + ")"
	}
	// No conversion reaches here: Logix converts only as it stores a
	// value or mixes types, by rules of its own, so expr writes each one
	// as Logix that computes nautilus's result or refuses it (convert.go).
	if why, bad := stRejected[name]; bad {
		w.diag(ruleST, w.line, "%s(): no Logix ST equivalent — %s", c.Name, why)
		return "0"
	}
	if w.lw.userBlock(c.Name) || w.lw.userFunction(c.Name) {
		w.diag(ruleFB, w.line, "%s(): user functions and blocks are not in the Logix v1 subset; inline the logic", c.Name)
		return "0"
	}
	w.diag(ruleST, w.line, "%s(): not a function the Logix ST subset knows; it has ABS, SQRT, LN, LOG, EXP, SIN, COS, TAN, TRUNC, EXPT and the X_TO_Y conversions", c.Name)
	return "0"
}

// aoiCall lowers an ST call of a user block: the instruction with its
// instance and inputs as operands, then the output bindings as copies.
func (w *stWriter) aoiCall(c *st.CallExpr, typ string, depth int) {
	a, ok := w.lw.resolveAOI(typ, w.line)
	if !ok {
		return
	}
	if len(c.Args) > 0 {
		w.diag(ruleST, w.line, "%s: bind the block's inputs by name", c.Name)
		return
	}
	bound := map[string]string{}
	var ahead, read []string // inputs stored ahead of the call; what the values read
	for _, na := range c.NamedArgs {
		p := a.param(na.Name)
		if p == nil || p.Usage == "Output" {
			w.diag(ruleFBPin, w.line, "%s:%s: no input parameter %s (inputs: %s)", c.Name, typ, na.Name, a.paramNames("Input"))
			return
		}
		if !p.isRequired() {
			w.diag(ruleFBPin, w.line, "%s:%s: input %s is not Required, and a Logix ST call binds only the Required parameters; set it with an assignment before the call, or mark it required", c.Name, typ, na.Name)
			return
		}
		// The input is stored into the parameter, as an assignment stores
		// into a tag: DINT_TO_REAL(a) is written as a.
		was := len(w.lw.diags)
		w.rhs, w.dest = na.Value, p.DataType
		arg, ok := w.aoiArg(na.Value)
		w.rhs, w.dest = nil, ""
		if !ok {
			if len(w.lw.diags) > was {
				return
			}
			if p.Usage != "Input" {
				w.diag(ruleFBPin, w.line, "%s:%s: VAR_IN_OUT %s takes a tag", c.Name, typ, na.Name)
				return
			}
			// A Logix ST call takes no expression as an operand, so it is
			// stored into the instance's own parameter ahead of the call,
			// which then passes that parameter.
			arg = c.Name + "." + p.Name
			at := len(w.lines)
			w.stmt(&st.AssignStmt{TargetExpr: &st.MemberExpr{Object: &st.IdentExpr{Name: c.Name, Pos: c.Pos}, Member: p.Name, Pos: c.Pos}, Value: na.Value, Pos: c.Pos}, depth)
			ahead = append(ahead, p.Name)
			read = append(read, w.lines[at:]...)
		} else {
			read = append(read, arg)
		}
		bound[strings.ToLower(p.Name)] = arg
		if p.Usage == "InOut" {
			w.lw.constInOut(na.Value, p.Name, c.Name, w.line, "")
		}
	}
	// nautilus evaluates every value before it stores any, so none may
	// read a parameter stored ahead of the call.
	for _, pin := range ahead {
		if reads(read, c.Name+"."+pin) {
			w.diag(ruleFBPin, w.line, "%s:%s: the Logix writer does not yet translate a call whose values read %s.%s, an input the same call binds to an expression; copy %s.%s to a tag before the call", c.Name, typ, c.Name, pin, c.Name, pin)
			return
		}
	}
	// A required Output is an operand too: the call stores the output into
	// the tag. An Output left to `=>` after the call is copied by an
	// assignment below.
	outs := map[string]string{}
	for _, ob := range c.OutputBindings {
		p := a.param(ob.Name)
		if p == nil || p.Usage != "Output" {
			w.diag(ruleFBPin, w.line, "%s:%s: no output parameter %s (outputs: %s)", c.Name, typ, ob.Name, a.paramNames("Output"))
			return
		}
		if p.isRequired() {
			t := w.expr(ob.Target)
			if !aoiOperand.MatchString(t) {
				w.diag(ruleFBPin, w.line, "%s:%s: required output %s is bound to %s; a Logix ST call takes a tag for it", c.Name, typ, p.Name, t)
				return
			}
			outs[strings.ToLower(p.Name)] = t
		}
	}
	operands := []string{c.Name}
	for _, p := range a.Params {
		if !p.isRequired() {
			continue
		}
		switch p.Usage {
		case "Input":
			v, ok := bound[strings.ToLower(p.Name)]
			if !ok {
				// IEC keeps an input a call leaves out at its last value;
				// Logix's call binds every Required input, so the operand
				// is the instance's own parameter, which stores it back
				// unchanged (not 0, which would write one).
				v = c.Name + "." + p.Name
			}
			operands = append(operands, v)
		case "InOut":
			v, ok := bound[strings.ToLower(p.Name)]
			if !ok {
				w.diag(ruleFBPin, w.line, "%s:%s: VAR_IN_OUT %s must be bound; add %s := a tag", c.Name, typ, p.Name, p.Name)
				return
			}
			operands = append(operands, v)
		case "Output":
			v, ok := outs[strings.ToLower(p.Name)]
			if !ok {
				w.diag(ruleFBPin, w.line, "%s:%s: output %s is Required, so a Logix ST call must name a tag for it; add %s => a tag", c.Name, typ, p.Name, p.Name)
				return
			}
			operands = append(operands, v)
		}
	}
	w.emitf(depth, "%s(%s);", a.Name, strings.Join(operands, ", "))
	for _, ob := range c.OutputBindings {
		p := a.param(ob.Name)
		if p.isRequired() {
			continue // the call stored it
		}
		w.emitf(depth, "%s := %s.%s;", w.expr(ob.Target), c.Name, p.Name)
	}
}

// aoiOperand is what a Logix ST call takes for an input: a tag, a member
// or element of one, or a number. Anything else, even (a) or -a, fails the
// SDK build with RxSTX_E_UNEXPECTED_TOKEN (verified on v38, #368).
var aoiOperand = regexp.MustCompile(`^(-?[0-9][0-9.]*([eE][-+]?[0-9]+)?|[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z0-9_]+|\[([A-Za-z_][A-Za-z0-9_]*|[0-9]+)\])*)$`)

// aoiArg renders an input bound in an ST call to a user block, and reports
// whether Logix takes it as an operand. A negative number is written as
// one (-5), not as a negation; an operator expression is refused without
// rendering it, so the refusal is the call's, not the expression's.
func (w *stWriter) aoiArg(e st.Expression) (string, bool) {
	switch v := e.(type) {
	case *st.UnaryExpr:
		n, ok := v.Operand.(*st.NumberLit)
		if !ok || v.Op != "-" {
			return "", false
		}
		e = &st.NumberLit{Value: "-" + numberText(n), Base: 10, Pos: n.Pos}
	case *st.BinaryExpr:
		return "", false
	}
	s := w.expr(e)
	return s, aoiOperand.MatchString(s)
}

// wholeNumberRe is an integer's text, signed or not.
var wholeNumberRe = regexp.MustCompile(`^-?[0-9]+$`)

// reads reports whether any of the written texts reads ref: an assignment's
// right-hand side, or an operand.
func reads(texts []string, ref string) bool {
	re := regexp.MustCompile(`(?i)(^|[^A-Za-z0-9_.])` + regexp.QuoteMeta(ref) + `($|[^A-Za-z0-9_])`)
	for _, t := range texts {
		if _, rhs, ok := strings.Cut(t, ":="); ok {
			t = rhs
		}
		if re.MatchString(t) {
			return true
		}
	}
	return false
}
