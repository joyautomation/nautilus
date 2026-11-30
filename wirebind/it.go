//go:build !js

package wirebind

import (
	"fmt"
	"sort"
	"strconv"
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

// fenceWrite refuses write: on a to: member whose source is no IT-hardware
// driver: only a manifest write is named that way.
func (r *resolver) fenceWrite(w *wiring.Wiring, pos wiring.Pos, name, path, source string) {
	if src, ok := w.Sources[source]; ok {
		if typ, _ := r.driverType(src.Driver); !isITDriver(typ) {
			r.add(pos, "wiring %q: member %q: write: on a to: member names an IT-hardware manifest write (snmp, redfish); a %s command takes its address keys directly", name, path, typ)
		}
	}
}

// overrideWrite is fenceWrite for an instance's wire: override.
func (r *resolver) overrideWrite(in *wiring.Instance, w *wiring.Wiring, path, source string) {
	if src, ok := w.Sources[source]; ok {
		if typ, _ := r.driverType(src.Driver); !isITDriver(typ) {
			r.add(in.Pos, "instance %s: wire: %s: write: on a to: member names an IT-hardware manifest write (snmp, redfish); a %s command takes its address keys directly", in.Name, path, typ)
		}
	}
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
	r.add(pos, "wiring %q: member %q: both: on an IT-hardware source: its writes are commands with no peer-owned setpoint to read back, so use to: with write: (a manifest write) and readback:", wiringName, path)
}

// itInstance checks an instance with an IT-hardware source: a from: member
// outside the fill is refused (the fill brings the tag), a to: member is a
// command that names a manifest write (itTo), and the fill is checked
// against the manifest.
func (r *resolver) itInstance(in *wiring.Instance, out *Instance, w *wiring.Wiring) {
	r.itFill(in, out, w)
	claimed := map[string]string{} // write + value -> the member that has it
	for _, m := range out.Members {
		if m.InFill || m.Source == "" || (m.Kind != wiring.From && m.Kind != wiring.To && m.Kind != wiring.Both) {
			continue
		}
		src, ok := w.Sources[m.Source]
		if !ok {
			continue
		}
		t, _ := r.driverType(src.Driver)
		if !isITDriver(t) {
			continue
		}
		if m.Kind == wiring.To {
			r.itTo(in, out, m, t, src.Driver, claimed)
			continue
		}
		r.add(m.Pos, "instance %s: member %q is %s: on an IT-hardware source, outside the fill: this build brings an IT-hardware tag by the fill, one hw type; put the member inside the fill's type", in.Name, m.Path, m.Kind)
	}
}

// itTo checks a to: member on an IT-hardware source (#1458 slice 15b): a
// command that names one of the manifest's writes (write:), never widening
// what the manifest lets the project write. The write acts on the tag the
// instance fills; an action (kind: action, the default) is an event: member,
// a setting (kind: setting) a level one; value: picks what an action sends
// (a Redfish reset type, an SNMP command value), and one member has each
// write and value.
func (r *resolver) itTo(in *wiring.Instance, out *Instance, m Member, typ, driver string, claimed map[string]string) {
	bad := func(format string, a ...any) {
		r.add(m.Pos, "instance %s: member %q: "+format, append([]any{in.Name, m.Path}, a...)...)
	}
	if typ == "prometheus" {
		bad("to: on a Prometheus source: an exporter is read-only, it takes no commands")
		return
	}
	if out.Fill == nil || out.Fill.Source != m.Source {
		bad("to: on IT-hardware source %s, which the instance does not fill from: a command acts on the tag the fill reads, so name the fill's source", m.Source)
		return
	}
	name, _ := m.Write[""].(string)
	if len(m.Write) != 1 || name == "" {
		bad("a command on an IT-hardware source names one of the manifest's writes: (write: <name>), never an address of its own")
		return
	}
	var extra []string
	for k := range m.Addr {
		if k != "value" {
			extra = append(extra, k)
		}
	}
	if len(extra) > 0 {
		sort.Strings(extra)
		bad("%s: is no key of an IT-hardware command, which takes write: and value: only (the manifest's write holds the OID or the action target)", strings.Join(extra, ", "))
	}
	if r.env.ITWrites == nil {
		return
	}
	got, ok := r.env.ITWrites(driver)
	if !ok {
		return
	}
	writes, _ := got.(map[string]ITWrite)
	wr, found := writes[strings.ToLower(name)]
	if !found {
		if len(writes) == 0 {
			bad("write %s: the manifest of drivers: %s declares no writes: (writes are off until a person adds one, in a reviewed diff): add %s to its writes:, or nothing is sent", name, driver, name)
		} else {
			have := make([]string, 0, len(writes))
			for _, w := range writes {
				have = append(have, w.Name)
			}
			sort.Strings(have)
			bad("write %s is not in the writes: of the manifest of drivers: %s (it has %s): a member never adds a write, so add it to writes: or fix the name", name, driver, strings.Join(have, ", "))
		}
		return
	}
	if tag := fmt.Sprint(out.Fill.Keys["tag"]); !strings.EqualFold(wr.Tag, tag) {
		bad("write %s acts on tag %s, and the instance fills %s: a command acts on the instance's own tag", wr.Name, wr.Tag, tag)
		return
	}
	switch {
	case wr.Action && !m.Event:
		kind := "kind: action, the SNMP default"
		if wr.Redfish {
			kind = "a ComputerSystem.Reset"
		}
		bad("write %s is an action (%s): make the member a BOOL with event: true, pressed and released, so a takeover or a reopened gate never fires it again; a level the device holds (ifAdminStatus) is kind: setting in the manifest", wr.Name, kind)
		return
	case !wr.Action && m.Event:
		bad("write %s is a setting (kind: setting), a level the device holds: drop event:, so its value is sent on change", wr.Name)
		return
	}
	var val *int64
	if v, given := m.Addr["value"]; given {
		n, ok := itInt(v)
		if !ok {
			bad("value: %v is not an integer: it is what the write's scalar command tag would be set to", v)
			return
		}
		val = &n
	}
	if !wr.Action && val != nil {
		bad("value: on a setting: a setting sends the member's own value; value: picks what an action sends")
		return
	}
	if wr.Redfish {
		switch {
		case val != nil && wr.Value != 0 && *val != wr.Value:
			bad("value: %d, and write %s fixes value: %d in the manifest: give one", *val, wr.Name, wr.Value)
			return
		case val == nil && wr.Value == 0:
			bad("give value: the reset it sends (1 On, 2 GracefulShutdown, 3 ForceOff, 4 GracefulRestart), or fix value: on write %s in the manifest", wr.Name)
			return
		case val != nil && (*val < 1 || *val > 4):
			bad("value: %d: a reset is 1 On, 2 GracefulShutdown, 3 ForceOff or 4 GracefulRestart", *val)
			return
		case val == nil:
			val = &wr.Value
		}
	} else if val != nil && len(wr.Set) > 0 {
		if _, ok := wr.Set[strconv.FormatInt(*val, 10)]; !ok {
			bad("value: %d has no entry in write %s's set: (%s)", *val, wr.Name, wr.setKeys())
			return
		}
	}
	// What the member sends, for one member per (write, value): the wire
	// integer on SNMP, so value: 3 and a set: true: 3 are one.
	k := strings.ToLower(wr.Name)
	if !wr.Action {
		r.itSetting(m, wr, bad)
	} else if !wr.Redfish && val == nil {
		n, ok := wr.Set["true"]
		if !ok {
			if len(wr.Set) == 0 {
				bad("write %s has no set:, so a press has no integer to send: give value: (the integer it writes)", wr.Name)
			} else {
				bad("write %s's set: has no true: entry for the press to send: give value: (one of %s), or add true: to set:", wr.Name, wr.setKeys())
			}
			return
		}
		k += "=" + strconv.FormatInt(n, 10)
	} else if !wr.Redfish && len(wr.Set) > 0 {
		k += "=" + strconv.FormatInt(wr.Set[strconv.FormatInt(*val, 10)], 10)
	} else if val != nil {
		k += "=" + strconv.FormatInt(*val, 10)
	}
	if prev, dup := claimed[k]; dup {
		bad("member %s already sends write %s%s: one member per write and value", prev, wr.Name, sends(k))
		return
	}
	claimed[k] = m.Path
}

// sends says what a dedupe key sends.
func sends(k string) string {
	if i := strings.IndexByte(k, '='); i >= 0 {
		return " with value " + k[i+1:]
	}
	return ""
}

// itSetting checks a setting's member type against what the write sends:
// a BOOL needs set: true: and false: (SNMP has no boolean), an integer is
// written as itself or through set:.
func (r *resolver) itSetting(m Member, wr ITWrite, bad func(string, ...any)) {
	if m.Type == nil {
		return
	}
	k := m.Type.Kind
	if k != ir.TypeBool && k != ir.TypeInt {
		bad("is %s: a setting is a BOOL or an integer", m.Type)
		return
	}
	if wr.Target != ir.TypeVoid && k != wr.Target {
		bad("is %s, and write %s acts on a %s member of the tag: make the member a %s, which is what the driver writes", m.Type, wr.Name, wr.Target, wr.Target)
		return
	}
	if k == ir.TypeBool {
		_, t := wr.Set["true"]
		_, f := wr.Set["false"]
		if !t || !f {
			bad("is a BOOL, and write %s's set: does not name both true: and false: (SNMP has no boolean): add them, or make the member an integer", wr.Name)
		}
	}
}

func itInt(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int64:
		return n, true
	case uint64:
		return int64(n), true
	case float64:
		if n == float64(int64(n)) {
			return int64(n), true
		}
	case string:
		i, err := strconv.ParseInt(n, 10, 64)
		return i, err == nil
	}
	return 0, false
}

