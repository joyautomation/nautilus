//go:build js

package project

import (
	"time"

	"github.com/joyautomation/nautilus/wirebind"
)

// withWiredEIP: in the browser every driver is simulated, so an instance's
// EtherNet/IP bindings need no eip driver to join.
func withWiredEIP(out []DriverConfig, _ *wirebind.Set) ([]DriverConfig, error) { return out, nil }

// bothPollRate: no poll to measure in the browser; the runtime's default
// bound holds.
func (m *Manifest) bothPollRate(*wirebind.Instance, wirebind.Member, wirebind.Conn) time.Duration {
	return 0
}
