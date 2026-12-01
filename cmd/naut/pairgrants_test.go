package main

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/joyautomation/nautilus/auth/users"
	"github.com/joyautomation/nautilus/oplog"
)

// Live role changes on a real pair (#1568 PR 2): a revoke taken by the
// leader while the standby is down reaches the standby through the
// witness's copy of the log at its takeover. Once the takeover's catch-up
// applied it, the revoked person's browser session (replicated before the
// revoke), token and password all hold nothing there, the apply is
// journalled with the session it ended, and the standby's live grants file
// holds the change.

// grantsPairRig is a pair whose manifest grants jsmith operator and akhan
// engineer, with the same users file on both controllers (a password and a
// token each, in toks), and NAUTILUS_TOKEN the administrator.
func grantsPairRig(t *testing.T) (*pairRig, map[string]string) {
	t.Helper()
	cheapHashes(t)
	f := users.New()
	toks := map[string]string{}
	for _, n := range []string{"jsmith", "akhan"} {
		if err := f.Add(n, "password-"+n); err != nil {
			t.Fatal(err)
		}
		toks[n], _, _ = f.NewToken(n)
	}
	var mu sync.Mutex
	testPairAPIToken = "api-secret"
	testPairFiles = func(a, b, w string) fstest.MapFS {
		fs := pairProject(a, b, w)
		fs["nautilus.yaml"] = &fstest.MapFile{Data: append(fs["nautilus.yaml"].Data,
			[]byte("auth:\n  users:\n    jsmith: [operator]\n    akhan: [engineer]\n")...)}
		return fs
	}
	t.Cleanup(func() { testPairAPIToken, testPairFiles = "", nil })
	r := newPairRigFull(t, nil, func(_ string, d *pairDeps) {
		// the users file in the member's state directory before its
		// server starts, as a deploy leaves it (kept across a restart)
		dir := d.getenv("STATE_DIRECTORY")
		path := filepath.Join(dir, users.FileName)
		mu.Lock()
		defer mu.Unlock()
		if _, err := os.Stat(path); err == nil {
			return
		}
		os.Chmod(dir, 0o700)
		if err := f.Save(path, "opsadmin"); err != nil {
			t.Error(err)
		}
	})
	return r, toks
}

