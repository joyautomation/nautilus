package deploy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/diff"
	"github.com/joyautomation/nautilus/logix/logixd"
)

// The download of a project that records its Logix programs
// (target.logix.programs).
//
// Such a project holds the controller's programs routine by routine, and
// never everything the controller holds. So it is downloaded the way an FBD
// program is (fbddownload.go): the controller is uploaded, that upload is
// copied, and the routines the plan sends (onto.go, all of them at once) are
// imported over the copy one by one, the generated main routine last. The
// copy is built, read back and compared with the plan's document (the upload
// with the plan in it) before anything is sent; then it is downloaded, the
// controller uploaded again and compared with that document, and only then
// is logix-base.json told what the controller holds.
//
// Nothing is removed: a routine, tag or definition only the controller has
// stays in the copy. Every tag value goes back to the upload's, but for the
// block settings the plan sends.
//
// An overwrite import writes every context tag of a partial over the copy's,
// its data and description included, or the type's default where the
// partial carries none, and a context Add-On Instruction's definition over
// the copy's (measured offline, L1, 2026-12-17). So each partial carries, as
// context, every tag its routine names exactly as the plan's document has it
// (withData: the upload's element whole, or the plan's own for a new tag or
// a changed setting), and no definition at all: the plan never sends one.
// An alias tag it names goes the same way, behind its target, and with it
// every other alias that reaches a tag of the partial (downloadalias.go).
//
// Refused by name, nothing sent: everything the plan refuses; a difference
// the import kept (the plan's Differing: a download would replace it); a
// routine with pending online edits, forced values in the upload, a safety
// controller; a new tag no sent routine names; an alias tag no import was
// measured to leave as it is, or a new one of nothing; a controller with no project,
// --reset-values; change counters that cannot be read; a plan whose upload is
// older than planMaxAge when it is confirmed or sent; and whatever a
// download's plan refuses (another name, processor or serial, modules).

// ProjectDownload is what RunProjectDownload asks of the caller, who holds
// the project.
type ProjectDownload struct {
	// Plan compares the project with an upload (PlanOnto, every routine).
	Plan func(upload []byte, f *l5x.File) (*OntoPlan, error)
	// Show, when set, is given the plan the download goes by, refused or not.
	Show func(*OntoPlan)
	// Settled records in the project's base what the controller holds after
	// a verified download: after is its upload.
	Settled func(p *OntoPlan, after []byte) error
}

// ProjectDownloadRefusedError refuses a download of a recorded project
// before anything is sent.
type ProjectDownloadRefusedError struct{ Reasons []string }

func (e *ProjectDownloadRefusedError) Error() string {
	return fmt.Sprintf("download refused, nothing sent: %s", strings.Join(e.Reasons, "; "))
}

// BuildRefusedError is a copy Logix would not build: its own words, and
// which routines were imported into it. Nothing was sent.
type BuildRefusedError struct {
	Imported []string
	Err      error
}

func (e *BuildRefusedError) Error() string {
	return fmt.Sprintf("Logix does not build the controller's project with routine(s) %s imported into it, nothing sent: %v", strings.Join(e.Imported, ", "), e.Err)
}

func (e *BuildRefusedError) Unwrap() error { return e.Err }

// planMaxAge is how old the upload a download keeps every value of may be
// when the download is confirmed, and when it is sent.
const planMaxAge = 15 * time.Minute

// downloadClock is the time, for the age of a plan; tests set it.
var downloadClock = time.Now

// projectPartial is one routine's import into the copy.
type projectPartial struct {
	name    string // "Program/Routine", as the controller spells it
	program string
	body    []byte // the routine's element, as the plan compared it
	doc     []byte
}

