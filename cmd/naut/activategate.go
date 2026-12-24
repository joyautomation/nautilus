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
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/joyautomation/nautilus/audit"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/internal/vcs"
	opcuaserver "github.com/joyautomation/nautilus/opcua/server"
	"github.com/joyautomation/nautilus/server"
	"github.com/joyautomation/nautilus/virtdev"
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
	if p.h != nil {
		// A read again keeps what it held: after a branch switch, a reset
		// or more than the depth of new commits, the boot's commit and one
		// activated before are still found.
		have := map[string]bool{}
		for _, c := range h.Commits {
			have[c.Sha] = true
		}
		for _, c := range p.h.Commits {
			if !have[c.Sha] {
				h.Commits = append(h.Commits, c)
			}
		}
		for id, b := range p.h.Blobs {
			if _, ok := h.Blobs[id]; !ok {
				h.Blobs[id] = b
			}
		}
	}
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
	// values, the audit journal, an OPC UA certificate store), where the
	// boot manifest puts it: no program, and no commit is expected to
	// hold it.
	state func(p string) bool
	// hmiOut is server.hmi's directory ("" when unset): a built HMI's
	// output, there at boot (an archive packs it) and in no commit.
	hmiOut string
	// tracked reports whether git tracked a path at boot, or a file under
	// it: the index of a checkout, the built commit's files of an
	// archive. A tracked file is the project's, never naut's own and
	// never a built HMI.
	tracked func(p string) bool
	// globals is the tags the boot's libraries declare in file-level
	// VAR_GLOBAL blocks: made at load only, so a commit must keep them.
	globals map[string]project.FileGlobal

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
	t = &bootTree{manifest: manifest, files: map[string]string{}, hmiOut: hmiOutDir(fsys, manifest)}
	like := ""
	var tracked []string
	for _, e := range strings.Split(staged, "\x00") {
		meta, p, ok := strings.Cut(e, "\t") // <mode> SP <id> SP <stage> TAB <path>
		if ok {
			tracked = append(tracked, p)
		}
		if f := strings.Fields(meta); ok && len(f) == 3 && vcs.Captured(p) {
			t.files[p], like = f[1], f[1]
		}
	}
	t.tracked = trackedIn(tracked)
	t.state = stateFiles(fsys, manifest, dir, t.tracked)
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
	if t.err == nil {
		t.globals, t.err = project.FileGlobals(fsys)
	}
	return t, checkoutHead(dir), true
}

// trackedIn is tracked over a list of tracked paths: p itself, or a file
// under it.
func trackedIn(paths []string) func(string) bool {
	return func(p string) bool {
		for _, q := range paths {
			if q == p || strings.HasPrefix(q, p+"/") {
				return true
			}
		}
		return false
	}
}

// builtBinary reports whether raw is a controller `naut build` wrote: a
// binary with a project archive on its tail.
func builtBinary(raw []byte) bool {
	_, ok := embeddedOffset(bytes.NewReader(raw), int64(len(raw)))
	return ok
}

// stateFiles is the predicate for the files naut writes in the project at
// dir, where the boot manifest puts them and nowhere else: the retained
// values' file (retain.file, with no retain: section none) and the file a
// save writes first (<file>.tmp), the audit journal's files in audit.path,
// and the OPC UA certificate stores (opcua.pki, a client driver's
// pki-dir). naut run resolves those paths against its working directory,
// so they are resolved so here and count only when they fall inside the
// project; a store git tracks counts as the project's. In an archive (dir
// "") the paths are as the manifest writes them.
func stateFiles(fsys fs.FS, manifest, dir string, tracked func(p string) bool) func(string) bool {
	in := func(p string) (string, bool) {
		if p == "" {
			return "", false
		}
		if dir == "" {
			c := path.Clean(filepath.ToSlash(p))
			return c, filepath.IsLocal(filepath.FromSlash(c))
		}
		abs, err := filepath.Abs(p)
		root, rerr := filepath.Abs(dir)
		if err != nil || rerr != nil {
			return "", false
		}
		rel, err := filepath.Rel(root, abs)
		if err != nil || !filepath.IsLocal(rel) {
			return "", false
		}
		return filepath.ToSlash(rel), true
	}
	files := map[string]bool{}
	var stores []string
	journal, journalIn := in("audit")
	if m, err := project.ReadManifest(fsys, manifest); err == nil {
		if m.Retain != nil {
			f := m.Retain.File
			if f == "" {
				f = "retain.json"
			}
			if r, ok := in(f); ok {
				files[r], files[r+".tmp"] = true, true
			}
		}
		if m.Audit != nil && m.Audit.Path != "" {
			journal, journalIn = in(m.Audit.Path)
		}
		var pki []string
		if m.OPCUA != nil {
			d := m.OPCUA.PKI
			if d == "" {
				d = opcuaserver.DefaultPKI
			}
			pki = append(pki, d)
		}
		for _, d := range append([]project.DriverConfig{m.Driver}, m.Drivers...) {
			pki = append(pki, d.PKIDir)
		}
		for _, d := range pki {
			if r, ok := in(d); ok && r != "." && (tracked == nil || !tracked(r)) {
				stores = append(stores, r)
			}
		}
	}
	return func(p string) bool {
		if files[p] || journalIn && path.Dir(p) == journal && audit.IsJournalFile(path.Base(p)) {
			return true
		}
		for _, d := range stores {
			if strings.HasPrefix(p, d+"/") {
				return true
			}
		}
		return false
	}
}

