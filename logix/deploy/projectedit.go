package deploy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/diff"
	"github.com/joyautomation/nautilus/logix/writer"
)

// An online edit of a project that records its Logix programs.
//
// The plan (onto.go) says what the project changed; this sends one routine
// of it. The project is compared with a fresh upload, the routine is chosen
// (named, or the only one the project changed), and everything else that
// differs is listed and left. What an online edit cannot carry (a new
// routine, the generated main routine, a block setting, any new tag but a
// program tag of onlinetag.go) needs a download.
//
// The controller must be the one the plan was made on: its change counters
// are read before the upload and again right before the import, and an edit
// that cannot read them is refused. Between that second read and the import
// a moment remains that nothing closes.
//
// After the import the controller is uploaded again and compared with what
// it should hold now: the upload before, with that one routine replaced.
// Only then is the routine settled in the project's base, and no other.
//
// Before the import the base is told that the routine is sent (Sending), as
// a write tells it. An edit whose end nobody saw is then known again: a
// controller that holds exactly that took it, and it becomes the base. One
// that holds the version before it did not, or somebody took it back there;
// the next edit does not send over that unasked.

// ProjectEdit is what RunProjectEdit asks of the caller, who holds the
// project.
type ProjectEdit struct {
	// Routine is the routine to send ("Program/Routine"), "" for the only
	// one the project changed.
	Routine string
	// Plan compares the project with an upload (PlanOnto, with Only set to
	// only).
	Plan func(upload []byte, f *l5x.File, only string) (*OntoPlan, error)
	// Generated says a routine has no file: the main routine nautilus
	// writes from the project's tasks.
	Generated func(routine string) bool
	// Source is a routine's program and the target it is written for.
	Source func(routine string, f *l5x.File) (src string, t Target, err error)
	// Show, when set, is given the plan the edit goes by, refused or not.
	Show func(*OntoPlan)
	// Sending, when set, notes in the project's base that the plan's routine
	// is sent, right before the import. An error sends nothing. undo takes
	// the note out, for an edit the controller did not take.
	Sending func(p *OntoPlan) (undo func() error, err error)
	// Loaded, when set, is given a plan with nothing to send: what was sent
	// before and the controller now holds goes into the base.
	Loaded func(p *OntoPlan) error
	// Settle records the routine's new fingerprints in the project's base,
	// once the edit is verified.
	Settle func(p *OntoPlan, routine string, e BaseRoutine) error
}

// ChooseRoutineError says the project changed several routines, and an
// online edit sends one.
type ChooseRoutineError struct{ Routines []string }

func (e *ChooseRoutineError) Error() string {
	return fmt.Sprintf("the project changed %d routines, and an online edit sends one: name it with --routine (%s)", len(e.Routines), strings.Join(e.Routines, ", "))
}

// NotSentError says the routine named for an online edit stays as the
// controller has it, and why.
type NotSentError struct{ Item OntoItem }

func (e *NotSentError) Error() string { return "nothing sent: " + e.Item.String() }

// ProjectPreview is what an online edit of a recorded project would do.
type ProjectPreview struct {
	// Routine is the one it would send ("Program/Routine"), "" for none.
	Routine string
	// Refused is why it would send nothing, nil when it would go or when
	// there is nothing to send.
	Refused  error
	Warnings []string
}

// PreviewProjectEdit does all of RunProjectEdit that changes nothing: the
// upload, the plan (ProjectEdit.Show gets it) and the checks before the
// import. It writes no record either.
func PreviewProjectEdit(ctx context.Context, o Options, e ProjectEdit) (*ProjectPreview, error) {
	p, err := PrepareProjectEdit(ctx, o, e)
	if err != nil {
		return nil, err
	}
	return &p.ProjectPreview, nil
}

