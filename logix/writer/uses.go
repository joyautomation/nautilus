package writer

import (
	"fmt"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/lang/fbd"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/lang/ld"
	"github.com/joyautomation/nautilus/lang/st"
)

// Implicit manifest tags (#177/#210, #248). A PROGRAM names a project tag
// without declaring it, and the compiler binds it: lang/st's lowerer puts
// the manifest's tags in the program's scope behind its own declarations,
// and an identifier resolves case-insensitively (lang/ir/names.go). On
// Logix the tag is a controller tag, exactly as if the program had said
// VAR_EXTERNAL, so the writer has to know which tags the program names.
//
// It finds out the compiler's way, on the compiler's AST: an ST program
// is the parse the writer already has; a ladder program is its
// transpilation through FBD, the ST the compiler actually compiles. Identifiers are
// resolved in the lowerer's order — the program's own declarations, then
// the manifest's tags — and only where the lowerer resolves a variable:
// a name expression, an assignment or FOR target, an array index, a
// member access's base, an argument's value, an output binding's target.
// A member name, a pin name, a function's name and an enumeration
// literal's member (`Mode#Run`) are never a tag. FUNCTION_BLOCK bodies
// are skipped: a block reaches a tag only through its own VAR_EXTERNAL.

// implicitFrom returns the manifest tags (Options.Tags) prog's PROGRAM body
// names without declaring, as VAR_EXTERNAL declarations in first-use order,
// with the manifest's spelling and type. line maps a position in prog to a
// line of the user's source (ladder: through the transpilation).
func (lw *lowered) implicitFrom(prog *st.Program, line func(int) int) []ld.VarDecl {
	if prog == nil {
		return nil
	}
	lw.refuseSystemTags(prog, line)
	if len(lw.opts.Tags) == 0 {
		return nil
	}
	declared := map[string]bool{}
	for _, vb := range prog.VarBlocks {
		for _, v := range vb.Variables {
			declared[ir.NameKey(v.Name)] = true
		}
	}
	for _, v := range lw.vars {
		declared[ir.NameKey(v.Name)] = true
	}
	var out []ld.VarDecl
	seen := map[string]bool{}
	u := &useWalker{note: func(name string, pos st.Pos) {
		k := ir.NameKey(name)
		if declared[k] || seen[k] {
			return
		}
		typ, tag, ok := ir.Lookup(lw.opts.Tags, name)
		if !ok {
			return
		}
		seen[k] = true
		out = append(out, ld.VarDecl{Name: tag, Type: typ, Section: "VAR_EXTERNAL", Line: line(pos.Line)})
	}}
	u.stmts(prog.Statements)
	return out
}

// implicitLadder is implicitFrom for a ladder program, on the ST the
// compiler compiles: lang/ld transpiles the rungs to FBD, lang/fbd the FBD
// to ST (runtime.Program does the same). A program either step refuses
// does not compile, so which tags it names is unknowable; that is a
// diagnostic, never a project silently missing its tags.
func (lw *lowered) implicitLadder(src string) []ld.VarDecl {
	if len(lw.opts.Tags) == 0 || src == "" {
		return nil
	}
	// A verbatim rung's operands are among the tags it names.
	fbdSrc, ldLines, err := ld.TranspileWithOptions(src, ld.TranspileOptions{AllowVerbatim: true}, lw.opts.Libs...)
	var stSrc string
	var fbdLines []int
	if err == nil {
		stSrc, fbdLines, err = fbd.TranspileLadderWithLines(fbdSrc)
	}
	var prog *st.Program
	if err == nil {
		prog, err = st.Parse(stSrc)
	}
	if err != nil {
		lw.diag(ruleVarSection, 0, "", "the program does not compile (%v), so the manifest tags it names cannot be resolved; `naut check` names the problem", err)
		return nil
	}
	back := func(lines []int, n int) int {
		if n >= 1 && n <= len(lines) {
			return lines[n-1]
		}
		return n
	}
	return lw.implicitFrom(prog, func(n int) int { return back(ldLines, back(fbdLines, n)) })
}

// useWalker visits every identifier the lowerer would resolve as a
// variable.
type useWalker struct {
	note func(name string, pos st.Pos)
	each func(s st.Statement) // when set, sees every statement
}

func (u *useWalker) stmts(ss []st.Statement) {
	for _, s := range ss {
		u.stmt(s)
	}
}

