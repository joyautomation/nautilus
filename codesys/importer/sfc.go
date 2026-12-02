package importer

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/plcopen"
)

var stepQualifiers = map[string]bool{"N": true, "S": true, "R": true, "P": true, "P0": true, "P1": true,
	"L": true, "D": true, "SD": true, "DS": true, "SL": true}

var timedStepQualifiers = map[string]bool{"L": true, "D": true, "SD": true, "DS": true, "SL": true}

var identRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// sfc converts a PLCopen SFC body to nautilus's textual SFC: steps with their
// action associations, transitions (FROM sources TO targets := condition) and
// the actions. The graph's divergences and convergences become the lists in
// the transition's FROM and TO; a transition leaving a selection divergence
// is one of several declared in priority order.
func (g *graph) sfc(p plcopen.POU) (string, error) {
	nodes := p.Body.Nodes
	consumers := map[int][]*plcopen.Node{}
	for i := range nodes {
		n := &nodes[i]
		for _, c := range n.In {
			consumers[c.RefLocalID] = append(consumers[c.RefLocalID], n)
		}
	}

	type stepInfo struct {
		node    *plcopen.Node
		assocs  []string
		initial bool
	}
	var steps []*stepInfo
	byID := map[int]*stepInfo{}
	byName := map[string]bool{}
	var transitions []*plcopen.Node
	initial, comments := 0, 0
	for i := range nodes {
		n := &nodes[i]
		switch n.Kind {
		case "step":
			name := n.Attrs["name"]
			if !identRE.MatchString(name) {
				return "", fmt.Errorf("a step named %q is not a name nautilus can use", name)
			}
			if byName[strings.ToUpper(name)] {
				return "", fmt.Errorf("two steps are named %s", name)
			}
			byName[strings.ToUpper(name)] = true
			si := &stepInfo{node: n, initial: isTrue(n.Attrs["initialStep"])}
			if si.initial {
				initial++
			}
			steps = append(steps, si)
			byID[n.LocalID] = si
		case "transition":
			transitions = append(transitions, n)
		case "selectionDivergence", "selectionConvergence", "simultaneousDivergence", "simultaneousConvergence", "jumpStep", "actionBlock":
		case "comment":
			comments++
		case "macroStep":
			return "", fmt.Errorf("a macro step (%s) is not supported", n.Attrs["name"])
		default:
			return "", fmt.Errorf("%s in an SFC is not supported", n.Kind)
		}
	}
	if len(steps) == 0 {
		return "", fmt.Errorf("an SFC with no step")
	}
	if comments > 0 {
		g.im.p.note(g.owner, "pou", "%d comment(s) on the chart are not carried", comments)
	}
	if initial != 1 {
		return "", fmt.Errorf("an SFC needs exactly one initial step; this has %d", initial)
	}

	// Action associations hang off a step through an actionBlock.
	actionBodies := map[string]plcopen.Action{}
	for _, a := range p.Actions {
		actionBodies[strings.ToUpper(a.Name)] = a
	}
	used := map[string]bool{}
	var inlineActions []plcopen.Action
	for i := range nodes {
		n := &nodes[i]
		if n.Kind != "actionBlock" {
			continue
		}
		if len(n.In) != 1 {
			return "", fmt.Errorf("an action block must hang off exactly one step")
		}
		si := byID[n.In[0].RefLocalID]
		if si == nil {
			return "", fmt.Errorf("an action block hangs off element %d, which is not a step", n.In[0].RefLocalID)
		}
		for _, a := range n.Actions {
			q := strings.ToUpper(strings.TrimSpace(a.Qualifier))
			if q == "" {
				q = "N"
			}
			if !stepQualifiers[q] {
				return "", fmt.Errorf("the action qualifier %q is not supported", a.Qualifier)
			}
			name := a.Reference
			if a.Inline != nil {
				if a.Inline.Lang != "ST" {
					return "", fmt.Errorf("an action written in %s is not supported; nautilus action bodies are ST", a.Inline.Lang)
				}
				name = fmt.Sprintf("%s_act%d", si.node.Attrs["name"], len(inlineActions)+1)
				for actionBodies[strings.ToUpper(name)].Name != "" || used[strings.ToUpper(name)] {
					name += "_x"
				}
				actionBodies[strings.ToUpper(name)] = plcopen.Action{Name: name}
				inlineActions = append(inlineActions, plcopen.Action{Name: name, Body: *a.Inline})
			}
			if !identRE.MatchString(name) {
				return "", fmt.Errorf("an action named %q is not a name nautilus can use", name)
			}
			used[strings.ToUpper(name)] = true
			dur := strings.TrimSpace(a.Duration)
			line := q + " " + name
			switch {
			case timedStepQualifiers[q] && dur == "":
				return "", fmt.Errorf("the timed qualifier %s on %s has no duration", q, name)
			case timedStepQualifiers[q]:
				line += "(" + dur + ")"
			case dur != "":
				g.im.p.note(g.owner, "pou", "the duration %s on the untimed qualifier %s of %s is dropped", dur, q, name)
			}
			if a.Indicator != "" {
				g.im.p.note(g.owner, "pou", "the indicator variable %s on action %s is not carried", a.Indicator, name)
			}
			si.assocs = append(si.assocs, line+";")
		}
	}

	// Transitions: where from, where to, and when.
	type tr struct {
		name     string
		from, to []string
		cond     string
		priority int
		x, y     int
	}
	var trs []tr
	names := map[string]bool{}
	for _, t := range transitions {
		if len(t.In) != 1 {
			return "", fmt.Errorf("transition %d must have exactly one input", t.LocalID)
		}
		alts, err := g.upAlternatives(t.In[0].RefLocalID, 0)
		if err != nil {
			return "", err
		}
		to, err := g.downSteps(t.LocalID, consumers, 0)
		if err != nil {
			return "", err
		}
		cond, err := g.condition(t, p)
		if err != nil {
			return "", err
		}
		prio := 1 << 30
		if v, err := strconv.Atoi(t.Attrs["priority"]); err == nil {
			prio = v
		}
		base := t.Attrs["name"]
		if !identRE.MatchString(base) {
			base = fmt.Sprintf("t%d", t.LocalID)
		}
		for i, from := range alts {
			name := base
			if i > 0 {
				name = fmt.Sprintf("%s_%d", base, i+1)
			}
			for names[strings.ToUpper(name)] {
				name += "_x"
			}
			names[strings.ToUpper(name)] = true
			trs = append(trs, tr{name, from, to, cond, prio, t.X, t.Y})
		}
	}
	sort.SliceStable(trs, func(a, b int) bool {
		x, y := trs[a], trs[b]
		if x.priority != y.priority {
			return x.priority < y.priority
		}
		// Without a priority number the alternatives of a divergence rank
		// left to right, as TC6 draws them.
		if x.x != y.x {
			return x.x < y.x
		}
		return x.y < y.y
	})

	var b strings.Builder
	b.WriteString("SFC\n")
	for _, s := range steps {
		kw := "STEP"
		if s.initial {
			kw = "INITIAL_STEP"
		}
		fmt.Fprintf(&b, "  %s %s:\n", kw, s.node.Attrs["name"])
		for _, a := range s.assocs {
			b.WriteString("    " + a + "\n")
		}
		b.WriteString("  END_STEP\n")
	}
	for _, t := range trs {
		fmt.Fprintf(&b, "  TRANSITION %s FROM %s TO %s := %s;\n  END_TRANSITION\n", t.name, stepList(t.from), stepList(t.to), t.cond)
	}
	// Actions with ST bodies, in the POU's order; inline ones last.
	all := append(append([]plcopen.Action{}, p.Actions...), inlineActions...)
	for _, a := range all {
		if !used[strings.ToUpper(a.Name)] {
			g.im.p.note(g.owner, "pou", "the action %s is not used by any step and was left out", a.Name)
			continue
		}
		if a.Body.Lang != "ST" {
			return "", fmt.Errorf("the action %s is written in %s; nautilus action bodies are ST", a.Name, a.Body.Lang)
		}
		fmt.Fprintf(&b, "  ACTION %s:\n", a.Name)
		for _, line := range dedent(strings.Trim(rewriteQualified(a.Body.Text, g.im.qual, g.im.enumNames(), g.locals), "\r\n")) {
			if strings.TrimSpace(line) == "" {
				b.WriteString("\n")
				continue
			}
			b.WriteString("    " + line + "\n")
		}
		b.WriteString("  END_ACTION\n")
	}
	b.WriteString("END_SFC")
	return b.String(), nil
}

