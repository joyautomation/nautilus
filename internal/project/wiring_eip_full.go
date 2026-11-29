//go:build !js

package project

import (
	"fmt"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/joyautomation/nautilus/wirebind"
)

// EtherNet/IP sources of struct wiring (#1458 slice 12), the controller's
// side: the playground simulates its drivers (wiring_eip_js.go).

// withWiredEIP hands each EtherNet/IP instance connection to the eip driver
// its source names (#1458 slice 12): a drivers: entry by name, or, by the
// type eip, the project's one eip driver. The source shares that entry's
// controller connection, so the entry must exist: unlike a Modbus bus, an
// eip driver needs its host and its imported manifest.
func withWiredEIP(out []DriverConfig, set *wirebind.Set) ([]DriverConfig, error) {
	names := driverNames(out)
	for _, in := range set.Instances {
		for _, c := range in.Conns {
			if c.DriverType != "eip" {
				continue
			}
			at, err := eipEntry(out, names, c.Driver)
			if err != nil {
				return nil, fmt.Errorf("instance %s: source %s: %w", in.Name, c.Source, err)
			}
			out[at].wired = set
			out[at].wiredByType = out[at].wiredByType || strings.EqualFold(c.Driver, "eip")
		}
	}
	return out, nil
}

// bothPollRate is how often a both: member is read: its EtherNet/IP scan
// class (the fill's, for a member the fill brings), as the eip driver
// resolves it from the drivers: entry: tag-classes patterns over the
// binding's name or tag first, then the binding's own scan-class:, then
// the entry's scan-rate (250 ms when none). Zero for another driver, which
// leaves the runtime's default bound.
func (m *Manifest) bothPollRate(in *wirebind.Instance, mem wirebind.Member, c wirebind.Conn) time.Duration {
	if c.DriverType != "eip" {
		return 0
	}
	configs := m.Drivers
	if len(configs) == 0 && m.Driver.Type != "" {
		configs = []DriverConfig{m.Driver}
	}
	at, err := eipEntry(configs, driverNames(configs), c.Driver)
	if err != nil {
		return 0
	}
	d := configs[at]
	name, keys := in.Key(mem), mem.Addr
	if mem.InFill && in.Fill != nil {
		name, keys = in.FillKey(), in.Fill.Keys
	}
	tag := fmt.Sprint(keys["tag"])
	if mem.Read != nil {
		if v, ok := mem.Read[""]; ok {
			tag = fmt.Sprint(v)
		} else if v, ok := mem.Read["tag"]; ok {
			tag = fmt.Sprint(v)
		}
	}
	rate := 250 * time.Millisecond
	if d.ScanRate > 0 {
		rate = time.Duration(d.ScanRate)
	}
	class := ""
	if v, ok := keys["scan-class"]; ok {
		class = fmt.Sprint(v)
	}
	for _, cl := range sortedClassNames(d.TagClasses) {
		for _, p := range d.TagClasses[cl] {
			nameOK, _ := path.Match(p, name)
			devOK, _ := path.Match(p, tag)
			if nameOK || devOK {
				class = cl
			}
		}
	}
	if class == "" {
		class = "default" // eip.DefaultClass, whose rate overrides scan-rate
	}
	if r, ok := d.ScanClasses[class]; ok && r > 0 {
		rate = time.Duration(r)
	}
	return rate
}

func sortedClassNames(m map[string][]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
