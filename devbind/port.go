package devbind

import (
	"bytes"
	"fmt"
	"io/fs"
	"log/slog"
	"path"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/joyautomation/nautilus/devprofile"
	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/iolink"
	"github.com/joyautomation/nautilus/iolink/iodd"
	"github.com/joyautomation/nautilus/lang/ir"
)

// An IO-Link port device (#705, docs/design/iolink.md): a sensor on a
// master's port, delivered as its own struct tag next to the master's.
// Everything it reads comes from the master's points (the iolink: block
// of the master's profile names them), and everything it writes goes
// through them.

// portDev is one port of a master row, resolved.
type portDev struct {
	// Name is the port device's tag; Num its port number.
	Name string
	Num  int
	// Master is the master row's name; prof its profile's iolink: block.
	Master string
	spec   *devprofile.IOLinkSpec
	dev    *iolink.Device
	def    *ir.StructDef
	// Source points of the master, as internal member names (master.Point),
	// "" when the profile has none.
	inM, validM, vendorM, deviceM string
	// Command bindings of the master, as command tag names, "" when none.
	outC, outValidC string
	// cmds maps a command tag (<Port>_<Item>) to its process data out item.
	cmds map[string]int
	// rearm is the port's __Rearm tag, "" for a port with no process data out.
	rearm string
	// isdu is how the port's parameters are reached; nil when the master
	// offers none.
	isdu *isduRefs
	// outPt and outValidPt are the master's process data out point and its
	// valid flag ("" when none); members is members mode (useMembers): the
	// port delivers per member key and reads its commands under
	// <Port>.Cmd.<item>, never the tags mode's names.
	outPt, outValidPt string
	members           bool
	// outM is the master's own read of the pd-out point (a from: member):
	// what confirms an image before the flag goes true (#1545), and the
	// seed's source (ports.seed); online is its session's companion.
	outM, online string
	// outValidM is the master's own read of its pd-out-valid point ("" when
	// the profile has none): a seed is taken only over a flag that reads
	// true (ruling A of #1549).
	outValidM string
}

// useMembers moves the port to members mode's names (portwiring.go): its
// commands are <Port>.Cmd.<item> and <Port>.Cmd.Rearm, and the master's
// process data out is bound under <Master>.Cmd.<point>, a path no tag has.
// The tags mode's <Port>_<item> and <Port>__Rearm are then nothing to it.
func (p *portDev) useMembers() {
	if p.members {
		return
	}
	p.members = true
	if p.dev.Out == nil {
		return
	}
	p.cmds = map[string]int{}
	for _, c := range p.dev.Commands {
		p.cmds[PortCommandKey(p.Name, c.Name)] = c.Item
	}
	p.rearm = PortCommandKey(p.Name, PortRearm)
	if p.outPt != "" {
		p.outC = portOutKey(p.Master, p.outPt)
	}
	if p.outValidPt != "" {
		p.outValidC = portOutKey(p.Master, p.outValidPt)
	}
}

// identityKey and identityFaultKey are where the port delivers its identity
// and fault: the companion tags in tags mode, its members in members mode.
func (p *portDev) identityKey() string {
	if p.members {
		return p.Name + "." + PortIdentity
	}
	return IdentityTag(p.Name)
}

func (p *portDev) identityFaultKey() string {
	if p.members {
		return p.Name + "." + PortIdentityFault
	}
	return IdentityFaultTag(p.Name)
}

// fieldKey is a process data in item's member key in members mode.
func (p *portDev) fieldKey(i int) string { return p.Name + "." + p.def.Fields[i].Name }

// nodeRef is a node id with the namespace URI that decides its index on the
// live server ("" when the profile only has a placeholder for it).
type nodeRef struct{ ID, URI string }

// isduRefs are a port's ISDU methods, resolved: the spec, and the node ids
// of the port device's object and of its ReadISDU and WriteISDU (write is
// the zero value when the master has none).
type isduRefs struct {
	spec                *devprofile.ISDUSpec
	object, read, write nodeRef
}

// nodeRef expands a node id template for port n.
func (d *device) nodeRef(tmpl string, n int) nodeRef {
	if tmpl == "" {
		return nodeRef{}
	}
	id := strings.ReplaceAll(d.prof.Substitute(tmpl, d.Params), "{n}", strconv.Itoa(n))
	r := nodeRef{ID: id}
	if ns := devprofile.NodeNamespace(id); ns > 0 {
		if uri := d.prof.Namespace(ns); uri != "" && !devprofile.IsPlaceholderNamespace(uri) {
			r.URI = uri
		}
	}
	return r
}

// structType is the port device's struct type: one member per process data
// in item, as profile points the types renderer and the manifest check
// already take.
func (p *portDev) structType() devprofile.Struct {
	st := devprofile.Struct{Name: p.dev.TypeName}
	for _, m := range p.dev.Members {
		st.Points = append(st.Points, devprofile.Point{Name: m.Name, Type: m.Type, Unit: m.Unit, Desc: m.Desc})
	}
	return st
}

// PortInfo is what a project needs to know of a port device beyond its
// tags: which master and port it is, and what the IODD says it is.
type PortInfo struct {
	Name   string // the port device's tag
	Master string
	Num    int
	Device string // the IODD's device name
}

