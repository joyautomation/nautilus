//go:build !js

package devbind

// What a controller's master session asks of its ports (opcua.go, a
// controller-only adapter): out of the playground's wasm.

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
