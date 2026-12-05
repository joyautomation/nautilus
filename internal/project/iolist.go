package project

import (
	"fmt"
	"io/fs"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/joyautomation/nautilus/internal/assetpages"
	"github.com/joyautomation/nautilus/internal/iolist"
	"github.com/joyautomation/nautilus/internal/plant"
	"github.com/joyautomation/nautilus/iobind"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/wiring"
)

// IOListConfig is the manifest's io-list: key (docs/design/io-list.md §1):
// the I/O list's file and whether its rows are bound. It is written as the
// file alone (bound) or as {file, bind}.
type IOListConfig struct {
	File string
	// Bind is false for a build that binds nothing (a bench on memory):
	// every tag is declared, inputs as state, and no driver binding made.
	Bind bool
}

// UnmarshalYAML reads io-list: as a path or as {file, bind}. The keys are
// checked by hand, since a node decoded into a struct here would not keep
// the manifest's strictness, and a misspelled bind: would bind.
func (c *IOListConfig) UnmarshalYAML(n *yaml.Node) error {
	switch n.Kind {
	case yaml.ScalarNode:
		c.File, c.Bind = strings.TrimSpace(n.Value), true
		if c.File == "" {
			return fmt.Errorf("line %d: io-list: names the I/O list file (io.yaml)", n.Line)
		}
		return nil
	case yaml.MappingNode:
		c.Bind = true
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			switch k.Value {
			case "file":
				if v.Kind != yaml.ScalarNode || strings.TrimSpace(v.Value) == "" {
					return fmt.Errorf("line %d: io-list: file: names the I/O list file (io.yaml)", v.Line)
				}
				c.File = strings.TrimSpace(v.Value)
			case "bind":
				if v.Kind != yaml.ScalarNode || v.Tag != "!!bool" {
					return fmt.Errorf("line %d: io-list: bind: is true or false", v.Line)
				}
				if err := v.Decode(&c.Bind); err != nil {
					return fmt.Errorf("line %d: io-list: bind: %w", v.Line, err)
				}
			default:
				return fmt.Errorf("line %d: io-list: unknown key %q (it takes file and bind)", k.Line, k.Value)
			}
		}
		if c.File == "" {
			return fmt.Errorf("line %d: io-list: needs file: (the I/O list, io.yaml)", n.Line)
		}
		return nil
	}
	return fmt.Errorf("line %d: io-list: is a file name, or {file: io.yaml, bind: false}", n.Line)
}

// composeIOList reads the I/O list (io-list:), checks it, resolves it
// against the plant, the tags, the devices: rows, the wiring and the
// drivers (iobind), and declares its tags. Its Modbus bindings join the
// driver in composeDriverConfigs (withIOList). It runs after the tags and
// the wiring are composed, so a tag the list declares again is IO005.
func composeIOList(fsys fs.FS, m *Manifest, manifestName string) error {
	if m.IOList == nil {
		return nil
	}
	p, err := projectPath(m.IOList.File)
	if err != nil {
		return fmt.Errorf("%s: io-list: %w", manifestName, err)
	}
	raw, err := fs.ReadFile(fsys, p)
	if err != nil {
		return fmt.Errorf("%s: io-list: %w", manifestName, err)
	}
	f, err := iolist.Decode(p, raw, iobind.Vocab())
	if err != nil {
		return err
	}
	if err := iolist.Err(f.Check()); err != nil {
		return err
	}
	env := iobind.Env{
		Bind:      m.IOList.Bind,
		Declared:  declaredBy(m),
		Elsewhere: elsewhere(m),
		Member:    boundMember(m),
		Driver:    m.wiringDriver,
		Logix:     m.Target != nil && m.Target.Logix != nil,
		Aliased:   aliasedBy(m),
	}
	if m.plant != nil {
		env.Plant = func(id string) bool { _, ok := m.plant.Find(id); return ok }
	}
	if !m.IOList.Bind {
		env.FieldDrivers = fieldDrivers(m)
	}
	set, problems := iobind.Resolve(f, env)
	for i := range problems {
		if problems[i].Line == 0 {
			// A rule about the manifest, not a row (IO009).
			problems[i].File = manifestName
		}
	}
	if err := iolist.Err(problems); err != nil {
		return err
	}
	for _, t := range set.Tags {
		m.Tags = append(m.Tags, TagConfig{Name: t.Name, Role: t.Role, Type: t.Type, Init: t.Init, Unit: t.Unit, Desc: t.Desc, Alias: t.Alias})
	}
	m.ioList = set
	return nil
}