// RunProjectDownload downloads a recorded project, or (Mode BuildOnly) says
// what a download would do: the plan, built and read back, nothing sent. The
// Report is returned with whatever was measured even when err is set.
func RunProjectDownload(ctx context.Context, o Options, e ProjectDownload) (*Report, error) {
	started := time.Now()
	rep := &Report{}
	done := func(err error) (*Report, error) {
		rep.Elapsed = time.Since(started)
		return rep, err
	}
	logf, keep := o.Log, o.keep()
	if logf == nil {
		logf = func(string, ...any) {}
	}
	if o.Client == nil {
		return done(errors.New("deploy: no logixd client"))
	}
	if o.Mode != Download && o.Mode != BuildOnly {
		return done(fmt.Errorf("deploy: a recorded project's download runs as a download or its plan, not %s", o.Mode))
	}
	t, c := o.Target, o.Client
	refuse := func(reasons ...string) (*Report, error) {
		return done(&ProjectDownloadRefusedError{Reasons: reasons})
	}
	if t.CommPath == "" {
		return refuse("a project that records its Logix programs is downloaded onto the controller's own project, uploaded first: set target.logix.comm-path")
	}
	if o.Mode == Download && o.Plan == "" {
		return refuse(planFirst)
	}
	if o.ResetValues {
		return refuse("--reset-values: such a download keeps every value as of the controller's upload, but for the block settings the plan sends; the project holds no values to reset to")
	}
	// The change counters (and who answers at the comm path) before the
	// upload: a download that cannot see a change made since replaces it.
	if why := rep.editSignal(ctx, o); why != "" {
		return refuse("the controller's change counters cannot be read (" + why + "), and a download of such a project needs them to see a change made on the controller since its upload")
	}
	_, rel := newRun()
	upload := uploader(c, t.CommPath, rel, keep)
	before, raw, err := upload(ctx, "before")
	if err != nil {
		if controllerEmpty(err) {
			return refuse(fmt.Sprintf("the controller at %s holds no project: such a project is downloaded onto the controller's own, so a first download is a whole project's", t.CommPath))
		}
		return done(err)
	}
	uploaded := downloadClock()
	rep.Controller, rep.Before = before.Controller.Name, raw
	rep.ModeBefore = controllerMode(ctx, c, rel("before.ACD"), t.CommPath)
	if o.Mode == Download && !o.ProgramMode && inRun(rep.ModeBefore) {
		logf("the controller at %s is in %s mode; a download needs Program mode", t.CommPath, rep.ModeBefore)
		return done(&StartStateError{Mode: rep.ModeBefore})
	}
	p, err := e.Plan(raw, before)
	if err != nil {
		return done(err)
	}
	if e.Show != nil {
		e.Show(p)
	}
	if why := downloadRefusals(p, before, raw); len(why) > 0 {
		return refuse(why...)
	}
	if p.Empty() {
		rep.Same, rep.Held = true, raw
		logf("nothing to download: the project changes nothing on the controller")
		return done(nil)
	}
	expected, err := p.Document()
	if err != nil {
		return done(err)
	}
	parts, why, err := p.downloadPartials(before, expected)
	if err != nil {
		return done(err)
	}
	if len(why) > 0 {
		return refuse(why...)
	}
	for _, list := range [][]OntoItem{p.Replace, p.Add, p.Settings} {
		for _, it := range list {
			rep.Diffs = append(rep.Diffs, it.String())
		}
	}
	for _, it := range p.Tags {
		rep.Diffs = append(rep.Diffs, "new tag "+it.String())
	}
	rep.TagsChanged = len(p.Tags) > 0
	vp := &ValuePlan{}
	for _, it := range p.Settings {
		vp.Reset = append(vp.Reset, it.String())
	}
	for _, st := range scopedTags(before) {
		if _, patched := p.patches[st.key]; st.tag.TagType != "Alias" && !patched {
			vp.Kept = append(vp.Kept, tagName(st.tag))
		}
	}
	for _, it := range p.Tags {
		vp.New = append(vp.New, it.Name)
	}
	sort.Strings(vp.Kept)
	rep.Values = vp
	keep(rep.Controller+".expected.L5X", expected)
	for i, pt := range parts {
		keep(fmt.Sprintf("%s.%02d.routine.L5X", rep.Controller, i+1), pt.doc)
	}

	// The plan. The project is the controller's own: its name, processor and
	// revision are the target's, its I/O the controller's.
	major, minor, _ := strings.Cut(t.Revision, ".")
	gen := &l5x.File{Controller: &l5x.Controller{Name: t.Controller, ProcessorType: t.Processor, MajorRev: major, MinorRev: minor, Modules: before.Controller.Modules}}
	dp := planFor(ctx, o, p.downloadToken(parts), gen, before, nil, nil, nil, false, rep, rel("before.ACD"))
	dp.Recorded, dp.UploadedAt = true, uploaded
	dp.Diffs = append([]string{}, rep.Diffs...)
	for _, it := range p.Settings {
		dp.Settings = append(dp.Settings, it.String())
	}
	dp.Notes = append(p.downloadNotes(), p.heldStays("such a download keeps every tag's value: %s to change it")...)
	// What the comparison cannot read and finds no bytes of: said before the
	// typed name, and again by the verify.
	unread, err := unreadOf(expected)
	if err != nil {
		return done(err)
	}
	if len(unread) > 0 {
		dp.Notes = append(dp.Notes, "NOT CHECKED: "+strings.Join(unread, ", ")+": naut cannot read it and finds no bytes of it to compare, so the read-back and the verify leave it out")
	}
	locked, err := diff.Protected(expected)
	if err != nil {
		return done(err)
	}
	if len(locked) > 0 {
		dp.Notes = append(dp.Notes, fmt.Sprintf("source-protected: %d. Their code goes back as this plan's upload copied it; the read-back and the verify compare their name, header and parameters only, since nothing but Logix reads the code", len(locked)))
	}
	if !rep.signalOK {
		// The comm path's controller could not be bound to the counters.
		return refuse("the controller's change counters cannot be read for the controller at the comm path (" + rep.signalNote + "), and a download of such a project needs them")
	}
	if err := dp.check(o); err != nil {
		for _, l := range dp.Lines() {
			logf("%s", l)
		}
		return done(err)
	}
	if o.Mode == Download {
		for _, l := range dp.Lines() {
			logf("%s", l)
		}
		if err := dp.confirm(o); err != nil {
			return done(err)
		}
		if err := planFresh(uploaded); err != nil {
			return done(err)
		}
	}
	if err := ctx.Err(); err != nil {
		return done(err)
	}

	// The copy, made now: the imports, the build, the read-back.
	acdRel := rel(rep.Controller + ".ACD")
	acd, err := c.GetFile(ctx, rel("before.ACD"))
	if err != nil {
		return done(err)
	}
	if err := c.PutFile(ctx, acdRel, acd); err != nil {
		return done(err)
	}
	files := make([]string, len(parts))
	for i, pt := range parts {
		files[i] = rel(fmt.Sprintf("%s.%02d.routine.L5X", rep.Controller, i+1))
		if err := c.PutFile(ctx, files[i], pt.doc); err != nil {
			return done(err)
		}
	}
	t0 := time.Now()
	s, err := openWritten(ctx, c, acdRel, hashOf(acd))
	if err != nil {
		return done(err)
	}
	var imported []string
	for i, pt := range parts {
		step := "SDK import (routine " + pt.name + ", overwrite)"
		evs, err := s.PartialImport(ctx, logixd.ProgramPath(pt.program), files[i], logixd.Overwrite, false)
		if err != nil {
			_ = s.Close(context.Background())
			return done(importFailed(step, err, evs))
		}
		if err := checkImport(step, evs); err != nil {
			_ = s.Close(context.Background())
			return done(err)
		}
		imported = append(imported, pt.name)
	}
	if _, err := s.Save(ctx, "", false); err != nil {
		_ = s.Close(context.Background())
		return done(err)
	}
	rep.sends = s.Saved
	res, evs, err := s.Build(ctx, logixd.BuildDefault)
	_ = s.Close(context.Background())
	if err != nil {
		return done(&BuildRefusedError{Imported: imported, Err: withEvents("build", err, evs)})
	}
	rep.Build = time.Duration(res.ElapsedMs) * time.Millisecond
	rep.ImportBuild = time.Since(t0)
	logf("imported %d routine(s) into a copy of the controller's project and built it in %s (build %s)", len(parts), rep.ImportBuild.Round(time.Millisecond), rep.Build)
	builtRel := rel(rep.Controller + ".built.L5X")
	if _, evs, err := c.Convert(ctx, acdRel, builtRel, false); err != nil {
		return done(withEvents("convert (read-back)", err, evs))
	}
	builtRaw, err := c.GetFile(ctx, builtRel)
	if err != nil {
		return done(err)
	}
	keep(rep.Controller+".built.L5X", builtRaw)
	if expected, err = p.withLogixOwn(expected, builtRaw); err != nil {
		return done(err)
	}
	notes, err := projectReadBack(expected, builtRaw, p)
	if err != nil {
		var rb *ReadBackError
		if o.Mode == BuildOnly && errors.As(err, &rb) {
			dp.Refused = err.Error()
			logf("%s", err)
			return done(nil)
		}
		return done(err)
	}
	for _, n := range notes {
		logf("%s", n)
	}
	logf("read back: the built project is the controller's, but for the plan")
	if o.Mode == BuildOnly {
		return done(nil)
	}
	built, err := l5x.Parse(builtRaw)
	if err != nil {
		return done(err)
	}

	// The download, and the verify against the plan's document.
	var after []byte
	var protected, resized []string // what the verify compared, but not by code, and its warning
	watched := func(ctx context.Context, name string) (*l5x.File, []byte, error) {
		f, r, err := upload(ctx, name)
		after = r
		return f, r, err
	}
	checks := &fbdDownload{checks: p.want}
	extra := func(af *l5x.File) []string {
		v, err := differsFrom(expected, after)
		if err != nil {
			return []string{"the controller's upload after the download does not compare: " + err.Error()}
		}
		protected, resized = v.protected, v.otherLength()
		out := append([]string{}, v.diffs...)
		for _, it := range v.text {
			if !p.sends(it.Name) {
				out = append(out, it.String())
			}
		}
		return append(out, checks.verifySettings(af)...)
	}
	last := func(ctx context.Context) error {
		if err := planFresh(uploaded); err != nil {
			return err
		}
		return sameController(ctx, c, t.CommPath, rep.who)
	}
	rep, err = downloadBuilt(ctx, o, rep, rel, acdRel, true, l5x.LogicOf(built), extra, watched, logf, done, last)
	if err != nil {
		var ou *OutcomeUnknownError
		if errors.As(err, &ou) {
			ou.Check = "the controller may hold the download in full, in part, or what it held: `naut logix deploy --download` without --yes uploads it, plans again and sends nothing; nothing to send means it holds this project"
		}
		return rep, err
	}
	if rep.Verified && len(unread) > 0 {
		rep.Warnings = append(rep.Warnings, "verified, but NOT CHECKED: "+strings.Join(unread, ", ")+" (naut cannot read it and finds no bytes of it to compare)")
	}
	if rep.Verified && len(protected) > 0 {
		logf("of it %s; the code is the copy this plan's upload made", notByCode(protected))
		rep.Warnings = append(rep.Warnings, resized...)
	}
	if rep.Verified && e.Settled != nil {
		if err := e.Settled(p, after); err != nil {
			rep.Warnings = append(rep.Warnings, fmt.Sprintf("the download is verified, but %s was not updated (%v): until it is, what was sent may read as changed on the controller", BaseName, err))
		}
	}
	return rep, nil
}

