package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/joyautomation/nautilus/auth"
)

// liveController is a stand-in controller that records the live changes
// it is sent and answers them as the real one does.
func liveController(t *testing.T) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var got []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization")+" "+string(b))
		mu.Unlock()
		var req struct {
			Name string `json:"name"`
			OIDC bool   `json:"oidc"`
		}
		json.Unmarshal(b, &req)
		kind := "user:"
		if req.OIDC {
			kind = "oidc:"
		}
		json.NewEncoder(w).Encode(map[string]any{"principal": kind + req.Name, "changed": true, "was": "[operator]", "now": "none", "manifest": "[operator]", "live": true, "sessionsEnded": 1})
	}))
	t.Cleanup(ts.Close)
	return ts, func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), got...) }
}

// naut auth revoke --host changes the manifest and the running controller,
// says both, and does not ask for a restart; --oidc edits auth.oidc.users.
// With no project here, --host changes the controller only, and without
// --host the box form names it.
func TestAuthGrantAppliesLive(t *testing.T) {
	t.Setenv("NAUTILUS_TOKEN", "pat-secret")
	ts, sent := liveController(t)
	dir := authProject(t, grantManifest)
	var errb strings.Builder
	code := authMain([]string{"revoke", "akhan", "engineer", "--project", dir, "--host", ts.URL}, io.Discard, &errb, func(string) string { return "" })
	out := errb.String()
	if code != 0 || !strings.Contains(out, "removed akhan from auth.users") || !strings.Contains(out, "user:akhan = none (was [operator]), applied now; 1 session(s) ended") || strings.Contains(out, "restart") {
		t.Errorf("revoke --host: %d\n%s", code, out)
	}
	if s := sent(); len(s) != 1 || !strings.HasPrefix(s[0], "POST /api/auth/revoke Bearer pat-secret") || !strings.Contains(s[0], `"role":"engineer"`) {
		t.Errorf("sent: %v", s)
	}
	if policyOf(t, dir).HasUser("akhan") {
		t.Error("the manifest still grants akhan")
	}

	// without --host: the manifest only, and the restart named
	errb.Reset()
	code = authMain([]string{"grant", "ghost", "viewer", "--project", dir}, io.Discard, &errb, func(string) string { return "" })
	if code != 0 || !strings.Contains(errb.String(), restartNote) || !strings.Contains(errb.String(), "--host <controller>") {
		t.Errorf("grant without --host: %d\n%s", code, errb.String())
	}

	// an OIDC name: auth.oidc.users
	odir := authProject(t, strings.Replace(grantManifest, "  # session: 12h\n", "  oidc:\n    issuer: https://login.example\n    client-id: naut\n    users:\n      pat@corp.example: [operator]\n", 1))
	errb.Reset()
	code = authMain([]string{"grant", "--oidc", "Lee@Corp.example", "viewer", "--project", odir, "--host", ts.URL}, io.Discard, &errb, func(string) string { return "" })
	if code != 0 || !strings.Contains(errb.String(), "auth.oidc.users.lee@corp.example = [viewer]") {
		t.Errorf("grant --oidc: %d\n%s", code, errb.String())
	}
	if !policyOf(t, odir).HasGrants(auth.OIDC("lee@corp.example", nil)) {
		t.Errorf("the manifest does not grant the OIDC name:\n%s", readManifestText(t, odir))
	}
	if s := sent(); !strings.Contains(s[len(s)-1], `"oidc":true`) {
		t.Errorf("sent: %v", s)
	}

	// nothing to revoke in the manifest (akhan's engineer went above): the
	// controller is still asked
	errb.Reset()
	n := len(sent())
	code = authMain([]string{"revoke", "akhan", "engineer", "--project", dir, "--host", ts.URL}, io.Discard, &errb, func(string) string { return "" })
	if code != 0 || len(sent()) != n+1 || !strings.Contains(errb.String(), "the manifest is unchanged; the controller is asked") {
		t.Errorf("revoke --host with nothing in the manifest: %d %d\n%s", code, len(sent())-n, errb.String())
	}

	// no project here
	errb.Reset()
	empty := t.TempDir()
	code = authMain([]string{"revoke", "akhan", "engineer", "--project", empty, "--host", ts.URL}, io.Discard, &errb, func(string) string { return "" })
	if code != 0 || !strings.Contains(errb.String(), "No nautilus.yaml here: changing the controller only") {
		t.Errorf("no project, --host: %d\n%s", code, errb.String())
	}
	errb.Reset()
	if code := authBoxMain([]string{"grant", "akhan", "viewer"}, io.Discard, &errb); code != 2 || !strings.Contains(errb.String(), "give --host") {
		t.Errorf("on the box without --host: %d %s", code, errb.String())
	}
}
