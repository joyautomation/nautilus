package sparkplug

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/sparkplug/spb"
)

// heldLease is a Termed coordinator: the lease held in term 1.
type heldLease struct{}

func (heldLease) IsLeader() bool { return true }
func (heldLease) Term() uint64   { return 1 }

// A command to a pair's new leader before its takeover (#1788) writes
// nothing, and is logged as refused with "send the command again": the
// takeover's retained load would undo it. The same command after the
// takeover lands.
func TestACommandBeforeTheTakeoverIsRefused(t *testing.T) {
	rt, err := runtime.New(runtime.Options{
		Program:     cmdProgramST,
		Libraries:   []string{cmdTypesST},
		Driver:      nio.NewMemory(),
		Scan:        50 * time.Millisecond,
		Coordinator: heldLease{},
		Tags: []runtime.TagDef{
			runtime.State("SpeedSP", 12.5),
			runtime.Typed("Motor1", runtime.RoleState, "Motor"),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	n, err := New(rt, Config{GroupID: "G", EdgeNode: "E", Log: log}, WithWritable("*"))
	if err != nil {
		t.Fatal(err)
	}
	cmd := Payload{Metrics: []Metric{{Name: "SpeedSP", Datatype: spb.DataType_Double, Value: 61.5}}}
	n.applyCommand("", cmd)
	if v := rt.Tags().Real("SpeedSP"); v != 12.5 {
		t.Errorf("SpeedSP = %v after a command before the takeover, want 12.5 (refused)", v)
	}
	if !strings.Contains(buf.String(), "send the command again") {
		t.Errorf("the refusal's log does not say to send it again: %s", buf.String())
	}
	rt.Scan() // the takeover
	n.applyCommand("", cmd)
	if v := rt.Tags().Real("SpeedSP"); v != 61.5 {
		t.Errorf("SpeedSP = %v after the command after the takeover, want 61.5", v)
	}
}
