//go:build !js

// The protocol half of the manifest loader: every field driver, the
// Sparkplug edge node and the OPC UA server. The js/wasm build (the
// browser playground) has no network, so it swaps this file for
// project_js.go and links none of these packages.

package project

import (
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"net"
	"net/netip"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/joyautomation/nautilus/eip"
	"github.com/joyautomation/nautilus/hw"
	"github.com/joyautomation/nautilus/internal/iolist"
	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/modbus"
	"github.com/joyautomation/nautilus/opcua"
	opcuaserver "github.com/joyautomation/nautilus/opcua/server"
	"github.com/joyautomation/nautilus/optommp"
	"github.com/joyautomation/nautilus/plcnext"
	"github.com/joyautomation/nautilus/profinet"
	"github.com/joyautomation/nautilus/prom"
	"github.com/joyautomation/nautilus/redfish"
	"github.com/joyautomation/nautilus/replay"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/siemens/live"
	"github.com/joyautomation/nautilus/siemens/webapi"
	"github.com/joyautomation/nautilus/snmp"
	"github.com/joyautomation/nautilus/sparkplug"
	sphost "github.com/joyautomation/nautilus/sparkplug/host"
	"github.com/joyautomation/nautilus/wirebind"
	"github.com/joyautomation/nautilus/wiring"
)

// checkNetworkSections validates the server sections that open sockets,
// offline, so naut check reports them before anything listens.
func checkNetworkSections(m Manifest) error {
	// A replica set's standby is silent on the PROFINET network (#790), but
	// on takeover the PLC re-assigns the station address, which the new
	// leader must already hold: the floating address has to be in place
	// first. Until `redundancy:` can name it and check it (#787 step 6),
	// the combination is refused.
	//
	// The plcnext driver has a write gate (#863), but what a standby's
	// gated driver does to its own controller (on shm the shim's watchdog
	// zeroes its outputs) and how BusConductor hands over are not designed
	// or tested. Refused until PLCnext under redundancy is (#710).
	if m.Redundancy != nil {
		for _, d := range append([]DriverConfig{m.Driver}, m.Drivers...) {
			switch t := strings.ToLower(d.Type); {
			case strings.HasPrefix(t, "profinet"):
				return fmt.Errorf("driver %s with redundancy: is not supported yet: a takeover needs the station's floating IP address on the new leader, and redundancy: cannot name and check one yet (#787 step 6)", d.Type)
			case t == "plcnext":
				return fmt.Errorf("driver plcnext with redundancy: is not supported yet: a standby's driver and the Axioline bus hand-over are not designed or tested yet; PLCnext under redundancy is #710")
			case t == "siemens":
				// Both replicas would hold a Web API session on the CPU,
				// and the driver has no send gate yet to keep the
				// standby's requests within the pair's budget (#1500).
				return fmt.Errorf("driver siemens with redundancy: is not supported yet: the driver has no send gate yet, so a standby would read the CPU as hard as the leader (#1500)")
			}
		}
	}
	if m.OPCUA != nil && m.OPCUA.Endpoint != "" {
		if _, _, err := opcuaserver.ParseEndpoint(m.OPCUA.Endpoint); err != nil {
			return err
		}
	}
	if m.OPCUA != nil && m.OPCUA.ApplicationURI != "" {
		if err := opcuaserver.CheckApplicationURI(m.OPCUA.ApplicationURI); err != nil {
			return err
		}
	}
	return nil
}

// Sparkplug builds the manifest's Sparkplug edge node, nil without a
// sparkplug: section. extra are options naut run adds (a redundant
// pair's, #798). Under redundancy each replica's MQTT client id is its
// own: the client id (or "<group>-<edge>") then "-<member>", the pair
// member's name, or the pod's (POD_NAME) under a Lease election, so the
// broker never drops one replica's session for the other's.
func (p *Project) Sparkplug(rt *runtime.Runtime, extra ...sparkplug.Option) (*sparkplug.Node, error) {
	c := p.sparkplug
	if c == nil {
		return nil, nil
	}
	if c.Broker == "" || c.GroupID == "" {
		return nil, fmt.Errorf("sparkplug: broker and group-id are required")
	}
	edge := c.EdgeNode
	if edge == "" {
		edge = p.Name
	}
	cfg := sparkplug.Config{
		BrokerURL:       c.Broker,
		GroupID:         c.GroupID,
		EdgeNode:        edge,
		ClientID:        c.ClientID,
		Username:        c.Username,
		Password:        os.Getenv("NAUTILUS_MQTT_PASSWORD"),
		PrimaryHostID:   c.PrimaryHost,
		PublishInterval: time.Duration(c.PublishInterval),
		BdSeqFile:       c.BdSeqFile,
		Keepalive:       c.Keepalive.orZero(),

		DeviceDeathDelay: time.Duration(c.DeviceDeathDelay),
	}
	cfg.ClientID = sparkplugClientID(c.ClientID, c.GroupID, edge, p.sparkplugMember())
	if c.PrimaryHostOffline == "disconnect" { // Load refused anything but buffer/disconnect
		cfg.PrimaryHostOffline = sparkplug.HostOfflineDisconnect
	}
	rbe := func(r RBEConfig) sparkplug.RBE {
		return sparkplug.RBE{
			Deadband:    r.Deadband,
			MinInterval: time.Duration(r.MinInterval),
			MaxInterval: time.Duration(r.MaxInterval),
			Disable:     r.EveryChange,
		}
	}
	var opts []sparkplug.Option
	if c.StoreForward > 0 {
		opts = append(opts, sparkplug.WithStoreForward(c.StoreForward))
		if c.StoreForwardFile != "" { // Load refused it without store-forward
			opts = append(opts, sparkplug.WithStoreForwardFile(c.StoreForwardFile))
		}
	}
	if c.FlattenUDTs {
		opts = append(opts, sparkplug.WithFlattenUDTs())
	}
	if c.DefaultClass != nil {
		opts = append(opts, sparkplug.WithDefaultRBE(rbe(*c.DefaultClass)))
	}
	for name, r := range c.Classes {
		opts = append(opts, sparkplug.WithPublishClass(name, rbe(r)))
	}
	for class, patterns := range c.MetricClasses {
		opts = append(opts, sparkplug.WithMetricClass(class, patterns...))
	}
	devices, err := sparkplugDevicesLive(p.drivers, p.currentDriver)
	if err != nil {
		return nil, err
	}
	for _, d := range declaredOnly(devices, declaredNames(p.Runtime, rt)) {
		opts = append(opts, sparkplug.WithDevice(d))
	}
	opts = append(opts, sparkplug.WithWritable(c.Writable...))
	if p.wired != nil {
		opts = append(opts, sparkplug.WithTemplateMeta(templateMeta(p.wired)))
	}
	if p.Auth != nil {
		// Under an auth: block a command writes only what auth.sparkplug
		// allows, and naut run hands the node that policy (SetIdentity):
		// until it does, every command write is refused, never let
		// through on the write gate alone (#708 PR 8b).
		opts = append(opts, sparkplug.WithIdentityRequired())
	}
	return sparkplug.New(rt, cfg, append(opts, extra...)...)
}

