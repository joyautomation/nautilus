package devbind

import (
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/devprofile"
	"github.com/joyautomation/nautilus/wiring"
)

// Device profiles as a producer of struct wiring (docs/design/
// one-struct-model.md §12, #1458 slice 10): a profile plus a devices: row
// is a TYPE, a wiring and an instance. Nothing is written to disk; the
// manifest feeds Wiring's result to the same checker and resolver a
// hand-written wiring goes through, so the input side, the quality
// roll-up, the derived points and the command routing exist once.
//
// The switch is the manifest's device-commands: key. "tags" (the default)
// keeps today's shape: a struct tag per device and a command tag per
// writable point (PUMP_ControlWord). "members" makes each writable point a
// member of the device's own struct (PUMP.Cmd.ControlWord), with the
// read-back beside it.

// The values of the manifest's device-commands: key.
const (
	CommandsTags    = "tags"
	CommandsMembers = "members"
)

// CmdGroup is the struct member a device's writable points are collected
// under (design §9), of type <Type>_Cmd.
const CmdGroup = "Cmd"

// CmdType is the struct type of a device type's Cmd member.
func CmdType(typ string) string { return typ + "_Cmd" }

// TagsModeWarnings are what naut check (and naut run, once at the start)
// say about a profile point marked event: in tags mode: the command tag is a
// level there, sent again after a force release, a gate reopen or a
// takeover, as every tags-mode command is; the event rules (a baseline, no
// second send, no press by a release) apply only in members mode (#1538).
// None in members mode.
func (s *Set) TagsModeWarnings() []string {
	if s == nil || s.members {
		return nil
	}
	var out []string
	for _, d := range s.devices {
		for _, pt := range d.points {
			if pt.Event {
				out = append(out, fmt.Sprintf("%s.%s is event: in its profile, but device-commands: tags sends commands as levels; event rules apply only with device-commands: members (naut devices migrate)", d.Name, pt.Name))
			}
		}
	}
	return out
}

// UseMembers switches the set to members mode: Tags, AlarmRows,
// IsCommand and the driver adapters go quiet (the wiring carries them),
// and TypesST declares the Cmd types. It refuses what the wiring does not
// carry yet, naming it.
func (s *Set) UseMembers() error {
	if err := s.MembersRefusal(); err != nil {
		return err
	}
	if s != nil {
		s.members = true
		for _, d := range s.devices {
			for _, p := range d.ports {
				p.useMembers()
			}
		}
	}
	return nil
}

// MembersRefusal is what UseMembers would refuse, without switching the
// set: nil when members mode can carry every row.
func (s *Set) MembersRefusal() error {
	if s == nil {
		return nil
	}
	for _, d := range s.devices {
		if err := portsMembersRefusal(d); err != nil {
			return err
		}
		for _, p := range d.ports {
			if err := p.portMemberRefusal(); err != nil {
				return err
			}
		}
		for _, dp := range d.derived {
			if strings.EqualFold(dp.Name, CmdGroup) && hasWritable(d.points) {
				return fmt.Errorf("device %s: derived point %s has the name of the group the device's commands are collected under (Cmd): keep device-commands: tags, or rename it in the vendored profile", d.Name, dp.Name)
			}
		}
		for _, pt := range d.points {
			if strings.EqualFold(pt.Name, CmdGroup) && hasWritable(d.points) {
				return fmt.Errorf("device %s: point %s has the name of the group the device's commands are collected under (Cmd): keep device-commands: tags, or rename the point in the vendored profile", d.Name, pt.Name)
			}
		}
	}
	if _, err := s.memberStructs(); err != nil {
		return err
	}
	return nil
}

// Members reports whether the set is in members mode.
func (s *Set) Members() bool { return s != nil && s.members }

func hasWritable(pts []devprofile.Point) bool {
	for _, pt := range pts {
		if pt.Writable {
			return true
		}
	}
	return false
}

