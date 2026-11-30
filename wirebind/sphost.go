//go:build !js

package wirebind

import (
	"fmt"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/sparkplug/host"
	"github.com/joyautomation/nautilus/wiring"
)

// Sparkplug host sources of struct wiring (#1458 slice 14b). A source shares
// the broker connection of the drivers: entry it names; a fill reads one
// Template metric of an edge node (or of one of its devices) whole, under the
// fill's key, as a value of the TYPE the host's manifest declares for it. The
// fill takes node:, device: (optional) and metric:, and no other key. Its
// companion is the node's (or device's) online tag, which the host manifest
// declares. The binding asks the host for a quality per member
// (host.Binding.MemberQuality), since the edge words each member's.
//
// A both: member inside a fill (slice 14c) is commanded through a member
// binding of its own per leaf, write-only (the fill's read delivers it):
// NCMD for a node's metric, DCMD for a device's, a partial template carrying
// that one member. The binding is a Command (host.Binding.Command): the
// host sends each command the runtime hands it once, or not at all, and the
// runtime's in-flight hold (host.AcceptWithin) is the retry.
//
// A member outside a fill is refused (resolver); it arrives as a follow-up.

var sphostFillKeys = []string{"node", "device", "metric"}

// SparkplugManifest is what the Sparkplug host instances add to the
// sparkplug-host driver owns says their sources name: a binding per fill.
// have is that driver's own manifest (from `naut sparkplug import`), which
// holds the group's Template types and nodes: a fill's type must be one of
// the types, its node and device ones of the nodes.
func (s *Set) SparkplugManifest(owns func(driver string) bool, have host.Manifest) ([]host.Binding, []wiring.Problem) {
	if s == nil {
		return nil, nil
	}
	var out []host.Binding
	var probs []wiring.Problem
	add := func(pos wiring.Pos, format string, a ...any) {
		probs = append(probs, wiring.Problem{Pos: pos, Msg: fmt.Sprintf(format, a...)})
	}
	nodes := map[string]host.Node{}
	for _, n := range have.Nodes {
		nodes[n.EdgeNode] = n
	}
	// The host binds one metric to one tag: a fill over a metric the
	// imported manifest binds, or two instances over one, would fight.
	taken := map[string]string{}
	for _, b := range have.Tags {
		taken[hostMetricKey(b.Node, b.Device, b.Metric)] = "the imported tag " + b.Name
	}
	for _, in := range s.Instances {
		for _, c := range in.Conns {
			if c.DriverType != "sparkplug-host" || !owns(c.Driver) {
				continue
			}
			f := in.Fill
			if f == nil || f.Source != c.Source {
				continue
			}
			b, err := sphostFill(in, f, have, nodes)
			if err != nil {
				add(f.Pos, "instance %s: fill: %v", in.Name, err)
				continue
			}
			k := hostMetricKey(b.Node, b.Device, b.Metric)
			if prev, dup := taken[k]; dup {
				add(f.Pos, "instance %s: fill: the metric %s is already bound by %s: the host routes a metric to one tag, so fill each metric once (and leave a metric you fill out of the imported manifest's tags)", in.Name, hostMetricPath(b), prev)
				continue
			}
			taken[k] = "instance " + in.Name
			out = append(out, b)
			cmds, err := sphostCommands(in, f, b, have)
			if err != nil {
				add(f.Pos, "instance %s: %v", in.Name, err)
				continue
			}
			out = append(out, cmds...)
		}
	}
	return out, probs
}

func hostMetricKey(node, device, metric string) string {
	return node + "\x00" + device + "\x00" + metric
}

func hostMetricPath(b host.Binding) string {
	if b.Device != "" {
		return b.Node + "/" + b.Device + "/" + b.Metric
	}
	return b.Node + "/" + b.Metric
}

// HostCompanion is the online tag a Sparkplug host declares for an edge node,
// or for one of its devices, when its manifest does not name it.
func HostCompanion(node, device string) string {
	n := host.Node{EdgeNode: node}
	if device != "" {
		return n.DeviceOnlineTagName(host.Device{Device: device})
	}
	return n.OnlineTagName()
}

