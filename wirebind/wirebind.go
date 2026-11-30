// Package wirebind turns checked struct wiring into what the drivers and the
// runtime run (docs/design/one-struct-model.md, #1458): each instance with
// its params substituted, its per-instance overrides applied and each
// member's kind, and, for each driver, the manifest its own file would
// decode to (modbus.go). The drivers never learn of it: a Modbus instance is
// a source and a binding per member, named by the member's full path
// ("P101.Speed", "P101.Cmd.Start"), which is the key the runtime delivers
// and pushes under.
//
// The manifest composes it (internal/project): it hands Resolve the files
// wiring.Check has passed and the project's TYPEs, and builds the instance
// tags itself, since this package never reaches the runtime.
//
// What it binds grows slice by slice (§18). Slice 5 binds Modbus: from: and
// to: members, memory members, read-backs and event: commands, an instance
// reading one connection of its own. Slice 9a-1 adds the OPC UA client
// (opcua.go): a source with its own endpoint is a connection (and a driver)
// of the instance's own, one without shares the drivers: entry it names. The
// rest is refused here, naming the slice it arrives with, never run
// half-way. Slice 9a-2: an instance may read several connections, of any
// of those drivers, each with its own companion; the manifest declares
// their AND as <Instance>__Online, which the runtime computes. Slice 12
// adds EtherNet/IP (eip.go): a source shares the controller connection of
// the drivers: entry it names, a fill: fills the type whole from one tag
// (wrapped in a member, or extended: STRUCT EXTENDS), and both: members are
// bound, read each poll and written under the runtime's in-flight hold.
package wirebind

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/wiring"
)

// Set is a project's instances, resolved.
type Set struct {
	Instances []*Instance
	// Types is what each wired type tells a Sparkplug host, keyed by
	// ir.NameKey of the type's name as the project declares it: one entry
	// per type that has an instance, whatever its wirings (design §11.1).
	Types map[string]*TypeInfo
}

// TypeInfo is the part of a type's wirings a Sparkplug Template definition
// carries.
type TypeInfo struct {
	// Version is the explicit version a wiring gave the type; "" leaves it
	// to the content hash. The check refuses two different ones.
	Version string
	// Params are the type's published params, the union over its wirings,
	// by name.
	Params []ParamInfo
}

// ParamInfo is one published param of a type.
type ParamInfo struct {
	Name string
	// Default is the value every wiring that declares the param agrees on;
	// nil when none has a default, or they differ.
	Default any
}

// Instance is one instance, ready to run.
type Instance struct {
	Name   string
	Type   string // the TYPE, as the project declares it
	Wiring string // the wiring it uses
	Desc   string
	Pos    wiring.Pos
	// Members are the wiring's entries, in path order, each with the
	// instance's overrides applied. A member no entry names is memory.
	Members []Member
	// Conns are the connections the instance reads and writes, one per
	// source its members use.
	Conns []Conn
	// Implicit are the member paths no entry names: retained memory
	// (design §1), which naut check lists.
	Implicit []string
	// Set is the instance's set: (design §4, §7), by member path as the
	// TYPE spells it ("SpeedSP", "Limits.Hi"): the initial values of memory
	// members, over the TYPE's. A path names a leaf, or a struct or array
	// whose every leaf is memory (an array as a list).
	Set map[string]any
	// Alarms are the wiring's alarms on this instance, its alarms: tuning
	// applied (alarms.go); AlarmsOff the members whose alarm it turned off.
	Alarms    []Alarm
	AlarmsOff []string
	// Fill is the type's fill (design §8), nil for none.
	Fill *Fill
	// Params are the instance's param values: its own over the wiring's
	// defaults, without the built-in name and desc. A host sees the ones
	// its type publishes (Set.Types).
	Params map[string]any
}

// Fill is an instance's fill: one tag of a peer fills the members its type
// has from the peer.
type Fill struct {
	// Source is the wiring's source the fill reads (Conn.Source).
	Source string
	// Member is the wrapped member's path, as the TYPE spells it; "" for an
	// extended type, whose first members are the peer's.
	Member string
	// Base is the peer's TYPE (the wrapped member's type, or the base the
	// type extends), as the project declares it; Count is how many of the
	// type's first members it gives (extend only).
	Base  string
	Count int
	// Keys are the fill's own keys (tag:), params substituted.
	Keys map[string]any
	Pos  wiring.Pos
}

