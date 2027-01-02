package eip

import (
	"context"
	"testing"
	"time"
)

// An operator who writes an output again at the value it holds asks for it
// again (runtime/rearm.go): the runtime names it through ForgetOutput, and
// the driver writes the value once more, though it last wrote that value.
// Here the controller moved off it meanwhile, as a program in it might.
func TestSameValueIsWrittenAgainAfterAForget(t *testing.T) {
	host, port, store := startEmulator(t)
	d, err := New(host, testManifest(), WithPort(port), WithScanRate(30*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	d.Start(context.Background())
	t.Cleanup(d.Stop)
	waitFor(t, "connect", func() bool { return d.Health().Connected })
	speedCmd := func() any { _, v, _ := store.Resolve("SpeedCmd"); return v }

	if err := d.WriteOutputs(map[string]any{"SpeedCmd": 7.25}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the first write", func() bool { return speedCmd() == 7.25 })
	store.UpdateValue("SpeedCmd", 1.0) // the controller moves off it

	if err := d.WriteOutputs(map[string]any{"SpeedCmd": 7.25}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond) // several write passes
	if v := speedCmd(); v != 1.0 {
		t.Fatalf("SpeedCmd = %v after the same value was handed again with no forget, want 1 (no write)", v)
	}

	d.ForgetOutput("SpeedCmd")
	if err := d.WriteOutputs(map[string]any{"SpeedCmd": 7.25}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the value written again after the forget", func() bool { return speedCmd() == 7.25 })
}
