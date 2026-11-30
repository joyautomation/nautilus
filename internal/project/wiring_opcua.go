package project

import (
	"strings"

	"github.com/joyautomation/nautilus/wirebind"
)

// OPC UA sources of struct wiring (#1458 slice 9a-1). A source with its own
// endpoint is a connection of the instance's own: an opcua-client driver
// named after the connection (Conn.ID, so its companion is
// <Instance>__Online), made from the drivers: section the source names as
// a template, exactly as a devices: row's driver: is (withDevices). A source
// with no endpoint shares the one session of the drivers: entry it names:
// its bindings join that driver's manifest, and its companion is that
// driver's own <name>__Online.

// sharedOPCUACompanion is a shared OPC UA source's companion: the
// <name>__Online of the driver it names (an entry by name, else the
// project's opcua-client entry), as that driver is built. Which entry is
// checked when the driver is built (withWiredOPCUA); this only names it.
func (m *Manifest) sharedOPCUACompanion(drv string) string {
	configs := m.Drivers
	if len(configs) == 0 && m.Driver.Type != "" {
		configs = []DriverConfig{m.Driver}
	}
	names := driverNames(configs)
	for _, n := range names {
		if strings.EqualFold(n, drv) {
			return onlineTagFor(n, "opcua-client")
		}
	}
	for i, c := range configs {
		if strings.EqualFold(c.Type, "opcua-client") {
			return onlineTagFor(names[i], "opcua-client")
		}
	}
	return onlineTagFor("", "opcua-client")
}

// sharedCompanion is a shared connection's companion: the <name>__Online of
// the driver its source names, for a shared OPC UA session or an EtherNet/IP
// source (#1458 slice 12), which always shares its drivers: entry's
// controller connection.
func (m *Manifest) sharedCompanion(c wirebind.Conn) string {
	if master, ok := c.PortMaster(); ok {
		// An IO-Link port device rides its master's own session.
		return master + "__Online"
	}
	if c.DriverType == "sparkplug-host" {
		return hostCompanion(c)
	}
	if c.DriverType == "snmp" || c.DriverType == "redfish" || c.DriverType == "prometheus" {
		return itCompanion(c)
	}
	if c.DriverType != "eip" {
		return m.sharedOPCUACompanion(c.Driver)
	}
	configs := m.Drivers
	if len(configs) == 0 && m.Driver.Type != "" {
		configs = []DriverConfig{m.Driver}
	}
	names := driverNames(configs)
	if at, err := eipEntry(configs, names, c.Driver); err == nil {
		return onlineTagFor(names[at], "eip")
	}
	return onlineTagFor("", "eip")
}

// sharedKind names a shared connection, for a message.
func sharedKind(c wirebind.Conn) string {
	switch c.DriverType {
	case "eip":
		return "EtherNet/IP controller connection"
	case "sparkplug-host":
		return "Sparkplug host connection"
	case "snmp", "redfish", "prometheus":
		return "IT-hardware source"
	}
	return "OPC UA session"
}

// sharedWhat says what a shared connection's companion watches, for its
// tag's desc and its comms-loss alarm.
func sharedWhat(c wirebind.Conn) string {
	switch c.DriverType {
	case "eip":
		return "the controller"
	case "sparkplug-host":
		return "the edge node"
	case "snmp", "redfish", "prometheus":
		return "the device"
	}
	return "the OPC UA server"
}
