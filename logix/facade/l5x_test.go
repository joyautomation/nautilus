package facade

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/auth"
	"github.com/joyautomation/nautilus/logix/deploy"
	"github.com/joyautomation/nautilus/server"
)

// fakeUpload stands in for logixd: each upload answers the next result,
// and hold, when set, keeps an upload going until it is closed.
type fakeUpload struct {
	mu      sync.Mutex
	calls   int
	results []uploadResult
	hold    chan struct{}
}

type uploadResult struct {
	data string
	err  error
}

func (u *fakeUpload) upload(ctx context.Context) ([]byte, error) {
	u.mu.Lock()
	u.calls++
	var r uploadResult
	if len(u.results) > 0 {
		r, u.results = u.results[0], u.results[1:]
	} else {
		// Like the controller: every upload is stamped anew.
		r = uploadResult{data: fmt.Sprintf("<RSLogix5000Content ExportDate=%q/>", time.Now().Format(time.RFC3339Nano))}
	}
	hold := u.hold
	u.mu.Unlock()
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if r.err != nil {
		return nil, r.err
	}
	return []byte(r.data), nil
}

func (u *fakeUpload) count() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.calls
}

// startL5X serves a facade whose L5X routes upload through u; plane and
// sopts are passed through.
func startL5X(t *testing.T, u *fakeUpload, plane *ProgramPlane, sopts server.Options) (string, *Facade) {
	t.Helper()
	port, _ := startController(t)
	ctx, cancel := context.WithCancel(context.Background())
	f, err := New(ctx, Options{Host: "127.0.0.1", Port: port, TagWrites: allowWrites, Poll: 30 * time.Millisecond, Program: plane, Server: sopts,
		L5X: &L5XSource{Upload: u.upload, CommPath: `AB_ETH-1\192.0.2.10`}})
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { f.Run(ctx); close(done) }()
	api := httptest.NewServer(f.Handler())
	t.Cleanup(func() { api.Close(); cancel(); <-done })
	return api.URL, f
}

type l5xAnswer struct {
	code int
	h    http.Header
	body string
}

func doL5X(t *testing.T, method, url string, hdr map[string]string) l5xAnswer {
	t.Helper()
	req, _ := http.NewRequest(method, url, nil)
	for k, v := range hdr {
		if k == "Host" {
			req.Host = v
			continue
		}
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return l5xAnswer{res.StatusCode, res.Header, string(b)}
}

// The first GET starts the one upload and answers 503 at once; every GET
// meanwhile joins it; then the copy is served with what names it.
func TestL5XFirstGetUploadsOnceThenServes(t *testing.T) {
	u := &fakeUpload{hold: make(chan struct{}), results: []uploadResult{{data: "<RSLogix5000Content/>"}}}
	url, f := startL5X(t, u, nil, server.Options{})

	var wg sync.WaitGroup
	answers := make([]l5xAnswer, 8)
	for i := range answers {
		wg.Add(1)
		go func() { defer wg.Done(); answers[i] = doL5X(t, "GET", url+"/api/logix/l5x", nil) }()
	}
	wg.Wait()
	for _, a := range answers {
		if a.code != http.StatusServiceUnavailable || a.h.Get("Retry-After") == "" || !strings.Contains(a.body, `"uploading":true`) {
			t.Fatalf("GET while uploading: %d %v %s", a.code, a.h, a.body)
		}
	}
	// The upload runs on its own goroutine, so a GET can answer before it
	// has called Upload: wait for it to start. That the 8 GETs started no
	// second one is checked once the held upload is done, below.
	for deadline := time.Now().Add(10 * time.Second); u.count() == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("no upload started for 8 GETs, want one")
		}
	}
	close(u.hold)
	f.l5x.wait()
	if n := u.count(); n != 1 {
		t.Fatalf("%d uploads for 8 GETs, want one", n)
	}

	a := doL5X(t, "GET", url+"/api/logix/l5x", nil)
	if a.code != 200 || a.body != "<RSLogix5000Content/>" {
		t.Fatalf("GET after the upload: %d %q", a.code, a.body)
	}
	if a.h.Get("ETag") == "" || a.h.Get("X-Uploaded-At") == "" || a.h.Get("X-Comm-Path") != `AB_ETH-1\192.0.2.10` || a.h.Get("Content-Type") != "application/xml" {
		t.Errorf("headers %v", a.h)
	}
	if n := u.count(); n != 1 {
		t.Errorf("a GET with a copy uploaded again (%d uploads)", n)
	}
	// The ETag names this copy: asked again with it, 304 and no body.
	a2 := doL5X(t, "GET", url+"/api/logix/l5x", map[string]string{"If-None-Match": a.h.Get("ETag")})
	if a2.code != http.StatusNotModified || a2.body != "" {
		t.Errorf("If-None-Match with the current ETag: %d %q", a2.code, a2.body)
	}
}

