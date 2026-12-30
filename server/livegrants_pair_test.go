package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/joyautomation/nautilus/auth"
	"github.com/joyautomation/nautilus/auth/users"
	"github.com/joyautomation/nautilus/leader"
	"github.com/joyautomation/nautilus/oplog"
)

// Live role changes on a redundant pair (#1568 PR 2): carried through the
// operator-intent log, applied on both controllers as they commit, kept by
// a start's replay over a wiped file, and never undone by a change planned
// on an older state.

type grantsPair struct {
	*pair
	gls  [2]*GrantsLog
	srvs [2]*Server
	dirs [2]string
	toks map[string]string

	mu   sync.Mutex
	seen []oplog.Entry // what controller b's log applied, in order
}

func newGrantsPair(t *testing.T) *grantsPair {
	t.Helper()
	p := &pair{}
	gp := &grantsPair{pair: p, toks: map[string]string{}}
	servers := make([]*httptest.Server, 3)
	for i := range servers {
		servers[i] = httptest.NewUnstartedServer(nil)
		p.urls[i] = "http://" + servers[i].Listener.Addr().String()
	}
	p.lead(0, 1)
	for i := 0; i < 3; i++ {
		apply := func(oplog.Entry) error { return nil } // the witness applies nothing
		if i < 2 {
			gl := NewGrantsLog()
			gp.gls[i] = gl
			apply = func(e oplog.Entry) error {
				if i == 1 {
					gp.mu.Lock()
					gp.seen = append(gp.seen, e)
					gp.mu.Unlock()
				}
				_, err := gl.Apply(e)
				return err
			}
		}
		n, err := oplog.New(oplog.Options{Self: p.urls[i], Peers: p.urls[:], Leadership: seat{p: p, self: p.urls[i]},
			Token: "t", Ephemeral: true, Apply: apply})
		if err != nil {
			t.Fatal(err)
		}
		if i < 2 {
			gp.gls[i].Attach(n)
		}
		p.nodes[i] = n
		p.gates[i] = &pairGate{h: n.Handler()}
		servers[i].Config.Handler = p.gates[i]
		servers[i].Start()
	}
	t.Cleanup(func() {
		for i := range servers {
			servers[i].Close()
			p.nodes[i].Close()
		}
	})
	if err := p.nodes[0].SyncLeader(t.Context()); err != nil {
		t.Fatal(err)
	}
	gp.dirs[0], gp.dirs[1] = t.TempDir(), t.TempDir()
	gp.srvs[0] = liveServer(t, gp.dirs[0], liveSettings(), gp.toks, gp.opts(0, gp.gls[0]))
	// the same users file on both, as a deploy puts it
	b, err := os.ReadFile(filepath.Join(gp.dirs[0], users.FileName))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gp.dirs[1], users.FileName), b, 0o600); err != nil {
		t.Fatal(err)
	}
	gp.srvs[1] = liveServer(t, gp.dirs[1], liveSettings(), gp.toks, gp.opts(1, gp.gls[1]))
	return gp
}

// hist is controller i's log history id.
func (gp *grantsPair) hist(i int) uint64 {
	own, _ := gp.nodes[i].History()
	return own.HistoryID
}

func (gp *grantsPair) opts(i int, gl *GrantsLog) Options {
	return Options{GrantsLog: gl, Cluster: fakeCluster{status: leader.Status{Mode: "quorum", Pod: []string{"a", "b"}[i], IsLeader: true}}}
}

// reads is the answer to GET /api/state with name's token.
func (gp *grantsPair) reads(t *testing.T, srv *Server, name string) int {
	t.Helper()
	return call(t, srv, "GET", "/api/state", "", bearer(gp.toks[name])).Code
}

func sessionsOf(srv *Server, key string) int {
	srv.sessions.mu.Lock()
	defer srv.sessions.mu.Unlock()
	k := 0
	for _, se := range srv.sessions.byHash {
		if se.key() == key {
			k++
		}
	}
	return k
}

