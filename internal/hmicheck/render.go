package hmicheck

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	neturl "net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

//go:embed probe.js
var probeJS string

//go:embed errors.js
var errorsJS string

// errorsBinding is the function errors.js reports through.
const errorsBinding = "__nautThrown"

// Finding is one thing wrong with a rendered page.
type Finding struct {
	Page    string // route, "/" or "/pumps"
	View    string // "desktop" or "phone"
	Error   bool   // an error (else a warning)
	Failed  bool   // the page failed the browser twice (hmi/render-failed), not a finding about its content
	Blocked bool   // the page asked for another origin and was refused (hmi/render-blocked, a warning)
	NoLoad  bool   // the page never finished loading (an hmi/render-error; the outcome is PageFailed, or Incomplete if the budget ended)
	Wrong   bool   // the address opened no page, or another page (an hmi/render-error; the outcome is PageFailed)
	NoWebGL bool   // no WebGL context for a 3D view: the machine, not the page (hmi/no-webgl)
	Text    string
	// DeadOption: a style option that changes nothing (style/dead-option).
	DeadOption bool
	// Rule is which warning about the screen's look this is (rules.go);
	// "" for every error, and for Blocked and DeadOption.
	Rule string
}

// Page is a page to open: its route id, which names it in what is said, and
// the path that opens it. They differ for a folder name the address has to
// encode, and for one in a (group).
type Page struct {
	ID   string // "/pump station", "/(ops)/pumps"
	Path string // "/pump%20station", "/pumps"
	// Route is the route id Path must open. Empty: ID, as for every folder.
	// Set it only for an address of a route with a parameter ("/assets/T1",
	// of "/assets/[id]"). It is given, never worked out from Path: "/[id]"
	// fits "/pump station" too, and there it is the wrong page.
	Route string
	// Built: naut built the screen, so its router starts at every address
	// that opens it. An address where it never did opened something else (a
	// page naut's server answers itself, a static file): the wrong page.
	Built bool
}

func (f Finding) String() string {
	return fmt.Sprintf("screen %s (%s): %s", f.Page, f.View, f.Text)
}

// A view is a window size the screen is looked at in.
type view struct {
	name          string
	width, height int
	mobile        bool
}

var views = []view{
	{"desktop", 1920, 1080, false},
	{"phone", 390, 844, true},
}

// Settle is how long a page gets after it loads, for its first frame of
// tags, its fonts and its layout, before it is looked at.
var Settle = 1500 * time.Millisecond

// LoadTimeout is how long one look at one page gets, besides the settles.
var LoadTimeout = 45 * time.Second

// Outcome is how far Render got.
type Outcome int

const (
	// Done: every page was loaded at both sizes and nothing failed.
	Done Outcome = iota
	// Incomplete: the browser worked, but some page was not loaded (a route
	// with a parameter, or the budget ran out); Result.Skipped says which.
	Incomplete
	// MachineFailed: the browser would not start, or fails even on a blank
	// page: the machine's trouble (a small /dev/shm, a slow disk), not the
	// project's. Nothing is said against the project.
	MachineFailed
	// PageFailed: the browser works on a blank page but a page of the
	// project fails twice (it hangs or crashes the browser), never finishes
	// loading, or is not what its address opens. The findings name it
	// (Finding.Failed, NoLoad, Wrong).
	PageFailed
)

// Skip reasons: stable words a caller can accept one by one.
const (
	SkipBudget         = "budget"          // the time for the whole render ran out before this page
	SkipRouteParameter = "route-parameter" // a route with a parameter: no one URL to open
)

// Skip is a page that was not loaded, and why.
type Skip struct {
	Page   string
	Reason string
}

// Result is what Render found: the findings, how far it got, and the pages
// it did not load.
type Result struct {
	Findings []Finding
	Outcome  Outcome
	Skipped  []Skip
	// Opened counts the pages that loaded at both sizes and were what their
	// address opens. A page that throws counts; one that was skipped, never
	// finished loading, failed the browser or opened something else does not.
	Opened int
}

// looker is the browser as render uses it: look at a page, shut down.
type looker interface {
	look(ctx context.Context, url string, pg Page, v view) ([]Finding, error)
	close()
}

