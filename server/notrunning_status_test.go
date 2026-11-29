package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/joyautomation/nautilus/runtime"
)

// A write or force refused because no scan has shown an event member yet is
// retryable: 503 with Retry-After, not a permanent 400 (#1521).
func TestNotRunningIsRetryableOverHTTP(t *testing.T) {
	err := fmt.Errorf("P101.Cmd.Stop: %w", runtime.ErrNotRunning)
	w := httptest.NewRecorder()
	if !refuseSwitching(w, err) || w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") == "" {
		t.Fatalf("force endpoints: answered=%v code=%d retry=%q, want 503 + Retry-After", w.Code != 200, w.Code, w.Header().Get("Retry-After"))
	}
}