// sparkplugClientID is the edge node's MQTT client id: the manifest's (or
// "<group>-<edge>"), then "-<member>" under redundancy. "" leaves the
// node's default.
func sparkplugClientID(id, group, edge, member string) string {
	if member == "" {
		return id
	}
	if id == "" {
		id = group + "-" + edge
	}
	return id + "-" + member
}

// sparkplugMember names this replica in its MQTT client id: the pair
// member, the pod under a Lease election, "" without redundancy.
func (p *Project) sparkplugMember() string {
	if p.Member != "" {
		return p.Member
	}
	if p.Redundancy != nil {
		return os.Getenv("POD_NAME")
	}
	return ""
}

// sparkplugDevices makes each field connection a Sparkplug device
// (edge-collector.md §3): one per source of a driver that holds several
// (modbus, snmp, redfish, prometheus), named by the source id, and one per
// driver that is a single connection (eip, sparkplug-host, replay), named
// by the driver. Each births and dies with its own connection, so one dead
// meter never takes another device's DBIRTH with it. The memory loopback
// is no connection and makes no device; its tags, like every tag no
// connection delivers (program state, outputs), publish at node level.
func sparkplugDevices(drivers []nio.NamedDriver) ([]sparkplug.Device, error) {
	return sparkplugDevicesLive(drivers, nil)
}