// Key is the delivery key of the fill: the instance's name for an extended
// type, the wrapped member's path for a wrap.
func (in *Instance) FillKey() string {
	if in.Fill == nil || in.Fill.Member == "" {
		return in.Name
	}
	return in.Name + "." + in.Fill.Member
}

// FromRow says the instance is a devices: row, produced as wiring by
// device-commands: members (devbind.Set.Wiring), not written by hand.
func (in *Instance) FromRow() bool { return strings.HasPrefix(in.Pos.File, "devices: ") }

// Wired says whether any member is filled or sent by a driver (from:, to:,
// both:) or computed (expr:): what a vendor writer cannot carry yet.
func (in *Instance) Wired() bool {
	for _, m := range in.Members {
		if m.Kind != wiring.Memory {
			return true
		}
	}
	return false
}

// Retained lists the member paths that are retained memory: the implicit
// ones and those written memory: retained.
func (in *Instance) Retained() []string {
	out := append([]string(nil), in.Implicit...)
	for _, m := range in.Members {
		if m.Kind == wiring.Memory && m.MemoryMode == wiring.Retained {
			out = append(out, m.Path)
		}
	}
	sort.Strings(out)
	return out
}

// Member is one wiring entry of one instance.
type Member struct {
	// Path is the member's path as the TYPE spells it ("Cmd.Start").
	Path       string
	Kind       wiring.Kind
	MemoryMode string
	// Readback is the read-back's path, as the TYPE spells it.
	Readback string
	Event    bool
	Unit     string
	Desc     string
	// Source names the connection (Conn.Source) of a from:, to: or both:.
	Source string
	// Addr are the driver's own keys, params substituted.
	Addr map[string]any
	// Expr is an expr: member's expression, params substituted (§6). The
	// project checks it (internal/project wiring_expr.go).
	Expr string
	// Read and Write are a both: member's own read and write address keys
	// (wiring.Member.Read), params substituted; nil when not given.
	Read, Write map[string]any
	// InFill: the member is one the fill brings from the peer (the fill
	// made its entry, or the wiring names a member inside the fill to make
	// it both:). Its address is the fill's tag and its member path.
	InFill bool
	// Type is the member's type in the TYPE.
	Type *ir.Type
	Pos  wiring.Pos
}

// InstancesList is the set's instances; none for a nil set.
func (s *Set) InstancesList() []*Instance {
	if s == nil {
		return nil
	}
	return s.Instances
}

// Key is the member's delivery and push key: its full path, the spelling
// the runtime uses ("P101.Cmd.Start", "P101.Levels[1]").
func (in *Instance) Key(m Member) string {
	if strings.HasPrefix(m.Path, "[") {
		return in.Name + m.Path
	}
	return in.Name + "." + m.Path
}

// Conn is one connection an instance uses.
type Conn struct {
	// Source is the wiring's source name.
	Source string
	// Driver is the source's driver: as written (a drivers: entry or a
	// type), DriverType what it resolved to.
	Driver     string
	DriverType string
	// ID names the connection: the instance's name when it is the
	// instance's only one, so its companions are <Instance>__Online (and
	// __Outages on Modbus), as a devices: row's are. A shared connection
	// has none: its companion is its driver's own (Shared).
	ID string
	// Shared is an OPC UA source with no endpoint of its own, or an
	// EtherNet/IP source (slice 12): it binds into the one session or
	// controller connection of the drivers: entry it names, shared by every
	// instance on it, whose companion is that driver's <name>__Online.
	Shared bool
	// Node and Device are the edge node and device a Sparkplug host fill
	// reads (its node: and device: keys), whose online companion is the
	// instance's: "" for any other source.
	Node, Device string
	// Tag is the IT-hardware manifest tag a fill reads (its tag: key), and
	// Companion the <source>__Online of the driver source that polls it
	// ("" when the manifests could not be read).
	Tag, Companion string
	// Offline tunes the connection's comms-loss alarm: the instance's
	// offline-alarm: for one it owns, the source's for a shared one. nil is
	// the default; Off turns it off.
	Offline *wiring.Tuning
	// Keys are the source's keys, params substituted.
	Keys map[string]any
	Pos  wiring.Pos
}

// PortMaster is the master instance an IO-Link port device's connection
// rides (an iolink-port source, wiring.IOLinkPort): the port's values arrive
// through the master's session, and its companion is the master's.
func (c Conn) PortMaster() (string, bool) {
	if c.DriverType != wiring.IOLinkPort {
		return "", false
	}
	m, _ := c.Keys["master"].(string)
	return m, m != ""
}

// Online is the connection's companion that says the device answers.
func (c Conn) Online() string { return c.ID + "__Online" }

