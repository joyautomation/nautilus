//go:build !js

package devbind

import (
	"testing"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/opcua"
)

// The runtime pushes only when its outputs change, so a port asks for the
// pushes its gate needs, with the program's values standing still: the image
// a check armed it with; the valid flag once the master shows that image
// (#1545: waiting for the read, it asks for nothing); the flag taken away
// from a wrong device. Once the master holds what the gate plans it asks no
// more.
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
	take := func(device int64, pdo any) {
		v := masterVals(levelVendor, device, levelImage, true)
		if pdo != nil {
			v["M.Port1_PdoBytes"] = pdo
		}
		ps.take(v)
	}

	take(levelDevice, nil) // the first check is Ok: armed
	if ps.wantsPush() {
		t.Error("asked before the runtime's own first push")
	}
	push() // the driver's start-up baseline: the image waits for the next
	if !ps.wantsPush() {
		t.Fatal("an armed port does not ask for the push that carries its image")
	}
	if got := push(); got["M_Port1_PdoBytes"] != "8b" || got["M_Port1_PdoValid"] != false {
		t.Fatalf("the asked push: pdo %v valid %v, want 8b / false", got["M_Port1_PdoBytes"], got["M_Port1_PdoValid"])
	}
	take(levelDevice, nil) // a read that does not show the image yet
	if ps.wantsPush() {
		t.Error("asks while waiting for the master to show the image: only a read moves it")
	}
	take(levelDevice, "8b") // the master shows it
	if !ps.wantsPush() {
		t.Fatal("the image shown does not ask for the push that raises the flag")
	}
	if got := push(); got["M_Port1_PdoValid"] != true {
		t.Errorf("the asked push: the flag %v", got["M_Port1_PdoValid"])
	}
	take(levelDevice, "8b")
	if ps.wantsPush() {
		t.Error("still asking once the flag is up")
	}

	take(levelDevice+100, "8b") // a wrong device: the flag must go down
	if !ps.wantsPush() {
		t.Fatal("a wrong device does not ask for the push that drops the flag")
	}
	if got := push(); got["M_Port1_PdoValid"] != false {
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
	_ = ps.write(drv, same) // the hold released: a push (the image)
	v := masterVals(levelVendor, levelDevice, levelImage, true)
	v["M.Port1_PdoBytes"] = "8b"
	ps.take(v)
	if !ps.wantsPush() {
		t.Error("after the push, the image shown: no ask for the flag")
	}
}