// Wiring is the wiring and instances the rows mean: one wiring per
// profile (named by its id), one instance per row. nil when the set is
// empty.
func (s *Set) Wiring() (*wiring.File, error) {
	if s.Len() == 0 {
		return nil, nil
	}
	f := &wiring.File{Produced: true}
	// One wiring per (profile, driver: section). Names are IEC identifiers
	// made from the id and the section, so two different keys can spell
	// alike ("a-b", "a_b"): a taken name gets a number, never another key's
	// wiring.
	byKey, taken := map[string]string{}, map[string]bool{}
	for _, d := range s.devices {
		key := d.prof.ID + "\x00" + d.Driver
		name, ok := byKey[key]
		if !ok {
			base := wiringName(d)
			name = base
			for n := 2; taken[strings.ToLower(name)]; n++ {
				name = fmt.Sprintf("%s_%d", base, n)
			}
			byKey[key], taken[strings.ToLower(name)] = name, true
			w, err := d.wiring(name)
			if err != nil {
				return nil, err
			}
			f.Wirings = append(f.Wirings, w)
		}
		in, err := d.instance(name)
		if err != nil {
			return nil, err
		}
		f.Instances = append(f.Instances, in)
		// The master's ports, after it: one wiring per IODD type.
		for _, p := range d.ports {
			key := "port\x00" + p.dev.TypeName
			name, ok := byKey[key]
			if !ok {
				base := portWiringName(p.dev.TypeName)
				name = base
				for n := 2; taken[strings.ToLower(name)]; n++ {
					name = fmt.Sprintf("%s_%d", base, n)
				}
				byKey[key], taken[strings.ToLower(name)] = name, true
				f.Wirings = append(f.Wirings, p.wiring(name))
			}
			f.Instances = append(f.Instances, p.instance(name))
		}
	}
	return f, nil
}

// wiring is the wiring of the device's profile, for the points and derived
// members its row selects (rows of one profile select the same).
func (d *device) wiring(name string) (wiring.Wiring, error) {
	p := d.prof
	w := wiring.Wiring{
		Pos:     wiring.Pos{File: "devices: " + d.Name},
		Name:    name,
		Type:    p.TypeName(),
		Params:  map[string]wiring.Param{"endpoint": {}},
		Sources: map[string]wiring.Source{},
		Members: map[string]wiring.Member{},
	}
	for k, v := range p.Params {
		if k == "name" || k == "desc" {
			return w, fmt.Errorf("profile %s: its param %q has the name of one the wiring layer fills in itself (the instance's name and desc); rename it in the vendored profile or keep device-commands: tags", p.ID, k)
		}
		if k == "endpoint" || k == "unit-id" {
			return w, fmt.Errorf("profile %s: its param %q has the name of a parameter every device takes (the endpoint, the unit id); rename it in the vendored profile or keep device-commands: tags", p.ID, k)
		}
		w.Params[k] = wiring.Param{Default: v}
	}
	src := wiring.Source{Keys: map[string]any{"endpoint": "{endpoint}"}}
	switch p.Protocol {
	case devprofile.ProtoModbus:
		src.Driver = "modbus"
		w.Params["unit-id"] = wiring.Param{Default: int(d.profileUnitID())}
		src.Keys["unit-id"] = "{unit-id}"
		if mb := p.Modbus; mb != nil {
			if mb.WordOrder != "" {
				src.Keys["word-order"] = mb.WordOrder
			}
			if mb.ByteOrder != "" {
				src.Keys["byte-order"] = mb.ByteOrder
			}
		}
	case devprofile.ProtoOPCUA:
		// The session's security and credentials are the row's driver:
		// section (a template); the wiring layer reads it from the source.
		src.Driver = "opcua-client"
		if d.Driver != "" {
			src.Driver = d.Driver
		} else {
			// No section: the session is the device's own, security None,
			// whatever opcua-client sections the project has.
			src.Keys["no-template"] = true
		}
	default:
		return w, fmt.Errorf("profile %s: protocol %s has no wiring", p.ID, p.Protocol)
	}
	w.Sources["dev"] = src

	for _, pt := range d.points {
		addr, err := d.addr(pt)
		if err != nil {
			return w, err
		}
		w.Members[pt.Name] = wiring.Member{Kind: wiring.From, Source: "dev", Addr: addr, Unit: pt.Unit, Desc: pt.Desc}
		if pt.Writable && !d.owned(pt.Name) {
			w.Members[CmdGroup+"."+pt.Name] = wiring.Member{
				Kind: wiring.To, Source: "dev", Addr: addr, Readback: pt.Name, Event: pt.Event,
				Unit: pt.Unit, Desc: pt.Desc,
			}
		}
	}
	for _, dp := range d.derived {
		expr := fmt.Sprintf("%s = %d", dp.From, derivedEq(dp))
		if dp.Bit != nil {
			expr = fmt.Sprintf("%s.%d", dp.From, *dp.Bit)
		}
		w.Members[dp.Name] = wiring.Member{Kind: wiring.Expr, Expr: expr, Desc: dp.Desc}
	}
	for _, a := range p.Alarms {
		member, ok := d.member(a.Point)
		if !ok {
			continue
		}
		w.Alarms = append(w.Alarms, wiring.AlarmRule{
			Member: member, Name: d.alarmText(a.Name, member), Priority: a.Priority,
			OnDelay: a.OnDelay, Class: a.Class, Notes: d.alarmText(a.Notes, member),
		})
	}
	return w, nil
}

func derivedEq(dp devprofile.Derived) int64 {
	if dp.Eq != nil {
		return *dp.Eq
	}
	return 0
}