func stepList(s []string) string {
	if len(s) == 1 {
		return s[0]
	}
	return "(" + strings.Join(s, ", ") + ")"
}

// upAlternatives are the ways a transition's source can be satisfied: each
// alternative is the set of steps that must all be active. A selection
// convergence offers several; a simultaneous convergence is one set.
func (g *graph) upAlternatives(id, depth int) ([][]string, error) {
	if depth > 32 {
		return nil, fmt.Errorf("an SFC whose connections lead back to themselves")
	}
	n := g.nodes[id]
	if n == nil {
		return nil, fmt.Errorf("a connection to element %d, which is not in the body", id)
	}
	switch n.Kind {
	case "step":
		return [][]string{{n.Attrs["name"]}}, nil
	case "selectionDivergence":
		if len(n.In) != 1 {
			return nil, fmt.Errorf("a selection divergence must have exactly one input")
		}
		return g.upAlternatives(n.In[0].RefLocalID, depth+1)
	case "selectionConvergence":
		var out [][]string
		for _, c := range n.In {
			a, err := g.upAlternatives(c.RefLocalID, depth+1)
			if err != nil {
				return nil, err
			}
			out = append(out, a...)
		}
		return out, nil
	case "simultaneousConvergence":
		var set []string
		for _, c := range n.In {
			a, err := g.upAlternatives(c.RefLocalID, depth+1)
			if err != nil {
				return nil, err
			}
			if len(a) != 1 {
				return nil, fmt.Errorf("a simultaneous convergence of alternatives is not supported")
			}
			set = append(set, a[0]...)
		}
		return [][]string{set}, nil
	}
	return nil, fmt.Errorf("%s feeding a transition is not supported", n.Kind)
}

