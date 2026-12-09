//go:build !js

package server

// Role grants changed on the running controller (#1568). naut auth grant,
// revoke and reset reach these routes; the change is kept in
// live-grants.json beside the users file and applies to the next request.
// A change that takes anything away ends the person's sessions and
// re-checks every open stream and camera view at once.
//
// The manifest stays the record. A live entry holds the name's whole list
// and the manifest's list it replaced (base). At start each entry is
// held against the manifest the controller was built with:
//   - the same as the live grants: the change reached git, the entry goes;
//   - the same as base (an older archive): the live grants stand;
//   - neither (git changed since): the lesser of the two applies, and the
//     nautilus.live-grants system alarm, the journal and naut auth status
//     say so, naming the command that settles it.
// A file that cannot be read leaves no local user and no OIDC name with
// anything: a revoke never comes back through a fallback.
//
// On a redundant pair with an operator-intent log (peers: and a witness)
// a change goes through the log and applies on both controllers
// (livegrants_log.go). A pair without one (redundancy: alone, a Lease)
// refuses a live change but a reset: its partner would not see it, and a
// takeover would bring a revoked grant back.

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/joyautomation/nautilus/audit"
	"github.com/joyautomation/nautilus/auth"
	"github.com/joyautomation/nautilus/auth/users"
)