// A refresh uploads again: meanwhile the old copy is served and says a
// newer one is coming; after it, the new copy, and the old ETag no
// longer matches. Refreshes asked during an upload queue exactly one more:
// the one under way may have read the controller before what they want
// seen.
func TestL5XRefreshReplacesTheCopy(t *testing.T) {
	u := &fakeUpload{}
	url, f := startL5X(t, u, nil, server.Options{})
	doL5X(t, "GET", url+"/api/logix/l5x", nil)
	f.l5x.wait()
	first := doL5X(t, "GET", url+"/api/logix/l5x", nil)

	u.mu.Lock()
	u.hold = make(chan struct{})
	u.mu.Unlock()
	r := doL5X(t, "POST", url+"/api/logix/l5x/refresh", nil)
	if r.code != http.StatusAccepted {
		t.Fatalf("refresh: %d %s", r.code, r.body)
	}
	// Two more during it: one more upload after it, not two.
	doL5X(t, "POST", url+"/api/logix/l5x/refresh", nil)
	doL5X(t, "POST", url+"/api/logix/l5x/refresh", nil)
	during := doL5X(t, "GET", url+"/api/logix/l5x", nil)
	if during.code != 200 || during.body != first.body || during.h.Get("X-Upload-Started") == "" {
		t.Errorf("GET during a refresh: %d %q %v, want the old copy marked", during.code, during.body, during.h)
	}
	close(u.hold)
	f.l5x.wait()
	if n := u.count(); n != 3 {
		t.Errorf("%d uploads, want 3 (the first, the refresh's, and one queued for both later refreshes)", n)
	}
	after := doL5X(t, "GET", url+"/api/logix/l5x", map[string]string{"If-None-Match": first.h.Get("ETag")})
	if after.code != 200 || after.body == first.body || after.h.Get("ETag") == first.h.Get("ETag") || after.h.Get("X-Upload-Started") != "" {
		t.Errorf("GET after the refresh: %d %q %v", after.code, after.body, after.h)
	}
}

// A failed upload with no copy is a 502 naming why, and stays one: a GET
// does not upload again (a client polling would upload every 30 s while
// the agent is down). A refresh does.
func TestL5XFailureWithNoCopyWaitsForARefresh(t *testing.T) {
	u := &fakeUpload{results: []uploadResult{{err: errors.New("logixd: unreachable")}, {data: "<RSLogix5000Content/>"}}}
	url, f := startL5X(t, u, nil, server.Options{})
	doL5X(t, "GET", url+"/api/logix/l5x", nil)
	f.l5x.wait()
	for range 3 {
		a := doL5X(t, "GET", url+"/api/logix/l5x", nil)
		if a.code != http.StatusBadGateway || !strings.Contains(a.body, "unreachable") || !strings.Contains(a.body, "refresh") {
			t.Fatalf("GET after a failed upload: %d %s", a.code, a.body)
		}
	}
	if n := u.count(); n != 1 {
		t.Fatalf("GETs after a failure uploaded again (%d uploads)", n)
	}
	doL5X(t, "POST", url+"/api/logix/l5x/refresh", nil)
	f.l5x.wait()
	if a := doL5X(t, "GET", url+"/api/logix/l5x", nil); a.code != 200 {
		t.Errorf("GET after a refresh that worked: %d %s", a.code, a.body)
	}
}

