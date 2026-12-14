package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/joyautomation/nautilus/audit"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/logix/deploy"
	"github.com/joyautomation/nautilus/logix/facade"
)

// A change to the program or the mode of a running controller (an online
// edit from the editor or from `naut logix deploy --online`, `naut logix
// push --comm-path`, `naut logix mode run|program|test`) goes only to a
// controller whose project's manifest says target.logix.writes: allowed,
// through the logixd it names (target.logix.agent), at the comm path it
// names. Anything else is refused before anything is asked of the
// controller, and the refusal is journalled when the manifest sets
// audit.path. Reading the controller needs none of it.

// writeTarget is what a project's manifest says about writes to its
// controller.
type writeTarget struct {
	controller, commPath, agent string
	// host, slot and port are target.logix.host, slot and port: the
	// controller's EtherNet/IP address, where tag values are written.
	host       string
	slot, port int
	// writes is target.logix.writes: allowed (WritesAllowed).
	writes bool
	audit  *project.AuditConfig
}

// writeTarget is p's.
func (p *logixProject) writeTarget() writeTarget {
	return writeTarget{controller: p.target.Controller, commPath: p.target.CommPath, agent: p.agent, host: p.host, slot: p.slot, port: p.port, writes: p.writes, audit: p.audit}
}

// readWriteTarget reads the writeTarget of the project in dir, whose
// manifest must have a target: logix section. It reads the manifest only:
// naut logix mode and push need no program to compile.
func readWriteTarget(dir string) (writeTarget, error) {
	m, err := project.ReadManifest(os.DirFS(dir), "")
	if err != nil {
		return writeTarget{}, err
	}
	manifest := filepath.Join(dir, project.ManifestName)
	if m.Target == nil || m.Target.Logix == nil {
		return writeTarget{}, fmt.Errorf("%s declares no target: logix section", manifest)
	}
	t := m.Target.Logix
	writes, err := t.WritesAllowed()
	if err != nil {
		return writeTarget{}, fmt.Errorf("%s: %w", manifest, err)
	}
	return writeTarget{controller: t.Controller, commPath: t.CommPath, agent: t.Agent, host: t.Host, slot: t.Slot, port: t.Port, writes: writes, audit: m.Audit}, nil
}

// gate is why a change to w's controller is refused; nil lets it go.
// asked is a --comm-path the caller was given ("" for none), effective
// the base URL of the logixd it would go through. editor says the change
// is the editor's online edit; mode, that it is a mode change to mode.
func (w writeTarget) gate(asked, effective string, editor bool, mode string) *deploy.WritesRefusedError {
	e := &deploy.WritesRefusedError{Controller: w.controller, CommPath: w.commPath, Editor: editor, Mode: mode}
	switch {
	case !w.writes:
	case asked != "" && !sameCommPath(asked, w.commPath):
		e.AskedCommPath = asked
	case strings.TrimSpace(w.agent) != "" && !sameAgentURL(effective, w.agent):
		e.Agent, e.WantAgent = effective, w.agent
	default:
		return nil
	}
	return e
}

// writesOf is deploy.Options.Writes for what the manifest says.
func writesOf(allowed bool) deploy.Writes {
	if allowed {
		return deploy.WritesAllowed
	}
	return deploy.WritesRefused
}

// journalWriteRefusal records a write the gate refused in the project's
// journal, when the manifest sets audit.path: action, result refused,
// reason, nothing sent. source is the entry's audit source ("" for the
// CLI's). A journal that cannot take it is a warning: the write is
// refused either way.
func journalWriteRefusal(w writeTarget, command, action, source string, fields map[string]any, reason string, secrets ...string) {
	rec, err := openOptionalAudit(w.audit, command, action, "the refusal", os.Getenv, os.Stderr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "audit: WARNING: the refusal could not be journalled: %v\n", err)
		return
	}
	if rec == nil {
		return
	}
	for _, s := range secrets {
		rec.keepSecret(s)
	}
	rec.keepSecret(os.Getenv("NAUTILUS_LOGIXD_TOKEN"))
	if source != "" {
		rec.source = source
	}
	rec.setTarget(w.controller)
	rec.set(fields)
	rec.Refused(reason)
}

// Tag-value writes (#1894). A value written to a running controller goes
// only where target.logix.writes is allowed, as a change to its program
// does, and only to the controller at target.logix.host (slot, port):
// `naut logix serve`'s set-value (POST /api/tags, through
// facade.Options.TagWrites) and `naut test --target logix`, whose tests
// write their inputs' seeds and their given values. They go over
// EtherNet/IP, not through logixd, so the agent plays no part.