// decided says err is the plan's answer, not a failure to make one.
func decided(err error) bool {
	return errors.As(err, new(*ChooseRoutineError)) || errors.As(err, new(*NotSentError)) || errors.As(err, new(*OntoRefusedError)) ||
		errors.As(err, new(*NeedsDownloadError)) || errors.As(err, new(*FBDRefusedError))
}

// projectEditTo checks what an edit and its preview both need before the
// controller is read.
func projectEditTo(ctx context.Context, o Options) error {
	if o.Client == nil {
		return errors.New("deploy: no logixd client")
	}
	if o.Target.CommPath == "" {
		return errors.New("deploy: an online edit needs a comm path")
	}
	return CheckSerial(ctx, o.Client, o.Target.CommPath, o.Target.Serial)
}

// withoutProject says what an upload from a controller without a project
// means for an online edit.
func withoutProject(err error) error {
	if controllerEmpty(err) {
		return &NeedsDownloadError{Reason: "the controller has no project in it"}
	}
	return err
}

// newRun names one run and its files in the agent's work directory.
func newRun() (id string, rel func(string) string) {
	id = "deploy-" + time.Now().UTC().Format("20060102-150405.000")
	return id, func(name string) string { return path.Join(id, name) }
}

// preparedEdit is one routine's edit, planned and checked against an upload.
type preparedEdit struct {
	plan *OntoPlan
	name string // "Program/Routine"
	// expected is what the controller must hold afterwards.
	expected []byte
	edit     *routineEdit // nil when there is nothing to send
}

// prepare chooses the routine and writes its edit. Nothing is sent.
func (e ProjectEdit) prepare(rep *Report, before *l5x.File, raw []byte) (*preparedEdit, error) {
	p, err := e.choose(raw, before)
	if err != nil {
		return nil, err
	}
	if len(p.Replace) == 0 {
		return &preparedEdit{plan: p}, nil
	}
	name := p.Replace[0].Name
	if e.Generated(name) {
		return nil, &NeedsDownloadError{Reason: "routine " + name + " is the main routine nautilus writes from the project's tasks, and which routines run, and in what order, is not changed online"}
	}
	src, t, err := e.Source(name, before)
	if err != nil {
		return nil, err
	}
	// Document checks itself.
	expected, err := p.Document()
	if err != nil {
		return nil, err
	}
	r, err := planRoutine(name, src, t, t.writerOptions(rep), before, raw, expected, p.tags)
	if err != nil {
		return nil, err
	}
	r.warnings = append(r.warnings, p.heldStays(onlineWritesNoData)...)
	return &preparedEdit{plan: p, name: name, expected: expected, edit: r}, nil
}

// checkRoutine is what to do about an edit whose result is not certain. It
// goes by what the next plan lists.
func checkRoutine(name string) string {
	return "Check what the controller runs before anything else: `naut logix deploy` on the project, without --online or --download, uploads it, lists what differs and sends nothing. " +
		"Routine " + name + " not listed: the controller holds the edit. " +
		"Listed to be replaced: it does not, and --online sends it again. " +
		"Listed as sent before: it does not either, and --online --overwrite " + name + " sends it again. " +
		"Listed as having no record of what the controller held (a project without " + BaseName + "): look at the difference it names, and --online --overwrite " + name + " sends it again. " +
		"Listed as changed on the controller: it holds neither version, so look at it in Studio"
}

