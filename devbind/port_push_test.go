//go:build !js

package devbind

import (
	"testing"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/opcua"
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

// The ask is once per push, as any io.OutputsRequester's: the runtime asks
// every scan of a takeover hold, which pushes nothing (runtime/hold.go), and
// a level would re-send the hold's safe values every scan.
func TestPortAsksOncePerPush(t *testing.T) {
	ps := portsOf(t, pfMaster(t, nil))
	drv := &fakeDriver{}
	same := nio.Values{"LEVEL1_Teach": true, "LEVEL1_Mode": int64(5), "LEVEL1_Lock": true, "LEVEL1__Rearm": false}
	ps.take(masterVals(levelVendor, levelDevice, levelImage, true))
	_ = ps.write(drv, same) // the baseline
	if !ps.wantsPush() {
		t.Fatal("the premise: an armed port asks")
	}
	for i := 0; i < 5; i++ {
		if ps.wantsPush() {
			t.Fatalf("asked again on scan %d with no push between (a hold)", i+2)
		}
	}
	_ = ps.write(drv, same) // the hold released: a push
	if !ps.wantsPush() {
		t.Error("after the push, the flag still a push behind: no ask")
	}
}

// A push that cannot carry the image stops the asks to send it, never the
// ask that takes the flag away from a wrong device.
func TestPortStillAsksToDropTheFlagAfterAFailedPush(t *testing.T) {
	ps := portsOf(t, pfMaster(t, nil))
	o := ps.out[0]
	spec := *o.spec
	pdOut := *spec.PDOut
	pdOut.Form = "nonsense"
	spec.PDOut = &pdOut
	o.spec = &spec
	drv := &fakeDriver{}
	same := nio.Values{"LEVEL1_Teach": true, "LEVEL1_Mode": int64(5), "LEVEL1_Lock": true, "LEVEL1__Rearm": false}
	ps.take(masterVals(levelVendor, levelDevice, levelImage, true))
	for i := 0; i < 4 && !o.valid; i++ {
		_ = ps.write(drv, same)
	}
	if !o.valid || !o.failed {
		t.Fatalf("the premise: the flag went up (%v) beside a failed carrier (%v)", o.valid, o.failed)
	}
	ps.take(masterVals(levelVendor, levelDevice+100, levelImage, true))
	if !ps.wantsPush() {
		t.Error("a wrong device after a failed push: the ask that drops the flag is blocked")
	}
}

// The master's own ask (a write gate that reopened, #601) is read and
// cleared on every call, whatever the ports want: skipping it would leave it
// set, and its push would come a scan late or never.
func TestOPCUAMasterConsumesItsOwnAsk(t *testing.T) {
	s := pfMaster(t, nil)
	od := s.OPCUADevices()[0]
	d, err := opcua.New("opc.tcp://192.0.2.1:4840", od.Manifest, opcua.WithName("M"), opcua.WithOnlineTag("M__Online"), opcua.WithSecurity("None", "None"))
	if err != nil {
		t.Fatal(err)
	}
	w, err := s.WrapOPCUA("M", d, "None", "None")
	if err != nil {
		t.Fatal(err)
	}
	open := false
	d.SetWriteGate(func() bool { return open })
	same := nio.Values{"LEVEL1_Teach": true, "LEVEL1_Mode": int64(5), "LEVEL1_Lock": true, "LEVEL1__Rearm": false}
	_ = w.WriteOutputs(same) // a look that finds the gate shut
	open = true
	_ = w.WriteOutputs(same) // open again: the driver asks for every output
	w.ports.take(masterVals(levelVendor, levelDevice, levelImage, true))
	if !w.OutputsWanted() {
		t.Fatal("the premise: the ports (and the driver) ask")
	}
	if d.OutputsWanted() {
		t.Error("the master's own ask was left set: OutputsWanted must read it every call")
	}
}