// hmiOutDir is server.hmi's directory as the manifest names it, "" when it
// names none (or the project itself).
func hmiOutDir(fsys fs.FS, manifest string) string {
	m, err := project.ReadManifest(fsys, manifest)
	if err != nil || m.Server.HMI == "" {
		return ""
	}
	if d := path.Clean(filepath.ToSlash(m.Server.HMI)); d != "." && filepath.IsLocal(filepath.FromSlash(d)) {
		return d
	}
	return ""
}

// load hashes an archive's files and reads its manifest and globals, once;
// what git tracked is the built commit's files.
func (t *bootTree) load(h *server.ProgramHistory) error {
	t.once.Do(func() {
		if t.archive == nil {
			return
		}
		var tracked []string
		if b := builtCommit(h); b != nil {
			tracked = slices.Collect(maps.Keys(b.Files))
		}
		t.tracked = trackedIn(tracked)
		t.state = stateFiles(t.archive, t.manifest, "", t.tracked)
		t.hmiOut = hmiOutDir(t.archive, t.manifest)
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
		if t.err == nil {
			t.globals, t.err = project.FileGlobals(t.archive)
		}
	})
	return t.err
}

// builtCommit is the commit a build was made from: HEAD's, or, when HEAD
// is no listed commit (a merge git log -- . passes over, a commit to
// another directory), the newest listed one, which holds the project as
// HEAD does. nil when there is none.
func builtCommit(h *server.ProgramHistory) *server.ProgramCommit {
	if b := h.Find(h.Built); b != nil {
		return b
	}
	if len(h.Commits) > 0 && h.Commits[0].Files != nil {
		return &h.Commits[0]
	}
	return nil
}

// base is what booted, as git blob ids by path.
func (t *bootTree) base(h *server.ProgramHistory, like string) map[string]string {
	if t.archive == nil {
		return t.files
	}
	built := builtCommit(h)
	if built != nil && !h.BuiltDirty {
		// The archive is the built commit's tree, less what the build
		// leaves out (suites, requirements, vendor/), plus what git
		// ignores: compared as the commit, not by its bytes.
		return maps.Clone(built.Files)
	}
	format := 0
	if len(like) == 64 {
		format = 1
	}
	out := map[string]string{}
	for p, ids := range t.archived {
		out[p] = ids[format]
	}
	if built != nil {
		// A dirty build is the archive's bytes. What the build leaves out
		// of it is the built commit's still; any other file the commit
		// has and the archive does not was deleted before the build, and
		// did not boot.
		fixtures := buildFixtures(h, built.Sha, t.manifest)
		for p, id := range built.Files {
			if _, packed := out[p]; packed {
				continue
			}
			if body, kept := h.Blobs[id]; buildLeavesOut(p, fixtures) || kept && pemPrivateKey([]byte(body)) {
				out[p] = id
			}
		}
	}
	return out
}

// buildFixtures is what `naut build` left out of the commit sha's project as
// fixtures, as project paths: the virtual devices' files and the
// requirements, as the commit's manifest and virtual-devices file name them.
func buildFixtures(h *server.ProgramHistory, sha, manifest string) map[string]bool {
	snap, ok := vcs.SnapshotFS(h, sha)
	if !ok {
		return nil
	}
	out := map[string]bool{virtdev.FileName: true}
	if m, err := project.ReadManifest(snap, manifest); err == nil && m.Requirements != "" {
		out[path.Clean(filepath.ToSlash(m.Requirements))] = true
	}
	if raw, err := fs.ReadFile(snap, virtdev.FileName); err == nil {
		for _, f := range virtdev.Files(raw) {
			out[path.Clean(filepath.ToSlash(f))] = true
		}
	}
	return out
}

// changes is what commit c changes against the boot, other than logic,
// docs and naut's own state files, sorted by path.
func (t *bootTree) changes(h *server.ProgramHistory, c *server.ProgramCommit, logicAt map[string]bool, globals map[string]project.FileGlobal) ([]server.ActivateChange, error) {
	if err := t.load(h); err != nil {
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
	tracked := func(p string) bool { return t.tracked != nil && t.tracked(p) }
	// A logic file that changes the globals its libraries declare is no
	// logic-only change: those tags are made at load.
	declares := map[string]bool{}
	for k, g := range globals {
		if b, ok := t.globals[k]; !ok || b.Decl != g.Decl {
			declares[g.File] = true
		}
	}
	for k, b := range t.globals {
		if _, ok := globals[k]; !ok {
			declares[b.File] = true
		}
	}
	var out []server.ActivateChange
	for p := range paths {
		if !declares[p] && (t.logic[p] || logicAt[p] || notProgram(p) || t.state(p) && !tracked(p)) {
			continue
		}
		boot, had := base[p]
		id, has := c.Files[p]
		if !has && t.hmiOut != "" && strings.HasPrefix(p, t.hmiOut+"/") && !tracked(p) {
			continue // a built HMI: there at boot, in no commit
		}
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
		globals, err := project.FileGlobals(snap)
		if err != nil {
			return nil, err
		}
		changed, err := boot.changes(h, c, logicAt, globals)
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