func liveFileOf(t *testing.T, dir string) *users.LiveGrants {
	t.Helper()
	f, err := users.LoadLiveGrants(users.LiveGrantsPath(filepath.Join(dir, users.FileName)))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// THE pair test at the server's level: a revoke taken by the leader
// applies on the standby as it commits. Her token is refused there, her
// session there ends (journalled, with the session it ended), the
// standby's file holds the change with the log entry that carried it, and
// no alarm stands (both hold it). A change taken by the standby goes to
// the leader through the log and applies on both too.
func TestLiveRevokeOnAPairAppliesOnBothControllers(t *testing.T) {
	gp := newGrantsPair(t)
	a, b := gp.srvs[0], gp.srvs[1]
	signIn(t, b, "jsmith")
	if gp.reads(t, b, "jsmith") != http.StatusOK || sessionsOf(b, "user:jsmith") != 1 {
		t.Fatal("jsmith does not read on b before")
	}

	ans := callGrant(t, a, "revoke", `{"name":"jsmith","role":"operator"}`)
	if !ans.Changed || ans.Now != "none" || !ans.Live {
		t.Errorf("the revoke answered %+v", ans)
	}
	if code := gp.reads(t, a, "jsmith"); code != http.StatusForbidden {
		t.Errorf("jsmith reads on a after the revoke answered: %d", code)
	}
	gp.beat()
	eventually(t, "the standby refuses jsmith's token", func() bool { return gp.reads(t, b, "jsmith") == http.StatusForbidden })
	eventually(t, "jsmith's session on the standby ends", func() bool { return sessionsOf(b, "user:jsmith") == 0 })
	// the file is written apart from the log's apply path
	eventually(t, "the standby's live grants file to hold the revoke", func() bool {
		e, ok := liveFileOf(t, gp.dirs[1]).Users["jsmith"]
		return ok && e.Seq != 0 && e.Hist == gp.hist(1) && len(e.Grants) == 0 && e.By == "token"
	})
	// journalled apart from the log's apply path too
	eventually(t, "the standby journals the change it applied", func() bool {
		return journalled(b, "auth.grants-applied", "user:jsmith") != nil
	})
	eventually(t, "the standby journals the session it ended", func() bool {
		j := journalled(b, "auth.grants-sessions-ended", "user:jsmith")
		if j == nil {
			return false
		}
		list, _ := j.Detail["sessions"].([]map[string]any)
		return len(list) == 1 && len(list[0]["session"].(string)) == 12
	})
	if a.LiveGrantsTrouble() || b.LiveGrantsTrouble() {
		t.Errorf("an alarm stands for a change both controllers hold: a %v, b %v", a.LiveGrantsTrouble(), b.LiveGrantsTrouble())
	}

	// taken by the standby: forwarded to the leader, applied on both
	ans = callGrant(t, b, "grant", `{"name":"ghost","role":"viewer"}`)
	if !ans.Changed {
		t.Fatalf("the standby's grant answered %+v", ans)
	}
	if gp.reads(t, b, "ghost") != http.StatusOK {
		t.Error("the standby answered before it applied its own grant")
	}
	gp.beat()
	eventually(t, "the leader applies the standby's grant", func() bool { return gp.reads(t, a, "ghost") == http.StatusOK })
}

// Two changes planned on the same state (one on each controller, at once)
// both reach the log; the first applies on both, the second on neither, and
// its proposer says so (409). Without that, the grant planned before the
// revoke would put the revoked role back.
func TestLiveChangesPlannedOnTheSameStateApplyOnce(t *testing.T) {
	gp := newGrantsPair(t)
	a, b := gp.srvs[0], gp.srvs[1]
	v := gp.gls[1].Version()
	callGrant(t, a, "revoke", `{"name":"jsmith","role":"operator"}`)
	// b planned its change before the revoke reached it: jsmith an
	// operator, and a viewer as well
	late := liveChange{V: liveChangeVersion, Name: "jsmith", By: "token", Prev: v,
		Grants: toLive([]auth.Grant{{Role: auth.Operator, Areas: []string{"sp"}}, {Role: auth.Viewer}}),
		Base:   toLive([]auth.Grant{{Role: auth.Operator, Areas: []string{"sp"}}})}
	rec := httptest.NewRecorder()
	b.changeThroughLog(rec, httptest.NewRequest("POST", "/api/auth/grant", nil), gp.gls[1], late, grantAnswer{Principal: "user:jsmith"})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "came first") {
		t.Errorf("the late change answered %d %s, want 409", rec.Code, rec.Body)
	}
	gp.beat()
	for i, srv := range gp.srvs {
		eventually(t, "both apply the log", func() bool { return gp.gls[i].Version() == gp.gls[0].Version() })
		if code := gp.reads(t, srv, "jsmith"); code != http.StatusForbidden {
			t.Errorf("controller %d: the late grant undid the revoke (jsmith reads: %d)", i, code)
		}
	}
}

