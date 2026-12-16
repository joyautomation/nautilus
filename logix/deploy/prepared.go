package deploy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// An online edit in two steps, for a caller who shows the plan to a person
// in between (the editor): PrepareProjectEdit uploads and plans, Send sends
// that plan or nothing.
//
// A person takes minutes to read a plan, and the upload it rests on is not
// made again for the send. So Send goes by what has not moved since: the
// controller's change counters, read before that upload, and the project,
// planned again from its files against the same upload. Either of them
// different, or the manifest naming another controller by now, is a plan
// nobody has seen, and is refused (PlanAgainError or
// ControllerChangedError) with nothing sent.

// PlanAgainError refuses to send an online edit that is not, or may not be,
// the one the plan showed.
type PlanAgainError struct {
	Why string
	Err error // what planning it again ended in, if that is why
}

func (e *PlanAgainError) Error() string {
	s := "nothing sent: " + e.Why
	if e.Err != nil {
		s += " (" + e.Err.Error() + ")"
	}
	return s + ". Plan the edit again"
}

func (e *PlanAgainError) Unwrap() error { return e.Err }

// PreparedEdit is a project's online edit, planned against an upload of the
// controller and not sent.
type PreparedEdit struct {
	ProjectPreview
	// Controller is the controller's name.
	Controller string
	// Token names the plan: the same for the same routine, the same code
	// and the same list of what else differs, on the same upload. "" when
	// nothing would be sent.
	Token string

	rep    *Report // the change counters as read before the upload
	target Target
	before *l5x.File
	raw    []byte
	rel    func(string) string
	pe     *preparedEdit

	mu   sync.Mutex
	sent bool
}

// PrepareProjectEdit does all of RunProjectEdit that changes nothing: the
// upload, the plan (ProjectEdit.Show gets it) and the checks before the
// import. It writes no record either.
func PrepareProjectEdit(ctx context.Context, o Options, e ProjectEdit) (*PreparedEdit, error) {
	o.Mode = Online
	if err := projectEditTo(ctx, o); err != nil {
		return nil, err
	}
	rep := &Report{}
	why := rep.editSignal(ctx, o)
	out, err := uploadEdit(ctx, o, rep)
	if err != nil {
		return nil, err
	}
	out.pe, err = e.prepare(rep, out.before, out.raw)
	switch {
	case err != nil && !decided(err):
		return nil, err
	case err != nil:
		out.Refused = err
		return out, nil
	case out.pe.edit == nil:
		return out, nil
	}
	out.Routine, out.Warnings = out.pe.name, out.pe.edit.warnings
	if why != "" {
		out.Refused = &ControllerChangedError{Unchecked: why, Online: true}
		return out, nil
	}
	out.Token = out.pe.token(out.target, out.raw)
	return out, nil
}

// uploadEdit reads the controller an edit is planned against.
func uploadEdit(ctx context.Context, o Options, rep *Report) (*PreparedEdit, error) {
	_, rel := newRun()
	before, raw, err := uploader(o.Client, o.Target.CommPath, rel, o.keep())(ctx, "before")
	if err != nil {
		return nil, withoutProject(err)
	}
	rep.Controller = before.Controller.Name
	return &PreparedEdit{Controller: rep.Controller, rep: rep, target: o.Target, before: before, raw: raw, rel: rel}, nil
}

// keep is Options.Keep, or one that keeps nothing.
func (o Options) keep() func(string, []byte) {
	if o.Keep == nil {
		return func(string, []byte) {}
	}
	return o.Keep
}

// Same says the project changes nothing this edit would send.
func (p *PreparedEdit) Same() bool { return p.pe != nil && p.pe.edit == nil }

// Loaded hands a plan with nothing to send to e.Loaded, as RunProjectEdit
// does: what was sent before and the controller now holds goes into the
// base.
func (p *PreparedEdit) Loaded(e ProjectEdit) error {
	if !p.Same() || e.Loaded == nil {
		return nil
	}
	return e.Loaded(p.pe.plan)
}

// token names what a person saw and what would go: the lists of the plan,
// the document the controller must hold afterwards, and the very bytes of
// the import. Those last two are compared as logic elsewhere, and two texts
// of one logic are still two edits.
func (pe *preparedEdit) token(t Target, raw []byte) string {
	h := sha256.New()
	part := func(b []byte) {
		sum := sha256.Sum256(b)
		h.Write(sum[:])
	}
	p := pe.plan
	part(fmt.Appendf(nil, "%q %q %q %v %d", t.CommPath, t.Serial, pe.name, pe.edit.im.rungs, pe.edit.im.running))
	part(raw)
	part(pe.expected)
	part(pe.edit.partial)
	part(fmt.Appendf(nil, "%q", [][]OntoItem{p.Replace, p.Add, p.Tags, p.Settings, p.NotSent, p.Differing, p.Kept}))
	part(fmt.Appendf(nil, "%q %q", p.Refusals, pe.edit.warnings))
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// Send sends the prepared edit, once: o and e are the project as it is now,
// and an edit they plan differently is refused. The Report is returned with
// whatever was measured even when err is set.
func (p *PreparedEdit) Send(ctx context.Context, o Options, e ProjectEdit) (*Report, error) {
	started := time.Now()
	// The counters of the plan's own upload: read now, they would say only
	// that nobody changed the controller in the last second.
	rep := &Report{signal: p.rep.signal, signalOK: p.rep.signalOK, signalNote: p.rep.signalNote, signalTried: true,
		who: p.rep.who, whoNote: p.rep.whoNote, Controller: p.Controller}
	done := func(err error) (*Report, error) {
		rep.Elapsed = time.Since(started)
		return rep, err
	}
	p.mu.Lock()
	again := p.sent
	p.sent = true
	p.mu.Unlock()
	switch {
	case p.Token == "" && p.Refused != nil:
		return done(p.Refused)
	case p.Token == "":
		return done(errors.New("deploy: the plan has nothing to send"))
	case again:
		return done(&PlanAgainError{Why: "this plan was sent before"})
	}
	o.Mode = Online
	if err := o.writesGate(); err != nil {
		return done(err)
	}
	if o.Target.CommPath != p.target.CommPath || o.Target.Serial != p.target.Serial {
		return done(&PlanAgainError{Why: "the project names another controller than it did for the plan (target.logix.comm-path or serial)"})
	}
	if err := projectEditTo(ctx, o); err != nil {
		return done(err)
	}
	if err := rep.recheckSignal(ctx, o); err != nil {
		return done(err)
	}
	e.Routine, e.Show = p.Routine, nil
	pe, err := e.prepare(rep, p.before, p.raw)
	switch {
	case err != nil:
		return done(&PlanAgainError{Why: "the project changed since the plan", Err: err})
	case pe.edit == nil || pe.token(o.Target, p.raw) != p.Token:
		return done(&PlanAgainError{Why: "the project, or its " + BaseName + ", changed since the plan"})
	}
	return done(p.send(ctx, o, e, rep, pe))
}
