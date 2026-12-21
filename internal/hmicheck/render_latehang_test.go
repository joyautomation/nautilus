package hmicheck

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A page that answers the probe and then spins the renderer (the look's later
// calls never come back) is a page that hangs the browser, the same as one
// that hangs before the probe: it ends as PageFailed, never as Done.
func TestRenderPageThatHangsAfterTheProbeFails(t *testing.T) {
	path := FindBrowser()
	if path == "" {
		t.Skip("no Chrome, Chromium or Edge on this machine")
	}
	oldS, oldL := Settle, LoadTimeout
	Settle, LoadTimeout = 300*time.Millisecond, 4*time.Second
	defer func() { Settle, LoadTimeout = oldS, oldL }()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<!doctype html><html><head><meta name="viewport" content="width=device-width"></head><body>
<script>
const q = document.querySelectorAll.bind(document);
document.querySelectorAll = (s) => { if (s === '[data-crossed]') setTimeout(() => { for(;;){} }, 0); return q(s); };
</script><h1>hello operator</h1><p>all fine here</p></body></html>`))
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := Render(ctx, path, srv.URL, []string{"/"}, false)
	if err != nil || res.Outcome != PageFailed || len(res.Findings) == 0 || !res.Findings[0].Failed {
		t.Errorf("outcome %v err %v findings %+v, want PageFailed with a Failed finding", res.Outcome, err, res.Findings)
	}
}
