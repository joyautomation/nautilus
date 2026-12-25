package deploy

import (
	"context"
	"errors"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/logixd"
	"github.com/joyautomation/nautilus/logix/writer"
)

// An FBD routine's online edit (Logix part 3).
//
// An FBD program goes to the controller one routine at a time, as an
// online edit: an online Routine-target import with FinalizeEdits, as an
// ST routine does. Its download and build are built on the controller's
// own project instead (fbddownload.go).
//
// The edit is planned against the controller's upload before anything is
// sent (planFBD), and refused, with nothing imported, when:
//
//   - the program is an import that did not carry every sheet: the
//     uncarried sheets are comments in the file, so the edit would delete
//     them from the controller (IncompleteImportError);
//   - a name the import promoted (<Program>_<Tag>) does not go back to one
//     tag on the controller (writer.PromotedNameError);
//   - the writer cannot give Studio's drawing back (@logix-merged and the
//     other FBD rules: DiagError);
//   - the partial would carry any tag's data (OnlineDataError): Studio
//     creates a missing context tag WITH the file's data, and ignores the
//     data of a tag it has;
//   - the routine names a tag the controller does not have, at that scope
//     and in that shape: an online edit never creates or retypes a tag,
//     including the backing tag of a block the edit adds
//     (NeedsDownloadError);
//   - a stored setting the source states (a block's initializer, PT :=
//     T#2S) differs from the controller's: an online edit never changes a
//     value (NeedsDownloadError, naming both ways out);
//   - the controller has no such FBD routine (NeedsDownloadError).
//
// After the import, the routine is read back from the controller and
// compared sheet by sheet (l5x LogicOf's FBD logic).

// IncompleteImportError refuses an online edit of a program the import
// did not carry whole.
type IncompleteImportError struct{}

func (e *IncompleteImportError) Error() string {
	return "this program is an import that did not carry every sheet (its header says NOT deployable): an online edit would delete the sheets it kept as comments from the controller; rewrite them in nautilus first"
}

// incompleteMarker is the header `naut logix import` writes into a
// routine it did not carry whole (logix/importer).
const incompleteMarker = "is NOT deployable until"

// fbdEdit is an FBD online edit planned against the controller.
type fbdEdit struct {
	partial          []byte
	program, routine string // as the controller names them
	want             *l5x.RoutineLogic
	diffs            []string // the routine's logic differences, controller first
	sheets           int
	// warnings are said before the edit is sent (staleTimers).
	warnings []string
}

// planFBD writes the routine's online edit and checks it against the
// controller's upload. It returns the plan, or the refusal; a refusal
// that a download would clear is a NeedsDownloadError.
func planFBD(src string, wopts writer.Options, upload *l5x.File) (*fbdEdit, error) {
	if upload != nil && upload.Controller != nil {
		wopts.Upload = writer.UploadTagsOf(upload)
	}
	e, settings, err := planFBDRoutine(src, wopts, upload, nil)
	if err != nil {
		return nil, err
	}
	// Stored settings the source states.
	if vd := codeValueDiffs(settings, upload); len(vd) > 0 {
		return nil, &NeedsDownloadError{FBD: true, Values: vd}
	}
	return e, nil
}