// wireLiveGrants reads the live grants file and puts it in service over
// the manifest's grants. wireUsers calls it once the users file is.
func (s *Server) wireLiveGrants() {
	path := users.LiveGrantsPath(s.users.Path())
	st := &liveState{path: path, differ: map[string]liveDiffer{}, invalid: map[string]string{}, paired: s.cluster != nil, logged: s.grantsLog != nil,
		hist: func() (uint64, bool) { return 0, false }}
	if s.grantsLog != nil {
		s.grantsLog.readHistory() // before st.mu: it asks the log node
		st.hist = s.grantsLog.history
	}
	st.mu.Lock() // a change the log applies from now waits for the start
	defer st.mu.Unlock()
	s.live = st
	var replay []loggedChange
	if s.grantsLog != nil {
		replay = s.grantsLog.bind(s)
	}
	f, err := users.LoadLiveGrants(path)
	if err != nil {
		st.err = err
		st.settle()
		s.policy.SetLive(auth.BrokenLive())
		slog.Error("live grants file: no local user or OIDC name holds a role until it is fixed and the controller restarted", "err", err)
		s.audit.record(audit.Entry{User: "system", Source: audit.SourceSystem, Action: "auth.live-grants-unavailable",
			Target: path, Result: audit.ResultError,
			Detail: map[string]any{"reason": err.Error(), "effect": "no local user or OIDC name holds a role"}})
		return
	}
	// The log is the record on a pair: what it replayed goes over the file
	// before the file is held against the manifest.
	dropped := st.foldReplay(f, replay)
	for _, oidc := range []bool{false, true} {
		set := f.Users
		if oidc {
			set = f.OIDC
		}
		names := make([]string, 0, len(set))
		for n := range set {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, name := range names {
			e := set[name]
			key := grantsKey(oidc, name)
			live, base := fromLive(e.Grants), fromLive(e.Base)
			manifest := s.policy.ManifestGrants(oidc, name)
			detail := map[string]any{"live": auth.GrantsText(live), "manifest": auth.GrantsText(manifest), "set": e.At, "by": e.By}
			action := ""
			switch {
			case oidc && !s.policy.OIDC():
				continue // kept, not applied: OIDC is off
			case auth.SameGrants(manifest, live):
				delete(set, name)
				dropped = true
				action = "auth.grants-reconciled"
			case auth.SameGrants(manifest, base):
				action = "auth.grants-kept"
				slog.Warn("live grants: the manifest still has the grants they replaced; the live grants apply", "name", key, "live", auth.GrantsText(live), "manifest", auth.GrantsText(manifest))
			default:
				st.differ[key] = liveDiffer{Live: live, Manifest: manifest}
				action = "auth.grants-differ"
				detail["applies"] = "the lesser of the two"
				detail["settle"] = settleHint(oidc, name)
				slog.Warn("live grants: the manifest changed since they were set; the lesser of the two applies", "name", key, "live", auth.GrantsText(live), "manifest", auth.GrantsText(manifest), "settle", settleHint(oidc, name))
			}
			s.audit.record(audit.Entry{User: "system", Source: audit.SourceSystem, Action: action, Target: key,
				Result: audit.ResultOK, Detail: detail})
		}
	}
	st.file = f
	if dropped {
		if err := users.SaveLiveGrants(path, f); err != nil {
			// what is in service is right; the next start reconciles again
			slog.Warn("live grants file: could not drop the entries the manifest now has", "err", err)
		}
	}
	l, invalid := s.compileLive(st.differ, f)
	for key, why := range invalid {
		slog.Error("live grants: an entry names what the manifest does not declare; it holds nothing", "name", key, "err", why)
	}
	st.invalid = invalid
	s.policy.SetLive(l)
	st.settle()
	if st.paired && st.unshared() > 0 {
		slog.Error("live grants: this controller is redundant and holds role changes made on it alone; its partner may not hold them. Settle each with naut auth reset <name> --host (the manifest's), then deploy the manifest to both", "file", path)
	}
}

// foldReplay puts the changes the log replayed over f, as the apply
// would (foldLive; the start then holds each against the manifest), and
// reports whether f changed. A change the file already took (its Seq,
// under the same log history) is not folded again: a crash after the file
// was written and before the log kept its commit leaves the log behind the
// file, and an older change must not go over a newer one.
func (st *liveState) foldReplay(f *users.LiveGrants, replay []loggedChange) bool {
	if len(replay) == 0 {
		return false
	}
	cur, known := st.hist()
	before, _ := json.Marshal(f)
	for _, lc := range replay {
		if known && f.Hist == cur && lc.seq <= f.Seq && !mutServer("grants_replay_over_newer") {
			continue
		}
		set := f.Users
		if lc.c.OIDC {
			set = f.OIDC
		}
		f.Seq, f.Hist = lc.seq, cur
		if lc.c.Reset {
			delete(set, lc.c.Name)
			continue
		}
		e := users.LiveEntry{Grants: lc.c.Grants, Base: lc.c.Base, By: lc.c.By, At: lc.c.At, Seq: lc.seq, Hist: cur}
		if !known {
			e.Hist = 0
		}
		if old, had := set[lc.c.Name]; had && !st.shared(old) && !mutServer("grants_alone_overwritten") {
			e.Grants, e.Base, e.Seq, e.Hist = intersectGrants(old.Grants, lc.c.Grants), old.Base, 0, 0
		}
		set[lc.c.Name] = e
	}
	after, _ := json.Marshal(f)
	return string(before) != string(after)
}

// unshared is how many live entries this controller holds that its
// partner may not: on a pair without the log, every one; with it, those
// made before (no log entry carried them). st.mu held.
func (st *liveState) unshared() int {
	if st.file == nil {
		return 0
	}
	k := 0
	for _, set := range []map[string]users.LiveEntry{st.file.Users, st.file.OIDC} {
		for _, e := range set {
			if !st.shared(e) || mutServer("grants_logged_alarm") {
				k++
			}
		}
	}
	return k
}

// compileLive is the policy's live layer for f, the names in differ
// taking the lesser of their live grants and the manifest's: an entry the
// manifest no longer allows (a role or area gone from it) holds nothing,
// and is in invalid.
func (s *Server) compileLive(differ map[string]liveDiffer, f *users.LiveGrants) (l *auth.Live, invalid map[string]string) {
	invalid = map[string]string{}
	usersIn, oidcIn := map[string]auth.LiveEntry{}, map[string]auth.LiveEntry{}
	for _, oidc := range []bool{false, true} {
		set, in := f.Users, usersIn
		if oidc {
			if !s.policy.OIDC() {
				continue
			}
			set, in = f.OIDC, oidcIn
		}
		for name, e := range set {
			key := grantsKey(oidc, name)
			_, both := differ[key]
			le := auth.LiveEntry{Grants: fromLive(e.Grants), Both: both}
			one := map[string]auth.LiveEntry{name: le}
			var err error
			if oidc {
				_, err = s.policy.CompileLive(nil, one)
			} else {
				_, err = s.policy.CompileLive(one, nil)
			}
			if err != nil {
				invalid[key] = err.Error()
				le = auth.LiveEntry{}
			}
			in[name] = le
		}
	}
	l, err := s.policy.CompileLive(usersIn, oidcIn)
	if err != nil { // each entry was checked: a name twice in another case
		slog.Error("live grants: no local user or OIDC name holds a role", "err", err)
		return auth.BrokenLive(), invalid
	}
	return l, invalid
}

// settle records what is in service, st.mu held: the alarm reads trouble
// without the lock (it is asked on the alarm engine's pass, and a change
// holds the lock across a file write).
func (st *liveState) settle() {
	st.trouble.Store(st.err != nil || len(st.differ) > 0 || len(st.invalid) > 0 || st.paired && st.unshared() > 0)
}

// LiveGrantsTrouble reports whether the nautilus.live-grants system alarm
// stands: the live grants file cannot be read, a name's live grants and
// manifest differ or name what the manifest no longer declares, or a
// redundant controller holds live grants its partner may not (made before
// the operator log carried them, or on a pair without one).
func (s *Server) LiveGrantsTrouble() bool {
	st := s.live
	if st == nil {
		return false
	}
	return st.trouble.Load()
}

// settleHint is the command that settles a name whose live grants and
// manifest differ: taking the manifest's.
func settleHint(oidc bool, name string) string {
	return "naut auth reset " + resetArgs(oidc, name) + " (the manifest's grants; then grant or revoke on top)"
}

func fromLive(gs []users.LiveGrant) []auth.Grant {
	out := make([]auth.Grant, 0, len(gs))
	for _, g := range gs {
		out = append(out, auth.Grant{Role: g.Role, Areas: slices.Clone(g.Areas)})
	}
	return out
}

func toLive(gs []auth.Grant) []users.LiveGrant {
	out := make([]users.LiveGrant, 0, len(gs))
	for _, g := range gs {
		out = append(out, users.LiveGrant{Role: strings.ToLower(g.Role), Areas: slices.Clone(g.Areas)})
	}
	return out
}

func (s *Server) mountLiveGrants(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/auth/grants", s.handleGrantsList)
	mux.Handle("POST /api/auth/grant", s.audited("auth.grant", grantTarget, s.handleGrant(false)))
	mux.Handle("POST /api/auth/revoke", s.audited("auth.revoke", grantTarget, s.handleGrant(true)))
	mux.Handle("POST /api/auth/reset", s.audited("auth.reset", grantTarget, s.handleGrantReset))
}

// liveRefused is why this controller takes no live change now, "" when it
// does.
func (s *Server) liveRefused(oidc, reset bool) (int, string) {
	switch {
	case s.policy == nil:
		return http.StatusNotFound, "this controller has no auth: block, so there are no roles to change"
	case s.live == nil:
		return http.StatusConflict, "this controller started with no users file in service (its manifest granted no local user or OIDC name a role): put the grant in auth.users and restart"
	case s.cluster != nil && s.grantsLog == nil && !reset:
		return http.StatusConflict, "this redundant controller has no operator-intent log (redundancy: without peers: and a witness), so its partner would not see a live role change: change the grants in the project's nautilus.yaml and deploy it to both"
	case oidc && !s.policy.OIDC():
		return http.StatusConflict, "this controller signs no one in with OIDC (no auth.oidc)"
	}
	if err := s.live.err; err != nil {
		return http.StatusServiceUnavailable, "the live grants file cannot be read, so no local user or OIDC name holds a role: fix it (" + err.Error() + ") and restart"
	}
	if s.grantsLog != nil {
		if why := s.liveLogRefused(); why != "" {
			return http.StatusConflict, why
		}
	}
	return 0, ""
}

// grantName is a request's name, checked: a user name, or an OIDC name
// (lowered as ASCII only, auth.OIDCName).
func grantName(req grantRequest) (string, error) {
	if req.OIDC {
		return auth.OIDCName(req.Name)
	}
	name := strings.ToLower(strings.TrimSpace(req.Name))
	if err := users.ValidName(name); err != nil {
		return "", err
	}
	return name, nil
}

func decodeGrant(w http.ResponseWriter, r *http.Request, needRole bool) (grantRequest, string, bool) {
	var req grantRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": `the body is JSON: {"name": "alice", "role": "operator", "areas": ["receiving"], "oidc": false}`})
		return req, "", false
	}
	if code, msg := grantFields(needRole, req); code != 0 {
		writeJSON(w, code, map[string]string{"error": msg})
		return req, "", false
	}
	name, err := grantName(req)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return req, "", false
	}
	return req, name, true
}