// A start replays the log over the live grants file: a wiped standby
// comes back with every change, a change that lost its race (above) still
// applies nowhere, and a history replaced by another keeps what the file
// holds (a revoke is never undone by that).
func TestLiveGrantsComeBackFromTheLogAtStart(t *testing.T) {
	gp := newGrantsPair(t)
	a := gp.srvs[0]
	callGrant(t, a, "revoke", `{"name":"jsmith","role":"operator"}`)
	callGrant(t, a, "grant", `{"name":"ghost","role":"viewer"}`)
	late := liveChange{V: liveChangeVersion, Name: "jsmith", By: "token", Prev: 0,
		Grants: toLive([]auth.Grant{{Role: auth.Engineer}}), Base: toLive([]auth.Grant{{Role: auth.Operator, Areas: []string{"sp"}}})}
	rec := httptest.NewRecorder()
	a.changeThroughLog(rec, httptest.NewRequest("POST", "/api/auth/grant", nil), gp.gls[0], late, grantAnswer{})
	if rec.Code != http.StatusConflict {
		t.Fatalf("the stale change answered %d %s", rec.Code, rec.Body)
	}
	gp.beat()
	eventually(t, "the standby applies all three", func() bool {
		gp.mu.Lock()
		defer gp.mu.Unlock()
		return len(gp.seen) >= 3
	})
	gp.mu.Lock()
	seen := append([]oplog.Entry(nil), gp.seen...)
	gp.mu.Unlock()
	eventually(t, "the standby's file to take all three", func() bool {
		f := liveFileOf(t, gp.dirs[1])
		_, ghost := f.Users["ghost"]
		return ghost && f.Seq == seen[len(seen)-2].Seq // the third applied nowhere
	})

	// controller b's disk wiped of its live grants, the controller started
	// again: its log replays before the server is up
	if err := os.Remove(users.LiveGrantsPath(filepath.Join(gp.dirs[1], users.FileName))); err != nil {
		t.Fatal(err)
	}
	gl := NewGrantsLog()
	gl.Attach(gp.nodes[1])
	for _, e := range seen {
		if _, err := gl.Apply(e); err != nil {
			t.Fatal(err)
		}
	}
	b := liveServer(t, gp.dirs[1], liveSettings(), gp.toks, gp.opts(1, gl))
	if code := gp.reads(t, b, "jsmith"); code != http.StatusForbidden {
		t.Errorf("after the replay jsmith reads: %d", code)
	}
	if code := gp.reads(t, b, "ghost"); code != http.StatusOK {
		t.Errorf("after the replay ghost does not read: %d", code)
	}
	f := liveFileOf(t, gp.dirs[1])
	if e, ok := f.Users["jsmith"]; !ok || len(e.Grants) != 0 || e.Seq == 0 {
		t.Errorf("the replay did not write the file again: %+v", f.Users)
	}
	if b.LiveGrantsTrouble() {
		t.Error("an alarm stands after the replay")
	}

	// a replaced history starts over at 0; the file keeps the revoke, and
	// a start with nothing to replay holds it
	gl.EndSuperseded()
	if gl.Version() != 0 {
		t.Errorf("version after a replaced history: %d", gl.Version())
	}
	b2 := liveServer(t, gp.dirs[1], liveSettings(), gp.toks, gp.opts(1, NewGrantsLog()))
	if code := gp.reads(t, b2, "jsmith"); code != http.StatusForbidden {
		t.Errorf("a replaced history brought jsmith back: %d", code)
	}
}

