//go:build !js

package devbind

import (
	"log/slog"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/iolink"
)

// What a controller's master session asks of its ports (opcua.go, a
// controller-only adapter): out of the playground's wasm.

// outputNames are a master driver's outputs with its members-mode ports':
// the gate's hidden bindings out, the ports' command keys in (port order,
// items in IODD order, Rearm last). Tags mode is left as it was.
func (ps *ports) outputNames(own []string) []string {
	hidden := map[string]bool{}
	var add []string
	for _, o := range ps.out {
		if o == nil || !o.members {
			continue
		}
		hidden[o.outC], hidden[o.outValidC] = true, true
		for _, c := range o.dev.Commands {
			add = append(add, PortCommandKey(o.Name, c.Name))
		}
		add = append(add, o.rearm)
	}
	if len(add) == 0 {
		return own
	}
	out := make([]string, 0, len(own)+len(add))
	for _, n := range own {
		if !hidden[n] {
			out = append(out, n)
		}
	}
	return append(out, add...)
}

// wantsPush reports whether a port has something for the master that only a
// push carries: the flag it has handed (and the image before it) is not what
// its gate now plans, because the port was armed, re-armed or disarmed, or
// the flag waits one push behind its image. The runtime pushes only on a
// change of its outputs (Options.AlwaysWriteOutputs), so without asking, a
// port whose program values stand still would never get its valid flag, or
// the image a check armed it with between pushes.
func (ps *ports) wantsPush() bool {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	for _, o := range ps.out {
		if o == nil || !o.started || o.failed || o.members && !o.seeded {
			// The first push is the runtime's own; a push that could not
			// plan or carry the image said so as its error, and asking again
			// every scan would only repeat it; a port waiting for its seed
			// has nothing to send.
			continue
		}
		if o.outValidC == "" && o.outC == "" {
			continue
		}
		plans := o.gate.Drives() && o.gate.Armed()
		if o.outValidC != "" && plans != o.valid {
			return true
		}
		if o.outValidC == "" && plans && !o.sentArmed {
			return true
		}
	}
	return false
}

// seed (members mode, ruling B of slice 16) sets each port's items that no
// push has handed to what the master's pd-out read shows now, so an item no
// program writes keeps what the device holds when the port arms (a start, a
// takeover). The read must be from the current session: a delivery with the
// master's companion true and the point's quality Good (q nil is Good, the
// in-process face's). The companion going false unseeds the port, so a
// reconnect seeds again from a fresh read. Only the items: the valid flag
// is the gate's. Caller holds no lock.
func (ps *ports) seed(vals map[string]any, q map[string]nio.Quality) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	for _, o := range ps.out {
		if o == nil || !o.members || o.outM == "" {
			continue
		}
		online, said := vals[o.online].(bool)
		if said && !online {
			if o.seeded {
				slog.Info("iolink: the master's session is down: the port sends nothing until its process data out is read again", "port", o.Name, "master", o.Master, "number", o.Num)
			}
			o.seeded = false
			continue
		}
		if o.seeded || !online {
			continue
		}
		raw, has := vals[o.outM]
		if !has || raw == nil {
			continue
		}
		if qq, ok := q[o.outM]; ok && qq != nio.Good {
			continue
		}
		if s, text := raw.(string); text && s == "" {
			// The master holds no process data out for the port (nothing was
			// ever written): there is nothing to keep, and an item nobody
			// handed is the gate's zero, as tags mode sends it.
			o.seeded = true
			continue
		}
		img, err := iolink.Image(o.spec.PDOut.Form, raw, o.dev.Out.Octets())
		if err != nil {
			slog.Warn("iolink: the master's process data out cannot be read back to seed the port; it sends nothing", "port", o.Name, "master", o.Master, "number", o.Num, "reason", err.Error())
			continue
		}
		items, err := o.dev.Out.Decode(img)
		if err != nil {
			slog.Warn("iolink: the master's process data out cannot be decoded to seed the port; it sends nothing", "port", o.Name, "master", o.Master, "number", o.Num, "reason", err.Error())
			continue
		}
		for i, v := range items {
			if i < len(o.ref) && o.ref[i] != nil {
				continue // the program's (or an operator's) value
			}
			if err := o.gate.Set(i, v); err != nil {
				slog.Warn("iolink: a process data out item read back does not fit; it stays unset", "port", o.Name, "item", i, "reason", err.Error())
			}
		}
		o.seeded = true
	}
}
