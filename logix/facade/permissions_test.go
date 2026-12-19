package facade

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/auth"
	"github.com/joyautomation/nautilus/logix/deploy"
	"github.com/joyautomation/nautilus/server"
)

// callers are who asks, under rolesAuth's auth: block: a name, the
// credential it sends ("" sends none), and what it may do.
var callers = []struct {
	name, secret string
	reads, edits bool
	deploys      bool
}{
	{name: "no credential"},
	{name: "unknown credential", secret: "guess"},
	{name: "blind", secret: "blind-secret"},
	{name: "viewer", secret: "viewer-secret", reads: true},
	{name: "operator", secret: "operator-secret", reads: true},
	{name: "supervisor", secret: "supervisor-secret", reads: true},
	// Every permission but the one the route needs.
	{name: "no_edit", secret: "no_edit-secret", reads: true, deploys: true},
	{name: "no_deploy", secret: "no_deploy-secret", reads: true, edits: true},
	{name: "engineer", secret: "engineer-secret", reads: true, edits: true, deploys: true},
	{name: "administrator", secret: "administrator-secret", reads: true, edits: true, deploys: true},
}

// refusal is the status a route refuses a caller with that lacks its
// permission: 401 for no credential or an unknown one, else 403.
func refusal(secret string) int {
	if secret == "" || secret == "guess" {
		return http.StatusUnauthorized
	}
	return http.StatusForbidden
}

// rolesAuth is an auth: block with a service token for each of callers.
func rolesAuth(t *testing.T) server.Options {
	t.Helper()
	grants, secrets := map[string][]auth.Grant{}, map[string]string{}
	for _, role := range []string{"blind", auth.Viewer, auth.Operator, auth.Supervisor, "no_edit", "no_deploy", auth.Engineer, auth.Administrator} {
		grants[role], secrets[role] = []auth.Grant{{Role: role}}, role+"-secret"
	}
	p, err := auth.Compile(auth.Settings{
		Roles: map[string]auth.RoleDef{
			"blind":     {Inherits: auth.Viewer, Deny: []string{auth.Read}},
			"no_edit":   {Inherits: auth.Administrator, Deny: []string{auth.Edit}},
			"no_deploy": {Inherits: auth.Administrator, Deny: []string{auth.Deploy}},
		},
		ServiceTokens: grants,
	})
	if err != nil {
		t.Fatal(err)
	}
	return server.Options{Auth: p, ServiceTokens: secrets}
}

func bearer(secret string) map[string]string {
	if secret == "" {
		return nil
	}
	return map[string]string{"Authorization": "Bearer " + secret}
}

// uploads waits for what a request may have started (an upload runs on its
// own goroutine) and counts them.
func uploads(f *Facade, u *fakeUpload) int {
	f.l5x.wait()
	return u.count()
}

// Who may start an upload from the controller, over the real routes and
// the real permission table: refresh needs edit, and a GET with no copy
// starts one only for a caller with edit. A caller who may only read is
// told there is no copy, with a status and no Retry-After, so that nothing
// polls; with a copy, every reader gets it. Nothing refused reaches the
// controller.
func TestL5XUploadNeedsEdit(t *testing.T) {
	for _, c := range callers {
		t.Run(c.name, func(t *testing.T) {
			u := &fakeUpload{}
			url, f := startL5X(t, u, nil, rolesAuth(t))

			want := 0 // uploads so far
			// No copy yet.
			a := doL5X(t, "GET", url+"/api/logix/l5x", bearer(c.secret))
			switch {
			case c.edits:
				want++
				if a.code != http.StatusServiceUnavailable || a.h.Get("Retry-After") == "" {
					t.Errorf("GET with no copy: %d %s, want 503 and Retry-After", a.code, a.body)
				}
			case c.reads:
				if a.code != http.StatusConflict || a.h.Get("Retry-After") != "" || !strings.Contains(a.body, "no copy") || !strings.Contains(a.body, "edit permission") {
					t.Errorf("GET with no copy: %d %v %s, want 409 saying who starts the upload, no Retry-After", a.code, a.h, a.body)
				}
			default:
				if a.code != refusal(c.secret) {
					t.Errorf("GET with no copy: %d %s, want %d", a.code, a.body, refusal(c.secret))
				}
			}
			if n := uploads(f, u); n != want {
				t.Fatalf("GET with no copy: %d uploads, want %d", n, want)
			}

			// A refresh.
			a = doL5X(t, "POST", url+"/api/logix/l5x/refresh", bearer(c.secret))
			code := refusal(c.secret)
			if c.edits {
				code, want = http.StatusAccepted, want+1
			}
			if a.code != code {
				t.Errorf("refresh: %d %s, want %d", a.code, a.body, code)
			}
			if n := uploads(f, u); n != want {
				t.Fatalf("refresh: %d uploads, want %d", n, want)
			}

			// A copy, whoever had it uploaded.
			f.l5x.refresh()
			want++
			f.l5x.wait()
			a = doL5X(t, "GET", url+"/api/logix/l5x", bearer(c.secret))
			code = refusal(c.secret)
			if c.reads {
				code = http.StatusOK
			}
			if a.code != code || c.reads && !strings.Contains(a.body, "RSLogix5000Content") || !c.reads && strings.Contains(a.body, "RSLogix5000Content") {
				t.Errorf("GET with a copy: %d %s, want %d", a.code, a.body, code)
			}
			if n := uploads(f, u); n != want {
				t.Errorf("GET with a copy: %d uploads, want %d", n, want)
			}
			// An upload changes nothing in the controller: no entry.
			j := doL5X(t, "GET", url+"/api/audit", bearer("administrator-secret"))
			if j.code != http.StatusOK || strings.Contains(j.body, "logix") {
				t.Errorf("journal after uploads: %d %s, want no entry for one", j.code, j.body)
			}
		})
	}
}

