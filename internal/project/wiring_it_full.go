//go:build !js

package project

import (
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/joyautomation/nautilus/hw"
	"github.com/joyautomation/nautilus/lang/ir"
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
	read := m.itManifests(fsys)
	return func(driver, tag string) (wirebind.ITTag, bool) {
		im, _ := read(driver)
		t, ok := im.tags[strings.ToLower(tag)]
		return t, ok
	}
}

// itWritesLookup is how a to: member finds the manifest write it names
// (#1458 slice 15b); not ok where the manifest cannot be read.
func (m *Manifest) itWritesLookup(fsys fs.FS) func(driver string) (map[string]wirebind.ITWrite, bool) {
	read := m.itManifests(fsys)
	return func(driver string) (map[string]wirebind.ITWrite, bool) {
		im, ok := read(driver)
		return im.writes, ok
	}
}

// itManifest is what wirebind reads of one IT-hardware manifest.
type itManifest struct {
	tags   map[string]wirebind.ITTag
	writes map[string]wirebind.ITWrite
}

// itManifests reads the manifest of the IT-hardware driver a source's
// driver: names, once per entry; ok is false when it cannot be read.
func (m *Manifest) itManifests(fsys fs.FS) func(driver string) (itManifest, bool) {
	type entry struct {
		im itManifest
		ok bool
	}
	cache := map[string]entry{}
	return func(driver string) (itManifest, bool) {
		configs := m.Drivers
		if len(configs) == 0 && m.Driver.Type != "" {
			configs = []DriverConfig{m.Driver}
		}
		names := driverNames(configs)
		at, err := itEntry(configs, names, driver, strings.ToLower(configs0Type(configs, names, driver)))
		if err != nil {
			return itManifest{}, false
		}
		key := strings.ToLower(names[at])
		e, ok := cache[key]
		if !ok {
			e.im, e.ok = readIT(fsys, configs[at])
			cache[key] = e
		}
		return e.im, e.ok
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

func readIT(fsys fs.FS, d DriverConfig) (itManifest, bool) {
	out := itManifest{tags: map[string]wirebind.ITTag{}, writes: map[string]wirebind.ITWrite{}}
	if d.Manifest == "" {
		return out, false
	}
	raw, err := fs.ReadFile(fsys, path.Clean(d.Manifest))
	if err != nil {
		return out, false
	}
	switch strings.ToLower(d.Type) {
	case "snmp":
		m, err := snmp.ParseManifest(raw)
		if err != nil {
			return out, false
		}
		for _, t := range m.Tags {
			out.tags[strings.ToLower(t.Name)] = wirebind.ITTag{Type: t.Type, Source: t.Source}
		}
		if m.Validate() != nil {
			return out, false // the driver says why; a write is not checked against it
		}
		types := map[string]string{}
		for _, t := range m.Tags {
			types[t.Name] = t.Type
		}
		for _, w := range m.Writes {
			iw := wirebind.ITWrite{Name: w.Name, Tag: w.Tag, Action: w.Action(), Set: w.Set}
			if _, f, ok := hw.FieldOf(types[w.Tag], w.Member); ok {
				iw.Target = f.Kind
			}
			out.writes[strings.ToLower(w.Name)] = iw
		}
	case "redfish":
		m, err := redfish.ParseManifest(raw)
		if err != nil {
			return out, false
		}
		for _, t := range m.Tags {
			out.tags[strings.ToLower(t.Name)] = wirebind.ITTag{Type: t.Type, Source: t.Source}
		}
		if m.Validate() != nil {
			return out, false
		}
		for _, w := range m.Writes {
			out.writes[strings.ToLower(w.Name)] = wirebind.ITWrite{Name: w.Name, Tag: w.Tag, Action: true, Value: w.Value, Redfish: true}
		}
	case "prometheus":
		m, err := prom.ParseManifest(raw)
		if err != nil {
			return out, false
		}
		for _, t := range m.Tags {
			out.tags[strings.ToLower(t.Name)] = wirebind.ITTag{Type: t.Type, Source: t.Source}
		}
	}
	return out, true
}

// itCompanion is the online tag of the manifest source that polls an
// IT-hardware fill's tag, which wirebind read from the manifest.
func itCompanion(c wirebind.Conn) string { return c.Companion }

// cloneITWrites turns the writes the to: members claim into theirs (#1458
// slice 15b): each claim is a copy of the manifest write under the member's
// key, acting on the instance's tag, pressing the member's value: (or the
// write's own fixed one). A claimed write's scalar command tag is not bound
// any more: one write path per action, so a scalar and a member never fire
// one reset a scan apart. A write no member claims is the scalar it was.
func cloneITWrites[W any](writes []W, claims []wirebind.ITWriteClaim, name func(W) string, clone func(W, wirebind.ITWriteClaim, *hw.Clone) W, fixed func(W) int64) ([]W, error) {
	if len(claims) == 0 {
		return writes, nil
	}
	claimed := map[string]bool{}
	var out []W
	for _, c := range claims {
		at := slices.IndexFunc(writes, func(w W) bool { return strings.EqualFold(name(w), c.Write) })
		if at < 0 {
			return nil, fmt.Errorf("member %s: write %s is not in the manifest's writes:", c.Key, c.Write)
		}
		w := writes[at]
		cl := &hw.Clone{Origin: name(w)}
		switch {
		case c.Value != nil:
			v := ir.IntVal(*c.Value)
			cl.Press = &v
		case fixed(w) != 0:
			v := ir.IntVal(fixed(w))
			cl.Press = &v
		}
		claimed[strings.ToLower(name(w))] = true
		out = append(out, clone(w, c, cl))
	}
	for _, w := range writes {
		if !claimed[strings.ToLower(name(w))] {
			out = append(out, w)
		}
	}
	return out, nil
}

// itClaimedScalars maps each manifest write a to: member claims, by its
// scalar command tag's lower-case name, to the members that took it over,
// for naut check's word on a tag still declared under the old name.
func itClaimedScalars(set *wirebind.Set) map[string][]string {
	out := map[string][]string{}
	for _, typ := range []string{"snmp", "redfish"} {
		for _, c := range set.ITWriteClaims(typ, func(string) bool { return true }) {
			k := strings.ToLower(c.Write)
			out[k] = append(out[k], c.Key)
		}
	}
	return out
}

// itScalarWarnings: a tag the project still declares under the name of a
// manifest write a to: member took over is bound to nothing, so a write to
// it sends nothing; naut check says so and names the member to use.
func itScalarWarnings(m *Manifest) []string {
	if m.wired == nil {
		return nil
	}
	claimed := itClaimedScalars(m.wired)
	if len(claimed) == 0 {
		return nil
	}
	var out []string
	for _, t := range m.Tags {
		keys := claimed[strings.ToLower(t.Name)]
		if len(keys) == 0 {
			continue
		}
		out = append(out, fmt.Sprintf("tag %s: struct wiring took its manifest write over (%s), so the tag is bound to no driver and a write to it sends nothing: write %s instead, and remove the tag", t.Name, strings.Join(keys, ", "), strings.Join(keys, " or ")))
	}
	return out
}