// planFresh refuses a plan whose upload is older than planMaxAge: every value
// goes back to that upload's.
func planFresh(uploaded time.Time) error {
	if age := downloadClock().Sub(uploaded); age > planMaxAge {
		return &ProjectDownloadRefusedError{Reasons: []string{fmt.Sprintf("the controller was uploaded %s ago, and a download puts every value back to that upload's: plan again (a plan may be %s old)", age.Round(time.Second), planMaxAge)}}
	}
	return nil
}

var (
	editMarkRe = regexp.MustCompile(`\bOnlineEditType="[^"]*"|<Rung\b[^>]*\bType="[^N"][^"]*"`)
	forceRe    = regexp.MustCompile(`<ForceData\b`)
	safetyRe   = regexp.MustCompile(`\bClass="Safety"|\bSafetySignature\w*="[^"]+"|\bSafetyLocked="true"`)
)

var scheduledRe = regexp.MustCompile(`^scheduled programs, in order: upload \[(.*?)\], project \[(.*?)\]$`)

// protectedIn splits a differing task's details: the source-protected
// programs the upload's task schedules and the project's does not (by name,
// any case), and the details that remain to be said as any difference is.
func protectedIn(uf *l5x.File, it OntoItem) (hid, rest []string) {
	name, ok := strings.CutPrefix(strings.ToLower(it.Name), "task ")
	if !ok || uf == nil || uf.Controller == nil || len(uf.Controller.EncodedPrograms) == 0 {
		return nil, it.Details
	}
	var up []string
	for _, t := range uf.Controller.Tasks {
		if strings.EqualFold(t.Name, name) {
			up = t.Programs
		}
	}
	for _, d := range it.Details {
		m := scheduledRe.FindStringSubmatch(d)
		if m == nil {
			rest = append(rest, d)
			continue
		}
		proj := strings.Fields(m[2])
		var left []string
		for _, u := range up {
			if !containsFold(proj, u) && isEncodedProgram(uf, u) {
				hid = append(hid, u)
			} else {
				left = append(left, u)
			}
		}
		if len(left) != len(proj) || !sameOrder(left, proj) {
			rest = append(rest, fmt.Sprintf("scheduled programs, in order: upload %v, project %v", left, proj))
		}
	}
	return hid, rest
}

