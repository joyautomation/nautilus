package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/audit"
	"github.com/joyautomation/nautilus/auth"
	"github.com/joyautomation/nautilus/auth/users"
	"github.com/joyautomation/nautilus/camera"
	"github.com/joyautomation/nautilus/internal/webpush"
	"github.com/joyautomation/nautilus/leader"
)

const liveAdmin = "admin-secret"

// liveSettings: akhan an engineer, jsmith an operator over area sp; ghost
// and vera have passwords and no role.
func liveSettings() auth.Settings {
	return auth.Settings{
		Areas: map[string][]string{"sp": {"SP"}},
		Users: map[string][]auth.Grant{
			"akhan":  {{Role: auth.Engineer}},
			"jsmith": {{Role: auth.Operator, Areas: []string{"sp"}}},
		},
	}
}

// liveServer is a controller with settings over the users file in dir
// (made on first use, every user with a password and a token, kept in
// toks): a second call on the same dir is the same box restarted.
// NAUTILUS_TOKEN (liveAdmin) is the administrator that changes grants.
func liveServer(t *testing.T, dir string, settings auth.Settings, toks map[string]string, o Options) *Server {
	t.Helper()
	old := users.Default
	users.Default = users.Params{Memory: 64, Time: 1, Threads: 1}
	t.Cleanup(func() { users.Default = old })
	p, err := auth.Compile(settings)
	if err != nil {
		t.Fatal(err)
	}
	os.Chmod(dir, 0o700)
	path := filepath.Join(dir, users.FileName)
	if _, err := os.Stat(path); err != nil {
		f := users.New()
		for _, n := range []string{"akhan", "jsmith", "ghost", "vera"} {
			if err := f.Add(n, "password-"+n); err != nil {
				t.Fatal(err)
			}
			toks[n], _, _ = f.NewToken(n)
		}
		if err := f.Save(path, "opsadmin"); err != nil {
			t.Fatal(err)
		}
	}
	store, err := users.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	o.Auth, o.Users, o.AuthToken = p, store, liveAdmin
	srv := auditServerRT(t, newTestRuntime(t), o)
	t.Cleanup(func() {
		if srv.live != nil {
			srv.live.saved() // a pair's apply writes the file apart from it
		}
	})
	return srv
}

// callGrant calls a live grant route as NAUTILUS_TOKEN and decodes the answer.
func callGrant(t *testing.T, srv *Server, op, body string) grantAnswer {
	t.Helper()
	rec := call(t, srv, "POST", "/api/auth/"+op, body, bearer(liveAdmin), asJSON)
	if rec.Code != http.StatusOK {
		t.Fatalf("%s %s: %d %s", op, body, rec.Code, rec.Body)
	}
	var a grantAnswer
	if err := json.Unmarshal(rec.Body.Bytes(), &a); err != nil {
		t.Fatal(err)
	}
	return a
}

func pushRowOf(t *testing.T, srv *Server, name string) webpush.Row {
	t.Helper()
	u := srv.users.Current().Users[name]
	return webpush.Row{Principal: "user:" + name, Cred: credPrint(u.Password)}
}

func journalled(srv *Server, action, target string) *audit.Entry {
	for _, e := range srv.audit.ring.Recent() {
		if e.Action == action && e.Target == target {
			return &e
		}
	}
	return nil
}