// What a reader is told while somebody else's upload runs (come back, it
// ends), and once it failed (who can try again), starting nothing.
func TestL5XReaderDuringAndAfterAnUpload(t *testing.T) {
	u := &fakeUpload{hold: make(chan struct{}), results: []uploadResult{{err: context.DeadlineExceeded}}}
	url, f := startL5X(t, u, nil, rolesAuth(t))
	doL5X(t, "GET", url+"/api/logix/l5x", bearer("engineer-secret"))
	a := doL5X(t, "GET", url+"/api/logix/l5x", bearer("viewer-secret"))
	if a.code != http.StatusServiceUnavailable || a.h.Get("Retry-After") == "" {
		t.Errorf("viewer during an upload: %d %s, want 503 and Retry-After", a.code, a.body)
	}
	close(u.hold)
	f.l5x.wait()
	a = doL5X(t, "GET", url+"/api/logix/l5x", bearer("viewer-secret"))
	if a.code != http.StatusBadGateway || !strings.Contains(a.body, "edit permission") {
		t.Errorf("viewer after a failed upload: %d %s, want 502 saying who can try again", a.code, a.body)
	}
	if n := uploads(f, u); n != 1 {
		t.Errorf("%d uploads, want the engineer's one", n)
	}
}

// anonymous: viewer (a wall screen) reads with no credential: it gets the
// reader's answer, and a refresh asks it to sign in.
func TestL5XAnonymousViewer(t *testing.T) {
	p, err := auth.Compile(auth.Settings{Anonymous: auth.Viewer})
	if err != nil {
		t.Fatal(err)
	}
	u := &fakeUpload{}
	url, f := startL5X(t, u, nil, server.Options{Auth: p})
	if a := doL5X(t, "GET", url+"/api/logix/l5x", nil); a.code != http.StatusConflict {
		t.Errorf("GET: %d %s, want 409", a.code, a.body)
	}
	if a := doL5X(t, "POST", url+"/api/logix/l5x/refresh", nil); a.code != http.StatusUnauthorized {
		t.Errorf("refresh: %d %s, want 401", a.code, a.body)
	}
	if n := uploads(f, u); n != 0 {
		t.Errorf("%d uploads, want none", n)
	}
}

// Somebody who may edit, but whose password is older than auth.elevation,
// is asked for it, as by every route that needs edit: not told that
// somebody else has to do it.
func TestL5XGetAsksForAFreshPassword(t *testing.T) {
	u := &fakeUpload{}
	_, f := startL5X(t, u, nil, server.Options{})
	get := f.l5x.getRoute(func(*http.Request) (int, string) {
		return http.StatusUnauthorized, server.ElevationNeeded + ": sign in again"
	})
	w := httptest.NewRecorder()
	get(w, httptest.NewRequest("GET", "/api/logix/l5x", nil))
	if w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), `"elevate":true`) {
		t.Errorf("GET: %d %s, want the 401 that asks for the password", w.Code, w.Body)
	}
	if n := uploads(f, u); n != 0 {
		t.Errorf("%d uploads, want none", n)
	}
}

