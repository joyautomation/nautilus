package facade

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/joyautomation/nautilus/logix/deploy"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/server"
)

// The program plane: the editor's Download button on a Logix target.
//
// With a ProgramPlane, GET /api/program answers with the ladder source the
// controller was last deployed from, and PUT /api/program runs the deploy
// flow (logix/deploy) as an ONLINE EDIT: the writer, the SDK import and
// build, the logic diff against the running controller, the rung import
// with FinalizeEdits, and the verification upload. The extension needs no
// change: it composes the workspace, PUTs {source, baseHash}, and shows
// the error verbatim when the controller refuses — which here is how a
// change that needs a download (new tags) reaches the author, naming the
// command that does it.
//
// POST /api/logix/deploy is the same flow with its progress streamed, and
// the one route to a DOWNLOAD from the editor: {mode: "online"|"plan"|
// "download", source, baseHash, programMode, resetValues, removeModules,
// changeModules, confirm, plan}. A download stops the controller and,
// unless resetValues is set, keeps its tag values (logix/deploy's
// PlanValues), so it goes in two steps (Logix part 4): mode "plan" builds
// the project and answers with what the download will do
// (logix/deploy.DownloadPlan: the mode change, the I/O modules, what is
// removed or changed, the values kept and reset, the logic differences)
// and its token; mode "download" must then carry
// "confirm", the controller's name as the person typed it, and "plan",
// the token of the plan they read. A wrong name, or a controller that no
// longer matches the plan, is refused with nothing sent; a download
// without them (an older extension's "yes": true) is refused before the
// stream. It is never what the plain PUT does. The answer is NDJSON:
// {"event":"progress","message":…} lines as the deploy logs, then one
// {"event":"done",…report} or {"event":"error","status":…,"error":…}.
// Refusals that need no controller (a stale base, a deploy already
// running, no confirmation) are ordinary HTTP errors before the stream.
//
// POST /api/logix/run puts the controller back in Run after a verified
// download from this plane, and only when it was in Run before it: the
// editor's second confirmation. naut logix serve refuses both the
// download and Run unless target.logix.downloads allows them (#1795): a
// deploy.FlagDownloadsRefusedError, answered 409.
//
// The headers go out at once, and the report goes out the moment the
// deploy has verified. A download's stream may go on after its report:
// Warm gets the next online edit ready (an online session takes most of a
// minute to open), its progress lines following the report, while the
// plane already takes the next deploy. A report's elapsedMs is the whole
// wait from the request to the report — the session the first edit
// opens, the warm-up an edit waited for — and deployMs the deploy's own
// part of it.

// DownloadOptions are the choices a download request carries.
type DownloadOptions struct {
	// ProgramMode asks for Program mode before the download.
	ProgramMode bool
	// ResetValues starts every tag at the project's value instead of
	// keeping the controller's.
	ResetValues bool
	// RemoveModules lets the download take away I/O modules the project
	// does not list.
	RemoveModules bool
	// ChangeModules lets the download replace the configuration of I/O
	// modules the controller has with the project's.
	ChangeModules bool
	// Confirm is the controller's name as the person typed it, and Plan
	// the token of the plan they read (deploy.Options).
	Confirm, Plan string
	Requester
}

// Requester names who asked for a write, for its audit entry (#1795).
type Requester struct {
	// Caller is who the request acts as, in the journal's words
	// (server.PrincipalOf: "anonymous", "token", "token:<name>",
	// "user:<name>" or "oidc:<name>"), and From its remote address. Both
	// name; neither authorizes.
	Caller, From string
}

// requesterKey carries a Requester in a context.
type requesterKey struct{}

// RequesterOf is who asked for the write whose context ctx is: the
// plane puts it there before it calls ProgramPlane.Deploy, for the
// online edit's audit entry. The zero Requester when there is none.
func RequesterOf(ctx context.Context) Requester {
	who, _ := ctx.Value(requesterKey{}).(Requester)
	return who
}

