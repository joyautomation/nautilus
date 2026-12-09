package logixd

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// #1795: a download is bound to the logixd the manifest names by its URL,
// so the client must never send a request anywhere else: no proxy from
// the environment, no followed redirect.

// The transport takes no proxy, whatever HTTP_PROXY / HTTPS_PROXY say.
// (Checked on the transport, not through a proxy server: Go reads the
// proxy environment once per process, so a test that sets it is at the
// mercy of whichever test asked first.)
func TestClientUsesNoProxy(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://proxy.invalid:3128")
	t.Setenv("HTTPS_PROXY", "http://proxy.invalid:3128")
	c := New("http://logixd.invalid:8188", "tok")
	tr, ok := c.HTTP.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("logixd client transport is %T, want *http.Transport", c.HTTP.Transport)
	}
	if tr.Proxy != nil {
		req, _ := http.NewRequest(http.MethodGet, "http://logixd.invalid:8188/health", nil)
		u, err := tr.Proxy(req)
		t.Fatalf("logixd client transport has a proxy func (%v, %v); want none, so HTTP_PROXY cannot carry a download past the target.logix.agent check", u, err)
	}
}

// A redirect from the agent is refused, the target never reached, and the
// error says why and what to do.
func TestClientRefusesRedirect(t *testing.T) {
	var reached atomic.Int32
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"data":{},"events":[]}`))
	}))
	defer elsewhere.Close()
	agent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 307 keeps the method and body: a POST download would go on as is.
		http.Redirect(w, r, elsewhere.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer agent.Close()

	c := New(agent.URL, "tok")
	_, err := c.do(context.Background(), http.MethodPost, "/download", map[string]any{"commPath": "x"}, nil)
	if err == nil {
		t.Fatal("a redirected request succeeded; want it refused")
	}
	if n := reached.Load(); n != 0 {
		t.Fatalf("the redirect target was reached %d time(s); want never", n)
	}
	for _, want := range []string{"reached directly", "redirect", "hide where the request goes", "NAUTILUS_LOGIXD_URL"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal %q does not say %q", err, want)
		}
	}
}
