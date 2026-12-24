//go:build !js

package wirebind

import "github.com/joyautomation/nautilus/wiring"

// DriverKeys are the keys the drivers of the instances have between them,
// spelled as the runtime spells them: in what is delivered, a key per from:
// and both: member; out what is sent, a key per leaf of a to: or both: one
// (which is a struct or an array only where a fill brings it).
func (s *Set) DriverKeys() (in, out []string) {
	for _, inst := range s.InstancesList() {
		for _, m := range inst.Members {
			key := inst.Key(m)
			if m.Kind == wiring.From || m.Kind == wiring.Both {
				in = append(in, key)
			}
			if m.Kind == wiring.To || m.Kind == wiring.Both {
				out = append(out, leavesOf(key, m.Type)...)
			}
		}
	}
	return in, out
}
