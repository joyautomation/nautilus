// Package hmicheck renders a built operator screen in a headless browser
// and says what is wrong with it that a build can't see: a page that throws
// or comes up blank, a pipe that draws nothing, a drawing that lands far
// outside its own box, a page that scrolls sideways on a phone. `naut
// check` runs it whenever a browser is on the machine; the screen is served
// by naut's own server over a runtime that never scans, so nothing reaches
// a driver and the tags sit at their initial values.
//
// The browser is the one already installed (Chrome, Chromium or Edge),
// driven over the DevTools protocol on a loopback websocket: naut carries
// no browser of its own.
package hmicheck

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// FindBrowser returns a Chrome, Chromium or Edge to render with: the one
// NAUT_BROWSER names, else the first of the usual names on PATH or in the
// usual install places. "" when there is none.
func FindBrowser() string {
	if b := os.Getenv("NAUT_BROWSER"); b != "" {
		if b == "none" {
			return ""
		}
		return b
	}
	for _, n := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "microsoft-edge", "microsoft-edge-stable", "chrome"} {
		if p, err := exec.LookPath(n); err == nil {
			return p
		}
	}
	var places []string
	switch runtime.GOOS {
	case "darwin":
		places = []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
		}
	case "windows":
		for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)", "LocalAppData"} {
			if d := os.Getenv(env); d != "" {
				places = append(places,
					filepath.Join(d, "Google", "Chrome", "Application", "chrome.exe"),
					filepath.Join(d, "Microsoft", "Edge", "Application", "msedge.exe"))
			}
		}
	}
	for _, p := range places {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

// tidyTimeout is how long the browser gets to answer a command that only
// tidies up: one that has stopped answering mustn't hang the check. A var so
// a test can lower it.
var tidyTimeout = 5 * time.Second

// tidy sends a command whose answer changes nothing, and gives up on it
// after tidyTimeout.
func (b *browser) tidy(method string, params any) {
	ctx, cancel := context.WithTimeout(context.Background(), tidyTimeout)
	defer cancel()
	_ = b.call(ctx, "", method, params, nil)
}

// browser is one headless browser and its DevTools connection.
type browser struct {
	cmd     *exec.Cmd
	profile string
	own     string // host:port the page may reach; empty: anything
	ws      *websocket.Conn

	wmu     sync.Mutex
	mu      sync.Mutex
	next    int
	pending map[int]chan message
	events  map[string]func(message) // by session id
	worlds  map[string]int           // by session id: naut's isolated world (world.go)
	closed  chan struct{}
	err     error
}

type message struct {
	ID        int             `json:"id,omitempty"`
	Method    string          `json:"method,omitempty"`
	Params    json.RawMessage `json:"params,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
	Error     *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

var listening = regexp.MustCompile(`DevTools listening on (ws://\S+)`)

// StartTimeoutEnv overrides how long launch waits for the browser to start
// (a Go duration: "3m", "90s"). A loaded CI runner under -race, or a slow
// industrial PC, can take well over 20 s to bring up a fresh profile.
const StartTimeoutEnv = "NAUT_BROWSER_START_TIMEOUT"

// DefaultStartTimeout is launch's wait without StartTimeoutEnv.
const DefaultStartTimeout = 120 * time.Second

// handshakeFloor is the least the DevTools handshake gets, however much of
// the start budget the browser spent printing its DevTools line. A var so a
// test can lower it.
var handshakeFloor = 10 * time.Second

// startTimeout is StartTimeoutEnv's duration, or DefaultStartTimeout.
func startTimeout() (time.Duration, error) {
	return durationEnv(StartTimeoutEnv, DefaultStartTimeout)
}

// durationEnv is the positive duration env names, or def when it is unset.
func durationEnv(env string, def time.Duration) (time.Duration, error) {
	v := os.Getenv(env)
	if v == "" {
		return def, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("%s=%q is not a duration such as 3m or 90s", env, v)
	}
	return d, nil
}

// RenderTimeoutEnv overrides how long the whole render of one project's
// screens gets (a Go duration: "10m", "90s").
const RenderTimeoutEnv = "NAUT_RENDER_TIMEOUT"

// DefaultRenderTimeout is that without RenderTimeoutEnv.
const DefaultRenderTimeout = 3 * time.Minute

// RenderTimeout is RenderTimeoutEnv's duration, or DefaultRenderTimeout.
func RenderTimeout() (time.Duration, error) {
	return durationEnv(RenderTimeoutEnv, DefaultRenderTimeout)
}

// browserArgs is the headless browser's command line. The render runs without
// a GPU (--disable-gpu), so a 3D screen's WebGL context comes from SwiftShader,
// the software renderer. Chrome 159 no longer falls back to it on its own:
// without --enable-unsafe-swiftshader every page that makes a THREE.WebGLRenderer
// throws "Error creating WebGL context" (CI's runner image moved from Chrome
// 158 to 159 on 2026-12-14 and every 3D example failed on it). The flag is
// harmless to an older Chrome, which ignores what it does not know.
//
// own is the host:port of the server the render loads (empty: no limit on the
// network). With it set the browser gets no way out but that server: every
// request to another host is refused (see netguard.go for the page-level
// block; these flags are the backstop for what it cannot see, a WebSocket,
// a worker, the browser's own requests). Chrome sends loopback straight past
// a proxy unless told not to, and WebRTC sends its UDP (STUN, ICE) round the proxy,
// so the policy flag (this Chrome honours --webrtc-ip-handling-policy, not
// only the --force- spelling; both are given) keeps it to proxied traffic,
// which is none, so "<-loopback>" takes that default away and
// only the check server is let through; every other name fails to resolve.
func browserArgs(profile, own string) []string {
	args := []string{
		"--headless=new", "--remote-debugging-port=0", "--remote-debugging-address=127.0.0.1",
		"--user-data-dir=" + profile, "--no-first-run", "--no-default-browser-check",
		"--disable-gpu", "--enable-unsafe-swiftshader", "--disable-extensions", "--disable-sync", "--hide-scrollbars",
		"--mute-audio", "--disable-background-networking", "--password-store=basic",
		"--use-mock-keychain",
		// the browser's own traffic: component and extension updates, Safe
		// Browsing lists, metrics and crash reports, hint and translate
		// fetches, link pings. None of it is the page's.
		"--disable-component-update", "--disable-domain-reliability", "--disable-client-side-phishing-detection",
		"--disable-default-apps", "--metrics-recording-only", "--no-pings", "--safebrowsing-disable-auto-update",
		"--disable-breakpad", "--disable-component-extensions-with-background-pages",
		"--disable-features=OptimizationHints,MediaRouter,Translate,AutofillServerCommunication,CertificateTransparencyComponentUpdater,OptimizationGuideModelDownloading",
	}
	if own != "" {
		host, _, _ := net.SplitHostPort(own)
		rules := "MAP * ~NOTFOUND, EXCLUDE localhost"
		if host != "" && host != "localhost" {
			rules += ", EXCLUDE " + host
		}
		args = append(args, "--proxy-server=127.0.0.1:9", "--force-webrtc-ip-handling-policy=disable_non_proxied_udp", "--webrtc-ip-handling-policy=disable_non_proxied_udp", "--proxy-bypass-list=<-loopback>;"+own, "--host-resolver-rules="+rules)
	}
	return append(args, "about:blank")
}

func launch(ctx context.Context, path, own string) (*browser, error) {
	wait, err := startTimeout()
	if err != nil {
		return nil, err
	}
	profile, err := os.MkdirTemp("", "naut-render-")
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(path, browserArgs(profile, own)...)
	detach(cmd)
	stderr, err := cmd.StderrPipe()
	if err != nil {
		os.RemoveAll(profile)
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		os.RemoveAll(profile)
		return nil, err
	}
	b := &browser{own: own, cmd: cmd, profile: profile, pending: map[int]chan message{}, events: map[string]func(message){}, closed: make(chan struct{})}
	found := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(stderr)
		for sc.Scan() {
			if m := listening.FindStringSubmatch(sc.Text()); m != nil {
				select {
				case found <- m[1]:
				default:
				}
			}
		}
		close(found)
	}()
	// One budget for the whole start: the browser's DevTools line, then
	// its websocket handshake, which a loaded machine can be just as slow
	// to answer (#964: 47 s to the line, then the old fixed 10 s handshake
	// ran out). Never less than handshakeFloor for the handshake.
	deadline := time.Now().Add(wait)
	tooSlow := func(what string, in time.Duration) error {
		return fmt.Errorf("the browser didn't %s in %s (set %s, e.g. %s=5m, to wait longer)", what, in.Round(time.Second), StartTimeoutEnv, StartTimeoutEnv)
	}
	var url string
	select {
	case u, ok := <-found:
		if !ok {
			b.close()
			return nil, errors.New("the browser exited before it was ready")
		}
		url = u
	case <-time.After(wait):
		b.close()
		return nil, tooSlow("start", wait)
	case <-ctx.Done():
		b.close()
		return nil, ctx.Err()
	}
	handshake := max(time.Until(deadline), handshakeFloor)
	d := websocket.Dialer{HandshakeTimeout: handshake}
	ws, _, err := d.DialContext(ctx, url, nil)
	if err != nil {
		b.close()
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() && ctx.Err() == nil {
			return nil, fmt.Errorf("%w: %v", tooSlow("answer on DevTools", handshake), err)
		}
		return nil, err
	}
	ws.SetReadLimit(64 << 20)
	b.ws = ws
	go b.read()
	return b, nil
}

func (b *browser) read() {
	defer close(b.closed)
	for {
		_, data, err := b.ws.ReadMessage()
		if err != nil {
			b.mu.Lock()
			b.err = err
			for id, ch := range b.pending {
				close(ch)
				delete(b.pending, id)
			}
			b.mu.Unlock()
			return
		}
		var m message
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		b.mu.Lock()
		if m.ID != 0 {
			if ch, ok := b.pending[m.ID]; ok {
				delete(b.pending, m.ID)
				ch <- m
			}
		} else {
			if m.Method == "Runtime.executionContextsCleared" {
				delete(b.worlds, m.SessionID)
			}
			if f := b.events[m.SessionID]; f != nil {
				f(m)
			}
		}
		b.mu.Unlock()
	}
}

// call sends one command (to a page when session is set) and waits for
// its answer.
func (b *browser) call(ctx context.Context, session, method string, params any, out any) error {
	ch := make(chan message, 1)
	b.mu.Lock()
	if b.err != nil {
		b.mu.Unlock()
		return b.err
	}
	b.next++
	id := b.next
	b.pending[id] = ch
	b.mu.Unlock()
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	if params == nil {
		raw = []byte("{}")
	}
	msg, _ := json.Marshal(message{ID: id, Method: method, Params: raw, SessionID: session})
	b.wmu.Lock()
	err = b.ws.WriteMessage(websocket.TextMessage, msg)
	b.wmu.Unlock()
	if err != nil {
		return err
	}
	select {
	case m, ok := <-ch:
		if !ok {
			return fmt.Errorf("%s: the browser went away", method)
		}
		if m.Error != nil {
			return fmt.Errorf("%s: %s", method, m.Error.Message)
		}
		if out != nil {
			return json.Unmarshal(m.Result, out)
		}
		return nil
	case <-ctx.Done():
		b.mu.Lock()
		delete(b.pending, id)
		b.mu.Unlock()
		return ctx.Err()
	}
}

func (b *browser) on(session string, f func(message)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if f == nil {
		delete(b.events, session)
	} else {
		b.events[session] = f
	}
}

func (b *browser) close() {
	if b.ws != nil {
		b.tidy("Browser.close", nil)
		b.ws.Close()
	}
	if b.cmd.Process != nil {
		done := make(chan struct{})
		go func() { _ = b.cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			_ = b.cmd.Process.Kill()
			<-done
		}
	}
	os.RemoveAll(b.profile)
}