// Ports are the set's port devices, in row then port order.
func (s *Set) Ports() []PortInfo {
	if s == nil {
		return nil
	}
	var out []PortInfo
	for _, d := range s.devices {
		for _, p := range d.ports {
			out = append(out, PortInfo{Name: p.Name, Master: d.Name, Num: p.Num, Device: p.dev.IODD.Identity.DeviceName})
		}
	}
	return out
}

// IdentityTag and IdentityFaultTag are a port device's companion tags.
func IdentityTag(port string) string { return port + "__Identity" }

// RearmTag is the command a port with process data out is armed by: a
// pulse (false then true) on it, once the device on the port is the right
// one, lets the port send the program's current values. An operator's
// write to it is journalled by the audit journal like any tag write.
func RearmTag(port string) string         { return port + "__Rearm" }
func IdentityFaultTag(port string) string { return port + "__IdentityFault" }

// loadPorts resolves a master row's ports: each port's IODD is read from
// the project's iodd/ folder and derived, and every point the master's
// profile names for the port must be one the row selects.
func (d *device) loadPorts(fsys fs.FS, where string) error {
	spec := d.prof.IOLink
	if d.prof.Protocol != devprofile.ProtoOPCUA {
		return fmt.Errorf("%s: ports: only an OPC UA master has port devices", where)
	}
	selected := map[string]bool{}
	for _, pt := range d.points {
		selected[pt.Name] = true
	}
	nums := make([]int, 0, len(d.Ports))
	for k := range d.Ports {
		nums = append(nums, k)
	}
	sort.Ints(nums)
	for _, k := range nums {
		p := d.Ports[k]
		at := fmt.Sprintf("%s: port %d", where, k)
		if p.IODD == "" {
			return fmt.Errorf("%s: iodd is required: a port device is derived from its IODD (naut iolink import)", at)
		}
		raw, err := fs.ReadFile(fsys, path.Join(IODDDir, p.IODD))
		if err != nil {
			return fmt.Errorf("%s: iodd %s: %w", at, p.IODD, err)
		}
		parsed, err := iodd.Parse(raw)
		if err != nil {
			return fmt.Errorf("%s: iodd %s: %w", at, p.IODD, err)
		}
		dev, err := iolink.Derive(p.IODD, parsed, spec.PDValid != "")
		if err != nil {
			return fmt.Errorf("%s: iodd %s: %w", at, p.IODD, err)
		}
		pd := &portDev{Name: p.Name, Num: k, Master: d.Name, spec: spec, dev: dev, cmds: map[string]int{}}
		need := func(key, tmpl string) (string, error) {
			if tmpl == "" {
				return "", nil
			}
			name := devprofile.PortPoint(tmpl, k)
			if !selected[name] {
				return "", fmt.Errorf("%s: the master's points: leave out %s, which %s names for the port (%s): without it the port cannot be decoded; select it", at, name, "iolink:", key)
			}
			return name, nil
		}
		var pin, pv, vid, did, pout, pov string
		if pin, err = need("pd-in", spec.PDIn.Point); err != nil {
			return err
		}
		if pv, err = need("pd-valid", spec.PDValid); err != nil {
			return err
		}
		if vid, err = need("vendor-id", spec.VendorID); err != nil {
			return err
		}
		if did, err = need("device-id", spec.DeviceID); err != nil {
			return err
		}
		if err := carrierFits(at, "pd-in", spec.PDIn.Form, dev.In.Octets()); err != nil {
			return err
		}
		if dev.Out != nil {
			if spec.PDOut == nil {
				return fmt.Errorf("%s: iodd %s has process data out and %s offers none (its profile has no pd-out)", at, p.IODD, d.prof.ID)
			}
			if pout, err = need("pd-out", spec.PDOut.Point); err != nil {
				return err
			}
			if pov, err = need("pd-out-valid", spec.PDOutValid); err != nil {
				return err
			}
			if err := carrierFits(at, "pd-out", spec.PDOut.Form, dev.Out.Octets()); err != nil {
				return err
			}
			for _, c := range dev.Commands {
				pd.cmds[CommandPortTag(p.Name, c.Name)] = c.Item
			}
			pd.rearm = RearmTag(p.Name)
		}
		pd.inM, pd.validM, pd.vendorM, pd.deviceM = mem(d.Name, pin), mem(d.Name, pv), mem(d.Name, vid), mem(d.Name, did)
		pd.outC, pd.outValidC = cmd(d.Name, pout), cmd(d.Name, pov)
		pd.outPt, pd.outValidPt = pout, pov
		pd.outValidM = mem(d.Name, pov)
		pd.outM, pd.online = mem(d.Name, pout), d.Name+"__Online"
		pd.def = &ir.StructDef{Name: dev.TypeName, FieldIndex: map[string]int{}}
		for i, m := range dev.Members {
			pd.def.Fields = append(pd.def.Fields, ir.StructField{Name: m.Name, Type: irType(m.Type)})
			pd.def.FieldIndex[m.Name] = i
		}
		if is := spec.ISDU; is.Offers() {
			pd.isdu = &isduRefs{spec: is, object: d.nodeRef(is.Object, k), read: d.nodeRef(is.Read, k), write: d.nodeRef(is.Write, k)}
		}
		d.ports = append(d.ports, pd)
	}
	return nil
}

func mem(master, point string) string {
	if point == "" {
		return ""
	}
	return memberName(master, point)
}

func cmd(master, point string) string {
	if point == "" {
		return ""
	}
	return CommandTag(master, point)
}