// grantFields checks what a request must name.
func grantFields(needRole bool, req grantRequest) (int, string) {
	if needRole && strings.TrimSpace(req.Role) == "" {
		return http.StatusBadRequest, "name a role"
	}
	if !needRole && (req.Role != "" || len(req.Areas) > 0) {
		return http.StatusBadRequest, "a reset names only the person: it puts back the manifest's grants"
	}
	return 0, ""
}

func (s *Server) handleGrant(revoke bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, name, ok := decodeGrant(w, r, true)
		if !ok {
			return
		}
		role := strings.ToLower(strings.TrimSpace(req.Role))
		areas := make([]string, len(req.Areas))
		for i, a := range req.Areas {
			areas[i] = strings.ToLower(strings.TrimSpace(a))
		}
		s.changeGrants(w, r, req.OIDC, name, func(cur []auth.Grant) ([]auth.Grant, error) {
			if !revoke {
				for _, g := range cur {
					if g.Role == role && sameAreaSet(g.Areas, areas) {
						return cur, nil
					}
				}
				g := auth.Grant{Role: role}
				if len(areas) > 0 {
					g.Areas = areas
				}
				return append(slices.Clone(cur), g), nil
			}
			var out []auth.Grant
			for _, g := range cur {
				if g.Role == role && (len(areas) == 0 || sameAreaSet(g.Areas, areas)) {
					continue
				}
				out = append(out, g)
			}
			if len(out) == len(cur) {
				on := ""
				if len(areas) > 0 {
					on = " on " + strings.Join(areas, ", ")
				}
				return nil, fmt.Errorf("%s holds no %s grant%s to revoke (holds: %s)", grantsKey(req.OIDC, name), role, on, auth.GrantsText(cur))
			}
			return out, nil
		}, map[bool]grantOp{false: opGrant, true: opRevoke}[revoke])
	}
}