// WithRequester is ctx carrying who, as the plane passes it to
// ProgramPlane.Deploy.
func WithRequester(ctx context.Context, who Requester) context.Context {
	return context.WithValue(ctx, requesterKey{}, who)
}

// requester names r.
func (p *programPlane) requester(r *http.Request) Requester {
	who := Requester{From: r.RemoteAddr}
	if p.principal != nil {
		who.Caller = p.principal(r)
	}
	return who
}

// ProgramPlane is the deployable program behind the program endpoints.
type ProgramPlane struct {
	// Source is the ladder program the controller runs now — the repo's
	// file at startup. Its hash is what the editor's baseHash must match.
	Source string
	// Deploy runs an online edit of src and reports, sending progress
	// lines to progress (never nil). Errors of type *deploy.DiagError,
	// *deploy.NeedsDownloadError and *deploy.VerifyError are answered
	// with their own status codes.
	Deploy func(ctx context.Context, src string, progress func(string)) (*deploy.Report, error)
	// Download, when set, sends src as a whole project — stopping the
	// controller — and reports. Nil leaves POST /api/logix/deploy's
	// download mode refused.
	Download func(ctx context.Context, src string, o DownloadOptions, progress func(string)) (*deploy.Report, error)
	// Plan, when set, builds src and reports what a download of it would
	// do (Report.Plan), touching nothing. Without it a download is
	// refused: the person must see the plan first.
	Plan func(ctx context.Context, src string, o DownloadOptions, progress func(string)) (*deploy.Report, error)
	// RunAfter, when set, puts the controller back in Run and answers its
	// mode (POST /api/logix/run). who names the request, for its audit
	// entry (#1837): Caller and From as a download's.
	RunAfter func(ctx context.Context, who Requester) (string, error)
	// Warm, when set, runs after a download's report is sent, on the
	// same stream: what the next online edit needs ready (the serve opens
	// its online session here). The plane is free while it runs, so a
	// Deploy that arrives meanwhile must wait for it.
	Warm func(ctx context.Context, progress func(string))
	// Controller and CommPath name the target on GET /api/program, so a
	// confirmation can say where a download goes.
	Controller, CommPath string
	// Language is the program's language, "ld" (the default), "st" or
	// "fbd", as GET /api/program answers it (#1755).
	Language string
	// Timeout bounds one deploy (default 15 minutes).
	Timeout time.Duration
	// Recorded, when set, is a project of several routines (recorded.go):
	// it answers every program request, and Source, Language, Deploy,
	// Download, Plan, RunAfter and Warm are not used.
	Recorded *RecordedPlane
	// Agreed, when set, is what the project's own records say the
	// controller holds now: the program file's text, when a pull, an
	// import or a deploy from elsewhere recorded that the controller held
	// exactly it, and when that was recorded. ok is false when no record
	// says so. The plane takes it for Source when it is newer than what
	// the plane knows (agreed.go).
	Agreed func() (src string, at time.Time, ok bool)
}

type programPlane struct {
	cfg ProgramPlane
	// auth is the server's authorization for perm (server.Authorize):
	// an online edit needs edit, a download deploy (#708).
	auth func(r *http.Request, perm string) (int, string)
	// principal names who r acts as (server.PrincipalOf); nil: unnamed.
	principal func(r *http.Request) string
	// deployed, when set, is told of each deploy that may have changed
	// the controller: one that worked, or one whose outcome is in doubt.
	deployed func()
	mu       sync.Mutex
	source   string
	busy     bool
	changing bool // busy with a deploy that may change the controller's tags
	changes  int  // how many of those began
	own      ownSteps
	last     *deploy.Report
	lastAt   time.Time
	// runnable says the last deploy was a verified download of a
	// controller that was in Run: POST /api/logix/run may put it back,
	// until runnableUntil. Any deploy or plan that begins clears it, so a
	// download that ends in doubt never leaves an earlier one's offer.
	runnable      bool
	runnableUntil time.Time
	// rec is a recorded project's state, nil for a project of one routine.
	rec *recordedState
	// outside, when set, is when the watch of the controller's code last
	// told of a change made elsewhere (codewatch.go), zero for none.
	outside func() time.Time
}