func (u *useWalker) stmt(s st.Statement) {
	if u.each != nil {
		u.each(s)
	}
	switch v := s.(type) {
	case *st.AssignStmt:
		if v.TargetExpr != nil {
			u.expr(v.TargetExpr)
		} else {
			u.note(v.Target, v.Pos)
		}
		u.expr(v.Value)
	case *st.IfStmt:
		u.expr(v.Condition)
		u.stmts(v.Then)
		for _, e := range v.ElsIfs {
			u.expr(e.Condition)
			u.stmts(e.Body)
		}
		u.stmts(v.Else)
	case *st.CaseStmt:
		u.expr(v.Expression)
		for _, c := range v.Cases {
			for _, x := range c.Values {
				u.expr(x)
			}
			for _, r := range c.Ranges {
				u.expr(r.Lo)
				u.expr(r.Hi)
			}
			u.stmts(c.Body)
		}
		u.stmts(v.Else)
	case *st.ForStmt:
		u.note(v.Variable, v.Pos)
		u.expr(v.Start)
		u.expr(v.End)
		u.expr(v.Step)
		u.stmts(v.Body)
	case *st.WhileStmt:
		u.expr(v.Condition)
		u.stmts(v.Body)
	case *st.RepeatStmt:
		u.stmts(v.Body)
		u.expr(v.Condition)
	case *st.CallStmt:
		u.expr(v.Call)
	}
}

func (u *useWalker) expr(e st.Expression) {
	switch v := e.(type) {
	case nil:
	case *st.IdentExpr:
		u.note(v.Name, v.Pos)
	case *st.BinaryExpr:
		u.expr(v.Left)
		u.expr(v.Right)
	case *st.UnaryExpr:
		u.expr(v.Operand)
	case *st.MemberExpr:
		u.expr(v.Object)
	case *st.IndexExpr:
		u.expr(v.Array)
		for _, i := range v.Indices {
			u.expr(i)
		}
	case *st.CallExpr:
		// The head is a function or an instance, never a manifest tag
		// (a tag is never a block); an indexed head's index can be.
		u.expr(v.Callee)
		for _, a := range v.Args {
			u.expr(a)
		}
		for _, a := range v.NamedArgs {
			u.expr(a.Value)
		}
		for _, b := range v.OutputBindings {
			u.expr(b.Target)
		}
	case *st.TypedLit:
		// INT#5 wraps a number; Mode#Run names a member, not a variable.
	}
}

// declareUnnamed is Options.AllTags: every manifest tag the program
// neither declares nor names becomes a controller tag too, typed, seeded
// and described from the manifest exactly as a named one is, in name
// order (#370). One the Logix subset cannot carry (a STRING, a LINT) is
// not written and refuses nothing, since the program does not use it; one
// warning names them all, with why (TagNotWrittenRule). The side code's heartbeat is the side code's
// to declare.
func (lw *lowered) declareUnnamed() {
	if !lw.opts.AllTags {
		return
	}
	names := make([]string, 0, len(lw.opts.Tags))
	for name := range lw.opts.Tags {
		names = append(names, name)
	}
	sort.Strings(names)
	hb := strings.ToLower(strings.TrimSpace(lw.opts.Side.Heartbeat))
	var left []string // why each tag left out is
	for _, name := range names {
		k := strings.ToLower(name)
		if _, declared := lw.vars[k]; declared || k == hb || lw.opts.Tags[name] == "" {
			continue
		}
		v := ld.VarDecl{Name: name, Type: lw.opts.Tags[name], Section: "VAR_EXTERNAL"}
		// A PID no program names is written as its Add-On Instruction,
		// data and all. One a program names is still refused (declare).
		if isPIDType(v.Type) && !lw.ownsPIDName() {
			v.Type = pidAOI
		}
		n, tags, strs := len(lw.diags), len(lw.ctrlTags), lw.strInits
		lw.declare(v)
		if len(lw.diags) > n {
			// An Add-On Instruction instance whose init: it cannot carry
			// is refused by name, never left out: the tag is the
			// controller's, and its data would be lost (aoidata.go). So
			// is a string's value, or a structure's string member's
			// (#1842).
			if lw.blockSourceExists(v.Type) && hasRule(lw.diags[n:], ruleInit) || lw.strInits > strs {
				continue
			}
			left = append(left, lw.diags[n].Message)
			lw.diags, lw.ctrlTags = lw.diags[:n], lw.ctrlTags[:tags]
			continue
		}
		lw.vars[k] = v
	}
	if len(left) == 0 || lw.opts.Quiet[TagNotWrittenRule] {
		return
	}
	msg := fmt.Sprintf("%d of the tag file's tags, named by no program, cannot be written, so a download leaves them out of the controller: %s", len(left), strings.Join(left, "; "))
	lw.warns = append(lw.warns, Diag{Rule: TagNotWrittenRule, Message: msg})
	if lw.opts.Warn != nil {
		lw.opts.Warn(tagged(TagNotWrittenRule, msg))
	}
}