// actionTagWrite is the journal's action for a tag write, as the server
// names it: serve's set-values and naut test's runs.
const actionTagWrite = "tag.write"

// TagWritesRefusedError refuses a tag-value write to a running
// controller. Nothing was sent.
type TagWritesRefusedError struct {
	// Tag is the tag the write named; "" for naut test's run as a whole.
	Tag string
	// Test says the writes are naut test --target logix's.
	Test bool
	// NoProject says naut logix serve was started without --project:
	// there is no target.logix.writes to allow it.
	NoProject bool
	// Controller is target.logix.controller, Host the manifest's address
	// (logixEndpoint), "" without target.logix.host.
	Controller, Host string
	// AskedHost is the address the write would go to, when the setting
	// allows writes but that is not the manifest's.
	AskedHost string
}

func (e *TagWritesRefusedError) Error() string {
	if e.NoProject {
		return fmt.Sprintf("refusing a write of %s: this naut logix serve has no project, and only a project's target.logix.writes: allowed lets nautilus write tag values to a running controller; nothing sent. "+
			"Serve with --project <dir> whose nautilus.yaml sets target.logix.writes: allowed", e.Tag)
	}
	ctl := e.Controller
	if ctl == "" {
		ctl = "the controller"
	}
	what := "a write of " + e.Tag + " to " + ctl
	if e.Test {
		what = "naut test --target logix on " + ctl + ", whose tests write tag values (each input's seed and every given)"
	}
	switch {
	case e.AskedHost != "":
		return fmt.Sprintf("refusing %s at %s: target.logix.host is %s, and target.logix.writes covers that controller only; nothing sent", what, e.AskedHost, e.Host)
	case e.Host == "":
		return fmt.Sprintf("refusing %s: target.logix.host is not set, and target.logix.writes covers the controller the manifest names only; nothing sent. "+
			"Set target.logix.host (and slot, port) to the controller's EtherNet/IP address", what)
	}
	return fmt.Sprintf("refusing %s at %s: target.logix.writes is not allowed (the default is refused); nothing sent. "+
		"To let nautilus write tag values to this controller, set target.logix.writes: allowed in the project's nautilus.yaml", what, e.Host)
}

// HTTPStatus is 409 in the editor, as an online edit's refusal.
func (e *TagWritesRefusedError) HTTPStatus() int { return 409 }

// logixEndpoint names a controller's EtherNet/IP address in a refusal:
// the host, its port when it is not 44818, and the slot.
func logixEndpoint(host string, slot, port int) string {
	host = strings.TrimSpace(host)
	if host == "" {
		return ""
	}
	if port != 0 && port != 44818 {
		host += fmt.Sprintf(":%d", port)
	}
	return fmt.Sprintf("%s slot %d", host, slot)
}

// tagGate is why a tag-value write to the controller at host (slot,
// port) is refused; nil lets it go. tag is the tag written ("" with
// test, naut test's run).
func (w writeTarget) tagGate(host string, slot, port int, tag string, test bool) *TagWritesRefusedError {
	e := &TagWritesRefusedError{Tag: tag, Test: test, Controller: w.controller, Host: logixEndpoint(w.host, w.slot, w.port)}
	switch {
	case !w.writes:
	case e.Host == "":
	case !strings.EqualFold(strings.TrimSpace(host), strings.TrimSpace(w.host)) || slot != w.slot || effectivePort(port) != effectivePort(w.port):
		e.AskedHost = logixEndpoint(host, slot, port)
	default:
		return nil
	}
	return e
}

// effectivePort is port, with 0 for EtherNet/IP's 44818.
func effectivePort(port int) int {
	if port == 0 {
		return 44818
	}
	return port
}