// runAfterWindow is how long after a verified download POST
// /api/logix/run may put the controller back in Run.
var runAfterWindow = 10 * time.Minute

func sourceHash(src string) string {
	sum := sha256.Sum256([]byte(src))
	return hex.EncodeToString(sum[:6])
}

// language is the program's language for GET /api/program.
func (p *programPlane) language() string {
	if l := strings.ToLower(strings.TrimSpace(p.cfg.Language)); l != "" {
		return l
	}
	return "ld"
}

// programInfo mirrors server's GET /api/program shape, with what is true
// of a deployed ladder program.
type programInfo struct {
	Task        string `json:"task"`
	POU         string `json:"pou"`
	Source      string `json:"source"`
	Language    string `json:"language"`
	Hash        string `json:"hash"`
	Dirty       bool   `json:"dirty"`
	Editable    bool   `json:"editable"`
	CanRollback bool   `json:"canRollback"`
	CompiledAt  int64  `json:"compiledAt"`
	Scans       uint64 `json:"scans"`
	Error       string `json:"error,omitempty"`
	// Target is "logix": the editor's cue that Download means an online
	// edit here and that POST /api/logix/deploy exists.
	Target      string `json:"target"`
	Controller  string `json:"controller,omitempty"`
	CommPath    string `json:"commPath,omitempty"`
	CanDownload bool   `json:"canDownload"`
	// CanPlan says downloads go plan first, with a typed confirmation
	// (part 4): an extension that does not know it is refused.
	CanPlan bool `json:"canPlan"`
	// ChangedOutside says the controller's code was changed elsewhere (in
	// Studio 5000, say) after the source above, and that change is not
	// pulled yet: the source is what the controller ran before it
	// (agreed.go).
	ChangedOutside bool `json:"changedOutside,omitempty"`
	// PlanEdits says an online edit goes plan first (recorded.go), and the
	// rest is a recorded project's: the routine and its file, how its last
	// edit ended, and every routine.
	PlanEdits bool             `json:"planEdits,omitempty"`
	Routine   string           `json:"routine,omitempty"`
	File      string           `json:"file,omitempty"`
	LastEdit  *lastEdit        `json:"lastEdit,omitempty"`
	Programs  []routineSummary `json:"programs,omitempty"`
}

func (p *programPlane) get(w http.ResponseWriter, r *http.Request) {
	if p.rec != nil {
		p.getRecorded(w, r)
		return
	}
	outside := p.refresh()
	p.mu.Lock()
	defer p.mu.Unlock()
	info := p.info(p.source, p.language())
	if !p.lastAt.IsZero() {
		info.CompiledAt = p.lastAt.UnixMilli()
	}
	info.ChangedOutside = outside.After(p.lastAt)
	writeAny(w, http.StatusOK, info)
}

// info is what GET /api/program says of source and of the target. p.mu is
// held.
func (p *programPlane) info(source, language string) programInfo {
	info := programInfo{
		Task: "main", POU: runtime.POUOf(source), Source: source, Language: language,
		Hash: sourceHash(source), Editable: true,
		Target: "logix", Controller: p.cfg.Controller, CommPath: p.cfg.CommPath, CanDownload: p.cfg.Download != nil && p.cfg.Plan != nil,
		CanPlan: p.cfg.Plan != nil,
	}
	if p.busy {
		info.Error = "a deploy is in progress"
	}
	return info
}

