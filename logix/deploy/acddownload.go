package deploy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/diff"
)

// The plan of `naut logix download`: a whole Logix Designer project (an ACD:
// a backup, or one made in Studio) over whatever the controller holds.
//
// Nothing of the controller's is kept, so the plan is about what is lost. It
// is made from the controller's upload and from the ACD's own export, both
// converted by the SDK, and compared as `naut logix diff` compares. Its token
// covers the file, what is on the controller and who the controller is, never
// a tag's value, as a deploy's does (planToken). Two things differ from it:
//
//   - The token says when the plan was made, and is good for planMaxAge.
//     Restoring the project the controller already runs leaves nothing for a
//     hash to see: the same command, recalled from a shell's history, would
//     put every value back once more.
//   - The change counters, when target.logix.host is set, are in it.

// ACDDownload is the project to download and what the caller said of it.
type ACDDownload struct {
	File string // its name, for the plan
	Raw  []byte
	// DiscardEdits lets a download go that loses online edits pending on the
	// controller.
	DiscardEdits bool
	// Replaces names the project on the controller when it is not the one
	// this file is.
	Replaces string
}

// ACDPlan is what downloading an ACD will do.
type ACDPlan struct {
	*DownloadPlan
	File, SHA256 string
	// Staged is the ACD in the agent's work directory, and uploaded the
	// controller's.
	Staged, uploaded string
	// Lost are the things only the controller has, New those only the file
	// has and Differing those both have, otherwise ("routine Main/Fill: …").
	Lost, New, Differing []string
	// TextOnly counts what differs in a comment or in spacing alone, and
	// ValuesOnly the tags that differ in their value alone.
	TextOnly, ValuesOnly int
	// Protected counts the source-protected items both have with nothing
	// readable between them: whether their code is the same can't be told.
	Protected int
	// Edits are the routines with online edits pending on the controller;
	// Forces the tags the controller's upload holds forced, and FileForces,
	// FileEdits the ACD's own.
	Edits, Forces, FileEdits, FileForces []string

	o       Options
	rep     *Report
	product string // the identity's name of the controller, "" when not read
	// confirmed is when the plan o.Plan names was made, when that plan is
	// this one; zero when it is not.
	confirmed time.Time
}