// Render opens each page of the screen served at base (http://127.0.0.1:port)
// in the browser at path, at desktop and phone size, and says what is
// wrong with it. An error return is the browser itself failing (it
// wouldn't start, or fails on a blank page too); what's wrong with the
// screen is in the findings. A page that fails the browser (a hang or a
// crash, before or after the page answered the probe) is looked at once
// more in a fresh browser after a blank-page control: failing again is a
// Failed finding and outcome PageFailed. Only Done says every page was loaded.
//
// Unless external, a page reaches nothing but base's own origin: a request to
// any other host is refused and said (Finding.Blocked), and the browser's own
// background traffic is off.
//
// Each look (a page at one size) has a browser context of its own and no
// service worker answers its requests, so nothing a page stores or registers
// changes what is seen of another (#2111).
func Render(ctx context.Context, path, base string, pages []Page, external bool) (Result, error) {
	own := ""
	if !external {
		if u, err := neturl.Parse(base); err == nil {
			own = u.Host
		}
	}
	return renderWith(ctx, func() (looker, error) { return launch(ctx, path, own) }, base, pages)
}

func renderWith(ctx context.Context, open func() (looker, error), base string, pages []Page) (Result, error) {
	var res Result
	// budgetOut gives up on the pages from i on: the time ran out.
	budgetOut := func(i int) (Result, error) {
		for _, pg := range pages[i:] {
			p := pg.ID
			if strings.Contains(p, "[") {
				res.Skipped = append(res.Skipped, Skip{p, SkipRouteParameter})
				continue
			}
			res.Skipped = append(res.Skipped, Skip{p, SkipBudget})
		}
		if res.Outcome == Done {
			res.Outcome = Incomplete
		}
		return res, nil
	}
	b, err := open()
	if err != nil {
		if ctx.Err() != nil {
			res.Outcome = Done
			return budgetOut(0)
		}
		res.Outcome = MachineFailed
		return res, err
	}
	defer func() { b.close() }()
	for i, pg := range pages {
		p := pg.ID
		if strings.Contains(p, "[") {
			res.Skipped = append(res.Skipped, Skip{p, SkipRouteParameter})
			if res.Outcome == Done {
				res.Outcome = Incomplete
			}
			continue
		}
		if ctx.Err() != nil {
			return budgetOut(i)
		}
		// the same finding at both sizes is said once, for both
		at := map[string]int{}
		opened := true
		for _, v := range views {
			fs, err := b.look(ctx, base+pg.Path, pg, v)
			if err != nil {
				if ctx.Err() != nil {
					return budgetOut(i)
				}
				// Past launch the page, or the machine, failed the browser.
				// A fresh browser on a blank page tells which.
				b.close()
				b = &closedLooker{}
				nb, oerr := open()
				if oerr != nil {
					if ctx.Err() != nil {
						return budgetOut(i)
					}
					res.Outcome = MachineFailed
					return res, oerr
				}
				b = nb
				if _, cerr := b.look(ctx, "about:blank", Page{ID: "(blank)"}, v); cerr != nil {
					if ctx.Err() != nil {
						return budgetOut(i)
					}
					res.Outcome = MachineFailed
					return res, fmt.Errorf("the browser fails on a blank page too: %w", cerr)
				}
				if fs, err = b.look(ctx, base+pg.Path, pg, v); err != nil {
					if ctx.Err() != nil {
						return budgetOut(i)
					}
					res.Outcome = PageFailed
					res.Findings = append(res.Findings, Finding{Page: p, View: v.name, Error: true, Failed: true,
						Text: fmt.Sprintf("the page fails the browser twice (a hang or a crash; a blank page loads fine): %v", err)})
					opened = false
					break
				}
			}
			for _, f := range fs {
				if f.NoLoad || f.Wrong {
					opened = false
				}
				if f.NoLoad {
					if ctx.Err() != nil {
						return budgetOut(i) // the time ended during the load: not the page's doing
					}
					if res.Outcome != MachineFailed {
						res.Outcome = PageFailed
					}
				}
				if f.Wrong && res.Outcome != MachineFailed {
					res.Outcome = PageFailed
				}
				if j, ok := at[f.Text]; ok {
					res.Findings[j].View += " and " + f.View
					continue
				}
				at[f.Text] = len(res.Findings)
				res.Findings = append(res.Findings, f)
			}
		}
		if opened {
			res.Opened++
		}
	}
	return res, nil
}

