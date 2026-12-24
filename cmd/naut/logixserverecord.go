package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/joyautomation/nautilus/audit"
	"github.com/joyautomation/nautilus/logix/deploy"
	"github.com/joyautomation/nautilus/logix/facade"
	"github.com/joyautomation/nautilus/logix/logixd"
	"github.com/joyautomation/nautilus/logix/writer"
	"github.com/joyautomation/nautilus/runtime"
)

// recordedProgramPlane is logixProgramPlane for a project that records its
// Logix programs: what `naut logix deploy --online --routine` does, in the
// two steps the editor shows (deploy.PrepareProjectEdit, then Send). There
// is no warm session: each plan uploads the controller, since it compares
// all of it.
//
// It has no download, and never overwrites: a routine the base cannot
// answer for has to be named with --overwrite on the command line.
func recordedProgramPlane(dir string, p *logixProject, client *logixd.Client) (plane *facade.ProgramPlane, release func()) {
	// One plan or push at a time holds mu, and a serve that stops waits for
	// a push under way.
	var mu sync.Mutex
	logTo := func(progress func(string)) func(string, ...any) {
		return func(format string, a ...any) {
			line := fmt.Sprintf(format, a...)
			fmt.Fprintln(os.Stderr, "deploy: "+line)
			progress(line)
		}
	}
	// now is the project as its manifest says now, once it allows an
	// online edit: read for the plan and again for the push, refused before
	// the controller is read, and journalled when audit.path is set.
	now := func(who facade.Requester) (*logixProject, error) {
		fresh, err := loadLogixRecord(dir)
		if err != nil {
			return nil, err
		}
		// This serve reads its values and its L5X from the controller it
		// started with, and names that one wherever it asks.
		if !sameCommPath(fresh.target.CommPath, p.target.CommPath) {
			return nil, &deploy.PlanAgainError{Why: fmt.Sprintf("target.logix.comm-path is %q now, and this naut logix serve was started for %q: restart it", fresh.target.CommPath, p.target.CommPath)}
		}
		if gate := fresh.writeTarget().gate("", client.BaseURL, true, ""); gate != nil {
			journalWriteRefusal(fresh.writeTarget(), "naut logix serve (editor online edit)", actionLogixEdit, audit.SourceIDE,
				map[string]any{"commPath": fresh.target.CommPath, "agent": agentURL(client.BaseURL), "caller": who.Caller, "from": who.From},
				gate.Error(), client.Token, os.Getenv("NAUTILUS_TOKEN"))
			return nil, gate
		}
		return fresh, nil
	}
	send := func(ctx context.Context, planned *logixProject, pe *deploy.PreparedEdit, progress func(string)) (*deploy.Report, error) {
		mu.Lock()
		defer mu.Unlock()
		logf := logTo(progress)
		who := facade.RequesterOf(ctx)
		fresh, err := now(who)
		if err != nil {
			return &deploy.Report{}, err
		}
		if why := targetMoved(planned, fresh); why != "" {
			return &deploy.Report{}, &deploy.PlanAgainError{Why: why}
		}
		edit, err := logixProjectEdit("naut logix serve", dir, pe.Routine, nil, lineWriter(logf))
		if err != nil {
			return &deploy.Report{}, &deploy.PlanAgainError{Why: "the project changed since the plan", Err: err}
		}
		// With audit.path in the manifest, an intent at the point of no
		// return and how it ended, as for a project of one routine.
		rec, err := serveEditAudit(dir, fresh, client, who)
		if err != nil {
			return &deploy.Report{}, err
		}
		o := sessionOptions(client, fresh, logf)
		o.BeforeEdit = editHook(rec)
		pulled := newDeployRecord(dir)
		rep, err := pe.Send(ctx, o, edit)
		rec.editOutcome(rep, err)
		for _, w := range rep.Warnings {
			logf("warning: %s", w)
		}
		line, warning := pulled.settle(rep, err)
		if warning != "" {
			logf("warning: %s", warning)
		}
		if line != "" {
			logf("%s", line)
		}
		return rep, err
	}
	plan := func(ctx context.Context, routine string, progress func(string)) (*facade.EditPlan, error) {
		mu.Lock()
		defer mu.Unlock()
		logf := logTo(progress)
		fresh, err := now(facade.RequesterOf(ctx))
		if err != nil {
			return nil, err
		}
		var lines bytes.Buffer
		edit, err := logixProjectEdit("naut logix serve", dir, routine, nil, lineWriter(logf))
		if err != nil {
			return nil, err
		}
		edit.Show = func(p *deploy.OntoPlan) { printOntoPlan(&lines, p) }
		logf("uploading the project from %s to compare it (under a minute)", fresh.target.CommPath)
		pe, err := deploy.PrepareProjectEdit(ctx, sessionOptions(client, fresh, logf), edit)
		if err != nil {
			return nil, err
		}
		if err := pe.Loaded(edit); err != nil {
			fmt.Fprintf(&lines, "warning: %s was not updated with what the controller is seen to hold: %v\n", deploy.BaseName, err)
		}
		for _, w := range pe.Warnings {
			fmt.Fprintln(&lines, "warning:", w)
		}
		out := &facade.EditPlan{Token: pe.Token, Same: pe.Same(),
			Send: func(ctx context.Context, progress func(string)) (*deploy.Report, error) {
				return send(ctx, fresh, pe, progress)
			}}
		if lines.Len() > 0 {
			out.Lines = strings.Split(strings.TrimRight(lines.String(), "\n"), "\n")
		}
		if pe.Refused != nil {
			out.Refused = pe.Refused.Error()
			if errors.As(pe.Refused, new(*deploy.NeedsDownloadError)) {
				out.Refused += ". " + downloadRecorded
			}
			if strings.Contains(out.Refused, "--overwrite") {
				out.Refused += ". The editor does not overwrite: that is naut logix deploy --online on the command line"
			}
		}
		return out, nil
	}
	plane = &facade.ProgramPlane{
		Controller: p.target.Controller,
		CommPath:   p.target.CommPath,
		Recorded:   &facade.RecordedPlane{Routines: func() ([]facade.Routine, error) { return recordedRoutines(dir) }, Plan: plan},
	}
	return plane, func() {
		if !mu.TryLock() {
			logTo(func(string) {})("waiting for the online edit under way to end; Ctrl-C again to leave now (a write to the controller already begun is then in doubt)")
			mu.Lock()
		}
		mu.Unlock()
	}
}