// ITWriteClaim is a manifest write a to: member takes over: the driver
// clones the write under the member's key, acting on the instance's tag.
type ITWriteClaim struct {
	Write string // the manifest write ("NODE1_PowerCmd")
	Key   string // the member's key ("Node1.Cmd.Restart")
	Tag   string // the instance's key, which the manifest tag is renamed to
	// Value is the member's value: (nil: none); the project falls back to
	// the manifest write's own.
	Value *int64
}

// ITWriteClaims are the writes the to: members take over on the
// IT-hardware driver typ whose drivers: entry owns says, sorted by key.
func (s *Set) ITWriteClaims(typ string, owns func(driver string) bool) []ITWriteClaim {
	if s == nil {
		return nil
	}
	var out []ITWriteClaim
	for _, in := range s.Instances {
		for _, c := range in.Conns {
			if c.DriverType != typ || !owns(c.Driver) || in.Fill == nil || in.Fill.Source != c.Source {
				continue
			}
			for _, m := range in.Members {
				name, _ := m.Write[""].(string)
				if m.Kind != wiring.To || m.Source != c.Source || name == "" {
					continue
				}
				cl := ITWriteClaim{Write: name, Key: in.Key(m), Tag: in.FillKey()}
				if v, ok := itInt(m.Addr["value"]); ok && m.Addr["value"] != nil {
					cl.Value = &v
				}
				out = append(out, cl)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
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

// ITWrite is what an IT-hardware manifest says about one of its writes:
// (Env.ITWrites), for a to: member that names it (#1458 slice 15b).
type ITWrite struct {
	// Name is the write's name as the manifest spells it, Tag the struct
	// tag it acts on.
	Name, Tag string
	// Action: kind: action, or no kind: (false: kind: setting).
	Action bool
	// Value is the fixed value a Redfish write gives its members (value:),
	// 0 for none; Redfish says the write is a ComputerSystem.Reset.
	Value   int64
	Redfish bool
	// Set is an SNMP write's set: map (command value -> wire integer).
	Set map[string]int64
	// Target is the kind of the hw member the write acts on (BOOL, INT):
	// a setting's member must have it, as the driver coerces to it.
	// TypeVoid when unknown.
	Target ir.TypeKind
}

// setKeys is a write's set: keys, sorted, for a message.
func (w ITWrite) setKeys() string {
	keys := make([]string, 0, len(w.Set))
	for k := range w.Set {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return strings.Join(keys, ", ")
}
