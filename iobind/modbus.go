//go:build !js

package iobind

import (
	"fmt"
	"strconv"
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
// IO004 is checked here, over each module's rows: two rows on one
// (table, address, bit) where either one writes. Two modules on one
// device are refused as well; the endpoint rule in wirebind.MergeModbusAs
// refuses a module on a device another contributor polls.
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
		type row struct {
			b   modbus.TagBinding
			sig *iolist.Signal
		}
		var rows []row
		for j := range s.File.Signals {
			sig := &s.File.Signals[j]
			if sig.Module != i || s.tag[j] == "" {
				continue
			}
			b, err := s.binding(sig, s.tag[j], mod)
			if err != nil {
				add(sig.Line, "IO003", "signal %s: %v", sig.Signal, err)
				continue
			}
			for _, o := range rows {
				if (b.Writable || o.b.Writable) && wirebind.Overlap(b, o.b) {
					add(sig.Line, "IO004", "signal %s and signal %s (line %d) are both on %s %s %d, and one of them writes: a register a command writes is that command's alone", sig.Signal, o.sig.Signal, o.sig.Line, mod.ID, b.Table, b.Address)
				}
			}
			rows = append(rows, row{b, sig})
			m.Tags = append(m.Tags, b)
		}
	}
	return m, out
}

// binding is one row's Modbus binding, named tag.
func (s *Set) binding(sig *iolist.Signal, tag string, mod *iolist.Module) (modbus.TagBinding, error) {
	b := modbus.TagBinding{Name: tag, Source: mod.ID}
	kind := s.File.EffectiveKind(sig)
	cols := sig.Cols
	addr := 0
	if g := s.File.ChannelGroup(sig); g != nil {
		cols = g.Cols
		f, _ := modbus.ParseFormat(fmt.Sprint(valueOr(g.Cols["format"], "bool")))
		width := f.Words()
		if g.Cols["table"] == modbus.TableCoil || g.Cols["table"] == modbus.TableDiscrete {
			width = 1
		}
		addr = g.Base + (sig.Channel-g.First)*width
	} else {
		n, err := strconv.Atoi(fmt.Sprint(sig.Cols["address"]))
		if err != nil {
			return b, fmt.Errorf("address %v is not a whole number", sig.Cols["address"])
		}
		addr = n
	}
	if addr < 0 || addr > 65535 {
		return b, fmt.Errorf("lands at address %d, outside 0..65535", addr)
	}
	b.Address = uint16(addr)
	b.Table, _ = cols["table"].(string)
	if v, ok := cols["format"]; ok {
		b.Format = fmt.Sprint(v)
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
	b.Scale, b.Offset = scaling(sig, s.File.ChannelGroup(sig))
	if kind == iolist.DO || kind == iolist.AO {
		b.Writable = true
	}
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