// planFBDRoutine is planFBD without the stored settings, which it returns
// for the caller to judge.
func planFBDRoutine(src string, wopts writer.Options, upload *l5x.File, made map[string][]byte) (*fbdEdit, []writer.CodeValue, error) {
	if strings.Contains(src, incompleteMarker) {
		return nil, nil, &IncompleteImportError{}
	}
	if upload == nil || upload.Controller == nil {
		return nil, nil, &NeedsDownloadError{FBD: true, RoutineMissing: true}
	}
	partial, err := onlinePartial("fbd", src, wopts)
	if err != nil {
		return nil, nil, err
	}
	if err := checkOnlineData(partial); err != nil {
		return nil, nil, err
	}
	if partial, err = spliceMade(partial, made); err != nil {
		return nil, nil, err
	}
	_, settings, diags, err := writer.WriteFBDOnline(src, wopts)
	if err != nil {
		return nil, nil, err
	}
	if len(diags) > 0 {
		return nil, nil, &DiagError{Diags: diags}
	}
	gen, err := l5x.Parse(partial)
	if err != nil {
		return nil, nil, fmt.Errorf("generated FBD partial does not parse: %w", err)
	}
	if len(gen.Controller.Programs) != 1 || len(gen.Controller.Programs[0].Routines) != 1 {
		return nil, nil, errors.New("generated FBD partial is not one routine")
	}
	genR := gen.Controller.Programs[0].Routines[0]
	if body, err := l5x.ParseFBD(genR); err == nil {
		n := 0
		for _, sh := range body.Sheets {
			n += len(sh.Elements)
		}
		if n == 0 {
			// As an empty rung import would: it replaces every sheet the
			// controller runs with nothing.
			return nil, nil, &FBDRefusedError{Reasons: []string{"the program draws nothing, and an online edit of it would replace every sheet the controller runs with an empty one"}}
		}
	}
	want := l5x.LogicOf(gen)
	have := l5x.LogicOf(upload)
	e := &fbdEdit{partial: partial}
	prog, rout := gen.Controller.Programs[0].Name, gen.Controller.Programs[0].Routines[0].Name
	wantR := want.Routines[prog+"/"+rout]
	wantR.Type = "FBD"
	e.want = wantR

	// Never a tag the controller does not have, in that shape.
	if tagDiffs := contextDiffs(want, have, true, made); len(tagDiffs) > 0 {
		return nil, nil, &NeedsDownloadError{FBD: true, Diffs: tagDiffs}
	}
	// The routine the controller runs.
	var running *l5x.RoutineLogic
	for k, r := range have.Routines {
		p, n, _ := strings.Cut(k, "/")
		if strings.EqualFold(p, prog) && strings.EqualFold(n, rout) {
			running, e.program, e.routine = r, p, n
		}
	}
	if running == nil {
		return nil, nil, &NeedsDownloadError{FBD: true, RoutineMissing: true}
	}
	if running.Type != "FBD" {
		return nil, nil, fmt.Errorf("%s/%s is a %s routine on the controller, not FBD: an online edit cannot change a routine's language", e.program, e.routine, running.Type)
	}

	// A controller tag the program also has as its own: Logix binds the
	// routine to the program's, and a verify by name would pass.
	refused := shadowedTags(upload, prog, rout, want)
	refused = append(refused, sharedBackingTags(upload, prog, rout, genR)...)
	if len(refused) > 0 {
		return nil, nil, &FBDRefusedError{Reasons: refused}
	}

	e.diffs = routineDiff(e.program+"/"+e.routine, running, wantR)
	e.warnings = staleTimers(upload, e.program, e.routine, gen.Controller.Programs[0].Routines[0])
	if body, err := l5x.ParseFBD(gen.Controller.Programs[0].Routines[0]); err == nil {
		e.sheets = len(body.Sheets)
	}
	return e, settings, nil
}

// contextDiffs is what stands between an online edit and the controller's
// tags: each tag the partial names that the controller lacks, or has in
// another shape. An online edit retypes nothing, and makes only the new tags
// its plan makes (made, by tagKey).
func contextDiffs(want, have *l5x.Logic, fbd bool, made map[string][]byte) []string {
	haveTags := map[string]string{}
	for k, v := range have.Tags {
		haveTags[strings.ToLower(k)] = v
	}
	var out []string
	for _, k := range sortedNames(want.Tags) {
		shape := want.Tags[k]
		scope, name, _ := strings.Cut(k, "/")
		label := name
		if scope != "" {
			label = scope + "." + name
		}
		got, ok := haveTags[strings.ToLower(k)]
		switch {
		case !ok && made[strings.ToLower(k)] != nil:
		case !ok:
			out = append(out, fmt.Sprintf("tag %s (%s): not on the controller, and this online edit does not make it", label, shape))
		case fbd && strings.HasPrefix(got, "alias of "):
			out = append(out, fmt.Sprintf("tag %s is an alias (%s) on the controller; an FBD online edit names only base tags", label, got))
		case !strings.EqualFold(got, shape):
			out = append(out, fmt.Sprintf("tag %s: %s on the controller, %s in the program", label, got, shape))
		}
	}
	return out
}

