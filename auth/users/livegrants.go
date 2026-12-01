package users

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// LiveGrantsName is the file beside the users file that holds the role
// grants changed on the running controller (#1568: naut auth grant and
// revoke apply at once, without a restart). The controller is its only
// writer. A file of its own, as the pins are (pins.go): users.json is read
// strictly by older builds.
const LiveGrantsName = "live-grants.json"

// LiveGrantsPath is the live grants file's path, beside the users file at
// path.
func LiveGrantsPath(path string) string { return filepath.Join(filepath.Dir(path), LiveGrantsName) }

// LiveGrants is the live grants file: by name, the grants a local user
// (Users) or an OIDC name (OIDC) holds over what the manifest says.
type LiveGrants struct {
	Version int                  `json:"version"`
	Users   map[string]LiveEntry `json:"users"`
	OIDC    map[string]LiveEntry `json:"oidc"`
	// Seq and Hist, on a redundant pair, are the last operator-intent log
	// entry applied to this file and its log history: a start's replay
	// never folds an older change over what the file already holds.
	Seq  uint64 `json:"seq,omitempty"`
	Hist uint64 `json:"hist,omitempty,string"`
}

// LiveEntry is one name's live grants.
type LiveEntry struct {
	// Grants is the name's whole grant list; empty is revoked.
	Grants []LiveGrant `json:"grants"`
	// Base is what the manifest gave the name when this entry was set: a
	// later start tells a stale manifest (still Base) from one changed in
	// git since (neither Base nor Grants).
	Base []LiveGrant `json:"base"`
	By   string      `json:"by"`
	At   time.Time   `json:"at"`
	// Seq is the operator-intent log entry that carried it, on a
	// redundant pair (both controllers hold it); 0 when it was made on
	// this controller alone. Hist is the log history (oplog.Lineage's
	// HistoryID) it was applied under: after a person accepted a log's
	// loss, an entry of the older history is this controller's alone.
	Seq  uint64 `json:"seq,omitempty"`
	Hist uint64 `json:"hist,omitempty,string"`
}

// LiveGrant is one grant: a role, over the whole controller or areas.
type LiveGrant struct {
	Role  string   `json:"role"`
	Areas []string `json:"areas,omitempty"`
}

// LoadLiveGrants reads the live grants file at path, checked as the users
// file is (mode, owner, no symlink); an absent one is empty.
func LoadLiveGrants(path string) (*LiveGrants, error) {
	if err := checkSide(path); err != nil {
		return nil, err
	}
	var g LiveGrants
	err := readStrict(path, &g, func() int { return g.Version })
	if errors.Is(err, os.ErrNotExist) {
		return &LiveGrants{Version: version, Users: map[string]LiveEntry{}, OIDC: map[string]LiveEntry{}}, nil
	}
	if err != nil {
		return nil, err
	}
	if g.Users == nil {
		g.Users = map[string]LiveEntry{}
	}
	if g.OIDC == nil {
		g.OIDC = map[string]LiveEntry{}
	}
	for _, set := range []map[string]LiveEntry{g.Users, g.OIDC} {
		for n, e := range set {
			if err := sideName(n); err != nil {
				return nil, fmt.Errorf("%s: %w", path, err)
			}
			for _, gr := range append(append([]LiveGrant{}, e.Grants...), e.Base...) {
				if err := sideName(strings.ToLower(gr.Role)); err != nil {
					return nil, fmt.Errorf("%s: the entry of %q: %w", path, n, err)
				}
				for _, a := range gr.Areas {
					if err := sideName(strings.ToLower(a)); err != nil {
						return nil, fmt.Errorf("%s: the entry of %q: %w", path, n, err)
					}
				}
			}
		}
	}
	return &g, nil
}

// SaveLiveGrants writes g to path under the users lock, as the users file
// is written: atomically, mode 0600.
func SaveLiveGrants(path string, g *LiveGrants) error {
	return locked(filepath.Dir(path), path, func() error {
		out := *g
		out.Version = version
		for _, set := range []map[string]LiveEntry{out.Users, out.OIDC} {
			for n, e := range set {
				// [] rather than null: a revoked name's list is empty, not absent
				if e.Grants == nil {
					e.Grants = []LiveGrant{}
				}
				if e.Base == nil {
					e.Base = []LiveGrant{}
				}
				set[n] = e
			}
		}
		if out.Users == nil {
			out.Users = map[string]LiveEntry{}
		}
		if out.OIDC == nil {
			out.OIDC = map[string]LiveEntry{}
		}
		return saveJSON(path, &out)
	})
}
