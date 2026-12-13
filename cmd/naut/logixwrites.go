package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/logix/deploy"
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
	// writes is target.logix.writes: allowed (WritesAllowed).
	writes bool
	audit  *project.AuditConfig
}

// writeTarget is p's.
func (p *logixProject) writeTarget() writeTarget {
	return writeTarget{controller: p.target.Controller, commPath: p.target.CommPath, agent: p.agent, writes: p.writes, audit: p.audit}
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
	return writeTarget{controller: t.Controller, commPath: t.CommPath, agent: t.Agent, writes: writes, audit: m.Audit}, nil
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