func containsFold(list []string, s string) bool {
	for _, x := range list {
		if strings.EqualFold(x, s) {
			return true
		}
	}
	return false
}

func isEncodedProgram(uf *l5x.File, name string) bool {
	for _, e := range uf.Controller.EncodedPrograms {
		if strings.EqualFold(e.Name, name) {
			return true
		}
	}
	return false
}

func sameOrder(a, b []string) bool {
	for i := range a {
		if !strings.EqualFold(a[i], b[i]) {
			return false
		}
	}
	return true
}

// downloadRefusals is what refuses a recorded project's download beyond what
// the plan refuses for a write: a difference it keeps by name, and what a
// download cannot be sure to leave as it is.
func downloadRefusals(p *OntoPlan, uf *l5x.File, raw []byte) []string {
	out := append([]string{}, p.Refusals...)
	for _, it := range p.Differing {
		hid, rest := protectedIn(uf, it)
		if len(hid) > 0 {
			out = append(out, fmt.Sprintf("%s differs from the project because of the source-protected program %s, which naut cannot carry: a download would take it out of the task. Leave the task as it is for that program: edit online, or download from Studio", it.Name, strings.Join(hid, ", ")))
			if len(rest) == 0 {
				continue
			}
			it.Details = rest
		}
		out = append(out, fmt.Sprintf("%s differs from the project as it did at the import (%s): a download replaces it, so make the two the same, here or in Studio", it.Name, strings.Join(it.Details, "; ")))
	}
	edited, err := editedRoutines(uf, raw)
	if err != nil {
		return append(out, "the controller's export: "+err.Error())
	}
	for _, r := range edited {
		out = append(out, fmt.Sprintf("routine %s has pending or test edits on the controller: accept or cancel them in Studio first", r))
	}
	if forceRe.Match(raw) {
		out = append(out, "the controller's upload holds forced values: remove the forces in Studio first; a download of such a project does not carry them")
	}
	if safetyRe.Match(raw) {
		out = append(out, "the controller is a safety controller: what a download does to its safety signature is not known, so naut does not download one")
	}
	return out
}

// sends says the plan sends the item a comparison names ("routine P/R").
func (p *OntoPlan) sends(item string) bool {
	name, ok := strings.CutPrefix(item, "routine ")
	if !ok {
		return false
	}
	for _, list := range [][]OntoItem{p.Replace, p.Add} {
		for _, it := range list {
			if strings.EqualFold(it.Name, name) {
				return true
			}
		}
	}
	return false
}