// serveTagHooks are naut logix serve's facade.Options.TagWrites and
// TagWritten for the controller at host (slot, port). With no project
// (dir ""), every write is refused and nothing is journalled. With one,
// the manifest is read again at each write, so a change to
// target.logix.writes needs no restart, and when it sets audit.path:
//   - a write is sent only when the journal can be opened for its entry
//     (another process, a naut run with the same audit.path, may hold
//     it): otherwise refused 503, nothing sent;
//   - each write sent, and each the setting refused, is a tag.write
//     entry; one the journal cannot take after the controller took the
//     write is printed to stderr, and the client is told (500).
func serveTagHooks(dir, host string, slot, port int, stderr io.Writer) (gate, written func(facade.TagWrite) error) {
	if dir == "" {
		return func(tw facade.TagWrite) error { return &TagWritesRefusedError{Tag: tw.Name, NoProject: true} }, nil
	}
	gate = func(tw facade.TagWrite) error {
		w, err := readWriteTarget(dir)
		if err != nil {
			return fmt.Errorf("refusing a write of %s: %v; nothing sent", tw.Name, err)
		}
		if e := w.tagGate(host, slot, port, tw.Name, false); e != nil {
			if j := tagJournalDir(w); j != "" {
				if err := recordTagWrite(j, tagEntry(w, tw, audit.ResultRefused, e.Error())); err != nil {
					fmt.Fprintf(stderr, "naut logix serve: audit: WARNING: the refusal could not be journalled: %v\n", err)
				}
			}
			return e
		}
		if j := tagJournalDir(w); j != "" {
			if err := probeJournal(j); err != nil {
				fmt.Fprintf(stderr, "naut logix serve: audit: a write of %s refused: %v\n", tw.Name, err)
				return &TagJournalDownError{Tag: tw.Name}
			}
		}
		return nil
	}
	written = func(tw facade.TagWrite) error {
		w, err := readWriteTarget(dir)
		if err != nil {
			// Read at the gate a moment ago: the journal is still the
			// one the gate checked, but the manifest no longer says so.
			return fmt.Errorf("the manifest cannot be read to journal it: %v", err)
		}
		j := tagJournalDir(w)
		if j == "" {
			return nil
		}
		result, reason := audit.ResultOK, ""
		if tw.Err != nil {
			result, reason = audit.ResultError, tw.Err.Error()
		}
		e := tagEntry(w, tw, result, reason)
		if err := recordTagWrite(j, e); err != nil {
			line, _ := json.Marshal(e)
			fmt.Fprintf(stderr, "naut logix serve: audit: the journal could not take this entry (%v): %s\n", err, line)
			return errors.New("the project's audit journal (audit.path) could not take it; the entry is on naut logix serve's stderr")
		}
		return nil
	}
	return gate, written
}

// TagJournalDownError refuses a tag write whose journal entry could not
// be written: the journal at audit.path cannot be opened. Nothing was
// sent. It names no path: the client may not see the server's disk.
type TagJournalDownError struct{ Tag string }

func (e *TagJournalDownError) Error() string {
	return "refusing a write of " + e.Tag + ": the project's audit journal (audit.path) cannot be opened (another process, such as a naut run with the same audit.path, may hold it), and a write is not sent without its entry; nothing sent"
}

// HTTPStatus is 503: the server cannot write now, and may later.
func (e *TagJournalDownError) HTTPStatus() int { return 503 }

// tagJournalDir is the absolute directory of w's journal (audit.path),
// "" without one.
func tagJournalDir(w writeTarget) string {
	if w.audit == nil || strings.TrimSpace(w.audit.Path) == "" {
		return ""
	}
	dir, _ := (&project.Project{Audit: w.audit}).AuditJournal()
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	return dir
}

// tagEntry is tw's tag.write entry, as the server journals a tag write:
// who, through what, the tag, its value before and the value asked for.
func tagEntry(w writeTarget, tw facade.TagWrite, result, reason string) audit.Entry {
	user := tw.Requester.Caller
	if user == "" {
		user = "unknown"
	}
	source := tw.Source
	if source == "" {
		source = audit.SourceAPI
	}
	d := map[string]any{"controller": w.controller, "host": logixEndpoint(w.host, w.slot, w.port)}
	if reason != "" {
		d["reason"] = capText(reason, 2000)
	}
	return audit.Entry{User: user, Source: source, Action: actionTagWrite, Target: tw.Name,
		Before: tw.Before, After: tw.Value, From: tw.Requester.From, Result: result, Detail: d}
}

// recordTagWrite writes e to the journal in dir (a var so a test can
// fail it).
var recordTagWrite = func(dir string, e audit.Entry) error {
	_, err := recordIn(dir, e)
	return err
}

// probeJournal opens the journal in dir and closes it: an error says an
// entry could not be written now.
func probeJournal(dir string) error {
	recordInMu.Lock()
	defer recordInMu.Unlock()
	j, err := audit.OpenFile(dir, audit.FileOptions{})
	if err != nil {
		return err
	}
	return j.Close()
}
