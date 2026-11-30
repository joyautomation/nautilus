//go:build !js

package devbind

import (
	"testing"

	nio "github.com/joyautomation/nautilus/io"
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
		t.Fatalf("ports: reads %v forget %v online %q", w.ports.reads != nil, w.ports.forget != nil, w.ports.online)
	}
	// The write gate opening again (a takeover, a hold released) moves the
	// ports' session as a new session would.
	before := w.ports.session()
	open := false
	d.SetWriteGate(func() bool { return open })
	same := nio.Values{"LEVEL1_Teach": true, "LEVEL1_Mode": int64(5), "LEVEL1_Lock": true, "LEVEL1__Rearm": false}
	_ = w.WriteOutputs(same) // a look that finds it shut
	open = true
	_ = w.WriteOutputs(same) // open again
	if w.ports.session() == before {
		t.Error("a gate that opened again does not unconfirm the ports")
	}
}
