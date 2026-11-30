//go:build !js

package wirebind

import (
	"fmt"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/hw"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/wiring"
)

// IT-hardware sources of struct wiring (#1458 slice 15): snmp, redfish and
// prometheus. The driver's own manifest (from `naut snmp|redfish|prometheus
// import`) keeps every locator, an OID, a Redfish resource and path, a metric
// selector, and its sources keep the addresses and the credentials by name.
// A wiring source shares that drivers: entry, and a fill names one of the
// manifest's struct tags (tag:): the instance IS that tag, delivered whole
// under the instance's key as a value of the shared hw type its TYPE extends.
// The wiring never holds a locator, a host or a secret.
//
// The companion is the <id>__Online of the manifest source that polls the
// tag. The runtime rolls the instance's quality from it, so a dark agent
// reads Bad whatever the last poll said.
//
// The browser runs no IT driver: it_js.go refuses an IT source in one line,
// and none of this is linked there (the playground's size budget).

// ITClaim says an instance takes a manifest tag over: the driver renames the
// tag to Key, so its deliveries arrive under the instance's name.
type ITClaim struct {
	Tag string // the manifest tag
	Key string // the instance's key
}

// ITClaims are the tags the instances take over on the IT-hardware driver
// typ whose drivers: entry owns says (the entry's name, or its type when it
// is the one a source naming the type resolves to), by manifest tag.
func (s *Set) ITClaims(typ string, owns func(driver string) bool) []ITClaim {
	if s == nil {
		return nil
	}
	var out []ITClaim
	for _, in := range s.Instances {
		for _, c := range in.Conns {
			if c.DriverType == typ && owns(c.Driver) && c.Tag != "" && in.Fill != nil && in.Fill.Source == c.Source {
				out = append(out, ITClaim{Tag: c.Tag, Key: in.FillKey()})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Tag < out[j].Tag })
	return out
}

func (r *resolver) itTag(driver, tag string) (ITTag, bool) {
	if r.env.ITTag == nil {
		return ITTag{}, false
	}
	return r.env.ITTag(driver, tag)
}

// itFill checks an IT-hardware fill: it takes tag: and no other key, wraps
// nothing (the driver delivers a tag under its own name, which has no dot),
// and names a tag of the manifest whose hw type the instance's type extends.
func (r *resolver) itFill(in *wiring.Instance, out *Instance, w *wiring.Wiring) {
	f := out.Fill
	if f == nil {
		return
	}
	src, ok := w.Sources[f.Source]
	if !ok {
		return
	}
	if t, _ := r.driverType(src.Driver); !isITDriver(t) {
		return
	}
	var bad []string
	for k := range f.Keys {
		if k != "tag" {
			bad = append(bad, k)
		}
	}
	if len(bad) > 0 {
		sort.Strings(bad)
		r.add(f.Pos, "instance %s: fill: an IT-hardware fill takes tag: only, not %s: the manifest's source holds the address and the poll interval", in.Name, strings.Join(bad, ", "))
	}
	if f.Member != "" {
		r.add(f.Pos, "instance %s: fill: member: wraps the hw type in a member, and an IT-hardware driver delivers a tag under a name with no dot: extend the hw type instead (TYPE %s : STRUCT EXTENDS %s)", in.Name, out.Type, f.Base)
		return
	}
	tag := fmt.Sprint(f.Keys["tag"])
	if f.Keys["tag"] == nil || tag == "" {
		r.add(f.Pos, "instance %s: fill: give the manifest's struct tag it reads (tag:)", in.Name)
		return
	}
	if strings.Contains(tag, ".") {
		r.add(f.Pos, "instance %s: fill: tag %q names a member: a fill reads a whole struct tag of the manifest", in.Name, tag)
		return
	}
	t, found := r.itTag(src.Driver, tag)
	if r.env.ITTag == nil {
		return
	}
	if !found {
		r.add(f.Pos, "instance %s: fill: %q is no struct tag of the manifest of drivers: %s: import it (naut snmp|redfish|prometheus import) or fix the name", in.Name, tag, src.Driver)
		return
	}
	if !ir.SameName(t.Type, f.Base) {
		r.add(f.Pos, "instance %s: fill: tag %s is a %s in the manifest, and type %s extends %s: extend the hw type the tag has", in.Name, tag, t.Type, out.Type, f.Base)
	}
}

// itClaims refuses two instances that fill one manifest tag, which would
// fight over the tag's deliveries.
func (r *resolver) itClaims(ins []*Instance) {
	taken := map[string]string{}
	for _, in := range ins {
		for _, c := range in.Conns {
			if !isITDriver(c.DriverType) || c.Tag == "" || in.Fill == nil || in.Fill.Source != c.Source {
				continue
			}
			k := strings.ToLower(c.DriverType + "\x00" + c.Driver + "\x00" + c.Tag)
			if prev, dup := taken[k]; dup {
				r.add(in.Pos, "instance %s and instance %s both fill the manifest tag %s: a tag is one instance's, so fill each tag once", prev, in.Name, c.Tag)
				continue
			}
			taken[k] = in.Name
		}
	}
}

// itSource refuses a source's keys: the manifest's sources hold them.
func (r *resolver) itSource(w *wiring.Wiring, name string, src wiring.Source) {
	for _, k := range sortedKeys(src.Keys) {
		r.add(w.Pos, "wiring %q: source %q gives %s:, which an IT-hardware source does not take: it shares the drivers: %s entry and its manifest, whose sources hold the address and the credentials (by name), and each fill names its tag:", w.WiringName(), name, k, src.Driver)
	}
}

func (r *resolver) itBoth(pos wiring.Pos, wiringName, path string) {
	r.add(pos, "wiring %q: member %q: both: on an IT-hardware source: its writes are opt-in commands with no peer-owned setpoint to read back, so use to: with readback: (arrives in #1458 slice 15b)", wiringName, path)
}

// itInstance checks an instance with an IT-hardware source: members outside
// the fill are refused, and the fill is checked against the manifest.
func (r *resolver) itInstance(in *wiring.Instance, out *Instance, w *wiring.Wiring) {
	for _, m := range out.Members {
		if m.InFill || m.Source == "" || (m.Kind != wiring.From && m.Kind != wiring.To && m.Kind != wiring.Both) {
			continue
		}
		if src, ok := w.Sources[m.Source]; ok {
			if t, _ := r.driverType(src.Driver); isITDriver(t) {
				r.add(m.Pos, "instance %s: member %q is %s: on an IT-hardware source, outside the fill: this build brings an IT-hardware tag by the fill, one hw type (to: members arrive in #1458 slice 15b); put the member inside the fill's type", in.Name, m.Path, m.Kind)
			}
		}
	}
	r.itFill(in, out, w)
}

// itConn names the tag a connection reads and its companion.
func (r *resolver) itConn(c *Conn, src wiring.Source, out *Instance) {
	if out.Fill == nil || out.Fill.Source != c.Source {
		return
	}
	c.Tag = fmt.Sprint(out.Fill.Keys["tag"])
	if t, ok := r.itTag(src.Driver, c.Tag); ok {
		c.Companion = hw.OnlineTagName(t.Source)
	}
}