// A refresh that fails keeps the last good copy, and says why it is not
// newer.
func TestL5XFailedRefreshKeepsTheLastCopy(t *testing.T) {
	u := &fakeUpload{results: []uploadResult{{data: "<good/>"}, {err: errors.New("upload refused\nby the controller")}}}
	url, f := startL5X(t, u, nil, server.Options{})
	doL5X(t, "GET", url+"/api/logix/l5x", nil)
	f.l5x.wait()
	doL5X(t, "POST", url+"/api/logix/l5x/refresh", nil)
	f.l5x.wait()
	a := doL5X(t, "GET", url+"/api/logix/l5x", nil)
	if a.code != 200 || a.body != "<good/>" || a.h.Get("X-Upload-Error") != "upload refused by the controller" {
		t.Errorf("GET after a failed refresh: %d %q %v", a.code, a.body, a.h)
	}
}

// A deploy that may have changed the controller (one that worked, or one
// in doubt) refreshes the copy; one refused before the controller does not.
func TestL5XRefreshesAfterADeploy(t *testing.T) {
	var next error
	plane := &ProgramPlane{Source: ladderA, Deploy: func(context.Context, string, func(string)) (*deploy.Report, error) {
		return &deploy.Report{}, next
	}}
	u := &fakeUpload{}
	url, f := startL5X(t, u, plane, server.Options{})
	for _, c := range []struct {
		name string
		err  error
		want bool
	}{
		{"applied", nil, true},
		{"refused: needs a download", &deploy.NeedsDownloadError{Diffs: []string{"tag Speed added"}}, false},
		{"in doubt", &deploy.OutcomeUnknownError{Step: "verify", Err: errors.New("agent gone")}, true},
	} {
		next = c.err
		before := u.count()
		body, _ := json.Marshal(map[string]string{"source": ladderB})
		req, _ := http.NewRequest("PUT", url+"/api/program", bytes.NewReader(body))
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		f.l5x.wait()
		if got := u.count() > before; got != c.want {
			t.Errorf("%s: refreshed = %v, want %v", c.name, got, c.want)
		}
	}
	// The streamed deploy (the editor's Push Online Edit) refreshes too.
	next = nil
	before := u.count()
	body, _ := json.Marshal(map[string]any{"mode": "online", "source": ladderA})
	res, err := http.Post(url+"/api/logix/deploy", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, res.Body)
	res.Body.Close()
	f.l5x.wait()
	if u.count() == before {
		t.Error("a streamed online edit did not refresh the copy")
	}
}

// An edit that lands while the copy is being uploaded gets an upload of
// its own after that one: the copy ends up showing it.
func TestL5XEditDuringAnUploadUploadsAgain(t *testing.T) {
	plane := &ProgramPlane{Source: ladderA, Deploy: func(context.Context, string, func(string)) (*deploy.Report, error) {
		return &deploy.Report{}, nil
	}}
	u := &fakeUpload{hold: make(chan struct{})}
	url, f := startL5X(t, u, plane, server.Options{})
	doL5X(t, "GET", url+"/api/logix/l5x", nil) // upload 1, held
	body, _ := json.Marshal(map[string]string{"source": ladderB})
	req, _ := http.NewRequest("PUT", url+"/api/program", bytes.NewReader(body))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	close(u.hold)
	f.l5x.wait()
	if n := u.count(); n != 2 {
		t.Errorf("%d uploads, want 2: the edit landed during the first", n)
	}
}

