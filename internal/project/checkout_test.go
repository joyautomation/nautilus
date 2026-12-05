//go:build !js

package project

import (
	"testing"

	"github.com/joyautomation/nautilus/wirebind"
	"github.com/joyautomation/nautilus/wiring"
)

// A checkout may force a wiring to: member, since a force of one goes out
// as a command (runtime.TestPushForcedCommandGoesOut), but never a both:
// member, whose force is the logic's view and is never sent
// (runtime.TestPushBothForceIsNoCommand), nor a from: member.
func TestForceSendsOutOnlyThroughATo(t *testing.T) {
	wired := &wirebind.Set{Instances: []*wirebind.Instance{{Name: "P1", Members: []wirebind.Member{
		{Path: "Running", Kind: wiring.From},
		{Path: "Cmd.Start", Kind: wiring.To},
		{Path: "SpeedSP", Kind: wiring.Both},
	}}}}
	for path, want := range map[string]bool{"P1.Cmd.Start": true, "p1.cmd.start": true, "P1.SpeedSP": false, "P1.Running": false, "P2.Cmd.Start": false} {
		if got := forceSendsOut(nil, wired, path); got != want {
			t.Errorf("%s: %v, want %v", path, got, want)
		}
	}
}