// Outages is a Modbus connection's companion that counts its outages.
func (c Conn) Outages() string { return c.ID + "__Outages" }

// Env is what Resolve learns from the manifest.
type Env struct {
	// Types is the project's TYPE table (st.Types), keyed by spelling.
	Types map[string]*ir.Type
	// Driver resolves a source's driver: to its driver type.
	Driver func(name string) (typ string, ok bool)
	// ITTag finds a struct tag in the manifest of an IT-hardware driver
	// (snmp, redfish, prometheus) a source names: the hw type it has and the
	// source of the driver's own it polls through, whose <id>__Online is the
	// instance's companion. nil where the project cannot read the manifests
	// (the browser); a fill is then not checked against them.
	ITTag func(driver, tag string) (ITTag, bool)
	// ITWrites lists the writes: of the manifest of the IT-hardware driver
	// a source names, by lower-case name; ok is false where the manifest
	// cannot be read (a member's write: is then not checked against it).
	ITWrites func(driver string) (writes map[string]ITWrite, ok bool)
}

// Resolve builds the set from files that wiring.Check has passed (with the
// project's types). It refuses what this build does not run yet, naming the
// slice of §18 that brings it, and every problem is reported at once.
func Resolve(files []*wiring.File, env Env) (*Set, []wiring.Problem) {
	r := resolver{env: env, wirings: map[string]*wiring.Wiring{}, byType: map[string][]*wiring.Wiring{}}
	for _, f := range files {
		for i := range f.Wirings {
			w := &f.Wirings[i]
			r.wirings[ir.NameKey(w.WiringName())] = w
			r.byType[ir.NameKey(w.Type)] = append(r.byType[ir.NameKey(w.Type)], w)
		}
	}
	for _, f := range files {
		for i := range f.Wirings {
			r.fence(&f.Wirings[i])
		}
	}
	set := &Set{}
	for _, f := range files {
		for i := range f.Instances {
			if in := r.instance(&f.Instances[i]); in != nil {
				set.Instances = append(set.Instances, in)
			}
		}
	}
	r.itClaims(set.Instances)
	set.Types = r.typeInfos(set.Instances)
	return set, r.out
}

type resolver struct {
	env     Env
	wirings map[string]*wiring.Wiring
	byType  map[string][]*wiring.Wiring
	out     []wiring.Problem
}

func (r *resolver) add(pos wiring.Pos, format string, a ...any) {
	r.out = append(r.out, wiring.Problem{Pos: pos, Msg: fmt.Sprintf(format, a...)})
}

// fence refuses a wiring's parts that a later slice runs.
func (r *resolver) fence(w *wiring.Wiring) {
	name := w.WiringName()
	if w.Fill != nil {
		if src, ok := w.Sources[w.Fill.From]; ok {
			if typ, _ := r.driverType(src.Driver); typ != "eip" && typ != "sparkplug-host" && !isITDriver(typ) {
				r.add(w.Pos, "wiring %q: fill: from %q, a %s driver: this build fills a type from EtherNet/IP, a Sparkplug host or an IT-hardware driver only", name, w.Fill.From, typ)
			}
		}
	}
	for _, s := range sortedKeys(w.Sources) {
		src := w.Sources[s]
		typ, _ := r.driverType(src.Driver)
		if isITDriver(typ) {
			r.itSource(w, s, src)
		} else if typ != "modbus" && typ != "opcua-client" && typ != "eip" && typ != "sparkplug-host" && typ != wiring.IOLinkPort {
			r.add(w.Pos, "wiring %q: source %q uses the %s driver: this build runs struct wiring on Modbus, OPC UA, EtherNet/IP, the Sparkplug host and the IT-hardware drivers only (#1458 slices 5, 9, 12, 14 and 15); %s", name, s, typ, laterSlice(typ))
		}
		if typ == "sparkplug-host" {
			for _, k := range sortedKeys(src.Keys) {
				r.add(w.Pos, "wiring %q: source %q gives %s:, which a Sparkplug host source does not take: the source shares the broker connection of drivers: %s, and each fill names its node:, device: and metric:", name, s, k, src.Driver)
			}
		}
		if typ == "eip" {
			for _, k := range []string{"host", "endpoint"} {
				if _, own := src.Keys[k]; own {
					r.add(w.Pos, "wiring %q: source %q gives %s:, a controller of each instance's own, which this build does not run yet (a follow-up of #1458 slice 12): leave it out, so the source shares the controller connection of drivers: %s", name, s, k, src.Driver)
				}
			}
		}
		if src.OfflineAlarm != nil && !sharedSource(typ, src) {
			r.add(w.Pos, "wiring %q: source %q: offline-alarm: on a source tunes a shared OPC UA session (a source with no endpoint of its own); this source is a connection each instance owns, so tune its comms-loss alarm on the instance (offline-alarm: on the instance)", name, s)
		}
	}
	for _, p := range sortedKeys(w.Members) {
		m := w.Members[p]
		pos := wiring.Pos{File: w.Pos.File, Line: m.Line}
		if m.Line == 0 {
			pos = w.Pos
		}
		if m.Kind == wiring.To && m.Write != nil {
			if src, ok := w.Sources[m.Source]; ok {
				if typ, _ := r.driverType(src.Driver); !isITDriver(typ) {
					r.add(pos, "wiring %q: member %q: write: on a to: member names an IT-hardware manifest write (snmp, redfish); a %s command takes its address keys directly", name, p, typ)
				}
			}
		}
		if m.Kind != wiring.Both {
			continue
		}
		if src, ok := w.Sources[m.Source]; ok {
			// EtherNet/IP binds both:, and a Sparkplug host inside its fill
			// (a member outside the fill is refused when the instance
			// resolves).
			if typ, _ := r.driverType(src.Driver); isITDriver(typ) {
				r.itBoth(pos, name, p)
			} else if typ != "eip" && typ != "sparkplug-host" {
				r.add(pos, "wiring %q: member %q: both: on a %s source arrives in a follow-up of #1458 slice 12 (Modbus once its event-command work lands, then the OPC UA client); this build binds both: on EtherNet/IP. Until then use to: with readback:", name, p, typ)
			}
		}
	}
}