// downSteps are the steps a transition activates.
func (g *graph) downSteps(id int, consumers map[int][]*plcopen.Node, depth int) ([]string, error) {
	if depth > 32 {
		return nil, fmt.Errorf("an SFC whose connections lead back to themselves")
	}
	var out []string
	for _, c := range consumers[id] {
		switch c.Kind {
		case "step":
			out = append(out, c.Attrs["name"])
		case "jumpStep":
			out = append(out, c.Attrs["targetName"])
		case "simultaneousDivergence", "selectionConvergence":
			more, err := g.downSteps(c.LocalID, consumers, depth+1)
			if err != nil {
				return nil, err
			}
			out = append(out, more...)
		case "actionBlock":
		default:
			return nil, fmt.Errorf("%s after a transition is not supported", c.Kind)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("transition %d leads to no step", id)
	}
	for _, s := range out {
		if !identRE.MatchString(s) {
			return nil, fmt.Errorf("a jump to %q is not a name nautilus can use", s)
		}
	}
	return out, nil
}

// condition is a transition's ST expression.
func (g *graph) condition(t *plcopen.Node, p plcopen.POU) (string, error) {
	var text string
	switch {
	case t.Condition != nil:
		if t.Condition.Lang != "ST" {
			return "", fmt.Errorf("a transition condition written in %s is not supported; nautilus conditions are ST expressions", t.Condition.Lang)
		}
		text = t.Condition.Text
	case t.ConditionRef != "":
		found := false
		for _, a := range p.Transitions {
			if strings.EqualFold(a.Name, t.ConditionRef) {
				if a.Body.Lang != "ST" {
					return "", fmt.Errorf("the transition %s is written in %s; nautilus conditions are ST expressions", a.Name, a.Body.Lang)
				}
				text, found = a.Body.Text, true
			}
		}
		if !found {
			return "", fmt.Errorf("the transition condition %q is not in the POU", t.ConditionRef)
		}
	case len(t.ConditionIn) > 0:
		return "", fmt.Errorf("a transition whose condition is drawn as a ladder or FBD is not supported; nautilus conditions are ST expressions")
	default:
		return "", fmt.Errorf("transition %d has no condition", t.LocalID)
	}
	text = rewriteQualified(text, g.im.qual, g.im.enumNames(), g.locals)
	text = collapseST(text)
	// A named transition body is written Name := expr; the condition is the expr.
	for _, name := range []string{t.ConditionRef, t.ConditionName, t.Attrs["name"]} {
		if name == "" {
			continue
		}
		if rest, ok := cutPrefixFold(text, name+" :="); ok {
			text = rest
			break
		}
	}
	text = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(text), ";"))
	if text == "" {
		return "", fmt.Errorf("transition %d has an empty condition", t.LocalID)
	}
	return text, nil
}

func isTrue(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "true", "1":
		return true
	}
	return false
}

func cutPrefixFold(s, prefix string) (string, bool) {
	if len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix) {
		return strings.TrimSpace(s[len(prefix):]), true
	}
	return s, false
}

// collapseST drops comments and folds runs of white space to one space,
// leaving string literals exactly as written, so a multi-line condition is
// one line that a trailing // cannot swallow.
func collapseST(src string) string {
	var b strings.Builder
	space := false
	flush := func() {
		if space && b.Len() > 0 {
			b.WriteByte(' ')
		}
		space = false
	}
	for i := 0; i < len(src); {
		c := src[i]
		switch {
		case c == '\'' || c == '"':
			flush()
			j := i + 1
			for j < len(src) && src[j] != c {
				if src[j] == '$' {
					j++
				}
				j++
			}
			j = min(j+1, len(src))
			b.WriteString(src[i:j])
			i = j
		case strings.HasPrefix(src[i:], "(*"):
			depth, j := 0, i
			for j < len(src) {
				switch {
				case strings.HasPrefix(src[j:], "(*"):
					depth++
					j += 2
				case strings.HasPrefix(src[j:], "*)"):
					depth--
					j += 2
				default:
					j++
				}
				if depth == 0 {
					break
				}
			}
			space = true
			i = j
		case strings.HasPrefix(src[i:], "//"):
			j := strings.IndexByte(src[i:], '\n')
			if j < 0 {
				j = len(src) - i
			}
			space = true
			i += j
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			space = true
			i++
		default:
			flush()
			b.WriteByte(c)
			i++
		}
	}
	return strings.TrimSpace(b.String())
}

// dedent splits text into lines with their common leading white space removed.
func dedent(text string) []string {
	lines := strings.Split(text, "\n")
	common := -1
	for _, l := range lines {
		if strings.TrimSpace(l) == "" {
			continue
		}
		n := len(l) - len(strings.TrimLeft(l, " \t"))
		if common < 0 || n < common {
			common = n
		}
	}
	for i, l := range lines {
		if len(l) >= common && common > 0 {
			lines[i] = strings.TrimRight(l[common:], " \t")
		} else {
			lines[i] = strings.TrimRight(l, " \t")
		}
	}
	return lines
}