// RunProjectEdit makes one online edit. The Report is returned with
// whatever was measured even when err is set.
func RunProjectEdit(ctx context.Context, o Options, e ProjectEdit) (*Report, error) {
	started := time.Now()
	rep := &Report{}
	done := func(err error) (*Report, error) {
		rep.Elapsed = time.Since(started)
		return rep, err
	}
	o.Mode = Online
	if err := o.writesGate(); err != nil {
		return done(err)
	}
	if err := projectEditTo(ctx, o); err != nil {
		return done(err)
	}
	if why := rep.editSignal(ctx, o); why != "" {
		return done(&ControllerChangedError{Unchecked: why, Online: true})
	}
	up, err := uploadEdit(ctx, o, rep)
	if err != nil {
		return done(err)
	}
	pe, err := e.prepare(rep, up.before, up.raw)
	if err != nil {
		if nd := (*NeedsDownloadError)(nil); errors.As(err, &nd) {
			rep.RoutineMissing, rep.CodeDiffs = nd.RoutineMissing, nd.Values
			rep.TagsChanged, rep.Diffs = len(nd.Diffs) > 0, nd.Diffs
		}
		return done(err)
	}
	rep.Before = up.raw
	if pe.edit == nil {
		rep.Same, rep.Held = true, up.raw
		if e.Loaded != nil {
			if err := e.Loaded(pe.plan); err != nil {
				rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s was not updated with what the controller is seen to hold: %v", BaseName, err))
			}
		}
		return done(nil)
	}
	return done(up.send(ctx, o, e, rep, pe))
}

// send makes the planned edit pe through the project uploaded for it: the
// note in the base, the import, the verify. rep holds the change counters
// read before that upload.
func (up *PreparedEdit) send(ctx context.Context, o Options, e ProjectEdit, rep *Report, pe *preparedEdit) error {
	logf, keep := o.Log, o.keep()
	if logf == nil {
		logf = func(string, ...any) {}
	}
	c, commPath, rel := o.Client, o.Target.CommPath, up.rel
	upload := uploader(c, commPath, rel, keep)
	p, name, r := pe.plan, pe.name, pe.edit
	rep.Program, rep.Routine, rep.Rungs, rep.Diffs = r.program, r.routine, r.rungs, p.Replace[0].Details
	logf("%s/%s: this goes as an online edit", rep.Program, rep.Routine)
	if p.overwrites(name) {
		logf("--overwrite %s: it replaces the controller's routine, and the project cannot tell who changed it", name)
	}
	for _, w := range r.warnings {
		logf("WARNING: %s", w)
	}
	keep(rep.Controller+".expected.L5X", pe.expected)
	staged := rep.Controller + ".routine.L5X"
	if r.im.rungs {
		staged = rep.Controller + ".rungs.L5X"
	}
	keep(staged, r.partial)
	r.im.project, r.im.file = rel("before.ACD"), rel(staged)
	if err := c.PutFile(ctx, r.im.file, r.partial); err != nil {
		return err
	}
	// The note goes into the base before anything can reach the controller:
	// an edit whose end nobody sees is then still known to be the project's.
	takeBack := func() error { return nil }
	record := o.BeforeEdit
	o.BeforeEdit = func(rep *Report) (string, error) {
		if e.Sending != nil {
			undo, err := e.Sending(p)
			if err != nil {
				return "", &NoteError{Err: err}
			}
			takeBack = undo
		}
		if record == nil {
			return "", nil
		}
		return record(rep)
	}
	// An import answered with an error is looked up on the controller: the
	// note goes only when that holds the old routine, and the same upload
	// serves the verify when it holds the new one.
	r.im.refused = func(wctx context.Context, cause error) error {
		f, raw, err := upload(wctx, "after")
		if err != nil {
			return doubtRefused(name, fmt.Errorf("%w. The controller could not be read after it: %v", cause, err))
		}
		if err := pe.refused(raw, cause); err != nil {
			return err
		}
		upload = func(context.Context, string) (*l5x.File, []byte, error) { return f, raw, nil }
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("the import was answered with an error, and the controller holds routine %s as it was sent all the same: %v", name, cause))
		return nil
	}
	err := importOnline(ctx, o, rep, r.im, logf, func(wctx context.Context) error {
		return pe.verify(wctx, o, e, rep, upload, commPath, logf)
	})
	if ne := (*NoteError)(nil); errors.As(err, &ne) {
		return ne
	}
	if ou := (*OutcomeUnknownError)(nil); errors.As(err, &ou) {
		ou.Check = checkRoutine(name)
		if len(p.Tags) > 0 {
			ou.Check += ". A tag this edit makes that the controller does not hold then is not made online again: that needs a download"
		}
		return err
	}
	if err != nil {
		// Not sent, or the controller holds what it held.
		if uerr := takeBack(); uerr != nil {
			rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s still says that routine %s was sent (%v): the next edit of it has to be named, --overwrite %s", BaseName, name, uerr, name))
		}
	}
	return err
}

