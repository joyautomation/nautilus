package hmicheck

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// fakeBrowsers hands out lookers whose look fails on the URLs failOn says,
// for as many times as that URL has failures left; "about:blank" fails when
// blankFails is set (a machine that fails on everything).
type fakeBrowsers struct {
	failures   map[string]int // url suffix → failures left
	blankFails bool
	opened     int
	launchErr  error
	wrong      map[string]bool // page suffix → the look answers "another page"
	noLoad     map[string]bool // page suffix → the look answers "never finished loading"
}

type fakeLooker struct{ f *fakeBrowsers }

func (f *fakeBrowsers) open() (looker, error) {
	if f.launchErr != nil {
		return nil, f.launchErr
	}
	f.opened++
	return &fakeLooker{f}, nil
}

func (l *fakeLooker) close() {}
func (l *fakeLooker) look(_ context.Context, url string, pg Page, v view) ([]Finding, error) {
	page := pg.ID
	if url == "about:blank" {
		if l.f.blankFails {
			return nil, errors.New("blank failed")
		}
		return nil, nil
	}
	for suffix := range l.f.noLoad {
		if strings.HasSuffix(url, suffix) {
			return []Finding{{Page: page, View: v.name, Error: true, NoLoad: true, Text: "the page didn't finish loading"}}, nil
		}
	}
	for suffix := range l.f.wrong {
		if strings.HasSuffix(url, suffix) {
			return []Finding{{Page: page, View: v.name, Error: true, Wrong: true, Text: "its address opens another page"}}, nil
		}
	}
	for suffix, n := range l.f.failures {
		if strings.HasSuffix(url, suffix) && n != 0 {
			if n > 0 {
				l.f.failures[suffix]--
			}
			return nil, errors.New("context deadline exceeded")
		}
	}
	return nil, nil
}

// pagesAt is pages whose path is their id.
func pagesAt(ids ...string) []Page {
	var ps []Page
	for _, id := range ids {
		ps = append(ps, Page{ID: id, Path: id})
	}
	return ps
}