// carrierFits refuses a u32 carrier for an image longer than four octets:
// an error at load naming the port, the length and the form, not a
// truncated value later.
func carrierFits(at, key, form string, octets int) error {
	if form == devprofile.FormU32 && octets > 4 {
		return fmt.Errorf("%s: the IODD's process data is %d octets and the master's %s carries it as %s, which holds four", at, octets, key, form)
	}
	return nil
}

// CommandPortTag is the output tag a port device's process data out item
// is written through.
func CommandPortTag(port, item string) string { return port + "_" + item }

// owned reports whether a master's point is one a listed port drives
// itself: the process data out point and its valid flag. The master has no
// command tag for them, so a program cannot write the same process data
// from two places.
func (d *device) owned(point string) bool {
	for _, p := range d.ports {
		if p.dev.Out == nil {
			continue
		}
		for _, tmpl := range []string{p.spec.PDOut.Point, p.spec.PDOutValid} {
			if tmpl != "" && devprofile.PortPoint(tmpl, p.Num) == point {
				return true
			}
		}
	}
	return false
}

// portOf is the port a point belongs to: its name starts with the iolink:
// block's per-port prefix for that port (portPrefix), and no digit follows
// the number (Port1_ is not Port10_).
func (d *device) portOf(point string) (int, bool) {
	spec := d.prof.IOLink
	if spec == nil {
		return 0, false
	}
	pre := portPrefix(spec)
	if pre == "" {
		return 0, false
	}
	for n := 1; n <= spec.Ports; n++ {
		p := devprofile.PortPoint(pre, n)
		if strings.HasPrefix(point, p) && (len(point) == len(p) || point[len(p)] < '0' || point[len(p)] > '9') {
			return n, true
		}
	}
	return 0, false
}

// portPrefix is what every point of port {n} starts with: the common prefix
// of the iolink: block's templates, cut just past {n} and the separators
// that follow it ("Port{n}_"); "" when the templates share none with {n}.
func portPrefix(spec *devprofile.IOLinkSpec) string {
	var tmpls []string
	for _, t := range []string{spec.PDOutValid, spec.PDValid, spec.VendorID, spec.DeviceID, spec.Status} {
		tmpls = append(tmpls, t)
	}
	if spec.PDIn != nil {
		tmpls = append(tmpls, spec.PDIn.Point)
	}
	if spec.PDOut != nil {
		tmpls = append(tmpls, spec.PDOut.Point)
	}
	common, seen := "", false
	for _, t := range tmpls {
		if !strings.Contains(t, "{n}") {
			continue
		}
		if !seen {
			common, seen = t, true
			continue
		}
		i := 0
		for i < len(common) && i < len(t) && common[i] == t[i] {
			i++
		}
		common = common[:i]
	}
	at := strings.Index(common, "{n}")
	if at < 0 {
		return ""
	}
	end := at + len("{n}")
	for end < len(common) {
		c := common[end]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
			break
		}
		end++
	}
	return common[:end]
}

// twin is a writable point of a port whose device takes process data out (the
// port has a gate; an input-only device's port keeps the master's commands
// as v0.23.0 had them): the pd-out and the
// valid flag the port's gate drives (owned: no device tag has them, but a
// project may have declared one itself, as v0.23.0 let it) and any other,
// such as the ice3's Port{n}_PdoU32, which writes the same process data out
// under another type. Tags mode keeps such a tag declared, so a project that
// writes it still loads, but the master is never sent it from the push:
// only the gate writes a port's process data out (#1550).
func (d *device) twin(point string) (*portDev, bool) {
	n, ok := d.portOf(point)
	if !ok {
		return nil, false
	}
	for _, p := range d.ports {
		if p.Num == n && p.dev.Out != nil {
			return p, true // a port with a gate: only it writes the process data out
		}
	}
	return nil, false
}

// twinState is one twin's command tag as the master's adapter sees it:
// whether it holds a value other than its type's zero (a write the master
// was not sent), and how many such writes were ignored.
type twinState struct {
	tag     string
	port    *portDev
	last    any  // the value last pushed, to count each write once
	pending bool // the tag holds a value the master was not sent (not its type's zero)
	dropped uint64
	// logged: the first ignored write was logged with the fix; summed: the
	// count was logged when a spell ended (once: a pulsing program would
	// otherwise log every pulse).
	logged, summed bool
}

// twinStates are the twins of the master's selected writable points (the
// gate's own pd-out and valid flag are always selected), by command tag.
func (d *device) twinStates() map[string]*twinState {
	var out map[string]*twinState
	for _, pt := range d.points {
		if !pt.Writable {
			continue
		}
		if p, ok := d.twin(pt.Name); ok {
			if out == nil {
				out = map[string]*twinState{}
			}
			tag := CommandTag(d.Name, pt.Name)
			out[tag] = &twinState{tag: tag, port: p}
		}
	}
	return out
}

// TwinText is what naut check and the adapter's log say of a write to a
// twin (#1550).
func TwinText(tag string, port, master string, num int) string {
	return fmt.Sprintf("%s: port %d of %s has a port device (%s), whose process data out is written only through the port device (%s_<item>), so this write is ignored and never reaches the master (#1550); write the port device's command tags, or remove the port device to write the point raw", tag, num, master, port, port)
}

