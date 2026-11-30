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

// Members mode: the master's own wired session gives its ports the same
// session as WrapOPCUA (#1545), and an image the master never shows makes the
// port's Identity Stale (its root rolls up from it), as the wait for the seed
// does.
func TestWiredMasterConfirmsAsTagsMode(t *testing.T) {
	s := membersMaster(t, nil)
	d, err := opcua.New("opc.tcp://192.0.2.1:4840", s.OPCUADevices()[0].Manifest, opcua.WithName("M"), opcua.WithOnlineTag("M__Online"), opcua.WithSecurity("None", "None"))
	if err != nil {
		t.Fatal(err)
	}
	w, ok := s.WrapWiredOPCUA("M", d).(*OPCUADriver)
	if !ok {
		t.Fatal("the wired master is not wrapped")
	}
	if w.ports.reads == nil || w.ports.forget == nil || w.ports.session == nil || w.ports.online != "M__Online" {
		t.Errorf("wired ports: reads %v forget %v session %v online %q", w.ports.reads != nil, w.ports.forget != nil, w.ports.session != nil, w.ports.online)
	}

	ps := newPorts(s.devices[0].ports)
	drv := &fakeDriver{}
	read := func() {
		v := masterVals(levelVendor, levelDevice, levelImage, true)
		v["M__Online"], v["M.Port1_PdoBytes"] = true, "00" // the master never takes the image
		ps.take(v)
		ps.seed(v, nil)
	}
	read()
	_ = ps.write(drv, nio.Values{"LEVEL1.Cmd.Mode": int64(2)}) // baseline
	_ = ps.write(drv, nio.Values{})                            // the image 04
	for i := 0; i < unconfirmedReads; i++ {
		read()
	}
	q := ps.quality(map[string]nio.Quality{}, nil)
	if q["LEVEL1.Identity"] != nio.Stale {
		t.Errorf("an image the master never showed: Identity quality %v, want Stale (%v)", q["LEVEL1.Identity"], q)
	}
	if _, said := q["LEVEL1"]; said {
		t.Errorf("members mode said the tags mode's struct tag: %v", q)
	}
}