// NoteError refuses an online edit whose note could not be written into the
// project's base before it.
type NoteError struct{ Err error }

func (e *NoteError) Error() string {
	return fmt.Sprintf("nothing sent: an online edit is noted in %s before it goes, and that could not be written: %v", BaseName, e.Err)
}

func (e *NoteError) Unwrap() error { return e.Err }

// refused judges an import the SDK answered it did not make by after, an
// upload made since: nil when the controller holds what was sent.
func (pe *preparedEdit) refused(after []byte, cause error) error {
	k := strings.ToLower(pe.name)
	sums, err := diff.Fingerprints(after)
	if err != nil {
		return doubtRefused(pe.name, fmt.Errorf("%w. The upload after it does not read: %v", cause, err))
	}
	made := pe.plan.madeIn(after)
	switch now := sums[k].Sum; {
	case now != "" && now == pe.plan.sums[k]:
		return nil
	case now != "" && now == pe.plan.theirs.routines[k].Sum:
		return &ImportRefusedError{Err: cause, Routine: pe.name, Made: made}
	}
	return doubtRefused(pe.name, fmt.Errorf("%w. The controller now holds the routine neither as it was nor as it was sent", cause))
}

// doubtRefused is an import answered with an error, of which the controller
// does not say whether it took. The note in the base stays.
func doubtRefused(name string, err error) error {
	return &OutcomeUnknownError{Step: "online import", Err: fmt.Errorf("%w. Unless the controller turns out to hold it, the next edit of it has to be named: --overwrite %s", err, name)}
}

// ImportRefusedError is an online import the SDK answered it did not make,
// and the controller, uploaded again, holds the routine it held.
type ImportRefusedError struct {
	Err     error
	Routine string   // "Program/Routine"
	Made    []string // the new tags it made all the same
}

func (e *ImportRefusedError) Error() string {
	s := fmt.Sprintf("%v\nThe import did not take: an upload made after it shows routine %s on the controller as it was before", e.Err, e.Routine)
	if len(e.Made) > 0 {
		s += fmt.Sprintf(". It made tag %s all the same, which stays on the controller: nothing uses it until the edit goes", strings.Join(e.Made, ", "))
	}
	return s
}

func (e *ImportRefusedError) Unwrap() error { return e.Err }

