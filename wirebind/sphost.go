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
// A member outside a fill, and both: inside one, are refused (resolver); the
// first arrives as a follow-up, the second with slice 14c.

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