// TwinTags are the twins' command tags of a tags-mode set, for naut check.
func (s *Set) TwinTags() []TwinTag {
	if s == nil || s.members {
		return nil
	}
	var out []TwinTag
	for _, d := range s.devices {
		for tag, st := range d.twinStates() {
			out = append(out, TwinTag{Tag: tag, Port: st.port.Name, Master: d.Name, Num: st.port.Num})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Tag < out[j].Tag })
	return out
}

// TwinTag is one twin's command tag and the port device that owns it.
type TwinTag struct {
	Tag, Port, Master string
	Num               int
}

// portWarnings are what naut check says of ports whose outputs cannot be
// kept from a wrong device (iolink.md §6.2): a master with no id points
// cannot tell one device from another, and one with no pd-out-valid keeps
// sending its last process data out to whatever is on the port.
func portWarnings(ports []*portDev) []string {
	var out []string
	for _, p := range ports {
		if p.vendorM == "" {
			out = append(out, fmt.Sprintf("port device %s (%s port %d) is not identity-checked: its master profile has no vendor-id/device-id points, so a wrong device on the port is not seen", p.Name, p.Master, p.Num))
		}
		if p.dev.Out != nil && p.outValidC == "" {
			out = append(out, fmt.Sprintf("port device %s (%s port %d): its master profile has no pd-out-valid, so a wrong device on the port is sent the master's last process data out; only the identity fault says so", p.Name, p.Master, p.Num))
		}
	}
	return out
}

// ── reading ─────────────────────────────────────────────────────────────

// portIn is the read side of one port: it turns the master's members into
// the port device's struct and its identity.
type portIn struct {
	*portDev
	// gate is the write side's, told the identity each read; nil on a copy
	// (NewAssembly) that has no write side.
	gate *iolink.OutGate
	// The master's last deliveries.
	inV, vendorV, deviceV, validV any
	state                         iolink.State
	checked                       bool // the master has delivered what the check needs
	bad                           bool // the last decode failed, or the master says the data is invalid
	loggedState                   iolink.State
	last                          ir.Value
	boxed                         any
	// isduBusy is set while an ISDU call is in flight for this port: one at
	// a time, so a client cannot flood a master with parameter reads.
	isduBusy atomic.Bool
}

func newPortIn(p *portDev, gate *iolink.OutGate) *portIn {
	return &portIn{portDev: p, gate: gate, state: iolink.NoDevice, loggedState: iolink.Ok}
}

// names are the tags the port delivers.
func (p *portIn) names() []string {
	if !p.members {
		return []string{p.Name, IdentityTag(p.Name), IdentityFaultTag(p.Name)}
	}
	out := make([]string, 0, len(p.def.Fields)+2)
	for i := range p.def.Fields {
		out = append(out, p.fieldKey(i))
	}
	return append(out, p.identityKey(), p.identityFaultKey())
}

func u32Val(v any) (uint32, bool) {
	switch x := v.(type) {
	case int64:
		return uint32(x), x >= 0 && x <= 0xFFFFFFFF
	case uint32:
		return x, true
	case float64:
		return uint32(x), x >= 0 && x == float64(uint32(x))
	}
	return 0, false
}

// take reads the port's source members out of vals (it leaves them: the
// master's own struct takes them) and delivers the port device and its two
// companions. A member vals does not carry keeps its last value.
func (p *portIn) take(vals map[string]any) {
	for _, s := range []struct {
		name string
		into *any
	}{{p.inM, &p.inV}, {p.vendorM, &p.vendorV}, {p.deviceM, &p.deviceV}, {p.validM, &p.validV}} {
		if s.name == "" {
			continue
		}
		if v, ok := vals[s.name]; ok {
			*s.into = v
		}
	}
	if p.inV == nil {
		return // nothing from the master yet: the port is absent, NotConnected
	}
	haveIDs := p.vendorM != ""
	var vendor, device uint32
	if haveIDs {
		v, ok1 := u32Val(p.vendorV)
		d, ok2 := u32Val(p.deviceV)
		if p.vendorV == nil || p.deviceV == nil || !ok1 || !ok2 {
			return // the ids have not arrived (or are not numbers): nothing is known yet
		}
		vendor, device = v, d
	}
	state := iolink.Check(p.dev.IODD, haveIDs, vendor, device)
	if p.gate != nil {
		p.gate.SetState(state)
	}
	if state != p.state || !p.checked {
		if state.Fault() && state != p.loggedState {
			slog.Warn("iolink: the device on a port is not the one expected",
				"port", p.Name, "master", p.Master, "number", p.Num, "state", state.String(),
				"expectedVendor", p.dev.IODD.Identity.VendorID, "expectedDevice", p.dev.IODD.Identity.DeviceID,
				"readVendor", vendor, "readDevice", device)
		}
		p.loggedState = state
	}
	p.state, p.checked = state, true
	// A port that can be armed and has not been reads AwaitingRearm: the
	// right device, nothing sent, and the fault stays active so the
	// operator sees why.
	shown := state
	if p.gate != nil && state.Drives() && !p.gate.Armed() {
		shown = iolink.AwaitingRearm
	}
	vals[p.identityKey()] = int64(shown)
	vals[p.identityFaultKey()] = shown.Fault()
	p.bad = false
	if !state.Drives() {
		p.bad = true // the bytes are not decoded: whatever is on the port is not the device
		p.deliver(vals)
		return
	}
	valid := true
	if p.validM != "" {
		valid, _ = p.validV.(bool)
	}
	members, err := p.dev.Decode(p.spec.PDIn.Form, p.inV, valid)
	if err != nil {
		p.bad = true // a decode fault: Bad, and the last good struct stays
		p.deliver(vals)
		return
	}
	p.bad = !valid
	next := ir.Value{Kind: ir.TypeStruct, Struct: p.def, Fld: make([]ir.Value, len(p.def.Fields))}
	for i, m := range members {
		iv, ok := toIR(m, p.def.Fields[i].Type)
		if !ok {
			iv = ir.Zero(p.def.Fields[i].Type)
		}
		next.Fld[i] = iv
	}
	p.last, p.boxed = next, next
	p.deliver(vals)
}

