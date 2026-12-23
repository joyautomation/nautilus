package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/runtime"
)

// Program history — the git provenance of the running controller, served
// by the controller itself:
//
//	GET  /api/program/history   every commit that touched the project, with
//	                            its diff; plus the running programs' state
//	POST /api/program/activate  warm-swap every program to its source at a
//	                            given commit (gated like online edits)
//
// The history is captured where git exists — `naut build` embeds a
// snapshot in the artifact, `naut run` reads the working repo — so the
// deployed controller answers from data it carries, with no git binary, no
// .git dir, and no network. See Options.History / Options.SourcesAt.
//
// Activation is time travel for LOGIC only. A commit's program sources
// (libraries composed ahead, exactly as boot would) compile and warm-swap
// like any online edit: state migrates by name and type, a compile failure
// leaves everything running, and each program keeps its one-step rollback.
// What activation cannot do is change anything else — tasks, tags, alarms,
// drivers, devices, the HMI and server config stay as the running manifest
// booted them. A commit that changed those needs its image deployed, and
// the handler refuses it whole (409, ActivateRefusal) instead of
// half-applying it.

// ActivateRefusal is why a commit cannot be activated online, as SourcesAt
// returns it: POST /api/program/activate answers 409 with ID, the message
// and Files. The IDs are stable (see the machine-output guide):
//
//	activate/not-logic  the commit changes a file that is not a program
//	                    (Files lists them); deploy it instead
//	activate/io-live    a live I/O apply is in effect, so what runs is not
//	                    what any commit says
//	activate/topology   the commit runs other tasks (the handler's own)
type ActivateRefusal struct {
	ID      string
	Message string
	Files   []ActivateChange
}

func (e *ActivateRefusal) Error() string { return e.Message }

// ActivateChange is one file a commit changes against what the controller
// booted from: Change is "added", "removed" or "changed".
type ActivateChange struct {
	Path   string `json:"path"`
	Change string `json:"change"`
}

// Stable ids of the activation refusals.
const (
	ActivateNotLogic = "activate/not-logic"
	ActivateIOLive   = "activate/io-live"
	ActivateTopology = "activate/topology"
)

// refuseActivation answers a refused activation: the error people read,
// and the id and files a caller acts on.
func refuseActivation(w http.ResponseWriter, c *ProgramCommit, r *ActivateRefusal) {
	out := map[string]any{"error": r.Message, "id": r.ID, "sha": c.Sha, "short": c.Short}
	if len(r.Files) > 0 {
		out["files"] = r.Files
	}
	writeJSON(w, http.StatusConflict, out)
}

// ProgramHistory is a captured git history of a project: the commits that
// touched it (newest first) and, for activation, a content-addressed
// snapshot of the project's files at each commit. Blobs are keyed by git's
// own blob object id, so a file unchanged across fifty commits is stored
// once. Built internally (internal/vcs) at build/run time; the type is
// public so Go-tier callers can wire Options.History from their own capture.
type ProgramHistory struct {
	// Built is HEAD when the artifact was built — the commit the deployed
	// baseline corresponds to. BuiltDirty flags a build from a tree with
	// uncommitted changes: the artifact's provenance is then approximate,
	// and the response says so rather than implying a clean lineage.
	Built      string            `json:"built,omitempty"`
	BuiltDirty bool              `json:"builtDirty,omitempty"`
	Commits    []ProgramCommit   `json:"commits"`
	Blobs      map[string]string `json:"blobs,omitempty"`
}

// ProgramCommit is one commit in a ProgramHistory. Files maps each project
// file's path (as the manifest would load it) to its blob id in Blobs —
// the complete source snapshot at this commit, which is what makes the
// commit activatable rather than merely reviewable.
type ProgramCommit struct {
	Sha     string            `json:"sha"`
	Short   string            `json:"short"`
	Author  string            `json:"author"`
	Date    string            `json:"date"`
	Subject string            `json:"subject"`
	Diff    string            `json:"diff"`
	Files   map[string]string `json:"files,omitempty"`
}