// sparkplugDevicesLive is sparkplugDevices with each device's health asked
// of the driver that runs now (current, by driver name), not the one Load
// built: an I/O configuration applied live (#706) replaces a driver.
func sparkplugDevicesLive(drivers []nio.NamedDriver, current func(name string) nio.Driver) ([]sparkplug.Device, error) {
	var out []sparkplug.Device
	from := map[string]string{} // device id → where it came from, for a collision
	add := func(d sparkplug.Device, origin string) error {
		if prev, dup := from[d.ID]; dup {
			return fmt.Errorf("sparkplug: device %q is both %s and %s — each connection is its own Sparkplug device, so rename one", d.ID, prev, origin)
		}
		from[d.ID] = origin
		out = append(out, d)
		return nil
	}
	for _, nd := range drivers {
		name := nd.Name
		switch drv := nd.Driver.(type) {
		case nio.ConnectionReporter:
			for _, c := range drv.Connections() {
				id := c.ID
				health := func() bool { return drv.ConnectionUp(id) }
				if current != nil {
					health = func() bool {
						if cur, ok := current(name).(nio.ConnectionReporter); ok {
							return cur.ConnectionUp(id)
						}
						return drv.ConnectionUp(id)
					}
				}
				err := add(sparkplug.Device{
					ID:     id,
					Tags:   c.Inputs,
					Health: health,
				}, fmt.Sprintf("source %q of driver %q", id, nd.Name))
				if err != nil {
					return nil, err
				}
			}
		case *memoryRest:
			// No connection, so no device, as a lone memory driver.
		case interface{ InputNames() []string }:
			health := driverHealth(nd.Driver)
			if health != nil && current != nil {
				built := health
				health = func() bool {
					if cur := current(name); cur != nil && !sameDriver(cur, nd.Driver) {
						if h := driverHealth(cur); h != nil {
							return h()
						}
					}
					return built()
				}
			}
			err := add(sparkplug.Device{
				ID:     nd.Name,
				Tags:   drv.InputNames(),
				Health: health,
			}, fmt.Sprintf("driver %q", nd.Name))
			if err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// declaredOnly keeps, of each device's tags, the ones the project declares
// in any role. The runtime never puts an undeclared driver input in the tag
// store, so an undeclared tag (a driver companion such as
// <source>__Outages that no tag file names) would never arrive: the device
// would wait out its birth delay for it and be born without it anyway. Left
// out, it neither delays the DBIRTH nor appears in it. A declared tag of
// any role stays, so a polled writable binding declared role: output keeps
// riding its device.
//
// A device that had tags and has none declared is dropped, as it was before
// the filter: its tags could never arrive, so it was never born. A device
// that delivers no tags at all is kept (it births on health alone).
func declaredOnly(devs []sparkplug.Device, declared map[string]bool) []sparkplug.Device {
	out := make([]sparkplug.Device, 0, len(devs))
	for _, d := range devs {
		if len(d.Tags) == 0 {
			out = append(out, d)
			continue
		}
		var tags []string
		for _, name := range d.Tags {
			if declared[name] {
				tags = append(tags, name)
			}
		}
		if len(tags) == 0 {
			continue
		}
		d.Tags = tags
		out = append(out, d)
	}
	return out
}

// driverHealth adapts a field driver's connection state onto the bool a
// Sparkplug device gates DBIRTH/DDEATH with, for a driver that is one
// connection as a whole. nil means the driver has no notion of a
// connection (replay) and its device is always healthy.
//
// eip is healthy once connected AND primed: its snapshot fills tag by tag
// during a poll, and on a controller where the first poll is slow (struct
// roots refused, read member by member) a DBIRTH sent as soon as the link
// came up carried only the tags read so far, and the rest rebirthed the node.
func driverHealth(d nio.Driver) func() bool {
	if u, ok := d.(interface{ Unwrap() nio.Driver }); ok {
		// a driver carrying devices (devbind) is as healthy as the driver it is
		return driverHealth(u.Unwrap())
	}
	switch drv := d.(type) {
	case *eip.Driver:
		return func() bool { h := drv.Health(); return h.Connected && h.Primed }
	case *sphost.Driver:
		return func() bool { return drv.Status().Connected }
	case *opcua.Driver:
		return drv.Online
	case *profinet.DeviceDriver:
		return func() bool { h := drv.Health(); return h.AR == "data" }
	case *optommp.Driver:
		// What <id>__Online delivers: a session is up and, when
		// streaming, the stream is not late (#861 G2).
		return func() bool { return drv.Health().Online }
	case *plcnext.Driver:
		return func() bool { return drv.Health().Online }
	case *live.Driver:
		return drv.Online // what <name>__Online delivers
	}
	return nil
}

// buildChannel builds a checked channels: entry's transport.
func buildChannel(c ChannelConfig) (runtime.ChannelIO, error) {
	if SimOnly() {
		return offlineChannel{}, nil
	}
	slot := 0
	if c.Slot != nil {
		slot = *c.Slot
	}
	return eip.NewChannel(c.Host, slot, c.Port, nil), nil
}

// oneDriverPerModbusDevice refuses a Modbus device (host:port and unit id)
// that two drivers: entries poll (#1721). Each driver's own contributors
// are compared as they merge (wirebind.MergeModbusAs), but two drivers were
// never compared: both would poll the device and both could write it, and
// the device keeps whichever write came last. A bit command's
// read-modify-write and a write held for a timed-out request are kept in
// order on one driver's connection to a host (#1531), not across two, so
// two drivers race even on different bits of one register: the refusal is
// outright, whatever either writes. It runs on the built drivers, so a
// manifest file, a devices: row, a wiring instance and an I/O list module
// are each seen as the source it becomes, at naut check, at start and on a
// live I/O apply (each builds through buildDrivers; a kept configuration's
// restore, which mixes kept and deployed units, checks its own set:
// restoreUnits). configs are the entries named was built from, in order.
//
// Two sources of ONE driver on one device stay allowed, deliberately: word
// and byte order are per source, so splitting a device into two sources is
// how a meter with mixed word order is read, and those sources share one
// connection, which keeps their writes in order. Do not widen this compare
// to pairs within a driver.
func oneDriverPerModbusDevice(fsys fs.FS, named []nio.NamedDriver, configs []DriverConfig) error {
	if SimOnly() {
		return nil // no Modbus driver is built, and nothing polls a device
	}
	type poller struct {
		at     int // index in named
		source string
	}
	seen := map[string]poller{}
	ports := map[string]int{} // a serial port -> the driver that opens it
	for i, nd := range named {
		if i >= len(configs) || !strings.EqualFold(configs[i].Type, "modbus") {
			continue
		}
		md, ok := nd.Driver.(interface{ Manifest() modbus.Manifest })
		if !ok {
			// Fail closed: a Modbus driver this cannot see into could poll
			// any device.
			return fmt.Errorf("driver %s: a modbus driver that does not report its sources (%T): the one-device check cannot see it", nd.Name, nd.Driver)
		}
		for _, src := range md.Manifest().Sources {
			if src.Serial != "" {
				// A serial port is opened by one holder, whatever the unit.
				if at, held := ports[src.LinkName()]; held && at != i {
					return fmt.Errorf("serial port %s is used by driver %s and driver %s: a port has one opener. Put the devices on it under one driver", src.LinkName(), named[at].Name, nd.Name)
				}
				ports[src.LinkName()] = i
			}
			dev := modbusDevice(src)
			prev, dup := seen[dev]
			if !dup {
				seen[dev] = poller{i, src.ID}
				continue
			}
			if prev.at == i {
				continue // one driver, one connection: see above
			}
			first := sourceOrigin(fsys, configs[prev.at], named[prev.at].Name, prev.source)
			second := sourceOrigin(fsys, configs[i], nd.Name, src.ID)
			return fmt.Errorf("modbus device %s is polled by driver %s (%s) and driver %s (%s): one device, two connections, and both may write it (the device keeps whichever write came last). %s, or give one its own unit-id if a gateway fronts two devices",
				dev, named[prev.at].Name, first.what, nd.Name, second.what, oneDeviceFix(first, second))
		}
	}
	return nil
}

// origin is where a Modbus source of a driver comes from, for the fix
// text: a source of a manifest file, a devices: row, a wiring instance or
// an I/O list module.
type origin struct {
	kind string // "manifest", "row", "instance", "module"
	name string // the source, row, instance or module
	file string // the manifest or I/O list file
	what string // how the error names it
}

// sourceOrigin finds which of c's contributors made source id (c built as
// driver name). Each contributor is derived again: this runs only to word
// an error.
func sourceOrigin(fsys fs.FS, c DriverConfig, name, id string) origin {
	c.Name = name
	has := func(m modbus.Manifest) bool {
		for _, s := range m.Sources {
			if strings.EqualFold(s.ID, id) {
				return true
			}
		}
		return false
	}
	if c.ioList != nil {
		if m, _ := c.ioList.ModbusManifest(wiredOwns(c, c.Name)); has(m) {
			return origin{"module", id, c.ioList.File.Name, fmt.Sprintf("I/O list module %s in %s", id, c.ioList.File.Name)}
		}
	}
	if c.wired != nil {
		for _, in := range c.wired.Instances {
			for _, cn := range in.Conns {
				if cn.DriverType == "modbus" && strings.EqualFold(cn.ID, id) && wiredOwns(c, c.Name)(cn.Driver) {
					return origin{"instance", in.Name, "", "wiring instance " + in.Name}
				}
			}
		}
	}
	if c.devices != nil {
		if m, err := c.devices.MergeModbus(modbus.Manifest{}); err == nil && has(m) {
			return origin{"row", id, "", "devices: row " + id}
		}
	}
	if c.Manifest == "" {
		return origin{"manifest", id, "", "source " + id}
	}
	return origin{"manifest", id, c.Manifest, fmt.Sprintf("source %s in %s", id, c.Manifest)}
}

// oneDeviceFix is the fix for one device two drivers poll, worded so that
// doing it loads: moving a wiring instance or an I/O list module onto the
// other driver would only meet that driver's own one-device rule, so the
// fix is one poller, carrying the other's points.
func oneDeviceFix(first, second origin) string {
	if first.kind == "manifest" && second.kind == "manifest" {
		into := "source " + first.name
		if first.file != "" {
			into += " in " + first.file
		}
		from := second.name
		if second.file != "" {
			from += " from " + second.file
		}
		return fmt.Sprintf("Poll it from one source: move the tags of source %s into %s and remove %s (a second source on one device belongs in the same manifest only for a different word or byte order, and never with two writable tags on one address)", second.name, into, from)
	}
	return fmt.Sprintf("Poll it from one of them: remove %s and carry its points %s, or remove %s and carry its points %s", second.what, carry(first), first.what, carry(second))
}

// carry is where a removed poller's points go on o.
func carry(o origin) string {
	switch o.kind {
	case "instance":
		return "as members of instance " + o.name
	case "module":
		return fmt.Sprintf("as signals of module %s in %s", o.name, o.file)
	case "row":
		return "through devices: row " + o.name
	}
	if o.file == "" {
		return "as tags of source " + o.name
	}
	return fmt.Sprintf("as tags of source %s in %s", o.name, o.file)
}

// modbusDevice is the device a Modbus source polls, one spelling per
// device: an IP address in its canonical form (an IPv4-mapped IPv6 address
// as IPv4, "0:0:0:0:0:0:0:1" as "::1"), a host name lower cased with no
// trailing dot, the port (502 when none), and the unit id. Two names for
// one address (a host name and its IP) are not seen as one device.
func modbusDevice(src modbus.Source) string {
	if src.Serial != "" {
		return fmt.Sprintf("serial %s unit %d", src.LinkName(), src.UnitID)
	}
	host, _, _ := modbus.SplitHost(src.Host) // a hand-written "[::1]" is the bare address
	if a, err := netip.ParseAddr(host); err == nil {
		host = a.Unmap().WithZone("").String()
	} else {
		host = strings.TrimSuffix(strings.ToLower(host), ".")
	}
	port := src.Port
	if port == 0 {
		port = 502
	}
	return fmt.Sprintf("%s unit %d", net.JoinHostPort(host, strconv.Itoa(int(port))), src.UnitID)
}

// opcuaManifest is what an opcua-client driver binds: an OPC UA devices:
// row's manifest, derived from its vendored profile (device-library.md
// §3), else the manifest file the entry names. A live I/O apply
// (ioconfig.go) hashes and diffs it, so a profile edit is a change.
func opcuaManifest(fsys fs.FS, d DriverConfig) (opcua.Manifest, error) {
	if d.opcuaDevice != "" {
		for _, od := range d.devices.OPCUADevices() {
			if od.Name == d.opcuaDevice {
				return od.Manifest, nil
			}
		}
		return opcua.Manifest{}, fmt.Errorf("driver opcua-client: no OPC UA device %s", d.opcuaDevice)
	}
	var conns []wirebind.OPCUAConn
	if d.wired != nil {
		var problems []wiring.Problem
		conns, problems = d.wired.OPCUAConns()
		if err := wiring.Err(problems); err != nil {
			return opcua.Manifest{}, err
		}
	}
	if d.wiredConn != "" {
		// An instance's own session: its bindings are the manifest.
		for _, oc := range conns {
			if !oc.Conn.Shared && oc.Conn.ID == d.wiredConn {
				// An IO-Link master's session also binds its ports' process
				// data out, hidden: only the ports' gate writes them.
				tags := append(append([]opcua.TagBinding(nil), oc.Tags...), d.devices.PortOutBindings(d.wiredConn)...)
				return opcua.Manifest{Namespaces: []string{"http://opcfoundation.org/UA/"}, Tags: tags}, nil
			}
		}
		return opcua.Manifest{}, fmt.Errorf("driver opcua-client: no instance connection %s", d.wiredConn)
	}
	om := opcua.Manifest{Namespaces: []string{"http://opcfoundation.org/UA/"}}
	if d.Manifest == "" && d.wired == nil {
		return opcua.Manifest{}, fmt.Errorf("driver opcua-client: manifest (the opcua_manifest.yaml `naut opcua import` writes) is required")
	}
	if d.Manifest != "" {
		raw, err := fs.ReadFile(fsys, path.Clean(d.Manifest))
		if err != nil {
			return opcua.Manifest{}, fmt.Errorf("driver opcua-client: %w", err)
		}
		if om, err = opcua.ParseManifest(raw); err != nil {
			return opcua.Manifest{}, fmt.Errorf("driver opcua-client: %s: %w", d.Manifest, err)
		}
	}
	// The instances that share this driver's session: their bindings join
	// its manifest, so check, run and a live I/O apply see one manifest.
	owns := wiredOwns(d, d.Name)
	for _, oc := range conns {
		if !oc.Conn.Shared || !owns(oc.Conn.Driver) {
			continue
		}
		merged, err := wirebind.MergeOPCUA(om, oc.Tags)
		if err != nil {
			return opcua.Manifest{}, fmt.Errorf("driver %s: instance %s: %w", d.Name, oc.Instance, err)
		}
		om = merged
	}
	return om, nil
}

// modbusManifest is what a modbus driver: entry polls: its manifest file,
// with the project's devices: merged in. A live I/O apply (ioconfig.go)
// diffs it source by source.
func modbusManifest(fsys fs.FS, d DriverConfig) (modbus.Manifest, error) {
	if d.Manifest == "" && d.devices == nil && d.wired == nil && d.ioList == nil {
		return modbus.Manifest{}, fmt.Errorf("driver modbus: manifest (the imported modbus_manifest.yaml) is required")
	}
	var mm modbus.Manifest
	if d.Manifest != "" {
		raw, err := fs.ReadFile(fsys, path.Clean(d.Manifest))
		if err != nil {
			return mm, fmt.Errorf("driver modbus: %w", err)
		}
		// ParseManifest decodes with KnownFields semantics, so a typo is an
		// error rather than a silently dropped binding.
		if mm, err = modbus.ParseManifest(raw); err != nil {
			return mm, fmt.Errorf("driver modbus: %s: %w", d.Manifest, err)
		}
	}
	if d.devices != nil {
		// The project's devices: (device-library.md §3.1), merged into
		// the same driver so they share its scan and its status row.
		var err error
		if mm, err = d.devices.MergeModbus(mm); err != nil {
			return mm, fmt.Errorf("driver modbus: %w", err)
		}
	}
	if d.wired != nil {
		// The struct wiring instances on this driver (#1458): a source per
		// instance and a binding per from: and to: member, named by the
		// member's full path, the key the runtime delivers and pushes.
		add, problems := d.wired.ModbusManifest(wiredOwns(d, d.Name))
		if err := wiring.Err(problems); err != nil {
			return mm, err
		}
		var err error
		if mm, err = wirebind.MergeModbus(mm, add); err != nil {
			return mm, fmt.Errorf("driver modbus: %w", err)
		}
	}
	if d.ioList != nil {
		// The I/O list's modules on this driver (#1706): a source per
		// module and a binding per row, named by the row's tag.
		add, problems := d.ioList.ModbusManifest(wiredOwns(d, d.Name))
		if err := iolist.Err(problems); err != nil {
			return mm, err
		}
		var err error
		if mm, err = wirebind.MergeModbusAs(mm, add, "I/O list module"); err != nil {
			return mm, fmt.Errorf("driver modbus: %s: %w", d.ioList.File.Name, err)
		}
	}
	return mm, nil
}

// noSerialUnderRedundancy refuses a serial Modbus source in a redundant
// project: a bus has one master, and unlike a socket a serial port cannot
// be reset at the fence, so bytes still in the adapter go out after the send
// deadline. A driver whose manifest does not load is left to its build.
func noSerialUnderRedundancy(fsys fs.FS, configs []DriverConfig) error {
	for _, c := range configs {
		if !strings.EqualFold(c.Type, "modbus") {
			continue
		}
		mm, err := modbusManifest(fsys, c)
		if err != nil {
			continue
		}
		for _, src := range mm.Sources {
			if src.Serial != "" {
				return fmt.Errorf("modbus source %s is on serial port %s, and redundancy: does not support serial sources: a serial bus has one master and its port cannot be fenced at a takeover. Poll it over Modbus TCP (a serial gateway), or remove redundancy:", src.ID, src.Serial)
			}
		}
	}
	return nil
}

func buildDriver(fsys fs.FS, d DriverConfig) (nio.Driver, error) {
	if err := statusTagsOnlyOnRuntime(d); err != nil {
		return nil, err
	}
	switch d.Validate {
	case "", "live", "static":
	default:
		return nil, fmt.Errorf("driver %s: validate: %q is not live or static", d.Type, d.Validate)
	}
	// Before sim-only, which builds no host: check refuses it there too.
	if strings.ToLower(d.Type) == "sparkplug-host" {
		if err := checkKeepalive(d.Keepalive); err != nil {
			return nil, fmt.Errorf("driver sparkplug-host: %w", err)
		}
	}
	if drv, handled, err := simBuildDriver(d); handled {
		return drv, err
	}
	switch strings.ToLower(d.Type) {
	case "", "memory":
		// Loopback for bring-up: inputs read back whatever was written,
		// so logic and HMI run before any field hardware exists.
		return nio.NewMemory(), nil
	case "eip":
		if d.Host == "" {
			return nil, fmt.Errorf("driver eip: host is required")
		}
		if d.Manifest == "" {
			return nil, fmt.Errorf("driver eip: manifest (the imported tag manifest .yaml) is required")
		}
		raw, err := fs.ReadFile(fsys, path.Clean(d.Manifest))
		if err != nil {
			return nil, fmt.Errorf("driver eip: %w", err)
		}
		var em eip.Manifest
		dec := yaml.NewDecoder(strings.NewReader(string(raw)))
		dec.KnownFields(true)
		if err := dec.Decode(&em); err != nil {
			return nil, fmt.Errorf("driver eip: %s: %w", d.Manifest, err)
		}
		if d.wired != nil {
			// The instances on this controller (struct wiring, #1458 slice
			// 12): their bindings join the imported manifest, which holds
			// the UDTs a fill reads.
			add, problems := d.wired.EIPManifest(wiredOwns(d, d.Name), em)
			if err := wiring.Err(problems); err != nil {
				return nil, fmt.Errorf("driver eip: %w", err)
			}
			em.Tags = append(em.Tags, add...)
		}
		// The controller's connection status, as a BOOL input the logic
		// checks before trusting its values: "<driver name>__Online" —
		// eip__Online for an unnamed driver: section.
		opts := []eip.Option{eip.WithSlot(d.Slot), eip.WithOnlineTag(onlineTagFor(d.Name, "eip"))}
		// "host:port" reaches a controller (or `naut logix emulate`) off
		// the standard 44818 — a bare host keeps the default.
		host := d.Host
		if h, p, err := net.SplitHostPort(host); err == nil {
			port, err := strconv.Atoi(p)
			if err != nil || port <= 0 || port > 65535 {
				return nil, fmt.Errorf("driver eip: host %q: bad port %q", d.Host, p)
			}
			host = h
			opts = append(opts, eip.WithPort(port))
		}
		if d.ScanRate != 0 {
			opts = append(opts, eip.WithScanRate(time.Duration(d.ScanRate)))
		}
		for name, rate := range d.ScanClasses {
			opts = append(opts, eip.WithScanClass(name, time.Duration(rate)))
		}
		for _, class := range sortedClassNames(d.TagClasses) {
			patterns := d.TagClasses[class]
			opts = append(opts, eip.WithTagClass(class, patterns...))
		}
		return eip.New(host, em, opts...)
	case "sparkplug-host":
		// A Sparkplug B host application: consume a whole group of edge
		// nodes as INPUT tags, send operator writes back as NCMD/DCMD.
		//
		// host.New NEVER dials — buildDriver runs inside `naut check`
		// and `naut build`, i.e. in CI with no broker — so everything
		// that can fail on bad configuration fails here, offline, and the
		// connection is Start's job. Same split as eip.
		if d.Broker == "" {
			return nil, fmt.Errorf("driver sparkplug-host: broker is required (tcp://host:1883)")
		}
		if d.HostID == "" {
			return nil, fmt.Errorf("driver sparkplug-host: host-id is required (the STATE topic spBv1.0/STATE/<host-id>)")
		}
		if d.Manifest == "" {
			return nil, fmt.Errorf("driver sparkplug-host: manifest (the imported sparkplug manifest .yaml) is required")
		}
		// A host that subscribed to every group would consume other
		// projects' traffic silently; name the group you mean.
		if d.GroupID == "" && len(d.GroupIDs) == 0 {
			return nil, fmt.Errorf("driver sparkplug-host: group-id (or group-ids) is required")
		}
		raw, err := fs.ReadFile(fsys, path.Clean(d.Manifest))
		if err != nil {
			return nil, fmt.Errorf("driver sparkplug-host: %w", err)
		}
		// ParseManifest decodes with KnownFields(true), so a typo is an
		// error rather than a silently dropped binding.
		hm, err := sphost.ParseManifest(raw)
		if err != nil {
			return nil, fmt.Errorf("driver sparkplug-host: %s: %w", d.Manifest, err)
		}
		if d.wired != nil {
			// The instances reading this group (struct wiring, #1458 slice
			// 14b): their fills' bindings join the imported manifest, which
			// holds the Template types and the nodes a fill names.
			add, problems := d.wired.SparkplugManifest(wiredOwns(d, d.Name), hm)
			if err := wiring.Err(problems); err != nil {
				return nil, fmt.Errorf("driver sparkplug-host: %w", err)
			}
			if d.Primary != nil && !*d.Primary {
				for _, b := range add {
					if b.Command {
						return nil, fmt.Errorf("driver sparkplug-host: %s is a both: member, and this host is primary: false, a passive consumer that sends no command: set primary: true, or make the member from:", b.Name)
					}
				}
			}
			hm.Tags = append(hm.Tags, add...)
		}
		if err := checkCommandMaxAge(d.CommandMaxAge); err != nil {
			return nil, fmt.Errorf("driver sparkplug-host: %w", err)
		}
		cfg := hostConfig(d)
		opts := []sphost.Option{sphost.WithLogger(slog.Default().With("driver", "sparkplug-host"))}
		if d.OnUnknown != "" {
			opts = append(opts, sphost.WithDiscovery(d.OnUnknown))
		}
		return sphost.New(hm, cfg, opts...)
	case "modbus":
		// Modbus TCP: every polled field device on a skid or site (brief
		// docs/design/modbus.md). modbus.New NEVER dials — it validates the
		// manifest and computes the block-read plan offline, so `nautilus
		// check` and `build` pass with no device in sight, the same split
		// eip and sparkplug-host make. The config keys are eip's, reused
		// wholesale: manifest, scan-rate, scan-classes, tag-classes.
		mm, err := modbusManifest(fsys, d)
		if err != nil {
			return nil, err
		}
		opts := []modbus.Option{modbus.WithLogger(slog.Default().With("driver", "modbus"))}
		if d.ScanRate != 0 {
			opts = append(opts, modbus.WithScanRate(time.Duration(d.ScanRate)))
		}
		for name, rate := range d.ScanClasses {
			opts = append(opts, modbus.WithScanClass(name, time.Duration(rate)))
		}
		for _, class := range sortedClassNames(d.TagClasses) {
			patterns := d.TagClasses[class]
			opts = append(opts, modbus.WithTagClass(class, patterns...))
		}
		md, err := modbus.New(mm, opts...)
		if err != nil || d.devices == nil {
			return md, err
		}
		return d.devices.WrapModbus(md), nil
	case "snmp", "redfish", "prometheus":
		// The IT-hardware drivers (brief docs/design/it-drivers.md): a
		// switch, a PDU or a UPS over SNMP, a server BMC over Redfish, a
		// commodity host over node_exporter — all delivering the same UDT
		// set on hw.Base, and all wired exactly like modbus: a generated
		// manifest, New never dials, the eip keys reused as poll intervals.
		// Secrets never enter the manifest; an unset credential variable
		// is a `naut check` warning, not a load error, because check runs
		// on laptops that have no secrets.
		if d.Manifest == "" {
			return nil, fmt.Errorf("driver %s: manifest (the imported %s_manifest.yaml) is required", d.Type, d.Type)
		}
		raw, err := fs.ReadFile(fsys, path.Clean(d.Manifest))
		if err != nil {
			return nil, fmt.Errorf("driver %s: %w", d.Type, err)
		}
		log := slog.Default().With("driver", d.Type)
		switch d.Type {
		case "snmp":
			m, err := snmp.ParseManifest(raw)
			if err != nil {
				return nil, fmt.Errorf("driver snmp: %s: %w", d.Manifest, err)
			}
			for _, c := range d.wired.ITClaims("snmp", wiredOwns(d, d.Name)) {
				for i := range m.Tags {
					if strings.EqualFold(m.Tags[i].Name, c.Tag) {
						m.Tags[i].Name = c.Key
					}
				}
				for i := range m.Writes {
					if strings.EqualFold(m.Writes[i].Tag, c.Tag) {
						m.Writes[i].Tag = c.Key
					}
				}
			}
			if m.Writes, err = cloneITWrites(m.Writes, d.wired.ITWriteClaims("snmp", wiredOwns(d, d.Name)),
				func(w snmp.Write) string { return w.Name },
				func(w snmp.Write, c wirebind.ITWriteClaim, cl *hw.Clone) snmp.Write {
					w.Name, w.Tag, w.Clone = c.Key, c.Tag, cl
					return w
				}, func(snmp.Write) int64 { return 0 }); err != nil {
				return nil, fmt.Errorf("driver snmp: %w", err)
			}
			opts := []snmp.Option{snmp.WithLogger(log)}
			if d.ScanRate != 0 {
				opts = append(opts, snmp.WithScanRate(time.Duration(d.ScanRate)))
			}
			for name, rate := range d.ScanClasses {
				opts = append(opts, snmp.WithScanClass(name, time.Duration(rate)))
			}
			for _, class := range sortedClassNames(d.TagClasses) {
				patterns := d.TagClasses[class]
				opts = append(opts, snmp.WithTagClass(class, patterns...))
			}
			return snmp.New(m, opts...)
		case "redfish":
			m, err := redfish.ParseManifest(raw)
			if err != nil {
				return nil, fmt.Errorf("driver redfish: %s: %w", d.Manifest, err)
			}
			for _, c := range d.wired.ITClaims("redfish", wiredOwns(d, d.Name)) {
				for i := range m.Tags {
					if strings.EqualFold(m.Tags[i].Name, c.Tag) {
						m.Tags[i].Name = c.Key
					}
				}
				for i := range m.Writes {
					if strings.EqualFold(m.Writes[i].Tag, c.Tag) {
						m.Writes[i].Tag = c.Key
					}
				}
			}
			if m.Writes, err = cloneITWrites(m.Writes, d.wired.ITWriteClaims("redfish", wiredOwns(d, d.Name)),
				func(w redfish.Write) string { return w.Name },
				func(w redfish.Write, c wirebind.ITWriteClaim, cl *hw.Clone) redfish.Write {
					w.Name, w.Tag, w.Clone = c.Key, c.Tag, cl
					return w
				}, func(w redfish.Write) int64 { return w.Value }); err != nil {
				return nil, fmt.Errorf("driver redfish: %w", err)
			}
			opts := []redfish.Option{redfish.WithLogger(log)}
			if d.ScanRate != 0 {
				opts = append(opts, redfish.WithScanRate(time.Duration(d.ScanRate)))
			}
			for name, rate := range d.ScanClasses {
				opts = append(opts, redfish.WithScanClass(name, time.Duration(rate)))
			}
			for _, class := range sortedClassNames(d.TagClasses) {
				patterns := d.TagClasses[class]
				opts = append(opts, redfish.WithTagClass(class, patterns...))
			}
			return redfish.New(m, opts...)
		default:
			m, err := prom.ParseManifest(raw)
			if err != nil {
				return nil, fmt.Errorf("driver prometheus: %s: %w", d.Manifest, err)
			}
			for _, c := range d.wired.ITClaims("prometheus", wiredOwns(d, d.Name)) {
				for i := range m.Tags {
					if strings.EqualFold(m.Tags[i].Name, c.Tag) {
						m.Tags[i].Name = c.Key
					}
				}
			}
			opts := []prom.Option{prom.WithLogger(log)}
			if d.ScanRate != 0 {
				opts = append(opts, prom.WithScanRate(time.Duration(d.ScanRate)))
			}
			for name, rate := range d.ScanClasses {
				opts = append(opts, prom.WithScanClass(name, time.Duration(rate)))
			}
			for _, class := range sortedClassNames(d.TagClasses) {
				patterns := d.TagClasses[class]
				opts = append(opts, prom.WithTagClass(class, patterns...))
			}
			return prom.New(m, opts...)
		}
	case "plcnext":
		// The runtime ON a Phoenix Contact PLCnext controller, driving its
		// local Axioline I/O through the firmware's GDS over a Unix socket
		// (brief docs/design/open-controllers.md). New never dials, so
		// check and build pass on the laptop that cross-compiles for the
		// controller; the socket only exists on the controller itself.
		if d.Manifest == "" {
			return nil, fmt.Errorf("driver plcnext: manifest (the plcnext_manifest.yaml) is required")
		}
		raw, err := fs.ReadFile(fsys, path.Clean(d.Manifest))
		if err != nil {
			return nil, fmt.Errorf("driver plcnext: %w", err)
		}
		m, err := plcnext.ParseManifest(raw)
		if err != nil {
			return nil, fmt.Errorf("driver plcnext: %s: %w", d.Manifest, err)
		}
		opts := []plcnext.Option{plcnext.WithLogger(slog.Default().With("driver", "plcnext"))}
		if d.ScanRate != 0 {
			opts = append(opts, plcnext.WithScanRate(time.Duration(d.ScanRate)))
		}
		return plcnext.New(m, opts...)
	case "optommp":
		// An Opto 22 groov EPIC chassis over OptoMMP, from the
		// processor's own LAN address or 127.0.0.1 when nautilus runs on
		// it (brief docs/design/open-controllers.md §2). New never dials.
		if d.Manifest == "" {
			return nil, fmt.Errorf("driver optommp: manifest (the optommp_manifest.yaml `naut optommp import` writes) is required")
		}
		raw, err := fs.ReadFile(fsys, path.Clean(d.Manifest))
		if err != nil {
			return nil, fmt.Errorf("driver optommp: %w", err)
		}
		m, err := optommp.ParseManifest(raw)
		if err != nil {
			return nil, fmt.Errorf("driver optommp: %s: %w", d.Manifest, err)
		}
		opts := []optommp.Option{optommp.WithLogger(slog.Default().With("driver", "optommp"))}
		if d.ScanRate != 0 {
			opts = append(opts, optommp.WithScanRate(time.Duration(d.ScanRate)))
		}
		return optommp.New(m, opts...)
	case "opcua-client":
		// The OPC UA client: one server, polled or subscribed per scan class (brief
		// docs/design/opcua-client.md). opcua.New NEVER dials — it
		// validates the manifest and parses every node id offline, the same
		// split eip, modbus and sparkplug-host make.
		if d.Endpoint == "" {
			return nil, fmt.Errorf("driver opcua-client: endpoint is required (opc.tcp://host:4840)")
		}
		om, err := opcuaManifest(fsys, d)
		if err != nil {
			return nil, err
		}
		// The session's status, as a BOOL input the logic checks before
		// trusting its values: "<driver name>__Online" — opcua_client__Online for
		// an unnamed driver: section, the rule eip keeps.
		name := d.Name
		if name == "" {
			name = "opcua-client"
		}
		opts := []opcua.Option{
			opcua.WithLogger(slog.Default().With("driver", name)),
			opcua.WithName(name),
			opcua.WithOnlineTag(onlineTagFor(d.Name, "opcua-client")),
			opcua.WithSecurity(d.Security, d.SecurityMode),
			opcua.WithPKIDir(d.PKIDir),
			opcua.WithReadMode(d.ReadMode),
		}
		if d.ReassertOnReconnect != nil {
			opts = append(opts, opcua.WithReassertOnReconnect(*d.ReassertOnReconnect))
		}
		if d.Username != "" {
			opts = append(opts, opcua.WithAuth(d.Username, os.Getenv("NAUTILUS_OPCUA_PASSWORD")))
		}
		if d.ScanRate != 0 {
			opts = append(opts, opcua.WithScanRate(time.Duration(d.ScanRate)))
		}
		for name, rate := range d.ScanClasses {
			opts = append(opts, opcua.WithScanClass(name, time.Duration(rate)))
		}
		for _, class := range sortedClassNames(d.TagClasses) {
			patterns := d.TagClasses[class]
			opts = append(opts, opcua.WithTagClass(class, patterns...))
		}
		od, err := opcua.New(d.Endpoint, om, opts...)
		if err != nil {
			return od, err
		}
		if d.wiredConn != "" && d.devices != nil {
			// A members-mode IO-Link master: its ports ride its session.
			return d.devices.WrapWiredOPCUA(d.wiredConn, od), nil
		}
		if d.opcuaDevice == "" {
			return od, err
		}
		return d.devices.WrapOPCUA(d.opcuaDevice, od, d.Security, d.SecurityMode)
	case "siemens":
		// An S7 CPU over its PLC Web API (#1500): reads, and writes of its
		// writable tags through the write gate, held while the CPU is not
		// in RUN (siemens/live/write.go). live.New NEVER dials: it validates the
		// manifest and the scan classes against the measured floor offline,
		// so check and build pass with no CPU in sight. An unset password
		// is a check warning and a status row, not a load error (check runs
		// on laptops without the secrets).
		if d.Manifest == "" {
			return nil, fmt.Errorf("driver siemens: manifest (the siemens_manifest.yaml) is required")
		}
		raw, err := fs.ReadFile(fsys, path.Clean(d.Manifest))
		if err != nil {
			return nil, fmt.Errorf("driver siemens: %w", err)
		}
		m, err := live.ParseManifest(raw)
		if err != nil {
			return nil, fmt.Errorf("driver siemens: %s: %w", d.Manifest, err)
		}
		name := d.Name
		if name == "" {
			name = "siemens"
		}
		pw, missing, err := siemensPassword(name, d, os.Getenv)
		if err != nil {
			return nil, err
		}
		opts := []live.Option{
			live.WithLogger(slog.Default().With("driver", name)),
			live.WithName(name),
			live.WithOnlineTag(onlineTagFor(d.Name, "siemens")),
			live.WithAuth(d.Username, pw),
			live.WithMissingPassword(missing),
			live.WithCertSHA256(d.CertSHA256),
		}
		if d.ScanRate != 0 {
			opts = append(opts, live.WithScanRate(time.Duration(d.ScanRate)))
		}
		for name, rate := range d.ScanClasses {
			opts = append(opts, live.WithScanClass(name, time.Duration(rate)))
		}
		for _, class := range slices.Sorted(maps.Keys(d.TagClasses)) { // a fixed order: the driver refuses a tag two classes match
			opts = append(opts, live.WithTagClass(class, d.TagClasses[class]...))
		}
		if d.ReassertOnReconnect != nil {
			opts = append(opts, live.WithReassertOnReconnect(*d.ReassertOnReconnect))
		}
		return live.New(d.Host, m, opts...)
	case "profinet-device":
		// nautilus as a PROFINET IO device to a PLC (brief
		// docs/design/profinet.md). New never opens a socket, so check and
		// build pass anywhere; Start needs CAP_NET_RAW on the interface.
		if d.Manifest == "" {
			return nil, fmt.Errorf("driver profinet-device: manifest (the profinet_device.yaml) is required")
		}
		raw, err := fs.ReadFile(fsys, path.Clean(d.Manifest))
		if err != nil {
			return nil, fmt.Errorf("driver profinet-device: %w", err)
		}
		m, err := profinet.ParseDeviceManifest(raw)
		if err != nil {
			return nil, fmt.Errorf("driver profinet-device: %s: %w", d.Manifest, err)
		}
		name := d.Name
		if name == "" {
			name = "profinet-device"
		}
		return profinet.NewDevice(m,
			profinet.WithDeviceLogger(slog.Default().With("driver", name)),
			profinet.WithDeviceOnlineTag(onlineTagFor(d.Name, "profinet-device")))
	case "runtime":
		return newRuntimeStatus(d)
	case "replay":
		// A recording played back as live tags at a steerable clock: the
		// baseline of a plant simulation. The recording itself is read on
		// Start, so check and build pass where it is absent.
		if d.Manifest == "" {
			return nil, fmt.Errorf("driver replay: manifest (the replay_manifest.yaml) is required")
		}
		raw, err := fs.ReadFile(fsys, path.Clean(d.Manifest))
		if err != nil {
			return nil, fmt.Errorf("driver replay: %w", err)
		}
		m, err := replay.ParseManifest(raw)
		if err != nil {
			return nil, fmt.Errorf("driver replay: %s: %w", d.Manifest, err)
		}
		return replay.New(m, fsys, replay.WithLogger(slog.Default().With("driver", "replay")))
	default:
		return nil, fmt.Errorf("driver type %q: manifest projects support memory, eip, sparkplug-host, modbus, opcua-client, siemens, snmp, redfish, prometheus, plcnext, optommp, profinet-device, replay and runtime — custom buses are the Go tier (io.Driver)", d.Type)
	}
}

// OPCUA builds the manifest's OPC UA server over a compiled runtime, or
// (nil, nil) when the manifest has no opcua section. Nothing listens until
// Start.
func (p *Project) OPCUAServer(rt *runtime.Runtime) (*opcuaserver.Server, error) {
	c := p.OPCUA
	if c == nil {
		return nil, nil
	}
	pki := c.PKI
	if pki == "" {
		pki = opcuaserver.DefaultPKI
	}
	srv, err := opcuaserver.New(rt, opcuaserver.Options{Endpoint: c.Endpoint, Name: p.Name, ApplicationURI: p.OPCUAApplicationURI(p.Member), PKI: pki, Writable: c.Writable, AnonymousWrites: c.AnonymousWrites})
	if err != nil {
		return nil, err
	}
	if p.WriteGate != nil {
		srv.SetWriteGate(p.WriteGate)
	}
	return srv, nil
}

// OPCUAApplicationURI is the ApplicationUri of the OPC UA server run by
// pair member `member`: the configured (or default) one, and for a pair the
// member name appended, so the two controllers are two servers with their
// own certificates and a client can tell them apart (OPC UA Part 4 §7.1:
// an ApplicationUri names one server instance). Outside a pair, or with no
// member, it is the configured one unchanged ("" means the default).
func (p *Project) OPCUAApplicationURI(member string) string {
	var base string
	if p.OPCUA != nil {
		base = p.OPCUA.ApplicationURI
	}
	if member == "" || !p.Redundancy.Pair() {
		return base
	}
	if base == "" {
		base = opcuaserver.ApplicationURI(p.Name)
	}
	// The member goes at the end of the path, before any query or fragment.
	cut := len(base)
	if i := strings.IndexAny(base, "?#"); i >= 0 {
		cut = i
	}
	return base[:cut] + "-" + member + base[cut:]
}

// OPCUAMemberURIs are both pair members' ApplicationUris (a, then b): the
// ServerUriArray each reports. Nil outside a pair.
func (p *Project) OPCUAMemberURIs() []string {
	if p.OPCUA == nil || !p.Redundancy.Pair() {
		return nil
	}
	names := make([]string, 0, len(p.Redundancy.Peers))
	for n := range p.Redundancy.Peers {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = p.OPCUAApplicationURI(n)
	}
	return out
}

// platformNotices are the browser playground's (project_js.go).
func platformNotices(Manifest) []string { return nil }

// checkDriverOutputs refuses a profinet-device whose manifest binds data
// to the PLC under a tag the project does not declare as an output.
// Nothing would ever write it, and once the program's first push makes
// the device's data valid, the PLC would read its zero bytes as a good
// value. Other drivers bind catalogs freely; this one's bindings ARE the
// PLC's input image.
// markReplicas tells the drivers that read the write gate as leadership
// that they are one replica of a redundant set. A PROFINET device must
// then go silent as a standby, not just mark its data invalid: two
// replicas cannot both answer for one station name.
func markReplicas(d nio.Driver, redundant bool) {
	if !redundant {
		return
	}
	switch drv := d.(type) {
	case *nio.Multi:
		for _, c := range drv.Children() {
			markReplicas(c.Driver, redundant)
		}
	case *profinet.DeviceDriver:
		drv.Apply(profinet.WithDeviceReplica())
	}
}

func checkDriverOutputs(defs []runtime.TagDef, d nio.Driver) error {
	declared := map[string]bool{}
	for _, t := range defs {
		if t.Role == runtime.RoleOutput {
			declared[t.Name] = true
		}
	}
	var check func(nio.Driver) error
	check = func(d nio.Driver) error {
		switch drv := d.(type) {
		case *nio.Multi:
			for _, c := range drv.Children() {
				if err := check(c.Driver); err != nil {
					return err
				}
			}
		case *profinet.DeviceDriver:
			var missing []string
			for _, n := range drv.OutputNames() {
				if !declared[n] {
					missing = append(missing, n)
				}
			}
			if len(missing) > 0 {
				return fmt.Errorf("driver profinet-device: %s bound to the PLC but not declared as output tags; the PLC would read them as valid zeros (declare them, e.g. with `naut profinet tags`)", strings.Join(missing, ", "))
			}
		}
		return nil
	}
	return check(d)
}

// hostConfig is a sparkplug-host entry's driver configuration. The
// in-flight hold of a both: member on it (hostAcceptWithin) reads its
// CommandInterval from here too, so the hold and the host's give-up come
// from one interval.
func hostConfig(d DriverConfig) sphost.Config {
	groups := d.GroupIDs
	if len(groups) == 0 {
		groups = []string{d.GroupID}
	}
	return sphost.Config{
		BrokerURL: d.Broker,
		HostID:    d.HostID,
		GroupIDs:  groups,
		ClientID:  d.ClientID,
		Username:  d.Username,
		Password:  os.Getenv("NAUTILUS_MQTT_PASSWORD"),
		Keepalive: d.Keepalive.orZero(),
		// primary:, rebirth-on-start: and rebirth-requests: all DEFAULT
		// TRUE, so they are pointers here — an absent key is "yes", and
		// only an explicit `false` opts out.
		Primary:           d.Primary == nil || *d.Primary,
		StateForm:         d.StateForm,
		ReorderTimeout:    time.Duration(d.ReorderTimeout),
		StaleAfter:        time.Duration(d.StaleAfter),
		NoRebirthOnStart:  d.RebirthOnStart != nil && !*d.RebirthOnStart,
		NoRebirthRequests: d.RebirthRequests != nil && !*d.RebirthRequests,
		CommandInterval:   d.commandInterval,
		CommandMaxAge:     commandMaxAge(d.CommandMaxAge),
	}
}

// The bounds of a sparkplug-host entry's command-max-age. Under a second a
// command coalesced and published in the normal way could miss it; past an
// hour "now" has stopped meaning anything.
const (
	minCommandMaxAge = time.Second
	maxCommandMaxAge = time.Hour
)

// commandMaxAge is command-max-age for sphost.Config: zero, the host's own
// 10 s default, when the key is absent.
func commandMaxAge(v *Duration) time.Duration {
	if v == nil {
		return 0
	}
	return time.Duration(*v)
}

// checkCommandMaxAge refuses a command-max-age out of range. An explicit 0
// is refused too: the host would read it as the default, and the one who
// wrote it more likely meant "never expire", which there is not.
func checkCommandMaxAge(v *Duration) error {
	if v == nil {
		return nil
	}
	if a := time.Duration(*v); a < minCommandMaxAge || a > maxCommandMaxAge {
		return fmt.Errorf("command-max-age: %v is out of range: a command is sent within 1s to 1h of the change, or never (default 10s; there is no 0 for never expire)", a)
	}
	return nil
}

// SiemensPassword is siemensPassword for `naut siemens import`, which
// reads the CPU with the driver's own credentials.
func SiemensPassword(name string, d DriverConfig, getenv func(string) string) (pw, missing string, err error) {
	return siemensPassword(name, d, getenv)
}

// siemensPassword is a siemens driver's web user password: from the
// variable password-env names, the file password-file names, or else
// NAUTILUS_SIEMENS_WEB_PASSWORD_<USERNAME> (or _FILE). Naming both keys is
// an error. Nothing found is not: missing says, for naut check and the
// status row, where the driver looked and every route to a password.
func siemensPassword(name string, d DriverConfig, getenv func(string) string) (pw, missing string, err error) {
	def := webapi.PasswordEnv(d.Username)
	routes := fmt.Sprintf("set %s (or %s_FILE), or name a variable with password-env: or a file with password-file:", def, def)
	switch {
	case d.PasswordEnv != "" && d.PasswordFile != "":
		return "", "", fmt.Errorf("driver %s: password-env and password-file are both set: keep one", name)
	case d.PasswordEnv != "":
		if pw = getenv(d.PasswordEnv); pw == "" {
			missing = fmt.Sprintf("siemens driver %s: no password for web user %q: password-env: %s is unset here (or %s)", name, d.Username, d.PasswordEnv, routes)
		}
	case d.PasswordFile != "" && !filepath.IsAbs(d.PasswordFile):
		// Relative to what? The project's files are read through its own
		// file system, a service runs from another directory, and a secret
		// does not belong in the project anyway.
		return "", "", fmt.Errorf("driver %s: password-file %s must be an absolute path (keep the secret outside the project)", name, d.PasswordFile)
	case d.PasswordFile != "":
		b, rerr := os.ReadFile(d.PasswordFile)
		if pw = strings.TrimRight(string(b), "\r\n"); rerr != nil || pw == "" {
			why := "is empty"
			if rerr != nil {
				why = "cannot be read: " + rerr.Error()
			}
			missing = fmt.Sprintf("siemens driver %s: no password for web user %q: password-file: %s %s (or %s)", name, d.Username, d.PasswordFile, why, routes)
		}
	default:
		var serr error
		if pw, serr = webapi.Secret(getenv, def); serr != nil || pw == "" {
			why := "is unset here"
			if serr != nil {
				why = "cannot be read: " + serr.Error()
			}
			missing = fmt.Sprintf("siemens driver %s: no password for web user %q: %s %s: %s", name, d.Username, def, why, routes)
		}
	}
	return pw, missing, nil
}