// shadowedTags refuses each controller tag the routine names that its
// program has as its own too: Logix binds the routine to the program's, and
// a verify by name would pass.
func shadowedTags(upload *l5x.File, prog, rout string, want *l5x.Logic) []string {
	var out []string
	_, progTags := routineOf(upload, prog, rout)
	for _, k := range sortedNames(want.Tags) {
		if scope, name, _ := strings.Cut(k, "/"); scope == "" && hasTag(progTags, name) {
			out = append(out, fmt.Sprintf("the program names controller tag %s, but program %s has a tag %s of its own, which Logix would bind the routine to instead: rename one of them", name, prog, name))
		}
	}
	return out
}

// routineDiff compares one routine's logic, controller first.
func routineDiff(name string, have, want *l5x.RoutineLogic) []string {
	return l5x.LogicDiff(
		&l5x.Logic{Tags: map[string]string{}, Routines: map[string]*l5x.RoutineLogic{name: have}},
		&l5x.Logic{Tags: map[string]string{}, Routines: map[string]*l5x.RoutineLogic{name: want}},
	)
}

// staleTimers warns of each timer block the edit draws that the routine
// on the controller does not, whose tag was timing when it was last
// scanned (TT=1): a timer wired back in adds the time since then to ACC
// on its first scan, so it may be done at once and fire what it drives.
// Measured on Echo, 2026-12-06: a TONR left with TT=1 and ACC 17400 ms
// came back with ACC about four days and DN set.
func staleTimers(upload *l5x.File, prog, rout string, edited *l5x.Routine) []string {
	running, progTags := routineOf(upload, prog, rout)
	before, after := fbdBlocks(running), fbdBlocks(edited)
	ops := make([]string, 0, len(after))
	for op := range after {
		if _, drawn := before[op]; !drawn {
			ops = append(ops, op)
		}
	}
	sort.Strings(ops)
	var out []string
	for _, op := range ops {
		// A program tag hides a controller tag of the same name.
		var tag *l5x.Tag
		for _, tags := range [][]*l5x.Tag{upload.Controller.Tags, progTags} {
			for _, t := range tags {
				if strings.EqualFold(t.Name, op) {
					tag = t
				}
			}
		}
		// Only the timers (FBD_TIMER) carry TT.
		if tag == nil {
			continue
		}
		if tt, _ := memberValue(tag.Value, "TT"); tt != "1" {
			continue
		}
		acc, _ := memberValue(tag.Value, "ACC")
		out = append(out, fmt.Sprintf("%s (%s) had TT=1 and ACC=%s ms when the controller was read, from when it last ran: wired back in, it adds the time since then on its first scan and may be done at once, firing what it drives", tag.Name, after[op].typ, acc))
	}
	return out
}

// settingDiff is a SettingKind code value against the controller's tag,
// "" when they agree.
func settingDiff(label string, v writer.CodeValue, t *l5x.Tag, r *typeRes) string {
	got, ok := memberValue(t.Value, v.Member)
	if !ok {
		return fmt.Sprintf("%s.%s: the controller's export carries no value; the project's is %s, and an online edit cannot set it.", label, v.Member, v.Value)
	}
	if sameSettingT(got, v.Value, strings.EqualFold(r.member(t.DataType, v.Member), "LREAL")) {
		return ""
	}
	if strings.Contains(v.Value, ".") && !strings.ContainsAny(got, ".eE") {
		// A REAL the export spelled as a whole number: say it as a
		// REAL, which is what the source must write (5 into a REAL pin
		// is refused).
		if _, err := strconv.ParseInt(got, 10, 64); err == nil {
			got += ".0"
		}
	}
	lit := got
	if v.Time {
		if ms, err := strconv.ParseInt(got, 10, 64); err == nil {
			lit = iecTime(ms)
		}
	}
	where := "in the source's initializer"
	if v.Call {
		where = "on the call in the source"
	}
	return fmt.Sprintf("%s.%s: %s on the controller, %s in the project. To keep the controller's value, put %s := %s %s.",
		label, v.Member, got, v.Value, v.Pin, lit, where)
}

