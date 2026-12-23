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

	// a UDP listener a page's WebRTC would send STUN to
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	var packets atomic.Int32
	go func() {
		buf := make([]byte, 2048)
		for {
			if _, _, err := pc.ReadFrom(buf); err != nil {
				return
			}
			packets.Add(1)
		}
	}()
	stun := pc.LocalAddr().String()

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
		case "/rtc":
			fmt.Fprintf(w, `<meta name="viewport" content="width=device-width, initial-scale=1"><h1>screen</h1><script>const pc = new RTCPeerConnection({iceServers:[{urls:"stun:%s"}]}); pc.createDataChannel("x"); pc.createOffer().then(o => pc.setLocalDescription(o))</script>`, stun)
		case "/many":
			var b strings.Builder
			b.WriteString(`<meta name="viewport" content="width=device-width, initial-scale=1"><h1>screen</h1><script>`)
			for i := 0; i < 14; i++ {
				fmt.Fprintf(&b, `fetch("http://h%d.invalid/x").catch(()=>{});`, i)
			}
			b.WriteString(`</script>`)
			w.Write([]byte(b.String()))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := Render(ctx, path, srv.URL, pagesAt("/fetch", "/socket", "/rtc"), false)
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
	time.Sleep(time.Second) // ICE gathering sends its STUN requests within moments
	if n := packets.Load(); n != 0 {
		t.Errorf("the page's WebRTC sent %d UDP packet(s) to another port", n)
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
	lifted, err := Render(ctx, path, srv.URL, pagesAt("/fetch", "/socket", "/rtc"), true)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range lifted.Findings {
		if f.Blocked {
			t.Errorf("with the block lifted nothing is said to be refused: %s", f)
		}
	}
	time.Sleep(time.Second)
	if conns.Load() == 0 {
		t.Error("with the block lifted the page should reach the other listener (the test's counter sees nothing)")
	}
	if packets.Load() == 0 {
		t.Error("with the block lifted the page's WebRTC should send STUN (the test's UDP counter sees nothing)")
	}

	// a page that asks for many hosts is capped: 10 named, the rest in one line
	res, err = Render(ctx, path, srv.URL, pagesAt("/many"), false)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, f := range res.Findings {
		if f.Blocked && f.View == "desktop" || f.Blocked && strings.Contains(f.View, "desktop") {
			lines = append(lines, f.Text)
		}
	}
	all := strings.Join(lines, "\n")
	if len(lines) != maxBlockedHosts+1 || !strings.Contains(all, "and 4 more hosts") {
		t.Errorf("want %d named hosts and one \"and 4 more\" line, got %d:\n%s", maxBlockedHosts, len(lines), all)
	}
}
