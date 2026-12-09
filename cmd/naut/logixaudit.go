package main

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/joyautomation/nautilus/audit"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/logix/deploy"
)

// A download confirmed by flags (`naut logix deploy --download --yes
// --confirm NAME`, `naut logix download --project ... --yes --confirm
// NAME`: what a script or a pipeline types) to a target whose manifest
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
const (
	actionLogixDownload         = "logix.download"
	actionLogixDownloadResolved = "logix.download.resolved"

	outcomeVerified     = "verified"
	outcomeNotVerified  = "downloaded, not verified"
	outcomeRefused      = "refused"
	outcomeUnknown      = "outcome unknown"
	outcomeNothingToSay = "nothing sent"
)

// downloadAudit is one command's journal and the fields its entries
// share. Nil records nothing (a download that is not confirmed by flags).
type downloadAudit struct {
	j *audit.FileJournal
	// record writes an entry durably (j.Record; a test makes it fail).
	record func(audit.Entry) (audit.Entry, error)
	dir    string // the journal's directory, absolute
	user   string
	target string         // the controller's name
	fields map[string]any // what every entry carries
	intent string         // the intent entry's id, "" before one
	done   bool           // a refusal or an outcome is recorded
	stderr io.Writer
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
	dir, _ := (&project.Project{Audit: cfg}).AuditJournal()
	abs, err := filepath.Abs(dir)
	if err != nil {
		abs = dir
	}
	j, err := audit.OpenFile(abs, audit.FileOptions{})
	if err != nil {
		return nil, fmt.Errorf("the audit journal at %s (audit.path) cannot be opened, and a download confirmed by flags is not sent without its audit entry: %v; nothing sent. "+
			"Set audit.path to a writable directory that no running naut run holds", abs, err)
	}
	who := processUser()
	if who == "" {
		who = "unknown"
	}
	fields := map[string]any{"command": command, "identity": "self-asserted"}
	if p := pipelineIdentity(getenv); p != "" {
		fields["pipeline"] = p
	}
	a := &downloadAudit{j: j, record: j.Record, dir: abs, user: "os:" + who, fields: fields, stderr: stderr}
	if downloadAuditOpened != nil {
		downloadAuditOpened(a)
	}
	return a, nil
}

// downloadAuditOpened, when set (by a test), sees each journal a download
// opens.
var downloadAuditOpened func(*downloadAudit)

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
// (a token someone put in the URL) is dropped.
func agentURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "(unparsable)"
	}
	u.User = nil
	u.RawQuery, u.Fragment = "", ""
	return u.String()
}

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
	return audit.Entry{User: a.user, Source: audit.SourceCLI, Action: action, Target: a.target, Result: result, Detail: d}
}

// Intent records the download about to be sent, durable before it is:
// an error means it must not be sent. The note names the entry and the
// journal, for the loud line.
func (a *downloadAudit) Intent() (string, error) {
	if a == nil {
		return "", nil
	}
	e, err := a.record(a.entry(actionLogixDownload, audit.ResultUnknown, map[string]any{"outcome": "sending"}))
	if err != nil {
		return "", err
	}
	a.intent = e.ID
	return fmt.Sprintf("; audit entry %s -> %s", e.ID, a.dir), nil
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
	action := actionLogixDownload
	if a.intent != "" {
		action = actionLogixDownloadResolved
		d["resolves"] = a.intent
	}
	if _, err := a.record(a.entry(action, result, d)); err != nil {
		fmt.Fprintf(a.stderr, "audit: WARNING: the download's %s could not be journalled in %s: %v\n", outcome, a.dir, err)
	}
}

// Close ends the command's record and closes the journal. code is the
// command's exit code: an outcome no path recorded is recorded here, as
// unknown after an intent (never claim more than is known) and as a
// refusal before one.
func (a *downloadAudit) Close(code int) {
	if a == nil {
		return
	}
	if !a.done {
		if a.intent != "" {
			a.Outcome(audit.ResultUnknown, outcomeUnknown, map[string]any{"reason": fmt.Sprintf("the command ended (exit %d) without saying how the download ended", code)})
		} else {
			a.Refused(fmt.Sprintf("the command ended (exit %d) before anything was sent", code))
		}
	}
	_ = a.j.Close()
}

// deployOutcome records how `naut logix deploy --download` ended, from
// deploy.Run's answer.
func (a *downloadAudit) deployOutcome(rep *deploy.Report, err error) {
	if a == nil {
		return
	}
	a.fromReport(rep)
	var ou *deploy.OutcomeUnknownError
	switch {
	case errors.As(err, &ou):
		a.Outcome(audit.ResultUnknown, outcomeUnknown, map[string]any{"step": ou.Step, "reason": capText(err.Error(), 2000)})
	case err != nil:
		// Before the intent nothing was sent; after it, the only answers
		// that are not in doubt are refusals before the write began.
		a.Refused(err.Error())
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
