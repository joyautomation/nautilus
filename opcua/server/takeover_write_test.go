package server

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/gopcua/opcua/ua"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/runtime"
)

// heldLease is a Termed coordinator: the lease held in term 1.
type heldLease struct{}

func (heldLease) IsLeader() bool { return true }
func (heldLease) Term() uint64   { return 1 }

// An OPC UA Write to a pair's new leader before its takeover (#1788) is
// refused whole with Bad_InvalidState (retry), not answered Good and then
// undone by the takeover's retained load; after the takeover the same
// Write is Good and the values stand.
func TestAWriteBeforeTheTakeoverIsBadInvalidState(t *testing.T) {
	rt, err := runtime.New(runtime.Options{
		Program:     "PROGRAM P\nVAR_EXTERNAL Speed : REAL; Hi : REAL; END_VAR\nEND_PROGRAM",
		Driver:      nio.NewMemory(),
		Scan:        time.Second,
		Coordinator: heldLease{},
		Tags:        []runtime.TagDef{runtime.Setpoint("Speed", 0.0), runtime.Setpoint("Hi", 0.0)},
	})
	if err != nil {
		t.Fatal(err)
	}
	f := &writeFixture{rt: rt, log: &syncBuffer{}}
	s, err := New(rt, Options{Endpoint: "localhost:0", Name: "lab", Sweep: 20 * time.Millisecond,
		Writable: []string{"Speed", "Hi"}, AnonymousWrites: true, Logger: slog.New(slog.NewTextHandler(f.log, nil))})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Stop)
	f.s = s
	f.anon = f.connectAnonymous(t)

	for i, got := range write(t, f.anon, wv("Speed", 5.0), wv("Hi", 6.0)) {
		if got != ua.StatusBadInvalidState {
			t.Errorf("item %d of a Write before the takeover: %s, want Bad_InvalidState", i, statusName(got))
		}
	}
	if v := stored(t, rt, "Speed"); v != 0.0 {
		t.Errorf("Speed = %v after a refused Write", v)
	}
	rt.Scan() // the takeover
	for i, got := range write(t, f.anon, wv("Speed", 5.0), wv("Hi", 6.0)) {
		if got != ua.StatusGood {
			t.Errorf("item %d of the Write after the takeover: %s", i, statusName(got))
		}
	}
	if v := stored(t, rt, "Speed"); v != 5.0 {
		t.Errorf("Speed = %v after the Write, want 5", v)
	}
}
