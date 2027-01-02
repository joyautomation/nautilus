package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/joyautomation/nautilus/audit"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/logix/deploy"
	"github.com/joyautomation/nautilus/logix/logixd"
)

// A download confirmed by flags (`naut logix deploy --download --yes
// --confirm NAME --plan TOKEN`, `naut logix download --project ... --yes
// --confirm NAME`: what a script or a pipeline types) to a target whose manifest
// allows it leaves an audit entry in the project's journal (#1784): the
// CLI writes it itself, with or without a runtime around, in the same
// format and chain `naut run` writes and `naut audit verify` walks.
//
// The entries:
//
//   - logix.download, result unknown: the intent, fsynced right before
//     anything changes the controller. A download whose journal cannot
//     take it is refused, nothing sent.
//   - logix.download.resolved, detail.resolves = the intent's id: how it
//     ended (verified, downloaded but not verified, refused, outcome
//     unknown). An intent no entry resolves is a download whose outcome
//     is unknown: the command was killed while it ran.
//   - logix.download, result refused, with no intent: a download a check
//     refused before anything was sent.
//
// Who ran it is what the machine says: the OS user and, in a pipeline,
// the pipeline's own variables. Both are self-asserted, and the entry
// says so. The logixd token is never in it.
//
// A mode change by `naut logix mode <project-dir>` and a download from
// the editor through `naut logix serve --project` leave the same pair
// (#1795), logix.mode / logix.mode.resolved for a mode change, when the
// manifest sets audit.path; without one they record nothing and go as
// before.
//
// A write target.logix.writes refuses (an online edit: logix.edit; a
// mode change: logix.mode) leaves one entry, result refused, nothing
// sent, when the manifest sets audit.path (logixwrites.go). An online
// edit it allows (the editor's, `naut logix deploy --online`, an online
// `naut logix push`) leaves the pair: logix.edit, result unknown, at the
// edit's point of no return, then logix.edit.resolved (verified,
// refused, outcome unknown). Each names who asked, the controller, its
// comm path, and the program, routine and counts the edit touches,
// never its source. An edit that changes nothing leaves none.
const (
	actionLogixDownload         = "logix.download"
	actionLogixDownloadResolved = "logix.download.resolved"
	actionLogixMode             = "logix.mode"
	actionLogixModeResolved     = "logix.mode.resolved"
	// actionLogixEdit is an online edit: its intent, or one refused
	// before anything was sent.
	actionLogixEdit         = "logix.edit"
	actionLogixEditResolved = "logix.edit.resolved"

	outcomeVerified    = "verified"
	outcomeNotVerified = "downloaded, not verified"
	outcomeRefused     = "refused"
	// outcomeNotDownloadedStopped is a download refused after naut had put
	// the controller in Program mode for it: the old program, stopped. Its
	// result is error: refused says nothing was changed.
	outcomeNotDownloadedStopped = "not downloaded, the controller is stopped"
	// outcomeNotDownloadedAfterStop is the same where logixd found the
	// controller running again, or another one: stopped is not known.
	outcomeNotDownloadedAfterStop = "not downloaded, after naut had stopped the controller"
	outcomeUnknown                = "outcome unknown"
	outcomeNothingToSay           = "nothing sent"
	outcomeModeChanged            = "mode changed"
	// outcomeImported: an online push the agent took, not read back.
	outcomeImported = "imported, not verified"
)

// resolvedAction is the action of the entry that resolves an intent.
var resolvedAction = map[string]string{
	actionLogixDownload: actionLogixDownloadResolved,
	actionLogixMode:     actionLogixModeResolved,
	actionLogixEdit:     actionLogixEditResolved,
}

// downloadAudit is one command's journal and the fields its entries
// share. Nil records nothing (a download that is not confirmed by flags).
//
// The journal is opened for each entry and closed after it, never held
// across the build and the download: a `naut run` that starts on the
// same audit.path meanwhile gets its journal. An entry that cannot be
// written then is a refusal before the download (the intent) or an
// unresolved intent after it, which reads as outcome unknown.
type downloadAudit struct {
	// record writes an entry durably (recordIn; a test makes it fail).
	record func(audit.Entry) (audit.Entry, error)
	// action is the intent's action (actionLogixDownload, or
	// actionLogixMode); its resolution's is resolvedAction[action].
	action string
	// source is the entries' audit source: audit.SourceCLI, or
	// audit.SourceIDE for a download from the editor through serve.
	source string
	// secrets are values never written (the logixd token).
	secrets []string
	dir     string // the journal's directory, absolute
	user    string
	target  string         // the controller's name
	fields  map[string]any // what every entry carries
	intent  string         // the intent entry's id, "" before one
	done    bool           // a refusal or an outcome is recorded
	stderr  io.Writer
}

