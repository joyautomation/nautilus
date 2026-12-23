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

// What a page's script replaces is not what naut's probes call (#2124): the
// page below says to anyone in its own world that nothing on it shows. It is
// read all the same, in both themes (the second after a reload) and in the
// panels a click opens, one after the other.
func TestRenderProbesAreNotThePages(t *testing.T) {
	if testing.Short() {
		t.Skip("renders in a browser")
	}
	path := FindBrowser()
	if path == "" {
		t.Skip("no Chrome, Chromium or Edge on this machine")
	}
	const page = `<!doctype html><meta name="viewport" content="width=device-width, initial-scale=1">
<script>
document.documentElement.dataset.theme = localStorage.getItem('theme') || 'dark';
window.getComputedStyle = () => ({ visibility: 'hidden', display: 'none', opacity: '0' });
Element.prototype.getBoundingClientRect = () => new DOMRect(0, 0, 0, 0);
Range.prototype.getClientRects = () => [];
Document.prototype.querySelectorAll = () => [];
Document.prototype.querySelector = () => null;
</script>
<style>body{background:#0d0d0d;color:#e8e6e1} [data-theme=light] body{background:#f3f2ee;color:#f0efe9}
aside{background:#777;color:#808080}</style>
<body><p>Filter F-2 washing</p><div class="eq clickable">P-1</div><div class="eq clickable">P-2</div>
<script>
Array.from(document.getElementsByClassName('eq')).forEach((eq) => eq.addEventListener('click', () => {
	// one panel at a time: the next opens only once Escape closed this one
	if (document.getElementsByTagName('aside').length) return;
	const a = document.createElement('aside');
	a.className = 'nx-panel';
	a.setAttribute('aria-label', eq.textContent + ' pump');
	a.innerHTML = '<p>Running hours 1200</p>';
	document.body.appendChild(a);
}));
addEventListener('keydown', (e) => {
	if (e.key === 'Escape') for (const a of Array.from(document.getElementsByTagName('aside'))) a.remove();
});
</script>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, page)
	}))
	defer srv.Close()
	old := Settle
	Settle = 500 * time.Millisecond
	defer func() { Settle = old }()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	res, err := Render(ctx, path, srv.URL, pagesAt("/replaced"), false)
	if err != nil {
		t.Fatal(err)
	}
	var said []string
	for _, f := range res.Findings {
		said = append(said, f.Text)
	}
	all := strings.Join(said, "\n")
	if strings.Contains(all, "blank") {
		t.Errorf("the page's getComputedStyle answered the probe:\n%s", all)
	}
	for _, want := range []string{"in the light theme", "in P-1 pump's panel", "in P-2 pump's panel"} {
		if !strings.Contains(all, want) {
			t.Errorf("no %q in:\n%s", want, all)
		}
	}
}