func TestRenderOutcomes(t *testing.T) {
	ctx := context.Background()
	pages := pagesAt("/ok", "/hang")

	t.Run("done", func(t *testing.T) {
		f := &fakeBrowsers{}
		r, err := renderWith(ctx, f.open, "http://x", pages)
		fs, out := r.Findings, r.Outcome
		if out != Done || err != nil || len(fs) != 0 {
			t.Errorf("out=%v err=%v %+v", out, err, fs)
		}
	})
	t.Run("machine: browser fails on everything, blank page too", func(t *testing.T) {
		f := &fakeBrowsers{failures: map[string]int{"/hang": -1, "/ok": -1}, blankFails: true}
		r, err := renderWith(ctx, f.open, "http://x", pages)
		out := r.Outcome
		if out != MachineFailed || err == nil {
			t.Errorf("out=%v err=%v, want MachineFailed with an error", out, err)
		}
	})
	t.Run("machine: browser will not start", func(t *testing.T) {
		f := &fakeBrowsers{launchErr: errors.New("no chrome")}
		r, err := renderWith(ctx, f.open, "http://x", pages)
		out := r.Outcome
		if out != MachineFailed || err == nil {
			t.Errorf("out=%v err=%v", out, err)
		}
	})
	t.Run("a slow first load that works on the second try is clean", func(t *testing.T) {
		f := &fakeBrowsers{failures: map[string]int{"/hang": 1}}
		r, err := renderWith(ctx, f.open, "http://x", pages)
		fs, out := r.Findings, r.Outcome
		if out != Done || err != nil || len(fs) != 0 || f.opened != 2 {
			t.Errorf("out=%v err=%v opened=%d %+v", out, err, f.opened, fs)
		}
	})
	t.Run("page: the blank page works, the page fails twice", func(t *testing.T) {
		f := &fakeBrowsers{failures: map[string]int{"/hang": -1}}
		r, err := renderWith(ctx, f.open, "http://x", pages)
		fs, out := r.Findings, r.Outcome
		if out != PageFailed || err != nil || len(fs) != 1 || !fs[0].Failed || !fs[0].Error || fs[0].Page != "/hang" {
			t.Errorf("out=%v err=%v %+v", out, err, fs)
		}
	})
	t.Run("the whole budget ran out: incomplete, pages listed, no second browser", func(t *testing.T) {
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		f := &fakeBrowsers{failures: map[string]int{"/ok": -1}}
		r, err := renderWith(cctx, f.open, "http://x", pages)
		out := r.Outcome
		if out != Incomplete || err != nil || f.opened != 1 || len(r.Skipped) != 2 || r.Skipped[0] != (Skip{"/ok", SkipBudget}) {
			t.Errorf("out=%v err=%v opened=%d skipped=%+v", out, err, f.opened, r.Skipped)
		}
	})
	t.Run("a route with a parameter is listed, not done", func(t *testing.T) {
		f := &fakeBrowsers{}
		r, err := renderWith(ctx, f.open, "http://x", pagesAt("/ok", "/a/[id]"))
		if r.Outcome != Incomplete || err != nil || len(r.Skipped) != 1 || r.Skipped[0] != (Skip{"/a/[id]", SkipRouteParameter}) {
			t.Errorf("%+v %v", r, err)
		}
	})
	t.Run("a page failure beats a skipped page", func(t *testing.T) {
		f := &fakeBrowsers{failures: map[string]int{"/hang": -1}}
		r, _ := renderWith(ctx, f.open, "http://x", pagesAt("/hang", "/a/[id]"))
		if r.Outcome != PageFailed || len(r.Skipped) != 1 {
			t.Errorf("%+v", r)
		}
	})
	t.Run("a budget cut still lists the routes with a parameter", func(t *testing.T) {
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		f := &fakeBrowsers{failures: map[string]int{"/1": -1}}
		r, err := renderWith(cctx, f.open, "http://x", pagesAt("/", "/1", "/2", "/[id]"))
		want := []Skip{{"/", SkipBudget}, {"/1", SkipBudget}, {"/2", SkipBudget}, {"/[id]", SkipRouteParameter}}
		if err != nil || r.Outcome != Incomplete || len(r.Skipped) != len(want) {
			t.Fatalf("%+v %v", r, err)
		}
		for i := range want {
			if r.Skipped[i] != want[i] {
				t.Errorf("skipped[%d] = %v, want %v", i, r.Skipped[i], want[i])
			}
		}
	})
	t.Run("a first launch at the deadline: every page has a parameter, all are listed", func(t *testing.T) {
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		f := &fakeBrowsers{launchErr: context.Canceled}
		r, err := renderWith(cctx, f.open, "http://x", pagesAt("/[a]", "/b/[c]"))
		if err != nil || r.Outcome != Incomplete || len(r.Skipped) != 2 || r.Skipped[0].Reason != SkipRouteParameter {
			t.Errorf("%+v %v", r, err)
		}
	})
	t.Run("a page is opened at its path and named by its id", func(t *testing.T) {
		f := &fakeBrowsers{wrong: map[string]bool{"http://x/pump%20station": true}}
		r, err := renderWith(ctx, f.open, "http://x", []Page{{ID: "/ok", Path: "/ok"}, {ID: "/(ops)/pump station", Path: "/pump%20station"}})
		if err != nil || r.Outcome != PageFailed || len(r.Findings) != 1 || r.Findings[0].Page != "/(ops)/pump station" {
			t.Errorf("%+v %v", r, err)
		}
	})
	t.Run("a page that never finishes loading is failed, not done", func(t *testing.T) {
		f := &fakeBrowsers{noLoad: map[string]bool{"/slow": true}}
		r, err := renderWith(ctx, f.open, "http://x", pagesAt("/ok", "/slow"))
		if err != nil || r.Outcome != PageFailed || len(r.Findings) == 0 || !r.Findings[0].Error {
			t.Errorf("%+v %v", r, err)
		}
	})
}