// PlanACD stages the ACD, uploads the controller and works out what the
// download would do. It changes nothing on the controller. Refused says why
// it would not go, whoever confirms it.
func PlanACD(ctx context.Context, o Options, d ACDDownload) (*ACDPlan, error) {
	c, t := o.Client, o.Target
	runID := "download-" + downloadClock().UTC().Format("20060102-150405.000")
	rel := func(name string) string { return path.Join(runID, name) }
	sum := sha256.Sum256(d.Raw)
	a := &ACDPlan{File: d.File, SHA256: hex.EncodeToString(sum[:]), Staged: rel("file/" + d.File), uploaded: rel("controller.ACD"), o: o, rep: &Report{}}
	if err := c.PutFile(ctx, a.Staged, d.Raw); err != nil {
		return nil, err
	}
	if _, evs, err := c.Convert(ctx, a.Staged, rel("project.L5X"), false); err != nil {
		return nil, withEvents("reading "+d.File, err, evs)
	}
	genRaw, err := c.GetFile(ctx, rel("project.L5X"))
	if err != nil {
		return nil, err
	}
	gen, err := l5x.Parse(genRaw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", d.File, err)
	}
	if gen.Controller == nil {
		return nil, fmt.Errorf("%s: no controller in its export", d.File)
	}

	uploadedAt := downloadClock() // what a plan's age counts from
	// The counters before the upload, so a change made after it shows.
	a.rep.readSignal(ctx, o)
	before, beforeRaw, err := uploader(c, t.CommPath, rel, func(string, []byte) {})(ctx, "controller")
	empty := controllerEmpty(err)
	switch {
	case empty:
		before, beforeRaw = &l5x.File{Controller: &l5x.Controller{}}, nil
	case err != nil:
		return nil, fmt.Errorf("reading the controller: %w", err)
	case before.Controller == nil:
		return nil, errors.New("reading the controller: no controller in its export")
	}
	in := planInput{o: o, gen: gen, genRaw: genRaw, before: before, beforeRaw: beforeRaw, empty: empty}
	in.o.ResetValues = true // nothing of the controller's values is kept
	if !empty {
		in.mode = controllerMode(ctx, c, a.uploaded, t.CommPath)
	}
	id, note := readIdentity(ctx, c, t.CommPath)
	if in.note = note; id != nil {
		in.who, in.serial, a.product = id, formatSerial(id.Serial), id.ProductName
	}
	in.notRechecked = checksPlan(ctx, c)
	a.rep.bindSignal(id, note)
	in.checked, in.unchecked = a.rep.signalOK, a.rep.signalNote

	var covered []string
	if !empty {
		if covered, err = a.compare(beforeRaw, genRaw); err != nil {
			return nil, err
		}
		if a.Edits, err = editedRoutines(before, beforeRaw); err != nil {
			return nil, fmt.Errorf("the controller's export: %w", err)
		}
		if a.Forces, err = forcedTags(beforeRaw); err != nil {
			return nil, fmt.Errorf("the controller's export: %w", err)
		}
	}
	if a.FileEdits, err = editedRoutines(gen, genRaw); err != nil {
		return nil, fmt.Errorf("%s: %w", d.File, err)
	}
	if a.FileForces, err = forcedTags(genRaw); err != nil {
		return nil, fmt.Errorf("%s: %w", d.File, err)
	}

	counters := ""
	if a.rep.signalOK {
		counters = a.rep.signal.Counters
	}
	// Pending edits are in covered: they change their routine's fingerprint.
	made := func(at time.Time) *DownloadPlan {
		in.written = strings.Join([]string{a.SHA256, strconv.FormatInt(at.Unix(), 10), a.product, counters,
			strconv.FormatBool(d.DiscardEdits), d.Replaces,
			strings.Join(a.Forces, "\x01"), strings.Join(covered, "\x01")}, "\x00")
		p := makePlan(in)
		p.Token += "-" + strconv.FormatInt(at.Unix(), 36)
		return p
	}
	a.DownloadPlan = made(uploadedAt)
	// The plan confirmed is this one when, made at the time its token says,
	// it has that token.
	_, at, _ := strings.Cut(o.Plan, "-")
	if n, err := strconv.ParseInt(at, 36, 64); err == nil {
		if p := made(time.Unix(n, 0)); p.Token == o.Plan {
			a.confirmed = time.Unix(n, 0)
			if planAge(a.confirmed) == nil {
				a.DownloadPlan = p
			}
		}
	}
	a.Refused = strings.Join(a.refusals(d, beforeRaw, genRaw), "; ")
	return a, nil
}

// compare fills in what the download does to the controller's project, and
// returns what the token covers of the comparison: every item's verdict and
// the fingerprint of the controller's side, without values.
func (a *ACDPlan) compare(beforeRaw, genRaw []byte) (covered []string, err error) {
	with, err := diff.CompareXML(beforeRaw, genRaw, diff.Options{})
	if err != nil {
		return nil, err
	}
	r, err := diff.CompareXML(beforeRaw, genRaw, diff.Options{IgnoreValues: true})
	if err != nil {
		return nil, err
	}
	r.WithoutValues(with)
	a.ValuesOnly = r.ValuesOnly
	// The comparison says nothing of the file's source-protected items.
	onCtl, err := diff.Protected(beforeRaw)
	if err != nil {
		return nil, err
	}
	file, err := diff.Protected(genRaw)
	if err != nil {
		return nil, err
	}
	up := protectedClear(onCtl)
	inFile, seen := protectedClear(file), map[string]bool{}
	for _, it := range r.Items {
		name := it.Kind + " " + it.Name
		key := strings.ToLower(name)
		seen[key] = true
		alike := false // both protected, with the same clear part
		if sum := inFile[key]; sum != "" {
			it.InProject = true
			if alike = sum == up[key]; !alike && up[key] != "" {
				it.Details = []string{"source-protected: what can be read of it differs (its header, parameters or texts)"}
			}
		}
		it.UploadSum += up[key]
		covered = append(covered, name+"\x02"+it.Verdict.String()+"\x02"+it.UploadSum+"\x02"+strings.Join(it.Details, "\x02"))
		switch {
		case alike:
			a.Protected++
		case it.Verdict == diff.Same:
		case it.Verdict == diff.EquivalentText:
			a.TextOnly++
		case it.InUpload && !it.InProject:
			a.Lost = append(a.Lost, name)
		case it.InProject && !it.InUpload:
			a.New = append(a.New, name)
		default:
			a.Differing = append(a.Differing, name+": "+strings.Join(it.Details, "; "))
		}
	}
	for _, p := range file {
		if name := p.Kind + " " + p.Name; !seen[strings.ToLower(name)] {
			a.New = append(a.New, name+" (source-protected)")
		}
	}
	return covered, nil
}