// downloadNotes are the plan's lines a download adds: what stays only on the
// controller, and what is not checked.
func (p *OntoPlan) downloadNotes() []string {
	var routines, tags, defs, other, protected []string
	for _, it := range p.Kept {
		kind, name, _ := strings.Cut(it.Name, " ")
		switch kind {
		case "routine":
			if slices.ContainsFunc(it.Details, func(d string) bool { return strings.Contains(d, "source-protected") }) {
				protected = append(protected, name)
				continue
			}
			routines = append(routines, name)
		case "tag":
			tags = append(tags, name)
		case "aoi", "udt":
			defs = append(defs, name)
		default:
			other = append(other, it.Name)
		}
	}
	var out []string
	if n := len(routines) + len(tags) + len(defs); n > 0 {
		line := fmt.Sprintf("only on the controller, and it stays: %d routine(s), %d tag(s), %d definition(s)", len(routines), len(tags), len(defs))
		if n <= 20 {
			line += ": " + strings.Join(append(append(routines, tags...), defs...), ", ")
		} else {
			line += " (naut logix diff names them)"
		}
		out = append(out, line)
	}
	if len(protected) > 0 {
		out = append(out, "source-protected routine(s) "+strings.Join(protected, ", ")+": naut cannot read them, so the download does not send them, and they stay as the controller has them (a tag they name may be one the project calls unused)")
	}
	out = append(out, p.carriers...)
	if n := len(p.along); n > 0 {
		slices.Sort(p.along)
		line := fmt.Sprintf("%d alias tag(s) go along and stay as the controller has them", n)
		if n <= 20 {
			line += ": " + strings.Join(p.along, ", ")
		}
		out = append(out, line)
	}
	for _, it := range p.NotSent {
		out = append(out, "NOT sent, the controller's stays: "+it.String())
	}
	if len(other) > 0 {
		out = append(out, "kept as the controller has it, not compared: "+strings.Join(other, ", "))
	}
	out = append(out,
		"tags whose values moved since the import: not listed (logix-base.json holds no values)",
		"NOT CHECKED: whether forces are enabled on the controller (its upload names no forced value), and its fault log")
	return out
}