// memberValue is a structure member's value in the Decorated spelling.
func memberValue(v any, member string) (string, bool) {
	m, ok := v.(map[string]any)
	if !ok {
		return "", false
	}
	for k, x := range m {
		if !strings.EqualFold(k, member) {
			continue
		}
		switch x := x.(type) {
		case bool:
			if x {
				return "1", true
			}
			return "0", true
		case int64:
			return strconv.FormatInt(x, 10), true
		case float64:
			return strconv.FormatFloat(x, 'g', -1, 64), true
		case string:
			return x, true
		}
		return "", false
	}
	return "", false
}

// sameSetting compares two values spelled as text (a source's literal,
// an export's Decorated value, an L5K word): two integers exactly, two
// numbers of which one is a REAL as the 32-bit float the controller
// stores (150 and 150.0, a REAL's last printed digits), anything else as
// exactly the same text. Never a tolerance on an integer: a preset of
// 3600000 and one of 3600003 differ.
func sameSetting(a, b string) bool { return sameSettingT(a, b, false) }

// sameSettingT is sameSetting, two non-integers as 64-bit floats when
// lreal (the member is an LREAL).
func sameSettingT(a, b string, lreal bool) bool {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	num := func(s string) (int64, float64, bool, bool) {
		switch strings.ToUpper(s) {
		case "TRUE":
			return 1, 1, true, true
		case "FALSE":
			return 0, 0, true, true
		}
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			return n, float64(n), true, true
		}
		f, err := strconv.ParseFloat(s, 64)
		return 0, f, false, err == nil
	}
	xi, xf, xint, xok := num(a)
	yi, yf, yint, yok := num(b)
	switch {
	case !xok || !yok:
		return a == b
	case xint && yint:
		return xi == yi
	}
	if lreal {
		return sameLReal(xf, yf)
	}
	return sameReal(xf, yf)
}