// Without an auth: block nothing depends on a permission: a GET that may
// read starts the first upload, with NAUTILUS_TOKEN set or not and
// whether it sends it or not, and a refresh keeps the write rule.
func TestL5XWithoutAnAuthBlock(t *testing.T) {
	for _, c := range []struct {
		name, token, sends string
		refresh            int
	}{
		{"no token", "", "", http.StatusAccepted},
		{"a token, not sent", "the-token", "", http.StatusUnauthorized},
		{"a token, sent", "the-token", "the-token", http.StatusAccepted},
	} {
		t.Run(c.name, func(t *testing.T) {
			u := &fakeUpload{}
			url, f := startL5X(t, u, nil, server.Options{AuthToken: c.token})
			if a := doL5X(t, "GET", url+"/api/logix/l5x", bearer(c.sends)); a.code != http.StatusServiceUnavailable || a.h.Get("Retry-After") == "" {
				t.Errorf("first GET: %d %s, want 503 and Retry-After", a.code, a.body)
			}
			if n := uploads(f, u); n != 1 {
				t.Fatalf("first GET: %d uploads, want 1", n)
			}
			if a := doL5X(t, "GET", url+"/api/logix/l5x", bearer(c.sends)); a.code != http.StatusOK {
				t.Errorf("GET with a copy: %d %s", a.code, a.body)
			}
			want := 1
			if c.refresh == http.StatusAccepted {
				want = 2
			}
			if a := doL5X(t, "POST", url+"/api/logix/l5x/refresh", bearer(c.sends)); a.code != c.refresh {
				t.Errorf("refresh: %d %s, want %d", a.code, a.body, c.refresh)
			}
			if n := uploads(f, u); n != want {
				t.Errorf("after the refresh: %d uploads, want %d", n, want)
			}
		})
	}
}

// The controller back in Run after a verified download, over the real
// route and the real permission table: whoever may deploy, and nobody
// else. It used to be refused to every role, the administrator's too, for
// want of a row in the table. A refusal leaves the offer standing and asks
// the controller nothing; the journal names who asked, either way.
func TestRunAfterNeedsDeploy(t *testing.T) {
	for _, c := range callers {
		t.Run(c.name, func(t *testing.T) {
			downloads, runs := 0, 0
			url, _ := startL5X(t, &fakeUpload{}, &ProgramPlane{Source: ladderA, Controller: "DemoLine", Plan: testPlan,
				Deploy: func(context.Context, string, func(string)) (*deploy.Report, error) { return &deploy.Report{}, nil },
				Download: func(context.Context, string, DownloadOptions, func(string)) (*deploy.Report, error) {
					downloads++
					return &deploy.Report{Applied: deploy.Download, Verified: true, ModeBefore: "Run", ModeAfter: "Program"}, nil
				},
				RunAfter: func(context.Context, Requester) (string, error) { runs++; return "Run", nil },
			}, rolesAuth(t))
			run := func(secret string) l5xAnswer {
				return doL5X(t, "POST", url+"/api/logix/run", bearer(secret))
			}

			// Its own condition stands whatever the role: nothing
			// downloaded, nothing to put back.
			if a := run("administrator-secret"); a.code != http.StatusConflict || runs != 0 {
				t.Errorf("before a download: %d %s (runs %d), want 409", a.code, a.body, runs)
			}
			body, _ := json.Marshal(map[string]any{"mode": "download", "source": ladderB, "confirm": "DemoLine", "plan": "0123456789abcdef", "programMode": true})
			req, _ := http.NewRequest("POST", url+"/api/logix/deploy", strings.NewReader(string(body)))
			req.Header.Set("Authorization", "Bearer administrator-secret")
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			// To its end: a caller that hangs up calls the download off.
			_, _ = io.Copy(io.Discard, res.Body)
			res.Body.Close()
			if downloads != 1 {
				t.Fatalf("%d downloads, want the administrator's", downloads)
			}

			a := run(c.secret)
			if c.deploys {
				if a.code != http.StatusOK || runs != 1 {
					t.Errorf("run: %d %s (runs %d), want 200 and one", a.code, a.body, runs)
				}
			} else {
				if a.code != refusal(c.secret) || runs != 0 {
					t.Errorf("run: %d %s (runs %d), want %d and none", a.code, a.body, runs, refusal(c.secret))
				}
				if a := run("administrator-secret"); a.code != http.StatusOK || runs != 1 {
					t.Errorf("the administrator after the refusal: %d %s (runs %d), want the offer still there", a.code, a.body, runs)
				}
			}
			if downloads != 1 {
				t.Errorf("%d downloads, want 1", downloads)
			}

			var journal struct {
				Entries []map[string]any `json:"entries"`
			}
			j := doL5X(t, "GET", url+"/api/audit", bearer("administrator-secret"))
			if err := json.Unmarshal([]byte(j.body), &journal); err != nil {
				t.Fatalf("journal: %d %s: %v", j.code, j.body, err)
			}
			who, result := "token:"+c.name, "ok"
			if !c.deploys {
				result = "refused"
				if refusal(c.secret) == http.StatusUnauthorized {
					who = "anonymous"
				}
			}
			found := false
			for _, e := range journal.Entries {
				found = found || e["action"] == "logix.run" && e["user"] == who && e["result"] == result
			}
			if !found {
				t.Errorf("no logix.run entry %s by %s in %s", result, who, j.body)
			}
		})
	}
}