// protectedClear are the hashes of source-protected items' clear parts, by
// folded "kind name".
func protectedClear(items []diff.ProtectedItem) map[string]string {
	out := map[string]string{}
	for _, p := range items {
		out[strings.ToLower(p.Kind+" "+p.Name)] = p.Clear
	}
	return out
}

// catalogRe finds a controller's catalog number at the start of an identity's
// product name ("1756-L85E/B"; an Echo's is a name, "Emulate 5580
// Controller"), without the K or XT of a coated or extreme-environment one,
// and safetyCPURe a safety controller's: 1756-L84ES, 1756-L73S, 5069-L320ERMS2K.
var (
	catalogRe   = regexp.MustCompile(`(?i)^(\d{4}-L\d\w*?)(?:K|XT)?(?:[/ ]|$)`)
	safetyCPURe = regexp.MustCompile(`(?i)^\d{4}-L\d+[A-Z]*S\d?K?(?:[/ ]|$)`)
)

// refusals are why the download would not go, whoever confirms it.
func (a *ACDPlan) refusals(d ACDDownload, beforeRaw, genRaw []byte) (why []string) {
	if safetyRe.Match(beforeRaw) || safetyCPURe.MatchString(a.Processor) || a.Empty && safetyCPURe.MatchString(a.product) {
		why = append(why, "the controller is a safety controller: what a download does to its safety signature is not known, so naut does not download to one. Use Logix Designer")
	}
	if safetyRe.Match(genRaw) || safetyCPURe.MatchString(a.ProjectProcessor) {
		why = append(why, a.File+" is a safety controller's project, which naut does not download. Use Logix Designer")
	}
	if a.Empty {
		// No project says what it is: its identity does.
		is, want := catalogRe.FindStringSubmatch(a.product), catalogRe.FindStringSubmatch(a.ProjectProcessor)
		if is != nil && want != nil && !strings.EqualFold(is[1], want[1]) {
			why = append(why, fmt.Sprintf("the controller is a %s, and this project is for a %s", a.product, a.ProjectProcessor))
		}
	}
	if !a.Empty {
		if a.Processor != "" && a.ProjectProcessor != "" && !strings.EqualFold(a.Processor, a.ProjectProcessor) {
			why = append(why, fmt.Sprintf("the controller is a %s, and this project is for a %s", a.Processor, a.ProjectProcessor))
		}
		switch other := !strings.EqualFold(a.Controller, a.ProjectController); {
		case other && d.Replaces == "":
			why = append(why, fmt.Sprintf("the controller holds project %q, and this file is project %q: a download would replace another project; pass --replaces %s when you mean it", a.Controller, a.ProjectController, a.Controller))
		case d.Replaces != "" && d.Replaces != a.Controller:
			why = append(why, fmt.Sprintf("--replaces %s, and the controller holds project %q", d.Replaces, a.Controller))
		}
	}
	if err := serialPinned(a.o.Target.Serial, a.Serial, a.SerialNote); err != nil {
		why = append(why, err.Error())
	}
	if len(a.Edits) > 0 && !d.DiscardEdits {
		why = append(why, fmt.Sprintf("online edits are pending on the controller in %s, and the download loses them: accept or cancel them in Logix Designer, or pass --discard-edits", strings.Join(a.Edits, ", ")))
	}
	return why
}