// A change waits for the other controller's build (it would keep the
// entry without applying it, and a takeover there would undo it): a
// revoke as much as a grant, and nothing is proposed. A copy that cannot
// count a majority refuses with the acknowledgements' reason.
func TestLiveChangeOnAPairWaitsForBothAndAMajority(t *testing.T) {
	gp := newGrantsPair(t)
	a := gp.srvs[0]
	gp.gls[0].SetPeers(func() string { return "the other controller runs a build that does not apply live role changes" })
	before := gp.nodes[0].Commit()
	for _, op := range []string{"revoke", "grant"} {
		rec := call(t, a, "POST", "/api/auth/"+op, `{"name":"jsmith","role":"viewer"}`, bearer(liveAdmin), asJSON)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "does not apply live role changes") {
			t.Errorf("%s with an older peer: %d %s", op, rec.Code, rec.Body)
		}
	}
	if gp.nodes[0].Commit() != before {
		t.Error("a refused change was proposed")
	}
	gp.gls[0].SetPeers(func() string { return "" })

	gp.gates[1].down.Store(true)
	gp.gates[2].down.Store(true)
	for i := 0; i < 3; i++ {
		gp.nodes[0].Ping(context.Background())
	}
	rec := call(t, a, "POST", "/api/auth/revoke", `{"name":"jsmith","role":"operator"}`, bearer(liveAdmin), asJSON)
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get(outcomeHeader) != "refused" {
		t.Errorf("a revoke without a majority: %d %q %s", rec.Code, rec.Header().Get(outcomeHeader), rec.Body)
	}
	if code := gp.reads(t, a, "jsmith"); code != http.StatusOK {
		t.Errorf("a refused revoke applied: %d", code)
	}
}

// A live entry made on a controller alone, before it was a pair, is not
// on its partner: the alarm stands for it until it is settled, though the
// pair carries changes through its log.
func TestAPairRaisesTheAlarmForAChangeMadeAlone(t *testing.T) {
	gp := newGrantsPair(t)
	writeLive(t, gp.dirs[1], &users.LiveGrants{Users: map[string]users.LiveEntry{
		"ghost": {Grants: []users.LiveGrant{{Role: "viewer"}}},
	}})
	b := liveServer(t, gp.dirs[1], liveSettings(), gp.toks, gp.opts(1, NewGrantsLog()))
	if !b.LiveGrantsTrouble() {
		t.Error("no alarm for a live entry its partner may not hold")
	}
}

// A change back to the manifest's grants leaves no live entry: the name
// holds the manifest's again, and nothing is left to settle.
func TestLiveGrantsDropWhenBackToTheManifest(t *testing.T) {
	toks := map[string]string{}
	dir := t.TempDir()
	srv := liveServer(t, dir, liveSettings(), toks, Options{})
	if a := callGrant(t, srv, "grant", `{"name":"jsmith","role":"viewer"}`); !a.Live {
		t.Fatalf("the grant answered %+v", a)
	}
	if a := callGrant(t, srv, "revoke", `{"name":"jsmith","role":"viewer"}`); !a.Changed || a.Live {
		t.Errorf("the revoke back to the manifest answered %+v", a)
	}
	if _, ok := liveFileOf(t, dir).Users["jsmith"]; ok {
		t.Error("the file keeps an entry equal to the manifest")
	}
}

