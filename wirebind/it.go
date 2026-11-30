package wirebind

import (
	"fmt"
	"sort"
	"strings"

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
// This file has no build tag: the browser runs no IT driver, so the
// manifests are unreadable there (Env.ITTag is nil) and a fill is not
// checked against them.

// ITTag is what a manifest says about one of its struct tags.
type ITTag struct {
	// Type is the hw type the tag is a value of ("SwitchPort").
	Type string
	// Source is the manifest source that polls it.
	Source string
}

// ITClaim says an instance takes a manifest tag over: the driver renames the
// tag to Key, so its deliveries arrive under the instance's name.
type ITClaim struct {
	Tag string // the manifest tag
	Key string // the instance's key
}

func isITDriver(t string) bool { return t == "snmp" || t == "redfish" || t == "prometheus" }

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