// ACDPlanAgainError refuses a download whose confirmation is not of the plan
// this run printed: none was named, or it is another by now, or too old. The
// new plan can be confirmed. Nothing was sent.
type ACDPlanAgainError struct{ Why string }

func (e *ACDPlanAgainError) Error() string { return "download refused, nothing sent: " + e.Why }

// planAge refuses a plan made too long ago (or, by another machine's clock,
// too far ahead).
func planAge(at time.Time) error {
	age := downloadClock().Sub(at)
	if age < -planMaxAge {
		return &ACDPlanAgainError{Why: "the plan you confirmed was made later than this computer's clock says it is now: read the new one"}
	}
	if age > planMaxAge {
		return &ACDPlanAgainError{Why: fmt.Sprintf("the plan you confirmed was made %s ago, and a plan is good for %s: read the new one", age.Round(time.Second), planMaxAge)}
	}
	return nil
}

// Confirm refuses a download whose typed name or plan does not match.
func (a *ACDPlan) Confirm() error {
	want := a.Confirmation()
	switch {
	case a.o.ByFlags != ByFlagsAllowed:
		return &FlagDownloadsRefusedError{Controller: want, CommPath: a.CommPath}
	case a.Refused != "":
		return errors.New(a.Refused + "; nothing sent")
	case a.o.Confirm != want:
		return &ConfirmError{Want: want, Got: a.o.Confirm, ByFlags: true}
	case a.o.Plan == "":
		return &ACDPlanAgainError{Why: "plan first: `naut logix download` without --yes prints the plan and sends nothing, and the command it ends with confirms that plan by its token (--plan)"}
	case a.confirmed.IsZero():
		return &ACDPlanAgainError{Why: fmt.Sprintf("the plan you confirmed (%s) is not this one: the controller, the file or an option changed since. Read the new one", a.o.Plan)}
	}
	return planAge(a.confirmed)
}

// Before is the controller's project as the plan's upload has it, an ACD: the
// way back from a download nobody wanted.
func (a *ACDPlan) Before(ctx context.Context) ([]byte, error) {
	return a.o.Client.GetFile(ctx, a.uploaded)
}

// Recheck refuses a download whose controller stopped or started since its
// plan, or was edited or downloaded to. Called right before the send.
func (a *ACDPlan) Recheck(ctx context.Context, mode string) error {
	if !a.Empty {
		if err := modeMoved(a.Mode, mode); err != nil {
			return err
		}
	}
	return a.rep.recheckSignal(ctx, a.o)
}

// planListed is how many lines a list of the plan shows.
const planListed = 40