// laterSlice says when a driver type's wiring arrives.
func laterSlice(typ string) string {
	switch typ {
	}
	return "other drivers arrive in later slices"
}

func (r *resolver) driverType(drv string) (string, bool) {
	if r.env.Driver != nil {
		if t, ok := r.env.Driver(drv); ok {
			return t, true
		}
	}
	t := strings.ToLower(drv)
	return t, wiring.IsDriverType(t)
}

// pick is the wiring an instance uses (wiring.Check has resolved it once).
func (r *resolver) pick(in *wiring.Instance) *wiring.Wiring {
	if in.Wiring != "" {
		return r.wirings[ir.NameKey(in.Wiring)]
	}
	group := r.byType[ir.NameKey(in.Type)]
	if len(group) == 1 {
		return group[0]
	}
	return r.wirings[ir.NameKey(in.Type)]
}

func (r *resolver) instance(in *wiring.Instance) *Instance {
	w := r.pick(in)
	if w == nil {
		r.add(in.Pos, "instance %s: no wiring for type %s", in.Name, in.Type)
		return nil
	}
	typ, typName, ok := ir.Lookup(r.env.Types, in.Type)
	if !ok || typ == nil || typ.Kind != ir.TypeStruct || typ.Struct == nil {
		r.add(in.Pos, "instance %s: type %s is not a STRUCT the project declares: an instance is a struct whose members are wired", in.Name, in.Type)
		return nil
	}
	out := &Instance{Name: in.Name, Type: typName, Wiring: w.WiringName(), Desc: in.Desc, Pos: in.Pos}
	vals := r.params(in, w)
	out.Params = map[string]any{}
	for k := range w.Params {
		if v, ok := vals[k]; ok {
			out.Params[k] = v
		}
	}
	subst := func(v any) any { return substitute(v, vals) }

	used := map[string]bool{}
	seen := map[string]string{} // canonical path -> the entry that named it
	for _, p := range sortedKeys(w.Members) {
		e := w.Members[p]
		pos := wiring.Pos{File: w.Pos.File, Line: e.Line}
		if e.Line == 0 {
			pos = w.Pos
		}
		if o, ok := in.Wire[p]; ok {
			if o.Readback != "" || o.Unit != "" || o.Desc != "" {
				r.add(in.Pos, "instance %s: wire: %s may change an address or a source only; readback:, unit: and desc: are the wiring's", in.Name, p)
			}
			if o.Source != "" {
				e.Source = o.Source
			}
			if o.Read != nil {
				e.Read = o.Read
			}
			if o.Write != nil {
				e.Write = o.Write
			}
			if (o.Write != nil || o.Source != "") && e.Kind == wiring.To && e.Write != nil {
				// fence saw the wiring's own members; an override can bring
				// write: (or move one) onto a driver that would ignore it.
				if src, ok := w.Sources[e.Source]; ok {
					if typ, _ := r.driverType(src.Driver); !isITDriver(typ) {
						r.add(in.Pos, "instance %s: wire: %s: write: on a to: member names an IT-hardware manifest write (snmp, redfish); a %s command takes its address keys directly", in.Name, p, typ)
					}
				}
			}
			addr := map[string]any{}
			for k, v := range e.Addr {
				addr[k] = v
			}
			for k, v := range o.Addr {
				addr[k] = v
			}
			e.Addr = addr
			pos = in.Pos
		}
		path, mt, err := canonical(typ, p)
		if err != nil {
			r.add(pos, "instance %s: member %q: %v", in.Name, p, err)
			continue
		}
		if prev, dup := seen[path]; dup {
			// Two entries for one member ("Levels[01]" and "Levels[1]"):
			// one kind would win and the other's binding go nowhere.
			r.add(pos, "wiring %q: members %q and %q are one member, %s: a member has one entry", w.WiringName(), prev, p, path)
			continue
		}
		seen[path] = p
		m := Member{Path: path, Kind: e.Kind, MemoryMode: e.MemoryMode, Event: e.Event, Unit: e.Unit, Desc: e.Desc, Source: e.Source, Type: mt, Pos: pos}
		if e.Event && mt.Kind != ir.TypeBool {
			// A trigger's rest is FALSE: what a driver may still send after
			// an outage (its release). A number has no value that is always
			// safe to send late (0 may be an action of its own, and an
			// offset moves it on the wire).
			r.add(pos, "instance %s: member %q is %s and event: true: an event command is a BOOL (a start, a reset), whose release FALSE is safe to send late; make the member BOOL, or drop event: to make it a level command", in.Name, p, mt)
		}
		if e.Readback != "" {
			if rb, _, err := canonical(typ, e.Readback); err == nil {
				m.Readback = rb
			} else {
				r.add(pos, "instance %s: member %q: readback %q: %v", in.Name, p, e.Readback, err)
			}
		}
		if s, ok := subst(e.Expr).(string); ok {
			m.Expr = s
		}
		if s, ok := subst(e.Unit).(string); ok {
			m.Unit = s
		}
		if s, ok := subst(e.Desc).(string); ok {
			m.Desc = s
		}
		if len(e.Addr) > 0 {
			m.Addr = map[string]any{}
			for k, v := range e.Addr {
				m.Addr[k] = subst(v)
			}
		}
		for _, rw := range []struct {
			from map[string]any
			to   *map[string]any
		}{{e.Read, &m.Read}, {e.Write, &m.Write}} {
			if rw.from == nil {
				continue
			}
			*rw.to = map[string]any{}
			for k, v := range rw.from {
				(*rw.to)[k] = subst(v)
			}
		}
		if e.Kind == wiring.From || e.Kind == wiring.To || e.Kind == wiring.Both {
			used[e.Source] = true
		}
		out.Members = append(out.Members, m)
	}

	if w.Fill != nil {
		r.fill(w, typ, out, subst, used)
	}
	for _, m := range out.Members {
		if m.InFill || m.Source == "" || (m.Kind != wiring.From && m.Kind != wiring.To && m.Kind != wiring.Both) {
			continue
		}
		if src, ok := w.Sources[m.Source]; ok {
			if t, _ := r.driverType(src.Driver); t == "sparkplug-host" {
				r.add(m.Pos, "instance %s: member %q is %s: on a Sparkplug host source, outside the fill: this build brings a Sparkplug host's values by the fill, one template (a follow-up of #1458 slice 14 gives a single metric its own member); put the member inside the fill's type", in.Name, m.Path, m.Kind)
			}
		}
	}
	r.itInstance(in, out, w)
	out.Implicit = implicitMemory(out.Members, typ)
	out.Set = r.set(in, typ, out.Members)

	var srcs []string
	for s := range used {
		srcs = append(srcs, s)
	}
	sort.Strings(srcs)
	for _, s := range srcs {
		src := w.Sources[s]
		typ, _ := r.driverType(src.Driver)
		c := Conn{Source: s, Driver: src.Driver, DriverType: typ, ID: in.Name, Keys: map[string]any{}, Pos: in.Pos}
		if len(srcs) > 1 {
			c.ID = in.Name + "_" + s
		}
		for k, v := range src.Keys {
			c.Keys[k] = subst(v)
		}
		if sharedSource(typ, src) {
			c.Shared, c.ID = true, ""
			c.Offline = src.OfflineAlarm
		}
		if isITDriver(typ) {
			r.itConn(&c, src, out)
		}
		if typ == "sparkplug-host" && out.Fill != nil && out.Fill.Source == s {
			c.Node, c.Device = fmt.Sprint(out.Fill.Keys["node"]), ""
			if d, ok := out.Fill.Keys["device"]; ok {
				c.Device = fmt.Sprint(d)
			}
		}
		out.Conns = append(out.Conns, c)
	}
	r.offline(in, w, out)
	r.alarms(in, w, typ, vals, out)
	return out
}

