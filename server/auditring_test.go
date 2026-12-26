package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/audit"
)

// A caller that replaces its Server gives both the same ring: the second
// one's GET /api/audit has the first one's entries.
func TestServersSharingARingShareTheAuditList(t *testing.T) {
	ring := audit.NewRing(10)
	first := New(newTestRuntime(t), Options{AuditRing: ring})
	second := New(newTestRuntime(t), Options{AuditRing: ring})
	first.audit.record(audit.Entry{Action: "tag.write", Target: "Level", Result: audit.ResultOK})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://localhost/api/audit", nil)
	second.Handler().ServeHTTP(rec, req)
	if n := strings.Count(rec.Body.String(), `"tag.write"`); rec.Code != http.StatusOK || n != 1 {
		t.Errorf("GET /api/audit on the second server: %d, %d entries of the first; want 1\n%s", rec.Code, n, rec.Body)
	}
}
