package importer

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/fbcatalog"
	"github.com/joyautomation/nautilus/lang/fbd"
	"github.com/joyautomation/nautilus/lang/ld"
	"github.com/joyautomation/nautilus/lang/plcopen"
	"github.com/joyautomation/nautilus/lang/sfc"
	"github.com/joyautomation/nautilus/lang/st"
)

// graphBody converts a PLCopen LD or FBD body to nautilus's text form. ok is
// false (with the reason as err) when any element has no nautilus form: a POU
// is imported whole or not at all.
func (im *importer) graphBody(p plcopen.POU, locals map[string]bool) (string, error) {
	g := &graph{im: im, nodes: map[int]*plcopen.Node{}, locals: locals, owner: p.Name}
	for i := range p.Body.Nodes {
		n := &p.Body.Nodes[i]
		g.nodes[n.LocalID] = n
	}
	switch p.Body.Lang {
	case "LD":
		return g.ladder(p.Body.Nodes)
	case "FBD":
		return g.fbd(p.Body.Nodes)
	case "SFC":
		return g.sfc(p)
	}
	return "", fmt.Errorf("a %s body", p.Body.Lang)
}

// validateGraphical runs the language's own transpiler over a converted POU,
// so a text it cannot read never reaches the project.
func validateGraphical(lang, src string, globals []string) error {
	var out string
	var err error
	switch lang {
	case "LD":
		// Ladder transpiles to an FBD netlist, which transpiles to ST.
		if out, err = ld.Transpile(src); err == nil {
			out, err = fbd.TranspileLadder(out)
		}
	case "FBD":
		out, err = fbd.Transpile(src)
	case "SFC":
		prog, perr := sfc.Parse(src)
		if perr != nil {
			return perr
		}
		for _, d := range sfc.CheckWith(prog, globals) {
			if d.Severity == sfc.SeverityError {
				return fmt.Errorf("%s", d)
			}
		}
		return nil
	}
	if err != nil {
		return err
	}
	// The transpiled ST is what the compiler reads next.
	_, err = st.Parse(out)
	return err
}

type graph struct {
	im     *importer
	nodes  map[int]*plcopen.Node
	locals map[string]bool
	owner  string
	// read marks the blocks some wire reads, so an unread function is noted.
	read map[int]bool
}

var (
	accessorRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*|\[[A-Za-z0-9_.,+\- ]+\])*$`)
	literalRE  = regexp.MustCompile(`^(?i:(TRUE|FALSE)|[-+]?[0-9][0-9_]*(\.[0-9_]+)?([eE][-+]?[0-9]+)?|[0-9]+#[0-9A-Fa-f_]+|[A-Za-z_]+#[-+]?[0-9A-Za-z_.:]+|'([^'$]|\$.)*'|"([^"$]|\$.)*")$`)
)

// accessor is a variable, a member or an element: what a contact, a coil or
// an output variable can name. Anything with an operator is not one.
func (g *graph) accessor(s string) (string, error) {
	s = strings.TrimSpace(s)
	if !accessorRE.MatchString(s) {
		return "", fmt.Errorf("%q is an expression, not a variable: write it as blocks, or as ST", s)
	}
	return g.text(s), nil
}

// operand is an accessor or a literal: what an FBD wire can carry as a chip.
func (g *graph) operand(s string) (string, error) {
	s = strings.TrimSpace(s)
	if literalRE.MatchString(s) {
		return s, nil
	}
	if !accessorRE.MatchString(s) {
		return "", fmt.Errorf("the operator expression %q is not supported yet: write it as function blocks, or as ST", s)
	}
	return g.text(s), nil
}

func (g *graph) text(s string) string {
	return rewriteQualified(strings.TrimSpace(s), g.im.qual, g.im.enumNames(), g.locals)
}

// ─── Ladder ─────────────────────────────────────────────────────────────

// term is a rung's condition: power, a contact, a series or a parallel.
type term struct {
	op   string // "true", "lit", "and", "or"
	lit  string
	kids []*term
}

func and(ts ...*term) *term {
	out := &term{op: "and"}
	for _, t := range ts {
		switch {
		case t.op == "true":
		case t.op == "and":
			out.kids = append(out.kids, t.kids...)
		default:
			out.kids = append(out.kids, t)
		}
	}
	switch len(out.kids) {
	case 0:
		return &term{op: "true"}
	case 1:
		return out.kids[0]
	}
	return out
}