// Mid-deploy, the two controllers' manifests differ. A change applies as
// it was resolved where it was taken, held against each controller's own
// manifest: where the manifest is not the change's base, the lesser of the
// two applies and the alarm says so.
func TestLiveChangeOnAPairMidDeployTakesTheLesser(t *testing.T) {
	gp := newGrantsPair(t)
	// b already runs the next manifest: jsmith a viewer there
	next := liveSettings()
	next.Users["jsmith"] = []auth.Grant{{Role: auth.Viewer}}
	b := liveServer(t, gp.dirs[1], next, gp.toks, gp.opts(1, gp.gls[1]))
	gp.gls[1].mu.Lock()
	gp.gls[1].srv = b
	gp.gls[1].mu.Unlock()
	callGrant(t, gp.srvs[0], "grant", `{"name":"jsmith","role":"engineer"}`)
	gp.beat()
	eventually(t, "b applies it", func() bool { return gp.gls[1].Version() == gp.gls[0].Version() })
	// the lesser of [operator on sp, engineer] and [viewer]: she reads, and
	// writes nothing
	if code := gp.reads(t, b, "jsmith"); code != http.StatusOK {
		t.Errorf("on b jsmith does not read: %d", code)
	}
	if rec := call(t, b, "POST", "/api/tags", `{"name":"SP","value":70}`, bearer(gp.toks["jsmith"])); rec.Code != http.StatusForbidden {
		t.Errorf("on b jsmith writes with more than the lesser: %d %s", rec.Code, rec.Body)
	}
	if !b.LiveGrantsTrouble() {
		t.Error("no alarm on b for a change its manifest does not match")
	}
}

// grantsEntry is a committed live change as the log hands it to Apply.
func grantsEntry(t *testing.T, seq uint64, origin string, c liveChange) oplog.Entry {
	t.Helper()
	b, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	return oplog.Entry{Seq: seq, Term: 1, Kind: oplog.KindGrants, Value: b, By: c.By, Origin: origin}
}

// jsmithGrant is a change giving jsmith an operator's role over sp and a
// viewer's, planned on version prev.
func jsmithGrant(prev uint64) liveChange {
	return liveChange{V: liveChangeVersion, Name: "jsmith", By: "token", Prev: prev,
		Grants: toLive([]auth.Grant{{Role: auth.Operator, Areas: []string{"sp"}}, {Role: auth.Viewer}}),
		Base:   toLive([]auth.Grant{{Role: auth.Operator, Areas: []string{"sp"}}})}
}

