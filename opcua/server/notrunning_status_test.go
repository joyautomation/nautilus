package server

import (
	"fmt"
	"testing"

	"github.com/gopcua/opcua/ua"

	"github.com/joyautomation/nautilus/runtime"
)

// A press refused because no scan has shown the event member yet is a state
// the client can retry, not a member that is never writable (#1521).
func TestFrontDoorStatusNotRunningIsInvalidState(t *testing.T) {
	err := fmt.Errorf("P101.Cmd.Stop: %w", runtime.ErrNotRunning)
	if got := frontDoorStatus(err); got != ua.StatusBadInvalidState {
		t.Fatalf("status = %v, want BadInvalidState", got)
	}
}

// A write to a pair's new leader before its takeover (#1788) is the same
// retryable state.
func TestFrontDoorStatusTakeoverPendingIsInvalidState(t *testing.T) {
	if got := frontDoorStatus(runtime.ErrTakeoverPending); got != ua.StatusBadInvalidState {
		t.Fatalf("status = %v, want BadInvalidState", got)
	}
}