// THE key test (#1568): a revoke on the running controller takes jsmith's
// access away when the call returns. Her browser session ends (its stream
// with it), her token is refused, a stream her token opened ends, her
// phone is no longer paged, and the journal names who did it. Nothing
// waits for a periodic re-check (an hour here). A restart on a manifest
// that still grants her the role does not bring it back.
func TestLiveRevokeDropsAccessAtOnce(t *testing.T) {
	old := streamRecheck
	streamRecheck = time.Hour
	t.Cleanup(func() { streamRecheck = old })
	dir, toks := t.TempDir(), map[string]string{}
	srv := liveServer(t, dir, liveSettings(), toks, Options{})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	c := signIn(t, srv, "jsmith")
	_, cookieStream := openAuthStream(t, ts, cookieFrom(c))
	_, patStream := openAuthStream(t, ts, bearer(toks["jsmith"]))
	_, akhanStream := openAuthStream(t, ts, bearer(toks["akhan"]))
	if cookieStream == nil || patStream == nil || akhanStream == nil {
		t.Fatal("a stream did not open")
	}
	push := &pushService{s: srv}
	if rec := call(t, srv, "POST", "/api/tags", `{"name":"SP","value":70}`, bearer(toks["jsmith"])); rec.Code != http.StatusNoContent {
		t.Fatalf("jsmith's write before: %d %s", rec.Code, rec.Body)
	}
	if !push.stands(pushRowOf(t, srv, "jsmith")) {
		t.Fatal("jsmith's push row does not stand before")
	}

	a := callGrant(t, srv, "revoke", `{"name":"jsmith","role":"operator"}`)
	if !a.Changed || a.Now != "none" || a.SessionsEnded != 1 || !a.Live {
		t.Errorf("the revoke answered %+v", a)
	}
	// at once: no sleep before these
	if rec := call(t, srv, "POST", "/api/tags", `{"name":"SP","value":71}`, withCookie(c.Value), ownOrigin, fromLoopback); rec.Code == http.StatusNoContent {
		t.Errorf("jsmith's browser still writes: %d", rec.Code)
	}
	if rec := call(t, srv, "POST", "/api/tags", `{"name":"SP","value":72}`, bearer(toks["jsmith"])); rec.Code != http.StatusForbidden {
		t.Errorf("jsmith's token after the revoke: %d %s", rec.Code, rec.Body)
	}
	if rec := call(t, srv, "GET", "/api/state", "", bearer(toks["jsmith"])); rec.Code != http.StatusForbidden {
		t.Errorf("jsmith's token still reads: %d", rec.Code)
	}
	if push.stands(pushRowOf(t, srv, "jsmith")) {
		t.Error("jsmith's phone is still paged")
	}
	endsWithin(t, "jsmith's browser stream", cookieStream, 2*time.Second)
	endsWithin(t, "jsmith's token stream", patStream, 2*time.Second)
	staysOpen(t, "akhan's stream", akhanStream, 100*time.Millisecond)
	if e := journalled(srv, "auth.revoke", "user:jsmith"); e == nil || e.User != "token" || e.Result != audit.ResultOK {
		t.Errorf("the revoke's journal row: %+v", e)
	}

	// the same box restarted, on the manifest that still grants her
	srv2 := liveServer(t, dir, liveSettings(), toks, Options{})
	if rec := call(t, srv2, "POST", "/api/tags", `{"name":"SP","value":73}`, bearer(toks["jsmith"])); rec.Code != http.StatusForbidden {
		t.Errorf("after a restart on the old manifest, jsmith's token: %d %s", rec.Code, rec.Body)
	}
	if e := journalled(srv2, "auth.grants-kept", "user:jsmith"); e == nil {
		t.Error("the restart did not journal that the live revoke stands over the manifest")
	}
	if srv2.LiveGrantsTrouble() {
		t.Error("a manifest that is merely older raises the alarm")
	}
}