// openDownloadAudit opens the journal a download confirmed by flags
// records in: the manifest's audit.path, relative to the working
// directory as naut run's and naut audit verify's are. No audit.path, or
// a journal that cannot be opened (unwritable, or held by a running naut
// run), refuses the download: the error says so and how to fix it.
func openDownloadAudit(cfg *project.AuditConfig, manifest, command string, getenv func(string) string, stderr io.Writer) (*downloadAudit, error) {
	if cfg == nil || strings.TrimSpace(cfg.Path) == "" {
		return nil, fmt.Errorf("%s sets no audit.path, and a download confirmed by flags records an audit entry somewhere that outlives this run (#1784); nothing sent. "+
			"Set audit.path: <a durable directory> in the manifest (absolute, outside a pipeline's checkout, which is thrown away)", manifest)
	}
	return openWriteAudit(cfg, command, actionLogixDownload, "a download confirmed by flags", getenv, stderr)
}

// openOptionalAudit opens the journal a write the manifest does not opt
// into still records in when it can (#1795): a mode change by naut logix
// mode, a download from the editor. No audit.path records nothing (nil,
// and the write goes as before). A journal the manifest names that cannot
// be opened refuses the write: what refuses it (what) and the fix.
func openOptionalAudit(cfg *project.AuditConfig, command, action, what string, getenv func(string) string, stderr io.Writer) (*downloadAudit, error) {
	if cfg == nil || strings.TrimSpace(cfg.Path) == "" {
		return nil, nil
	}
	return openWriteAudit(cfg, command, action, what, getenv, stderr)
}

// openWriteAudit opens the journal at cfg's audit.path for command's entries,
// action the intent's. what names the write in a refusal.
func openWriteAudit(cfg *project.AuditConfig, command, action, what string, getenv func(string) string, stderr io.Writer) (*downloadAudit, error) {
	dir, _ := (&project.Project{Audit: cfg}).AuditJournal()
	abs, err := filepath.Abs(dir)
	if err != nil {
		abs = dir
	}
	// Opened once now, to refuse before anything is asked of the agent.
	j, err := audit.OpenFile(abs, audit.FileOptions{})
	if err != nil {
		return nil, fmt.Errorf("the audit journal at %s (audit.path) cannot be opened, and %s is not sent without its audit entry: %v; nothing sent. "+
			"Set audit.path to a writable directory that no running naut run holds", abs, what, err)
	}
	_ = j.Close()
	who := processUser()
	if who == "" {
		who = "unknown"
	}
	fields := map[string]any{"command": command, "identity": "self-asserted"}
	if p := pipelineIdentity(getenv); p != "" {
		fields["pipeline"] = p
	}
	a := &downloadAudit{record: func(e audit.Entry) (audit.Entry, error) { return recordIn(abs, e) }, action: action, source: audit.SourceCLI, dir: abs, user: "os:" + who, fields: fields, stderr: stderr}
	if downloadAuditOpened != nil {
		downloadAuditOpened(a)
	}
	return a, nil
}

// downloadAuditOpened, when set (by a test), sees each journal a download
// opens.
var downloadAuditOpened func(*downloadAudit)

// recordInMu serialises recordIn.
var recordInMu sync.Mutex

// recordIn writes e to the journal in dir, opened for it and closed
// after: durable when it returns without an error.
func recordIn(dir string, e audit.Entry) (audit.Entry, error) {
	// One at a time in this process: the journal locks its directory
	// while it is open, and a second open would be refused, not wait
	// (naut logix serve records set-values beside its online edits).
	recordInMu.Lock()
	defer recordInMu.Unlock()
	j, err := audit.OpenFile(dir, audit.FileOptions{})
	if err != nil {
		return audit.Entry{}, err
	}
	got, err := j.Record(e)
	if cerr := j.Close(); err == nil && cerr != nil {
		err = cerr
	}
	return got, err
}

// keepSecret makes sure s is never written to an entry.
func (a *downloadAudit) keepSecret(s string) {
	// A secret too short to be one would garble unrelated text.
	if a != nil && len(strings.TrimSpace(s)) >= 8 {
		a.secrets = append(a.secrets, s)
	}
}

