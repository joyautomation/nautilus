package writer

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/lang/ld"
	"github.com/joyautomation/nautilus/lang/st"
)

// ruleConstantWrite: logic writes a tag the declaration gives Constant.
// Studio refuses it on verify, so it is refused here first, by line.
const ruleConstantWrite = "logix/constant-write"

// constantNames are the program's Constant tags, lower-cased, with where
// each Constant came from.
func (lw *lowered) constantNames() map[string]string {
	out := map[string]string{}
	for _, ts := range [][]tagDef{lw.ctrlTags, lw.progTags} {
		for _, t := range ts {
			if t.Constant {
				out[strings.ToLower(t.Name)] = t.constSrc
			}
		}
	}
	return out
}

func (lw *lowered) constWrite(name string, line int, rung, how string) {
	lw.diag(ruleConstantWrite, line, rung, "%s is a Constant tag (%s); Logix doesn't let logic write a Constant tag, and %s does", name, lw.constantNames()[rootName(name)], how)
}

// constInOut refuses a Constant tag passed to a VAR_IN_OUT: the block may
// write it, and the callee is not followed. (Whether Studio accepts a
// Constant on an InOut is NOT MEASURED.)
func (lw *lowered) constInOut(e st.Expression, param, inst string, line int, rung string) {
	for {
		switch v := e.(type) {
		case *st.MemberExpr:
			e = v.Object
			continue
		case *st.IndexExpr:
			e = v.Array
			continue
		case *st.IdentExpr:
			if lw.constantNames()[strings.ToLower(v.Name)] != "" {
				lw.constWrite(v.Name, line, rung, "the VAR_IN_OUT "+param+" of "+inst+" (a block may write it)")
			}
		}
		return
	}
}

// checkConstantWritesST refuses an assignment, an output binding or a loop
// variable that names a Constant tag. A tag passed to a VAR_IN_OUT is not
// followed (Studio's verify still catches it).
func (lw *lowered) checkConstantWritesST(prog *st.Program) {
	cn := lw.constantNames()
	if len(cn) == 0 {
		return
	}
	var root func(e st.Expression) string
	root = func(e st.Expression) string {
		switch v := e.(type) {
		case *st.IdentExpr:
			return v.Name
		case *st.MemberExpr:
			return root(v.Object)
		case *st.IndexExpr:
			return root(v.Array)
		}
		return ""
	}
	var calls func(e st.Expression)
	calls = func(e st.Expression) {
		if c, ok := e.(*st.CallExpr); ok {
			// Calling a Constant instance writes its members.
			head := c.Name
			if c.Callee != nil {
				head = root(c.Callee)
			}
			if cn[rootName(head)] != "" {
				lw.constWrite(head, c.Pos.Line, "", "calling it")
			}
			for _, b := range c.OutputBindings {
				if n := root(b.Target); n != "" && cn[rootName(n)] != "" {
					lw.constWrite(n, b.Pos.Line, "", "an output binding")
				}
			}
		}
	}
	var walk func(ss []st.Statement)
	walk = func(ss []st.Statement) {
		for _, s := range ss {
			switch v := s.(type) {
			case *st.AssignStmt:
				n := v.Target
				if v.TargetExpr != nil {
					n = root(v.TargetExpr)
				}
				if cn[rootName(n)] != "" {
					lw.constWrite(n, v.Pos.Line, "", "an assignment")
				}
				calls(v.Value)
			case *st.IfStmt:
				walk(v.Then)
				for _, e := range v.ElsIfs {
					walk(e.Body)
				}
				walk(v.Else)
			case *st.CaseStmt:
				for _, c := range v.Cases {
					walk(c.Body)
				}
				walk(v.Else)
			case *st.ForStmt:
				if cn[rootName(v.Variable)] != "" {
					lw.constWrite(v.Variable, v.Pos.Line, "", "a FOR loop")
				}
				walk(v.Body)
			case *st.WhileStmt:
				walk(v.Body)
			case *st.RepeatStmt:
				walk(v.Body)
			case *st.CallStmt:
				calls(v.Call)
			}
		}
	}
	walk(prog.Statements)
}

var rootRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*`)

// rootName is the lower-cased tag a reference names: K for K.3, KA[1], K.Q.
func rootName(ref string) string {
	return strings.ToLower(rootRe.FindString(strings.TrimSpace(ref)))
}

var (
	ldAssignRe = regexp.MustCompile(`(?:^|;)\s*([A-Za-z_][A-Za-z0-9_]*)(?:\s*(?:\.[A-Za-z_][A-Za-z0-9_]*|\[[^\]]*\]))*\s*:=`)
	ldArgRe    = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_]*)\s*:=\s*([A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z0-9_]+|\[[^\]]*\])*)\s*(?:,|$|\))`)
	ldOutRe    = regexp.MustCompile(`=>\s*([A-Za-z_][A-Za-z0-9_]*)`)
)

// checkConstantWritesLD is the same for a ladder program: a coil, an
// assignment element, an output binding of a block call.
func (lw *lowered) checkConstantWritesLD(m *ld.Model) {
	cn := lw.constantNames()
	if len(cn) == 0 {
		return
	}
	var walk func(r ld.Rung, es []ld.Element)
	walk = func(r ld.Rung, es []ld.Element) {
		for _, e := range es {
			var names []string
			switch e.Kind {
			case "coil":
				names = append(names, e.Ref)
			case "assign":
				for _, m := range ldAssignRe.FindAllStringSubmatch(e.Text, -1) {
					names = append(names, m[1])
				}
			}
			if e.Kind == "fb" && cn[rootName(e.Inst)] != "" {
				lw.constWrite(e.Inst, r.Line, r.Name, "calling it")
			}
			if e.Kind == "fb" && e.Type != "" && lw.blockSourceExists(e.Type) {
				if a, ok := lw.resolveAOI(e.Type, r.Line); ok {
					for _, m := range ldArgRe.FindAllStringSubmatch(e.Args, -1) {
						if p := a.param(m[1]); p != nil && p.Usage == "InOut" && cn[rootName(m[2])] != "" {
							lw.constWrite(m[2], r.Line, r.Name, "the VAR_IN_OUT "+p.Name+" of "+e.Inst+" (a block may write it)")
						}
					}
				}
			}
			for _, m := range ldOutRe.FindAllStringSubmatch(e.Args+" "+e.Text, -1) {
				names = append(names, m[1])
			}
			for _, n := range names {
				if cn[rootName(n)] != "" {
					lw.constWrite(n, r.Line, r.Name, "a rung")
				}
			}
			for _, leg := range e.Legs {
				walk(r, leg)
			}
		}
	}
	for _, r := range m.Rungs {
		if r.POU != "" {
			continue
		}
		walk(r, r.Elements)
		walk(r, r.Coils)
	}
}

// checkConstantWrites refuses an FBD output (a coil, an output binding) or
// a call that names a Constant tag, by line.
func (w *fbdWriter) checkConstantWrites() {
	src := func(name string) string {
		k := strings.ToLower(name)
		if pf, ok := w.progAttrs[k]; ok && pf.Constant != nil && *pf.Constant {
			return fmt.Sprintf("@logix constant: true on line %d", pf.Line)
		}
		if a, _, ok := ir.Lookup(w.opts.LogixAttrs, name); ok && a.Constant {
			return "tag file logix: key"
		}
		return ""
	}
	refuse := func(ref string, line int, how string) {
		if s := src(rootRef(ref)); s != "" {
			w.diagRule(ruleConstantWrite, line, "%s is a Constant tag (%s); Logix doesn't let logic write a Constant tag, and %s does", ref, s, how)
		}
	}
	for _, n := range w.m.Nodes {
		switch n.Kind {
		case "coil":
			refuse(n.Label, n.Line, "an FBD output")
		case "fb":
			refuse(n.Label, n.Line, "calling it")
		}
	}
	for _, b := range w.m.Binds {
		refuse(b.Target, b.Line, "an output binding")
	}
}

func rootRef(ref string) string { return rootRe.FindString(strings.TrimSpace(ref)) }