// alarmText turns an alarm rule's template into the wiring's: the alarm
// engine's {tag}, {member}, {type} and {path} become the instance's name
// and the literals the wiring knows, and {desc} stays for the resolver to
// fill from the instance's desc.
func (d *device) alarmText(s, member string) string {
	return strings.NewReplacer(
		"{tag}", "{name}", "{member}", member, "{type}", d.prof.TypeName(),
		"{path}", "{name}."+member,
	).Replace(s)
}

// addr is a point's driver keys: the manifest columns the profile's row
// already uses.
func (d *device) addr(pt devprofile.Point) (map[string]any, error) {
	switch d.prof.Protocol {
	case devprofile.ProtoModbus:
		a := map[string]any{"table": pt.Table, "address": int(pt.Address), "format": pt.Format}
		if pt.Scale != 0 {
			a["scale"] = pt.Scale
		}
		if pt.Offset != 0 {
			a["offset"] = pt.Offset
		}
		return a, nil
	case devprofile.ProtoOPCUA:
		// The node id keeps its {param}s for the wiring layer to fill; the
		// namespace is the profile's URI for the node's index, when it
		// names one (a placeholder is addressed by index alone, which
		// naut check says).
		a := map[string]any{"node": pt.NodeID, "type": opcuaTypes[pt.Type]}
		if pt.Wire != "" {
			a["type"] = pt.Wire
		}
		if ns := devprofile.NodeNamespace(pt.NodeID); ns > 0 {
			if uri := d.prof.Namespace(ns); uri != "" && !devprofile.IsPlaceholderNamespace(uri) {
				a["namespace"] = uri
			} else {
				// The profile's URI for the index is a stand-in: the node
				// is addressed by index on purpose, as a devices: row has
				// always done (naut check says so).
				a["by-index"] = true
			}
		}
		return a, nil
	}
	return nil, fmt.Errorf("device %s: protocol %s has no wiring", d.Name, d.prof.Protocol)
}

// wiringName is the name of the wiring a row uses: its profile's id as an
// IEC identifier (a wiring name must be one), and, for a row that names a
// driver: section, that too: the section is the wiring's source, so rows of
// one profile that name different sections are different wirings.
func wiringName(d *device) string {
	n := strings.NewReplacer("-", "_", ".", "_").Replace(d.prof.ID)
	if d.Driver == "" {
		return n
	}
	return n + "_" + strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' {
			return r
		}
		return '_'
	}, d.Driver)
}

// profileUnitID is the unit id the profile answers to.
func (d *device) profileUnitID() uint8 {
	if m := d.prof.Modbus; m != nil {
		return m.UnitID
	}
	return 0
}

// instance is the row as an instance of its profile's wiring.
func (d *device) instance(wiringName string) (wiring.Instance, error) {
	desc := d.Desc
	if desc == "" {
		desc = d.prof.Title
	}
	in := wiring.Instance{
		Name: d.Name, Type: d.prof.TypeName(), Wiring: wiringName, Desc: desc,
		Params: map[string]any{}, Pos: wiring.Pos{File: "devices: " + d.Name},
	}
	switch d.prof.Protocol {
	case devprofile.ProtoModbus:
		host, port, err := d.hostPort()
		if err != nil {
			return in, fmt.Errorf("device %s: %w", d.Name, err)
		}
		in.Params["endpoint"] = net.JoinHostPort(strings.Trim(host, "[]"), strconv.Itoa(port))
		in.Params["unit-id"] = int(d.unitID())
	case devprofile.ProtoOPCUA:
		ep, err := d.prof.OPCUAEndpoint(d.Endpoint)
		if err != nil {
			return in, fmt.Errorf("device %s: %w", d.Name, err)
		}
		in.Params["endpoint"] = ep
	}
	for _, k := range sortedParamKeys(d.Params) {
		in.Params[k] = d.Params[k]
	}
	if o := d.OfflineAlarm; o != nil {
		switch {
		case o.Off:
			in.OfflineAlarm = &wiring.Offline{Off: true}
		case o.Priority != "" || o.OnDelay != "":
			in.OfflineAlarm = &wiring.Offline{All: &wiring.Tuning{Priority: o.Priority, OnDelay: o.OnDelay}}
		}
	}
	return in, nil
}

func sortedParamKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// opcuaTypes is the OPC UA built-in type an IEC point type is written as.
var opcuaTypes = map[string]string{
	"BOOL": "Boolean", "BYTE": "Byte", "INT": "Int16", "UINT": "UInt16", "WORD": "UInt16",
	"DINT": "Int32", "UDINT": "UInt32", "DWORD": "UInt32", "LINT": "Int64", "ULINT": "UInt64",
	"REAL": "Float", "LREAL": "Double", "STRING": "String",
}
