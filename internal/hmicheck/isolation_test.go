package hmicheck

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A worker that takes over at once and answers every navigation itself.
const answeringWorker = `self.addEventListener('install', () => self.skipWaiting());
self.addEventListener('activate', (e) => e.waitUntil(clients.claim()));
self.addEventListener('fetch', (e) => {
	if (e.request.mode !== 'navigate') return;
	e.respondWith(new Response(FORGED, { headers: { 'content-type': 'text/html' } }));
});`

func isolationServer(t *testing.T, pages map[string]string, forged string) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/sw.js" {
			w.Header().Set("Content-Type", "text/javascript")
			_, _ = w.Write([]byte("const FORGED = `" + forged + "`;\n" + answeringWorker))
			return
		}
		body, ok := pages[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<!doctype html><meta name="viewport" content="width=device-width, initial-scale=1">` + body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func renderIsolated(t *testing.T, srv *httptest.Server, routes ...string) Result {
	path := FindBrowser()
	if path == "" {
		t.Skip("no Chrome, Chromium or Edge on this machine")
	}
	old := Settle
	Settle = time.Second // a worker or a store needs a moment
	t.Cleanup(func() { Settle = old })
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	res, err := Render(ctx, path, srv.URL, pagesAt(routes...), false)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// Nothing one look stores reaches the next one: not the next page's, nor the
// same page's at the other size (#2111).
func TestRenderPagesShareNothing(t *testing.T) {
	const look = `<h1>screen</h1><script>(async () => {
	const kept = [];
	if (localStorage.length) kept.push('localStorage');
	if (document.cookie) kept.push('a cookie');
	if ((await caches.keys()).length) kept.push('a cache');
	if ((await indexedDB.databases()).length) kept.push('a database');
	if ((await navigator.serviceWorker.getRegistrations()).length) kept.push('a service worker');
	if (kept.length) setTimeout(() => { throw new Error('left behind: ' + kept.join(', ')) });
	STORE
})()</script>`
	const store = `localStorage.setItem('k', 'v');
	document.cookie = 'k=v; path=/; max-age=600';
	await caches.open('k');
	indexedDB.open('k');
	await navigator.serviceWorker.register('/sw.js');`
	srv := isolationServer(t, map[string]string{
		"/a": strings.Replace(look, "STORE", store, 1),
		"/b": strings.Replace(look, "STORE", "", 1),
	}, "<h1>screen</h1>")
	for _, f := range renderIsolated(t, srv, "/a", "/b").Findings {
		t.Errorf("unexpected: %s", f)
	}
}

// The reload for the other theme is in the same context as the first load,
// where the page's own worker is registered by then: it must not answer it.
func TestRenderNoServiceWorkerAnswersTheReload(t *testing.T) {
	const theme = `<script>document.documentElement.dataset.theme = localStorage.getItem('theme') || 'dark'</script>`
	srv := isolationServer(t, map[string]string{
		// readable in the dark theme, not in the light one
		"/": theme + `<style>[data-theme=dark] body{background:#0d0d0d;color:#e8e6e1} [data-theme=light] body{background:#f3f2ee;color:#f0efe9}</style><p>Filter F-2 washing</p><script>navigator.serviceWorker.register('/sw.js')</script>`,
	}, `<meta name="viewport" content="width=device-width, initial-scale=1">`+
		strings.ReplaceAll(theme, "</script>", `<\/script>`)+
		`<style>body{background:#000;color:#fff}</style><p>all fine</p>`)
	var said []string
	for _, f := range renderIsolated(t, srv, "/").Findings {
		said = append(said, f.String())
	}
	if all := strings.Join(said, "\n"); !strings.Contains(all, "Filter F-2 washing") {
		t.Errorf("the light theme's text was not looked at (a worker answered the reload): %q", all)
	}
}