// set resolves an instance's set: to member paths as the TYPE spells them,
// each with its value. A nested mapping is a struct's members; a path may
// also be written whole ("Limits.Hi"). wiring.Check has refused a path the
// type does not have and one whose own kind is not memory; this refuses a
// path holding a member of another kind (an array set whole whose element
// is wired) and two spellings of one member.
func (r *resolver) set(in *wiring.Instance, typ *ir.Type, members []Member) map[string]any {
	if len(in.Set) == 0 {
		return nil
	}
	out := map[string]any{}
	spelled := map[string]string{}
	var walk func(prefix string, m map[string]any)
	walk = func(prefix string, m map[string]any) {
		for _, k := range sortedKeys(m) {
			p := k
			if prefix != "" {
				p = prefix + "." + k
			}
			if sub, ok := m[k].(map[string]any); ok {
				walk(p, sub)
				continue
			}
			path, _, err := canonical(typ, p)
			if err != nil {
				r.add(in.Pos, "instance %s: set: %s: %v", in.Name, p, err)
				continue
			}
			if prev, dup := spelled[path]; dup {
				r.add(in.Pos, "instance %s: set: %s and %s are one member, %s: give it once", in.Name, prev, p, path)
				continue
			}
			spelled[path] = p
			bad := false
			for _, mem := range members {
				if mem.Kind != wiring.Memory && (mem.Path == path || strings.HasPrefix(mem.Path, path+".") || strings.HasPrefix(mem.Path, path+"[")) {
					r.add(in.Pos, "instance %s: set: %s holds %s, which is %s, not memory: set: gives an initial value to memory members only; set the memory members one by one", in.Name, p, mem.Path, mem.Kind)
					bad = true
					break
				}
			}
			if bad {
				continue
			}
			// The value must fit the member, as an operator's write must:
			// said here, at check, rather than when the runtime seeds it.
			if _, err := ir.SetFieldTypedStrict(ir.Zero(typ), typ, ir.PathSegments(path), m[k], in.Name); err != nil {
				r.add(in.Pos, "instance %s: set: %v", in.Name, err)
				continue
			}
			out[path] = m[k]
		}
	}
	walk("", in.Set)
	return out
}

