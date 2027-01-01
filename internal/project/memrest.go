package project

import (
	"fmt"
	"slices"
	"strings"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/runtime"
)

// memoryRest is a `type: memory` entry listed beside other drivers: the
// loopback, owning every declared input and output tag no other entry
// binds. io.Multi routes by name, and io.Memory alone names none.
type memoryRest struct {
	*nio.Memory
	in, out []string
}

func (m *memoryRest) InputNames() []string  { return slices.Clone(m.in) }
func (m *memoryRest) OutputNames() []string { return slices.Clone(m.out) }

// MemoryRest marks the type for packages that skip it (virtdev).
func (m *memoryRest) MemoryRest() {}

// memoryBeside puts a memoryRest in place of the memory entry of a set. A
// tag is another driver's when it binds the tag or any member of it, in any
// case: a binding spelled differently keeps its driver/binding-case error
// rather than turning into a memory tag. Beside simulated drivers (which
// bind nothing and take what is left, oneSimulated) memory owns no tag.
func memoryBeside(named []nio.NamedDriver, configs []DriverConfig, tags []TagConfig) error {
	at := -1
	sim := false
	for i, c := range configs {
		if _, ok := named[i].Driver.(*simulated); ok {
			sim = true
		}
		if t := strings.ToLower(c.Type); t != "" && t != "memory" {
			continue
		}
		if at >= 0 {
			return fmt.Errorf("two type: memory entries (%s, %s): only one can take the tags no other driver binds", named[at].Name, named[i].Name)
		}
		at = i
	}
	if at < 0 {
		return nil
	}
	mem, ok := named[at].Driver.(*nio.Memory)
	if !ok {
		return nil
	}
	rest := &memoryRest{Memory: mem}
	named[at].Driver = rest
	if sim {
		return nil
	}
	defs, err := tagDefs(tags)
	if err != nil {
		return err
	}
	in, out := ownedBy(slices.Concat(named[:at], named[at+1:]))
	bound := map[string]bool{}
	for _, names := range []map[string]bool{in, out} {
		for name := range names {
			if i := strings.IndexAny(name, ".["); i > 0 {
				name = name[:i]
			}
			bound[ir.NameKey(name)] = true
		}
	}
	for _, d := range defs {
		switch {
		case bound[ir.NameKey(d.Name)]:
		// A companion is naut's own (an IEC name has no "__"): one no driver
		// binds, an instance's combined __Online, the runtime writes.
		case strings.Contains(d.Name, "__"):
		case d.Role == runtime.RoleInput:
			rest.in = append(rest.in, d.Name)
		case d.Role == runtime.RoleOutput:
			rest.out = append(rest.out, d.Name)
		}
	}
	slices.Sort(rest.in)
	slices.Sort(rest.out)
	return nil
}

// MemoryOwned is the memory entry of a set and the tags it owns: the name
// is "" when d has no memory beside other drivers.
func MemoryOwned(d nio.Driver) (name string, inputs, outputs []string) {
	m, ok := d.(*nio.Multi)
	if !ok {
		return "", nil, nil
	}
	for _, c := range m.Children() {
		if r, ok := c.Driver.(*memoryRest); ok {
			return c.Name, r.InputNames(), r.OutputNames()
		}
	}
	return "", nil, nil
}
