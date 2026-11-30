//go:build !js

package project

import (
	"fmt"
	"strings"
	"time"

	sphost "github.com/joyautomation/nautilus/sparkplug/host"
	"github.com/joyautomation/nautilus/wirebind"
)

// Sparkplug host sources of struct wiring (#1458 slice 14b), the broker's
// side: the playground simulates its drivers (wiring_sphost_js.go).

// withWiredSparkplug hands each Sparkplug host instance connection to the
// sparkplug-host driver its source names: a drivers: entry by name, or, by
// the type sparkplug-host, the project's one host driver. The source shares
// that entry's broker connection, so the entry must exist: it holds the
// broker, the group and the imported manifest.
func withWiredSparkplug(out []DriverConfig, set *wirebind.Set) ([]DriverConfig, error) {
	names := driverNames(out)
	for _, in := range set.Instances {
		for _, c := range in.Conns {
			if c.DriverType != "sparkplug-host" {
				continue
			}
			at, err := sparkplugEntry(out, names, c.Driver)
			if err != nil {
				return nil, fmt.Errorf("instance %s: source %s: %w", in.Name, c.Source, err)
			}
			out[at].wired = set
			out[at].wiredByType = out[at].wiredByType || strings.EqualFold(c.Driver, "sparkplug-host")
		}
	}
	return out, nil
}

// sparkplugEntry is the sparkplug-host entry a source's driver: names: by
// name, or by the type when the project has exactly one.
func sparkplugEntry(configs []DriverConfig, names []string, drv string) (int, error) {
	for i, n := range names {
		if strings.EqualFold(n, drv) && configs[i].Name != "" {
			if !strings.EqualFold(configs[i].Type, "sparkplug-host") {
				return 0, fmt.Errorf("driver: %s is a %s driver; a Sparkplug host source names a sparkplug-host entry", drv, configs[i].Type)
			}
			return i, nil
		}
	}
	if !strings.EqualFold(drv, "sparkplug-host") {
		return 0, fmt.Errorf("driver: %s is not a sparkplug-host entry of drivers:", drv)
	}
	at := -1
	for i, c := range configs {
		if strings.EqualFold(c.Type, "sparkplug-host") {
			if at >= 0 {
				return 0, fmt.Errorf("driver: sparkplug-host, and the project has more than one sparkplug-host driver: name the drivers: entry instead")
			}
			at = i
		}
	}
	if at < 0 {
		return 0, fmt.Errorf("driver: sparkplug-host, and the project has no sparkplug-host driver: add a drivers: entry with the broker, the group and its imported manifest (naut sparkplug import)")
	}
	return at, nil
}

// hostCompanion is the online tag of the edge node (or device) a Sparkplug
// host fill reads: the one its manifest declares.
func hostCompanion(c wirebind.Conn) string { return wirebind.HostCompanion(c.Node, c.Device) }

// hostAcceptWithin is the in-flight hold of a both: member on a Sparkplug
// host source (#1458 slice 14c): the host's AcceptWithin for the command
// interval of the entry the source names, so the hold outlasts the host's
// give-up on the command (sphost.CommandGiveUp).
func (m *Manifest) hostAcceptWithin(c wirebind.Conn) time.Duration {
	configs := m.Drivers
	if len(configs) == 0 && m.Driver.Type != "" {
		configs = []DriverConfig{m.Driver}
	}
	var ci time.Duration
	if at, err := sparkplugEntry(configs, driverNames(configs), c.Driver); err == nil {
		ci = hostConfig(configs[at]).CommandInterval
	}
	return sphost.AcceptWithin(ci)
}