// verify uploads the controller after the import, compares it with what it
// should hold and, when it does, settles the routine in the base.
func (pe *preparedEdit) verify(ctx context.Context, o Options, e ProjectEdit, rep *Report, upload func(context.Context, string) (*l5x.File, []byte, error), commPath string, logf func(string, ...any)) error {
	p, name := pe.plan, pe.name
	doubt := func(err error) error { return &OutcomeUnknownError{Step: "verify", Err: err} }
	_, after, err := upload(ctx, "after")
	if err != nil {
		return doubt(err)
	}
	// A made tag holds what Logix gives every new one (Echo, 2026-12-20).
	want, err := p.withLogixOwn(pe.expected, after)
	if err != nil {
		return doubt(err)
	}
	v, err := differsFrom(want, after)
	if err != nil {
		return doubt(err)
	}
	if len(v.protected) > 0 && rep.signalOK && o.ChangeSignal != nil {
		// Only the counters show a change to source-protected code.
		switch now, err := o.ChangeSignal(ctx); {
		case err != nil:
			rep.Warnings = append(rep.Warnings, "NOT CHECKED: whether something else changed on the controller in the same seconds, source-protected code too: its change counters could not be read after the edit: "+err.Error())
		case now != rep.signal && !oneOnlineEdit(rep.signal, now): // unmoved: nothing changed at all
			v.diffs = append(v.diffs, "something else may have changed on the controller in the same seconds (its change counters moved by more than one edit does), and source-protected code can't be compared")
		}
	}
	if len(v.diffs) > 0 {
		return doubt(&VerifyError{Diffs: v.diffs})
	}
	made, bad, err := p.madeValues(pe.expected, after)
	if err == nil && len(bad) > 0 {
		err = &VerifyError{Diffs: bad}
	}
	if err != nil {
		return doubt(err)
	}
	rep.Verified, rep.Held = true, after
	rep.Warnings = append(rep.Warnings, v.otherLength()...)
	but := ""
	if len(v.unread) > 0 {
		but = "; not compared, because naut cannot read it: " + strings.Join(v.unread, ", ")
	}
	if s := notByCode(v.protected); s != "" {
		but += "; " + s
	}
	logf("verified: the controller at %s holds what it held before, with %s replaced%s", commPath, name, but)
	for _, m := range made {
		logf("%s", m)
	}
	for _, it := range v.alarms {
		logf("alarm state moved during the edit, and is not compared: %s", it)
	}
	for _, it := range v.text {
		if strings.EqualFold(it.Name, "routine "+name) {
			rep.Warnings = append(rep.Warnings, "not carried by an online edit, the code is the same: "+it.String())
		} else {
			rep.Warnings = append(rep.Warnings, "changed on the controller during the edit, not by it, and only in its text: "+it.String())
		}
	}
	if err := p.settle(name, after, e.Settle); err != nil {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("the edit is live and verified, but %s was not updated (%v): until it is, %s may read as changed on both sides or on the controller; take the controller's in with naut logix base --accept %s --from <a fresh upload>", BaseName, err, name, name))
	}
	return nil
}

// choose makes the plan for one routine: the one named, or the only one the
// project changed. A plan without a Replace changes nothing.
func (e ProjectEdit) choose(raw []byte, f *l5x.File) (*OntoPlan, error) {
	show := e.Show
	if show == nil {
		show = func(*OntoPlan) {}
	}
	name := e.Routine
	if name == "" {
		p, err := e.Plan(raw, f, "")
		if err != nil {
			return nil, err
		}
		if len(p.Refusals) > 0 || len(p.Replace) != 1 {
			show(p)
		}
		switch {
		case len(p.Refusals) > 0:
			return nil, &OntoRefusedError{Reasons: p.Refusals, Online: true}
		case p.Empty():
			return p, nil
		case len(p.Replace) == 0:
			return nil, needsDownload(p)
		case len(p.Replace) > 1:
			ce := &ChooseRoutineError{}
			for _, it := range p.Replace {
				ce.Routines = append(ce.Routines, it.Name)
			}
			return nil, ce
		}
		name = p.Replace[0].Name
	}
	p, err := e.Plan(raw, f, name)
	if err != nil {
		return nil, err
	}
	show(p)
	if len(p.Refusals) > 0 {
		return nil, &OntoRefusedError{Reasons: p.Refusals, Online: true}
	}
	// Tags holds only what this edit makes (onlinetag.go).
	if len(p.Add)+len(p.Settings) > 0 {
		return nil, needsDownload(p)
	}
	for _, it := range p.NotSent {
		if strings.EqualFold(it.Name, "routine "+name) {
			return nil, &NotSentError{it}
		}
	}
	return p, nil
}

// needsDownload is what a plan holds that no online edit carries.
func needsDownload(p *OntoPlan) error {
	var parts []string
	list := func(what string, items []OntoItem) {
		for _, it := range items {
			parts = append(parts, what+" "+it.String())
		}
	}
	list("the controller has no routine", p.Add)
	list("the controller has no tag", p.Tags)
	list("an online edit never changes a value, and the project changed", p.Settings)
	return &NeedsDownloadError{Reason: strings.Join(parts, "; ")}
}