// Find resolves a full or abbreviated sha to its commit, nil if absent.
func (h *ProgramHistory) Find(sha string) *ProgramCommit {
	if h == nil || sha == "" {
		return nil
	}
	for i := range h.Commits {
		c := &h.Commits[i]
		if c.Sha == sha || c.Short == sha || (len(sha) >= 7 && strings.HasPrefix(c.Sha, sha)) {
			return c
		}
	}
	return nil
}

// historyInfo is the GET /api/program/history response: the captured
// commits (diffs included — the review surface), the deployed baseline,
// and the running programs' current layer, so a client can see in one
// read both what CI shipped and how far online edits have drifted from it.
// Blobs and file snapshots stay server-side; activation happens by sha.
type historyInfo struct {
	Built      string `json:"built,omitempty"`
	BuiltDirty bool   `json:"builtDirty,omitempty"`
	// Active is the last activated commit, cleared by any PUT or rollback
	// — "" means the running source is as-built, or hand-edited past the
	// last activation. The programs' Dirty flags carry the drift signal.
	Active   string           `json:"active,omitempty"`
	Editable bool             `json:"editable"`
	Commits  []commitInfo     `json:"commits"`
	Programs []programSummary `json:"programs,omitempty"`
}

type commitInfo struct {
	Sha     string `json:"sha"`
	Short   string `json:"short"`
	Author  string `json:"author"`
	Date    string `json:"date"`
	Subject string `json:"subject"`
	Diff    string `json:"diff"`
	// Activatable: this commit carries a full file snapshot to rebuild
	// sources from. False for a commit captured diff-only (files pruned by
	// size/encoding limits at capture time).
	Activatable bool `json:"activatable"`
}

func (s *Server) history() *ProgramHistory {
	if s.historyFn == nil {
		return nil
	}
	return s.historyFn()
}

func (s *Server) handleProgramHistory(w http.ResponseWriter, r *http.Request) {
	h := s.history()
	info := historyInfo{
		Editable: s.onlineEdits && s.sourcesAt != nil,
		Commits:  []commitInfo{}, // an empty history serves [], not null
		Active:   s.activeSha(),
	}
	if h != nil {
		info.Built, info.BuiltDirty = h.Built, h.BuiltDirty
		for _, c := range h.Commits {
			info.Commits = append(info.Commits, commitInfo{
				Sha: c.Sha, Short: c.Short, Author: c.Author,
				Date: c.Date, Subject: c.Subject, Diff: c.Diff,
				Activatable: len(c.Files) > 0,
			})
		}
	}
	names := append([]string{runtime.MainTaskName}, s.rt.TaskNames()...)
	for _, name := range names {
		p := s.rt.TaskProgram(name)
		st := p.Status()
		info.Programs = append(info.Programs, programSummary{
			Task: name, POU: p.POU(), Language: runtime.Language(p.Source()),
			Hash: p.Hash(), Dirty: p.Dirty(), CanRollback: p.CanRollback(),
			Scans: st.Scans, Error: st.Error,
		})
	}
	writeJSON(w, http.StatusOK, info)
}

// activateReport is one program's outcome in the POST /api/program/activate
// response — the same shape a single warm swap reports, per task.
type activateReport struct {
	Task string `json:"task"`
	runtime.SwapReport
}

