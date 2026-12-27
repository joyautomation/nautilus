package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/joyautomation/nautilus/logix/deploy"
	"github.com/joyautomation/nautilus/logix/facade"
)

// A deploy from a terminal leaves a mark for a naut logix serve of the same
// project, which watches the controller for code changed elsewhere and must
// not take this one for that (logix/facade/codewatch.go). logix-pulled.json
// cannot tell it: it is written once the deploy is verified, often a minute
// after the controller changed, and not at all when it says the same.
//
// The mark is a small file in the user's cache directory, written right
// before the deploy sends anything and completed when it ends. It is for
// this user on this machine: a serve elsewhere takes the deploy for a change
// made outside, and offers a pull that finds nothing to take. A mark that
// cannot be written does the same, so its errors are not the deploy's.

// sentKeep is how long marks are kept.
const sentKeep = 24 * time.Hour

type sentMark struct {
	CommPath string    `json:"commPath"`
	Download bool      `json:"download"`
	At       time.Time `json:"at"`
	Ended    time.Time `json:"ended,omitzero"`
	Verified bool      `json:"verified,omitempty"`

	path string
}

// sentRoot is the user's cache directory; a test has its own.
var sentRoot = os.UserCacheDir

// sentDir is where the marks of the project in dir are.
func sentDir(dir string) (string, error) {
	return projectCache(dir, "logix-sent")
}

// projectCache is the directory of kind for the project in dir, in the
// user's cache directory: this user's, on this machine, never in git.
func projectCache(dir, kind string) (string, error) {
	cache, err := sentRoot()
	if err != nil {
		return "", err
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	sum := sha256.Sum256([]byte(abs))
	return filepath.Join(cache, "nautilus", kind, hex.EncodeToString(sum[:8])), nil
}

// markBefore wraps a deploy's hook, called right before it sends: the mark is
// made once the hook lets the deploy go.
func (m *sentMark) markBefore(dir string, inner func(*deploy.Report) (string, error)) func(*deploy.Report) (string, error) {
	return func(rep *deploy.Report) (note string, err error) {
		if inner != nil {
			if note, err = inner(rep); err != nil {
				return "", err
			}
		}
		if m.path == "" {
			if d, err := sentDir(dir); err == nil {
				pruneSent(d)
				m.At, m.path = time.Now(), filepath.Join(d, rand.Text()+".json")
			}
		}
		m.writeMark()
		return note, nil
	}
}

// markEnded completes the mark, if one was made.
func (m *sentMark) markEnded(rep *deploy.Report, err error) {
	if m.path == "" {
		return
	}
	m.Ended, m.Verified = time.Now(), err == nil && rep != nil && rep.Verified
	m.writeMark()
}

func (m *sentMark) writeMark() {
	b, err := json.Marshal(m)
	if err != nil || m.path == "" || os.MkdirAll(filepath.Dir(m.path), 0o700) != nil {
		return
	}
	// Whole or not there: a serve reads it at any moment.
	tmp := m.path + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, m.path)
	}
}

func pruneSent(dir string) {
	es, _ := os.ReadDir(dir)
	for _, e := range es {
		if fi, err := e.Info(); err == nil && time.Since(fi.ModTime()) > sentKeep {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

// sentDeploys lists the marked deploys of the project in dir to commPath.
func sentDeploys(dir, commPath string) []facade.SentDeploy {
	d, err := sentDir(dir)
	if err != nil {
		return nil
	}
	es, _ := os.ReadDir(d)
	var out []facade.SentDeploy
	for _, e := range es {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		var m sentMark
		b, err := os.ReadFile(filepath.Join(d, e.Name()))
		if err != nil || json.Unmarshal(b, &m) != nil || !sameCommPath(m.CommPath, commPath) {
			continue
		}
		out = append(out, facade.SentDeploy{ID: e.Name(), Download: m.Download, At: m.At, Ended: m.Ended, Verified: m.Verified})
	}
	return out
}
