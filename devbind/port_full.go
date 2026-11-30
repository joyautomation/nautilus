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
// push carries. The runtime pushes only on a change of its outputs
// (Options.AlwaysWriteOutputs), so without asking, a port whose program
// values stand still would never send:
//   - the image it was armed with, or one to send again (a resend after a
//     break, a lost session or a stale spell, #1545);
//   - the valid flag once a read has confirmed the image (#1545: the flag
//     waits for the master to show it, never for a push alone);
//   - the flag going down for a wrong device.
//
// A port waiting for the master to show its image asks for nothing: only a
// read can move it. It asks once per push: like any io.OutputsRequester it is
// true once, and the next push lets it ask again. The runtime also asks
// during a hold, which pushes nothing (runtime/hold.go): a level here would
// re-send the hold's safe values every scan.
func (ps *ports) wantsPush() bool {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	want := false
	for _, o := range ps.out {
		if o == nil || !o.started || o.asked {
			continue // the first push is the runtime's own
		}
		if o.members && !o.seeded {
			// Waiting for its seed a port sends no image, but a flag left up
			// goes down (push).
			if o.outValidC != "" && o.valid {
				o.asked, want = true, true
			}
			continue
		}
		if o.outValidC == "" && o.outC == "" {
			continue
		}
		plans := o.gate.Drives() && o.gate.Armed()
		// An image to hand: none since the port was armed, or one to send
		// again. A push that could not plan or carry the image said so as
		// its error; asking to send it again would only repeat that.
		image := plans && (len(o.images) == 0 || o.refresh) && !o.failed
		// The flag going down is always asked for; an image to hand is asked
		// for with the flag up too (a stale spell's resend); the flag going
		// up once a read showed a program image.
		flagDown := o.outValidC != "" && o.valid && (!plans || o.drop)
		flagUp := o.outValidC != "" && plans && !o.valid && o.shownAny
		if flagDown || image || flagUp {
			o.asked, want = true, true
		}
	}
	return want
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
			o.unseed() // what was handed and seeded in the session is nobody's now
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
		if o.outValidM != "" {
			// An image under a flag that reads false is nobody's live
			// output (a run that ended in a fault left it): the items nobody
			// handed are the gate's zero, as a cold start in tags mode;
			// unless this port lowered the flag itself in this leadership
			// (lowered: a lost session), when the image is its own. A
			// profile with no flag point cannot tell, and seeds from the read.
			valid, said := vals[o.outValidM].(bool)
			if !said {
				continue
			}
			if qq, ok := q[o.outValidM]; ok && qq != nio.Good {
				continue
			}
			if !valid && !o.lowered {
				o.seeded, o.seedWarned = true, false
				continue
			}
		}
		if s, text := raw.(string); text && s == "" {
			// The master holds no process data out for the port (nothing was
			// ever written): there is nothing to keep, and an item nobody
			// handed is the gate's zero, as tags mode sends it.
			o.seeded = true
			continue
		}
		img, err := iolink.Image(o.spec.PDOut.Form, raw, o.dev.Out.Octets())
		var items []any
		if err == nil {
			items, err = o.dev.Out.Decode(img)
		}
		if err != nil {
			if !o.seedWarned {
				slog.Warn("iolink: the master's process data out cannot be read back to seed the port; it sends nothing until it can", "port", o.Name, "master", o.Master, "number", o.Num, "reason", err.Error())
			}
			o.seedWarned = true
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
		o.seeded, o.seedWarned, o.lowered = true, false, false
	}
}