// A push that cannot carry the image stops the asks to send it, never the
// ask that takes the flag away from a wrong device.
func TestPortStillAsksToDropTheFlagAfterAFailedPush(t *testing.T) {
	ps := portsOf(t, pfMaster(t, nil))
	o := ps.out[0]
	drv := &fakeDriver{}
	same := nio.Values{"LEVEL1_Teach": true, "LEVEL1_Mode": int64(5), "LEVEL1_Lock": true, "LEVEL1__Rearm": false}
	v := masterVals(levelVendor, levelDevice, levelImage, true)
	ps.take(v)
	_ = ps.write(drv, same) // baseline
	_ = ps.write(drv, same) // 8b
	v["M.Port1_PdoBytes"] = "8b"
	ps.take(v)
	_ = ps.write(drv, same) // the flag
	// Now no carrier can be made: a change fails to go out.
	spec := *o.spec
	pdOut := *spec.PDOut
	pdOut.Form = "nonsense"
	spec.PDOut = &pdOut
	o.spec = &spec
	_ = ps.write(drv, nio.Values{"LEVEL1_Teach": false, "LEVEL1_Mode": int64(2), "LEVEL1_Lock": false, "LEVEL1__Rearm": false})
	if !o.valid || !o.failed {
		t.Fatalf("the premise: the flag up (%v) beside a failed carrier (%v)", o.valid, o.failed)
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

// The master's session going down with the flag up asks for the push that
// takes the flag down (#1545: the images are forgotten in the read that sees
// it, and the master is told at once, not at the program's next change).
func TestPortAsksToDropTheFlagWhenTheSessionGoes(t *testing.T) {
	r := newConfirmRig(t)
	r.armed(t)
	v := masterVals(levelVendor, levelDevice, levelImage, true)
	v["M.Port1_PdoBytes"], v["M__Online"] = "04", false
	r.ps.take(v)
	if !r.ps.wantsPush() {
		t.Fatal("the session down with the flag up: no ask")
	}
	_ = r.ps.write(r.drv, nio.Values{"LEVEL1_Teach": false, "LEVEL1_Mode": int64(2), "LEVEL1_Lock": false, "LEVEL1__Rearm": false})
	if got := r.drv.got[len(r.drv.got)-1]["M_Port1_PdoValid"]; got != false {
		t.Errorf("the asked push: the flag %v, want false", got)
	}
}

// A stale spell's resend is asked for with the flag up too: the flag up over
// an older image of the spell, the newest refused, the program standing
// still. Exactly one push is asked, and it carries the newest image.
func TestPortAsksForTheResendWithTheFlagUp(t *testing.T) {
	r := newConfirmRig(t)
	r.scan(true, levelDevice, 2, false)  // baseline
	r.scan(false, levelDevice, 2, false) // 04 handed
	r.scan(false, levelDevice, 3, false) // 06 handed
	r.showing = "04"                     // the master took 04, refuses 06
	r.scan(true, levelDevice, 3, false)
	if got := r.scan(false, levelDevice, 3, false); got["M_Port1_PdoValid"] != true {
		t.Fatalf("the premise: the flag up over 04, %v", got["M_Port1_PdoValid"])
	}
	// The program stands still: reads only, no push of its own.
	read := func() {
		r.reads++
		v := masterVals(levelVendor, levelDevice, levelImage, true)
		v["M.Port1_PdoBytes"], v["M__Online"] = r.showing, true
		r.ps.take(v)
	}
	for i := 0; i < unconfirmedReads; i++ {
		read()
	}
	if q := r.ps.quality(map[string]nio.Quality{}, nil)["LEVEL1"]; q != nio.Stale {
		t.Fatalf("the premise: the spell went Stale, quality %v", q)
	}
	if !r.ps.wantsPush() {
		t.Fatal("a stale spell with the flag up asks for no push: the resend never goes out")
	}
	if r.ps.wantsPush() {
		t.Error("asked twice before the push")
	}
	r.forgot = nil
	_ = r.ps.write(r.drv, nio.Values{"LEVEL1_Teach": false, "LEVEL1_Mode": int64(3), "LEVEL1_Lock": false, "LEVEL1__Rearm": false})
	got := r.drv.got[len(r.drv.got)-1]
	if got["M_Port1_PdoBytes"] != "06" || len(r.forgot) != 1 {
		t.Errorf("the asked push: pdo %v forgot %v, want the newest image 06 sent again", got["M_Port1_PdoBytes"], r.forgot)
	}
	read()
	if r.ps.wantsPush() {
		t.Error("still asking after the resend")
	}
}

// A lost session after a failed carrier: no image can be asked for, but the
// flag going down still is.
func TestPortAsksToDropTheFlagWhenTheSessionGoesAfterAFailedPush(t *testing.T) {
	r := newConfirmRig(t)
	r.armed(t)
	o := r.ps.out[0]
	spec := *o.spec
	pdOut := *spec.PDOut
	pdOut.Form = "nonsense"
	spec.PDOut = &pdOut
	o.spec = &spec
	r.scan(false, levelDevice, 3, false) // a change that cannot be carried
	if !o.failed || !o.valid {
		t.Fatalf("the premise: failed %v, flag %v", o.failed, o.valid)
	}
	v := masterVals(levelVendor, levelDevice, levelImage, true)
	v["M.Port1_PdoBytes"], v["M__Online"] = "04", false
	r.ps.take(v)
	if !r.ps.wantsPush() {
		t.Error("the session down with the flag up after a failed carrier: no ask to drop it")
	}
}