// declaredBy names who declares each tag so far, by ir.NameKey.
func declaredBy(m *Manifest) map[string]string {
	out := make(map[string]string, len(m.Tags))
	for _, t := range m.Tags {
		who := "tags: (or a tag file)"
		if t.instance != nil {
			who = "the wiring instance " + t.Name
		}
		out[ir.NameKey(t.Name)] = who
	}
	for _, dt := range m.devices.TagsByDevice() {
		for _, t := range dt.Tags {
			out[ir.NameKey(t.Name)] = "the devices: row " + dt.Device
		}
	}
	return out
}

// aliasedBy names the tag that aliases each point so far, by
// iolist.AliasKey: alias: on tags: and the tag files.
func aliasedBy(m *Manifest) map[string]string {
	out := map[string]string{}
	for _, t := range m.Tags {
		if t.Alias != "" {
			out[iolist.AliasKey(t.Alias)] = t.Name
		}
	}
	return out
}

// elsewhere says what X is when it is a devices: row or a wiring instance.
func elsewhere(m *Manifest) func(string) (string, bool) {
	return func(x string) (string, bool) {
		for _, d := range m.Devices {
			if ir.SameName(d.Name, x) {
				return "devices: row " + d.Name, true
			}
		}
		if m.wired != nil {
			for _, in := range m.wired.Instances {
				if ir.SameName(in.Name, x) {
					return "wiring instance " + in.Name, true
				}
			}
		}
		return "", false
	}
}

// boundMember resolves a row bound elsewhere, at: X.PATH (design §3.3),
// against the devices: rows and then the wiring instances. A device point
// is read by its member and, when writable, written through its command
// (the command tag, or Cmd.<point> in members mode); a point the master
// owns comes back not writable (DevicePoints). A derived point is computed
// here, not field I/O. A wiring member is read when from: or both:,
// written when to: or both:; memory and expr members are not field I/O.
func boundMember(m *Manifest) func(x, path string) (iobind.Bound, bool) {
	return func(x, path string) (iobind.Bound, bool) {
		for _, d := range m.devices.DevicePoints() {
			if !ir.SameName(d.Device, x) {
				continue
			}
			b := iobind.Bound{What: "devices: row " + d.Device, Driver: d.Protocol}
			for _, pt := range d.Points {
				b.Members = append(b.Members, pt.Name)
				if !ir.SameName(pt.Name, path) {
					continue
				}
				b.Member = d.Device + "." + pt.Name
				b.Read = b.Member
				b.Type = strings.ToUpper(pt.Type)
				if pt.Writable {
					b.Command = d.Command(pt.Name)
				}
			}
			for _, dp := range d.Derived {
				b.Members = append(b.Members, dp.Name)
				if b.Member == "" && ir.SameName(dp.Name, path) {
					b.Member = d.Device + "." + dp.Name
					b.NotIO = "a derived member, computed from the device's points"
				}
			}
			return b, true
		}
		if m.wired == nil {
			return iobind.Bound{}, false
		}
		for _, in := range m.wired.Instances {
			if !ir.SameName(in.Name, x) {
				continue
			}
			b := iobind.Bound{What: "wiring instance " + in.Name}
			for _, mem := range in.Members {
				b.Members = append(b.Members, mem.Path)
				if b.Member != "" || !ir.SameName(mem.Path, path) {
					continue
				}
				b.Member = in.Name + "." + mem.Path
				b.Type = elementaryName(mem.Type)
				for _, c := range in.Conns {
					if c.Source == mem.Source {
						b.Driver = strings.ToLower(c.DriverType)
					}
				}
				switch mem.Kind {
				case wiring.From:
					b.Read = b.Member
				case wiring.To:
					b.Command = b.Member
				case wiring.Both:
					b.Read, b.Command = b.Member, b.Member
				default:
					b.NotIO = fmt.Sprintf("a %s: member, which the program keeps (no driver reads or writes it)", mem.Kind)
				}
			}
			for _, p := range in.Implicit {
				b.Members = append(b.Members, p)
				if b.Member == "" && ir.SameName(p, path) {
					b.Member = in.Name + "." + p
					b.NotIO = "retained memory, which the program keeps (no driver reads or writes it)"
				}
			}
			return b, true
		}
		return iobind.Bound{}, false
	}
}

