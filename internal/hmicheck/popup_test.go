package hmicheck

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// popupOrigins serves pages that each open a window one way, and counts what
// reaches the other origin and which of its own addresses were asked for.
func popupOrigins(t *testing.T) (srv *httptest.Server, other string, conns *atomic.Int32, asked func(string) bool) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	conns = &atomic.Int32{}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			conns.Add(1)
			c.Close()
		}
	}()
	other = l.Addr().String()
	// each opens a window that asks the other origin, one way each
	opens := map[string]string{
		"/direct": `window.open('http://OTHER/direct')`,
		"/link":   `const a = document.createElement('a'); a.href = 'http://OTHER/link'; a.target = '_blank'; document.body.append(a); a.click()`,
		"/form":   `const f = document.createElement('form'); f.action = 'http://OTHER/form'; f.target = '_blank'; document.body.append(f); f.submit()`,
		"/socket": `window.open('/popup-socket')`,
		"/own":    `window.open('/popup-fetch', '_blank', 'noopener')`,
		"/nested": `window.open('/popup-nest')`,
	}
	// and one page that does all of it, for a look at what gets out
	var all []string
	for _, script := range opens {
		all = append(all, "{ "+script+" }")
	}
	opens["/all"] = strings.Join(all, "; ")
	pages := map[string]string{
		"/popup-fetch":  `<script>fetch('http://OTHER/data').catch(()=>{})</script>`,
		"/popup-nest":   `<script>window.open('/popup-fetch?nested')</script>`,
		"/popup-socket": `<script>new WebSocket('ws://OTHER/live')</script>`,
	}
	for route, script := range opens {
		pages[route] = `<h1>screen</h1><script>addEventListener('load', () => { ` + script + ` })</script>`
	}
	var mu sync.Mutex
	seen := map[string]bool{}
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := pages[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		seen[r.URL.RequestURI()] = true
		mu.Unlock()
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<!doctype html><meta name="viewport" content="width=device-width, initial-scale=1"><body>`+strings.ReplaceAll(body, "OTHER", other))
	}))
	t.Cleanup(srv.Close)
	return srv, other, conns, func(uri string) bool { mu.Lock(); defer mu.Unlock(); return seen[uri] }
}

func popupRender(t *testing.T, path, base string, routes []string) Result {
	old := Settle
	Settle = time.Second // a popup needs a moment to open and ask
	t.Cleanup(func() { Settle = old })
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	t.Cleanup(cancel)
	res, err := Render(ctx, path, base, pagesAt(routes...), false)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// An attempt to open a window on another origin is said, like any other
// request there that was refused (#2114).
func TestRenderSaysAPopupToAnotherOrigin(t *testing.T) {
	path := FindBrowser()
	if path == "" {
		t.Skip("no Chrome, Chromium or Edge on this machine")
	}
	srv, other, conns, _ := popupOrigins(t)
	routes := []string{"/direct", "/link", "/form"}
	res := popupRender(t, path, srv.URL, routes)
	for _, route := range routes {
		said := false
		for _, f := range res.Findings {
			said = said || f.Page == route && f.Blocked && !f.Error && strings.Contains(f.Text, other)
		}
		if !said {
			t.Errorf("%s: the attempt was not said as refused: %+v", route, res.Findings)
		}
	}
	if n := conns.Load(); n != 0 {
		t.Errorf("the other origin got %d connection(s)", n)
	}

	// with the block lifted there is nothing refused to say
	lifted, err := Render(context.Background(), path, srv.URL, pagesAt("/direct"), true)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range lifted.Findings {
		if f.Blocked {
			t.Errorf("with the block lifted nothing is said to be refused: %s", f)
		}
	}
}

// Whether a window may open at all is the browser's default, which can
// change. With windows forced open, the block still holds: it is the
// browser's own proxy settings, which cover every window.
func TestRenderBlockHoldsInAWindowThePageOpens(t *testing.T) {
	path := FindBrowser()
	if path == "" || runtime.GOOS == "windows" {
		t.Skip("needs a browser and a shell")
	}
	// NAUT_BROWSER may be a bare name or a path
	real, err := exec.LookPath(path)
	if err != nil {
		t.Fatal(err)
	}
	forced := filepath.Join(t.TempDir(), "popups.sh")
	if err := os.WriteFile(forced, []byte("#!/bin/sh\nexec '"+real+"' --disable-popup-blocking \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	srv, _, conns, asked := popupOrigins(t)
	popupRender(t, forced, srv.URL, []string{"/all"})
	// the windows did open, so the count below means something
	for _, uri := range []string{"/popup-socket", "/popup-fetch", "/popup-nest", "/popup-fetch?nested"} {
		if !asked(uri) {
			t.Errorf("no window opened %s", uri)
		}
	}
	if n := conns.Load(); n != 0 {
		t.Errorf("the other origin got %d connection(s) from a window the page opened", n)
	}
}