func or(ts ...*term) *term {
	out := &term{op: "or"}
	for _, t := range ts {
		if t.op == "true" {
			return t // power from the rail on one leg: the OR is always on
		}
		out.kids = append(out.kids, t)
	}
	if len(out.kids) == 1 {
		return out.kids[0]
	}
	return out
}

// series renders t as items on the rail; parallel as [ a | b ].
func (t *term) series() string {
	switch t.op {
	case "true":
		return ""
	case "lit":
		return t.lit
	case "and":
		parts := make([]string, len(t.kids))
		for i, k := range t.kids {
			parts[i] = k.series()
		}
		return strings.Join(parts, " ")
	}
	legs := make([]string, len(t.kids))
	for i, k := range t.kids {
		legs[i] = k.series()
	}
	return "[ " + strings.Join(legs, " | ") + " ]"
}

func (g *graph) ladder(nodes []plcopen.Node) (string, error) {
	var coils []*plcopen.Node
	for i := range nodes {
		n := &nodes[i]
		switch n.Kind {
		case "leftPowerRail", "rightPowerRail", "contact", "coil", "comment":
		case "block":
			return "", fmt.Errorf("a function block or function in a ladder rung (%s) is not imported yet", n.Attrs["typeName"])
		case "jump", "label", "return":
			return "", fmt.Errorf("%s in a ladder is not supported", n.Kind)
		default:
			return "", fmt.Errorf("%s in a ladder is not supported", n.Kind)
		}
		if n.Kind == "coil" {
			coils = append(coils, n)
		}
	}
	if len(coils) == 0 {
		return "", fmt.Errorf("a ladder with no coil")
	}
	// Rungs run top to bottom.
	sort.SliceStable(coils, func(a, b int) bool {
		if coils[a].Y != coils[b].Y {
			return coils[a].Y < coils[b].Y
		}
		return coils[a].X < coils[b].X
	})
	var b strings.Builder
	b.WriteString("LD\n")
	for i, c := range coils {
		power, err := g.power(c, map[int]bool{})
		if err != nil {
			return "", err
		}
		coil, err := g.coil(c)
		target := strings.TrimSpace(c.Variable)
		if err != nil {
			return "", err
		}
		cond := power.series()
		if cond != "" {
			cond += " "
		}
		fmt.Fprintf(&b, "  RUNG r%d (* imported from the export: the rung for %s *)\n    %s%s\n", i+1, strings.ReplaceAll(target, "*)", "* )"), cond, coil)
	}
	b.WriteString("END_LD")
	return b.String(), nil
}

func (g *graph) coil(c *plcopen.Node) (string, error) {
	v, err := g.accessor(c.Variable)
	if err != nil {
		return "", fmt.Errorf("a coil: %v", err)
	}
	if c.Attrs["negated"] == "true" {
		return "", fmt.Errorf("a negated coil (%s) is not supported yet", v)
	}
	storage, edge := strings.ToLower(c.Attrs["storage"]), strings.ToLower(c.Attrs["edge"])
	if storage == "none" {
		storage = ""
	}
	if edge == "none" {
		edge = ""
	}
	switch {
	case storage == "" && edge == "":
		return "( " + v + " )", nil
	case storage == "set" && edge == "":
		return "( S " + v + " )", nil
	case storage == "reset" && edge == "":
		return "( R " + v + " )", nil
	case storage == "" && edge == "rising":
		return "( P " + v + " )", nil
	case storage == "" && edge == "falling":
		return "( N " + v + " )", nil
	}
	return "", fmt.Errorf("a coil (%s) with storage %q and edge %q is not supported", v, storage, edge)
}

// power is the condition that reaches n's input: its connections OR together.
func (g *graph) power(n *plcopen.Node, seen map[int]bool) (*term, error) {
	if seen[n.LocalID] {
		return nil, fmt.Errorf("a ladder element feeds itself")
	}
	seen[n.LocalID] = true
	defer delete(seen, n.LocalID)
	if len(n.In) == 0 {
		return nil, fmt.Errorf("a %s (%s) is connected to nothing", n.Kind, n.Variable)
	}
	var legs []*term
	for _, c := range n.In {
		src := g.nodes[c.RefLocalID]
		if src == nil {
			return nil, fmt.Errorf("a %s refers to element %d, which is not in the body", n.Kind, c.RefLocalID)
		}
		t, err := g.output(src, seen)
		if err != nil {
			return nil, err
		}
		legs = append(legs, t)
	}
	return or(legs...), nil
}