// elementaryName is t's IEC name when it is an elementary type, else "".
func elementaryName(t *ir.Type) string {
	if t == nil || t.Enum != nil {
		return ""
	}
	switch t.Kind {
	case ir.TypeStruct, ir.TypeArray, ir.TypeFB:
		return ""
	}
	return strings.ToUpper(t.String())
}

// fieldDrivers are the types of the drivers the project builds other than
// memory, counting those devices: rows and wiring add (IO009 is held to
// what runs, not to what the list's driver: keys say).
func fieldDrivers(m *Manifest) []string {
	configs, err := composeDriverConfigs(m)
	if err != nil {
		configs = m.Drivers
		if len(configs) == 0 {
			configs = []DriverConfig{m.Driver}
		}
	}
	seen := map[string]bool{}
	var out []string
	for _, c := range configs {
		t := strings.ToLower(c.Type)
		if t == "" || t == "memory" || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}

// withIOList hands each bound module to the Modbus driver its driver:
// names: a drivers: entry by name, or, by the type modbus, the project's one
// Modbus driver (added when it has none, as devices: rows and wiring add
// one). The configs are copied, not changed.
func withIOList(configs []DriverConfig, set *iobind.Set) ([]DriverConfig, error) {
	if set == nil || !set.Bind {
		return configs, nil
	}
	out := append([]DriverConfig(nil), configs...)
	names := driverNames(out)
	byType := -1
	for i, drv := range set.Drivers {
		if drv == "" {
			continue
		}
		mod := set.File.Modules[i]
		at := -1
		for j := range out {
			if strings.EqualFold(names[j], drv) && strings.EqualFold(out[j].Type, "modbus") {
				at = j
			}
		}
		if at < 0 && strings.EqualFold(drv, "modbus") {
			if byType < 0 {
				for j := range out {
					if strings.EqualFold(out[j].Type, "modbus") {
						if byType >= 0 {
							return nil, fmt.Errorf("%s: module %s names driver: modbus, and the project has more than one modbus driver: name the drivers: entry instead", set.File.Name, mod.ID)
						}
						byType = j
					}
				}
				if byType < 0 {
					out = append(out, DriverConfig{Type: "modbus"})
					names = driverNames(out)
					byType = len(out) - 1
				}
			}
			at = byType
			out[at].wiredByType = true
		}
		if at < 0 {
			return nil, fmt.Errorf("%s: module %s: driver %s is not a modbus driver of the project", set.File.Name, mod.ID, drv)
		}
		out[at].ioList = set
	}
	return out, nil
}

// IOList is the project's I/O list resolved, nil without io-list:.
func (p *Project) IOList() *iobind.Set { return p.ioList }

// IOListSet is the manifest's I/O list resolved, nil without io-list:.
func (m *Manifest) IOListSet() *iobind.Set { return m.ioList }

// PlantModel is the manifest's plant model, nil without plant:.
func (m *Manifest) PlantModel() *plant.Plant { return m.plant }

// AssetSignals are the I/O list's rows as the asset pages take them (design
// §9): one per tagged row, in the list's order. A row bound elsewhere shows
// what the field delivers, its read-back on a written point, and its
// command only when nothing is read. Nil without a list.
func (p *Project) AssetSignals() []assetpages.Signal {
	set := p.ioList
	if set == nil {
		return nil
	}
	types := make(map[string]string, len(set.Tags))
	for _, t := range set.Tags {
		types[ir.NameKey(t.Name)] = t.Type
	}
	var out []assetpages.Signal
	for i := range set.File.Signals {
		sig := &set.File.Signals[i]
		tag := set.TagOf(i)
		if sig.Spare || tag == "" {
			continue
		}
		typ := types[ir.NameKey(tag)]
		if b := set.BoundBy(i); b != nil {
			if b.Read != "" {
				tag = b.Read
			}
			typ = b.Type
		}
		sg := assetpages.Signal{Equipment: sig.Equipment(), Name: sig.Name(), Tag: tag, Kind: set.Kind(i), Type: typ, Unit: sig.Unit, Desc: sig.Desc}
		if sig.Range != nil {
			lo, hi := sig.Range.Lo, sig.Range.Hi
			sg.Min, sg.Max = &lo, &hi
		}
		out = append(out, sg)
	}
	return out
}
