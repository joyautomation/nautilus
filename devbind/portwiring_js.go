//go:build js

package devbind

import (
	"fmt"

	"github.com/joyautomation/nautilus/wiring"
)

// In the playground IO-Link port devices run in tags mode only: members
// mode's port wiring stays out of its wasm (portwiring_full.go).

func portsMembersRefusal(d *device) error {
	if len(d.ports) == 0 {
		return nil
	}
	return fmt.Errorf("device %s: an IO-Link master's ports: run with device-commands: members on a controller (naut run), not in the playground; keep device-commands: tags here", d.Name)
}

func usePortMembers(*device)                                                  {}
func (d *device) portWiring(*wiring.File, map[string]string, map[string]bool) {}
func (p *portDev) portMemberRefusal() error                                   { return nil }
func (s *Set) portTypesST() string                                            { return "" }