// A downgrade (a role taken, another kept) ends the browser session too:
// the session acted with more than she now holds. What she still holds
// works at once with her token, and a stream she may still read stays open.
// A grant that only adds ends nothing.
func TestLiveDowngradeEndsSessionsAndAGrantEndsNone(t *testing.T) {
	old := streamRecheck
	streamRecheck = time.Hour
	t.Cleanup(func() { streamRecheck = old })
	toks := map[string]string{}
	srv := liveServer(t, t.TempDir(), liveSettings(), toks, Options{})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	c := signIn(t, srv, "jsmith")
	if a := callGrant(t, srv, "grant", `{"name":"jsmith","role":"viewer"}`); !a.Changed || a.SessionsEnded != 0 || a.Now != "[operator on sp, viewer]" {
		t.Errorf("a grant that adds: %+v", a)
	}
	if rec := call(t, srv, "GET", "/api/me", "", withCookie(c.Value), fromLoopback); rec.Code != http.StatusOK {
		t.Errorf("a grant ended her session: %d", rec.Code)
	}
	_, patStream := openAuthStream(t, ts, bearer(toks["jsmith"]))
	a := callGrant(t, srv, "revoke", `{"name":"jsmith","role":"operator","areas":["sp"]}`)
	if a.SessionsEnded != 1 || a.Now != "[viewer]" {
		t.Errorf("the downgrade: %+v", a)
	}
	if rec := call(t, srv, "GET", "/api/me", "", withCookie(c.Value), fromLoopback); strings.Contains(rec.Body.String(), "user:jsmith") {
		t.Errorf("her session outlived the downgrade: %s", rec.Body)
	}
	if rec := call(t, srv, "POST", "/api/tags", `{"name":"SP","value":1}`, bearer(toks["jsmith"])); rec.Code != http.StatusForbidden {
		t.Errorf("a viewer's token writes: %d", rec.Code)
	}
	if rec := call(t, srv, "GET", "/api/state", "", bearer(toks["jsmith"])); rec.Code != http.StatusOK {
		t.Errorf("a viewer's token reads: %d", rec.Code)
	}
	staysOpen(t, "a stream she may still read", patStream, 200*time.Millisecond)

	// a name the manifest does not know gets a role at once
	if rec := call(t, srv, "GET", "/api/state", "", bearer(toks["ghost"])); rec.Code != http.StatusForbidden {
		t.Fatalf("ghost reads before any grant: %d", rec.Code)
	}
	callGrant(t, srv, "grant", `{"name":"ghost","role":"viewer"}`)
	if rec := call(t, srv, "GET", "/api/state", "", bearer(toks["ghost"])); rec.Code != http.StatusOK {
		t.Errorf("ghost after a live grant: %d", rec.Code)
	}
	signIn(t, srv, "ghost")
}

// A reset drops the live entry, so the manifest's grants apply; a grant
// back to exactly the manifest's drops it too; a change asked of a name
// with nothing to change is refused or answered unchanged.
func TestLiveResetAndReturnToTheManifest(t *testing.T) {
	toks := map[string]string{}
	dir := t.TempDir()
	srv := liveServer(t, dir, liveSettings(), toks, Options{})
	callGrant(t, srv, "revoke", `{"name":"akhan","role":"engineer"}`)
	if rec := call(t, srv, "GET", "/api/state", "", bearer(toks["akhan"])); rec.Code != http.StatusForbidden {
		t.Fatalf("akhan after the revoke: %d", rec.Code)
	}
	a := callGrant(t, srv, "reset", `{"name":"akhan"}`)
	if a.Now != "[engineer]" || a.Live {
		t.Errorf("the reset: %+v", a)
	}
	if rec := call(t, srv, "GET", "/api/state", "", bearer(toks["akhan"])); rec.Code != http.StatusOK {
		t.Errorf("akhan after the reset: %d", rec.Code)
	}
	f, err := users.LoadLiveGrants(users.LiveGrantsPath(filepath.Join(dir, users.FileName)))
	if err != nil || len(f.Users) != 0 {
		t.Errorf("the file after a reset: %+v %v", f, err)
	}
	if rec := call(t, srv, "POST", "/api/auth/reset", `{"name":"akhan"}`, bearer(liveAdmin), asJSON); rec.Code != http.StatusNotFound {
		t.Errorf("a reset with nothing live: %d %s", rec.Code, rec.Body)
	}
	if rec := call(t, srv, "POST", "/api/auth/revoke", `{"name":"akhan","role":"viewer"}`, bearer(liveAdmin), asJSON); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "holds no viewer grant") {
		t.Errorf("a revoke of what she does not hold: %d %s", rec.Code, rec.Body)
	}
	if a := callGrant(t, srv, "grant", `{"name":"akhan","role":"engineer"}`); a.Changed {
		t.Errorf("a grant she holds: %+v", a)
	}
	if rec := call(t, srv, "POST", "/api/auth/grant", `{"name":"akhan","role":"wizard"}`, bearer(liveAdmin), asJSON); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "not a role") {
		t.Errorf("an unknown role: %d %s", rec.Code, rec.Body)
	}
	if rec := call(t, srv, "POST", "/api/auth/grant", `{"name":"akhan","role":"viewer","areas":["nowhere"]}`, bearer(liveAdmin), asJSON); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "no area") {
		t.Errorf("an unknown area: %d %s", rec.Code, rec.Body)
	}
}

