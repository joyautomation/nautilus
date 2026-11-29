//go:build !js

package project

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/modbus"
	"github.com/joyautomation/nautilus/modbus/slave"
	"github.com/joyautomation/nautilus/opcua"
	"github.com/joyautomation/nautilus/runtime"
)

// #1525: an event command the program still holds (Cmd.Start TRUE) must not
// be sent a second time by a route that makes the driver forget what it has
// written. After the press is delivered the test clears the device's coil, so
// a resend shows as the coil going TRUE again.
func startHeldPress(t *testing.T) (*modbus.Driver, *slave.Unit, *runtime.Runtime, func()) {
	t.Helper()
	srv := slave.NewServer("127.0.0.1:0", nil)
	drive := srv.Unit(1)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Stop)
	proj, err := Load(wiredProject(`name: w
tasks: [{ program: main.st, scan: 20ms }]
drivers: [{ type: modbus, scan-rate: 20ms }]
tags:
  - { name: Demand, role: setpoint, type: BOOL, init: false }
wirings:
  - type: Pump
    params: { endpoint: null }
    sources:
      drive: { driver: modbus, endpoint: "{endpoint}", unit-id: 1, timeout: 200ms }
    members:
      Running:   { from: drive, table: coil, address: 0 }
      Cmd.Start: { to: drive, table: coil, address: 10, event: true }
instances:
  - { name: P101, type: Pump, params: { endpoint: "`+srv.Addr()+`" } }
`, "PROGRAM Main\nP101.Cmd.Start := Demand;\nEND_PROGRAM\n"), "")
	if err != nil {
		t.Fatal(err)
	}
	rt := startWired(t, proj)
	eventually(t, "the drive answers", func() bool { return rt.Tags().Bool("P101__Online") })
	pastFirstScans(t, rt)
	if err := rt.Tags().SetPath("Demand", true); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the press is delivered", func() bool { return drive.Coil(10) })
	drive.SetCoil(10, false) // a resend would set it again
	return proj.Runtime.Driver.(*modbus.Driver), drive, rt, func() {
		time.Sleep(500 * time.Millisecond)
		if drive.Coil(10) {
			t.Fatal("the held press was sent again")
		}
	}
}

func TestHeldEventPressNotResentAfterGateReopen(t *testing.T) {
	d, _, _, noResend := startHeldPress(t)
	var open atomic.Bool
	d.SetWriteGate(open.Load)
	time.Sleep(100 * time.Millisecond) // the driver sees the gate shut
	open.Store(true)
	noResend()
}

func TestHeldEventPressNotResentAfterReplaceSource(t *testing.T) {
	d, _, _, noResend := startHeldPress(t)
	m := d.Manifest()
	if err := d.ReplaceSource(m.Sources[0], m.Tags, modbus.ReplaceOptions{}); err != nil {
		t.Fatal(err)
	}
	noResend()
}

// A press the device answers "not run" (0x0B) is parked and, once its backoff
// is over, forgotten from written with an ask for every output. When the
// device answers again the press must not go out late: it was refused, and a
// trigger is never sent late.
func TestHeldEventPressNotResentAfterStuckRelease(t *testing.T) {
	d, drive, rt, noResend := startHeldPress(t)
	drive.InjectException(5, 0x0B)
	if err := rt.Tags().SetPath("Demand", false); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the device refuses the release", func() bool { return d.Health().Sources[0].Exceptions > 0 })
	before := d.Health().Sources[0].Exceptions
	if err := rt.Tags().SetPath("Demand", true); err != nil { // the second press, refused
		t.Fatal(err)
	}
	eventually(t, "the device refuses the press", func() bool { return d.Health().Sources[0].Exceptions > before })
	drive.InjectException(5, 0) // the device answers again
	time.Sleep(4 * time.Second) // past the retry backoff
	noResend()
}

// The OPC UA client's gate-reopen route: the held press is not sent again.
func TestHeldEventPressNotResentByOPCUAAfterGateReopen(t *testing.T) {
	drive := startUADrive(t, freeUAPort(t), "P101")
	proj := uaPumpProject(t, drive.url)
	rt := startWired(t, proj)
	eventually(t, "online", func() bool { return rt.Tags().Bool("P101__Online") })
	pastFirstScans(t, rt)
	if err := rt.Tags().SetPath("Demand", true); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the press is delivered", func() bool { return drive.get(t, "P101/Start") == true })
	drive.set(t, "P101/Start", false) // a resend would set it again
	drv := proj.Runtime.Driver.(*opcua.Driver)
	var open atomic.Bool
	drv.SetWriteGate(open.Load)
	time.Sleep(150 * time.Millisecond)
	open.Store(true)
	time.Sleep(700 * time.Millisecond)
	if drive.get(t, "P101/Start") == true {
		t.Fatal("the held press was sent again after the gate reopened")
	}
}