// overwrites says the plan sends name because the caller named it, not
// because the base says the project changed it.
func (p *OntoPlan) overwrites(name string) bool {
	for _, n := range p.in.Overwrite {
		if strings.EqualFold(n, name) {
			return true
		}
	}
	return false
}

// settle hands on the fingerprints of one routine after a verified edit:
// the controller's as it now exports it, and the project's as planned.
func (p *OntoPlan) settle(name string, after []byte, to func(*OntoPlan, string, BaseRoutine) error) error {
	sums, err := diff.Fingerprints(after)
	if err != nil {
		return err
	}
	k := strings.ToLower(name)
	s := sums[k]
	if s.Sum == "" {
		return fmt.Errorf("the controller's routine has no fingerprint: %s", s.Why)
	}
	return to(p, name, BaseRoutine{Controller: s.Sum, Project: p.ours[k]})
}

// routineEdit is one routine's partial, checked against the upload.
type routineEdit struct {
	partial          []byte
	program, routine string // as the controller names them
	rungs            int    // a ladder routine's, in the project
	im               routineImport
	warnings         []string
}

// planRoutine writes the routine's partial and checks what it names against
// the controller: only the tags and Add-On Instructions this routine uses,
// since what the others use is theirs. expected is the upload with the plan
// in it: the partial must say the same, of the routine planned. made are the
// new tags the plan makes, by tagKey: their elements go in the partial.
func planRoutine(planned, src string, t Target, wopts writer.Options, before *l5x.File, raw, expected []byte, made map[string][]byte) (*routineEdit, error) {
	var out *routineEdit
	if t.Language == "fbd" {
		// The project's marks say which tags are the program's
		// (writer.Options.ProgramTags). What the settings say is the
		// plan's to judge.
		e, _, err := planFBDRoutine(src, wopts, before, made)
		if err != nil {
			return nil, err
		}
		out = &routineEdit{partial: e.partial, program: e.program, routine: e.routine, warnings: e.warnings, im: routineImport{replaced: uint32(e.sheets)}}
	} else {
		var err error
		if out, err = planTextRoutine(src, t, wopts, before, made); err != nil {
			return nil, err
		}
	}
	name := out.program + "/" + out.routine
	if !strings.EqualFold(name, planned) {
		return nil, fmt.Errorf("the plan is for routine %s, and its file writes %s: not sent", planned, name)
	}
	if !out.im.rungs {
		// The routine goes in whole: what the controller's has and the
		// project does not say, its description and how an FBD is drawn,
		// goes with it, as the plan has it.
		mine, err := layoutOf(out.partial)
		if err != nil {
			return nil, err
		}
		theirs, err := layoutOf(raw)
		if err != nil {
			return nil, err
		}
		k := strings.ToLower(name)
		m, ok1 := mine.routines[k]
		u, ok2 := theirs.routines[k]
		if !ok1 || !ok2 {
			return nil, fmt.Errorf("routine %s: not found in the partial or the upload", name)
		}
		was, el := raw[u.start:u.end], out.partial[m.start:m.end]
		if t.Language == "fbd" {
			el = keepDrawing(was, el)
		}
		if el, err = keepDescription(was, el); err != nil {
			return nil, fmt.Errorf("routine %s: %w", name, err)
		}
		out.partial = slices.Concat(out.partial[:m.start], el, out.partial[m.end:])
	}
	pf, err := l5x.Parse(out.partial)
	if err != nil {
		return nil, fmt.Errorf("the online edit does not read: %w", err)
	}
	ef, err := l5x.Parse(expected)
	if err != nil {
		return nil, err
	}
	want, got := routineNamed(ef, name), routineNamed(pf, name)
	if want == nil || got == nil {
		return nil, fmt.Errorf("routine %s: not found in the online edit or in the plan", name)
	}
	if out.im.rungs && got.Type == "" {
		got.Type = "RLL" // a rung partial does not say it
	}
	if d := routineDiff(name, want, got); len(d) > 0 {
		return nil, fmt.Errorf("the online edit is not what the plan compared, so it is not sent: %s", strings.Join(d, "; "))
	}
	return out, nil
}