// Only the users permission changes grants: an engineer's token is
// refused and journalled, and the grant does not happen.
func TestLiveGrantNeedsTheUsersPermission(t *testing.T) {
	toks := map[string]string{}
	srv := liveServer(t, t.TempDir(), liveSettings(), toks, Options{})
	rec := call(t, srv, "POST", "/api/auth/grant", `{"name":"akhan","role":"administrator"}`, bearer(toks["akhan"]), asJSON)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("an engineer granting: %d %s", rec.Code, rec.Body)
	}
	if srv.policy.Holds(auth.User("akhan"), auth.Users) {
		t.Error("the refused grant happened")
	}
	if e := journalled(srv, "auth.grant", "user:akhan"); e == nil || e.Result != audit.ResultRefused {
		t.Errorf("the refusal's journal row: %+v", e)
	}
}

// A redundant controller refuses a live change: its partner would not see
// it, and a takeover would bring a revoke back.
// A box made redundant after a live change raises the alarm (its partner
// may not hold the change) and takes a reset to settle it.
func TestLiveGrantRefusedOnARedundantController(t *testing.T) {
	toks := map[string]string{}
	dir := t.TempDir()
	callGrant(t, liveServer(t, dir, liveSettings(), toks, Options{}), "revoke", `{"name":"jsmith","role":"operator"}`)
	srv := liveServer(t, dir, liveSettings(), toks, Options{Cluster: fakeCluster{status: leader.Status{Mode: "quorum", Pod: "a", IsLeader: true}}})
	rec := call(t, srv, "POST", "/api/auth/revoke", `{"name":"akhan","role":"engineer"}`, bearer(liveAdmin), asJSON)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "deploy it to both") {
		t.Errorf("a live revoke on a redundant controller: %d %s", rec.Code, rec.Body)
	}
	if !srv.LiveGrantsTrouble() {
		t.Error("a redundant controller holding a live change raises no alarm")
	}
	callGrant(t, srv, "reset", `{"name":"jsmith"}`)
	if srv.LiveGrantsTrouble() {
		t.Error("the reset did not settle it")
	}
}

// writeLive puts a live grants file in dir, as a controller left it.
func writeLive(t *testing.T, dir string, f *users.LiveGrants) {
	t.Helper()
	if err := users.SaveLiveGrants(users.LiveGrantsPath(filepath.Join(dir, users.FileName)), f); err != nil {
		t.Fatal(err)
	}
}