func (p *portIn) deliver(vals map[string]any) {
	if p.last.Kind == 0 {
		return
	}
	if !p.members {
		vals[p.Name] = p.boxed
		return
	}
	// Members mode: each item under its member key, as every wired driver
	// delivers (the instance's own type has Identity and Cmd beside them).
	for i := range p.def.Fields {
		vals[p.fieldKey(i)] = p.last.Fld[i]
	}
}

// copyFresh is a port reader with decode state of its own that feeds the
// same gate: virtdev's in-process face reads through copies, and the gate
// must see the identity they check.
func (p *portIn) copyFresh() *portIn { return newPortIn(p.portDev, p.gate) }

// quality is the port device's quality (§6.1): NotConnected until the
// master's process data has arrived once; Bad while the identity is wrong
// or missing, the master says the data is invalid, or a decode failed;
// else what the master's members say.
func (p *portIn) quality(in map[string]nio.Quality) (nio.Quality, bool) {
	names := []string{p.inM, p.vendorM, p.deviceM, p.validM}
	polled, notConn, stale, bad := 0, 0, false, false
	for _, m := range names {
		if m == "" {
			continue
		}
		polled++
		switch in[m] {
		case nio.Good:
		case nio.NotConnected:
			notConn++
		case nio.Stale:
			stale = true
		default:
			bad = true
		}
	}
	switch {
	case polled == 0, !p.checked && notConn == polled:
		return nio.NotConnected, true
	case !p.checked || bad || notConn > 0 || p.bad:
		return nio.Bad, true
	case stale:
		return nio.Stale, true
	}
	return nio.Good, false // Good is the absence of an entry
}

// ── the set of a master's ports ──────────────────────────────────────────

// ports is a master driver's port devices: the read side of each, and the
// write side that gates their process data out.
type ports struct {
	mu  sync.Mutex
	in  []*portIn
	out []*portOut
	// twins are the master's twin command tags (#1550): kept declared, never
	// sent (transform).
	twins map[string]*twinState
	// What the master's driver offers the confirmation (#1545), set by its
	// adapter (opcua.go); zero in the in-process face, whose every read is
	// fresh and whose writes are never deduplicated:
	//   - reads counts the master's fresh answers for a point, so a read
	//     taken after an image was handed can be told from the held one;
	//   - forget drops a point's last written value, so an image is sent
	//     again although unchanged;
	//   - online is the master's companion in a delivery (its session).
	//   - session counts the master's sessions: a new one, however short
	//     the outage, unconfirms.
	reads     func(name string) uint64
	forget    func(name string)
	session   func() uint64
	sessionAt uint64
	//   - reopens counts the write gate opening again (a takeover): another
	//     writer may have been at the master since.
	reopens   func() uint64
	reopensAt uint64
	online    string
	now       func() time.Time
}

func newPorts(devs []*portDev) *ports {
	ps := &ports{now: time.Now}
	for _, d := range devs {
		po := newPortOut(d)
		if po != nil {
			po.ps = ps
		}
		ps.out = append(ps.out, po)
		var gate *iolink.OutGate
		if po != nil {
			gate = po.gate
		}
		ps.in = append(ps.in, newPortIn(d, gate))
	}
	return ps
}

func (ps *ports) names() []string {
	var out []string
	for _, p := range ps.in {
		out = append(out, p.names()...)
	}
	return out
}

func (ps *ports) take(vals map[string]any) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	for _, p := range ps.in {
		p.take(vals)
	}
	ps.confirmLocked(vals, false)
}

