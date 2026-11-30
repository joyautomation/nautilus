//go:build !js

package devbind

import (
	"testing"

	"github.com/joyautomation/nautilus/opcua"
)

// The master's adapter gives its ports the session's own read count, forget
// and companion: without them the confirmation (#1545) would take the held
// snapshot for a fresh read and could not send a lost image again.
func TestOPCUAMasterGivesItsPortsTheSession(t *testing.T) {
	s := pfMaster(t, nil)
	d, err := opcua.New("opc.tcp://192.0.2.1:4840", s.OPCUADevices()[0].Manifest, opcua.WithName("M"), opcua.WithOnlineTag("M__Online"), opcua.WithSecurity("None", "None"))
	if err != nil {
		t.Fatal(err)
	}
	w, err := s.WrapOPCUA("M", d, "None", "None")
	if err != nil {
		t.Fatal(err)
	}
	if w.ports.reads == nil || w.ports.forget == nil || w.ports.session == nil || w.ports.online != "M__Online" {
		t.Errorf("ports: reads %v forget %v online %q", w.ports.reads != nil, w.ports.forget != nil, w.ports.online)
	}
}