func (s *Server) handleGrantReset(w http.ResponseWriter, r *http.Request) {
	req, name, ok := decodeGrant(w, r, false)
	if !ok {
		return
	}
	s.changeGrants(w, r, req.OIDC, name, nil, opReset)
}

// errNoLiveEntry is a reset of a name with no live grants.
var errNoLiveEntry = errors.New("no live grants")

// grantOp is what a live change does.
type grantOp int

const (
	opGrant grantOp = iota
	opRevoke
	opReset
)

// changeGrants applies one live change to name's grants: next from its
// grants now (the live entry's, else the manifest's), or, for a reset,
// the manifest's. The file is written first; only then does the change
// apply, and what it took away ends the person's sessions before the
// answer. On a redundant pair the change goes through the operator log
// instead (changeThroughLog), and applies on both controllers as it
// commits.
//
// A name whose live grants and manifest differ holds the lesser of the
// two. A revoke there stays the lesser (it can only take away); a grant is
// refused until a reset settles it, since the live list alone may hold
// more than the lesser does. A name whose live grants the manifest no
// longer allows holds nothing, and takes only a reset.
func (s *Server) changeGrants(w http.ResponseWriter, r *http.Request, oidc bool, name string, next func([]auth.Grant) ([]auth.Grant, error), op grantOp) {
	if code, msg := s.liveRefused(oidc, op == opReset); code != 0 {
		writeJSON(w, code, map[string]string{"error": msg})
		return
	}
	st := s.live
	st.mu.Lock()
	c, ans, n, code, msg := s.planChange(st, r, oidc, name, next, op)
	if code != 0 || !ans.Changed {
		st.mu.Unlock()
		if code != 0 {
			writeJSON(w, code, map[string]string{"error": msg})
		} else {
			writeJSON(w, http.StatusOK, ans) // nothing to change
		}
		return
	}
	if gl := s.grantsLog; gl != nil {
		c.Prev = gl.Version() // st.mu held: what c was planned on
		st.mu.Unlock()
		s.changeThroughLog(w, r, gl, c, ans)
		return
	}
	defer st.mu.Unlock()
	if err := users.SaveLiveGrants(st.path, n.file); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "the live grants file could not be written, so nothing changed: " + err.Error()})
		return
	}
	pr := liveName(oidc, name)
	was := s.policy.Describe(pr)
	st.install(s, n)
	_, ans.Live = n.set(oidc)[name]
	if auth.Lost(was, s.policy.Describe(pr)) {
		if s.sessions != nil && !mutServer("revoke_keeps_sessions") {
			ans.SessionsEnded = s.sessions.endPrincipal(ans.Principal)
		}
	}
	s.grantsWake.fire()
	writeJSON(w, http.StatusOK, ans)
}

