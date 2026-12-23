package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/joyautomation/nautilus/audit"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/internal/vcs"
	"github.com/joyautomation/nautilus/server"
)

// POST /api/program/activate applies logic only. A commit that
// changes any other file (the manifest, a tag file, an alarm file, I/O,
// the HMI) would go in half: its programs would run against the tags, the
// alarms and the drivers the controller booted with. So the controller
// keeps what it booted from, file by file, and refuses such a commit whole.
// The rule is by file, not by kind: a file nobody thought of refuses too.

// progHistory is the controller's program history: the archive's, which
// never changes, or a live capture of the checkout naut run was pointed
// at, read again when a commit is asked for that it does not hold.
type progHistory struct {
	fsys fs.FS
	dir  string
	// bootHead is HEAD when the controller booted ("" outside a checkout):
	// what `built` names, however often the history is read again.
	bootHead string

	mu       sync.Mutex
	loaded   bool
	embedded bool
	head     string // HEAD at the last capture
	h        *server.ProgramHistory
}

func newProgHistory(fsys fs.FS, dir, bootHead string) *progHistory {
	return &progHistory{fsys: fsys, dir: dir, bootHead: bootHead}
}

// get is the history, read on first use: startup never waits on git.
func (p *progHistory) get() *server.ProgramHistory {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.loaded {
		p.loaded = true
		if raw, err := fs.ReadFile(p.fsys, historyMarker); err == nil {
			p.embedded = true
			var h server.ProgramHistory
			if json.Unmarshal(raw, &h) == nil {
				p.h = &h
			}
			return p.h
		}
		p.captureLocked()
	}
	return p.h
}

// refresh reads a checkout's history again when HEAD moved since the last
// capture: a commit made after the first read is then found. An archive's
// history never changes, and a capture that fails keeps the last one.
func (p *progHistory) refresh() {
	p.get()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.embedded || p.dir == "" {
		return
	}
	if head := checkoutHead(p.dir); head == "" || head == p.head {
		return
	}
	p.captureLocked()
}

func (p *progHistory) captureLocked() {
	if p.dir == "" {
		return
	}
	h, err := vcs.Capture(p.dir, vcs.DefaultDepth)
	if err != nil {
		fprintln(os.Stderr, "program history:", err, "(continuing without it)")
		return
	}
	if h == nil {
		return // not a git checkout: an empty history
	}
	p.head = h.Built
	// built is what booted: HEAD at boot. A first capture made after HEAD
	// moved cannot say the boot tree was clean.
	switch {
	case p.h != nil:
		h.Built, h.BuiltDirty = p.h.Built, p.h.BuiltDirty
	case p.bootHead != "" && p.bootHead != h.Built:
		h.Built, h.BuiltDirty = p.bootHead, true
	}
	p.h = h
}

