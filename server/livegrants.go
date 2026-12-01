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
// A redundant controller refuses a live change for now: its partner would
// not see it, and a takeover would bring a revoked grant back.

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
	st := &liveState{path: path, differ: map[string]liveDiffer{}, invalid: map[string]string{}, paired: s.cluster != nil}
	s.live = st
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
	dropped := false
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
	if st.paired && len(f.Users)+len(f.OIDC) > 0 {
		slog.Error("live grants: this controller is redundant and holds role changes made on it alone; its partner may not hold them. Settle each with naut auth reset <name> --host (the manifest's), then deploy the manifest to both", "file", path)
	}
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
	st.trouble.Store(st.err != nil || len(st.differ) > 0 || len(st.invalid) > 0 || st.paired && st.file != nil && len(st.file.Users)+len(st.file.OIDC) > 0)
}

// LiveGrantsTrouble reports whether the nautilus.live-grants system alarm
// stands: the live grants file cannot be read, a name's live grants and
// manifest differ or name what the manifest no longer declares, or a
// redundant controller holds live grants its partner may not.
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
	case s.cluster != nil && !reset:
		return http.StatusConflict, "a redundant controller does not take a live role change yet (its partner would not see it): change the grants in the project's nautilus.yaml and deploy it to both"
	case oidc && !s.policy.OIDC():
		return http.StatusConflict, "this controller signs no one in with OIDC (no auth.oidc)"
	}
	if err := s.live.err; err != nil {
		return http.StatusServiceUnavailable, "the live grants file cannot be read, so no local user or OIDC name holds a role: fix it (" + err.Error() + ") and restart"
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
// answer.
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
	defer st.mu.Unlock()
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
	if why := st.invalid[key]; why != "" && op != opReset {
		writeJSON(w, http.StatusConflict, map[string]string{"error": fmt.Sprintf("%s holds nothing: its live grants name what the manifest does not declare (%s). Settle it first: naut auth reset %s", key, why, resetArgs(oidc, name))})
		return
	}
	if differs && op == opGrant {
		writeJSON(w, http.StatusConflict, map[string]string{"error": fmt.Sprintf("%s's live grants (%s) and the manifest's (%s) differ, so the lesser applies: settle it first with naut auth reset %s (the manifest's), then grant", key, auth.GrantsText(cur), auth.GrantsText(manifest), resetArgs(oidc, name))})
		return
	}
	pr := auth.User(name)
	if oidc {
		pr = auth.OIDC(name, nil)
	}
	was := s.policy.Describe(pr)
	var want []auth.Grant
	if op == opReset {
		if !had {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": fmt.Sprintf("%s: %v here; it holds the manifest's %s", key, errNoLiveEntry, auth.GrantsText(manifest))})
			return
		}
		want = manifest
	} else {
		var err error
		if want, err = next(cur); err != nil {
			writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
			return
		}
	}
	ans := grantAnswer{Principal: key, Was: auth.GrantsText(cur), Now: auth.GrantsText(want), Manifest: auth.GrantsText(manifest)}
	if auth.SameGrants(cur, want) && op != opReset {
		ans.Live = had
		writeJSON(w, http.StatusOK, ans) // nothing to change
		return
	}
	check := map[string]auth.LiveEntry{name: {Grants: want}}
	var err error
	if oidc {
		_, err = s.policy.CompileLive(nil, check)
	} else {
		_, err = s.policy.CompileLive(check, nil)
	}
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	// A grant gives only what the giver holds: the users permission is not
	// a way to an administrator's role.
	if op == opGrant {
		actor := s.actorOf(r).pr
		for _, g := range want {
			for _, perm := range s.policy.RolePermissions(g.Role) {
				if !s.policy.Holds(actor, perm) && !mutServer("grant_beyond_giver") {
					writeJSON(w, http.StatusForbidden, map[string]string{"error": fmt.Sprintf("%s may not give the role %s: it allows %s, which %s does not hold", actor, g.Role, perm, actor)})
					return
				}
			}
		}
	}
	// The file as it will be, and the layer it gives.
	nf := cloneLiveFile(st.file)
	nset := nf.Users
	if oidc {
		nset = nf.OIDC
	}
	keepDiffer := differs && op == opRevoke
	if auth.SameGrants(want, manifest) && !keepDiffer {
		delete(nset, name)
	} else {
		base := toLive(manifest)
		if keepDiffer {
			base = entry.Base // still the lesser: the manifest changed since
		}
		nset[name] = users.LiveEntry{Grants: toLive(want), Base: base, By: s.actorOf(r).pr.String(), At: time.Now().UTC().Truncate(time.Second)}
	}
	ndiffer := maps.Clone(st.differ)
	if keepDiffer {
		ndiffer[key] = liveDiffer{Live: want, Manifest: manifest}
	} else {
		delete(ndiffer, key) // a reset settles a difference
	}
	nl, ninvalid := s.compileLive(ndiffer, nf)
	// Someone must still be able to manage users afterwards: a revoke of the
	// last one would lock everyone out until the file is deleted on the box.
	// (The caller holds it now, so someone does before.)
	if op != opGrant && !s.someoneManagesUsers(nl) && !mutServer("revoke_last_users") {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "that would leave no one who may manage users (the users permission) on this controller: grant it to someone else first"})
		return
	}
	if err := users.SaveLiveGrants(st.path, nf); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "the live grants file could not be written, so nothing changed: " + err.Error()})
		return
	}
	st.file, st.differ, st.invalid = nf, ndiffer, ninvalid
	s.policy.SetLive(nl)
	st.settle()
	ans.Changed = true
	_, ans.Live = nset[name]
	if auth.Lost(was, s.policy.Describe(pr)) {
		if s.sessions != nil && !mutServer("revoke_keeps_sessions") {
			ans.SessionsEnded = s.sessions.endPrincipal(key)
		}
	}
	s.grantsWake.fire()
	writeJSON(w, http.StatusOK, ans)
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
	out := &users.LiveGrants{Version: f.Version, Users: map[string]users.LiveEntry{}, OIDC: map[string]users.LiveEntry{}}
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
