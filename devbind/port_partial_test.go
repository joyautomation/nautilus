//go:build !js

package devbind

import (
	"errors"
	"strings"
	"testing"

	nio "github.com/joyautomation/nautilus/io"
)

// A port that refuses a value still hands the master everything else, and
// the master's driver takes it. The push's error says so (#1497): every key
// but the refused ones was taken, from every port, so the runtime counts a
// taken event: command as handed and retries only what was refused.
func TestPortRefusalIsAPartialWrite(t *testing.T) {
	ps := portsOf(t, pfMaster(t, func(d *Device) {
		d.Ports[2] = Port{Name: "LEVEL2", IODD: levelFile}
	}))
	drv := &fakeDriver{}
	ok := nio.Values{
		"LEVEL1_Teach": true, "LEVEL1_Mode": int64(5), "LEVEL1_Lock": true, "LEVEL1__Rearm": false,
		"LEVEL2_Teach": true, "LEVEL2_Mode": int64(5), "LEVEL2_Lock": true, "LEVEL2__Rearm": false,
		"M_Other": true,
	}
	if err := ps.write(drv, ok); err != nil {
		t.Fatalf("the premise: every value fits: %v", err)
	}
	bad := nio.Values{}
	for k, v := range ok {
		bad[k] = v
	}
	bad["LEVEL1_Mode"] = int64(1 << 20) // fits no item: refused
	bad["LEVEL2_Mode"] = int64(1 << 20) // the second port's refusal too
	bad["LEVEL1_Teach"] = false         // a change the gate takes
	err := ps.write(drv, bad)
	var partial *nio.PartialWriteError
	if !errors.As(err, &partial) {
		t.Fatalf("a refused value: %v (%T), want a PartialWriteError", err, err)
	}
	for k := range bad {
		want := k != "LEVEL1_Mode" && k != "LEVEL2_Mode"
		if partial.Taken(k) != want {
			t.Errorf("Taken(%s) = %v, want %v", k, partial.Taken(k), want)
		}
	}
	if got := drv.got[len(drv.got)-1]; got["M_Other"] != true {
		t.Errorf("the master's driver was not handed the rest of the push: %v", got)
	}
}

// A refused re-arm is reported and taken, like the port's other keys: the
// gate acted on it by refusing it, and handing it again would be a late
// press.
func TestPortRefusedRearmIsTaken(t *testing.T) {
	ps := portsOf(t, pfMaster(t, nil))
	drv := &fakeDriver{}
	vals := func(rearm bool) nio.Values {
		return nio.Values{"LEVEL1_Teach": true, "LEVEL1_Mode": int64(5), "LEVEL1_Lock": true, "LEVEL1__Rearm": rearm}
	}
	ps.take(masterVals(levelVendor, levelDevice+100, levelImage, true)) // a wrong device: a pulse is refused
	if err := ps.write(drv, vals(false)); err != nil {
		t.Fatal(err)
	}
	err := ps.write(drv, vals(true))
	var partial *nio.PartialWriteError
	if !errors.As(err, &partial) {
		t.Fatalf("a refused re-arm: %v (%T), want a PartialWriteError", err, err)
	}
	if !strings.Contains(err.Error(), "LEVEL1__Rearm") {
		t.Errorf("the refusal %q does not name the re-arm", err)
	}
	if !partial.Taken("LEVEL1__Rearm") || !partial.Taken("LEVEL1_Teach") {
		t.Errorf("Taken: __Rearm %v, Teach %v, want both true", partial.Taken("LEVEL1__Rearm"), partial.Taken("LEVEL1_Teach"))
	}
}

// The master's own driver failing took nothing: the plain error.
func TestPortMasterFailureTakesNothing(t *testing.T) {
	ps := portsOf(t, pfMaster(t, nil))
	vals := nio.Values{"LEVEL1_Teach": true, "LEVEL1_Mode": int64(1 << 20), "LEVEL1_Lock": true, "LEVEL1__Rearm": false}
	err := ps.write(&failDriver{}, vals)
	var partial *nio.PartialWriteError
	if err == nil || errors.As(err, &partial) {
		t.Fatalf("the master failed: %v, want its plain error (nothing taken)", err)
	}
}

type failDriver struct{ fakeDriver }

func (*failDriver) WriteOutputs(nio.Values) error { return errors.New("the master did not answer") }

// A port that could not carry its image refuses no key. Its event (the
// re-arm) was acted on by the gate at once, never held, so it was taken.
// Its levels are held by the gate, which is safe only because the gate
// plans again on every push: in members mode the runtime hands a taken leaf
// no more, and once the image can be made the next push carries the held
// value. (The image then rides every push at the port; the master's driver
// sends it once, as it does every unchanged write.)
func TestPortCarrierFailureTakesItsValuesAndSendsThemLater(t *testing.T) {
	ps := newPorts(membersMaster(t, nil).devices[0].ports)
	o := ps.out[0]
	good := o.spec
	spec := *o.spec
	pdOut := *spec.PDOut
	pdOut.Form = "nonsense" // no carrier can be made
	spec.PDOut = &pdOut
	drv := &fakeDriver{}
	v := masterVals(levelVendor, levelDevice, levelImage, true)
	v["M__Online"], v["M.Port1_PdoBytes"] = true, "81" // the device holds Teach and Lock
	ps.take(v)
	ps.seed(v, nil)
	push := func(vals nio.Values) (nio.Values, error) {
		err := ps.write(drv, vals)
		return drv.got[len(drv.got)-1], err
	}
	if _, err := push(nio.Values{"LEVEL1.Cmd.Mode": int64(2), "LEVEL1.Cmd.Rearm": false}); err != nil {
		t.Fatal(err) // the driver's start-up baseline
	}
	if got, err := push(nio.Values{}); err != nil || got["M.Cmd.Port1_PdoBytes"] != "85" {
		t.Fatalf("the premise: pdo %v (%v), want 85", got["M.Cmd.Port1_PdoBytes"], err)
	}

	o.spec = &spec
	got, err := push(nio.Values{"LEVEL1.Cmd.Mode": int64(0), "LEVEL1.Cmd.Rearm": true}) // and a re-arm the gate acts on
	var partial *nio.PartialWriteError
	if !errors.As(err, &partial) {
		t.Fatalf("the premise: a carrier that cannot be made: %v (%T), want a PartialWriteError", err, err)
	}
	if !partial.Taken("LEVEL1.Cmd.Mode") {
		t.Error("Taken(LEVEL1.Cmd.Mode) = false: the gate holds it")
	}
	if !partial.Taken("LEVEL1.Cmd.Rearm") {
		t.Error("Taken(LEVEL1.Cmd.Rearm) = false: the gate re-armed, and handing it again would be a late press")
	}
	if img, sent := got["M.Cmd.Port1_PdoBytes"]; sent {
		t.Fatalf("the premise: the image %v went out", img)
	}

	o.spec = good // the image can be made again
	if got, err = push(nio.Values{}); err != nil || got["M.Cmd.Port1_PdoBytes"] != "81" {
		t.Errorf("the push after: pdo %v (%v), want 81 (the held Mode 0), handed by nobody again", got["M.Cmd.Port1_PdoBytes"], err)
	}
}