// checkoutHead is HEAD of the checkout at dir, "" when there is none.
func checkoutHead(dir string) string {
	g, err := vcs.Open(dir, nil)
	if err != nil {
		return ""
	}
	out, err := g.Output("rev-parse", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// bootTree is what the controller booted from, file by file, as git blob
// ids by project-relative path.
type bootTree struct {
	manifest string
	logic    map[string]bool // the boot's own program and library files
	// state is a file naut itself writes in a project (the retained
	// values, the audit journal, an OPC UA certificate store): no program,
	// and no commit is expected to hold it.
	state func(p string) bool

	// checkout: the files git sees as the controller boots (tracked, and
	// untracked but not ignored). An unchanged tracked file has its index
	// id, which git's own filters (line endings) made; a changed or
	// untracked one the id of its bytes.
	files map[string]string
	// archive: a built binary's project, which never changes. A clean
	// build is the built commit's files; a dirty one is those with the
	// archive's own laid over them (hashed on first use: archived).
	archive  fs.FS
	once     sync.Once
	archived map[string][2]string
	err      error
}

// checkoutBootTree reads the checkout at dir as it boots. ok is false when
// dir is not a git checkout (there is no history to activate from then).
func checkoutBootTree(fsys fs.FS, dir, manifest string) (t *bootTree, head string, ok bool) {
	g, err := vcs.Open(dir, nil)
	if err != nil {
		return nil, "", false
	}
	staged, err := g.Output("ls-files", "-z", "-s")
	if err != nil {
		return nil, "", false
	}
	changed, err1 := g.Output("ls-files", "-z", "-m")
	untracked, err2 := g.Output("ls-files", "-z", "--others", "--exclude-standard")
	if err1 != nil || err2 != nil {
		return nil, "", false
	}
	t = &bootTree{manifest: manifest, files: map[string]string{}, state: stateFiles(fsys, manifest, dir)}
	like := ""
	for _, e := range strings.Split(staged, "\x00") {
		meta, p, ok := strings.Cut(e, "\t") // <mode> SP <id> SP <stage> TAB <path>
		if f := strings.Fields(meta); ok && len(f) == 3 && vcs.Captured(p) {
			t.files[p], like = f[1], f[1]
		}
	}
	hash := func(list string, untracked bool) {
		for _, p := range strings.Split(list, "\x00") {
			if p == "" || !vcs.Captured(p) {
				continue
			}
			raw, err := fs.ReadFile(fsys, p)
			switch {
			case err != nil:
				delete(t.files, p) // deleted since it was staged
			case untracked && builtBinary(raw):
				// a controller `naut build` left here: not the project
			default:
				t.files[p] = vcs.BlobID(raw, like)
			}
		}
	}
	hash(changed, false)
	hash(untracked, true)
	t.logic, t.err = project.LogicFiles(fsys, manifest)
	return t, checkoutHead(dir), true
}

// builtBinary reports whether raw is a controller `naut build` wrote: a
// binary with a project archive on its tail.
func builtBinary(raw []byte) bool {
	_, ok := embeddedOffset(bytes.NewReader(raw), int64(len(raw)))
	return ok
}

// stateFiles is the predicate for the files naut writes in a project dir:
// the audit journal and its lock, the retained values' file
// (retain.file, as the manifest names it), and, in a checkout, an OPC UA
// certificate store (a directory holding own/private).
func stateFiles(fsys fs.FS, manifest, dir string) func(string) bool {
	retainFile := "retain.json"
	if m, err := project.ReadManifest(fsys, manifest); err == nil && m.Retain != nil && m.Retain.File != "" {
		retainFile = m.Retain.File
	}
	retainFile = path.Clean(filepath.ToSlash(retainFile))
	return func(p string) bool {
		base := path.Base(p)
		if audit.IsJournalFile(base) || base == audit.LockName || p == retainFile {
			return true
		}
		if dir != "" {
			for d := path.Dir(p); d != "." && d != "/"; d = path.Dir(d) {
				if isPKIStore(filepath.Join(dir, filepath.FromSlash(d))) {
					return true
				}
			}
		}
		return false
	}
}

// load hashes an archive's files and reads its manifest, once.
func (t *bootTree) load() error {
	t.once.Do(func() {
		if t.archive == nil {
			return
		}
		t.state = stateFiles(t.archive, t.manifest, "")
		t.archived = map[string][2]string{}
		t.err = fs.WalkDir(t.archive, ".", func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !vcs.Captured(p) {
				return err
			}
			raw, err := fs.ReadFile(t.archive, p)
			if err == nil {
				t.archived[p] = [2]string{vcs.BlobID(raw, ""), vcs.BlobID(raw, strings.Repeat("0", 64))}
			}
			return err
		})
		if t.err == nil {
			t.logic, t.err = project.LogicFiles(t.archive, t.manifest)
		}
	})
	return t.err
}

// base is what booted, as git blob ids by path.
func (t *bootTree) base(h *server.ProgramHistory, like string) map[string]string {
	if t.archive == nil {
		return t.files
	}
	out := map[string]string{}
	if b := h.Find(h.Built); b != nil {
		maps.Copy(out, b.Files)
		if !h.BuiltDirty {
			// The archive is the built commit's tree, less what the build
			// leaves out (suites, requirements, vendor/), plus what git
			// ignores: compared as the commit, not by its bytes.
			return out
		}
	}
	format := 0
	if len(like) == 64 {
		format = 1
	}
	for p, ids := range t.archived {
		out[p] = ids[format]
	}
	return out
}

// changes is what commit c changes against the boot, other than logic,
// docs and naut's own state files, sorted by path.
func (t *bootTree) changes(h *server.ProgramHistory, c *server.ProgramCommit, logicAt map[string]bool) ([]server.ActivateChange, error) {
	if err := t.load(); err != nil {
		return nil, err
	}
	like := ""
	for _, id := range c.Files {
		like = id
		break
	}
	base := t.base(h, like)
	paths := map[string]bool{}
	for p := range c.Files {
		paths[p] = true
	}
	for p := range base {
		paths[p] = true
	}
	var out []server.ActivateChange
	for p := range paths {
		if t.logic[p] || logicAt[p] || notProgram(p) || t.state(p) {
			continue
		}
		boot, had := base[p]
		id, has := c.Files[p]
		switch {
		case !has:
			out = append(out, server.ActivateChange{Path: p, Change: "removed"})
		case !had:
			out = append(out, server.ActivateChange{Path: p, Change: "added"})
		case boot != id:
			out = append(out, server.ActivateChange{Path: p, Change: "changed"})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// notProgram is a file no controller runs from, so an activation passes
// over it: docs.
func notProgram(p string) bool {
	return strings.EqualFold(path.Ext(p), ".md")
}

// activateSources is SourcesAt with the gate: the commit's programs, or an
// *server.ActivateRefusal when it changes more than logic, or while a live
// I/O apply runs (what runs is then no commit's I/O).
func activateSources(hist func() *server.ProgramHistory, boot *bootTree, manifest string, ioDiffers func() int) func(sha string) (map[string]string, error) {
	return func(sha string) (map[string]string, error) {
		h := hist()
		c := h.Find(sha)
		snap, ok := vcs.SnapshotFS(h, sha)
		if c == nil || !ok {
			return nil, fmt.Errorf("no file snapshot captured for %s", sha)
		}
		if ioDiffers != nil {
			if n := ioDiffers(); n > 0 {
				return nil, &server.ActivateRefusal{ID: server.ActivateIOLive, Message: fmt.Sprintf(
					"commit %s cannot be activated while a live I/O change is in effect (%d unit(s) run other than the manifest says): "+
						"revert it, or deploy the project", c.Short, n)}
			}
		}
		if boot == nil {
			return nil, &server.ActivateRefusal{ID: server.ActivateNotLogic, Message: "commit " + c.Short +
				" cannot be activated: this controller did not keep what it booted from, so it cannot tell what else the commit changes; deploy it instead"}
		}
		logicAt, err := project.LogicFiles(snap, manifest)
		if err != nil {
			return nil, err
		}
		changed, err := boot.changes(h, c, logicAt)
		if err != nil {
			return nil, fmt.Errorf("reading what this controller booted from: %w", err)
		}
		if len(changed) > 0 {
			var names []string
			for _, f := range changed {
				names = append(names, f.Path+" ("+f.Change+")")
			}
			return nil, &server.ActivateRefusal{ID: server.ActivateNotLogic, Files: changed, Message: "commit " + c.Short +
				" changes more than the programs: " + strings.Join(names, ", ") +
				"; activation applies logic only, so deploy that commit instead"}
		}
		return project.Sources(snap, manifest)
	}
}
