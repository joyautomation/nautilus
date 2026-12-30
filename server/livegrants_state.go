package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/joyautomation/nautilus/auth"
	"github.com/joyautomation/nautilus/auth/users"
)

// liveState is the role grants changed on the running controller (#1568,
// livegrants.go): nil in the browser build and on a controller with no
// users file in service.
type liveState struct {
	mu   sync.Mutex
	path string
	file *users.LiveGrants // what is in service; nil while err is set
	// err is why the file could not be read at start: then no local user
	// and no OIDC name holds anything, until it is fixed and the
	// controller restarted.
	err error
	// differ are the names whose manifest changed in git since their live
	// edit (neither the live grants nor the base): the lesser applies
	// until someone settles it.
	differ map[string]liveDiffer
	// invalid are the names whose live grants name a role or area the
	// manifest no longer declares: they hold nothing.
	invalid map[string]string
	// paired: a redundant controller, whose partner does not see live
	// changes: it takes only a reset, and a live entry raises the alarm.
	paired bool
	// logged: a pair whose operator log carries live changes to both
	// (livegrants_log.go); only an entry no log entry carried raises the
	// alarm then.
	logged bool
	// hist is the log history this controller runs now (logged only):
	// known false until it is read.
	hist func() (uint64, bool)
	// pending is the file a save has yet to write (save); saveMu keeps
	// the writes one at a time.
	pending *users.LiveGrants
	saveMu  sync.Mutex
	// owed is the saves not yet written, for a stop to wait for
	// (flushLiveGrants).
	owed owedEntries
	// trouble is settle's verdict, read by the alarm without the lock.
	trouble atomic.Bool
}

// liveDiffer is one name whose live grants and manifest differ.
type liveDiffer struct {
	Live     []auth.Grant
	Manifest []auth.Grant
}

// wake is told when grants change: an open stream or camera view
// re-checks at once instead of at its next second.
type wake struct {
	mu sync.Mutex
	ch chan struct{}
}

// C is closed at the next fire.
func (w *wake) C() <-chan struct{} {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.ch == nil {
		w.ch = make(chan struct{})
	}
	return w.ch
}

func (w *wake) fire() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.ch != nil {
		close(w.ch)
		w.ch = nil
	}
}

func grantsKey(oidc bool, name string) string {
	if oidc {
		return "oidc:" + name
	}
	return "user:" + name
}

// grantRequest is a live grant, revoke or reset.
type grantRequest struct {
	Name  string   `json:"name"`
	OIDC  bool     `json:"oidc"`
	Role  string   `json:"role"`
	Areas []string `json:"areas"`
}

// grantAnswer is what a live change did.
type grantAnswer struct {
	Principal string `json:"principal"`
	Changed   bool   `json:"changed"`
	Was       string `json:"was"`
	Now       string `json:"now"`
	Manifest  string `json:"manifest"`
	// Live: the name's grants now differ from the manifest's, kept in the
	// live grants file until the manifest says the same.
	Live          bool `json:"live"`
	SessionsEnded int  `json:"sessionsEnded"`
}

func grantTarget(_ *http.Request, body []byte) auditTarget {
	var req grantRequest
	// as the handler reads it: the first JSON value, whatever follows
	_ = json.NewDecoder(bytes.NewReader(body)).Decode(&req)
	name := strings.ToLower(strings.TrimSpace(req.Name))
	d := map[string]any{}
	if req.Role != "" {
		d["role"] = req.Role
	}
	if len(req.Areas) > 0 {
		d["areas"] = req.Areas
	}
	return auditTarget{target: grantsKey(req.OIDC, name), detail: d,
		answered: func(b []byte) any {
			var a grantAnswer
			_ = json.Unmarshal(b, &a)
			return map[string]any{"was": a.Was, "now": a.Now, "changed": a.Changed, "sessionsEnded": a.SessionsEnded}
		}}
}