// confirmLocked looks for the images handed to the master in the master's
// own read of its pd-out point (#1545). A fresh read is one answered after
// the newest image was handed (live is the in-process face, whose every read
// is). A fresh read showing an image handed since the unconfirmed spell
// began lets the flag go true with the next push: the master holds a value
// the program set since the port was armed (an image changing faster than the
// master is read still arms). The spell closes only
// when a fresh read shows the newest image. Until then each fresh read not
// showing it is a miss, and unconfirmedReads misses or confirmWithin make
// the port's quality Stale, log once, and send the image again (the driver
// does not retry a refused or lost write). The master's session going down,
// or a new session however short the outage, unconfirms: the flag goes false,
// and the image must be shown again. Caller holds ps.mu.
func (ps *ports) confirmLocked(vals map[string]any, live bool) {
	now := ps.now()
	down := false
	if ps.online != "" {
		if on, said := vals[ps.online].(bool); said && !on {
			down = true
		}
	}
	if ps.session != nil {
		if n := ps.session(); n != ps.sessionAt {
			down, ps.sessionAt = true, n // a new session: what it holds is unknown
		}
	}
	if ps.reopens != nil {
		if n := ps.reopens(); n != ps.reopensAt {
			// Another leadership may have written the master: a flag it shows
			// false is no longer known to be this port's own lowering.
			ps.reopensAt = n
			for _, o := range ps.out {
				if o != nil {
					o.lowered = false
				}
			}
		}
	}
	for _, o := range ps.out {
		if o == nil || o.outM == "" {
			continue
		}
		if down && o.members {
			// Members mode (ruling B of slice 16): a lost or new session, or a
			// gate open again (a takeover), ends what was handed and seeded
			// in it; the seed comes again from the master's current read, and
			// the runtime hands again what this leadership wrote.
			o.unseed()
		}
		if down || !o.gate.Drives() || !o.gate.Armed() {
			// The session is gone, or the port stopped driving (a wrong or
			// missing device, awaiting its rearm): forget the images now, not
			// at the next push, which a hold or a still program may not make.
			o.unconfirm()
			continue
		}
		if len(o.images) == 0 || o.confirmed {
			continue
		}
		if raw, ok := vals[o.outM]; ok && raw != nil && (live || o.fresh()) {
			o.readsAt = o.readsNow() // each fresh read counts once
			img, err := iolink.Image(o.spec.PDOut.Form, raw, o.dev.Out.Octets())
			switch {
			case err == nil && bytes.Equal(img, o.images[len(o.images)-1]):
				o.shownAny, o.confirmed, o.since, o.misses, o.stale = true, true, time.Time{}, 0, false
				continue
			case err == nil && o.handed(img):
				o.shownAny = true // the flag may rise; the spell stays open for the newest
			}
			o.misses++
		}
		if o.misses >= unconfirmedReads || !o.since.IsZero() && now.Sub(o.since) >= confirmWithin {
			if !o.stale {
				slog.Warn("iolink: the master does not show the process data out handed to it; the port's valid flag stays false and the image is sent again",
					"port", o.Name, "master", o.Master, "number", o.Num, "reads", o.misses)
			}
			o.stale, o.refresh, o.misses, o.since = true, true, 0, now
		}
	}
}

func (ps *ports) clear(dst nio.Values) {
	for _, n := range ps.names() {
		delete(dst, n)
	}
}

func (ps *ports) newAssembly() func(nio.Values) {
	fresh := make([]*portIn, len(ps.in))
	for i, p := range ps.in {
		fresh[i] = p.copyFresh()
	}
	return func(vals nio.Values) {
		ps.mu.Lock()
		defer ps.mu.Unlock()
		for _, p := range fresh {
			p.take(vals)
		}
		ps.confirmLocked(vals, true) // the in-process face reads the plant live
	}
}

func (ps *ports) inputType(name string) (string, bool) {
	for _, p := range ps.in {
		if p.Name == name {
			return p.def.Name, true
		}
	}
	return "", false
}

func (ps *ports) quality(in map[string]nio.Quality, out map[string]nio.Quality) map[string]nio.Quality {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	for _, p := range ps.in {
		if q, listed := p.quality(in); listed {
			if out == nil {
				out = map[string]nio.Quality{}
			}
			if !p.members {
				out[p.Name] = q
				continue
			}
			// Members mode: the items the decode feeds, each; Identity and
			// IdentityFault are the check's own answer and stay Good, as
			// the companion tags do in tags mode.
			for i := range p.def.Fields {
				out[p.fieldKey(i)] = q
			}
		}
	}
	for i, o := range ps.out {
		if o != nil && o.members && !o.seeded && ps.in[i].checked {
			// Waiting for the seed: the port sends nothing, which its
			// Identity says (not Good) beside the log line.
			if out == nil {
				out = map[string]nio.Quality{}
			}
			out[o.identityKey()] = nio.Stale
		}
	}
	for _, o := range ps.out {
		if o == nil || !o.stale {
			continue
		}
		// The master has not shown the image handed to it: what the port
		// drives is not what the program set (#1545).
		if out == nil {
			out = map[string]nio.Quality{}
		}
		key := o.Name // tags mode: the port's struct tag
		if o.members {
			key = o.identityKey() // members mode: its Identity, as while waiting for the seed
		}
		if q, said := out[key]; !said || q == nio.Good {
			out[key] = nio.Stale
		}
	}
	for tag, st := range ps.twins {
		if st.pending {
			// A write the master was not sent (#1550): the tag says so.
			if out == nil {
				out = map[string]nio.Quality{}
			}
			out[tag] = nio.Bad
		}
	}
	return out
}