// closedLooker stands in while a browser is being replaced.
type closedLooker struct{}

func (*closedLooker) look(context.Context, string, Page, view) ([]Finding, error) {
	return nil, errors.New("browser closed")
}
func (*closedLooker) close() {}

// pageNotData says, after a throw that is JSON.parse meeting HTML, which of
// the page's requests were answered with a page. After any other throw, or
// with no such request, it says nothing.
func pageNotData(thrown string, paged []string) string {
	if len(paged) == 0 || !strings.Contains(thrown, "Unexpected token '<'") || !strings.Contains(thrown, "is not valid JSON") {
		return ""
	}
	paths := slices.Sorted(slices.Values(paged))
	more := ""
	if n := len(paths) - 3; n > 0 {
		paths, more = paths[:3], fmt.Sprintf(" and %d more", n)
	}
	return fmt.Sprintf(" (the page asked for %s%s and got a page, not data: is the address right, and the file there?)", strings.Join(paths, ", "), more)
}

type remoteObject struct {
	Type        string          `json:"type"`
	Subtype     string          `json:"subtype"`
	Description string          `json:"description"`
	Value       json.RawMessage `json:"value"`
}

type probeResult struct {
	Blank bool `json:"blank"`
	Dead  []struct {
		Component string `json:"component"`
		ID        string `json:"id"`
		Name      string `json:"name"`
	} `json:"dead"`
	Pipes []struct {
		ID   string   `json:"id"`
		Ends []string `json:"ends"`
	} `json:"pipes"`
	Unrouted []string `json:"unrouted"`
	Crossed  []struct {
		ID string `json:"id"`
		N  int    `json:"n"`
	} `json:"crossed"`
	Outside []struct {
		Count int      `json:"count"`
		Names []string `json:"names"`
		More  int      `json:"more"`
		Past  int      `json:"past"`
		Size  int      `json:"size"`
		// Port: one of the shapes is a pipe that ends far off at a port.
		Port bool `json:"port"`
		// Other: one of them is anything else.
		Other bool `json:"other"`
	} `json:"outside"`
	Mimics []struct {
		Canvas  [2]int  `json:"canvas"`
		Scale   float64 `json:"scale"`
		Below   int     `json:"below"`
		Room    [2]int  `json:"room"`
		Scrolls bool    `json:"scrolls"`
	} `json:"mimics"`
	Drawings []struct {
		Size    [2]int  `json:"size"`
		ViewBox *[2]int `json:"viewBox"`
		Below   int     `json:"below"`
	} `json:"drawings"`
	Fold *struct {
		Count int      `json:"count"`
		Below int      `json:"below"`
		Names []string `json:"names"`
	} `json:"fold"`
	Through []struct {
		Text string `json:"text"`
		Pipe string `json:"pipe"`
	} `json:"through"`
	Sideways int  `json:"sideways"`
	NoWebGL  bool `json:"noWebGL"` // the 3D kit drew its placeholder
	Width    int  `json:"width"`
	Router   *struct {
		Entered *string `json:"entered"` // the route id the address opened; nil: none
		Status  int     `json:"status"`
	} `json:"router"` // nil: not naut's router
}

// routerJS reads the page naut's own router says the address opened (null:
// not naut's router; entered null: no page has the address).
const routerJS = `(() => {
	const r = globalThis.__nautRouter;
	return r && r.entered !== undefined ? { entered: r.entered, status: r.status } : null;
})()`

// webglRefused is in what three throws when it gets no context, both ways it
// says it.
const webglRefused = "Error creating WebGL context"

// SmallScale is the scale under which a drawing fitted to a desktop window
// reads too small: the kit's 14 px text at 0.75 is 10.5 px.
const SmallScale = 0.75