// Under an auth: block the copy is a read: refused without the read
// permission, served with it; a refresh needs read too. With an upload
// and no project, the deploy routes still refuse.
func TestL5XNeedsRead(t *testing.T) {
	p, err := auth.Compile(auth.Settings{ServiceTokens: map[string][]auth.Grant{"view": {{Role: auth.Viewer}}}})
	if err != nil {
		t.Fatal(err)
	}
	u := &fakeUpload{}
	url, f := startL5X(t, u, nil, server.Options{Auth: p, ServiceTokens: map[string]string{"view": "view-secret"}})
	bearer := map[string]string{"Authorization": "Bearer view-secret"}
	for _, c := range []struct {
		method, path string
		hdr          map[string]string
		want         int
	}{
		{"GET", "/api/logix/l5x", nil, http.StatusUnauthorized},
		{"POST", "/api/logix/l5x/refresh", nil, http.StatusUnauthorized},
		{"POST", "/api/logix/l5x/refresh", bearer, http.StatusAccepted},
	} {
		if a := doL5X(t, c.method, url+c.path, c.hdr); a.code != c.want {
			t.Errorf("%s %s (%v): %d %s, want %d", c.method, c.path, c.hdr, a.code, a.body, c.want)
		}
	}
	f.l5x.wait()
	if a := doL5X(t, "GET", url+"/api/logix/l5x", bearer); a.code != 200 {
		t.Errorf("GET with read: %d %s", a.code, a.body)
	}
	if n := u.count(); n != 1 {
		t.Errorf("%d uploads, want only the viewer's refresh", n)
	}
	body, _ := json.Marshal(map[string]any{"mode": "online", "source": ladderA})
	req, _ := http.NewRequest("POST", url+"/api/logix/deploy", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer view-secret")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode == 200 {
		t.Error("an upload-only serve accepted a deploy")
	}
}

// The copy is the whole controller program, and its handler asks for
// nothing itself: the server's read gate (GuardHost) must stand in front
// of it as it does every GET. A principal without read is refused; so is
// an anonymous caller by a Host the server does not trust, the same way
// GET /api/state is.
func TestL5XIsBehindTheReadGate(t *testing.T) {
	p, err := auth.Compile(auth.Settings{
		Roles:         map[string]auth.RoleDef{"blind": {Inherits: auth.Operator, Deny: []string{auth.Read}}},
		ServiceTokens: map[string][]auth.Grant{"blind": {{Role: "blind"}}, "view": {{Role: auth.Viewer}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	u := &fakeUpload{}
	url, _ := startL5X(t, u, nil, server.Options{Auth: p, ServiceTokens: map[string]string{"blind": "blind-secret", "view": "view-secret"}})
	if a := doL5X(t, "GET", url+"/api/logix/l5x", map[string]string{"Authorization": "Bearer blind-secret"}); a.code != http.StatusForbidden {
		t.Errorf("GET without read: %d %s, want 403", a.code, a.body)
	}
	if a := doL5X(t, "POST", url+"/api/logix/l5x/refresh", map[string]string{"Authorization": "Bearer blind-secret"}); a.code != http.StatusForbidden {
		t.Errorf("refresh without read: %d %s, want 403", a.code, a.body)
	}
	if n := u.count(); n != 0 {
		t.Errorf("a refused caller started %d uploads", n)
	}

	// No auth: block, a token: off loopback, an anonymous caller.
	u2 := &fakeUpload{}
	url2, _ := startL5X(t, u2, nil, server.Options{AuthToken: "the-token"})
	offsite := map[string]string{"Host": "plant.example"}
	state := doL5X(t, "GET", url2+"/api/state", offsite)
	if state.code < 400 {
		t.Fatalf("GET /api/state off loopback with no token: %d (the premise)", state.code)
	}
	if a := doL5X(t, "GET", url2+"/api/logix/l5x", offsite); a.code != state.code {
		t.Errorf("GET /api/logix/l5x off loopback with no token: %d %s, want %d as /api/state", a.code, a.body, state.code)
	}
	if n := u2.count(); n != 0 {
		t.Errorf("an off-site anonymous GET started %d uploads", n)
	}
}

// A serve that cannot upload says how to make it.
func TestL5XWithoutASourceSaysHow(t *testing.T) {
	url, _, _ := startFacade(t)
	for _, m := range []string{"GET", "POST"} {
		path := "/api/logix/l5x"
		if m == "POST" {
			path += "/refresh"
		}
		a := doL5X(t, m, url+path, nil)
		if a.code != http.StatusNotFound || !strings.Contains(a.body, "--comm-path") {
			t.Errorf("%s %s: %d %s", m, path, a.code, a.body)
		}
	}
}
