//go:build !js

package project

import (
	"fmt"
	"io/fs"
	"path"
	"strings"

	"github.com/joyautomation/nautilus/prom"
	"github.com/joyautomation/nautilus/redfish"
	"github.com/joyautomation/nautilus/snmp"
	"github.com/joyautomation/nautilus/wirebind"
)

// IT-hardware sources of struct wiring (#1458 slice 15): snmp, redfish and
// prometheus. A source shares the drivers: entry it names and its manifest;
// a fill names one of the manifest's struct tags, which the instance takes
// over (the driver delivers it under the instance's key). The playground
// simulates its drivers (wiring_it_js.go).

func isITType(t string) bool { return t == "snmp" || t == "redfish" || t == "prometheus" }

// withWiredIT hands each IT-hardware instance connection to the driver its
// source names: a drivers: entry by name, or, by the type, the project's one
// driver of it. The entry must exist: it holds the manifest.
func withWiredIT(out []DriverConfig, set *wirebind.Set) ([]DriverConfig, error) {
	names := driverNames(out)
	for _, in := range set.Instances {
		for _, c := range in.Conns {
			if !isITType(c.DriverType) {
				continue
			}
			at, err := itEntry(out, names, c.Driver, c.DriverType)
			if err != nil {
				return nil, fmt.Errorf("instance %s: source %s: %w", in.Name, c.Source, err)
			}
			out[at].wired = set
			out[at].wiredByType = out[at].wiredByType || strings.EqualFold(c.Driver, c.DriverType)
		}
	}
	return out, nil
}

// itEntry is the entry of type typ a source's driver: names: by name, or by
// the type when the project has exactly one.
func itEntry(configs []DriverConfig, names []string, drv, typ string) (int, error) {
	for i, n := range names {
		if strings.EqualFold(n, drv) && configs[i].Name != "" {
			if !strings.EqualFold(configs[i].Type, typ) {
				return 0, fmt.Errorf("driver: %s is a %s driver; a %s source names a %s entry", drv, configs[i].Type, typ, typ)
			}
			return i, nil
		}
	}
	if !strings.EqualFold(drv, typ) {
		return 0, fmt.Errorf("driver: %s is not a %s entry of drivers:", drv, typ)
	}
	at := -1
	for i, c := range configs {
		if strings.EqualFold(c.Type, typ) {
			if at >= 0 {
				return 0, fmt.Errorf("driver: %s, and the project has more than one %s driver: name the drivers: entry instead", typ, typ)
			}
			at = i
		}
	}
	if at < 0 {
		return 0, fmt.Errorf("driver: %s, and the project has no %s driver: add a drivers: entry with its imported manifest (naut %s import)", typ, typ, typ)
	}
	return at, nil
}

// itTagLookup is how a fill finds the manifest tag it names: the manifest of
// the IT-hardware driver its source names, read from the project's files. A
// manifest that cannot be read is no tag (the driver says why when it is
// built).
func (m *Manifest) itTagLookup(fsys fs.FS) func(driver, tag string) (wirebind.ITTag, bool) {
	cache := map[string]map[string]wirebind.ITTag{}
	return func(driver, tag string) (wirebind.ITTag, bool) {
		configs := m.Drivers
		if len(configs) == 0 && m.Driver.Type != "" {
			configs = []DriverConfig{m.Driver}
		}
		names := driverNames(configs)
		at, err := itEntry(configs, names, driver, strings.ToLower(configs0Type(configs, names, driver)))
		if err != nil {
			return wirebind.ITTag{}, false
		}
		key := strings.ToLower(names[at])
		tags, ok := cache[key]
		if !ok {
			tags = readITTags(fsys, configs[at])
			cache[key] = tags
		}
		t, ok := tags[strings.ToLower(tag)]
		return t, ok
	}
}

// configs0Type is the driver type a source's driver: names: the entry's, or
// the type itself.
func configs0Type(configs []DriverConfig, names []string, drv string) string {
	for i, n := range names {
		if strings.EqualFold(n, drv) {
			return configs[i].Type
		}
	}
	return drv
}

func readITTags(fsys fs.FS, d DriverConfig) map[string]wirebind.ITTag {
	out := map[string]wirebind.ITTag{}
	if d.Manifest == "" {
		return out
	}
	raw, err := fs.ReadFile(fsys, path.Clean(d.Manifest))
	if err != nil {
		return out
	}
	switch strings.ToLower(d.Type) {
	case "snmp":
		if m, err := snmp.ParseManifest(raw); err == nil {
			for _, t := range m.Tags {
				out[strings.ToLower(t.Name)] = wirebind.ITTag{Type: t.Type, Source: t.Source}
			}
		}
	case "redfish":
		if m, err := redfish.ParseManifest(raw); err == nil {
			for _, t := range m.Tags {
				out[strings.ToLower(t.Name)] = wirebind.ITTag{Type: t.Type, Source: t.Source}
			}
		}
	case "prometheus":
		if m, err := prom.ParseManifest(raw); err == nil {
			for _, t := range m.Tags {
				out[strings.ToLower(t.Name)] = wirebind.ITTag{Type: t.Type, Source: t.Source}
			}
		}
	}
	return out
}

// itCompanion is the online tag of the manifest source that polls an
// IT-hardware fill's tag, which wirebind read from the manifest.
func itCompanion(c wirebind.Conn) string { return c.Companion }