// output is the condition leaving n.
func (g *graph) output(n *plcopen.Node, seen map[int]bool) (*term, error) {
	switch n.Kind {
	case "leftPowerRail":
		return &term{op: "true"}, nil
	case "contact":
		in, err := g.power(n, seen)
		if err != nil {
			return nil, err
		}
		v, err := g.accessor(n.Variable)
		if err != nil {
			return nil, fmt.Errorf("a contact: %v", err)
		}
		neg, edge := n.Attrs["negated"] == "true", strings.ToLower(n.Attrs["edge"])
		switch {
		case edge == "rising" && !neg:
			v = "+" + v
		case edge == "falling" && !neg:
			v = "-" + v
		case (edge == "rising" || edge == "falling") && neg:
			return nil, fmt.Errorf("a negated %s-edge contact (%s) is not supported", edge, v)
		case neg:
			v = "/" + v
		}
		return and(in, &term{op: "lit", lit: v}), nil
	case "coil":
		return g.power(n, seen)
	}
	return nil, fmt.Errorf("%s in a ladder is not supported", n.Kind)
}

// ─── Function block diagram ─────────────────────────────────────────────

type stmt struct {
	order, y, x, id int
	text            string
}

func (g *graph) fbd(nodes []plcopen.Node) (string, error) {
	var stmts []stmt
	var funcs []*plcopen.Node
	g.read = map[int]bool{}
	order := func(n *plcopen.Node) int {
		if v, err := strconv.Atoi(n.Attrs["executionOrderId"]); err == nil {
			return v
		}
		return 1 << 30
	}
	for i := range nodes {
		n := &nodes[i]
		switch n.Kind {
		case "inVariable", "outVariable", "block", "connector", "continuation", "comment":
		case "inOutVariable":
			return "", fmt.Errorf("an in/out variable (%s) is not supported yet", n.Expression)
		default:
			return "", fmt.Errorf("%s in a function block diagram is not supported", n.Kind)
		}
		switch n.Kind {
		case "outVariable":
			if len(n.In) == 0 {
				return "", fmt.Errorf("an output variable (%s) is connected to nothing", n.Expression)
			}
			if n.Attrs["negated"] == "true" || (strings.ToLower(n.Attrs["storage"]) != "" && strings.ToLower(n.Attrs["storage"]) != "none") {
				return "", fmt.Errorf("a negated or latching output variable (%s) is not supported yet", n.Expression)
			}
			target, err := g.accessor(n.Expression)
			if err != nil {
				return "", fmt.Errorf("an output variable: %v", err)
			}
			e, err := g.source(n.In[0], 0)
			if err != nil {
				return "", err
			}
			stmts = append(stmts, stmt{order(n), n.Y, n.X, n.LocalID, target + " := " + e})
		case "block":
			if n.Attrs["instanceName"] != "" {
				text, err := g.instance(n)
				if err != nil {
					return "", err
				}
				stmts = append(stmts, stmt{order(n), n.Y, n.X, n.LocalID, text})
			} else {
				funcs = append(funcs, n)
			}
		}
	}
	if len(stmts) == 0 {
		return "", fmt.Errorf("a diagram that writes nothing")
	}
	for _, n := range funcs {
		if !g.read[n.LocalID] {
			g.im.p.note(g.owner, "pou", "the function %s at element %d is not read by anything and was left out", n.Attrs["typeName"], n.LocalID)
		}
	}
	sort.SliceStable(stmts, func(a, b int) bool {
		x, y := stmts[a], stmts[b]
		if x.order != y.order {
			return x.order < y.order
		}
		if x.y != y.y {
			return x.y < y.y
		}
		return x.x < y.x
	})
	var b strings.Builder
	b.WriteString("FBD\n")
	for _, s := range stmts {
		b.WriteString("  " + s.text + "\n")
	}
	b.WriteString("END_FBD")
	return b.String(), nil
}