// auditTarget names what a program write acts on for the journal: the
// controller, the hash it runs now, and a hash of the source sent (never
// the source itself, which can be large).
func (p *programPlane) auditTarget(deploy bool) func(*http.Request, []byte) server.AuditTarget {
	return func(_ *http.Request, body []byte) server.AuditTarget {
		var req struct {
			Mode    string `json:"mode"`
			Source  string `json:"source"`
			Routine string `json:"routine"`
		}
		_ = json.Unmarshal(body, &req)
		p.mu.Lock()
		before, routine := sourceHash(p.source), ""
		if p.rec != nil {
			before = ""
			if rt, err := pickRoutine(p.rec.routines, req.Routine, runtime.POUOf(req.Source)); err == nil {
				before, routine = sourceHash(rt.Source), rt.Name
			}
		}
		p.mu.Unlock()
		t := server.AuditTarget{Target: "main", Before: before}
		if p.cfg.Controller != "" {
			t.Target = p.cfg.Controller
		}
		if req.Source != "" {
			sum := sha256.Sum256([]byte(req.Source))
			t.After = hex.EncodeToString(sum[:6])
			t.Detail = map[string]any{"sha256": hex.EncodeToString(sum[:]), "bytes": len(req.Source)}
		}
		if deploy {
			if t.Detail == nil {
				t.Detail = map[string]any{}
			}
			mode := "other" // the client's own words are never journalled
			if req.Mode == "online" || req.Mode == "plan" || req.Mode == "download" || req.Mode == "online-plan" && p.rec != nil {
				mode = req.Mode
			}
			t.Detail["mode"] = mode
			if routine != "" {
				t.Detail["routine"] = routine
			}
		}
		return t
	}
}