// A log history replaced by another (a person accepted a log's loss) can
// never undo a revoke the file holds: every entry is this controller's
// alone from then (the alarm stands), a change the new history carries
// onto one can only take from it, and a reset settles it. The same holds at
// a start on a file written under the older history.
func TestAReplacedLogHistoryNeverUndoesARevoke(t *testing.T) {
	gp := newGrantsPair(t)
	a, b := gp.srvs[0], gp.srvs[1]
	callGrant(t, a, "revoke", `{"name":"jsmith","role":"operator"}`)
	gp.beat()
	eventually(t, "b applies the revoke", func() bool { return gp.reads(t, b, "jsmith") == http.StatusForbidden })
	if b.LiveGrantsTrouble() {
		t.Fatal("an alarm stands before the history changed")
	}

	// b's log is emptied (another box identity: the new log's history may
	// well carry the id the entries already do) and its changes start again
	// at version 0
	gl := gp.gls[1]
	gl.EndSuperseded()
	eventually(t, "the alarm for the entry b now holds alone", func() bool { return b.LiveGrantsTrouble() })
	// the new history carries an older grant of jsmith's
	if _, err := gl.Apply(grantsEntry(t, 1, gp.urls[0], jsmithGrant(0))); err != nil {
		t.Fatal(err)
	}
	if code := gp.reads(t, b, "jsmith"); code != http.StatusForbidden {
		t.Errorf("the replaced history's grant undid the revoke: jsmith reads %d", code)
	}
	if !b.LiveGrantsTrouble() {
		t.Error("the alarm went though the entry is still b's alone")
	}
	// a reset through the log settles it: the manifest's, shared again
	reset := liveChange{V: liveChangeVersion, Name: "jsmith", By: "token", Reset: true, Prev: 1}
	if _, err := gl.Apply(grantsEntry(t, 2, gp.urls[0], reset)); err != nil {
		t.Fatal(err)
	}
	if code := gp.reads(t, b, "jsmith"); code != http.StatusOK || b.LiveGrantsTrouble() {
		t.Errorf("after the reset: jsmith reads %d, alarm %v", code, b.LiveGrantsTrouble())
	}

	// at a start: a file written under an older history, and a replay of
	// the new history's older grant
	b.live.saved() // a save still owed would go over the file written here
	writeLive(t, gp.dirs[1], &users.LiveGrants{Seq: 9, Hist: gp.hist(1) + 7, Users: map[string]users.LiveEntry{
		"jsmith": {Grants: []users.LiveGrant{}, Base: toLive([]auth.Grant{{Role: auth.Operator, Areas: []string{"sp"}}}), Seq: 9, Hist: gp.hist(1) + 7},
	}})
	gl2 := NewGrantsLog()
	gl2.Attach(gp.nodes[1])
	if _, err := gl2.Apply(grantsEntry(t, 1, gp.urls[0], jsmithGrant(0))); err != nil {
		t.Fatal(err)
	}
	b2 := liveServer(t, gp.dirs[1], liveSettings(), gp.toks, gp.opts(1, gl2))
	if code := gp.reads(t, b2, "jsmith"); code != http.StatusForbidden {
		t.Errorf("at a start, the new history's grant undid the older history's revoke: jsmith reads %d", code)
	}
	if !b2.LiveGrantsTrouble() {
		t.Error("no alarm at a start for an entry of a replaced history")
	}
}

// A start whose log is behind its file (a crash after the file was written
// and before the log kept its commit) never folds an older change over a
// newer one of the same history.
func TestAStartNeverFoldsAnOlderChangeOverTheFile(t *testing.T) {
	gp := newGrantsPair(t)
	h := gp.hist(1)
	writeLive(t, gp.dirs[1], &users.LiveGrants{Seq: 3, Hist: h, Users: map[string]users.LiveEntry{
		"jsmith": {Grants: []users.LiveGrant{}, Base: toLive([]auth.Grant{{Role: auth.Operator, Areas: []string{"sp"}}}), Seq: 3, Hist: h},
	}})
	gl := NewGrantsLog()
	gl.Attach(gp.nodes[1])
	if _, err := gl.Apply(grantsEntry(t, 1, gp.urls[0], jsmithGrant(0))); err != nil {
		t.Fatal(err)
	}
	b := liveServer(t, gp.dirs[1], liveSettings(), gp.toks, gp.opts(1, gl))
	if code := gp.reads(t, b, "jsmith"); code != http.StatusForbidden {
		t.Errorf("the replay's older grant went over the file's revoke: jsmith reads %d", code)
	}
	// and the log's catch-up of that same older entry, once running
	gl.mu.Lock()
	gl.version = 0
	gl.mu.Unlock()
	if _, err := gl.Apply(grantsEntry(t, 2, gp.urls[0], jsmithGrant(0))); err != nil {
		t.Fatal(err)
	}
	if code := gp.reads(t, b, "jsmith"); code != http.StatusForbidden {
		t.Errorf("the catch-up's older grant went over the file's revoke: jsmith reads %d", code)
	}
}