// At start each live entry is held against the manifest: the same as the
// live grants, the entry goes (journalled); the same as what it replaced,
// the live grants stand; neither (git changed since), the lesser of the
// two applies, the alarm stands and the list says how to settle it.
func TestLiveGrantsAtStart(t *testing.T) {
	toks := map[string]string{}
	dir := t.TempDir()
	liveServer(t, dir, liveSettings(), toks, Options{}) // the users file
	g := func(role string, areas ...string) users.LiveGrant { return users.LiveGrant{Role: role, Areas: areas} }
	writeLive(t, dir, &users.LiveGrants{Users: map[string]users.LiveEntry{
		// the manifest now says what the live edit said
		"akhan": {Grants: []users.LiveGrant{g("engineer")}, Base: []users.LiveGrant{g("operator")}, By: "token"},
		// the manifest still says what the live edit replaced
		"ghost": {Grants: []users.LiveGrant{g("viewer")}, Base: nil, By: "token"},
		// the manifest changed since: operator on sp, where the edit made her
		// a supervisor over the whole controller from a viewer
		"jsmith": {Grants: []users.LiveGrant{g("supervisor")}, Base: []users.LiveGrant{g("viewer")}, By: "token"},
	}})
	srv := liveServer(t, dir, liveSettings(), toks, Options{})
	if journalled(srv, "auth.grants-reconciled", "user:akhan") == nil {
		t.Error("an entry the manifest caught up with is not journalled as reconciled")
	}
	if journalled(srv, "auth.grants-kept", "user:ghost") == nil {
		t.Error("an entry over an older manifest is not journalled as kept")
	}
	if e := journalled(srv, "auth.grants-differ", "user:jsmith"); e == nil || !strings.Contains(e.Detail["settle"].(string), "naut auth reset jsmith") {
		t.Errorf("a difference's journal row: %+v", e)
	}
	if !srv.LiveGrantsTrouble() {
		t.Error("a difference raises no alarm")
	}
	// the lesser of supervisor (whole controller) and operator on sp:
	// operator's permissions on SP only, and no supervisor permission
	jsmith := auth.User("jsmith")
	for _, c := range []struct {
		perm, target string
		want         bool
	}{{auth.Write, "SP", true}, {auth.Write, "Out", false}, {auth.Shelve, "SP", false}, {auth.Audit, "", false}, {auth.Read, "", true}} {
		if got := srv.policy.Can(jsmith, c.perm, c.target).Allowed; got != c.want {
			t.Errorf("jsmith %s %s: %v, want %v", c.perm, c.target, got, c.want)
		}
	}
	rec := call(t, srv, "GET", "/api/auth/grants", "", bearer(liveAdmin))
	var list struct {
		Names []liveRow `json:"names"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || rec.Code != 200 {
		t.Fatalf("the list: %d %s", rec.Code, rec.Body)
	}
	states := map[string]string{}
	for _, r := range list.Names {
		states[r.Principal] = r.State
	}
	if len(states) != 2 || states["user:ghost"] != "live" || states["user:jsmith"] != "differs" {
		t.Errorf("the list: %s", rec.Body)
	}
	f, _ := users.LoadLiveGrants(users.LiveGrantsPath(filepath.Join(dir, users.FileName)))
	if _, ok := f.Users["akhan"]; ok {
		t.Error("the reconciled entry is still in the file")
	}
	// a grant on a difference is refused (the live list alone holds more
	// than the lesser); a revoke stays the lesser; a reset settles it
	if rec := call(t, srv, "POST", "/api/auth/grant", `{"name":"jsmith","role":"viewer"}`, bearer(liveAdmin), asJSON); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "naut auth reset jsmith") {
		t.Errorf("a grant on a difference: %d %s", rec.Code, rec.Body)
	}
	callGrant(t, srv, "revoke", `{"name":"jsmith","role":"supervisor"}`)
	if !srv.LiveGrantsTrouble() || srv.policy.Can(jsmith, auth.Write, "SP").Allowed {
		t.Error("a revoke on a difference settled it, or left her more than both allow")
	}
	callGrant(t, srv, "reset", `{"name":"jsmith"}`)
	if srv.LiveGrantsTrouble() || !srv.policy.Can(jsmith, auth.Write, "SP").Allowed || srv.policy.Can(jsmith, auth.Shelve, "SP").Allowed {
		t.Error("a reset did not settle the difference to the manifest's grants")
	}
}

// Fable's case: live [operator, engineer] over a manifest that since
// gives the person nothing. A revoke of operator must not leave engineer
// standing alone: the lesser still applies.
func TestLiveRevokeOnADifferenceNeverRaises(t *testing.T) {
	toks := map[string]string{}
	dir := t.TempDir()
	liveServer(t, dir, liveSettings(), toks, Options{})
	writeLive(t, dir, &users.LiveGrants{Users: map[string]users.LiveEntry{
		"vera": {Grants: []users.LiveGrant{{Role: "operator"}, {Role: "engineer"}}, Base: []users.LiveGrant{{Role: "operator"}}, By: "token"},
	}})
	srv := liveServer(t, dir, liveSettings(), toks, Options{})
	vera := auth.User("vera")
	if srv.policy.Holds(vera, auth.Read) {
		t.Fatal("the lesser of [operator, engineer] and nothing holds something")
	}
	callGrant(t, srv, "revoke", `{"name":"vera","role":"operator"}`)
	if srv.policy.Holds(vera, auth.Force) || srv.policy.Holds(vera, auth.Read) {
		t.Error("a revoke raised vera to the rest of her live list")
	}
}

// usersMgr: a custom role that manages users and does nothing else.
func usersMgrSettings(tokenRole string) auth.Settings {
	st := liveSettings()
	st.TokenRole = tokenRole
	st.Roles = map[string]auth.RoleDef{"usermgr": {Inherits: auth.Viewer, Allow: []string{auth.Users}}}
	st.Users["vera"] = []auth.Grant{{Role: "usermgr"}}
	return st
}

// A grant gives only roles whose permissions the giver holds: the users
// permission is not a way to an administrator's role.
func TestLiveGrantOnlyWhatTheGiverHolds(t *testing.T) {
	toks := map[string]string{}
	srv := liveServer(t, t.TempDir(), usersMgrSettings(""), toks, Options{})
	rec := call(t, srv, "POST", "/api/auth/grant", `{"name":"vera","role":"administrator"}`, bearer(toks["vera"]), asJSON)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "may not give the role administrator") {
		t.Errorf("vera granting herself administrator: %d %s", rec.Code, rec.Body)
	}
	if srv.policy.Holds(auth.User("vera"), auth.Deploy) {
		t.Error("the grant happened")
	}
	if rec := call(t, srv, "POST", "/api/auth/grant", `{"name":"ghost","role":"viewer"}`, bearer(toks["vera"]), asJSON); rec.Code != http.StatusOK {
		t.Errorf("vera granting what she holds: %d %s", rec.Code, rec.Body)
	}
}

// A revoke that would leave no one able to manage users is refused: a
// deploy could not undo it (the live entry outlives a manifest that still
// grants the role).
func TestLiveRevokeKeepsSomeoneWhoManagesUsers(t *testing.T) {
	toks := map[string]string{}
	srv := liveServer(t, t.TempDir(), usersMgrSettings(auth.Viewer), toks, Options{})
	rec := call(t, srv, "POST", "/api/auth/revoke", `{"name":"vera","role":"usermgr"}`, bearer(toks["vera"]), asJSON)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "no one who may manage users") {
		t.Errorf("revoking the last who manages users: %d %s", rec.Code, rec.Body)
	}
	if !srv.policy.Holds(auth.User("vera"), auth.Users) {
		t.Error("the revoke happened")
	}
}

// A live grants file that cannot be read leaves no local user with a role,
// not the manifest's (which may hold one revoked live): the alarm stands,
// and a live change is refused naming the file.
func TestLiveGrantsFileUnreadableFailsClosed(t *testing.T) {
	toks := map[string]string{}
	dir := t.TempDir()
	liveServer(t, dir, liveSettings(), toks, Options{})
	path := users.LiveGrantsPath(filepath.Join(dir, users.FileName))
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	srv := liveServer(t, dir, liveSettings(), toks, Options{})
	if rec := call(t, srv, "GET", "/api/state", "", bearer(toks["akhan"])); rec.Code != http.StatusForbidden {
		t.Errorf("akhan with the live grants file unreadable: %d", rec.Code)
	}
	if !srv.LiveGrantsTrouble() {
		t.Error("no alarm")
	}
	if e := journalled(srv, "auth.live-grants-unavailable", path); e == nil {
		t.Error("not journalled")
	}
	rec := call(t, srv, "POST", "/api/auth/grant", `{"name":"akhan","role":"viewer"}`, bearer(liveAdmin), asJSON)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "cannot be read") {
		t.Errorf("a live grant with the file unreadable: %d %s", rec.Code, rec.Body)
	}
	// open to others: refused the same way
	os.Remove(path)
	writeLive(t, dir, &users.LiveGrants{})
	os.Chmod(path, 0o644)
	srv = liveServer(t, dir, liveSettings(), toks, Options{})
	if rec := call(t, srv, "GET", "/api/state", "", bearer(toks["akhan"])); rec.Code != http.StatusForbidden {
		t.Errorf("akhan with the live grants file open to others: %d", rec.Code)
	}
}

// OIDC names change live as local users do, by their auth.oidc.users
// entry; the OPC UA surface asks the same live policy.
func TestLiveOIDCNameAndSurfaces(t *testing.T) {
	toks := map[string]string{}
	settings := liveSettings()
	settings.OIDC = true
	settings.OIDCUsers = map[string][]auth.Grant{"pat@corp.example": {{Role: auth.Operator}}}
	srv := liveServer(t, t.TempDir(), settings, toks, Options{})
	pat := auth.OIDC("pat@corp.example", nil)
	if !srv.policy.Holds(pat, auth.Write) {
		t.Fatal("pat does not write before")
	}
	a := callGrant(t, srv, "revoke", `{"name":"Pat@Corp.example","oidc":true,"role":"operator"}`)
	if a.Principal != "oidc:pat@corp.example" || a.Now != "none" {
		t.Errorf("the OIDC revoke: %+v", a)
	}
	if srv.policy.HasGrants(pat) {
		t.Error("pat holds a role after the revoke")
	}
	ua := srv.Surface("opcua")
	if !ua.May(auth.User("jsmith"), auth.Write, "SP") {
		t.Fatal("jsmith may not write over OPC UA before")
	}
	callGrant(t, srv, "revoke", `{"name":"jsmith","role":"operator"}`)
	if ua.May(auth.User("jsmith"), auth.Write, "SP") || ua.May(auth.User("jsmith"), auth.Read, "SP") {
		t.Error("the OPC UA surface still lets jsmith act: its subscriptions' sweep asks May each tick")
	}
}

// A live camera view ends when its person's role is revoked on the
// running controller, at once, not at the view's next periodic check (an
// hour here).
func TestLiveRevokeEndsACameraView(t *testing.T) {
	old := streamRecheck
	streamRecheck = time.Hour
	t.Cleanup(func() { streamRecheck = old })
	back := mjpegBackend(t)
	defer back.Close()
	co := &CameraOptions{Cameras: []camera.Camera{{ID: "m", Asset: "A", Kind: camera.KindMJPEG, URL: back.URL}}, Fetcher: &camera.Fetcher{}}
	o := Options{AuthToken: liveAdmin}
	co.Install(&o)
	srv, toks, _ := patServerSettings(t, newTestRuntime(t), o, camSettings())
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	resp, stop := camOpen(t, ts, "m", toks["akhan"])
	defer stop()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("akhan's view: %d", resp.StatusCode)
	}
	ended := make(chan struct{})
	go func() { io.Copy(io.Discard, resp.Body); close(ended) }()
	staysOpen(t, "akhan's view before", ended, 100*time.Millisecond)
	callGrant(t, srv, "revoke", `{"name":"akhan","role":"engineer"}`)
	endsWithin(t, "akhan's camera view after the revoke", ended, 2*time.Second)
}

// #1568: a giver whose role is on one area gives nothing over the whole
// controller or on another area; the same role on her own area is fine.
func TestLiveGrantIsHeldWhereItIsGiven(t *testing.T) {
	toks := map[string]string{}
	st := usersMgrSettings("")
	st.Areas = map[string][]string{"sp": {"SP"}, "receiving": {"RCV_*"}, "shipping": {"SHP_*"}}
	st.Users["vera"] = []auth.Grant{{Role: "usermgr"}, {Role: auth.Operator, Areas: []string{"receiving"}}}
	srv := liveServer(t, t.TempDir(), st, toks, Options{})
	post := func(body string) *httptest.ResponseRecorder {
		return call(t, srv, "POST", "/api/auth/grant", body, bearer(toks["vera"]), asJSON)
	}
	if rec := post(`{"name":"ghost","role":"operator","areas":["receiving"]}`); rec.Code != http.StatusOK {
		t.Errorf("on her own area: %d %s", rec.Code, rec.Body)
	}
	for name, body := range map[string]string{
		"whole controller": `{"name":"ghost","role":"operator"}`,
		"another area":     `{"name":"ghost","role":"operator","areas":["shipping"]}`,
		"both":             `{"name":"ghost","role":"operator","areas":["receiving","shipping"]}`,
	} {
		if rec := post(body); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "may not give the role operator") {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
}