// planChange is the change a request makes, checked, st.mu held: the
// change (c), the answer so far (Changed false: nothing to change), and
// the state it gives (n). code is a refusal's status.
func (s *Server) planChange(st *liveState, r *http.Request, oidc bool, name string, next func([]auth.Grant) ([]auth.Grant, error), op grantOp) (c liveChange, ans grantAnswer, n liveNext, code int, msg string) {
	key := grantsKey(oidc, name)
	set := st.file.Users
	if oidc {
		set = st.file.OIDC
	}
	manifest := s.policy.ManifestGrants(oidc, name)
	entry, had := set[name]
	cur := manifest
	if had {
		cur = fromLive(entry.Grants)
	}
	_, differs := st.differ[key]
	if had && st.logged && !st.shared(entry) && op != opReset && !mutServer("grants_alone_spread") {
		// its list is this controller's alone: a change on top would carry
		// it to the other controller
		return c, ans, n, http.StatusConflict, fmt.Sprintf("%s's live grants (%s) are on this controller alone (made before it was in a pair, or under an operator-intent log history a person has since replaced), so the other controller may not hold them: settle it first with naut auth reset %s (the manifest's, on both), then change it", key, auth.GrantsText(cur), resetArgs(oidc, name))
	}
	if why := st.invalid[key]; why != "" && op != opReset {
		return c, ans, n, http.StatusConflict, fmt.Sprintf("%s holds nothing: its live grants name what the manifest does not declare (%s). Settle it first: naut auth reset %s", key, why, resetArgs(oidc, name))
	}
	if differs && op == opGrant {
		return c, ans, n, http.StatusConflict, fmt.Sprintf("%s's live grants (%s) and the manifest's (%s) differ, so the lesser applies: settle it first with naut auth reset %s (the manifest's), then grant", key, auth.GrantsText(cur), auth.GrantsText(manifest), resetArgs(oidc, name))
	}
	var want []auth.Grant
	if op == opReset {
		if !had {
			return c, ans, n, http.StatusNotFound, fmt.Sprintf("%s: %v here; it holds the manifest's %s", key, errNoLiveEntry, auth.GrantsText(manifest))
		}
		want = manifest
	} else {
		var err error
		if want, err = next(cur); err != nil {
			return c, ans, n, http.StatusConflict, err.Error()
		}
	}
	ans = grantAnswer{Principal: key, Was: auth.GrantsText(cur), Now: auth.GrantsText(want), Manifest: auth.GrantsText(manifest)}
	if auth.SameGrants(cur, want) && op != opReset {
		ans.Live = had
		return c, ans, n, 0, "" // nothing to change
	}
	check := map[string]auth.LiveEntry{name: {Grants: want}}
	var err error
	if oidc {
		_, err = s.policy.CompileLive(nil, check)
	} else {
		_, err = s.policy.CompileLive(check, nil)
	}
	if err != nil {
		return c, ans, n, http.StatusBadRequest, err.Error()
	}
	// A grant gives only what the giver holds: the users permission is not
	// a way to an administrator's role.
	actor := s.actorOf(r).pr
	if op == opGrant {
		// Held where it is given: a giver whose own role is on area A gives
		// nothing over the whole controller or on area B (#1568).
		me := s.policy.Describe(actor)
		heldAt := func(perm string, areas []string) bool {
			if slices.Contains(me.Permissions[auth.All], perm) {
				return true
			}
			for _, a := range areas {
				if !slices.Contains(me.Permissions[a], perm) {
					return false
				}
			}
			return len(areas) > 0
		}
		for _, g := range want {
			for _, perm := range s.policy.RolePermissions(g.Role) {
				if !heldAt(perm, g.Areas) && !mutServer("grant_beyond_giver") {
					return c, ans, n, http.StatusForbidden, fmt.Sprintf("%s may not give the role %s: it allows %s, which %s does not hold", actor, g.Role, perm, actor)
				}
			}
		}
	}
	c = liveChange{V: liveChangeVersion, Name: name, OIDC: oidc, Reset: op == opReset,
		By: actor.String(), At: time.Now().UTC().Truncate(time.Second)}
	if !c.Reset {
		c.Grants, c.Base = toLive(want), toLive(manifest)
		if differs && op == opRevoke {
			c.Base = entry.Base // still the lesser: the manifest changed since
		}
	}
	n = s.foldLive(st, c, nil)
	// Someone must still be able to manage users afterwards: a revoke of the
	// last one would lock everyone out until the file is deleted on the box.
	// (The caller holds it now, so someone does before.)
	if op != opGrant && !s.someoneManagesUsers(n.layer) && !mutServer("revoke_last_users") {
		return c, ans, n, http.StatusConflict, "that would leave no one who may manage users (the users permission) on this controller: grant it to someone else first"
	}
	ans.Changed = true
	return c, ans, n, 0, ""
}