// transform is what the master's driver is handed for what the runtime
// pushed: the ports' command tags (and __Rearm) taken out, and each port's
// gated process data out and valid flag put in as the master's own command
// bindings. A refused value or re-arm is the returned error; everything
// else is still in the result.
func (ps *ports) transform(vals nio.Values) (nio.Values, error) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	into := make(nio.Values, len(vals)+len(ps.out))
	for k, v := range vals {
		into[k] = v
	}
	for _, o := range ps.out {
		if o == nil {
			continue
		}
		for tag := range o.cmds {
			delete(into, tag)
		}
		delete(into, o.rearm)
		// Only the gate writes the port's process data out and its valid
		// flag, whatever the twins below recognise (#1550).
		delete(into, o.outC)
		delete(into, o.outValidC)
	}
	for tag, st := range ps.twins {
		v, given := vals[tag]
		if !given {
			continue
		}
		delete(into, tag) // never sent: the port's gate alone writes its process data out (#1550)
		// No device tag has an init:, so its type's zero is what the master
		// was never told otherwise; any other value is a write it was not
		// sent, from the first push on (a standing write, a value a takeover
		// or a restart carries).
		wasPending := st.pending
		st.pending = v != nil && !reflect.ValueOf(v).IsZero()
		if st.pending && (!wasPending || !reflect.DeepEqual(v, st.last)) {
			st.dropped++ // one per value written, not per push
			if !st.logged {
				st.logged = true
				slog.Warn("iolink: "+TwinText(tag, st.port.Name, st.port.Master, st.port.Num), "port", st.port.Name, "master", st.port.Master)
			}
		}
		if wasPending && !st.pending && !st.summed {
			st.summed = true
			slog.Info("iolink: writes to a point the port device owns were ignored (#1550)", "tag", tag, "port", st.port.Name, "writes", st.dropped)
		}
		st.last = v
	}
	var first error
	for _, o := range ps.out {
		if o == nil {
			continue
		}
		if err := o.push(vals, into); err != nil && first == nil {
			first = err
		}
	}
	return into, first
}

// write hands the master's driver what transform makes of a push; a
// refused value is the returned error after everything else was pushed.
func (ps *ports) write(drv nio.Driver, vals nio.Values) error {
	into, first := ps.transform(vals)
	if err := drv.WriteOutputs(into); err != nil {
		return err
	}
	return first
}

// ── writing ─────────────────────────────────────────────────────────────

// portOut is the write side of one port with process data out: the
// program sets command tags and pulses __Rearm, and the gate decides what
// reaches the master.
type portOut struct {
	*portDev
	gate *iolink.OutGate
	// ref is each item's value last handed to the gate, so an unchanged
	// push costs nothing; nil before the first push.
	ref []any
	// rearmSeen and rearmPrev detect the pulse: the first push is only the
	// state of the world, a pulse is a later push that has it true after one
	// that had it false.
	rearmSeen, rearmPrev bool
	started              bool // a push has been seen: see push
	valid                bool // the valid flag last handed to the master
	failed               bool // the last push could not plan or carry the image: no ask to send it (wantsPush)
	asked                bool // wantsPush asked since the last push: once per push
	drop                 bool // unconfirmed with the flag up: the next push hands it false
	// seeded (members mode): the items no program has handed hold what the
	// master's pd-out read showed in this session (ports.seed, ruling B of
	// slice 16); until then the port sends neither image nor flag.
	seeded     bool
	seedWarned bool // the seed's read cannot be decoded: logged once
	// lowered: this port lowered the flag itself while unseeded, in this
	// leadership; a false flag the seed then reads is its own (#1549).
	lowered bool
	// The confirmation (#1545, ports.confirmLocked): images are those
	// handed since the port was last armed (the newest last, a few kept).
	// shownAny: a fresh read of the master's pd-out showed one of them, and
	// the flag may go true (never by the order of two writes); confirmed: it
	// showed the newest, which closes the unconfirmed spell. readsAt is the
	// master's read count when an image was last handed (a read past it is
	// fresh); since starts the spell, which a new image does not restart,
	// misses counts its fresh reads not showing the newest; stale is a spell
	// past its bound (quality, logged), refresh has the next image sent
	// although unchanged.
	ps             *ports
	images         [][]byte
	confirmed      bool
	readsAt        uint64
	since          time.Time
	misses         int
	stale, refresh bool
	shownAny       bool // a fresh read showed an image of the spell: the flag may rise
}

// unconfirmedReads and confirmWithin bound an unconfirmed spell: that many
// fresh reads of the master not showing the image, or that long with none
// at all, and the port's quality says so (Stale), a warning is logged and
// the image is sent again.
const (
	unconfirmedReads = 3
	confirmWithin    = 10 * time.Second
	keptImages       = 8
)

// readsNow is the master's read count of its pd-out point (0 without the
// driver's count, the in-process face).
func (o *portOut) readsNow() uint64 {
	if o.ps == nil || o.ps.reads == nil {
		return 0
	}
	return o.ps.reads(o.outM)
}

// fresh says the master has answered its pd-out point since the newest
// image was handed; always so without the driver's count.
func (o *portOut) fresh() bool {
	if o.ps == nil || o.ps.reads == nil {
		return true
	}
	return o.ps.reads(o.outM) > o.readsAt
}

// handed reports whether img is one of the images handed since the port was
// last armed (the flag can only be down after a break or a lost session,
// which clear them, so these are the program's values since).
func (o *portOut) handed(img []byte) bool {
	for _, h := range o.images {
		if bytes.Equal(h, img) {
			return true
		}
	}
	return false
}

// unconfirm forgets every confirmation: a break (the port disarmed) or the
// master's session down. The flag goes false with the next push, and the
// next image is sent even if the driver holds it as written.
func (o *portOut) unconfirm() {
	o.images, o.confirmed, o.shownAny, o.since, o.misses, o.stale = nil, false, false, time.Time{}, 0, false
	// The flag goes false with the next push (drop), which a port then asks
	// for (wantsPush): valid stays what was last handed to the master.
	o.drop, o.refresh = o.valid, true
}

// unseed (members mode) forgets what this adapter handed and seeded: the
// items are nobody's until the runtime hands them again or the master's
// current read seeds them.
func (o *portOut) unseed() {
	o.seeded, o.ref = false, nil
	o.gate.ForgetValues()
}