// fill resolves the wiring's fill: on one instance (design §8). The members
// the peer brings (the wrapped member, or the base's members of an extended
// type) are from: the fill's source unless the wiring makes one both:; the
// wiring may name one only to make it both: (or to say from: again), never
// with an address of its own, which is the fill's tag and the member's path.
func (r *resolver) fill(w *wiring.Wiring, typ *ir.Type, out *Instance, subst func(any) any, used map[string]bool) {
	f := w.Fill
	fb := &Fill{Source: f.From, Keys: map[string]any{}, Pos: w.Pos}
	for k, v := range f.Keys {
		fb.Keys[k] = subst(v)
	}
	type top struct {
		path string
		typ  *ir.Type
	}
	var area []top
	if f.Member != "" {
		path, mt, err := canonical(typ, f.Member)
		if err != nil {
			r.add(w.Pos, "instance %s: fill: member %q: %v", out.Name, f.Member, err)
			return
		}
		if mt.Kind != ir.TypeStruct || mt.Struct == nil {
			r.add(w.Pos, "instance %s: fill: member %s is %s: a fill wraps the peer's STRUCT in a member of that type", out.Name, path, mt)
			return
		}
		fb.Member, fb.Base = path, mt.Struct.Name
		area = []top{{path, mt}}
	} else {
		base := typ.Struct.Base
		if base == "" {
			r.add(w.Pos, "instance %s: fill: names no member:, so type %s must extend the peer's type (TYPE %s : STRUCT EXTENDS <the imported type>), and it extends none: extend it, or wrap the peer's type in a member and name it with member:", out.Name, out.Type, out.Type)
			return
		}
		bt, bname, ok := ir.Lookup(r.env.Types, base)
		if !ok || bt == nil || bt.Struct == nil {
			r.add(w.Pos, "instance %s: type %s extends %s, which is no STRUCT the project declares", out.Name, out.Type, base)
			return
		}
		fb.Base, fb.Count = bname, len(bt.Struct.Fields)
		for i := 0; i < fb.Count && i < len(typ.Struct.Fields); i++ {
			area = append(area, top{typ.Struct.Fields[i].Name, typ.Struct.Fields[i].Type})
		}
	}
	out.Fill = fb
	used[f.From] = true
	in := func(p string) bool {
		for _, a := range area {
			if pathUnder(p, a.path) {
				return true
			}
		}
		return false
	}
	listed := map[string]bool{}
	for i := range out.Members {
		m := &out.Members[i]
		if !in(m.Path) {
			continue
		}
		listed[m.Path] = true
		m.InFill = true
		switch {
		case m.Kind != wiring.From && m.Kind != wiring.Both:
			r.add(m.Pos, "instance %s: member %q is one the fill brings from the peer, and the wiring makes it %s: a member the peer fills is from: (the default: leave it out) or both: (a peer member the program may write)", out.Name, m.Path, m.Kind)
		case m.Source != f.From:
			r.add(m.Pos, "instance %s: member %q is one the fill brings from source %s, and the wiring names source %s: a filled member is read where the fill reads it", out.Name, m.Path, f.From, m.Source)
		case len(m.Addr) > 0 || m.Read != nil || m.Write != nil:
			r.add(m.Pos, "instance %s: member %q is one the fill brings from the peer: its address is the fill's tag and its member path, so it takes no address keys, read: or write: (a separate write address is for a both: member outside the fill)", out.Name, m.Path)
		}
	}
	for _, a := range area {
		if !listed[a.path] {
			out.Members = append(out.Members, Member{Path: a.path, Kind: wiring.From, Source: f.From, Type: a.typ, Pos: w.Pos, InFill: true})
		}
	}
	sort.SliceStable(out.Members, func(i, j int) bool { return out.Members[i].Path < out.Members[j].Path })
}