// liveChangeVersion is liveChange's form.
const liveChangeVersion = 1

// liveChange is one live change as it is applied: the name's whole grant
// list and the manifest's list it replaced (base), or a reset (the entry
// goes: the manifest's grants apply). On a redundant pair it travels in
// the operator log (oplog.KindGrants, livegrants_log.go). It names a
// person and roles, never a credential: the witness holds it too.
type liveChange struct {
	V      int               `json:"v"`
	Name   string            `json:"name"`
	OIDC   bool              `json:"oidc,omitempty"`
	Reset  bool              `json:"reset,omitempty"`
	Grants []users.LiveGrant `json:"grants,omitempty"`
	Base   []users.LiveGrant `json:"base,omitempty"`
	By     string            `json:"by"`
	At     time.Time         `json:"at"`
	// Prev is the log entry of the last live change the proposer's state
	// held (0: none). A change applies only on that state: two made at
	// once on the two controllers would otherwise each be computed without
	// the other, and the later could undo a revoke. The log decides, so
	// every copy agrees which applied.
	Prev uint64 `json:"prev"`
}

// liveNext is the state a live change gives.
type liveNext struct {
	file    *users.LiveGrants
	differ  map[string]liveDiffer
	invalid map[string]string
	layer   *auth.Live
}

func (n liveNext) set(oidc bool) map[string]users.LiveEntry {
	if oidc {
		return n.file.OIDC
	}
	return n.file.Users
}

