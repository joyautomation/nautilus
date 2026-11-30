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
func (ps *ports) wantsPush() bool {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	for _, o := range ps.out {
		if o == nil || !o.started || o.failed {
			// The first push is the runtime's own; a push that could not
			// plan or carry the image said so as its error, and asking again
			// every scan would only repeat it.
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