// pathUnder: p is the member at path a, or one below it.
func pathUnder(p, a string) bool {
	return p == a || strings.HasPrefix(p, a+".") || strings.HasPrefix(p, a+"[")
}

// sharedSource says whether a source binds into the session of the drivers:
// entry it names (OPC UA with no endpoint of its own, EtherNet/IP with no
// host) rather than being a connection of each instance.
func sharedSource(typ string, src wiring.Source) bool {
	switch typ {
	case wiring.IOLinkPort:
		// A port device rides its master's session (Conn.PortMaster): no
		// connection of its own, and its companion is the master's.
		return true
	case "opcua-client":
		_, own := src.Keys["endpoint"]
		return !own
	case "sparkplug-host":
		return true // the broker connection of the drivers: entry it names
	case "snmp", "redfish", "prometheus":
		return true // the sources of the drivers: entry's own manifest
	case "eip":
		_, host := src.Keys["host"]
		_, ep := src.Keys["endpoint"]
		return !host && !ep
	}
	return false
}

// params are an instance's param values: its own, else the wiring's
// defaults, with the built-in {name} and {desc}.
func (r *resolver) params(in *wiring.Instance, w *wiring.Wiring) map[string]any {
	vals := map[string]any{"name": in.Name, "desc": in.Desc}
	for k, p := range w.Params {
		if p.Default != nil {
			vals[k] = p.Default
		}
	}
	for k, v := range in.Params {
		vals[k] = v
	}
	return vals
}

// substitute fills each {param} in a text value. The result is text, which
// the driver's side parses as the key's own type (design §4: address:
// "{reg}" with reg: 40 is the register 40).
func substitute(v any, vals map[string]any) any {
	s, ok := v.(string)
	if !ok || !strings.Contains(s, "{") {
		return v
	}
	var b strings.Builder
	for {
		i := strings.IndexByte(s, '{')
		if i < 0 {
			b.WriteString(s)
			break
		}
		j := strings.IndexByte(s[i:], '}')
		if j < 0 {
			b.WriteString(s)
			break
		}
		b.WriteString(s[:i])
		name := s[i+1 : i+j]
		if pv, ok := vals[name]; ok {
			b.WriteString(fmt.Sprint(pv))
		} else {
			b.WriteString(s[i : i+j+1])
		}
		s = s[i+j+1:]
	}
	return b.String()
}