// runFBDOnline is Run for an FBD program: always an online edit.
func runFBDOnline(ctx context.Context, src string, o Options, wopts writer.Options, rep *Report, done func(error) (*Report, error)) (*Report, error) {
	logf := o.Log
	if logf == nil {
		logf = func(string, ...any) {}
	}
	keep := o.Keep
	if keep == nil {
		keep = func(string, []byte) {}
	}
	t, c := o.Target, o.Client
	if t.CommPath == "" {
		return done(errors.New("deploy: an FBD online edit needs a comm path"))
	}
	runID := "deploy-" + time.Now().UTC().Format("20060102-150405.000")
	rel := func(name string) string { return path.Join(runID, name) }
	var last []byte // the export of the last upload
	upload := func(ctx context.Context, name string) (*l5x.File, error) {
		acd, lx := rel(name+".ACD"), rel(name+".L5X")
		if evs, err := c.UploadToNew(ctx, t.CommPath, acd); err != nil {
			if controllerEmpty(err) {
				return nil, &NeedsDownloadError{FBD: true, RoutineMissing: true}
			}
			return nil, withEvents("upload "+name, err, evs)
		}
		if _, evs, err := c.Convert(ctx, acd, lx, false); err != nil {
			return nil, withEvents("convert "+name, err, evs)
		}
		raw, err := c.GetFile(ctx, lx)
		if err != nil {
			return nil, err
		}
		keep(name+".L5X", raw)
		last = raw
		return l5x.Parse(raw)
	}
	rep.editSignal(ctx, o)
	before, err := upload(ctx, "before")
	if err != nil {
		return done(err)
	}
	rep.Before = last
	e, err := planFBD(src, wopts, before)
	if nd := (*NeedsDownloadError)(nil); errors.As(err, &nd) {
		rep.RoutineMissing, rep.CodeDiffs = nd.RoutineMissing, nd.Values
		rep.TagsChanged, rep.Diffs = len(nd.Diffs) > 0, nd.Diffs
	}
	if err != nil {
		return done(err)
	}
	rep.Controller, rep.Program, rep.Routine = before.Controller.Name, e.program, e.routine
	rep.Diffs = e.diffs
	keep(rep.Controller+".routine.L5X", e.partial)
	logf("wrote %s: program %s, FBD routine %s, %d sheet(s)", rep.Controller, rep.Program, rep.Routine, e.sheets)
	if len(e.diffs) == 0 {
		rep.Same, rep.Held = true, last
		logf("the controller at %s already runs this logic", t.CommPath)
		return done(nil)
	}
	logf("%d logic difference(s); this goes as an online edit", len(e.diffs))
	for _, w := range e.warnings {
		logf("WARNING: %s", w)
	}
	partialRel := rel(rep.Controller + ".routine.L5X")
	if err := c.PutFile(ctx, partialRel, e.partial); err != nil {
		return done(err)
	}
	im := routineImport{project: rel("before.ACD"), file: partialRel, replaced: uint32(e.sheets)}
	return done(importOnline(ctx, o, rep, im, logf, func(wctx context.Context) error {
		// Verify: the routine the controller runs now is the one sent.
		now, err := upload(wctx, "after")
		if err != nil {
			return &OutcomeUnknownError{Step: "verify", Err: err}
		}
		var got *l5x.RoutineLogic
		for k, r := range l5x.LogicOf(now).Routines {
			if strings.EqualFold(k, rep.Program+"/"+rep.Routine) {
				got = r
			}
		}
		if got == nil {
			return &OutcomeUnknownError{Step: "verify", Err: &VerifyError{Diffs: []string{"routine " + rep.Program + "/" + rep.Routine + ": not on the controller after the edit"}}}
		}
		if d := routineDiff(rep.Program+"/"+rep.Routine, e.want, got); len(d) > 0 {
			return &OutcomeUnknownError{Step: "verify", Err: &VerifyError{Diffs: d}}
		}
		rep.Verified, rep.Held = true, last
		logf("verified: the controller at %s runs what was sent", t.CommPath)
		return nil
	}))
}