func (b *browser) look(ctx context.Context, url string, pg Page, v view) ([]Finding, error) {
	page := pg.ID
	ctx, cancel := context.WithTimeout(ctx, LoadTimeout+2*Settle) // a load, and a reload in the other theme
	defer cancel()
	// Each look has a browser context of its own: nothing one stores (service
	// workers, caches, storage, cookies) or leaves running reaches the next
	// (#2111). Disposing it closes its page and any the page opened.
	var bc struct {
		BrowserContextID string `json:"browserContextId"`
	}
	if err := b.call(ctx, "", "Target.createBrowserContext", nil, &bc); err != nil {
		return nil, err
	}
	defer b.tidy("Target.disposeBrowserContext", map[string]any{"browserContextId": bc.BrowserContextID})
	var target struct {
		TargetID string `json:"targetId"`
	}
	if err := b.call(ctx, "", "Target.createTarget", map[string]any{"url": "about:blank", "browserContextId": bc.BrowserContextID}, &target); err != nil {
		return nil, err
	}
	var att struct {
		SessionID string `json:"sessionId"`
	}
	if err := b.call(ctx, "", "Target.attachToTarget", map[string]any{"targetId": target.TargetID, "flatten": true}, &att); err != nil {
		return nil, err
	}
	s := att.SessionID

	var mu sync.Mutex
	var thrown []string
	var blocked []string // hosts the page asked for and was refused, once each
	var paged []string   // paths the page fetched and got a page (HTML) for
	refuse := func(raw string) {
		host := refusedName(raw)
		mu.Lock()
		defer mu.Unlock()
		for _, h := range blocked {
			if h == host {
				return
			}
		}
		blocked = append(blocked, host)
	}
	loaded := make(chan struct{}, 1)
	add := func(text string) {
		mu.Lock()
		defer mu.Unlock()
		for _, t := range thrown {
			if t == text {
				return
			}
		}
		thrown = append(thrown, text)
	}
	b.on(s, func(m message) {
		switch m.Method {
		case "Page.loadEventFired":
			select {
			case loaded <- struct{}{}:
			default:
			}
		case "Fetch.requestPaused":
			// Called with the browser's lock held: answer from another goroutine.
			var p struct {
				RequestID string `json:"requestId"`
				Request   struct {
					URL string `json:"url"`
				} `json:"request"`
			}
			if json.Unmarshal(m.Params, &p) != nil {
				return
			}
			method, args := "Fetch.continueRequest", map[string]any{"requestId": p.RequestID}
			if !ownOrigin(b.own, p.Request.URL) {
				refuse(p.Request.URL)
				method, args = "Fetch.failRequest", map[string]any{"requestId": p.RequestID, "errorReason": "BlockedByClient"}
			}
			go b.call(context.Background(), s, method, args, nil)
		case "Page.windowOpen":
			// A window the page asks to open. The browser's flags hold in any
			// window, so nothing gets out; this says what was tried.
			var p struct {
				URL string `json:"url"`
			}
			if json.Unmarshal(m.Params, &p) == nil && b.own != "" && !ownOrigin(b.own, p.URL) {
				refuse(p.URL)
			}
		case "Network.webSocketCreated":
			// Fetch does not see a WebSocket; the browser's flags refuse it,
			// and this says so.
			var p struct {
				URL string `json:"url"`
			}
			if json.Unmarshal(m.Params, &p) == nil && b.own != "" && !ownOrigin(b.own, p.URL) {
				refuse(p.URL)
			}
		case "Network.responseReceived":
			// A server with a fallback answers an address it lacks with the
			// app's page, and the parse error that follows names no address.
			var p struct {
				Type     string `json:"type"`
				Response struct {
					URL      string `json:"url"`
					MimeType string `json:"mimeType"`
				} `json:"response"`
			}
			if json.Unmarshal(m.Params, &p) != nil || (p.Type != "Fetch" && p.Type != "XHR") || p.Response.MimeType != "text/html" {
				return
			}
			if u, err := neturl.Parse(p.Response.URL); err == nil {
				mu.Lock()
				defer mu.Unlock()
				if !slices.Contains(paged, u.Path) {
					paged = append(paged, u.Path)
				}
			}
		case "Runtime.exceptionThrown":
			var p struct {
				Details struct {
					Text      string        `json:"text"`
					Exception *remoteObject `json:"exception"`
				} `json:"exceptionDetails"`
			}
			if json.Unmarshal(m.Params, &p) == nil {
				t := p.Details.Text
				if e := p.Details.Exception; e != nil && e.Description != "" {
					t = e.Description
				}
				add(firstLine(t))
			}
		case "Runtime.bindingCalled":
			// an error the page hid from the browser (errors.js)
			var p struct {
				Name    string `json:"name"`
				Payload string `json:"payload"`
			}
			if json.Unmarshal(m.Params, &p) == nil && p.Name == errorsBinding {
				add(firstLine(p.Payload))
			}
		case "Runtime.consoleAPICalled":
			// an Error logged (the router logs what a page threw while
			// loading, then shows its error page) is the page failing
			var p struct {
				Type string         `json:"type"`
				Args []remoteObject `json:"args"`
			}
			if json.Unmarshal(m.Params, &p) == nil && p.Type == "error" {
				for _, a := range p.Args {
					if a.Subtype == "error" {
						add(firstLine(a.Description))
						break
					}
				}
			}
		}
	})
	defer b.on(s, nil)

	type cmd struct {
		method string
		params any
	}
	// No service worker answers anything the page asks for: a worker it
	// registers would otherwise answer its own reload for the other theme.
	setup := []cmd{{"Page.enable", nil}, {"Runtime.enable", nil}, {"Network.enable", nil}, {"Network.setBypassServiceWorker", map[string]any{"bypass": true}},
		{"Runtime.addBinding", map[string]any{"name": errorsBinding}}, {"Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": errorsJS}}}
	if b.own != "" {
		setup = append(setup, cmd{"Fetch.enable", map[string]any{"patterns": []map[string]string{{"urlPattern": "*"}}}})
	}
	setup = append(setup,
		cmd{"Emulation.setDeviceMetricsOverride", map[string]any{"width": v.width, "height": v.height, "deviceScaleFactor": 1, "mobile": v.mobile}},
		cmd{"Page.navigate", map[string]any{"url": url}})
	for _, c := range setup {
		if err := b.call(ctx, s, c.method, c.params, nil); err != nil {
			return nil, err
		}
	}
	select {
	case <-loaded:
	case <-ctx.Done():
		return []Finding{{Page: page, View: v.name, Error: true, NoLoad: true, Text: fmt.Sprintf("the page didn't finish loading in %s", (LoadTimeout + 2*Settle).Round(time.Second))}}, nil
	}

	var res struct {
		Result           remoteObject `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	expr := strings.NewReplacer("SETTLE_MS", fmt.Sprint(Settle.Milliseconds()), "DEVICE_WIDTH", fmt.Sprint(v.width)).Replace(probeJS)
	world, err := b.worldOf(ctx, s)
	if err != nil {
		return nil, err
	}
	if err := b.call(ctx, s, "Runtime.evaluate", map[string]any{"expression": expr, "contextId": world, "awaitPromise": true, "returnByValue": true}, &res); err != nil {
		return nil, err
	}
	if res.ExceptionDetails != nil {
		return nil, fmt.Errorf("naut's page probe failed: %s", res.ExceptionDetails.Text)
	}
	var pr probeResult
	if err := json.Unmarshal(res.Result.Value, &pr); err != nil {
		return nil, fmt.Errorf("naut's page probe: %v", err)
	}
	// What naut's router says is a global of the page's own, so it is read
	// there, and only now: the page had SETTLE to go on to another address.
	var said struct {
		Result           remoteObject `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	if err := b.call(ctx, s, "Runtime.evaluate", map[string]any{"expression": routerJS, "returnByValue": true}, &said); err != nil {
		return nil, err
	}
	if said.ExceptionDetails != nil {
		return nil, fmt.Errorf("naut's page probe failed: %s", said.ExceptionDetails.Text)
	}
	if err := json.Unmarshal(said.Result.Value, &pr.Router); err != nil {
		return nil, fmt.Errorf("naut's page probe: %v", err)
	}

	var out []Finding
	fail := func(format string, a ...any) {
		out = append(out, Finding{Page: page, View: v.name, Error: true, Text: fmt.Sprintf(format, a...)})
	}
	warn := func(rule, format string, a ...any) {
		out = append(out, Finding{Page: page, View: v.name, Rule: rule, Text: fmt.Sprintf(format, a...)})
	}
	mu.Lock()
	saidNoWebGL := false
	noWebGL := func(what string) {
		saidNoWebGL = true
		out = append(out, Finding{Page: page, View: v.name, Error: true, NoWebGL: true, Text: "the browser naut renders with gave no WebGL context, which is this machine's doing (no GPU or software GL it can use): " + what})
	}
	// Said here, with the other throws: a page that is the wrong one for
	// want of a router sends its reader to "the errors above".
	for _, t := range thrown {
		if !strings.Contains(t, webglRefused) {
			fail("throws: %s%s", t, pageNotData(t, paged))
		} else if !saidNoWebGL {
			noWebGL("the page throws: " + t)
		}
	}
	for i, h := range blocked {
		if i == maxBlockedHosts {
			out = append(out, Finding{Page: page, View: v.name, Blocked: true, Text: fmt.Sprintf("and %d more hosts were refused the same way", len(blocked)-i)})
			break
		}
		out = append(out, Finding{Page: page, View: v.name, Blocked: true, Text: fmt.Sprintf("the page asked for host %q and was refused: the render lets a page reach only its own origin (naut check --render-external lifts that)", h)})
	}
	mu.Unlock()
	if w := wrongPage(pr, pg); w != "" {
		out = append(out, Finding{Page: page, View: v.name, Error: true, Wrong: true, Text: w})
		if pr.Router == nil {
			// Not the screens at all (naut's own sign-in or dashboard, a
			// file): nothing seen there is the page's to fix.
			return out, nil
		}
	}
	if pr.NoWebGL && !saidNoWebGL {
		noWebGL("the 3D view was not drawn")
	}
	for _, d := range pr.Dead {
		out = append(out, Finding{Page: page, View: v.name, DeadOption: true, Text: fmt.Sprintf(
			"option %q (%s) of %s changes nothing: every end of it draws the same in every example state; wire it to the drawing or take it out of %s.component.json",
			d.Name, d.ID, d.Component, d.Component)})
	}
	if pr.Blank {
		fail("the page is blank: no text, drawing or control shows")
	}
	// Pipes and drawings look the same at any size: say them once.
	if v.name == views[0].name {
		const name = 5 // pipes named one by one; the rest in one line
		for i, p := range pr.Pipes {
			if i == name {
				var rest []string
				for _, q := range pr.Pipes[name:] {
					rest = append(rest, q.ID)
				}
				fail("and %d more pipes draw nothing, the same way: %s", len(rest), strings.Join(rest, ", "))
				break
			}
			if len(p.Ends) > 0 {
				fail("pipe %s draws nothing: %s %s not there when the screen runs (equipment that isn't on the screen, or a port its component doesn't declare)", p.ID, strings.Join(p.Ends, " and "), isAre(len(p.Ends)))
			} else {
				fail("pipe %s draws nothing: its ends and points are all one spot", p.ID)
			}
		}
		if n := len(pr.Unrouted); n > 0 {
			ids := strings.Join(pr.Unrouted[:min(n, 6)], ", ")
			if n > 6 {
				ids += ", …"
			}
			warn(RuleUnroutedPipe, "%d routed %s no clear way round the equipment and labels (%s), so %s drawn straight across: leave a lane for each line (move a piece of equipment or a label out of its way)", n, map[bool]string{true: "pipe has", false: "pipes have"}[n == 1], ids, map[bool]string{true: "it is", false: "they are"}[n == 1])
		}
		if len(pr.Crossed) > 0 {
			c := pr.Crossed[0]
			more := ""
			if n := len(pr.Crossed) - 1; n > 0 {
				var ids []string
				for _, o := range pr.Crossed[1:min(len(pr.Crossed), 6)] {
					ids = append(ids, o.ID)
				}
				if n > 5 {
					ids = append(ids, "…")
				}
				more = fmt.Sprintf(", and %d more pipes pass under 3 or more (%s)", n, strings.Join(ids, ", "))
				if n == 1 {
					more = fmt.Sprintf(", and 1 more passes under 3 or more (%s)", ids[0])
				}
			}
			warn(RuleCrossedPipe, "pipe %s passes under %d other pipes%s: a line that crosses a stack of headers to reach its own can't be traced by eye. Put each header on the side of the equipment its line leaves from, nearest first in the order the drops reach them, so each drop crosses at most two; every drop still runs to its header (an OffPage connector is for a line that goes on to another screen)", c.ID, c.N, more)
		}
		for _, o := range pr.Outside {
			names := strings.Join(o.Names, ", ")
			if o.More > 0 {
				names += fmt.Sprintf(" and %d more", o.More)
			}
			const units = "a coordinate passed as text, \"130\" + 8 = \"1308\", or in the wrong units"
			const port = "a port's x and y are fractions of the box, 0 to 1, not pixels: see its component's .component.json, or the equipment's ports"
			why := units
			switch {
			case o.Port && o.Other:
				why = port + "; for the rest, " + units
			case o.Port:
				why = port
			}
			warn(RuleOutsideDrawing, "%d shape(s) draw far outside their drawing, up to %d px past a %d px drawing: %s (%s)", o.Count, o.Past, o.Size, names, why)
		}
	}
	// How a drawing meets a desktop window: whole, and big enough to read.
	// (A phone shows a drawing however the screen decided to: no rule here.)
	if !v.mobile {
		for _, m := range pr.Mimics {
			pct := int(m.Scale*100 + 0.5)
			switch {
			case m.Scrolls:
			case m.Below > 2:
				warn(RuleDrawingScrolls, "the %d×%d drawing runs %d px past the bottom of a %d×%d window, drawn at %d%% to fill the width: an operator scrolls to see the rest. fit=\"contain\" on <Mimic> shows it whole; a canvas drawn for the room (%d×%d here) shows it whole at full size", m.Canvas[0], m.Canvas[1], m.Below, v.width, v.height, pct, m.Room[0], m.Room[1])
			case m.Scale < SmallScale:
				warn(RuleSmallDrawing, "the %d×%d drawing is drawn at %d%% to fit a %d×%d window, so 14 px text reads as %.0f px: draw the canvas for the room (%d×%d here), or split it into screens", m.Canvas[0], m.Canvas[1], pct, v.width, v.height, 14*m.Scale, m.Room[0], m.Room[1])
			}
		}
	}
	if !v.mobile {
		for _, d := range pr.Drawings {
			vb := ""
			if d.ViewBox != nil {
				vb = fmt.Sprintf(" (viewBox %d×%d)", d.ViewBox[0], d.ViewBox[1])
			}
			warn(RuleDrawingScrolls, "a %d×%d drawing%s runs %d px past the bottom of a %d×%d window: an operator scrolls to see the rest. Size it to the room left in the window (an <svg> with a viewBox keeps its shape at any size: width: 100%%; height: 100%% in a container that has a height), or draw it for the room", d.Size[0], d.Size[1], vb, d.Below, v.width, v.height)
		}
	}
	// A line through a label: the label can't be read, the line can't be
	// traced. (The drawing is the same at any size: said once, at desktop.)
	if !v.mobile && len(pr.Through) > 0 {
		var q []string
		for _, t := range pr.Through[:min(len(pr.Through), 5)] {
			q = append(q, fmt.Sprintf("%q (pipe %s)", t.Text, t.Pipe))
		}
		if n := len(pr.Through) - 5; n > 0 {
			q = append(q, fmt.Sprintf("and %d more", n))
		}
		what := fmt.Sprintf("%d texts on the drawing have a pipe running through them", len(pr.Through))
		if len(pr.Through) == 1 {
			what = "1 text on the drawing has a pipe running through it"
		}
		warn(RulePipeThroughText, "%s: %s. A tag or a reading sits beside its line, never on it: move the text clear of every pipe (to the side of the equipment the pipes don't reach), or route the pipe to a port and around the text", what, strings.Join(q, ", "))
	}
	// What an operator scrolls to reach. A components page is a catalogue,
	// long on purpose.
	if !v.mobile && pr.Fold != nil && page != "/components" {
		where := ""
		if pr.Fold.Below > 0 {
			where = fmt.Sprintf(" (up to %d px past it)", pr.Fold.Below)
		}
		var q []string
		for _, n := range pr.Fold.Names {
			q = append(q, fmt.Sprintf("%q", n))
		}
		warn(RuleBelowFold, "%d controls and texts sit below the bottom of a %d×%d window%s or in a box that scrolls, so an operator scrolls to reach them: %s: fit the screen to the window (the drawing the room it needs, the rest in a panel beside it, groups denser), or move what is seldom used to a page of its own", pr.Fold.Count, v.width, v.height, where, strings.Join(q, ", "))
	}
	// Text a person can read: contrast against what it is drawn on, in each
	// theme the page has, and size. (A phone's text is the screen's own
	// choice of layout: no rule here yet.)
	if !v.mobile {
		reload := func() error {
			if err := b.call(ctx, s, "Page.reload", nil, nil); err != nil {
				return err
			}
			select {
			case <-loaded:
			case <-ctx.Done():
				return ctx.Err()
			}
			select {
			case <-time.After(Settle):
			case <-ctx.Done():
				return ctx.Err()
			}
			return nil
		}
		lines := b.legibility(ctx, s, v, reload)
		if ctx.Err() != nil {
			// the page answered the probe, then stopped answering: that is the
			// page hanging the browser, the same as a hang before the probe
			return nil, fmt.Errorf("the page stopped answering after it loaded: %w", ctx.Err())
		}
		for _, l := range lines {
			warn(l.rule, "%s", l.text)
		}
	}
	if v.mobile && pr.Sideways > 1 {
		warn(RuleSideways, "scrolls sideways on a %d px wide phone: the page is %d px too wide", pr.Width, pr.Sideways)
	}
	return out, nil
}

