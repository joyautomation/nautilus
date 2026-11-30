package main

import (
	"fmt"
	"io"
	"sort"

	"github.com/joyautomation/nautilus/wiring"
	"gopkg.in/yaml.v3"
)

// What a devices: row means as struct wiring, printed as the YAML a user could
// paste into nautilus.yaml (or a wiring-files: file) to leave the profile
// (docs/design/one-struct-model.md §12). The wiring package only decodes, and
// the encoder stays out of the playground's wasm, so the YAML is built here.

// renderWiring writes f as `wirings:` and `instances:`.
func renderWiring(w io.Writer, f *wiring.File) error {
	doc := mapNode()
	var ws, is []*yaml.Node
	for i := range f.Wirings {
		ws = append(ws, wiringNode(&f.Wirings[i]))
	}
	for i := range f.Instances {
		is = append(is, instanceNode(&f.Instances[i]))
	}
	doc.add("wirings", seqNode(ws))
	doc.add("instances", seqNode(is))
	enc := yaml.NewEncoder(w)
	enc.SetIndent(2)
	if err := enc.Encode(&doc.Node); err != nil {
		return err
	}
	return enc.Close()
}

// omap is a YAML mapping built in the order its keys are added.
type omap struct{ yaml.Node }

func mapNode() *omap { return &omap{yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}} }

func (m *omap) add(key string, v *yaml.Node) {
	m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, v)
}

func (m *omap) node() *yaml.Node { return &m.Node }

func (m *omap) addValue(key string, v any) { m.add(key, scalar(v)) }

func scalar(v any) *yaml.Node {
	var n yaml.Node
	if err := n.Encode(v); err != nil {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: fmt.Sprint(v)}
	}
	return &n
}

func seqNode(items []*yaml.Node) *yaml.Node {
	return &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: items}
}

// addrOrder is the order a member's driver keys are written in, the rest
// following by name.
var addrOrder = []string{"table", "address", "format", "scale", "offset", "node", "namespace", "type", "by-index", "scan-class", "rewrite"}

func orderedKeys(m map[string]any, first []string) []string {
	var out []string
	done := map[string]bool{}
	for _, k := range first {
		if _, ok := m[k]; ok {
			out = append(out, k)
			done[k] = true
		}
	}
	var rest []string
	for k := range m {
		if !done[k] {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	return append(out, rest...)
}

func wiringNode(w *wiring.Wiring) *yaml.Node {
	n := mapNode()
	n.addValue("name", w.Name)
	n.addValue("type", w.Type)
	if w.Version != "" {
		n.addValue("version", w.Version)
	}
	if len(w.Params) > 0 {
		ps := mapNode()
		for _, k := range sortedMapKeys(w.Params) {
			p := w.Params[k]
			if p.Publish == nil {
				ps.addValue(k, p.Default)
				continue
			}
			pm := mapNode()
			pm.addValue("default", p.Default)
			pm.addValue("publish", *p.Publish)
			ps.add(k, pm.node())
		}
		n.add("params", ps.node())
	}
	if len(w.Sources) > 0 {
		ss := mapNode()
		for _, k := range sortedMapKeys(w.Sources) {
			s := w.Sources[k]
			sm := mapNode()
			sm.addValue("driver", s.Driver)
			for _, kk := range orderedKeys(s.Keys, []string{"endpoint", "unit-id", "word-order", "byte-order"}) {
				sm.addValue(kk, s.Keys[kk])
			}
			ss.add(k, flow(sm.node()))
		}
		n.add("sources", ss.node())
	}
	ms := mapNode()
	for _, k := range sortedMapKeys(w.Members) {
		ms.add(k, flow(memberNode(w.Members[k])))
	}
	n.add("members", ms.node())
	if len(w.Alarms) > 0 {
		var as []*yaml.Node
		for _, a := range w.Alarms {
			am := mapNode()
			am.addValue("member", a.Member)
			for _, kv := range [][2]string{{"name", a.Name}, {"priority", a.Priority}, {"on-delay", a.OnDelay}, {"class", a.Class}, {"notes", a.Notes}} {
				if kv[1] != "" {
					am.addValue(kv[0], kv[1])
				}
			}
			as = append(as, flow(am.node()))
		}
		n.add("alarms", seqNode(as))
	}
	return n.node()
}

// flow marks a small mapping to be written on one line, as the design's
// examples are.
func flow(n *yaml.Node) *yaml.Node {
	n.Style = yaml.FlowStyle
	return n
}

func memberNode(m wiring.Member) *yaml.Node {
	n := mapNode()
	switch m.Kind {
	case wiring.From, wiring.To, wiring.Both:
		n.addValue(string(m.Kind), m.Source)
	case wiring.Memory:
		n.addValue("memory", m.MemoryMode)
	case wiring.Expr:
		n.addValue("expr", m.Expr)
	}
	for _, k := range orderedKeys(m.Addr, addrOrder) {
		n.addValue(k, m.Addr[k])
	}
	if m.Readback != "" {
		n.addValue("readback", m.Readback)
	}
	if m.Event {
		n.addValue("event", true)
	}
	if m.Unit != "" {
		n.addValue("unit", m.Unit)
	}
	if m.Desc != "" {
		n.addValue("desc", m.Desc)
	}
	return n.node()
}

func instanceNode(in *wiring.Instance) *yaml.Node {
	n := mapNode()
	n.addValue("name", in.Name)
	n.addValue("type", in.Type)
	if in.Wiring != "" {
		n.addValue("wiring", in.Wiring)
	}
	if in.Desc != "" {
		n.addValue("desc", in.Desc)
	}
	if len(in.Params) > 0 {
		ps := mapNode()
		for _, k := range sortedMapKeys(in.Params) {
			ps.addValue(k, in.Params[k])
		}
		n.add("params", flow(ps.node()))
	}
	if o := in.OfflineAlarm; o != nil {
		switch {
		case o.Off:
			n.addValue("offline-alarm", false)
		case o.All != nil:
			om := mapNode()
			if o.All.Priority != "" {
				om.addValue("priority", o.All.Priority)
			}
			if o.All.OnDelay != "" {
				om.addValue("on-delay", o.All.OnDelay)
			}
			n.add("offline-alarm", flow(om.node()))
		}
	}
	return n.node()
}

func sortedMapKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