// handleActivate warm-swaps every program in the resource to its source at
// one commit. All sources compile before any swap happens, so a commit
// whose logic no longer compiles against today's runtime is rejected whole
// — a controller is never left running half of two revisions.
func (s *Server) handleActivate(w http.ResponseWriter, r *http.Request) {
	if code, msg := s.authorizeProgramEdit(r); code != 0 {
		writeJSON(w, code, map[string]string{"error": msg})
		return
	}
	if s.sourcesAt == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error": "no program history on this controller — build with `naut build` inside a git repo, or run from one",
		})
		return
	}
	var req struct {
		Sha string `json:"sha"`
		// DryRun checks the activation and answers what it would do
		// (each task's resets, the instanceResets) without making it.
		DryRun bool `json:"dryRun"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Sha == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "body must be {\"sha\": \"<commit>\"}"})
		return
	}
	c := s.history().Find(req.Sha)
	if c == nil && s.refreshHist != nil {
		// A commit made since the history was read: read it again, once.
		s.refreshHist()
		c = s.history().Find(req.Sha)
	}
	if c == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no commit " + req.Sha + " in this controller's history"})
		return
	}
	sources, err := s.sourcesAt(c.Sha)
	var refused *ActivateRefusal
	if errors.As(err, &refused) {
		refuseActivation(w, c, refused)
		return
	}
	if err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{
			"error": "cannot rebuild sources at " + c.Short + ": " + err.Error(),
		})
		return
	}

	// Topology must match by task name, both ways: a task the commit lacks
	// has nothing to run, and a task the commit adds has no scan to run on.
	// Either way the difference is a manifest change — deploy that commit's
	// image instead of activating it.
	running := append([]string{runtime.MainTaskName}, s.rt.TaskNames()...)
	for _, name := range running {
		if _, ok := sources[name]; !ok {
			refuseActivation(w, c, &ActivateRefusal{ID: ActivateTopology,
				Message: "commit " + c.Short + " has no program for task " + name + " — topology changed; deploy that commit instead"})
			return
		}
	}
	if len(sources) != len(running) {
		extra := []string{}
		for name := range sources {
			found := false
			for _, r := range running {
				if r == name {
					found = true
				}
			}
			if !found {
				extra = append(extra, name)
			}
		}
		sort.Strings(extra)
		refuseActivation(w, c, &ActivateRefusal{ID: ActivateTopology,
			Message: "commit " + c.Short + " declares tasks this controller does not run (" +
				strings.Join(extra, ", ") + ") — topology changed; deploy that commit instead"})
		return
	}

	// One group (runtime.SwapWarmGroup): every source compiles and the
	// programs keep the global block instance rules as they will run
	// together, or no program changes. So one activation may move a
	// global instance's call from one program to another.
	swap := s.rt.SwapWarmGroup
	if req.DryRun {
		swap = s.rt.PreviewWarmGroup
	} else if refuseSwitching(w, s.rt.TakenOver()) {
		return // a pair's takeover still to run: it replays the store's programs (#1788)
	}
	group, err := swap(sources)
	if refuseSwitching(w, err) {
		return
	}
	if err != nil {
		var te *runtime.TaskError
		msg := "commit " + c.Short + " cannot be activated: " + err.Error()
		if errors.As(err, &te) && te.Compile {
			msg = "task " + te.Task + " at " + c.Short + " does not compile: " + te.Err.Error()
		} else if errors.As(err, &te) {
			msg = "task " + te.Task + " at " + c.Short + ": " + te.Err.Error()
		}
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": msg})
		return
	}
	reports := make([]activateReport, 0, len(running))
	for _, name := range running {
		reports = append(reports, activateReport{Task: name, SwapReport: group.Tasks[name]})
	}
	out := map[string]any{"sha": c.Sha, "short": c.Short, "programs": reports}
	if len(group.InstanceResets) > 0 {
		out["instanceResets"] = group.InstanceResets
	}
	if req.DryRun {
		out["dryRun"] = true
	} else {
		s.setActive(c.Sha)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) activeSha() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.active
}

// setActive records (or, with "", clears) which commit the running programs
// were last activated to. A PUT or rollback clears it: after either, the
// running source no longer corresponds to any one commit.
func (s *Server) setActive(sha string) {
	s.mu.Lock()
	s.active = sha
	s.mu.Unlock()
}