// keepDescription gives a routine without a description the controller's.
func keepDescription(theirs, ours []byte) ([]byte, error) {
	d := descriptionOf(theirs)
	if d == nil || descriptionOf(ours) != nil {
		return ours, nil
	}
	_, rest, err := openTag(ours)
	if err != nil || !bytes.HasPrefix(rest, []byte(">")) {
		return ours, err
	}
	open := ours[:len(ours)-len(rest)]
	return slices.Concat(open, []byte(">\n"), withEnding(d, lineEnding(ours)), rest[1:]), nil
}

// routineNamed is one program routine's logic, nil when f does not hold it.
func routineNamed(f *l5x.File, name string) *l5x.RoutineLogic {
	for k, r := range l5x.LogicOf(f).Routines {
		if strings.EqualFold(k, name) {
			return r
		}
	}
	return nil
}

// planTextRoutine is planFBDRoutine for a ladder or ST routine.
func planTextRoutine(src string, t Target, wopts writer.Options, before *l5x.File, made map[string][]byte) (*routineEdit, error) {
	partial, err := onlinePartial(t.Language, src, wopts)
	if err != nil {
		return nil, err
	}
	if err := checkOnlineData(partial); err != nil {
		return nil, err
	}
	if partial, err = spliceMade(partial, made); err != nil {
		return nil, err
	}
	gen, err := l5x.Parse(partial)
	if err != nil {
		return nil, fmt.Errorf("the generated online edit does not parse: %w", err)
	}
	if len(gen.Controller.Programs) != 1 || len(gen.Controller.Programs[0].Routines) != 1 {
		return nil, errors.New("the generated online edit is not one routine")
	}
	prog, rout := gen.Controller.Programs[0].Name, gen.Controller.Programs[0].Routines[0].Name
	want, have := l5x.LogicOf(gen), l5x.LogicOf(before)
	if d := contextDiffs(want, have, false, made); len(d) > 0 {
		return nil, &NeedsDownloadError{Diffs: d}
	}
	if bad := shadowedTags(before, prog, rout, want); len(bad) > 0 {
		return nil, &OntoRefusedError{Reasons: bad, Online: true}
	}
	// The plan judged the block settings. What it leaves out, a MESSAGE's
	// parameters and an Add-On Instruction's own presets, is judged here.
	code, err := writer.CodeValues("program."+langOf(t), src, wopts)
	if err != nil {
		return nil, err
	}
	var rest []writer.CodeValue
	for _, v := range code {
		if !Stated(v) {
			rest = append(rest, v)
		}
	}
	if d := codeValueDiffs(rest, before); len(d) > 0 {
		return nil, &NeedsDownloadError{Values: d}
	}
	out := &routineEdit{partial: partial, rungs: len(gen.Controller.Programs[0].Routines[0].Rungs)}
	for _, p := range before.Controller.Programs {
		for _, r := range p.Routines {
			if strings.EqualFold(p.Name, prog) && strings.EqualFold(r.Name, rout) {
				if lang := map[bool]string{true: "ST", false: "RLL"}[t.Language == "st"]; r.Type != lang {
					return nil, fmt.Errorf("%s/%s is a %s routine on the controller, not %s: an online edit cannot change a routine's language", p.Name, r.Name, r.Type, lang)
				}
				out.program, out.routine = p.Name, r.Name
				out.im = routineImport{rungs: t.Language != "st", running: len(r.Rungs)}
			}
		}
	}
	if out.routine == "" {
		return nil, &NeedsDownloadError{RoutineMissing: true}
	}
	return out, nil
}