func (p *programPlane) put(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	if code, msg := p.auth(r, server.PermEdit); code != 0 {
		server.WriteRefusal(w, code, msg)
		return
	}
	if p.rec != nil {
		writeJSON(w, http.StatusConflict, planFirst)
		return
	}
	var req struct {
		Source   string `json:"source"`
		BaseHash string `json:"baseHash"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Source == "" {
		writeJSON(w, http.StatusBadRequest, "body must be {\"source\": \"...\"}")
		return
	}
	if !p.begin(w, req.BaseHash, true) {
		return
	}
	defer p.end()
	ctx, cancel := context.WithTimeout(r.Context(), p.timeout())
	defer cancel()
	rep, err := p.cfg.Deploy(WithRequester(ctx, p.requester(r)), req.Source, func(string) {})
	p.changed(rep, err)
	if err != nil {
		if outcomeUnknown(err) {
			server.MarkOutcomeUnknown(w)
		}
		code, msg := deployError(err)
		writeJSON(w, code, msg)
		return
	}
	if rep.ModeWarning != "" {
		server.JournalWarning(w, rep.ModeWarning)
	}
	writeAny(w, http.StatusOK, p.applied(req.Source, rep, started))
}

// changed tells deployed of a deploy that ended in err, unless err says
// the controller was not touched. One verified is noted for the watch of
// the controller's code (codewatch.go), before the plane is let go of.
func (p *programPlane) changed(rep *deploy.Report, err error) {
	if err == nil && rep != nil && rep.Verified { // Same too: such a download is sent all the same
		p.mu.Lock()
		p.own.add(rep.Applied)
		p.mu.Unlock()
	}
	if p.deployed != nil && (err == nil || outcomeUnknown(err)) {
		p.deployed()
	}
}

// begin claims the plane for one deploy, or answers why not: another
// deploy is running, or the editor's base is not what the controller runs.
// changing says it may change the controller, as a plan does not.
func (p *programPlane) begin(w http.ResponseWriter, baseHash string, changing bool) bool {
	p.refresh()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.busy {
		writeJSON(w, http.StatusConflict, "a deploy is already in progress on this controller")
		return false
	}
	if baseHash != "" && baseHash != sourceHash(p.source) {
		writeAny(w, http.StatusConflict, map[string]string{
			"error": "controller program changed since your base — refresh and re-apply", "hash": sourceHash(p.source), "task": "main",
		})
		return false
	}
	p.busy, p.changing, p.runnable = true, changing, false
	if changing {
		p.changes++
	}
	return true
}

// deploying says a deploy that may change the controller's tags is under
// way: not a plan, nor the way back to Run, which can take minutes. n is
// how many of them have begun.
func (p *programPlane) deploying() (now bool, n int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.changing, p.changes
}

func (p *programPlane) end() {
	p.mu.Lock()
	p.busy, p.changing = false, false
	p.mu.Unlock()
}

func (p *programPlane) timeout() time.Duration {
	if p.cfg.Timeout == 0 {
		return 15 * time.Minute
	}
	return p.cfg.Timeout
}

// applied records a successful deploy of src and returns the answer body.
// elapsedMs is the wait since the request arrived, started; deployMs is
// the deploy's own time.
func (p *programPlane) applied(src string, rep *deploy.Report, started time.Time) map[string]any {
	p.mu.Lock()
	p.source = src
	p.last = rep
	p.lastAt = time.Now()
	p.runnable = rep.Applied == deploy.Download && rep.Verified && inRun(rep.ModeBefore) && !inRun(rep.ModeAfter)
	p.runnableUntil = time.Now().Add(runAfterWindow)
	hash := sourceHash(p.source)
	p.mu.Unlock()
	body := reportBody(rep, started)
	body["hash"] = hash
	return body
}

// reportBody is the answer for a deploy that went.
func reportBody(rep *deploy.Report, started time.Time) map[string]any {
	body := map[string]any{
		"task": "main", "applied": rep.Applied.String(), "same": rep.Same,
		"replaced": rep.Replaced, "verified": rep.Verified, "modeBefore": rep.ModeBefore, "mode": rep.ModeAfter,
		"elapsedMs": time.Since(started).Milliseconds(), "deployMs": rep.Elapsed.Milliseconds(),
	}
	// valuesKept and resets are a download's: an online edit carries every
	// value, so it has nothing to say about them (#391).
	if rep.ModeWarning != "" {
		body["modeWarning"] = rep.ModeWarning
	}
	if len(rep.Warnings) > 0 {
		body["warnings"] = rep.Warnings
	}
	if rep.Applied == deploy.Download {
		body["resets"] = resets(rep)
		body["valuesKept"] = valuesKept(rep)
		if rep.Values != nil && len(rep.Values.ByName) > 0 {
			// Counted in valuesKept: the ones whose values went by the
			// members' names, with why and what that leaves out, as the
			// plan has it.
			body["valuesByName"] = rep.Values.ByName
		}
	}
	return body
}

// resets are the tags whose values a download put back to the project's,
// each with its reason, and the Add-On Instruction instances whose locals
// it started at a new definition (their parameters kept), and the inputs it
// took from an old rung's literal; valuesKept counts the ones it kept, -1 when the
// values were not kept at all (an online edit, or a download asked to
// reset them).
func resets(rep *deploy.Report) []string {
	if rep.Values == nil || rep.Applied != deploy.Download {
		return []string{}
	}
	return slices.Concat([]string{}, rep.Values.Reset, rep.Values.Fresh, rep.Values.Inputs)
}

func valuesKept(rep *deploy.Report) int {
	if rep.Values == nil || rep.Applied != deploy.Download {
		return -1
	}
	return len(rep.Values.Kept)
}

// deployError is the status and message a refused or failed deploy is
// answered with.
func deployError(err error) (int, string) {
	var de *deploy.DiagError
	var nd *deploy.NeedsDownloadError
	var ve *deploy.VerifyError
	var se *deploy.StartStateError
	var ou *deploy.OutcomeUnknownError
	switch {
	case errors.As(err, &ou):
		// Before every other case: a verify that found the controller
		// different is, after a write, in doubt first (#1404).
		msg := ou.Error()
		if errors.As(err, &ve) {
			msg += ". The verify found: " + strings.Join(ve.Diffs, "; ")
		}
		return http.StatusBadGateway, msg
	case errors.As(err, new(*deploy.PlanAgainError)):
		// Before what it wraps: the way on is a new plan, whatever the
		// plan made again was refused for.
		return http.StatusConflict, err.Error()
	case errors.As(err, new(*deploy.NoteError)):
		// The server could not write the project's logix-base.json.
		return http.StatusInternalServerError, err.Error()
	case errors.As(err, &se):
		return http.StatusConflict, se.Error()
	case errors.As(err, new(*deploy.KeyswitchError)), errors.As(err, new(*deploy.PlanMismatchError)), errors.As(err, new(*deploy.PlanChangedError)),
		errors.As(err, new(*deploy.ConfirmError)), errors.As(err, new(*deploy.MismatchError)),
		errors.As(err, new(*deploy.ModulesRemovedError)), errors.As(err, new(*deploy.EmbeddedModuleResetError)),
		errors.As(err, new(*deploy.RunAfterError)),
		errors.As(err, new(*deploy.ControllerChangedError)), errors.As(err, new(*deploy.ReadBackError)),
		errors.As(err, new(*deploy.FlagDownloadsRefusedError)), errors.As(err, new(*deploy.WritesRefusedError)):
		// Refused before anything was sent (a keyswitch: before the
		// download, the controller still running; a plan mismatch: before
		// it too, and the message says when naut had stopped the
		// controller for it; target.logix.downloads
		// not allowed, #1795; target.logix.writes not allowed, an online
		// edit).
		return http.StatusConflict, err.Error()
	case errors.As(err, new(*deploy.WritesUnsetError)):
		// The server's bug, not the request's: nothing was sent.
		return http.StatusInternalServerError, err.Error()
	case errors.As(err, &de):
		var lines []string
		for _, d := range de.Diags {
			lines = append(lines, d.String())
		}
		return http.StatusUnprocessableEntity, "outside the Logix v1 subset:\n" + strings.Join(lines, "\n")
	case errors.As(err, new(*deploy.FBDRefusedError)), errors.As(err, new(*deploy.FBDDownloadRefusedError)):
		return http.StatusUnprocessableEntity, err.Error()
	case errors.As(err, &nd):
		return http.StatusUnprocessableEntity, err.Error() + ". Download the project to the controller (nautilus: Download Project to Logix Controller, or `naut logix deploy --download` for its plan) — it stops the controller."
	case errors.As(err, new(*deploy.SessionChangedError)):
		// An online edit refused unsent: the controller changed since the
		// session read it (#1757). One whose new plan needs a download is
		// answered as that, above, with its message.
		return http.StatusConflict, err.Error()
	case errors.As(err, &ve):
		return http.StatusBadGateway, err.Error() + ": " + strings.Join(ve.Diffs, "; ")
	default:
		return http.StatusBadGateway, err.Error()
	}
}

// errorEvent is the stream's answer to a refused or failed deploy. A
// download the controller refused for its mode says so in plain words,
// with needsProgramMode set (the editor offers the Program-mode download)
// and the SDK's own error, status lines and all, as detail.
func errorEvent(err error) map[string]any {
	code, msg := deployError(err)
	ev := map[string]any{"event": "error", "status": code, "error": msg}
	if outcomeUnknown(err) {
		ev["outcome"] = "unknown"
	} else if errors.As(err, new(*deploy.PlanAgainError)) || errors.As(err, new(*deploy.ControllerChangedError)) {
		ev["planAgain"] = true
	}
	var se *deploy.StartStateError
	if errors.As(err, &se) {
		ev["needsProgramMode"] = true
		if se.Raw != nil {
			ev["detail"] = se.Raw.Error()
		}
	}
	return ev
}

// outcomeUnknown says a deploy failed after its write to the controller
// began: the controller may hold the new program (#1404).
func outcomeUnknown(err error) bool {
	var ou *deploy.OutcomeUnknownError
	return errors.As(err, &ou)
}

// deployRequest is the body of POST /api/logix/deploy.
type deployRequest struct {
	Mode          string `json:"mode"`
	Source        string `json:"source"`
	BaseHash      string `json:"baseHash"`
	ProgramMode   bool   `json:"programMode"`
	ResetValues   bool   `json:"resetValues"`
	RemoveModules bool   `json:"removeModules"`
	ChangeModules bool   `json:"changeModules"`
	Confirm       string `json:"confirm"`
	Plan          string `json:"plan"`
	// Routine names a recorded project's routine (recorded.go).
	Routine string `json:"routine"`
}

// deployStream is POST /api/logix/deploy: an online edit or a download,
// its progress streamed as NDJSON.
func (p *programPlane) deployStream(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	if code, msg := p.auth(r, server.PermDeploy); code != 0 {
		server.WriteRefusal(w, code, msg)
		return
	}
	var req deployRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Source == "" {
		writeJSON(w, http.StatusBadRequest, "body must be {\"mode\": \"online\"|\"plan\"|\"download\", \"source\": \"...\"}")
		return
	}
	if p.rec != nil {
		p.deployRecorded(w, r, req, started)
		return
	}
	switch req.Mode {
	case "online":
	case "plan", "download":
		if p.cfg.Download == nil || p.cfg.Plan == nil {
			writeJSON(w, http.StatusNotImplemented, "this server does not download; run `naut logix deploy --download`")
			return
		}
		if req.Mode == "download" && (strings.TrimSpace(req.Confirm) == "" || req.Plan == "") {
			writeJSON(w, http.StatusBadRequest, "a download STOPS the controller, so it needs the plan it was reviewed on and the controller's name typed to confirm it. Update the Nautilus extension: downloads now need a typed confirm (\"plan\" and \"confirm\" in the body; \"yes\" is no longer enough)")
			return
		}
	default:
		writeJSON(w, http.StatusBadRequest, "mode must be \"online\", \"plan\" or \"download\"")
		return
	}
	if !p.begin(w, req.BaseHash, req.Mode != "plan") {
		return
	}
	// The plane is let go of when the report is out, before a warm-up.
	var endOnce sync.Once
	end := func() { endOnce.Do(p.end) }
	defer end()

	st := openStream(w)
	defer st.close()
	emit, progress := st.emit, st.progress

	ctx, cancel := context.WithTimeout(r.Context(), p.timeout())
	defer cancel()
	var rep *deploy.Report
	var err error
	do := DownloadOptions{ProgramMode: req.ProgramMode, ResetValues: req.ResetValues, RemoveModules: req.RemoveModules, ChangeModules: req.ChangeModules, Confirm: req.Confirm, Plan: req.Plan, Requester: p.requester(r)}
	if req.Mode == "plan" {
		progress("working out what a download to " + p.where() + " would do (nothing is sent)")
		rep, err = p.cfg.Plan(ctx, req.Source, do, progress)
		if err == nil && rep.Plan == nil {
			err = errors.New("the build reported no download plan")
		}
		if err != nil {
			emit(errorEvent(err))
			return
		}
		emit(map[string]any{"event": "done", "applied": "plan", "plan": rep.Plan, "lines": rep.Plan.Lines(),
			"confirm": rep.Plan.Confirmation(), "elapsedMs": time.Since(started).Milliseconds()})
		return
	}
	if req.Mode == "download" {
		progress("starting a download to " + p.where())
		rep, err = p.cfg.Download(ctx, req.Source, do, progress)
	} else {
		progress("starting an online edit on " + p.where())
		rep, err = p.cfg.Deploy(WithRequester(ctx, p.requester(r)), req.Source, progress)
	}
	p.changed(rep, err)
	if err != nil {
		if outcomeUnknown(err) {
			server.MarkOutcomeUnknown(w)
		}
		emit(errorEvent(err))
		return
	}
	body := p.applied(req.Source, rep, started)
	body["event"] = "done"
	if rep.ModeWarning != "" {
		server.JournalWarning(w, rep.ModeWarning)
	}
	emit(body)
	if req.Mode != "download" || p.cfg.Warm == nil {
		return
	}
	// The report is out and the plane free; the warm-up is the next
	// edit's. Unlike a deploy past its write to the controller (#1404),
	// it stops if the request goes away (a stopping serve), and the next
	// edit then opens the session itself.
	end()
	p.cfg.Warm(ctx, progress)
}

// stream is an NDJSON answer.
type stream struct {
	w    http.ResponseWriter
	rc   *http.ResponseController
	mu   sync.Mutex
	open bool
}

func openStream(w http.ResponseWriter) *stream {
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	st := &stream{w: w, rc: http.NewResponseController(w), open: true}
	// The headers now, not with the first line: a warm edit's first line
	// can be seconds away, and its report the first thing it says.
	_ = st.rc.Flush()
	return st
}

func (st *stream) emit(v any) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if !st.open {
		return
	}
	_ = json.NewEncoder(st.w).Encode(v)
	_ = st.rc.Flush()
}

func (st *stream) progress(msg string) {
	st.emit(map[string]string{"event": "progress", "message": msg})
}

// close ends what the handler may write: a line that comes later is lost.
func (st *stream) close() {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.open = false
}

// runAfter is POST /api/logix/run: the controller back in Run after a
// verified download from this plane that found it running.
func (p *programPlane) runAfter(w http.ResponseWriter, r *http.Request) {
	if code, msg := p.auth(r, server.PermDeploy); code != 0 {
		server.WriteRefusal(w, code, msg)
		return
	}
	if p.cfg.RunAfter == nil {
		writeJSON(w, http.StatusNotImplemented, "this server does not change the controller's mode; run `naut logix mode --yes run`")
		return
	}
	p.mu.Lock()
	if p.busy {
		p.mu.Unlock()
		writeJSON(w, http.StatusConflict, "a deploy is in progress on this controller")
		return
	}
	if !p.runnable || time.Now().After(p.runnableUntil) {
		p.runnable = false
		p.mu.Unlock()
		writeJSON(w, http.StatusConflict, "nautilus puts the controller back in Run only right after a verified download that found it running; use `naut logix mode --yes run`")
		return
	}
	p.busy, p.runnable = true, false
	p.mu.Unlock()
	defer p.end()
	ctx, cancel := context.WithTimeout(r.Context(), p.timeout())
	defer cancel()
	mode, err := p.cfg.RunAfter(ctx, p.requester(r))
	if fr := new(deploy.FlagDownloadsRefusedError); errors.As(err, &fr) {
		// target.logix.downloads does not allow it (#1795): nothing sent,
		// so the offer stands, to take up once the setting allows it.
		p.mu.Lock()
		p.runnable = true
		p.mu.Unlock()
		writeAny(w, http.StatusConflict, map[string]string{"error": fr.Error(), "mode": mode})
		return
	}
	if p.deployed != nil {
		p.deployed()
	}
	if err != nil {
		writeAny(w, http.StatusBadGateway, map[string]string{"error": "putting the controller in Run: " + err.Error(), "mode": mode})
		return
	}
	writeAny(w, http.StatusOK, map[string]string{"mode": mode})
}

// inRun says a controller mode is Run or Remote Run.
func inRun(mode string) bool {
	m := strings.ToLower(strings.TrimSpace(mode))
	return m == "run" || m == "remote run"
}

// where names the controller a deploy goes to, for its first line.
func (p *programPlane) where() string {
	if p.cfg.CommPath != "" {
		return p.cfg.CommPath
	}
	if p.cfg.Controller != "" {
		return p.cfg.Controller
	}
	return "the controller"
}

func writeAny(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