// canonical resolves a wiring path in t and spells it as the TYPE does,
// with each index as its plain number: the spelling the runtime's keys use.
func canonical(t *ir.Type, path string) (string, *ir.Type, error) {
	var b strings.Builder
	cur := t
	for _, seg := range ir.PathSegments(path) {
		if strings.HasPrefix(seg, "[") {
			if cur.Kind != ir.TypeArray || cur.Elem == nil {
				return "", nil, fmt.Errorf("%s is not an array", strings.TrimPrefix(b.String(), "."))
			}
			n, err := strconv.Atoi(strings.TrimSpace(strings.Trim(seg, "[]")))
			if err != nil || n < cur.ArrLoBound || n >= cur.ArrLoBound+cur.ArrLen {
				return "", nil, fmt.Errorf("index %s is outside %s's bounds [%d..%d]", seg, strings.TrimPrefix(b.String(), "."), cur.ArrLoBound, cur.ArrLoBound+cur.ArrLen-1)
			}
			fmt.Fprintf(&b, "[%d]", n)
			cur = cur.Elem
			continue
		}
		if cur.Kind != ir.TypeStruct || cur.Struct == nil {
			return "", nil, fmt.Errorf("%s has no members", strings.TrimPrefix(b.String(), "."))
		}
		found := false
		for _, f := range cur.Struct.Fields {
			if ir.SameName(f.Name, seg) {
				b.WriteString("." + f.Name)
				cur, found = f.Type, true
				break
			}
		}
		if !found {
			return "", nil, fmt.Errorf("type %s has no member %s", cur.Struct.Name, seg)
		}
	}
	return strings.TrimPrefix(b.String(), "."), cur, nil
}

// implicitMemory lists the members of t no entry names: they are retained
// memory (design §1). A struct an entry names whole is its entry's.
func implicitMemory(members []Member, t *ir.Type) []string {
	listed := map[string]bool{}
	for _, m := range members {
		listed[m.Path] = true
	}
	var out []string
	var walk func(prefix string, t *ir.Type)
	walk = func(prefix string, t *ir.Type) {
		if listed[prefix] {
			return
		}
		if t.Kind != ir.TypeStruct || t.Struct == nil {
			if prefix != "" {
				out = append(out, prefix)
			}
			return
		}
		for _, f := range t.Struct.Fields {
			p := f.Name
			if prefix != "" {
				p = prefix + "." + f.Name
			}
			walk(p, f.Type)
		}
	}
	walk("", t)
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// typeInfos works out what each wired type publishes (design §11.1): the
// union of its wirings' params, left out where a wiring says `publish:
// false`, or where the param feeds a source's endpoint and no wiring says
// `publish: true`; a default only where every wiring that declares the
// param agrees on it.
func (r *resolver) typeInfos(ins []*Instance) map[string]*TypeInfo {
	out := map[string]*TypeInfo{}
	for _, in := range ins {
		key := ir.NameKey(in.Type)
		if _, done := out[key]; done {
			continue
		}
		info := &TypeInfo{}
		out[key] = info
		names := map[string]bool{}
		for _, w := range r.byType[key] {
			for p := range w.Params {
				names[p] = true
			}
		}
		for _, p := range sortedKeys(names) {
			publish, feeds := true, false
			explicit := false
			var def any
			agreed, first := true, true
			for _, w := range r.byType[key] {
				par, ok := w.Params[p]
				if !ok {
					continue
				}
				if par.Publish != nil {
					if !*par.Publish {
						publish = false
					} else {
						explicit = true
					}
				}
				if feedsEndpoint(w, p) {
					feeds = true
				}
				if first {
					def, first = par.Default, false
				} else if !sameParamValue(def, par.Default) {
					agreed = false
				}
			}
			if !publish || feeds && !explicit {
				continue
			}
			if !agreed {
				def = nil
			}
			info.Params = append(info.Params, ParamInfo{Name: p, Default: def})
		}
		for _, w := range r.byType[key] {
			if w.Version != "" {
				info.Version = w.Version
				break
			}
		}
	}
	return out
}

func sameParamValue(a, b any) bool { return fmt.Sprintf("%T:%v", a, a) == fmt.Sprintf("%T:%v", b, b) }

// feedsEndpoint says whether a source of the wiring takes the param in the
// address of the machine it connects to ({param} in endpoint: or host:).
func feedsEndpoint(w *wiring.Wiring, param string) bool {
	for _, src := range w.Sources {
		for _, k := range []string{"endpoint", "host"} {
			if s, ok := src.Keys[k].(string); ok && strings.Contains(s, "{"+param+"}") {
				return true
			}
		}
	}
	return false
}