// Lines is the plan in words.
func (a *ACDPlan) Lines() []string {
	var out []string
	add := func(format string, v ...any) { out = append(out, fmt.Sprintf(format, v...)) }
	// cut is for what naut logix diff lists too: edits and forces are all shown.
	cut := planListed
	list := func(head string, items []string) {
		if len(items) == 0 {
			return
		}
		add("  %s: %d", head, len(items))
		for i, it := range items {
			if i == cut {
				add("    … and %d more (naut logix diff names them all)", len(items)-cut)
				break
			}
			add("    %s", it)
		}
	}
	serial := a.Serial
	if serial == "" {
		serial = "not read (" + a.SerialNote + ")"
	}
	add("DOWNLOAD to %s at %s (plan %s)", a.Confirmation(), a.CommPath, a.Token)
	if a.Refused != "" {
		add("  REFUSED: %s", a.Refused)
	}
	if a.Empty {
		add("  controller: holds no project, so nothing on it is lost; serial %s", serial)
		add("  a download to a controller with no project has not been tried on a real one")
	} else {
		add("  controller: %s, %s rev %s, serial %s", a.Controller, a.Processor, a.Revision, serial)
	}
	add("  file:       %s, %s, %s rev %s, sha256 %s", a.File, a.ProjectController, a.ProjectProcessor, a.ProjectRevision, a.SHA256[:16])
	switch {
	case a.Empty:
	case inRun(a.Mode):
		add("  mode: %s now; it STAYS in Program mode after the download", a.Mode)
		add("  THE CONTROLLER STOPS: the logic stops scanning and every output goes to the state its module's configuration gives Program mode")
	case a.Mode == "":
		add("  mode: NOT READ. TAKE IT THAT THE CONTROLLER RUNS, AND IT STOPS: a download needs Program mode, and the controller stays in it")
	default:
		add("  mode: %s (stopped already); it stays in Program mode", a.Mode)
	}
	if !a.Empty {
		add("  THE WHOLE PROJECT IS REPLACED. Nothing on the controller is kept:")
		list("LOST, only on the controller", a.Lost)
		list("REPLACED, the file has it otherwise (upload: the controller, project: the file)", a.Differing)
		list("I/O module configuration REPLACED (controller → file)", a.Changed)
		list("I/O module configuration that could not be read, so it may be replaced", a.Unread)
		list("new, only in the file", a.New)
		if a.TextOnly > 0 {
			add("  replaced in a comment or in spacing only: %d", a.TextOnly)
		}
		if len(a.Lost)+len(a.Differing)+len(a.New)+a.TextOnly == 0 {
			but := ""
			if a.Protected > 0 {
				but = ", as far as it can be read"
			}
			add("  logic, I/O and tags: the file has what the controller has%s", but)
		}
		if a.Protected > 0 {
			seen := "a change to it after this plan's upload that leaves its header as it is shows in the change counters only"
			if a.Unchecked != "" {
				seen += ", which are not checked"
			}
			add("  source-protected: %d on both sides, whether their code is the same can't be told; %s", a.Protected, seen)
		}
		cut = -1 // no more than these lists below
		list("LOST, online edits pending on the controller", a.Edits)
		list("forced on the controller", a.Forces)
		add("  tag values: EVERY tag starts at the file's value. %d differ from the controller's in the value alone now; what the process has moved since the file was saved is lost", a.ValuesOnly)
	}
	cut = -1
	list("online edits pending in the file itself", a.FileEdits)
	list("forced in the file itself", a.FileForces)
	if len(a.Forces)+len(a.FileForces) > 0 {
		add("  NOT CHECKED: whether forces are enabled, which no export says")
	}
	if a.Unchecked != "" {
		add("  NOT CHECKED for edits after this plan's upload: %s", a.Unchecked)
	} else {
		add("  edits after this plan's upload: the controller's change counters are read again just before the download, and a change refuses it, nothing sent")
	}
	if a.NotRechecked != "" {
		add(notRecheckedLine, a.NotRechecked)
	}
	add("  this plan is good for %s", planMaxAge)
	return out
}

// editedRoutines are the routines ("Program/Routine") whose export says
// online edits are pending, or whose text was not found to look at.
func editedRoutines(f *l5x.File, raw []byte) ([]string, error) {
	l, err := layoutOf(raw)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, pg := range f.Controller.Programs {
		for _, r := range pg.Routines {
			at, ok := l.routines[strings.ToLower(pg.Name+"/"+r.Name)]
			if !ok || editMarkRe.Match(raw[at.start:at.end]) {
				out = append(out, pg.Name+"/"+r.Name)
			}
		}
	}
	return out, nil
}

// forcedTags are the tags an export holds forced values of. Those outside a
// tag of a program or the controller (a module's I/O) are counted.
func forcedTags(raw []byte) ([]string, error) {
	left := len(forceRe.FindAllIndex(raw, -1))
	spans, err := tagSpans(raw)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, s := range spans {
		if n := len(forceRe.FindAllIndex(raw[s.start:s.end], -1)); n > 0 {
			out, left = append(out, s.label), left-n
		}
	}
	if left > 0 {
		out = append(out, fmt.Sprintf("%d module I/O tag(s)", left))
	}
	return out, nil
}
