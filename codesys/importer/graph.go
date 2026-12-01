package importer

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/fbcatalog"
	"github.com/joyautomation/nautilus/lang/fbd"
	"github.com/joyautomation/nautilus/lang/ld"
	"github.com/joyautomation/nautilus/lang/plcopen"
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
	}
	return "", fmt.Errorf("a %s body", p.Body.Lang)
}

// validateGraphical runs the language's own transpiler over a converted POU,
// so a text it cannot read never reaches the project.
func validateGraphical(lang, src string) error {
	var err error
	switch lang {
	case "LD":
		_, err = ld.Transpile(src)
	case "FBD":
		_, err = fbd.Transpile(src)
	}
	return err
}

type graph struct {
	im     *importer
	nodes  map[int]*plcopen.Node
	locals map[string]bool
	owner  string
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
		target := g.text(c.Variable)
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
	v := g.text(c.Variable)
	if v == "" {
		return "", fmt.Errorf("a coil with no variable")
	}
	if c.Attrs["negated"] == "true" {
		return "", fmt.Errorf("a negated coil (%s) is not supported yet", v)
	}
	switch c.Attrs["storage"] {
	case "", "none":
		return "( " + v + " )", nil
	case "set":
		return "( S " + v + " )", nil
	case "reset":
		return "( R " + v + " )", nil
	}
	switch c.Attrs["edge"] {
	case "rising":
		return "( P " + v + " )", nil
	case "falling":
		return "( N " + v + " )", nil
	}
	return "", fmt.Errorf("a %s coil (%s) is not supported", c.Attrs["storage"], v)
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
		v := g.text(n.Variable)
		if v == "" {
			return nil, fmt.Errorf("a contact with no variable")
		}
		neg, edge := n.Attrs["negated"] == "true", n.Attrs["edge"]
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
	used := map[int]bool{} // blocks something reads or that is an instance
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
			e, err := g.source(n.In[0], 0)
			if err != nil {
				return "", err
			}
			stmts = append(stmts, stmt{order(n), n.Y, n.X, n.LocalID, g.text(n.Expression) + " := " + e})
		case "block":
			if n.Attrs["instanceName"] != "" {
				text, err := g.instance(n)
				if err != nil {
					return "", err
				}
				stmts = append(stmts, stmt{order(n), n.Y, n.X, n.LocalID, text})
				used[n.LocalID] = true
			}
		}
	}
	if len(stmts) == 0 {
		return "", fmt.Errorf("a diagram that writes nothing")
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
		e = g.text(p.InExpression)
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
		return g.text(n.Expression), nil
	case "continuation":
		name := n.Attrs["name"]
		for _, o := range g.nodes {
			if o.Kind == "connector" && o.Attrs["name"] == name && len(o.In) > 0 {
				return g.source(o.In[0], depth+1)
			}
		}
		return "", fmt.Errorf("the continuation %q has no connector", name)
	case "block":
		return g.blockOutput(n, c.FormalParameter, depth)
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
	named := false
	for _, p := range n.Inputs {
		e, ok, err := g.pin(p)
		if err != nil {
			return "", err
		}
		if !ok {
			named = true
			continue
		}
		args = append(args, p.FormalParameter+" := "+e)
	}
	if !named {
		args = args[:0]
		for _, p := range n.Inputs {
			e, _, _ := g.pin(p)
			args = append(args, e)
		}
	}
	return n.Attrs["typeName"] + "(" + strings.Join(args, ", ") + ")", nil
}
