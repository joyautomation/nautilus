//go:build !js

package iobind

import (
	"fmt"
	"time"

	"github.com/joyautomation/nautilus/internal/iolist"
	"github.com/joyautomation/nautilus/modbus"
	"github.com/joyautomation/nautilus/wirebind"
)

// ModbusManifest is what the list adds to the Modbus driver that owns
// says is a module's (design §3.1): a source per module, named by its id
// (so its companions are <id>__Online and <id>__Outages, as a manifest
// file's are), and a binding per row, named by the row's tag. A channel
// row lands at base + (ch - first) times the format's width; a networked
// row at its own columns. DO and AO rows are writable and read back.
//
// IO004 is the tag half's (Resolve), so a bench with bindings off holds a
// list to it too. Two modules on one device are refused here (IO008), and
// the endpoint rule in wirebind.MergeModbusAs refuses a module on a device
// another contributor polls: both need the modbus package, so they fire
// only when the driver is built (naut check and run of a bound list).
func (s *Set) ModbusManifest(owns func(driver string) bool) (modbus.Manifest, []iolist.Problem) {
	var m modbus.Manifest
	var out []iolist.Problem
	add := func(line int, id, format string, a ...any) {
		out = append(out, iolist.Problem{File: s.File.Name, Line: line, ID: id, Msg: fmt.Sprintf(format, a...)})
	}
	if s == nil || !s.Bind {
		return m, nil
	}
	devices := map[string]string{}
	for i := range s.File.Modules {
		mod := &s.File.Modules[i]
		if s.Drivers[i] == "" || !owns(s.Drivers[i]) {
			continue
		}
		src, err := wirebind.ModbusSource(mod.ID, mod.Keys)
		if err != nil {
			add(mod.Line, "IO008", "module %s: %v", mod.ID, err)
			continue
		}
		if prev, dup := devices[wirebind.Endpoint(src)]; dup {
			add(mod.Line, "IO008", "module %s and module %s are both on %s: one device, one module (give them different unit-ids if a gateway fronts two devices)", prev, mod.ID, wirebind.Endpoint(src))
			continue
		}
		devices[wirebind.Endpoint(src)] = mod.ID
		m.Sources = append(m.Sources, src)
		for j := range s.File.Signals {
			sig := &s.File.Signals[j]
			if sig.Module != i || s.tag[j] == "" {
				continue
			}
			b, err := s.binding(j, mod)
			if err != nil {
				add(sig.Line, "IO003", "signal %s: %v", sig.Signal, err)
				continue
			}
			m.Tags = append(m.Tags, b)
		}
	}
	return m, out
}

// binding is row j's Modbus binding, named by its tag, at the place the
// tag half worked out (Resolve), so the bench's IO004 and the field's
// addresses are one computation.
func (s *Set) binding(j int, mod *iolist.Module) (modbus.TagBinding, error) {
	sig := &s.File.Signals[j]
	p := s.at[j]
	b := modbus.TagBinding{Name: s.tag[j], Source: mod.ID, Table: p.table, Format: p.format}
	if p.addr < 0 || p.last() > 65535 {
		return b, fmt.Errorf("lands at address %d, outside 0..65535", p.addr)
	}
	b.Address = uint16(p.addr)
	g := s.File.ChannelGroup(sig)
	cols := sig.Cols
	if g != nil {
		cols = g.Cols
	}
	if v, ok := cols["scan-class"]; ok {
		b.ScanClass = fmt.Sprint(v)
	}
	if v, ok := cols["rewrite"]; ok {
		d, err := time.ParseDuration(fmt.Sprint(v))
		if err != nil || d <= 0 {
			return b, fmt.Errorf("rewrite %v is not a duration (5s)", v)
		}
		b.Rewrite = d
	}
	b.Scale, b.Offset = scaling(sig, g)
	b.Writable = p.writes
	return b, nil
}

// scaling is a row's scale and offset (§4): from range and raw (the row's
// raw, else its group's), or as given.
func scaling(sig *iolist.Signal, g *iolist.Group) (scale, offset float64) {
	if sig.Range != nil {
		raw := sig.Raw
		if raw == nil && g != nil {
			raw = g.Raw
		}
		if raw == nil || raw.Hi == raw.Lo {
			return 0, 0 // iolist refused it
		}
		scale = (sig.Range.Hi - sig.Range.Lo) / (raw.Hi - raw.Lo)
		return scale, sig.Range.Lo - raw.Lo*scale
	}
	if sig.Scale != nil {
		scale = *sig.Scale
	}
	if sig.Offset != nil {
		offset = *sig.Offset
	}
	return scale, offset
}
