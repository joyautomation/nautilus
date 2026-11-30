//go:build !js

package devbind

import (
	"fmt"
	"log/slog"
	"reflect"
	"sort"

	nio "github.com/joyautomation/nautilus/io"
)

// A port's twin command tags (#1550): kept declared, never sent. Only a
// controller's master adapter (opcua.go) and naut check meet them, so none
// of it is in the playground's wasm.

// twin is a writable point of a port whose device takes process data out (the
// port has a gate; an input-only device's port keeps the master's commands
// as v0.23.0 had them): the pd-out and the
// valid flag the port's gate drives (owned: no device tag has them, but a
// project may have declared one itself, as v0.23.0 let it) and any other,
// such as the ice3's Port{n}_PdoU32, which writes the same process data out
// under another type. Tags mode keeps such a tag declared, so a project that
// writes it still loads, but the master is never sent it from the push:
// only the gate writes a port's process data out (#1550).
func (d *device) twin(point string) (*portDev, bool) {
	n, ok := d.portOf(point)
	if !ok {
		return nil, false
	}
	for _, p := range d.ports {
		if p.Num == n && p.dev.Out != nil {
			return p, true // a port with a gate: only it writes the process data out
		}
	}
	return nil, false
}

// twinState is one twin's command tag as the master's adapter sees it:
// whether it holds a value other than its type's zero (a write the master
// was not sent), and how many such writes were ignored.
type twinState struct {
	tag     string
	port    *portDev
	last    any  // the value last pushed, to count each write once
	pending bool // the tag holds a value the master was not sent (not its type's zero)
	dropped uint64
	// logged: the first ignored write was logged with the fix; summed: the
	// count was logged when a spell ended (once: a pulsing program would
	// otherwise log every pulse).
	logged, summed bool
}

// twinStates are the twins of the master's selected writable points (the
// gate's own pd-out and valid flag are always selected), by command tag.
func (d *device) twinStates() map[string]*twinState {
	var out map[string]*twinState
	for _, pt := range d.points {
		if !pt.Writable {
			continue
		}
		if p, ok := d.twin(pt.Name); ok {
			if out == nil {
				out = map[string]*twinState{}
			}
			tag := CommandTag(d.Name, pt.Name)
			out[tag] = &twinState{tag: tag, port: p}
		}
	}
	return out
}

// TwinText is what naut check and the adapter's log say of a write to a
// twin (#1550).
func TwinText(tag string, port, master string, num int) string {
	return fmt.Sprintf("%s: port %d of %s has a port device (%s), whose process data out is written only through the port device (%s_<item>), so this write is ignored and never reaches the master (#1550); write the port device's command tags, or remove the port device to write the point raw", tag, num, master, port, port)
}

// TwinTags are the twins' command tags of a tags-mode set, for naut check.
func (s *Set) TwinTags() []TwinTag {
	if s == nil || s.members {
		return nil
	}
	var out []TwinTag
	for _, d := range s.devices {
		for tag, st := range d.twinStates() {
			out = append(out, TwinTag{Tag: tag, Port: st.port.Name, Master: d.Name, Num: st.port.Num})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Tag < out[j].Tag })
	return out
}

// TwinTag is one twin's command tag and the port device that owns it.
type TwinTag struct {
	Tag, Port, Master string
	Num               int
}

// twinQualities marks a twin that holds a write the master was not sent Bad:
// the tag says so (#1550).
func (ps *ports) twinQualities(out map[string]nio.Quality) map[string]nio.Quality {
	for tag, st := range ps.twins {
		if st.pending {
			if out == nil {
				out = map[string]nio.Quality{}
			}
			out[tag] = nio.Bad
		}
	}
	return out
}

// twinPush takes the twins out of what the master is handed and counts what
// was written to them.
func (ps *ports) twinPush(vals, into nio.Values) {
	for tag, st := range ps.twins {
		v, given := vals[tag]
		if !given {
			continue
		}
		delete(into, tag) // never sent: the port's gate alone writes its process data out (#1550)
		// No device tag has an init:, so its type's zero is what the master
		// was never told otherwise; any other value is a write it was not
		// sent, from the first push on (a standing write, a value a takeover
		// or a restart carries).
		wasPending := st.pending
		st.pending = v != nil && !reflect.ValueOf(v).IsZero()
		if st.pending && (!wasPending || !reflect.DeepEqual(v, st.last)) {
			st.dropped++ // one per value written, not per push
			if !st.logged {
				st.logged = true
				slog.Warn("iolink: "+TwinText(tag, st.port.Name, st.port.Master, st.port.Num), "port", st.port.Name, "master", st.port.Master)
			}
		}
		if wasPending && !st.pending && !st.summed {
			st.summed = true
			slog.Info("iolink: writes to a point the port device owns were ignored (#1550)", "tag", tag, "port", st.port.Name, "writes", st.dropped)
		}
		st.last = v
	}
}
