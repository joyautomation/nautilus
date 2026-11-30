//go:build !js

package devbind

import (
	"testing"

	nio "github.com/joyautomation/nautilus/io"
)

// The runtime pushes only when its outputs change, so a port asks for the
// pushes its gate needs: the image a check armed it with, the valid flag a
// push behind it, and the flag taken away from a wrong device, all with the
// program's values standing still. Once the master holds what the gate plans
// it asks no more.
func TestPortAsksForThePushItNeeds(t *testing.T) {
	ps := portsOf(t, pfMaster(t, nil))
	drv := &fakeDriver{}
	same := nio.Values{"LEVEL1_Teach": true, "LEVEL1_Mode": int64(5), "LEVEL1_Lock": true, "LEVEL1__Rearm": false}
	push := func() nio.Values {
		t.Helper()
		if err := ps.write(drv, same); err != nil {
			t.Fatal(err)
		}
		return drv.got[len(drv.got)-1]
	}
	take := func(device int64) { ps.take(masterVals(levelVendor, device, levelImage, true)) }

	take(levelDevice) // the first check is Ok: armed
	if ps.wantsPush() {
		t.Error("asked before the runtime's own first push")
	}
	push() // the driver's start-up baseline: the image waits for the next
	asks := 0
	var got nio.Values
	for ps.wantsPush() {
		if asks++; asks > 5 {
			t.Fatal("still asking after five pushes")
		}
		got = push()
	}
	if got["M_Port1_PdoBytes"] != "8b" || got["M_Port1_PdoValid"] != true || asks != 2 {
		t.Errorf("after %d asked pushes: pdo %v valid %v, want 8b and the flag in two", asks, got["M_Port1_PdoBytes"], got["M_Port1_PdoValid"])
	}

	take(levelDevice + 100) // a wrong device: the flag must go down
	if !ps.wantsPush() {
		t.Fatal("a wrong device does not ask for the push that drops the flag")
	}
	if got = push(); got["M_Port1_PdoValid"] != false {
		t.Errorf("the asked push left the flag %v", got["M_Port1_PdoValid"])
	}
	if ps.wantsPush() {
		t.Error("still asking once the flag is down")
	}
}

// Without a valid flag a port asks for the one push that carries the image
// it was armed with, and then no more.
func TestPortAsksForItsImageWithoutAValidFlag(t *testing.T) {
	d := Device{Name: "M", Profile: "ifm-al1590", Endpoint: "h", Params: map[string]string{"location": "X"},
		Ports: map[int]Port{1: {Name: "LEVEL1", IODD: levelFile}}}
	s, err := Resolve(portFS(t, d.Profile), []Device{d})
	if err != nil {
		t.Fatal(err)
	}
	ps := portsOf(t, s)
	drv := &fakeDriver{}
	ps.take(nio.Values{"M.Port1_Pdin": "FE0DFFD1", "M.Port1_VendorID": int64(levelVendor), "M.Port1_DeviceID": int64(levelDevice)})
	same := nio.Values{"LEVEL1_Teach": true, "LEVEL1_Mode": int64(5), "LEVEL1_Lock": true, "LEVEL1__Rearm": false}
	if err := ps.write(drv, same); err != nil { // the baseline
		t.Fatal(err)
	}
	if !ps.wantsPush() {
		t.Fatal("an armed port with its image held back does not ask")
	}
	if err := ps.write(drv, same); err != nil {
		t.Fatal(err)
	}
	if got := drv.got[len(drv.got)-1]["M_Port1_Pdout"]; got != "8B" {
		t.Errorf("the asked push carried %v, want 8B", got)
	}
	if ps.wantsPush() {
		t.Error("still asking once the image went out")
	}
}

// A push that cannot carry the image says so as its error; the port does
// not then ask for a push every scan (every driver handed every output, every
// event rebased) to repeat it.
func TestPortNeverAsksForeverAfterAFailedPush(t *testing.T) {
	ps := portsOf(t, pfMaster(t, nil))
	o := ps.out[0]
	spec := *o.spec
	pdOut := *spec.PDOut
	pdOut.Form = "nonsense" // no carrier can be made
	spec.PDOut = &pdOut
	o.spec = &spec
	drv := &fakeDriver{}
	same := nio.Values{"LEVEL1_Teach": true, "LEVEL1_Mode": int64(5), "LEVEL1_Lock": true, "LEVEL1__Rearm": false}
	ps.take(masterVals(levelVendor, levelDevice, levelImage, true))
	_ = ps.write(drv, same)
	if err := ps.write(drv, same); err == nil {
		t.Fatal("the premise: a carrier that cannot be made is an error")
	}
	if ps.wantsPush() {
		t.Error("asks again after a push that failed: it would ask every scan")
	}
}
