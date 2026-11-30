//go:build !js

package devbind

// What a controller's master session asks of its ports (opcua.go, a
// controller-only adapter): out of the playground's wasm.

// wantsPush reports whether a port has something for the master that only a
// push carries: the flag it has handed (and the image before it) is not what
// its gate now plans, because the port was armed, re-armed or disarmed, or
// the flag waits one push behind its image. The runtime pushes only on a
// change of its outputs (Options.AlwaysWriteOutputs), so without asking, a
// port whose program values stand still would never get its valid flag, or
// the image a check armed it with between pushes.
//
// It asks once per push: like any io.OutputsRequester it is true once, and
// the next push lets it ask again. The runtime also asks during a hold,
// which pushes nothing (runtime/hold.go): a level here would re-send the
// hold's safe values every scan.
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
		var mismatch bool
		switch {
		case o.outValidC != "" && plans != o.valid:
			// A push that could not plan or carry the image said so as its
			// error; asking to send it again would only repeat that. The
			// flag going down is always asked for.
			mismatch = !plans || !o.failed
		case o.outValidC == "" && plans && !o.sentArmed:
			mismatch = !o.failed
		}
		if mismatch {
			o.asked, want = true, true
		}
	}
	return want
}