// downloadToken is what the plan's token covers of the project: each
// partial's routine and the names of its context tags (never their values),
// the plan's lists, and each setting sent with the controller's value of it.
func (p *OntoPlan) downloadToken(parts []projectPartial) string {
	h := sha256.New()
	for _, pt := range parts {
		fmt.Fprintf(h, "routine %s\x00%s\x00", pt.name, pt.body)
		spans, _ := tagSpans(pt.doc)
		for _, s := range spans {
			fmt.Fprintf(h, "ctx %s\x00", s.key)
		}
	}
	for _, k := range sortedNames(p.tags) {
		fmt.Fprintf(h, "new %s\x00%s\x00", k, p.tags[k])
	}
	for _, list := range [][]OntoItem{p.Replace, p.Add, p.Tags, p.Settings, p.NotSent, p.Kept} {
		for _, it := range list {
			fmt.Fprintf(h, "item %s\x00", it.String())
		}
		h.Write([]byte{1})
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}

// downloadPartials writes one routine partial for each routine the plan
// sends, the generated main routine of each program last. Each carries the
// routine the plan compared, and as context every tag it names as expected
// (the plan's document) holds it: the upload's own element, whole, or the
// plan's for a new tag or a changed setting (withData); the aliases among
// them as aliasMap.context says. why are refusals.
func (p *OntoPlan) downloadPartials(uf *l5x.File, expected []byte) ([]projectPartial, []string, error) {
	ef, err := l5x.Parse(expected)
	if err != nil {
		return nil, nil, fmt.Errorf("the plan's document: %w", err)
	}
	types := map[string]string{} // folded user type → its name
	for _, dt := range ef.Controller.DataTypes {
		types[strings.ToLower(dt.Name)] = dt.Name
	}
	aois := map[string]bool{}
	for _, a := range ef.Controller.AOIs {
		aois[strings.ToLower(a.Name)] = true
	}
	for _, a := range ef.Controller.EncodedAOIs {
		aois[strings.ToLower(a.Name)] = true
	}
	ctl := map[string]*l5x.Tag{}
	for _, tg := range ef.Controller.Tags {
		ctl[strings.ToLower(tg.Name)] = tg
	}
	progs := map[string]*l5x.Program{}
	for _, pg := range ef.Controller.Programs {
		progs[strings.ToLower(pg.Name)] = pg
	}
	spans, err := tagSpans(expected)
	if err != nil {
		return nil, nil, err
	}
	span := map[string]tagSpan{}
	for _, s := range spans {
		span[s.key] = s
	}
	aliases, err := newAliasMap(ef, expected, span, p.tags, aois)
	if err != nil {
		return nil, nil, err
	}
	// What a routine names, seen from its program: the program's own tag
	// first, else the controller's; and a new tag one of them is an alias for.
	keysOf := func(pg *l5x.Program, body []byte) (keys []string) {
		own := map[string]bool{}
		for _, tg := range pg.Tags {
			own[strings.ToLower(tg.Name)] = true
		}
		for _, w := range sortedNames(names(body)) {
			if own[w] {
				keys = append(keys, tagKey(pg.Name, w))
			} else if _, ok := ctl[w]; ok {
				keys = append(keys, tagKey("", w))
			}
		}
		return aliases.withNewTargets(keys)
	}
	type job struct {
		name string // "Program/Routine"
		pg   *l5x.Program
		body []byte
	}
	var jobs []job
	named := map[string]bool{} // tag keys some partial carries
	carry := func(j job) {
		for _, k := range keysOf(j.pg, j.body) {
			named[k] = true
		}
		jobs = append(jobs, j)
	}
	for _, list := range [][]OntoItem{p.Replace, p.Add} {
		for _, it := range list {
			prog, rout, _ := strings.Cut(it.Name, "/")
			pg := progs[strings.ToLower(prog)]
			body := p.bodies[strings.ToLower(it.Name)]
			if pg == nil || body == nil {
				return nil, nil, fmt.Errorf("routine %s: not in the plan's document", it.Name)
			}
			carry(job{pg.Name + "/" + rout, pg, body})
		}
	}
	// A setting changed on a tag no routine sent names goes with a routine
	// that names it, sent again as the controller has it.
	var why []string
	if unnamed := func() (n int) {
		for k := range p.patches {
			if !named[k] {
				n++
			}
		}
		return n
	}(); unnamed > 0 {
		l, err := layoutOf(expected)
		if err != nil {
			return nil, nil, err
		}
		for _, k := range sortedNames(p.patches) {
			if named[k] {
				continue
			}
			found := false
			for _, pg := range ef.Controller.Programs {
				for _, r := range pg.Routines {
					at, ok := l.routines[strings.ToLower(pg.Name+"/"+r.Name)]
					if !ok || found {
						continue
					}
					body := expected[at.start:at.end]
					if slices.Contains(keysOf(pg, body), k) {
						found = true
						carry(job{pg.Name + "/" + r.Name, pg, body})
						p.carriers = append(p.carriers, fmt.Sprintf("routine %s/%s goes again as the controller has it, to carry the setting of %s", pg.Name, r.Name, span[k].label))
					}
				}
			}
			if !found {
				why = append(why, fmt.Sprintf("tag %s: its setting changes, and no routine names it to carry it", span[k].label))
			}
		}
	}
	// The main routine of its program last: it calls the others.
	main := map[string]bool{}
	for _, pg := range uf.Controller.Programs {
		main[strings.ToLower(pg.Name+"/"+pg.MainRoutineName)] = pg.MainRoutineName != ""
	}
	sort.SliceStable(jobs, func(i, j int) bool {
		return !main[strings.ToLower(jobs[i].name)] && main[strings.ToLower(jobs[j].name)]
	})
	d := &fbdDownload{sent: map[string]bool{}}
	var out []projectPartial
	for _, j := range jobs {
		keys, refused := aliases.context(j.name, j.pg.Name, keysOf(j.pg, j.body))
		if len(refused) > 0 {
			why = append(why, refused...)
			continue
		}
		var ctlKeys, progKeys []string
		for _, k := range keys {
			if strings.HasPrefix(k, "/") {
				ctlKeys = append(ctlKeys, k)
			} else {
				progKeys = append(progKeys, k)
			}
			if aliases.is(k) && !aliases.added[k] && !slices.Contains(p.along, span[k].label) {
				p.along = append(p.along, span[k].label)
			}
		}
		doc, err := routinePartial(ef, j.pg.Name, j.body, ctlKeys, progKeys, expected, span, types, aois)
		if err != nil {
			return nil, nil, fmt.Errorf("routine %s: %w", j.name, err)
		}
		doc, w, err := d.withData(doc, ef, expected, nil)
		if err != nil {
			return nil, nil, fmt.Errorf("routine %s: %w", j.name, err)
		}
		why = append(why, w...)
		out = append(out, projectPartial{name: j.name, program: j.pg.Name, body: j.body, doc: doc})
	}
	for _, it := range p.Tags {
		scope, tag, ok := strings.Cut(it.Name, ".")
		if !ok {
			scope, tag = "", it.Name
		}
		if !named[tagKey(scope, tag)] {
			why = append(why, fmt.Sprintf("new tag %s: no routine this download sends names it, and a download does not add a tag nothing uses", it.Name))
		}
	}
	return out, why, nil
}

// routinePartial is a Routine-target partial of one routine of program: its
// element as the plan wrote it, and as context the tags keyed in ctlKeys and
// progKeys, in their order (an alias behind its target: aliasMap.context).
// Each tag stands as its bare element, for withData to fill. Each type a tag
// names is listed as a stub, as Studio's own partial lists it; no definition
// goes.
func routinePartial(ef *l5x.File, program string, body []byte, ctlKeys, progKeys []string, expected []byte, span map[string]tagSpan, types map[string]string, aois map[string]bool) ([]byte, error) {
	open, _, err := openTag(body)
	if err != nil {
		return nil, err
	}
	rname, rtype := attrOf(open, "Name"), attrOf(open, "Type")
	tagEls := func(keys []string) ([]byte, map[string]bool, error) {
		var b bytes.Buffer
		used := map[string]bool{}
		for _, k := range keys {
			s, ok := span[k]
			if !ok {
				return nil, nil, fmt.Errorf("tag %s is not in the plan's document", k)
			}
			el := expected[s.start:s.end]
			st, _, err := openTag(el)
			if err != nil {
				return nil, nil, err
			}
			if dt := strings.ToLower(attrOf(st, "DataType")); dt != "" {
				used[dt] = true
			}
			b.WriteString(`<Tag Name="`)
			_ = xml.EscapeText(&b, []byte(attrOf(st, "Name")))
			b.WriteString(`"/>`)
			b.WriteByte('\n')
		}
		return b.Bytes(), used, nil
	}
	ctlTags, used1, err := tagEls(ctlKeys)
	if err != nil {
		return nil, err
	}
	progTags, used2, err := tagEls(progKeys)
	if err != nil {
		return nil, err
	}
	for k := range used2 {
		used1[k] = true
	}
	var b bytes.Buffer
	w := func(s string, a ...any) { fmt.Fprintf(&b, s, a...); b.WriteByte('\n') }
	esc := func(s string) string {
		var e bytes.Buffer
		_ = xml.EscapeText(&e, []byte(s))
		return e.String()
	}
	w(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)
	w(`<RSLogix5000Content SchemaRevision="1.0" SoftwareRevision="%s" TargetName="%s" TargetType="Routine" TargetSubType="%s" ContainsContext="true" ExportOptions="References NoRawData L5KData DecoratedData Context ProductDefinedTypes IOTags Dependencies ForceProtectedEncoding AllProjDocTrans">`,
		esc(ef.SoftwareRevision), esc(rname), esc(rtype))
	w(`<Controller Use="Context" Name="%s">`, esc(ef.Controller.Name))
	w(`<DataTypes Use="Context">`)
	for _, k := range sortedNames(used1) {
		switch {
		case aois[k]:
		case types[k] != "":
			w(`<DataType Name="%s" Family="NoFamily" Class="User"/>`, esc(types[k]))
		case k == "string":
			w(`<DataType Name="STRING" Family="StringFamily" Class="ProductDefined"/>`)
		default:
			w(`<DataType Name="%s" Family="NoFamily" Class="ProductDefined"/>`, esc(strings.ToUpper(k)))
		}
	}
	w(`</DataTypes>`)
	if len(ctlTags) > 0 {
		w(`<Tags Use="Context">`)
		b.Write(ctlTags)
		w(`</Tags>`)
	}
	w(`<Programs Use="Context">`)
	w(`<Program Use="Context" Name="%s">`, esc(program))
	if len(progTags) > 0 {
		w(`<Tags Use="Context">`)
		b.Write(progTags)
		w(`</Tags>`)
	}
	w(`<Routines Use="Context">`)
	b.Write(bytes.Replace(body, []byte("<Routine"), []byte(`<Routine Use="Target"`), 1))
	b.WriteByte('\n')
	w(`</Routines>`)
	w(`</Program>`)
	w(`</Programs>`)
	w(`</Controller>`)
	w(`</RSLogix5000Content>`)
	return b.Bytes(), nil
}

// withLogixOwn is the plan's document with what Logix itself gives a new tag
// when it imports one, as the built copy has it: OpcUaAccess="None", and an
// alias's DataExchangeId (measured on an emulated 5580, 38.11, 2026-12-20).
// The plan states neither, and the controller is to hold them from then on.
// Any other value, and any other attribute, stays a difference.
func (p *OntoPlan) withLogixOwn(expected, built []byte) ([]byte, error) {
	if len(p.tags) == 0 {
		return expected, nil
	}
	es, err := tagSpans(expected)
	if err != nil {
		return nil, err
	}
	bs, err := tagSpans(built)
	if err != nil {
		return nil, fmt.Errorf("the built project's export: %w", err)
	}
	made := map[string]xml.StartElement{}
	for _, s := range bs {
		if _, isNew := p.tags[s.key]; isNew {
			if made[s.key], _, err = openTag(built[s.start:s.end]); err != nil {
				return nil, err
			}
		}
	}
	elems := map[string][]byte{}
	for _, s := range es {
		got, ok := made[s.key]
		if !ok {
			continue
		}
		el := expected[s.start:s.end]
		want, rest, err := openTag(el)
		if err != nil {
			return nil, err
		}
		var own []byte
		if attrOf(want, "OpcUaAccess") == "" && attrOf(got, "OpcUaAccess") == "None" {
			own = append(own, ` OpcUaAccess="None"`...)
		}
		if id := attrOf(got, "DataExchangeId"); id != "" && attrOf(want, "DataExchangeId") == "" && attrOf(want, "TagType") == "Alias" {
			own = append(append(append(own, ` DataExchangeId="`...), id...), '"')
		}
		elems[s.key] = slices.Concat(el[:len(el)-len(rest)], own, rest)
	}
	return spliceTags(expected, es, elems), nil
}

// projectReadBack compares the built copy with the plan's document: every
// item (logic, definitions with their content, modules, tasks, programs,
// descriptions), and every tag's attributes and data. nil when they agree;
// notes are what is said and does not refuse.
func projectReadBack(expected, built []byte, p *OntoPlan) (notes []string, err error) {
	v, err := differsFrom(expected, built)
	if err != nil {
		return nil, err
	}
	diffs := append([]string{}, v.diffs...)
	for _, it := range v.text {
		if p.sends(it.Name) {
			notes = append(notes, "read back with its text spelled otherwise: "+it.String())
			continue
		}
		diffs = append(diffs, it.String())
	}
	for _, it := range v.alarms {
		diffs = append(diffs, "alarm state "+it.String())
	}
	if len(v.unread) > 0 {
		notes = append(notes, "not compared, because naut cannot read it: "+strings.Join(v.unread, ", "))
	}
	if s := notByCode(v.protected); s != "" {
		notes = append(notes, "read back "+s)
	}
	for _, s := range v.otherLength() {
		notes = append(notes, "WARNING: read back "+s)
	}
	ef, err := l5x.Parse(expected)
	if err != nil {
		return nil, err
	}
	bf, err := l5x.Parse(built)
	if err != nil {
		return nil, fmt.Errorf("the built project's export does not parse: %w", err)
	}
	et, bt := map[string]*l5x.Tag{}, map[string]*l5x.Tag{}
	for _, t := range scopedTags(ef) {
		et[t.key] = t.tag
	}
	for _, t := range scopedTags(bf) {
		bt[t.key] = t.tag
	}
	ep, err := l5kOf(expected)
	if err != nil {
		return nil, err
	}
	bp, err := l5kOf(built)
	if err != nil {
		return nil, err
	}
	es, err := tagShells(expected)
	if err != nil {
		return nil, err
	}
	bs, err := tagShells(built)
	if err != nil {
		return nil, err
	}
	types := newTypeRes(ef, bf)
	for _, k := range sortedKeys(et, bt) {
		e, b := et[k], bt[k]
		switch {
		case b == nil:
			diffs = append(diffs, "tag "+tagName(e)+": gone")
			continue
		case e == nil:
			diffs = append(diffs, "tag "+tagName(b)+": new, not in the plan")
			continue
		}
		diffs = append(diffs, shellDiff(tagName(e), es[k], bs[k])...)
		if _, isNew := p.tags[k]; isNew {
			// A new tag starts at the plan's data, every member it states.
			if e.Value != nil && !valueCovers(e.Value, b.Value, b.DataType, types) {
				diffs = append(diffs, fmt.Sprintf("new tag %s: does not read back as the plan states it (%s)", tagName(b), coverDiff(e.Value, b.Value, b.DataType, types)))
			}
			continue
		}
		if !sameValueT(e.Value, b.Value, e.DataType, types) {
			diffs = append(diffs, fmt.Sprintf("tag %s: its data changed (%s)", tagName(e), valueDiff(e.Value, b.Value)))
		} else if !sameWords(ep[k], bp[k]) {
			diffs = append(diffs, fmt.Sprintf("tag %s: its packed data changed (%s → %s)", tagName(e), ep[k], bp[k]))
		}
	}
	if len(diffs) > 0 {
		return notes, &ReadBackError{Diffs: diffs}
	}
	return notes, nil
}

// SettleDownload records a verified download in a base: after is the
// controller's upload once it held the download. Each routine sent is what
// the two hold now, each setting sent is the controller's value, and each
// new tag is one the controller had. Nothing else changes.
func (p *OntoPlan) SettleDownload(b *Base, after []byte) error {
	sums, err := diff.Fingerprints(after)
	if err != nil {
		return err
	}
	var missing []string
	for _, list := range [][]OntoItem{p.Replace, p.Add} {
		for _, it := range list {
			k := strings.ToLower(it.Name)
			if sums[k].Sum == "" {
				missing = append(missing, it.Name)
			}
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("the controller's routine(s) %s have no fingerprint in its upload", strings.Join(missing, ", "))
	}
	p.TakeLoaded(b)
	if b.Settings == nil {
		b.Settings = map[string]string{}
	}
	for _, list := range [][]OntoItem{p.Replace, p.Add} {
		for _, it := range list {
			k := strings.ToLower(it.Name)
			b.SetRoutine(it.Name, BaseRoutine{Controller: sums[k].Sum, Project: p.ours[k]})
		}
	}
	for _, s := range p.sent {
		if key, _, ok := find(b.SentSettings, s[0]); ok {
			delete(b.SentSettings, key)
		}
		if key, _, ok := b.setting(s[0]); ok {
			delete(b.Settings, key)
		}
		b.Settings[s[0]] = s[1]
	}
	for _, it := range p.Tags {
		b.SentTags = dropName(b.SentTags, it.Name)
		if b.Had != nil && !hasName(b.Had.Tags, it.Name) {
			b.Had.Tags = append(b.Had.Tags, it.Name)
		}
	}
	return nil
}
