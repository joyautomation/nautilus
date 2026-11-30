//go:build js

package project

import (
	"time"

	"github.com/joyautomation/nautilus/wirebind"
)

// withWiredSparkplug: in the browser every driver is simulated, so a Sparkplug
// host instance's bindings need no sparkplug-host driver to join.
func withWiredSparkplug(out []DriverConfig, _ *wirebind.Set) ([]DriverConfig, error) {
	return out, nil
}

// hostCompanion: the playground has no Sparkplug host manifest to name the
// edge node's online tag; the host's default name for it is the prefix and
// __Online, which an instance's fill (node:, device:) spells the same way.
func hostCompanion(c wirebind.Conn) string {
	if c.Device != "" {
		return c.Node + "_" + c.Device + "__Online"
	}
	return c.Node + "__Online"
}

// hostAcceptWithin: no host in the browser; the runtime's default bound
// holds.
func (m *Manifest) hostAcceptWithin(wirebind.Conn) time.Duration { return 0 }