// editFBD is Session.edit for an FBD program: the routine's online edit,
// planned against the session's upload (read again once before a
// refusal on a setting, so a refusal never rests on a stale value).
func (s *Session) editFBD(ctx context.Context, src string, wopts writer.Options, st *editState, rep *Report, started time.Time, done func(error) (*Report, error)) (*Report, error) {
	if s.s == nil {
		s.log("the online session was closed; reopening it (upload, open, go online: about a minute)")
		if err := s.open(ctx); err != nil {
			return done(err)
		}
	}
	e, err := planFBD(src, wopts, s.ctrl)
	var nd *NeedsDownloadError
	if errors.As(err, &nd) && len(nd.Values) > 0 && s.opened.Before(started) {
		s.log("reading the controller again before comparing stored settings (upload, open, go online: about a minute)")
		s.drop()
		if err := s.open(ctx); err != nil {
			return done(err)
		}
		e, err = planFBD(src, wopts, s.ctrl)
	}
	if errors.As(err, &nd) {
		rep.RoutineMissing, rep.CodeDiffs = nd.RoutineMissing, nd.Values
		rep.TagsChanged, rep.Diffs = len(nd.Diffs) > 0, nd.Diffs
	}
	if err != nil {
		return done(err)
	}
	rep.Controller, rep.Program, rep.Routine = s.ctrl.Controller.Name, e.program, e.routine
	if !s.pick(e.program, e.routine) {
		rep.RoutineMissing = true
		return done(&NeedsDownloadError{FBD: true, RoutineMissing: true})
	}
	// What the session holds: the upload, then each verified edit.
	rep.Diffs = routineDiff(s.prog+"/"+s.rout, s.routines[s.prog+"/"+s.rout], e.want)
	if len(rep.Diffs) == 0 {
		rep.Same = true
		// Not on a view the controller has moved on from.
		if again, err := s.guard(ctx, st, rep, e.partial); err != nil {
			return done(err)
		} else if again {
			return s.edit(ctx, src, &editState{reopened: st.reopened, prior: st.prior})
		}
		s.log("the controller already runs this logic")
		return done(nil)
	}
	run := "edit-" + time.Now().UTC().Format("20060102-150405.000")
	xpath := logixd.RoutinePath(s.prog, s.rout)
	for _, w := range e.warnings {
		s.log("WARNING: %s", w)
	}
	rel := path.Join(run, rep.Controller+".routine.L5X")
	if err := s.c.PutFile(ctx, rel, e.partial); err != nil {
		return done(err)
	}
	mode, merr := s.s.Mode(ctx)
	if sessionGone(merr) && !st.reopened {
		s.log("the agent no longer holds the online session; reopening it once")
		s.drop()
		return s.edit(ctx, src, &editState{reopened: true, prior: st.prior})
	}
	rep.ModeBefore = string(mode)
	if again, err := s.guard(ctx, st, rep, e.partial); err != nil {
		return done(err)
	} else if again {
		return s.edit(ctx, src, &editState{reopened: st.reopened, prior: st.prior})
	}
	if err := ctx.Err(); err != nil {
		return done(err)
	}
	if err := s.checkSerial(ctx); err != nil {
		return done(err)
	}
	if err := beforeEdit(s.hook, rep, s.log); err != nil {
		return done(err)
	}
	st.sent = true
	s.log("%d difference(s) from the controller; replacing %s/%s online (FinalizeEdits)", len(rep.Diffs), s.prog, s.rout)
	wctx, cancel := committed(ctx)
	defer cancel()
	inDoubt := func(step string, err error) (*Report, error) {
		s.drop()
		return done(&OutcomeUnknownError{Step: step, Err: err})
	}
	const step = "online routine import"
	evs, ierr := s.s.ImportWithTarget(wctx, logixd.ProgramPath(s.prog), s.rout, rel, logixd.FinalizeEdits)
	if ierr != nil {
		ierr = importFailed(step, ierr, evs)
		if sessionGone(ierr) && !st.reopened {
			s.log("the agent no longer holds the online session; reopening it once")
			s.drop()
			return s.edit(ctx, src, &editState{reopened: true, prior: st.prior})
		}
		if unsettled(ierr) {
			return inDoubt(step, ierr)
		}
		if logixd.IsFatal(ierr) {
			s.drop()
			return done(ierr)
		}
		// Refused: nothing changed. Read the routine back all the same.
		if now, err := s.exportRoutine(wctx, xpath, path.Join(run, "routine.L5X")); err != nil {
			s.drop()
		} else {
			s.adopt(now)
			s.adoptFBD()
			s.rebase(wctx, false, rep)
		}
		return done(ierr)
	}
	if err := checkImport(step, evs); err != nil {
		return inDoubt(step, err)
	}
	after, merr := s.s.Mode(wctx)
	modeUnread(rep, merr, false, s.log)
	rep.Applied, rep.Replaced, rep.ModeAfter = Online, uint32(e.sheets), string(after)
	s.log("edit finalized, controller %s; verifying from the controller", after)
	now, err := s.exportRoutine(wctx, xpath, path.Join(run, "routine.L5X"))
	if err != nil {
		return inDoubt("verify", err)
	}
	nowCmp := *now
	if nowCmp.Type == "" {
		nowCmp.Type = "FBD"
	}
	if d := routineDiff(s.prog+"/"+s.rout, e.want, &nowCmp); len(d) > 0 {
		return inDoubt("verify", &VerifyError{Diffs: d})
	}
	s.adopt(&nowCmp)
	s.adoptFBD()
	rep.Verified, rep.HeldFile = true, s.ctrl
	s.rebase(wctx, true, rep)
	s.log("online edit live and verified: %s/%s replaced online, controller %s, %s", s.prog, s.rout, after, time.Since(started).Round(time.Millisecond))
	return done(nil)
}