// targetMoved names the key of the manifest's target.logix that says
// something else now than it did for the plan, "" for none: each of them
// says which controller is written to, or how that is checked.
func targetMoved(planned, now *logixProject) string {
	for _, k := range []struct{ key, was, is string }{
		{"host", planned.host, now.host},
		{"slot", fmt.Sprint(planned.slot), fmt.Sprint(now.slot)},
		{"port", fmt.Sprint(planned.port), fmt.Sprint(now.port)},
		{"agent", planned.agent, now.agent},
		{"serial", planned.target.Serial, now.target.Serial},
	} {
		switch {
		case k.was == k.is:
		case k.is == "":
			return "target.logix." + k.key + " was taken out since the plan"
		case k.was == "":
			return fmt.Sprintf("target.logix.%s is %q now, and was not set for the plan", k.key, k.is)
		default:
			return fmt.Sprintf("target.logix.%s is %q now, and was %q for the plan", k.key, k.is, k.was)
		}
	}
	return ""
}

// recordedRoutines reads the files of a recorded project's routines.
func recordedRoutines(dir string) ([]facade.Routine, error) {
	m, err := recordedProject(dir)
	if err != nil {
		return nil, err
	}
	var out []facade.Routine
	for _, rp := range m.Target.Logix.Programs {
		for _, rr := range rp.Routines {
			raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rr.File)))
			if err != nil {
				return nil, err
			}
			out = append(out, facade.Routine{Name: rp.Name + "/" + rr.Name, POU: runtime.POUOf(string(raw)), File: rr.File,
				Language: writer.Language(rr.File), Source: string(raw)})
		}
	}
	return out, nil
}

// lineWriter hands each line written to it to logf.
func lineWriter(logf func(string, ...any)) *logLines { return &logLines{logf: logf} }

type logLines struct{ logf func(string, ...any) }

func (l *logLines) Write(b []byte) (int, error) {
	for _, line := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
		l.logf("%s", line)
	}
	return len(b), nil
}