// A grant or revoke on a name whose entry this controller holds alone is
// refused (it would carry that list to the other controller); a reset,
// through the log, settles it on both.
func TestAChangeOnANameHeldAloneWaitsForAReset(t *testing.T) {
	gp := newGrantsPair(t)
	writeLive(t, gp.dirs[0], &users.LiveGrants{Users: map[string]users.LiveEntry{
		"jsmith": {Grants: toLive([]auth.Grant{{Role: auth.Operator, Areas: []string{"sp"}}, {Role: auth.Engineer}}),
			Base: toLive([]auth.Grant{{Role: auth.Operator, Areas: []string{"sp"}}})},
	}})
	gl := NewGrantsLog()
	gl.Attach(gp.nodes[0])
	gl.mu.Lock()
	gl.version = gp.gls[0].Version()
	gl.mu.Unlock()
	a := liveServer(t, gp.dirs[0], liveSettings(), gp.toks, gp.opts(0, gl))
	rec := call(t, a, "POST", "/api/auth/revoke", `{"name":"jsmith","role":"operator","areas":["sp"]}`, bearer(liveAdmin), asJSON)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "on this controller alone") {
		t.Errorf("a revoke on a name held alone: %d %s", rec.Code, rec.Body)
	}
	if !a.LiveGrantsTrouble() {
		t.Error("no alarm for the entry held alone")
	}
}

// Only a change that applied resolves an "outcome unknown": one that lost
// to an earlier change applied nowhere, and is never journalled as
// committed.
func TestOnlyAnAppliedChangeResolvesAnUnknownOutcome(t *testing.T) {
	gp := newGrantsPair(t)
	gl := gp.gls[0]
	var told []uint64
	gl.observe(func(e oplog.Entry) { told = append(told, e.Seq) })
	v := gl.Version()
	if _, err := gl.Apply(grantsEntry(t, 100, gp.urls[0], jsmithGrant(v+99))); err != nil { // lost: wrong Prev
		t.Fatal(err)
	}
	if len(told) != 0 {
		t.Errorf("a change that applied nowhere was told as committed: %v", told)
	}
	if _, err := gl.Apply(grantsEntry(t, 101, gp.urls[0], jsmithGrant(v))); err != nil {
		t.Fatal(err)
	}
	if len(told) != 1 || told[0] != 101 {
		t.Errorf("the change that applied: told %v", told)
	}
}

// histBus is a log whose history id the test sets: a person's vouch on this
// copy starts a new history in place, keeping its log.
type histBus struct {
	*oplog.Node
	mu sync.Mutex
	id uint64
}

func (h *histBus) History() (own, to oplog.Lineage) {
	own, to = h.Node.History()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.id != 0 {
		own.HistoryID = h.id
	}
	return own, to
}

// A vouch on a controller starts a new log history in place, and that
// controller keeps its log: the live changes it holds stay on both
// controllers (no alarm, no refusal), before its restart and after.
func TestAVouchThatKeepsTheLogKeepsTheLiveChangesShared(t *testing.T) {
	gp := newGrantsPair(t)
	a, b := gp.srvs[0], gp.srvs[1]
	callGrant(t, a, "revoke", `{"name":"jsmith","role":"operator"}`)
	gp.beat()
	eventually(t, "b applies the revoke", func() bool { return gp.reads(t, b, "jsmith") == http.StatusForbidden })
	hb := &histBus{Node: gp.nodes[1]}
	gp.gls[1].Attach(hb)
	hb.mu.Lock()
	hb.id = gp.hist(1) + 1000 // the vouch's new history
	hb.mu.Unlock()
	gp.gls[1].Refresh()
	if b.LiveGrantsTrouble() {
		t.Error("an alarm after a vouch that kept the log")
	}
	eventually(t, "the file restamped", func() bool {
		f := liveFileOf(t, gp.dirs[1])
		return f.Hist == hb.id && f.Users["jsmith"].Hist == hb.id
	})
	// b restarted under the new history: the same, and it takes a change
	gl := NewGrantsLog()
	gl.Attach(hb)
	b2 := liveServer(t, gp.dirs[1], liveSettings(), gp.toks, gp.opts(1, gl))
	if b2.LiveGrantsTrouble() {
		t.Error("after a restart under the vouch's history, an alarm stands for a change the log carries")
	}
	if code := gp.reads(t, b2, "jsmith"); code != http.StatusForbidden {
		t.Errorf("after the restart jsmith reads: %d", code)
	}
}

