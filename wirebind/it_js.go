//go:build js

package wirebind

import "github.com/joyautomation/nautilus/wiring"

// The playground runs no IT-hardware driver, and the code that checks one is
// not linked into it (its size budget): an IT source is refused in one line,
// and the hooks below never run past that.

func (r *resolver) itSource(w *wiring.Wiring, name string, _ wiring.Source) {
	r.add(w.Pos, "wiring %q: source %q: snmp/redfish/prometheus sources run on a controller, not in the playground", w.WiringName(), name)
}

func (r *resolver) itBoth(wiring.Pos, string, string)                      {}
func (r *resolver) itInstance(*wiring.Instance, *Instance, *wiring.Wiring) {}
func (r *resolver) itConn(*Conn, wiring.Source, *Instance)                 {}
func (r *resolver) itClaims([]*Instance)                                   {}

// A to: member's write: names a manifest write of an IT-hardware driver, and
// none runs here; a driver that is not one ignores write:, and naut check on a
// controller refuses it (the playground's size budget).
func (r *resolver) fenceWrite(*wiring.Wiring, wiring.Pos, string, string, string)  {}
func (r *resolver) overrideWrite(*wiring.Instance, *wiring.Wiring, string, string) {}