// checkControllerScoped refuses an Options.ControllerScoped name this
// program declares other than VAR (a controller tag already): a stale
// target.logix.controller-scoped entry. A name it does not declare is
// left alone: the list is the project's (an import writes one for every
// routine, each its own file), so it is another routine's (#1665).
func (lw *lowered) checkControllerScoped() {
	for _, name := range lw.opts.ControllerScoped {
		if v, ok := lw.vars[strings.ToLower(name)]; ok && !strings.EqualFold(v.Section, "VAR") {
			lw.diag(ruleVarSection, v.Line, "", "target.logix.controller-scoped names %s, which is %s, not a VAR: only a program variable moves to controller scope; remove the entry", name, v.Section)
		}
	}
}

// controllerScoped reports whether a program VAR is written at controller
// scope (Options.ControllerScoped).
func (lw *lowered) controllerScoped(name string) bool {
	for _, n := range lw.opts.ControllerScoped {
		if strings.EqualFold(n, name) {
			return true
		}
	}
	return false
}

// ProgramVars is each variable a program file declares for its PROGRAM, by
// lower-case name, with its section (VAR, VAR_EXTERNAL, ...): what the
// project-level check of target.logix.controller-scoped reads, since each
// routine's writer leaves alone the entries it does not declare (#1665).
func ProgramVars(path, src string, libs ...string) (map[string]string, error) {
	out := map[string]string{}
	switch Language(path) {
	case "ld":
		m, err := ld.Graph(src, libs...)
		if err != nil {
			return nil, err
		}
		for _, v := range m.Vars {
			if v.POU == "" {
				out[strings.ToLower(v.Name)] = strings.ToUpper(v.Section)
			}
		}
	case "st":
		prog, err := st.Parse(src)
		if err != nil {
			return nil, err
		}
		for _, vb := range prog.VarBlocks {
			for _, v := range vb.Variables {
				out[strings.ToLower(v.Name)] = strings.ToUpper(vb.Kind)
			}
		}
	case "fbd":
		m, err := fbd.GraphWithLibs(src, libs)
		if err != nil {
			return nil, err
		}
		for _, v := range m.Vars {
			out[strings.ToLower(v.Name)] = strings.ToUpper(v.Section)
		}
	default:
		return nil, fmt.Errorf("%s: not a ladder, ST or FBD program", path)
	}
	return out, nil
}

func hasRule(ds []Diag, rule string) bool {
	for _, d := range ds {
		if d.Rule == rule {
			return true
		}
	}
	return false
}

// ruleSystemTag: a program reads a tag only the nautilus runtime declares.
const ruleSystemTag = "logix/system-tag"

// refuseSystemTags refuses a read of a runtime system tag (__SubstitutesUnacked
// and the like) by name: left alone it is written as a controller tag that
// does not exist, and the Studio 5000 build fails on it (#1808).
func (lw *lowered) refuseSystemTags(prog *st.Program, line func(int) int) {
	declared := map[string]bool{}
	for _, vb := range prog.VarBlocks {
		for _, v := range vb.Variables {
			declared[ir.NameKey(v.Name)] = true
		}
	}
	for _, v := range lw.vars {
		declared[ir.NameKey(v.Name)] = true
	}
	seen := map[string]bool{}
	u := &useWalker{note: func(name string, pos st.Pos) {
		k := ir.NameKey(name)
		if declared[k] || seen[k] {
			return
		}
		if _, _, ok := ir.Lookup(lw.opts.Tags, name); ok {
			return
		}
		if why, ok := st.RuntimeSystemTagRefusal(name, "Logix"); ok {
			seen[k] = true
			lw.diag(ruleSystemTag, line(pos.Line), "", "%s", why)
		}
	}}
	u.stmts(prog.Statements)
}
