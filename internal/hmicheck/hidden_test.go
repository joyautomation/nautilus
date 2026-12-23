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

// A page that tells the browser it handled its errors still throws them: the
// render says so (#2119). One error it does not hide is said once.
func TestRenderSeesErrorsThePageHides(t *testing.T) {
	if testing.Short() {
		t.Skip("renders in a browser")
	}
	path := FindBrowser()
	if path == "" {
		t.Skip("no Chrome, Chromium or Edge on this machine")
	}
	// every way a page has of hiding an error, or of getting in the way of
	// being told of one
	const hide = `<script>
window.onerror = () => true;
window.onunhandledrejection = (e) => e.preventDefault();
addEventListener('error', (e) => { e.preventDefault(); e.stopImmediatePropagation(); }, true);
window.__nautThrown = () => {};
Reflect.apply = () => false;
Object.defineProperty(Event.prototype, 'defaultPrevented', { get: () => false });
MessagePort.prototype.postMessage = () => {};
Object.defineProperty(ErrorEvent, Symbol.hasInstance, { value: () => false });
for (const [p, k] of [[ErrorEvent.prototype, 'message'], [ErrorEvent.prototype, 'error'], [PromiseRejectionEvent.prototype, 'reason']])
	Object.defineProperty(p, k, { get: () => 'ResizeObserver loop' });
String.prototype.startsWith = () => true;
for (let i = 0; i < 20; i++) Object.defineProperty(Array.prototype, i, { set() {}, get() {}, configurable: true });
Array.prototype[Symbol.iterator] = function* () {};
window.String = () => '';
</script>`
	pages := map[string]string{
		"/hidden": hide + `<script>
addEventListener('load', () => {
	for (let i = 0; i < 10000; i++) clearTimeout(i);
	setTimeout(() => { throw new Error('from a timer') });
	Promise.reject(new Error('from a promise'));
	Promise.reject('a bare reason');
	queueMicrotask(() => { throw 'a bare throw' });
});
</script>`,
		"/shown": `<script>setTimeout(() => { throw new Error('in plain sight') })</script>`,
		// no exception: a resource that fails, an event the page makes up, a
		// rejection handled at once
		"/quiet": hide + `<img src="/nothing.png"><script>
dispatchEvent(new ErrorEvent('error', { message: 'made up', cancelable: true }));
Promise.reject(new Error('caught')).catch(() => {});
</script>`,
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
	res, err := Render(ctx, path, srv.URL, pagesAt("/hidden", "/shown", "/quiet"), false)
	if err != nil {
		t.Fatal(err)
	}
	said := map[string][]string{}
	for _, f := range res.Findings {
		if strings.HasPrefix(f.Text, "throws: ") {
			said[f.Page] = append(said[f.Page], f.Text)
		}
	}
	hidden := strings.Join(said["/hidden"], "\n")
	for _, want := range []string{"Error: from a timer", "Error: from a promise", "a bare reason", "a bare throw"} {
		if strings.Count(hidden, want) != 1 {
			t.Errorf("/hidden: %q not said once in %q", want, said["/hidden"])
		}
	}
	if got := said["/shown"]; len(got) != 1 || got[0] != "throws: Error: in plain sight" {
		t.Errorf("/shown: %q", got)
	}
	if got := said["/quiet"]; len(got) != 0 {
		t.Errorf("/quiet: %q", got)
	}
}
