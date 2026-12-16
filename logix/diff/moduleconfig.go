package diff

import (
	"fmt"
	"strings"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// A module's configuration, as the comparison has it and as a download's
// plan reads it (#1893): the canonical form of its <Module> element (canon,
// the backstop's) without its scan state. The data of a connection's
// InputTag and OutputTag is the module's I/O image: on a running
// controller it moves every scan, so no project can say what it holds,
// and the comparison never reads it (as a TIMER's timing state,
// scanstate.go). Everything else is configuration and is compared: the
// module's attributes (Inhibited, MajorFault...), its keying and ports,
// its ConfigTag (input filters, the outputs' Program and Fault mode
// states), each connection's attributes (RPI, Type, Unicast...) and its
// tags' attributes, its extended properties.
//
// The plan reads it without two more things that are not configuration:
// the module's DataExchangeId (an identity Logix Designer gives a module
// on import; the writer leaves it off the embedded Discrete_IO it emits,
// on purpose) and the comments on its I/O points. The comparison keeps
// both: it compares a module's DataExchangeId by its value (#1898).

// scanStateMasked is n, a <Module>, without its connections' I/O data;
// forPlan also drops what a download's plan does not call configuration.
// n itself is not changed.
func scanStateMasked(n *xnode, forPlan bool) *xnode {
	var walk func(n *xnode, depth int) *xnode
	walk = func(n *xnode, depth int) *xnode {
		c := &xnode{name: n.name, text: n.text}
		for _, a := range n.attrs {
			if forPlan && depth == 0 && a[0] == "DataExchangeId" {
				continue
			}
			c.attrs = append(c.attrs, a)
		}
		for _, k := range n.kids {
			if n.name == "InputTag" || n.name == "OutputTag" {
				if k.name == "Data" || (forPlan && k.name == "Comments") {
					continue
				}
			}
			c.kids = append(c.kids, walk(k, depth+1))
		}
		return c
	}
	return walk(n, 0)
}

// ModuleConfig is one module's configuration, as ModuleConfigs reads it.
type ModuleConfig struct {
	Name string
	// Canon is its canonical form: two modules whose Canon is the same
	// have the same configuration.
	Canon string
	node  *xnode
}

// ModuleConfigs reads the configuration of every module in an L5X
// document, keyed by its name folded: what a download's plan compares
// (#1893). It is the comparison's own canonical form of a module, masked
// for the plan (scanStateMasked).
func ModuleConfigs(src []byte) (map[string]*ModuleConfig, error) {
	root, err := parseTree(l5x.Normalize(src, l5x.NormalizeOptions{}))
	if err != nil {
		return nil, err
	}
	out := map[string]*ModuleConfig{}
	ctrl := root.child("Controller")
	if ctrl == nil {
		return out, nil
	}
	if l := ctrl.child("Modules"); l != nil {
		for _, m := range l.kids {
			if m.name != "Module" {
				continue
			}
			n := scanStateMasked(m, true)
			c, _, _, _ := canon(n, nil)
			out[fold(m.attr("Name"))] = &ModuleConfig{Name: m.attr("Name"), Canon: c, node: n}
		}
	}
	return out, nil
}

// ConfigChanges says, in words, how the configuration want differs from
// have (have → want): "ConfigTag ProgMode 2#0000 → 2#0001",
// "connection Data RPI 20000 → 10000". Nil when they are the same. The
// words are for a person; whether they differ is Canon's.
func ConfigChanges(have, want *ModuleConfig) []string {
	if have.Canon == want.Canon {
		return nil
	}
	var out []string
	describeNode(have.node, want.node, "", &out)
	if len(out) == 0 {
		out = append(out, "configuration: "+firstDifference(have.Canon, want.Canon))
	}
	return out
}

// describeNode adds to out how b differs from a, two elements of the same
// name, labelled label.
func describeNode(a, b *xnode, label string, out *[]string) {
	ca, _, _, _ := canon(a, nil)
	cb, _, _, _ := canon(b, nil)
	if ca == cb {
		return
	}
	at := func(s string) string {
		switch {
		case label == "":
			return s
		case s == "":
			return label
		}
		return label + " " + s
	}
	if a.name == "ConfigTag" {
		*out = append(*out, label+configTagChanges(a, b))
		return
	}
	for _, d := range attrChanges(a, b) {
		*out = append(*out, at(d))
	}
	if collapseText(strings.TrimSpace(a.text)) != collapseText(strings.TrimSpace(b.text)) {
		*out = append(*out, at("text"))
	}
	bk := map[string][]*xnode{}
	for _, k := range b.kids {
		bk[kidKey(k)] = append(bk[kidKey(k)], k)
	}
	seen := map[string]int{}
	for _, k := range a.kids {
		key := kidKey(k)
		i := seen[key]
		seen[key]++
		if i >= len(bk[key]) {
			*out = append(*out, at(orName(k))+": only on the controller")
			continue
		}
		describeNode(k, bk[key][i], at(kidLabel(k)), out)
	}
	used := map[string]int{}
	for _, k := range b.kids { // document order, so the words never move
		key := kidKey(k)
		if used[key]++; used[key] > seen[key] {
			*out = append(*out, at(orName(k))+": only in the project")
		}
	}
}

// kidKey pairs an element with its counterpart: its name and Name.
func kidKey(n *xnode) string { return n.name + "|" + fold(n.attr("Name")) }

// kidLabel names an element in the words: a connection by its name, the
// containers (Communications, Connections) not at all.
func kidLabel(n *xnode) string {
	switch n.name {
	case "Connection":
		return "connection " + n.attr("Name")
	case "Communications", "Connections":
		return ""
	}
	return n.name
}

// orName is kidLabel, or the element's own name where kidLabel has none.
func orName(n *xnode) string {
	if l := kidLabel(n); l != "" {
		return l
	}
	return n.name
}

// attrChanges are the attributes of b that differ from a's, "Name x → y".
func attrChanges(a, b *xnode) []string {
	var out []string
	names := map[string]bool{}
	var order []string
	for _, x := range append(append([][2]string{}, a.attrs...), b.attrs...) {
		if !names[x[0]] {
			names[x[0]] = true
			order = append(order, x[0])
		}
	}
	for _, n := range order {
		va, oka := attrOf(a, n)
		vb, okb := attrOf(b, n)
		switch {
		case oka && okb && va != vb:
			out = append(out, fmt.Sprintf("%s %s → %s", n, va, vb))
		case oka && !okb:
			out = append(out, fmt.Sprintf("%s %s → (none)", n, va))
		case !oka && okb:
			out = append(out, fmt.Sprintf("%s (none) → %s", n, vb))
		}
	}
	return out
}

func attrOf(n *xnode, name string) (string, bool) {
	for _, a := range n.attrs {
		if a[0] == name {
			return a[1], true
		}
	}
	return "", false
}

// configTagChanges names the ConfigTag's members that differ, by their
// Decorated data, at most four, for after its label: " (ProgMode 2#0 →
// 2#1; ...)". Without Decorated data on both sides (or with nothing found
// there) it is "": the label alone says the ConfigTag differs.
func configTagChanges(a, b *xnode) string {
	ma, mb := decorated(a), decorated(b)
	if ma == nil || mb == nil {
		return ""
	}
	var diffs []string
	add := func(name, x, y string) { diffs = append(diffs, fmt.Sprintf("%s %s → %s", name, x, y)) }
	for _, k := range ma.order {
		if y, ok := mb.vals[k]; !ok {
			add(k, ma.vals[k], "(none)")
		} else if ma.vals[k] != y {
			add(k, ma.vals[k], y)
		}
	}
	for _, k := range mb.order {
		if _, ok := ma.vals[k]; !ok {
			add(k, "(none)", mb.vals[k])
		}
	}
	if len(diffs) == 0 {
		return ""
	}
	if len(diffs) > 4 {
		diffs = append(diffs[:4], fmt.Sprintf("and %d more", len(diffs)-4))
	}
	return " (" + strings.Join(diffs, "; ") + ")"
}

type members struct {
	order []string
	vals  map[string]string
}

// decorated flattens a ConfigTag's Decorated data into member → value.
func decorated(tag *xnode) *members {
	for _, d := range tag.kids {
		if d.name != "Data" || d.attr("Format") != "Decorated" {
			continue
		}
		m := &members{vals: map[string]string{}}
		var walk func(n *xnode, path string)
		walk = func(n *xnode, path string) {
			name := n.attr("Name")
			if n.name == "Element" {
				name = n.attr("Index")
			}
			p := path
			if name != "" {
				if p != "" && n.name != "Element" {
					p += "."
				}
				p += name
			}
			if v, ok := attrOf(n, "Value"); ok {
				if _, dup := m.vals[p]; !dup {
					m.order = append(m.order, p)
				}
				m.vals[p] = v
			}
			for _, k := range n.kids {
				walk(k, p)
			}
		}
		for _, k := range d.kids {
			for _, kk := range k.kids { // the Structure's members, not its type
				walk(kk, "")
			}
			if len(k.kids) == 0 {
				walk(k, "")
			}
		}
		return m
	}
	return nil
}