// adoptFBD puts the routine the session last read back into its upload,
// which the next edit is planned against: a block an earlier edit
// removed is then new again, and staleTimers warns of it.
func (s *Session) adoptFBD() {
	if s.exported == nil || s.ctrl == nil || s.ctrl.Controller == nil {
		return
	}
	r := *s.exported
	if r.Type == "" {
		r.Type = "FBD"
	}
	for _, p := range s.ctrl.Controller.Programs {
		if !strings.EqualFold(p.Name, s.prog) {
			continue
		}
		for i, old := range p.Routines {
			if strings.EqualFold(old.Name, s.rout) {
				r.Name = old.Name
				p.Routines[i] = &r
			}
		}
	}
}

// fbdBlock is a block or Add-On Instruction instance an FBD routine draws.
type fbdBlock struct{ typ, operand string }

// fbdBlocks is each block and Add-On Instruction instance an FBD routine
// draws, by backing tag in lower case. Any other routine: none.
func fbdBlocks(r *l5x.Routine) map[string]fbdBlock {
	out := map[string]fbdBlock{}
	if r == nil || (r.Type != "FBD" && r.Type != "") {
		return out
	}
	rr := *r
	rr.Type = "FBD"
	body, err := l5x.ParseFBD(&rr)
	if err != nil {
		return out
	}
	for _, sh := range body.Sheets {
		for _, el := range sh.Elements {
			if (el.Kind == "Block" || el.Kind == "AddOnInstruction") && el.Operand != "" {
				typ := el.Type
				if typ == "" {
					typ = el.Name
				}
				out[strings.ToLower(el.Operand)] = fbdBlock{typ, el.Operand}
			}
		}
	}
	return out
}

// routineOf is program prog's routine rout in the upload, and the
// program's tags.
func routineOf(upload *l5x.File, prog, rout string) (*l5x.Routine, []*l5x.Tag) {
	for _, p := range upload.Controller.Programs {
		if !strings.EqualFold(p.Name, prog) {
			continue
		}
		for _, r := range p.Routines {
			if strings.EqualFold(r.Name, rout) {
				return r, p.Tags
			}
		}
		return nil, p.Tags
	}
	return nil, nil
}

// hasTag says whether tags has one named name.
func hasTag(tags []*l5x.Tag, name string) bool {
	for _, t := range tags {
		if strings.EqualFold(t.Name, name) {
			return true
		}
	}
	return false
}

// sharedBackingTags refuses each block the edit adds whose backing tag a
// block in another routine already uses (a generated ADD_02 another
// routine's ADD has, or a named instance): the two would share one
// tag's state. The scope decides which routines can see the tag: a
// program tag, its program's; a controller tag, every program without
// a tag of that name.
func sharedBackingTags(upload *l5x.File, prog, rout string, edited *l5x.Routine) []string {
	running, progTags := routineOf(upload, prog, rout)
	before, after := fbdBlocks(running), fbdBlocks(edited)
	ops := make([]string, 0, len(after))
	for op := range after {
		if _, drawn := before[op]; !drawn {
			ops = append(ops, op)
		}
	}
	sort.Strings(ops)
	var out []string
	for _, op := range ops {
		progScope := hasTag(progTags, op)
		for _, p := range upload.Controller.Programs {
			same := strings.EqualFold(p.Name, prog)
			if (progScope && !same) || (!progScope && !same && hasTag(p.Tags, op)) {
				continue
			}
			for _, r := range p.Routines {
				if same && strings.EqualFold(r.Name, rout) {
					continue
				}
				if other, ok := fbdBlocks(r)[op]; ok {
					out = append(out, fmt.Sprintf("the %s block this edit adds would use backing tag %s, which the %s block in routine %s/%s already uses: two blocks cannot share one tag's state (name the instance, or draw it in a routine of its own program)", after[op].typ, after[op].operand, other.typ, p.Name, r.Name))
				}
			}
		}
	}
	return out
}

// FBDRefusedError refuses an FBD online edit, before anything is sent,
// for reasons a download would not clear.
type FBDRefusedError struct{ Reasons []string }

func (e *FBDRefusedError) Error() string {
	return "FBD online edit refused, nothing sent: " + strings.Join(e.Reasons, "; ")
}