// instance renders a block with an instance name as a function block call.
func (g *graph) instance(n *plcopen.Node) (string, error) {
	typ, inst := n.Attrs["typeName"], n.Attrs["instanceName"]
	if !g.im.fbs[strings.ToUpper(typ)] && !fbcatalog.IsStandard(typ) {
		return "", fmt.Errorf("the function block %s (instance %s) is not a standard block or one the export declares", typ, inst)
	}
	var args []string
	for _, pins := range [][]plcopen.Pin{n.Inputs, n.InOuts} {
		for _, p := range pins {
			e, ok, err := g.pin(p)
			if err != nil {
				return "", err
			}
			if ok {
				args = append(args, p.FormalParameter+" := "+e)
			}
		}
	}
	head := inst + "("
	if !g.locals[strings.ToLower(inst)] {
		head = inst + " : " + typ + "("
	}
	return head + strings.Join(args, ", ") + ")", nil
}

// pin is the expression on an input pin; ok is false when nothing is wired.
func (g *graph) pin(p plcopen.Pin) (string, bool, error) {
	if e := strings.TrimSpace(p.Edge); e != "" && e != "none" {
		return "", false, fmt.Errorf("an edge-detecting pin (%s, %s) is not supported yet", p.FormalParameter, e)
	}
	var e string
	switch {
	case len(p.In) > 0:
		var err error
		if e, err = g.source(p.In[0], 0); err != nil {
			return "", false, err
		}
	case strings.TrimSpace(p.InExpression) != "":
		var err error
		if e, err = g.operand(p.InExpression); err != nil {
			return "", false, err
		}
	default:
		return "", false, nil
	}
	if p.Negated == "true" {
		e = "NOT(" + e + ")"
	}
	return e, true, nil
}

// source is the expression a connection delivers.
func (g *graph) source(c plcopen.Connection, depth int) (string, error) {
	if depth > 64 {
		return "", fmt.Errorf("connectors that lead back to themselves")
	}
	n := g.nodes[c.RefLocalID]
	if n == nil {
		return "", fmt.Errorf("a connection to element %d, which is not in the body", c.RefLocalID)
	}
	switch n.Kind {
	case "inVariable":
		e, err := g.operand(n.Expression)
		if err != nil {
			return "", err
		}
		if n.Attrs["negated"] == "true" {
			e = "NOT(" + e + ")"
		}
		return e, nil
	case "continuation":
		name := n.Attrs["name"]
		for _, o := range g.nodes {
			if o.Kind == "connector" && o.Attrs["name"] == name && len(o.In) > 0 {
				return g.source(o.In[0], depth+1)
			}
		}
		return "", fmt.Errorf("the continuation %q has no connector", name)
	case "block":
		g.read[n.LocalID] = true
		e, err := g.blockOutput(n, c.FormalParameter, depth)
		if err != nil {
			return "", err
		}
		for _, o := range n.Outputs {
			if (c.FormalParameter == o.FormalParameter || (c.FormalParameter == "" && len(n.Outputs) == 1)) && o.Negated == "true" {
				e = "NOT(" + e + ")"
			}
		}
		return e, nil
	}
	return "", fmt.Errorf("%s feeding a function block diagram is not supported", n.Kind)
}

// blockOutput is a block's output as an expression: instance.Pin for a
// function block, a call for a function.
func (g *graph) blockOutput(n *plcopen.Node, pin string, depth int) (string, error) {
	if inst := n.Attrs["instanceName"]; inst != "" {
		if pin == "" {
			if len(n.Outputs) == 0 {
				return "", fmt.Errorf("the block %s has no output to read", inst)
			}
			pin = n.Outputs[0].FormalParameter
		}
		return inst + "." + pin, nil
	}
	if len(n.Outputs) > 1 {
		return "", fmt.Errorf("the function %s has more than one output, which is not supported", n.Attrs["typeName"])
	}
	var args []string
	for _, p := range n.Inputs {
		e, ok, err := g.pin(p)
		if err != nil {
			return "", err
		}
		if !ok {
			return "", fmt.Errorf("the function %s has an unwired input (%s)", n.Attrs["typeName"], p.FormalParameter)
		}
		args = append(args, e)
	}
	return n.Attrs["typeName"] + "(" + strings.Join(args, ", ") + ")", nil
}
