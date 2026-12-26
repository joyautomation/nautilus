package facade

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/joyautomation/nautilus/logix/deploy"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/server"
)

// The program plane of a project that records its Logix programs
// (target.logix.programs): several routines, each with its own file, and
// an online edit that sends one of them.
//
// A push goes in two steps, because what it compares is the whole
// controller and not one routine. POST /api/logix/deploy with mode
// "online-plan" uploads the controller and answers what the edit would
// send, what else differs and is NOT sent, and a token; nothing is sent.
// Mode "online" must carry that token ("plan"), and sends exactly that
// plan or nothing: a token of another plan, one older than editPlanFor or
// one used before is refused (409, "planAgain": true). The server holds
// one plan: a new one takes the place of the one before it.
//
// The routine is the one of the file pushed, by its PROGRAM name
// ("routine", "Program/Routine", names it outright). The text pushed must
// be the file on disk (409, "saveFirst": true, when it is not): the other
// routines and the manifest are read from there too, and a plan made of
// half of each compares what exists nowhere.
//
// An edit takes minutes, so a client can be gone when it ends. From the
// import on the edit runs to its end all the same (logix/deploy, #1404),
// and GET /api/program answers how it ended as "lastEdit", with the token
// of its plan, for a client that comes back to ask.
//
// PUT /api/program, which has no room for a plan, is refused.

// RecordedPlane is the routines behind a ProgramPlane whose project records
// its Logix programs.
type RecordedPlane struct {
	// Routines lists the routines that have a file, in the manifest's
	// order and as the files are now.
	Routines func() ([]Routine, error)
	// Plan works out the online edit of one routine ("Program/Routine")
	// against the controller. It changes nothing on it.
	Plan func(ctx context.Context, routine string, progress func(string)) (*EditPlan, error)
}

// Routine is one recorded routine's file.
type Routine struct {
	Name     string // "Program/Routine", as the controller names it
	POU      string // the name its file's PROGRAM line has
	File     string // the file, from the project's directory
	Language string // "ld", "st" or "fbd"
	Source   string // the file's text
}

// EditPlan is what an online edit of one routine would do.
type EditPlan struct {
	// Token names this plan.
	Token string
	// Lines say what goes and what differs and does not.
	Lines []string
	// Refused is why the edit would not go, "" when it would.
	Refused string
	// Same says there is nothing to send.
	Same bool
	// Send sends the plan, or nothing. The plane calls it at most once.
	Send func(ctx context.Context, progress func(string)) (*deploy.Report, error)
}

// editPlanFor is how long after it was made an online edit's plan may be
// sent.
var editPlanFor = 10 * time.Minute

// recordedState is what the plane knows of a recorded project, guarded by
// programPlane.mu.
type recordedState struct {
	routines []Routine           // at the start; Source is what was sent since
	last     map[string]lastEdit // folded routine name → how its last edit ended
	lastAt   map[string]time.Time
	held     *heldPlan
}

// heldPlan is the one plan that may be sent.
type heldPlan struct {
	plan *EditPlan
	// id is what the client sends the plan by, and what lastEdit names its
	// push by: one plan has the same EditPlan.Token however often it is
	// made, and an earlier push of it must not answer for a later one.
	id      string
	routine Routine
	at      time.Time
}