// foldLive is st's state with c applied (seq: the log entry carrying it,
// 0 on a controller alone), held against this controller's manifest as a
// start holds the file (wireLiveGrants): the manifest's own grants leave
// no entry; an entry whose base is the manifest's applies; one whose base
// is not (the two controllers' manifests differ, mid-deploy) applies as
// the lesser of the two, and says so.
//
// A change the log carries (stamp) onto an entry this controller holds
// alone (made before the pair, or under a log history a person has since
// replaced) can only take from it: the entry keeps the grants both lists
// hold, stays this controller's alone, and the alarm stands until a reset
// settles it.
func (s *Server) foldLive(st *liveState, c liveChange, stamp *logStamp) liveNext {
	nf := cloneLiveFile(st.file)
	nset := nf.Users
	if c.OIDC {
		nset = nf.OIDC
	}
	key := grantsKey(c.OIDC, c.Name)
	ndiffer := maps.Clone(st.differ)
	delete(ndiffer, key) // a reset settles a difference
	var seq, hist uint64
	if stamp != nil {
		nf.Seq, nf.Hist = stamp.seq, stamp.hist
		seq, hist = stamp.seq, stamp.hist
		if !stamp.known {
			hist = 0 // shared by no history this controller knows
		}
		if old, had := nset[c.Name]; had && !c.Reset && !st.shared(old) && !mutServer("grants_alone_overwritten") {
			c.Grants, c.Base = intersectGrants(old.Grants, c.Grants), old.Base
			seq, hist = 0, 0
		}
	}
	if !c.Reset {
		want, base := fromLive(c.Grants), fromLive(c.Base)
		manifest := s.policy.ManifestGrants(c.OIDC, c.Name)
		if auth.SameGrants(want, manifest) && !mutServer("live_fold_keeps_manifest") {
			delete(nset, c.Name)
		} else {
			nset[c.Name] = users.LiveEntry{Grants: c.Grants, Base: c.Base, By: c.By, At: c.At, Seq: seq, Hist: hist}
			if !auth.SameGrants(base, manifest) && (!c.OIDC || s.policy.OIDC()) {
				ndiffer[key] = liveDiffer{Live: want, Manifest: manifest}
			}
		}
	} else {
		delete(nset, c.Name)
	}
	nl, ninvalid := s.compileLive(ndiffer, nf)
	return liveNext{file: nf, differ: ndiffer, invalid: ninvalid, layer: nl}
}

// logStamp is the log entry a change came in (seq) and the log history
// this controller applied it under (hist; known false when it does not
// know it yet: after its log history was replaced, until it reads the new
// one).
type logStamp struct {
	seq, hist uint64
	known     bool
}

// intersectGrants is the grants a and b both hold, exactly (a grant on
// other areas is not held): what a change may leave of an entry it can
// only take from.
func intersectGrants(a, b []users.LiveGrant) []users.LiveGrant {
	out := []users.LiveGrant{}
	for _, g := range a {
		for _, h := range b {
			if strings.EqualFold(g.Role, h.Role) && sameAreaSet(g.Areas, h.Areas) {
				out = append(out, g)
				break
			}
		}
	}
	return out
}

// shared reports whether e is on both controllers of a pair: the log
// carried it, under the log history this controller runs now. st.mu held.
func (st *liveState) shared(e users.LiveEntry) bool {
	if !st.logged || st.hist == nil {
		return false
	}
	cur, known := st.hist()
	return known && e.Seq != 0 && e.Hist == cur
}

// install puts n in service, st.mu held.
func (st *liveState) install(s *Server, n liveNext) {
	st.file, st.differ, st.invalid = n.file, n.differ, n.invalid
	s.policy.SetLive(n.layer)
	st.settle()
}

func liveName(oidc bool, name string) auth.Principal {
	if oidc {
		return auth.OIDC(name, nil)
	}
	return auth.User(name)
}

