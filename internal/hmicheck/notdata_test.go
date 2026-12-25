package hmicheck

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"
)

// naut's server answers an address it lacks with the app's page (200,
// text/html), so a page that reads it as data throws a parse error that names
// no address. The finding names it; no other finding changes.
func TestRenderNamesTheAddressThatAnsweredAPageForData(t *testing.T) {
	path := FindBrowser()
	if path == "" {
		t.Skip("no Chrome, Chromium or Edge on this machine")
	}
	Settle = 300 * time.Millisecond
	pages := map[string]string{
		"/nodata":  `<p>hi</p><script>fetch('/data/pumps.json?v=1').then((r) => r.json())</script>`,
		"/nofetch": `<p>hi</p><script>setTimeout(() => JSON.parse('<x>'), 0)</script>`,
		"/other":   `<p>hi</p><script>fetch('/part.html').then((r) => r.text()).then(() => { throw new Error('boom') })</script>`,
		"/badjson": `<p>hi</p><script>fetch('/part.html').then((r) => r.text()).then(() => JSON.parse('nope'))</script>`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := pages[r.URL.Path]
		if !ok {
			body = `<p>the app</p>` // the fallback
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html><html><body>` + body + `</body></html>`))
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := Render(ctx, path, srv.URL, pagesAt("/nodata", "/nofetch", "/other", "/badjson"), false)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range res.Findings {
		if f.Error {
			got = append(got, f.String())
		}
	}
	want := []string{
		`screen /nodata (desktop and phone): throws: Uncaught (in promise) SyntaxError: Unexpected token '<', "<!doctype "... is not valid JSON (the page asked for /data/pumps.json and got a page, not data: is the address right, and the file there?)`,
		`screen /nofetch (desktop and phone): throws: SyntaxError: Unexpected token '<', "<x>" is not valid JSON`,
		`screen /other (desktop and phone): throws: Error: boom`,
		`screen /badjson (desktop and phone): throws: SyntaxError: Unexpected token 'o', "nope" is not valid JSON`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("got:\n%q\nwant:\n%q", got, want)
	}
}