// lastEdit is how a routine's last online edit ended, for GET /api/program.
type lastEdit struct {
	Routine string `json:"routine"`
	// Plan is the token the plan it sent was answered with.
	Plan string `json:"plan"`
	At   int64  `json:"at"`
	// Result is "ok", "failed" (the controller was not changed) or
	// "unknown" (it may have been).
	Result string `json:"result"`
	// Error is the message the client was sent, or would have been.
	Error    string   `json:"error,omitempty"`
	Status   int      `json:"status,omitempty"`
	Mode     string   `json:"mode,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
}

// routineSummary is one routine in GET /api/program's directory, the
// runtime's shape (server.programSummary) and the routine's own names.
type routineSummary struct {
	Task     string `json:"task"`
	POU      string `json:"pou"`
	Language string `json:"language"`
	Hash     string `json:"hash"`
	Dirty    bool   `json:"dirty"`
	Routine  string `json:"routine"`
	File     string `json:"file"`
}

func newRecordedState(r *RecordedPlane) (*recordedState, error) {
	rs, err := r.Routines()
	if err != nil {
		return nil, err
	}
	if len(rs) == 0 {
		return nil, errors.New("the project records no routine with a file")
	}
	return &recordedState{routines: rs, last: map[string]lastEdit{}, lastAt: map[string]time.Time{}}, nil
}

// getRecorded is GET /api/program: the routine ?pou= names, or the first
// one, and the directory of them all.
func (p *programPlane) getRecorded(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	rt := p.rec.routines[0]
	if pou := r.URL.Query().Get("pou"); pou != "" {
		var err error
		if rt, err = pickRoutine(p.rec.routines, "", pou); err != nil {
			writeAny(w, http.StatusNotFound, map[string]string{"error": err.Error(), "target": "logix"})
			return
		}
	}
	info := p.info(rt.Source, rt.Language)
	info.Routine, info.File, info.PlanEdits = rt.Name, rt.File, true
	k := strings.ToLower(rt.Name)
	if at, ok := p.rec.lastAt[k]; ok {
		info.CompiledAt = at.UnixMilli()
	}
	if le, ok := p.rec.last[k]; ok {
		info.LastEdit = &le
	}
	for _, x := range p.rec.routines {
		info.Programs = append(info.Programs, routineSummary{
			Task: "main", POU: x.POU, Language: x.Language, Hash: sourceHash(x.Source), Routine: x.Name, File: x.File,
		})
	}
	writeAny(w, http.StatusOK, info)
}

// pickRoutine is the routine named ("Program/Routine"), or the one whose
// file has the PROGRAM name pou.
func pickRoutine(rs []Routine, name, pou string) (Routine, error) {
	var found []Routine
	var all, names []string
	for _, r := range rs {
		all = append(all, r.Name)
		if name != "" && strings.EqualFold(r.Name, name) || name == "" && strings.EqualFold(r.POU, pou) {
			found, names = append(found, r), append(names, r.Name)
		}
	}
	switch {
	case len(found) == 1:
		return found[0], nil
	case len(found) > 1:
		return Routine{}, fmt.Errorf("PROGRAM %s is in the files of %d routines (%s): name the one you mean in \"routine\"", pou, len(found), strings.Join(names, ", "))
	case name != "":
		return Routine{}, fmt.Errorf("the project records no routine %s with a file: %s", name, strings.Join(all, ", "))
	}
	return Routine{}, fmt.Errorf("the project records no routine whose file says PROGRAM %s (target.logix.programs): %s", pou, strings.Join(all, ", "))
}

// planFirst answers a push that comes without a plan: an extension, or a
// script, that does not know a recorded project's takes two steps. The
// words must not be ones an older extension offers "Push Anyway" or
// "Download Project" for.
const planFirst = "nothing sent: this project records several routines (target.logix.programs), so a push first shows what it would send and what it leaves. " +
	"Update the Nautilus extension, or run `naut logix deploy --online` in the project"

// deployRecorded is POST /api/logix/deploy on a recorded project.
func (p *programPlane) deployRecorded(w http.ResponseWriter, r *http.Request, req deployRequest, started time.Time) {
	switch req.Mode {
	case "online-plan":
		p.planRecorded(w, r, req, started)
	case "online":
		p.sendRecorded(w, r, req, started)
	case "plan", "download":
		writeJSON(w, http.StatusNotImplemented, "the editor does not download a project that records its Logix programs yet: run `naut logix deploy --download` in the project, which prints the plan and sends nothing until you confirm it")
	default:
		writeJSON(w, http.StatusBadRequest, "mode must be \"online-plan\" or \"online\"")
	}
}

func (p *programPlane) planRecorded(w http.ResponseWriter, r *http.Request, req deployRequest, started time.Time) {
	rs, err := p.cfg.Recorded.Routines()
	if err != nil {
		writeJSON(w, http.StatusConflict, "nothing sent: "+err.Error())
		return
	}
	rt, err := pickRoutine(rs, req.Routine, runtime.POUOf(req.Source))
	if err != nil {
		writeJSON(w, http.StatusConflict, "nothing sent: "+err.Error())
		return
	}
	if foldText(rt.Source) != foldText(req.Source) {
		writeAny(w, http.StatusConflict, map[string]any{"saveFirst": true,
			"error": "nothing sent: " + rt.File + " on disk is not the text you push, and the plan reads the project from disk: save it first"})
		return
	}
	if !p.begin(w, "", false) {
		return
	}
	defer p.end()
	// The plan before this one is no longer the one the person looks at.
	p.take("")
	st := openStream(w)
	defer st.close()
	ctx, cancel := context.WithTimeout(r.Context(), p.timeout())
	defer cancel()
	st.progress("working out an online edit of " + rt.Name + " on " + p.where() + " (nothing is sent)")
	ep, err := p.cfg.Recorded.Plan(WithRequester(ctx, p.requester(r)), rt.Name, st.progress)
	if err != nil {
		st.emit(errorEvent(err))
		return
	}
	plan := map[string]any{"routine": rt.Name, "file": rt.File}
	switch {
	case ep.Refused != "":
		plan["refused"] = ep.Refused
	case !ep.Same && ctx.Err() == nil:
		h := &heldPlan{plan: ep, id: ep.Token + "-" + rand.Text(), routine: rt, at: time.Now()}
		plan["token"] = h.id
		p.mu.Lock()
		p.rec.held = h
		p.mu.Unlock()
	}
	lines := ep.Lines
	if lines == nil {
		lines = []string{}
	}
	st.emit(map[string]any{"event": "done", "applied": "online plan", "same": ep.Same, "plan": plan, "lines": lines,
		"elapsedMs": time.Since(started).Milliseconds()})
}

// take hands out the held plan when token is its own and it is not too
// old, and in every case lets go of the plan it names: no plan is sent
// twice. With "" it only lets go of whatever is held.
func (p *programPlane) take(token string) (h *heldPlan, why string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	h = p.rec.held
	switch {
	case token == "":
		p.rec.held = nil
		return nil, ""
	case h == nil || h.id != token:
		return nil, "the plan you looked at is not the one the server holds: another plan was made since, or this one was sent already"
	}
	p.rec.held = nil
	if time.Since(h.at) > editPlanFor {
		return nil, fmt.Sprintf("the plan you looked at is more than %d minutes old", int(editPlanFor.Minutes()))
	}
	return h, ""
}

func (p *programPlane) sendRecorded(w http.ResponseWriter, r *http.Request, req deployRequest, started time.Time) {
	if req.Plan == "" {
		writeJSON(w, http.StatusConflict, planFirst)
		return
	}
	if !p.begin(w, "", true) {
		return
	}
	defer p.end()
	h, why := p.take(req.Plan)
	if h != nil && foldText(h.routine.Source) != foldText(req.Source) {
		h, why = nil, "the text you push is not the one the plan was made for"
	}
	if h == nil {
		writeAny(w, http.StatusConflict, map[string]any{"error": "nothing sent: " + why + ". Plan the edit again", "planAgain": true})
		return
	}
	st := openStream(w)
	defer st.close()
	ctx, cancel := context.WithTimeout(r.Context(), p.timeout())
	defer cancel()
	st.progress("starting an online edit of " + h.routine.Name + " on " + p.where())
	rep, err := h.plan.Send(WithRequester(ctx, p.requester(r)), st.progress)
	p.changed(rep, err)
	// The record before the answer: whoever the answer does not reach asks
	// for it, and must not find the edit neither running nor ended.
	p.ended(h, rep, err)
	if err != nil {
		if outcomeUnknown(err) {
			server.MarkOutcomeUnknown(w)
		}
		st.emit(errorEvent(err))
		return
	}
	body := reportBody(rep, started)
	body["hash"], body["routine"], body["event"] = sourceHash(h.routine.Source), h.routine.Name, "done"
	if rep.ModeWarning != "" {
		server.JournalWarning(w, rep.ModeWarning)
	}
	st.emit(body)
}

// ended records how h's edit ended, and what the controller runs now when
// it went.
func (p *programPlane) ended(h *heldPlan, rep *deploy.Report, err error) {
	k, now := strings.ToLower(h.routine.Name), time.Now()
	le := lastEdit{Routine: h.routine.Name, Plan: h.id, At: now.UnixMilli(), Result: "ok"}
	if rep != nil {
		le.Mode, le.Warnings = rep.ModeAfter, rep.Warnings
	}
	if err != nil {
		le.Result = "failed"
		le.Status, le.Error = deployError(err)
		if outcomeUnknown(err) {
			le.Result = "unknown"
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.rec.last[k] = le
	if err != nil {
		return
	}
	p.rec.lastAt[k] = now
	for i := range p.rec.routines {
		if strings.ToLower(p.rec.routines[i].Name) == k {
			p.rec.routines[i] = h.routine
			return
		}
	}
	p.rec.routines = append(p.rec.routines, h.routine) // recorded since the start
}

// foldText is a file's text as the plan reads it: without a byte order
// mark, its lines ended one way. An editor's buffer has no mark and may
// end its lines as it likes.
func foldText(s string) string {
	return strings.ReplaceAll(strings.TrimPrefix(s, "\ufeff"), "\r\n", "\n")
}
