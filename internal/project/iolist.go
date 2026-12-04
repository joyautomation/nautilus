package project

import (
	"fmt"
	"io/fs"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/joyautomation/nautilus/internal/iolist"
	"github.com/joyautomation/nautilus/iobind"
	"github.com/joyautomation/nautilus/lang/ir"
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
		Driver:    m.wiringDriver,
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
		m.Tags = append(m.Tags, TagConfig{Name: t.Name, Role: t.Role, Type: t.Type, Init: t.Init, Unit: t.Unit, Desc: t.Desc})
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