// someoneManagesUsers reports whether anyone could use the users
// permission under the live layer l (nil: the manifest's grants alone):
// NAUTILUS_TOKEN or a service token with a secret, a local user or OIDC
// name, or an OIDC group.
func (s *Server) someoneManagesUsers(l *auth.Live) bool {
	if s.authToken != "" && s.policy.HoldsWith(l, auth.Token, auth.Users) {
		return true
	}
	for name := range s.services {
		if s.policy.HoldsWith(l, auth.Service(name), auth.Users) {
			return true
		}
	}
	names, group := s.policy.NamesHolding(l, auth.Users)
	return len(names) > 0 || group
}

func resetArgs(oidc bool, name string) string {
	if oidc {
		return "--oidc " + name + " --host <controller>"
	}
	return name + " --host <controller>"
}

func cloneLiveFile(f *users.LiveGrants) *users.LiveGrants {
	out := &users.LiveGrants{Version: f.Version, Users: map[string]users.LiveEntry{}, OIDC: map[string]users.LiveEntry{}, Seq: f.Seq, Hist: f.Hist}
	for n, e := range f.Users {
		out.Users[n] = e
	}
	for n, e := range f.OIDC {
		out.OIDC[n] = e
	}
	return out
}

func sameAreaSet(a, b []string) bool {
	x, y := slices.Clone(a), slices.Clone(b)
	sort.Strings(x)
	sort.Strings(y)
	return slices.Equal(slices.Compact(x), slices.Compact(y))
}

// liveRow is one name in GET /api/auth/grants.
type liveRow struct {
	Principal string    `json:"principal"`
	Live      string    `json:"live"`
	Manifest  string    `json:"manifest"`
	Base      string    `json:"base"`
	By        string    `json:"by"`
	At        time.Time `json:"at"`
	// State: "live" (applies over the manifest), "differs" (the manifest
	// changed since: the lesser applies), "invalid" (names a role or area
	// the manifest does not declare: holds nothing), "inactive" (an OIDC
	// name on a controller without OIDC).
	State  string `json:"state"`
	Settle string `json:"settle,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// handleGrantsList answers GET /api/auth/grants: the names whose grants
// were changed live, and how each stands against the manifest.
func (s *Server) handleGrantsList(w http.ResponseWriter, r *http.Request) {
	if s.policy == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "this controller has no auth: block"})
		return
	}
	if code, msg := s.authorize(r, auth.Users, ""); code != 0 {
		writeJSON(w, code, map[string]string{"error": msg})
		return
	}
	out := struct {
		Unavailable string    `json:"unavailable,omitempty"`
		Names       []liveRow `json:"names"`
	}{Names: []liveRow{}}
	st := s.live
	if st == nil {
		writeJSON(w, http.StatusOK, out)
		return
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.err != nil {
		out.Unavailable = st.err.Error()
		writeJSON(w, http.StatusOK, out)
		return
	}
	for _, oidc := range []bool{false, true} {
		set := st.file.Users
		if oidc {
			set = st.file.OIDC
		}
		for name, e := range set {
			key := grantsKey(oidc, name)
			row := liveRow{Principal: key, Live: auth.GrantsText(fromLive(e.Grants)), Base: auth.GrantsText(fromLive(e.Base)),
				Manifest: auth.GrantsText(s.policy.ManifestGrants(oidc, name)), By: e.By, At: e.At, State: "live"}
			switch {
			case oidc && !s.policy.OIDC():
				row.State = "inactive"
			case st.invalid[key] != "":
				row.State, row.Reason = "invalid", st.invalid[key]
				row.Settle = settleHint(oidc, name)
			default:
				if _, ok := st.differ[key]; ok {
					row.State, row.Settle = "differs", settleHint(oidc, name)
				}
			}
			out.Names = append(out.Names, row)
		}
	}
	sort.Slice(out.Names, func(i, j int) bool { return out.Names[i].Principal < out.Names[j].Principal })
	writeJSON(w, http.StatusOK, out)
}