// as calls member n's API with a header (a cookie or a bearer token).
func (r *pairRig) as(n, method, path, body, header, value string) (int, string, *http.Response) {
	r.t.Helper()
	req, err := http.NewRequest(method, "http://"+r.host[n]+":"+r.apiPort+path, strings.NewReader(body))
	if err != nil {
		r.t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://"+r.host[n]+":"+r.apiPort)
	}
	if header != "" {
		req.Header.Set(header, value)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp
}

// signInOn signs name in on member n with its password and returns the
// session cookie ("" when refused).
func (r *pairRig) signInOn(n, name string) string {
	r.t.Helper()
	code, body, resp := r.as(n, "POST", "/api/signin", `{"name":"`+name+`","password":"password-`+name+`"}`, "", "")
	if code != http.StatusOK {
		r.t.Logf("sign-in of %s on %s: %d %s", name, n, code, body)
		return ""
	}
	var parts []string
	for _, c := range resp.Cookies() {
		parts = append(parts, c.Name+"="+c.Value)
	}
	return strings.Join(parts, "; ")
}

// meOn is who member n says the request is ("" for no one), and the
// permissions it holds there.
func (r *pairRig) meOn(n, header, value string) (string, map[string][]string) {
	r.t.Helper()
	_, body, _ := r.as(n, "GET", "/api/me", "", header, value)
	var me struct {
		Principal   string              `json:"principal"`
		Permissions map[string][]string `json:"permissions"`
	}
	json.Unmarshal([]byte(body), &me)
	return me.Principal, me.Permissions
}

func TestPairKeepsALiveRevokeAcrossATakeover(t *testing.T) {
	r, toks := grantsPairRig(t)
	lead := r.leader()
	stand := other(lead)
	r.logReady(lead)

	// jsmith signs in on the leader; her session reaches the standby
	cookie := r.signInOn(lead, "jsmith")
	if cookie == "" {
		t.Fatal("jsmith could not sign in")
	}
	if code, body, _ := r.as(lead, "GET", "/api/state", "", "Cookie", cookie); code != http.StatusOK {
		t.Fatalf("jsmith reads before: %d %s", code, body)
	}
	pairWait(t, "jsmith's session to be committed on the standby", 10*time.Second, func() bool {
		es, _ := oplog.ReadCommitted(filepath.Join(r.env[stand]["STATE_DIRECTORY"], pairLogFile))
		for _, e := range es {
			if e.Kind == oplog.KindSession {
				return true
			}
		}
		return false
	})

	// the standby goes down; the leader and the witness commit the revoke
	r.nodes[stand].crash()
	code, body := r.authed(lead, "POST", "/api/auth/revoke", `{"name":"jsmith","role":"operator"}`)
	if code != http.StatusOK || !strings.Contains(body, `"changed":true`) {
		t.Fatalf("the revoke on the leader: %d %s", code, body)
	}
	if code, _, _ := r.as(lead, "GET", "/api/state", "", "Authorization", "Bearer "+toks["jsmith"]); code != http.StatusForbidden {
		t.Errorf("the leader still lets jsmith's token read: %d", code)
	}
	pairWait(t, "the witness to hold the revoke", 10*time.Second, func() bool { return r.witnessHolds(lead) })

	// the leader dies; the standby comes back and takes over from the
	// witness's copy
	r.nodes[lead].crash()
	start := time.Now()
	r.restart(stand)
	var tookOver, applied time.Time
	pairWait(t, "the standby to take over and apply the revoke", 30*time.Second, func() bool {
		n := r.nodes[stand]
		if tookOver.IsZero() && n.m.q.IsLeader() {
			tookOver = time.Now()
		}
		if applied.IsZero() && n.m.grants.Version() != 0 {
			applied = time.Now()
		}
		return !tookOver.IsZero() && !applied.IsZero() && n.rt.Leading()
	})
	if applied.After(tookOver) {
		t.Logf("takeover to revoke applied: %v (restart to takeover %v)", applied.Sub(tookOver), tookOver.Sub(start))
	} else {
		t.Logf("revoke applied before the takeover (the restart's catch-up): %v after the restart; takeover %v after it", applied.Sub(start), tookOver.Sub(start))
	}

	if code, _, _ := r.as(stand, "GET", "/api/state", "", "Cookie", cookie); code == http.StatusOK {
		t.Error("jsmith's session from before the revoke reads on the new leader")
	}
	if code, _, _ := r.as(stand, "GET", "/api/state", "", "Authorization", "Bearer "+toks["jsmith"]); code != http.StatusForbidden {
		t.Errorf("jsmith's token on the new leader: %d", code)
	}
	if fresh := r.signInOn(stand, "jsmith"); fresh != "" {
		if code, _, _ := r.as(stand, "GET", "/api/state", "", "Cookie", fresh); code == http.StatusOK {
			t.Error("jsmith signed in again on the new leader and reads")
		}
	}
	if code, _, _ := r.as(stand, "GET", "/api/state", "", "Authorization", "Bearer "+toks["akhan"]); code != http.StatusOK {
		t.Errorf("akhan's token on the new leader: %d", code)
	}
	// the file is written apart from the log's apply path
	pairWait(t, "the new leader's live grants file to hold the revoke", 5*time.Second, func() bool {
		lg, err := users.LoadLiveGrants(users.LiveGrantsPath(filepath.Join(r.env[stand]["STATE_DIRECTORY"], users.FileName)))
		e, ok := lg.Users["jsmith"]
		return err == nil && ok && len(e.Grants) == 0 && e.Seq != 0
	})
	_, body = r.authed(stand, "GET", "/api/audit?action=auth.grants-applied&target=user:jsmith", "")
	if !strings.Contains(body, "auth.grants-applied") {
		t.Errorf("the new leader did not journal the revoke it applied: %s", body)
	}
	// the session replicated before the revoke ended when the revoke
	// applied, and the journal names it (the window is visible)
	pairWait(t, "the journal to name the session the revoke ended", 5*time.Second, func() bool {
		_, body = r.authed(stand, "GET", "/api/audit?action=auth.grants-sessions-ended&target=user:jsmith", "")
		return strings.Contains(body, `"session":`)
	})
}
