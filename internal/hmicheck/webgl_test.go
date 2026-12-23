package hmicheck

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// No WebGL context is the machine's fault, and said as that (#2124): for the
// 3D kit's placeholder, and for three's own throw, either way it words it.
// What else is wrong with the page is still said.
func TestRenderSaysThereIsNoWebGL(t *testing.T) {
	if testing.Short() {
		t.Skip("renders in a browser")
	}
	path := FindBrowser()
	if path == "" {
		t.Skip("no Chrome, Chromium or Edge on this machine")
	}
	const throws = `<script>setTimeout(() => { throw new Error('THREE.WebGLRenderer: Error creating WebGL context%s.') })</script>`
	pages := map[string]string{
		"/kit":   `<div data-nx-no-webgl>no 3D here</div><script>setTimeout(() => { throw new Error('something else') })</script>`,
		"/plain": fmt.Sprintf(throws, ""),
		"/attrs": fmt.Sprintf(throws, " with your selected attributes"),
		// both, said once
		"/both": `<div data-nx-no-webgl>no 3D here</div>` + fmt.Sprintf(throws, ""),
		"/fine": `<p>all well</p>`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := pages[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<!doctype html><meta name="viewport" content="width=device-width, initial-scale=1"><body><h1>screen</h1>`+body)
	}))
	defer srv.Close()
	old := Settle
	Settle = 500 * time.Millisecond
	defer func() { Settle = old }()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	res, err := Render(ctx, path, srv.URL, pagesAt("/kit", "/plain", "/attrs", "/both", "/fine"), false)
	if err != nil {
		t.Fatal(err)
	}
	gl, other := map[string][]string{}, map[string][]string{}
	for _, f := range res.Findings {
		if f.NoWebGL && f.Error {
			gl[f.Page] = append(gl[f.Page], f.Text)
		} else {
			other[f.Page] = append(other[f.Page], f.Text)
		}
	}
	for page, want := range map[string]string{
		"/kit":   "the 3D view was not drawn",
		"/plain": "Error creating WebGL context.",
		"/attrs": "with your selected attributes.",
		"/both":  "Error creating WebGL context.",
	} {
		if len(gl[page]) != 1 || !strings.Contains(gl[page][0], want) {
			t.Errorf("%s: %q, want one with %q", page, gl[page], want)
		}
	}
	if got := strings.Join(other["/kit"], "\n"); !strings.Contains(got, "throws: Error: something else") {
		t.Errorf("/kit: the page's own throw is gone: %q", got)
	}
	for _, page := range []string{"/plain", "/attrs", "/both"} {
		if len(other[page]) != 0 {
			t.Errorf("%s: also %q", page, other[page])
		}
	}
	// a built page whose router never started is the wrong page, and what it
	// threw is still said
	res, err = Render(ctx, path, srv.URL, []Page{{ID: "/plain", Path: "/plain", Built: true}}, false)
	if err != nil {
		t.Fatal(err)
	}
	wrong, threw := false, false
	for _, f := range res.Findings {
		wrong = wrong || f.Wrong
		threw = threw || f.NoWebGL && strings.Contains(f.Text, "Error creating WebGL context.")
	}
	if !wrong || !threw {
		t.Errorf("built, no router: wrong page %v, throw said %v: %+v", wrong, threw, res.Findings)
	}
	if len(gl["/fine"]) != 0 {
		t.Errorf("/fine: %q", gl["/fine"])
	}
}