// The one way a controller's log history id changes in process with its
// log replaced, not kept: Rebind finds the log belongs to another box
// identity, moves it aside, starts empty under history 0 and calls
// OnEmptied, under the node's lock, before anything else reads the new
// history (oplog.Node.Rebind; pairrun wires OnEmptied to EndSuperseded).
// A supersede in process only records the newer history for the next start
// (learnHistoryLocked: ResetInPlace is the witness's alone), and a vouch
// keeps its log (TestAVouchThatKeepsTheLogKeepsTheLiveChangesShared). So
// after a Rebind, Refresh must not restamp the old history's entries as
// the new one's: they are held alone, and a change the new log carries can
// only take from them.
func TestALogEmptiedInProcessHoldsTheLiveChangesAlone(t *testing.T) {
	dir := t.TempDir()
	file, mark := filepath.Join(dir, "oplog.jsonl"), filepath.Join(dir, "oplog.mark")
	// the log another box identity left: a history a person once started (id 77)
	mb, _ := json.Marshal(oplog.Mark{Identity: "box-old", Lineage: oplog.Lineage{History: 1, HistoryID: 77}})
	if err := os.WriteFile(mark, mb, 0o600); err != nil {
		t.Fatal(err)
	}
	gl := NewGrantsLog()
	n, err := oplog.New(oplog.Options{Self: "http://self", File: file, Mark: mark, Identity: "box-old", Pending: true, // opened under the mark's identity until the box reads, as pairrun's logIdentity does
		Apply: func(e oplog.Entry) error { _, err := gl.Apply(e); return err }, OnEmptied: gl.EndSuperseded})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { n.Close() })
	gl.Attach(n)
	if own, _ := n.History(); own.HistoryID != 77 {
		t.Fatalf("the log's history before the rebind: %+v", own)
	}
	toks := map[string]string{}
	srvDir := t.TempDir()
	srv := liveServer(t, srvDir, liveSettings(), toks, Options{GrantsLog: gl, Cluster: fakeCluster{status: leader.Status{Mode: "quorum", Pod: "a", IsLeader: true}}})
	reads := func() int { return call(t, srv, "GET", "/api/state", "", bearer(toks["jsmith"])).Code }
	// a revoke the old history carried
	revoke := liveChange{V: liveChangeVersion, Name: "jsmith", By: "token", Prev: 0, Grants: []users.LiveGrant{},
		Base: toLive([]auth.Grant{{Role: auth.Operator, Areas: []string{"sp"}}})}
	if _, err := gl.Apply(grantsEntry(t, 5, "http://other", revoke)); err != nil {
		t.Fatal(err)
	}
	if reads() != http.StatusForbidden || srv.LiveGrantsTrouble() {
		t.Fatalf("before the rebind: jsmith reads %d, alarm %v", reads(), srv.LiveGrantsTrouble())
	}

	if err := n.Rebind("box-new", "placeholder"); err != nil {
		t.Fatal(err)
	}
	if own, _ := n.History(); own.HistoryID != 0 {
		t.Fatalf("the log's history after the rebind: %+v", own)
	}
	gl.Refresh() // the log loop's next tick
	eventually(t, "the entry held alone after the rebind (alarm)", func() bool {
		srv.live.mu.Lock()
		srv.live.settle()
		srv.live.mu.Unlock()
		return srv.LiveGrantsTrouble()
	})
	gl.Refresh() // and again, once the history was read anew: still alone
	srv.live.mu.Lock()
	srv.live.settle()
	srv.live.mu.Unlock()
	if !srv.LiveGrantsTrouble() {
		t.Error("a later Refresh restamped the old history's entry as shared")
	}
	// the new log carries an older grant: it can only take from the entry
	if _, err := gl.Apply(grantsEntry(t, 1, "http://other", jsmithGrant(0))); err != nil {
		t.Fatal(err)
	}
	if code := reads(); code != http.StatusForbidden {
		t.Errorf("after the rebind the new log's grant undid the revoke: jsmith reads %d", code)
	}
}