// sphostFill is a fill's binding: the Template metric, read whole.
func sphostFill(in *Instance, f *Fill, have host.Manifest, nodes map[string]host.Node) (host.Binding, error) {
	var bad []string
	for k := range f.Keys {
		if k != "node" && k != "device" && k != "metric" {
			bad = append(bad, k)
		}
	}
	if len(bad) > 0 {
		sort.Strings(bad)
		return host.Binding{}, fmt.Errorf("a Sparkplug host fill takes %s, not %s", strings.Join(sphostFillKeys, ", "), strings.Join(bad, ", "))
	}
	get := func(k string) string {
		if v, ok := f.Keys[k]; ok && v != nil {
			return fmt.Sprint(v)
		}
		return ""
	}
	node, device, metric := get("node"), get("device"), get("metric")
	if node == "" || metric == "" {
		return host.Binding{}, fmt.Errorf("give the edge node (node:) and the template instance's metric name (metric:); device: too for a device's metric")
	}
	n, ok := nodes[node]
	if !ok {
		return host.Binding{}, fmt.Errorf("node %q is no node of the driver's manifest: import it from the group (naut sparkplug import) so the host knows its births", node)
	}
	if device != "" {
		found := false
		for _, d := range n.Devices {
			if d.Device == device {
				found = true
			}
		}
		if !found {
			return host.Binding{}, fmt.Errorf("device %q is no device of node %q in the driver's manifest: re-import the group if the edge added it", device, node)
		}
	}
	have1 := n.OnlineTagName()
	if device != "" {
		for _, d := range n.Devices {
			if d.Device == device {
				have1 = n.DeviceOnlineTagName(d)
			}
		}
	}
	if want := HostCompanion(node, device); have1 != want {
		return host.Binding{}, fmt.Errorf("the manifest names the %s's online tag %s, but a fill's companion is %s (the tag the host declares by default): leave onlinetag: out of the manifest's node (or device) to take the default", map[bool]string{false: "node", true: "device"}[device != ""], have1, want)
	}
	var td *host.TypeDef
	for i := range have.Types {
		if ir.SameName(have.Types[i].Name, f.Base) || ir.SameName(host.Sanitize(have.Types[i].Name), f.Base) {
			td = &have.Types[i]
			break
		}
	}
	if td == nil {
		return host.Binding{}, fmt.Errorf("the type it fills, %s, is no Template of the driver's manifest: import it from the group (naut sparkplug import -wiring) so the host knows its members", f.Base)
	}
	return host.Binding{Name: in.FillKey(), Node: node, Device: device, Metric: metric, Type: td.Name, MemberQuality: true}, nil
}

// sphostCommands are a fill's command bindings: one per leaf of each both:
// member it brings, at the leaf's member path in the edge's template.
func sphostCommands(in *Instance, f *Fill, fill host.Binding, have host.Manifest) ([]host.Binding, error) {
	types := map[string]host.TypeDef{}
	for _, td := range have.Types {
		types[td.Name] = td
	}
	var out []host.Binding
	for _, m := range in.Members {
		if !m.InFill || m.Kind != wiring.Both {
			continue
		}
		rel := m.Path
		if f.Member != "" {
			rel = strings.TrimPrefix(strings.TrimPrefix(m.Path, f.Member), ".")
		}
		for _, lf := range leavesOf(rel, m.Type) {
			member, err := sphostMemberPath(types[fill.Type], types, lf)
			if err != nil {
				return out, fmt.Errorf("both: member %s: %v", m.Path, err)
			}
			full := lf
			if f.Member != "" {
				full = joinPath(f.Member, lf)
			}
			out = append(out, host.Binding{Name: in.Name + "." + full, Node: fill.Node, Device: fill.Device, Metric: fill.Metric,
				Member: member, Type: fill.Type, Writable: true, Command: true})
		}
	}
	return out, nil
}

// sphostMemberPath walks rel (a leaf's path below the fill's template, as
// the TYPE spells it) through the manifest's types to the edge's own member
// names, joined by host.MemberSep.
func sphostMemberPath(td host.TypeDef, types map[string]host.TypeDef, rel string) (string, error) {
	var path []string
	cur := td
	segs := ir.PathSegments(rel)
	for i, seg := range segs {
		if strings.HasPrefix(seg, "[") {
			return "", fmt.Errorf("%s: an index where the template %s has a member", rel, cur.Name)
		}
		var field *host.FieldDef
		for j := range cur.Fields {
			if ir.SameName(cur.Fields[j].Name, seg) || ir.SameName(host.Sanitize(cur.Fields[j].Name), seg) {
				field = &cur.Fields[j]
				break
			}
		}
		if field == nil {
			return "", fmt.Errorf("%s: the template %s has no member %s (re-import it if the edge changed)", rel, cur.Name, seg)
		}
		path = append(path, field.Name)
		if field.ArrayLen > 0 {
			return "", fmt.Errorf("%s is an array, and a Sparkplug host writes no array member: leave it from: (the fill reads it), and make the members around it both: one by one", strings.Join(path, host.MemberSep))
		}
		if i+1 < len(segs) {
			sub, isTemplate := types[field.Type]
			if !isTemplate {
				return "", fmt.Errorf("%s: %s is a %s, which has no members", rel, field.Name, field.Type)
			}
			cur = sub
		}
	}
	if len(path) == 0 {
		return "", fmt.Errorf("an empty path")
	}
	return strings.Join(path, host.MemberSep), nil
}