// clock is the time the confirmation counts its bound in.
func (ps *ports) clock() time.Time {
	if ps == nil || ps.now == nil {
		return time.Now()
	}
	return ps.now()
}

func newPortOut(p *portDev) *portOut {
	if p.dev.Out == nil {
		return nil
	}
	return &portOut{portDev: p, gate: iolink.NewOutGate(p.dev.Out, iolink.NoDevice)}
}

// push takes the values the runtime pushed and puts into what to hand the
// master's driver for this port: its process data out image when the gate
// has one to send, and the valid flag.
func (o *portOut) push(vals nio.Values, into nio.Values) error {
	var first error
	fail := func(err error) {
		if first == nil {
			first = err
		}
	}
	if o.ref == nil {
		o.ref = make([]any, len(o.dev.Commands))
	}
	for tag, item := range o.cmds {
		v, given := vals[tag]
		if !given && o.members {
			// Members mode hands a to: leaf only when written (the push
			// rules): absent is unchanged, never a nil value.
			continue
		}
		if sameValue(o.ref[item], v) {
			continue
		}
		if err := o.gate.Set(item, v); err != nil {
			fail(fmt.Errorf("%s: %w", tag, err))
			continue
		}
		o.ref[item] = v
	}
	rv, given := vals[o.rearm].(bool)
	pulse := o.rearmSeen && rv && !o.rearmPrev
	if o.members {
		// Cmd.Rearm is event: in members mode: the runtime takes its first
		// value as the baseline and hands only a later change, once (a force
		// held TRUE is one press, its release FALSE). A TRUE handed is the
		// press; an absent one leaves the last seen as it was.
		if !given {
			rv = o.rearmPrev
		}
		pulse = given && rv && !o.rearmPrev
	}
	if pulse {
		if err := o.gate.Rearm(); err != nil {
			slog.Warn("iolink: re-arm refused", "port", o.Name, "master", o.Master, "number", o.Num, "reason", err.Error())
			fail(fmt.Errorf("%s: %w", o.rearm, err))
		} else {
			slog.Info("iolink: port re-armed: it sends the program's current values", "port", o.Name, "master", o.Master, "number", o.Num)
		}
	}
	o.rearmSeen, o.rearmPrev = true, rv
	if o.members && !o.seeded {
		// No image goes to the master before the items nobody handed are
		// seeded from it: an item never written in this leadership must keep
		// what the device holds, not become 0 (a takeover would otherwise
		// change a live output nobody asked to change). The flag is never
		// raised meanwhile, but one left up goes down: nothing confirms what
		// the master holds now.
		o.started, o.asked = true, false
		if o.outValidC != "" && o.valid {
			into[o.outValidC], o.valid, o.drop = false, false, false
			// This port lowered it over the image it had confirmed: a false
			// flag read back after the reconnect is its own, not a sign the
			// image is nobody's (the seed takes the image then).
			o.lowered = true
		}
		return first
	}
	plan, err := o.gate.Plan()
	o.failed = err != nil
	if err != nil {
		fail(fmt.Errorf("%s: %w", o.Name, err))
	}
	// The master's driver takes the FIRST push after it starts as the state
	// of the world, records it and never sends it (its start-up baseline), so
	// an image planned on this push would be lost. A port armed by its first
	// check (a power-up, a takeover) has one ready now: it goes with the
	// next push, a scan later.
	firstPush := !o.started
	o.started, o.asked = true, false
	// The confirmation as the reads left it: a new image handed below starts
	// a new spell, but the master already shows one the program set, so the
	// flag may go true (an image changing faster than the master is read).
	shown := o.shownAny
	if plan.Image != nil && o.outC != "" && !firstPush {
		carrier, err := iolink.Carrier(o.spec.PDOut.Form, plan.Image)
		if err != nil {
			o.failed = true
			fail(fmt.Errorf("%s: %w", o.Name, err))
		} else {
			if o.refresh {
				if o.ps != nil && o.ps.forget != nil {
					o.ps.forget(o.outC) // sent again, although the driver holds it as written
				}
				o.readsAt = o.readsNow() // a fresh read is one after this hand-over
			}
			o.refresh = false
			into[o.outC] = carrier
			if n := len(o.images); n == 0 || !bytes.Equal(o.images[n-1], plan.Image) {
				o.images = append(o.images, append([]byte(nil), plan.Image...))
				if len(o.images) > keptImages {
					o.images = o.images[1:]
				}
				o.confirmed = false
				if o.since.IsZero() {
					o.since = o.ps.clock()
				}
				o.readsAt = o.readsNow() // a fresh read is one after this hand-over
			}
		}
	}
	// (A break forgets the images in the read that saw it: confirmLocked.)
	if o.outValidC != "" {
		// The flag goes true only once the master's own read shows the image
		// it covers (ports.confirm): a write refused, failed, or sent in one
		// request with the flag in whatever order never lets the flag go
		// true over the master's old image (#1545). It goes false at once.
		switch {
		case !plan.Valid, o.drop:
			o.valid = false
		case o.valid:
		case shown:
			o.valid = true
		}
		o.drop = false
		into[o.outValidC] = o.valid
	}
	return first
}

func (o *portOut) portTag(item int) string {
	for tag, i := range o.cmds {
		if i == item {
			return tag
		}
	}
	return o.Name
}

func sameValue(a, b any) bool { return a == b }