// userInfo is a URL's user information (scheme://user:password@), which
// a logixd URL in an error or a refusal may carry: up to the last @
// before the path, as url.Parse reads it, so a password with an @ in it
// goes whole.
var userInfo = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)[^/\s"']*@`)

// scrub takes credentials out of a text bound for the journal: a URL's
// user information and every secret the command holds.
func (a *downloadAudit) scrub(s string) string {
	s = userInfo.ReplaceAllString(s, "$1")
	for _, x := range a.secrets {
		s = strings.ReplaceAll(s, x, "[redacted]")
	}
	return s
}

// scrubAll applies scrub to every string in v (maps and slices too).
func (a *downloadAudit) scrubAll(v any) any {
	switch t := v.(type) {
	case string:
		return a.scrub(t)
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, x := range t {
			out[k] = a.scrubAll(x)
		}
		return out
	case []string:
		out := make([]string, len(t))
		for i, x := range t {
			out[i] = a.scrub(x)
		}
		return out
	}
	return v
}

// pipelineIdentity names the pipeline run from its own variables ("" on
// a workstation): GitHub Actions, GitLab CI, Jenkins and Azure Pipelines,
// else a bare CI=true. Self-asserted, like the OS user.
func pipelineIdentity(getenv func(string) string) string {
	join := func(parts ...string) string {
		var out []string
		for i := 0; i+1 < len(parts); i += 2 {
			if v := strings.TrimSpace(getenv(parts[i+1])); v != "" {
				out = append(out, parts[i]+capText(v, 200))
			}
		}
		return strings.Join(out, " ")
	}
	switch {
	case getenv("GITHUB_ACTIONS") == "true":
		return "github-actions " + join("repo=", "GITHUB_REPOSITORY", "workflow=", "GITHUB_WORKFLOW", "run=", "GITHUB_RUN_ID", "actor=", "GITHUB_ACTOR")
	case getenv("GITLAB_CI") == "true":
		return "gitlab-ci " + join("project=", "CI_PROJECT_PATH", "job=", "CI_JOB_ID", "user=", "GITLAB_USER_LOGIN")
	case getenv("JENKINS_URL") != "":
		return "jenkins " + join("job=", "JOB_NAME", "build=", "BUILD_NUMBER")
	case getenv("TF_BUILD") != "":
		return "azure-pipelines " + join("repo=", "BUILD_REPOSITORY_NAME", "build=", "BUILD_BUILDID", "requested-for=", "BUILD_REQUESTEDFOR")
	case strings.EqualFold(getenv("CI"), "true"):
		return "ci"
	}
	return ""
}

// capText cuts s to n bytes at most, marking the cut.
func capText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// agentURL is a logixd URL fit for the journal: any user information
// (a token someone put in the URL), query or fragment is dropped, with
// or without a scheme (logixd.BareURL).
func agentURL(raw string) string { return logixd.BareURL(raw) }

// set adds fields every later entry carries. Nil-safe.
func (a *downloadAudit) set(kv map[string]any) {
	if a == nil {
		return
	}
	for k, v := range kv {
		if v == nil || v == "" {
			continue
		}
		a.fields[k] = v
	}
}

// setTarget names the controller the entries are about.
func (a *downloadAudit) setTarget(name string) {
	if a != nil && name != "" {
		a.target = name
	}
}

// fromReport takes the controller's identity and the plan from a
// deploy's report.
func (a *downloadAudit) fromReport(rep *deploy.Report) {
	if a == nil || rep == nil || rep.Plan == nil {
		return
	}
	p := rep.Plan
	a.setTarget(p.Controller)
	a.set(map[string]any{"serial": p.Serial, "planNow": p.Token, "modeBefore": p.Mode})
}

func (a *downloadAudit) entry(action, result string, extra map[string]any) audit.Entry {
	d := make(map[string]any, len(a.fields)+len(extra))
	for k, v := range a.fields {
		d[k] = v
	}
	for k, v := range extra {
		if v == nil || v == "" {
			continue
		}
		d[k] = v
	}
	d = a.scrubAll(d).(map[string]any)
	return audit.Entry{User: a.user, Source: a.source, Action: action, Target: a.scrub(a.target), Result: result, Detail: d}
}

// Intent records the download about to be sent, durable before it is:
// an error means it must not be sent. The note names the entry and the
// journal, for the loud line.
func (a *downloadAudit) Intent() (string, error) {
	if a == nil {
		return "", nil
	}
	e, err := a.record(a.entry(a.action, audit.ResultUnknown, map[string]any{"outcome": "sending"}))
	if err != nil {
		return "", err
	}
	a.intent = e.ID
	return fmt.Sprintf("; audit entry %s -> %s", e.ID, a.dir), nil
}

// ref is the intent's id and who ran it, for the agent's log (#1832):
// empty before an intent (and for no journal at all), so a request made
// then carries nothing.
func (a *downloadAudit) ref() (id, user string) {
	if a == nil {
		return "", ""
	}
	// Who ran it, as the entry's user and pipeline fields say it, so the
	// log and the journal name the same principal.
	if p, _ := a.fields["pipeline"].(string); p != "" {
		return a.intent, a.user + " (" + p + ")"
	}
	return a.intent, a.user
}

// withRef is ctx with this journal's entry attached to the controller
// writes made under it (logixd.WithAudit).
func (a *downloadAudit) withRef(ctx context.Context) context.Context {
	if a == nil {
		return ctx
	}
	return logixd.WithAudit(ctx, a.ref)
}

// Refused records a download refused with nothing sent: on its own
// before an intent, resolving the intent after one (the SDK refused the
// download before it began).
func (a *downloadAudit) Refused(reason string) {
	a.resolve(audit.ResultRefused, outcomeRefused, map[string]any{"reason": capText(reason, 2000)})
}

// Outcome records how a sent download ended.
func (a *downloadAudit) Outcome(result, outcome string, extra map[string]any) {
	a.resolve(result, outcome, extra)
}

func (a *downloadAudit) resolve(result, outcome string, extra map[string]any) {
	if a == nil || a.done {
		return
	}
	a.done = true
	d := map[string]any{"outcome": outcome}
	for k, v := range extra {
		d[k] = v
	}
	action := a.action
	if a.intent != "" {
		action = resolvedAction[a.action]
		d["resolves"] = a.intent
	}
	if _, err := a.record(a.entry(action, result, d)); err != nil {
		fmt.Fprintf(a.stderr, "audit: WARNING: the %s's %s could not be journalled in %s: %v\n", a.action, outcome, a.dir, err)
	}
}

// Close ends the command's record. code is the
// command's exit code: an outcome no path recorded is recorded here, as
// unknown after an intent (never claim more than is known) and as a
// refusal before one.
func (a *downloadAudit) Close(code int) {
	if a == nil {
		return
	}
	if !a.done {
		if a.intent != "" {
			a.Outcome(audit.ResultUnknown, outcomeUnknown, map[string]any{"reason": fmt.Sprintf("the command ended (exit %d) without saying how the %s ended", code, a.action)})
		} else {
			a.Refused(fmt.Sprintf("the command ended (exit %d) before anything was sent", code))
		}
	}
}

// modeOutcome records how a mode change ended from its error and the
// modes read before and after it (#1837): changed without an error; a
// refusal before the intent, or after it with the controller still in
// its mode before; otherwise unknown, since logixd changes the mode and
// reads it back in one call.
func (a *downloadAudit) modeOutcome(modeBefore, modeNow string, err error) {
	if a == nil {
		return
	}
	switch {
	case err == nil:
		a.Outcome(audit.ResultOK, outcomeModeChanged, map[string]any{"modeAfter": modeNow})
	case a.intent == "":
		a.Refused(err.Error())
	case !deploy.Unsettled(err) && modeNow != "" && modeNow == modeBefore:
		a.Refused(err.Error())
	default:
		a.Outcome(audit.ResultUnknown, outcomeUnknown, map[string]any{"reason": capText(err.Error(), 2000), "modeNow": modeNow})
	}
}

// modeCancelled records a mode change whose client went away after the
// intent: logixd finishes the change anyway, so the controller's mode
// read back afterwards is the result. In Run: changed, with the cancel
// noted. Otherwise unknown, saying what was read back.
func (a *downloadAudit) modeCancelled(modeBefore, modeNow string, err error) {
	if a == nil {
		return
	}
	if a.intent == "" {
		a.Refused(err.Error())
		return
	}
	if modeNow != "" && strings.Contains(strings.ToLower(modeNow), "run") {
		a.Outcome(audit.ResultOK, outcomeModeChanged, map[string]any{"modeAfter": modeNow, "cancelledByClient": true})
		return
	}
	read := "unreadable"
	if modeNow != "" {
		read = modeNow
	}
	a.Outcome(audit.ResultUnknown, outcomeUnknown, map[string]any{
		"reason": "cancelled by the client, mode read back as " + read, "modeNow": modeNow, "cancelledByClient": true})
}

// deployOutcome records how `naut logix deploy --download` ended, from
// deploy.Run's answer.
func (a *downloadAudit) deployOutcome(rep *deploy.Report, err error) {
	if a == nil {
		return
	}
	a.fromReport(rep)
	var ou *deploy.OutcomeUnknownError
	var ks *deploy.KeyswitchError
	var ss *deploy.StartStateError
	var pr *deploy.PresetRecordError
	var pm *deploy.PlanMismatchError
	switch {
	case errors.As(err, &ou):
		a.Outcome(audit.ResultUnknown, outcomeUnknown, map[string]any{"step": ou.Step, "reason": capText(err.Error(), 2000)})
	case errors.As(err, &pm) && pm.Stopped:
		// Not downloaded, but naut had stopped the controller for it.
		outcome, extra := outcomeNotDownloadedAfterStop, map[string]any{"reason": capText(err.Error(), 2000)}
		if pm.StillStopped() {
			outcome = outcomeNotDownloadedStopped
		}
		if rep != nil {
			extra["modeBefore"], extra["modeAfter"] = rep.ModeBefore, rep.ModeAfter
		}
		a.Outcome(audit.ResultError, outcome, extra)
	case err != nil && (a.intent == "" || pm != nil || errors.As(err, &ks) || errors.As(err, &ss) || errors.As(err, &pr)):
		// Before the intent nothing was sent; after it, only a refusal
		// known to come before the write began (the keyswitch kept it in
		// Run, the SDK refused a download in Run) is one.
		a.Refused(err.Error())
	case err != nil:
		// Any other answer after the intent: never claimed as nothing
		// sent.
		a.Outcome(audit.ResultUnknown, outcomeUnknown, map[string]any{"reason": capText(err.Error(), 2000)})
	case rep != nil && rep.Applied == deploy.Download:
		a.Outcome(audit.ResultOK, outcomeVerified, map[string]any{"modeAfter": rep.ModeAfter, "modeWarning": rep.ModeWarning})
	case a.intent != "":
		// An intent and no download applied, with no error: never
		// expected; not claimed as either.
		a.Outcome(audit.ResultUnknown, outcomeUnknown, map[string]any{"reason": "the deploy answered without an error and without a download applied"})
	default:
		a.Outcome(audit.ResultOK, outcomeNothingToSay, nil)
	}
}

// editHook is an online edit's deploy.Options.BeforeEdit for a ready
// journal (nil: none): it records the intent, naming what the edit
// touches, right before the import. Run again for the same edit (a
// session the agent dropped, retried with nothing imported), it keeps
// the intent it wrote.
func editHook(a *downloadAudit) func(*deploy.Report) (string, error) {
	if a == nil {
		return nil
	}
	return func(rep *deploy.Report) (string, error) {
		if a.intent != "" {
			return "", nil
		}
		a.fromEdit(rep)
		return a.Intent()
	}
}

// fromEdit takes what an online edit touches from its report: the
// controller, the program and routine, the rungs it writes and how many
// differences it carries (counts, never the source), the mode before.
func (a *downloadAudit) fromEdit(rep *deploy.Report) {
	if a == nil || rep == nil {
		return
	}
	a.setTarget(rep.Controller)
	a.set(map[string]any{"program": rep.Program, "routine": rep.Routine, "rungs": rep.Rungs,
		"differences": len(rep.Diffs), "modeBefore": rep.ModeBefore})
}

// editOutcome records how an online edit ended (#1795): verified; refused
// before the intent (nothing sent); outcome unknown after it. An edit
// that changed nothing, with no error, leaves no entry at all.
func (a *downloadAudit) editOutcome(rep *deploy.Report, err error) {
	if a == nil {
		return
	}
	if err == nil && a.intent == "" {
		a.done = true // nothing sent, nothing to record
		return
	}
	var ou *deploy.OutcomeUnknownError
	var pr *deploy.PresetRecordError
	switch {
	case errors.As(err, &ou):
		a.Outcome(audit.ResultUnknown, outcomeUnknown, map[string]any{"step": ou.Step, "reason": capText(err.Error(), 2000)})
	case errors.As(err, &pr):
		// The project's preset record could not be cleared, right before
		// the import: nothing was sent, though the intent was written.
		a.Refused(err.Error())
	case err != nil && a.intent == "":
		a.fromEdit(rep)
		a.Refused(err.Error())
	case err != nil:
		// After the intent, never claimed as nothing sent.
		a.Outcome(audit.ResultUnknown, outcomeUnknown, map[string]any{"reason": capText(err.Error(), 2000)})
	case rep != nil && rep.Applied == deploy.Online && rep.Verified:
		a.Outcome(audit.ResultOK, outcomeVerified, map[string]any{"replaced": rep.Replaced, "modeAfter": rep.ModeAfter})
	default:
		a.Outcome(audit.ResultUnknown, outcomeUnknown, map[string]any{"reason": "the edit answered without an error and without an online edit verified"})
	}
}
