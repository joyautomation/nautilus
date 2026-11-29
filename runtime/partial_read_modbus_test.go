package runtime_test

import (
	"context"
	"errors"
	"testing"
	"time"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/runtime"
)

// downChild fails every read, as the Siemens facade does before its first
// successful read (the CPU unreachable at start).
type downChild struct{}

func (downChild) ReadInputs() (nio.Values, error) {
	return nil, errors.New("siemens: not read yet (the CPU is unreachable)")
}
func (downChild) WriteOutputs(nio.Values) error { return nil }
func (downChild) InputNames() []string          { return []string{"S7_Level", "S7__Online"} }
func (downChild) OutputNames() []string         { return nil }

// #1502's repro: a real Modbus driver against a healthy slave, beside a
// child that cannot read. The Modbus value is delivered (it froze at its
// seed before), Modbus's companion says TRUE, the down child's companion
// FALSE, and its value reads Stale while Modbus's stays Good.
func TestOneDriverDownDoesNotFreezeAHealthyModbus(t *testing.T) {
	srv := newModbusSlave(t)
	srv.Unit(1).SetHolding(0, 10)
	mb := newModbus(t, srv)
	multi, err := nio.NewMulti(nio.NamedDriver{Name: "modbus", Driver: mb}, nio.NamedDriver{Name: "s7", Driver: downChild{}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	mb.Start(ctx)
	t.Cleanup(mb.Stop)
	rt, err := runtime.New(runtime.Options{
		Program: "PROGRAM P\nVAR_EXTERNAL In : UDINT; S7_Level : REAL; END_VAR\nEND_PROGRAM",
		Driver:  multi,
		Tags: []runtime.TagDef{
			runtime.Input("In", runtime.Comms()), runtime.Input("DEV__Online", runtime.Comms()),
			runtime.Input("S7_Level", runtime.Comms()), runtime.Input("S7__Online", runtime.Comms()),
			runtime.Typed("Cmd", runtime.RoleOutput, "UDINT"),
		},
		Scan: 20 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	waitScan(t, rt, func() bool { v, _ := rt.Tags().ReadPath("In"); return v == uint64(10) || v == int64(10) })
	waitScan(t, rt, func() bool { return rt.Tags().Bool("DEV__Online") })
	if rt.Tags().Bool("S7__Online") {
		t.Error("S7__Online is TRUE for a driver that has never read")
	}
	if q := rt.TagQuality("In"); q != nio.Good {
		t.Errorf("In quality = %v, want Good (Modbus answers)", q)
	}
	if q := rt.TagQuality("S7_Level"); q != nio.Stale {
		t.Errorf("S7_Level quality = %v, want Stale", q)
	}
	if !rt.InputReadFailing() {
		t.Error("InputReadFailing = false while s7 cannot read")
	}
}