// wrongPage says what the address opened when that was not the page: then
// what was looked at says nothing about it. "" when it was, or when the
// screen is not naut's build, so there is no router to tell.
func wrongPage(pr probeResult, pg Page) string {
	r, want := pr.Router, pg.Route
	if want == "" {
		want = pg.ID
	}
	switch {
	case r == nil && pg.Built:
		return fmt.Sprintf("its address %s does not open the screens, so the page was not checked and an operator can't open it: either naut's own server or a static file answers that address (rename the page's folder), or the screens' script failed before its router started (see the errors above)", pg.Path)
	case r == nil:
		return ""
	case r.Entered == nil:
		return "its address opens \"Not found\", so the page was not checked and an operator can't open it"
	case *r.Entered != want:
		return fmt.Sprintf("its address opens screen %s instead, so the page was not checked and an operator can't open it (two folders have the same address if they differ only by a (group): rename one)", *r.Entered)
	case r.Status == 404:
		return "it goes on to an address no page has, and shows \"Not found\""
	}
	return ""
}

func isAre(n int) string {
	if n == 1 {
		return "is"
	}
	return "are"
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}

// ownOrigin reports whether raw may be fetched with the page's own origin
// being own (host:port): the same host and port, or a URL that is no
// network request at all (data:, blob:, about:).
func ownOrigin(own, raw string) bool {
	u, err := neturl.Parse(raw)
	if err != nil {
		return false
	}
	switch u.Scheme {
	case "data", "blob", "about":
		return true
	case "http", "https", "ws", "wss":
		return u.Host == own
	}
	return false
}

// maxBlockedHosts is how many refused hosts one page names per view; a page
// that tries hundreds says the rest in one line.
const maxBlockedHosts = 10

// refusedName is how a refused URL is named in a warning: its host (never the
// path or query), or its scheme when it has none (file:, ftp:).
func refusedName(raw string) string {
	u, err := neturl.Parse(raw)
	switch {
	case err != nil:
		return "(an unreadable URL)"
	case u.Host != "":
		return u.Host
	case u.Scheme != "":
		return u.Scheme + ":"
	}
	return "(an unreadable URL)"
}
