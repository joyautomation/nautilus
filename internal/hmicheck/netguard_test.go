package hmicheck

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A page of the render reaches its own origin and nothing else: not a fetch,
// not a WebSocket, to a second listener on another port of the same machine
// (the case a proxy bypass for loopback would let through). The listener
// counts every connection it gets; the render says what it refused.
func TestRenderRefusesAnotherOrigin(t *testing.T) {
	path := FindBrowser()
	if path == "" {
		t.Skip("no Chrome, Chromium or Edge on this machine")
	}
	old := Settle
	Settle = 300 * time.Millisecond
	defer func() { Settle = old }()

	other, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	var conns atomic.Int32
	go func() {
		for {
			c, err := other.Accept()
			if err != nil {
				return
			}
			conns.Add(1)
			c.Close()
		}
	}()
	otherHost := other.Addr().String()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		switch r.URL.Path {
		case "/ok":
			w.Header().Set("Content-Type", "text/plain")
			fmt.Fprint(w, "fine")
		case "/fetch":
			fmt.Fprintf(w, `<meta name="viewport" content="width=device-width, initial-scale=1"><h1>screen</h1><script>fetch("http://%s/data").catch(()=>{}); fetch("/ok").then(r=>{ if(!r.ok) throw new Error("own origin failed") })</script>`, otherHost)
		case "/socket":
			fmt.Fprintf(w, `<meta name="viewport" content="width=device-width, initial-scale=1"><h1>screen</h1><script>try { new WebSocket("ws://%s/live") } catch (e) {}</script>`, otherHost)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := Render(ctx, path, srv.URL, []string{"/fetch", "/socket"}, false)
	if err != nil {
		t.Fatal(err)
	}
	var blocked []string
	for _, f := range res.Findings {
		if f.Blocked {
			if f.Error {
				t.Errorf("a blocked request is a warning: %+v", f)
			}
			blocked = append(blocked, f.String())
		} else {
			t.Errorf("unexpected finding (the page's own fetch must work): %s", f)
		}
	}
	time.Sleep(300 * time.Millisecond)
	if n := conns.Load(); n != 0 {
		t.Errorf("the other listener got %d connection(s) from the page", n)
	}
	for _, page := range []string{"/fetch", "/socket"} {
		found := false
		for _, b := range blocked {
			found = found || strings.Contains(b, "screen "+page) && strings.Contains(b, otherHost) && !strings.Contains(b, "/data") && !strings.Contains(b, "/live")
		}
		if !found {
			t.Errorf("no blocked finding naming %s for %s: %q", otherHost, page, blocked)
		}
	}

	// the same pages with the block lifted do reach it: the count above is real
	conns.Store(0)
	if _, err := Render(ctx, path, srv.URL, []string{"/fetch"}, true); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if conns.Load() == 0 {
		t.Error("with the block lifted the page should reach the other listener (the test's counter sees nothing)")
	}
}