func TestWrongPage(t *testing.T) {
	for _, c := range []struct{ name, router, want string }{
		{"not naut's router", `null`, ""},
		{"the page itself", `{"entered":"/a","status":200}`, ""},
		{"the page, then a throw", `{"entered":"/a","status":500}`, ""}, // said as "throws"
		{"no page", `{"entered":null,"status":404}`, "its address opens \"Not found\""},
		{"another page", `{"entered":"/(x)/a","status":200}`, "its address opens screen /(x)/a instead"},
		{"a route with a parameter took the page's address", `{"entered":"/[id]","status":200}`, "its address opens screen /[id] instead"},
		{"sent on to nowhere", `{"entered":"/a","status":404}`, "it goes on to an address no page has"},
	} {
		var pr probeResult
		if err := json.Unmarshal([]byte(`{"router":`+c.router+`}`), &pr); err != nil {
			t.Fatal(err)
		}
		if got := wrongPage(pr, Page{ID: "/a"}); (got == "") != (c.want == "") || !strings.HasPrefix(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	// On naut's own build, no router means something else answered (#2107).
	got := wrongPage(probeResult{}, Page{ID: "/signin", Path: "/signin", Built: true})
	if !strings.HasPrefix(got, "its address /signin does not open the screens") {
		t.Errorf("built, no router: %q", got)
	}
}

// An address of a route with a parameter opens that route, and only that one.
func TestWrongPageOfAnAddressWithAParameter(t *testing.T) {
	pg := Page{ID: "/assets/T1", Path: "/assets/T1", Route: "/assets/[id]"}
	for entered, wrong := range map[string]bool{"/assets/[id]": false, "/[...rest]": true, "/assets/T1": true} {
		var pr probeResult
		if err := json.Unmarshal([]byte(`{"router":{"entered":"`+entered+`","status":200}}`), &pr); err != nil {
			t.Fatal(err)
		}
		if got := wrongPage(pr, pg); (got != "") != wrong {
			t.Errorf("entered %s: %q, want wrong %v", entered, got, wrong)
		}
	}
}

// The safety net for a router that misses a folder's own page (#2101): beside
// a sibling [id] route the miss is no "Not found", as /[id] takes the address.
// In a real browser, with a page that answers as such a router would.
func TestRenderSeesAParameterRouteTakeAFoldersPage(t *testing.T) {
	path := FindBrowser()
	if path == "" || testing.Short() {
		t.Skip("needs a browser")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<!doctype html><meta name="viewport" content="width=device-width, initial-scale=1"><script>globalThis.__nautRouter = { entered: '/[id]', status: 200 }</script><h1>Asset</h1>`))
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := Render(ctx, path, srv.URL, []Page{{ID: "/pump station", Path: "/pump%20station"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != PageFailed || len(res.Findings) != 1 || !res.Findings[0].Wrong || !strings.Contains(res.Findings[0].Text, "opens screen /[id] instead") {
		t.Errorf("%+v: want the wrong page said, and failed", res)
	}
}

// Result.Opened counts the pages that loaded at both sizes and were the page
// asked for: not one skipped, one that failed, never loaded or was another.
func TestRenderCountsThePagesItOpened(t *testing.T) {
	for name, c := range map[string]struct {
		f    fakeBrowsers
		want int
	}{
		"all":            {fakeBrowsers{}, 2},
		"fails twice":    {fakeBrowsers{failures: map[string]int{"/b": -1}}, 1},
		"fails once":     {fakeBrowsers{failures: map[string]int{"/b": 1}}, 2},
		"never loads":    {fakeBrowsers{noLoad: map[string]bool{"/b": true}}, 1},
		"another page":   {fakeBrowsers{wrong: map[string]bool{"/b": true}}, 1},
		"browser is bad": {fakeBrowsers{launchErr: errors.New("no")}, 0},
	} {
		r, _ := renderWith(context.Background(), c.f.open, "http://x", pagesAt("/a", "/b", "/c/[id]"))
		if r.Opened != c.want {
			t.Errorf("%s: opened %d pages, want %d", name, r.Opened, c.want)
		}
	}
}
