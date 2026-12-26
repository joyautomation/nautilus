package deploy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/logixd"
	"github.com/joyautomation/nautilus/logix/writer"
)

// The warm path. Run (deploy.go) opens the SDK project three times per
// edit — the build, the upload before, the upload after — and each open
// costs 15–20 s, which is where a 2½-minute online edit goes. An editor's
// Download button cannot wait for that, and does not have to: a Session
// keeps ONE project, uploaded from the controller and therefore correlated
// with it, open and online across edits. An edit is then a rung import
// with FinalizeEdits (about a second) and a partial export of the routine
// to prove the controller runs what was sent.
//
// What the warm path gives up is the full-project SDK build before every
// edit. The controller still verifies every rung it accepts — an import
// that does not compile fails at FinalizeEdits and nothing changes — and
// the build runs in CI on every change (§5.4). The tag set cannot change
// online at all, so a program whose tags differ from the controller's is
// refused with NeedsDownloadError, exactly as the cold path refuses it.
//
// The session's tag list and logic are the controller's as it read them
// at open; a held SDK session does not keep them true (measured on Echo,
// 2026-12-08: after a download from elsewhere deleted a tag, the held
// session still said Online and still exported the tag). An edit planned
// on a tag the controller lost would make Studio create it, which an
// online edit must never do (#1757). So the controller's change counters
// (Options.ChangeSignal), read before the upload, are read again just
// before each import: moved, the session reads the controller again and
// plans again, and a plan that comes out different is refused. Without
// counters that are known to be the comm path's controller's, every edit
// reads the controller again first.

// Session is one controller held open and online for repeated edits.
type Session struct {
	// who is the controller the session was opened on, nil when it could not
	// be read.
	who *logixd.Identity
	c   *logixd.Client
	t   Target
	log func(string, ...any)
	// before is Connect's Options.BeforeEdit; hook is the one the edit
	// under way runs (Edit: before; EditBefore: its own).
	before, hook func(*Report) (string, error)
	mu           sync.Mutex
	s            *logixd.Session
	tags         map[string]string // the controller's tag shapes, from LogicOf
	// aoiRoutines are the controller\'s Add-On Instruction routines, which
	// an online routine edit cannot change.
	aoiRoutines map[string]*l5x.RoutineLogic
	// routines is what the controller's programs run, by "Program/Routine"
	// (and the AOIs by "AOI:…"): from the upload at open, then each
	// verified edit. An edit picks its routine from here by the program it
	// writes, so a second program with a routine of the same name — the
	// writer's side program "Nautilus" has a MainRoutine too — is never
	// mistaken for it.
	routines map[string]*l5x.RoutineLogic
	// ctrl is the controller's upload at open, for its code values
	// (codevalues.go). preWritten names the blocks whose preset logic on
	// the controller may have written since: the MOVEs to a PRE in the
	// upload and in every routine sent since. A code value of one of them
	// is compared with a fresh upload.
	ctrl *l5x.File
	// exported is the routine the last exportRoutine read, as the
	// controller exports it (an FBD edit puts it into ctrl: fbd.go).
	exported   *l5x.Routine
	preWritten map[string]bool
	rungs      []l5x.Rung // what the routine runs now (ladder)
	lines      []string   // what the routine runs now (ST), one per line
	prog       string
	rout       string
	routType   string
	opened     time.Time
	// sig reads the controller's change counters (Options.ChangeSignal).
	// base is the reading taken before the upload the session's view
	// comes from, when checked; unchecked says why not, and then every
	// edit reads the controller again first (#1757).
	sig       func(context.Context) (Signal, error)
	base      Signal
	checked   bool
	unchecked string
	// fresh: opened by Connect and not yet used by an edit (sessionFresh).
	fresh bool
	// presetBase reads the project's base for its presets, once per edit
	// (Options.PresetBase).
	presetBase func() (*Base, error)
}

// onlineEditStep is how far one FinalizeEdits import moves the first
// change counter (attribute 1), the others unchanged: measured on Echo
// (v38, 2026-12-08), 4 of 4 routine imports and one tag created online
// from a second session. A download resets it and moves attribute 3.
const onlineEditStep = 2

// oneOnlineEdit reports whether now is before moved by exactly one online
// edit: attribute 1 (a UINT, eip/logix changes.go's reply layout: a
// count, then id, status and value per attribute) up by onlineEditStep,
// every other byte the same.
func oneOnlineEdit(before, now Signal) bool {
	if before.Serial != now.Serial || before.Vendor != now.Vendor {
		return false
	}
	return OwnStep(before.Counters, now.Counters, false, 1)
}

// OwnStep reports whether the change counters now are before moved by
// exactly these verified deploys: edits online edits, after a download when
// download is set. An edit moves the first counter by onlineEditStep and
// nothing else; a download sets it to 0 and changes attribute 3 (both
// measured on Echo, v38). What anyone else changed in between makes it
// false, but for a second download, which leaves the same trace.
func OwnStep(before, now string, download bool, edits int) bool {
	b, err1 := hex.DecodeString(before)
	n, err2 := hex.DecodeString(now)
	if err1 != nil || err2 != nil || len(b) != len(n) || len(b) < 8 || !download && edits == 0 {
		return false
	}
	first, step := binary.LittleEndian.Uint16(n[6:]), uint16(edits*onlineEditStep)
	if download {
		return len(n) >= 22 && !bytes.Equal(b[18:22], n[18:22]) && first == step
	}
	return first-binary.LittleEndian.Uint16(b[6:]) == step && bytes.Equal(b[:6], n[:6]) && bytes.Equal(b[8:], n[8:])
}

// sessionFresh is how long after its open a session without usable
// change counters is used as it is: an edit that connects first and then
// edits reads the controller once, not twice.
const sessionFresh = 10 * time.Second

// editState is what an edit carries into its retries.
type editState struct {
	// reopened: the agent dropped the session once already (#1410).
	reopened bool
	// base is the project's preset base as the first pass read it, when
	// baseRead: a retry judges by it, not by what the guard's clear has left
	// on disk since.
	base     *Base
	baseRead bool
	// prior is the plan made before the controller's change counters were
	// found moved, nil for none: the plan made after reading it again must
	// be the same, or the edit is refused (#1757).
	prior []string
	// sent is set once the import is asked for; cleared once the guard
	// passed (the plan made again matched, the counters held).
	sent, cleared bool
}

// SessionChangedError refuses an online edit whose controller changed
// since the session read it: its change counters moved (an edit from
// elsewhere, or a download). Nothing was sent. Either the controller was
// read again and the edit planned on it is not the one planned before
// (Err is the new plan's own refusal, if any), or the counters could not
// be read again (Read), or they moved again while it was read.
type SessionChangedError struct {
	Before, Now []string
	Err         error
	Read        error
	Again       bool
}

func (e *SessionChangedError) Error() string {
	switch {
	case e.Read != nil:
		return fmt.Sprintf("the controller's change counters, read when the online session opened, could not be read again before the edit (%v): nothing sent; the next edit reads the controller again", e.Read)
	case e.Again:
		return "the controller changed since the online session read it, and changed again while it was read (its change counters moved twice): nothing sent; review the edit again"
	case e.Err != nil:
		return "the controller changed since the online session read it (an edit from elsewhere or a download moved its change counters); read again, it plans this edit differently: nothing sent; review the edit again: " + e.Err.Error()
	}
	return "the controller changed since the online session read it (an edit from elsewhere or a download moved its change counters); read again, it plans this edit differently: nothing sent; review the edit again"
}

func (e *SessionChangedError) Unwrap() error { return e.Err }

// planPrint is an edit's plan, as compared across a read of the
// controller: the differences found, the partial that would be sent,
// the routine it goes to, and what the controller holds that the edit
// replaces (its routine as read: rungs with their comments, ST text,
// FBD body; and the tag shapes). The differences alone are not enough:
// they say "ST body differs" without the body, and ladder rungs past
// the shorter side's count are never compared, so an edit made from
// elsewhere to the very routine this edit replaces could leave them
// the same.
func (s *Session) planPrint(rep *Report, partial []byte) []string {
	h := sha256.New()
	if r := s.routines[s.prog+"/"+s.rout]; r != nil {
		for _, g := range r.Rungs {
			fmt.Fprintf(h, "rung %q %q\n", g.Comment, g.Text)
		}
		fmt.Fprintf(h, "st %q\nfbd %q\n", strings.TrimRight(r.Text, "\n"), r.FBD)
	}
	tags := make([]string, 0, len(s.tags))
	for k := range s.tags {
		tags = append(tags, k)
	}
	sort.Strings(tags)
	for _, k := range tags {
		fmt.Fprintf(h, "tag %q %q\n", k, s.tags[k])
	}
	p := []string{fmt.Sprintf("%s/%s same=%v tags=%v missing=%v rungs=%d partial=%x controller=%x", rep.Program, rep.Routine, rep.Same, rep.TagsChanged, rep.RoutineMissing, rep.Rungs, sha256.Sum256(partial), h.Sum(nil))}
	p = append(p, rep.Diffs...)
	return append(p, rep.CodeDiffs...)
}

// guard is the change check just before an import, and before an edit
// is answered as already running. An edit that had to read the
// controller again must plan what it planned before. Then the counters
// are read: the same as at open, the import goes; moved, the session is
// dropped and again says to plan once more on a fresh read; unreadable,
// the edit is refused. A session without usable counters read the
// controller at the start of this edit, unless it lost them on the read
// again (refused: it can no longer tell).
func (s *Session) guard(ctx context.Context, st *editState, rep *Report, partial []byte) (again bool, err error) {
	print := s.planPrint(rep, partial)
	if st.prior != nil && !slices.Equal(print, st.prior) {
		return false, &SessionChangedError{Before: st.prior, Now: print}
	}
	if !s.checked {
		if st.prior != nil {
			s.drop()
			return false, &SessionChangedError{Read: errors.New("read again, the controller's change counters are not usable: " + s.unchecked)}
		}
		st.cleared = true
		return false, nil
	}
	now, err := s.sig(ctx)
	if err != nil {
		s.drop()
		return false, &SessionChangedError{Read: err}
	}
	if now == s.base {
		st.cleared = true
		return false, nil
	}
	s.drop()
	if st.prior != nil {
		return false, &SessionChangedError{Again: true}
	}
	s.log("the controller changed since the online session read it (its change counters moved): reading it again and planning this edit again (upload, open, go online: about a minute)")
	st.prior = print
	return true, nil
}

// rebase reads the change counters after an import. Verified taken
// (taken), one online edit's step from the base is this edit, and the
// base moves to it. Not taken (refused), only counters unchanged keep
// the session. Anything else is another change too: the session is
// dropped and the next edit reads the controller again (a second
// path's online edit moves the counters by the same step, so only a
// taken import may claim it).
//
// A drop also warns on the report: the edit itself went as reported,
// but the controller may have been changed from elsewhere at the same
// time.
func (s *Session) rebase(ctx context.Context, taken bool, rep *Report) {
	if !s.checked || s.s == nil {
		return
	}
	now, err := s.sig(ctx)
	why := "moved by more than this edit"
	switch {
	case err != nil:
		why = "could not be read again (" + err.Error() + ")"
	case taken && oneOnlineEdit(s.base, now):
		s.base = now
		return
	case !taken && now == s.base:
		return
	}
	s.log("the controller's change counters %s: the next edit reads the controller again", why)
	rep.Warnings = append(rep.Warnings, "the controller's change counters "+why+" during this edit: it may have been changed from elsewhere at the same time; check its tags and logic (the next edit reads the controller again)")
	s.drop()
}

// Connect uploads the running project, opens it and goes online. It
// returns an error for a controller with no project (download first).
func Connect(ctx context.Context, o Options) (*Session, error) {
	if o.Client == nil {
		return nil, errors.New("deploy: no logixd client")
	}
	// A session is opened to edit online: only where target.logix.writes
	// allows it, whatever o.Mode says, before anything is asked of the
	// agent.
	if err := o.writesGate(); err != nil {
		return nil, err
	}
	if o.Target.CommPath == "" {
		return nil, errors.New("deploy: a session needs a comm path")
	}
	logf := o.Log
	if logf == nil {
		logf = func(string, ...any) {}
	}
	s := &Session{c: o.Client, t: o.Target, log: logf, sig: o.ChangeSignal, before: o.BeforeEdit, presetBase: o.PresetBase}
	if err := s.open(ctx); err != nil {
		return nil, err
	}
	// Only Connect's open: one an edit makes itself is read by that edit,
	// and the next edit reads the controller again.
	s.fresh = true
	return s, nil
}

func (s *Session) open(ctx context.Context) error {
	t0 := time.Now()
	// The counters first: a change between this read and the upload is
	// seen at the next edit's check.
	var pre Signal
	s.checked, s.unchecked = false, ""
	if s.sig == nil {
		s.unchecked = "no change signal: target.logix.host is not set"
	} else if v, err := s.sig(ctx); err != nil {
		s.unchecked = "the change counters could not be read (" + err.Error() + ")"
	} else {
		pre = v
	}
	// The pinned serial, before a minute's upload of another controller.
	if err := CheckSerial(ctx, s.c, s.t.CommPath, s.t.Serial); err != nil {
		return err
	}
	run := "session-" + time.Now().UTC().Format("20060102-150405.000")
	acd, lx := path.Join(run, "controller.ACD"), path.Join(run, "controller.L5X")
	if evs, err := s.c.UploadToNew(ctx, s.t.CommPath, acd); err != nil {
		if controllerEmpty(err) {
			return &NeedsDownloadError{RoutineMissing: true}
		}
		return withEvents("upload", err, evs)
	}
	if _, evs, err := s.c.Convert(ctx, acd, lx, false); err != nil {
		return withEvents("convert", err, evs)
	}
	raw, err := s.c.GetFile(ctx, lx)
	if err != nil {
		return err
	}
	f, err := l5x.Parse(raw)
	if err != nil {
		return fmt.Errorf("controller export: %w", err)
	}
	logic := l5x.LogicOf(f)
	sess, err := s.c.Open(ctx, acd)
	if err != nil {
		return err
	}
	if _, err := sess.SetCommPath(ctx, s.t.CommPath); err != nil {
		_ = sess.Close(context.Background())
		return err
	}
	if _, err := sess.GoOnline(ctx); err != nil {
		_ = sess.Close(context.Background())
		return fmt.Errorf("go online: %w", err)
	}
	s.s, s.tags, s.opened, s.ctrl = sess, logic.Tags, time.Now(), f
	id, note := readIdentity(ctx, s.c, s.t.CommPath)
	if s.who = id; id == nil {
		s.log(unknownController, note)
	}
	if s.unchecked == "" {
		if why := signalUnbound(pre, id, note); why != "" {
			s.unchecked = why
		} else {
			s.base, s.checked = pre, true
		}
	}
	if !s.checked {
		s.log("the controller's change counters are not used (%s): every online edit reads the controller again first (about a minute)", s.unchecked)
	}
	s.aoiRoutines = aoiRoutinesOf(logic)
	s.routines = logic.Routines
	s.preWritten = preWrites(logic.Routines)
	s.prog, s.rout = "", ""
	s.rungs = nil
	// The routine the target names, if the controller has it — for the
	// log line; each edit picks again by the program it writes.
	rout := s.t.Routine
	if rout == "" {
		rout = "MainRoutine"
	}
	if prog := s.t.Program; prog != "" {
		s.pick(prog, rout)
	} else {
		keys := make([]string, 0, len(logic.Routines))
		for k := range logic.Routines {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			p, name, _ := strings.Cut(k, "/")
			if !strings.EqualFold(p, writer.SideProgram) && strings.EqualFold(name, rout) && s.pick(p, name) {
				break
			}
		}
	}
	if s.t.Language == "fbd" {
		s.log("session open and online to %s in %s (FBD routine %s/%s)", s.t.CommPath, time.Since(t0).Round(time.Millisecond), s.prog, s.rout)
	} else {
		s.log("session open and online to %s in %s (%d rungs in %s/%s)", s.t.CommPath, time.Since(t0).Round(time.Millisecond), len(s.rungs), s.prog, s.rout)
	}
	return nil
}

// pick makes prog/rout the routine an edit compares with and replaces.
// False when the controller runs no such routine.
func (s *Session) pick(prog, rout string) bool {
	for k, r := range s.routines {
		p, name, _ := strings.Cut(k, "/")
		if strings.EqualFold(p, prog) && strings.EqualFold(name, rout) {
			s.prog, s.rout, s.rungs = p, name, r.Rungs
			s.lines = strings.Split(strings.TrimRight(r.Text, "\n"), "\n")
			s.routType = r.Type
			return true
		}
	}
	return false
}

// Close goes offline and releases the project.
func (s *Session) Close(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.s == nil {
		return nil
	}
	_, _ = s.s.GoOffline(ctx)
	err := s.s.Close(ctx)
	s.s = nil
	return err
}

// checkSerial reads the controller's serial again right before an edit goes
// to it: a session is held for hours, and the controller at its comm path can
// be another one by then. One that is not the pinned one, or not the one the
// session was opened on, lets go of the session, so the next edit starts with
// open's own check.
func (s *Session) checkSerial(ctx context.Context) error {
	err := CheckSerial(ctx, s.c, s.t.CommPath, s.t.Serial)
	if err == nil {
		err = sameController(ctx, s.c, s.t.CommPath, s.who)
	}
	if err != nil {
		s.drop()
	}
	return err
}

// drop lets go of the held session after a failure that leaves the
// routine in doubt: the next edit reopens it and reads the controller
// before it computes what to replace.
func (s *Session) drop() {
	if s.s == nil {
		return
	}
	off, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	_, _ = s.s.GoOffline(off)
	cancel()
	// Its own time: a GoOffline that waited out its own must not leave
	// the close none (the agent's close does not wait for a call still
	// running on the session).
	closing, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	_ = s.s.Close(closing)
	cancel()
	s.s = nil
	s.log("the online session is dropped: the next edit reopens it and reads the controller first")
}

// Edit replaces the routine's rungs with the program's as an online edit
// and verifies. A session the agent has dropped (idle timeout, a restart)
// is reopened once.
func (s *Session) Edit(ctx context.Context, src string) (*Report, error) {
	return s.EditBefore(ctx, src, s.before)
}

// EditBefore is Edit with before as this edit's BeforeEdit hook (nil:
// none), in place of Connect's. The hook runs at the point of no return;
// when the agent had dropped the session and the edit is retried on a
// new one (nothing was imported), it runs again for the same edit.
func (s *Session) EditBefore(ctx context.Context, src string, before func(*Report) (string, error)) (*Report, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hook = before
	defer func() { s.hook = nil }()
	return s.edit(ctx, src, &editState{})
}

// sessionGone says the agent no longer holds our session: it answered
// not_found on a session route (reaped on idle, or the agent restarted).
func sessionGone(err error) bool { return logixd.Kind(err) == "not_found" }

// edit is Edit with s.mu held. st.reopened says this is the retry after
// the agent dropped the session: a second answer that the session is gone
// is not retried again (#1410). Only calls before the import, and the
// import's own refusal (nothing was written), are retried; once the
// import may have taken, the failure is in doubt, never repeated. An
// edit planned again after the controller changed (st.prior) and
// stopped before its import, for any reason, is refused as changed.
func (s *Session) edit(ctx context.Context, src string, st *editState) (*Report, error) {
	started := time.Now()
	rep := &Report{}
	done := func(err error) (*Report, error) {
		rep.Elapsed = time.Since(started)
		var sc *SessionChangedError
		if st.prior != nil && !st.sent && !st.cleared && !errors.As(err, &sc) {
			err = &SessionChangedError{Before: st.prior, Now: s.planPrint(rep, nil), Err: err}
		}
		return rep, err
	}
	// Without usable change counters, a session opened before this edit
	// may hold a tag list the controller no longer has: read it again,
	// unless it was opened just now and no edit has used it yet (the
	// editor's first edit connects and edits at once; its view is as old
	// as the open itself, a minute). Wall time: a monotonic clock stops
	// while the machine sleeps.
	justOpened := s.fresh && started.Round(0).Sub(s.opened.Round(0)) <= sessionFresh
	s.fresh = false
	if s.s != nil && !s.checked && !justOpened {
		s.log("reading the controller again before this edit: %s", s.unchecked)
		s.drop()
	}
	major, minor, _ := strings.Cut(s.t.Revision, ".")
	wopts := writer.Options{
		Controller: s.t.Controller, Program: s.t.Program, Routine: s.t.Routine, Task: s.t.Task,
		PeriodMs: s.t.PeriodMs, ProcessorType: s.t.Processor, MajorRev: major, MinorRev: minor, Libs: s.t.Libs,
		Inits: s.t.Inits, Descs: s.t.Descs, Aliases: s.t.Aliases, LogixAttrs: s.t.LogixAttrs, ProgramTags: s.t.ProgramTags, Tags: s.t.Tags, Side: s.t.Side,
		AllTags: s.t.AllTags, ControllerScoped: s.t.ControllerScoped, Hardware: s.t.Hardware,
		Channels: s.t.Channels, Messages: s.t.Messages, Quiet: s.t.Quiet,
		Warn: func(w string) { // once each: the partial writes below warn again
			if !slices.Contains(rep.Warnings, w) {
				rep.Warnings = append(rep.Warnings, w)
			}
		},
	}
	if s.t.Language == "fbd" {
		return s.editFBD(ctx, src, wopts, st, rep, started, done)
	}
	full, diags, err := s.t.write(src, wopts)
	if err != nil {
		return done(err)
	}
	if len(diags) > 0 {
		return done(&DiagError{Diags: diags})
	}
	partial, err := onlinePartial(s.t.Language, src, wopts)
	if err != nil {
		return done(err)
	}
	gen, err := l5x.Parse(full)
	if err != nil {
		return done(err)
	}
	rep.Controller = gen.Controller.Name
	rep.Program = gen.Controller.Programs[0].Name
	rep.Routine = gen.Controller.Programs[0].Routines[0].Name
	want := l5x.LogicOf(s.t.withKept(src, wopts, gen))
	rep.Rungs = len(want.Routines[rep.Program+"/"+rep.Routine].Rungs)

	if s.s == nil {
		s.log("the online session was closed; reopening it (upload, open, go online: about a minute)")
		if err := s.open(ctx); err != nil {
			return done(err)
		}
	}
	// A value the program decides that lives in tag data cannot change
	// online, and the logic diff does not see it (codevalues.go). The
	// upload is re-read first, once per edit, when logic on the
	// controller may have written one of the presets since, and before a
	// refusal, so a refusal never rests on a stale value.
	code, err := writer.CodeValues("program."+langOf(s.t), src, wopts)
	if err != nil {
		return done(err)
	}
	// A preset tuned on the controller, with the source still at the
	// base, is kept and needs no fresh read: an online edit leaves it
	// whatever the controller holds now.
	if !st.baseRead {
		st.base, st.baseRead = Options{PresetBase: s.presetBase}.presetBase(s.log), true
	}
	base := st.base
	j := judgeCodeValues(code, s.ctrl, base)
	if (len(j.diffs) > 0 || s.preStale(code)) && s.opened.Before(started) {
		s.log("reading the controller again before comparing presets and message parameters (upload, open, go online: about a minute)")
		s.drop()
		if err := s.open(ctx); err != nil {
			return done(err)
		}
		j = judgeCodeValues(code, s.ctrl, base)
	}
	for _, n := range j.notes {
		s.log("%s", n)
	}
	if len(j.diffs) > 0 {
		rep.CodeDiffs = j.diffs
		return done(&NeedsDownloadError{Values: j.diffs})
	}
	rep.KeptPresets = j.kept
	for _, k := range j.kept {
		s.log("%s", k)
	}
	if !s.pick(rep.Program, rep.Routine) {
		rep.RoutineMissing = true
		return done(&NeedsDownloadError{RoutineMissing: true})
	}
	// Tags cannot change online, and neither can an Add-On Instruction.
	for _, d := range l5x.LogicDiff(&l5x.Logic{Tags: s.tags, Routines: s.aoiRoutines}, &l5x.Logic{Tags: want.Tags, Routines: aoiRoutinesOf(want)}) {
		rep.Diffs = append(rep.Diffs, d)
		rep.TagsChanged = true
	}
	if rep.TagsChanged {
		return done(&NeedsDownloadError{Diffs: rep.Diffs})
	}
	text := ""
	if s.routType == "ST" {
		text = strings.Join(s.lines, "\n") + "\n"
	}
	have := &l5x.Logic{Tags: s.tags, Routines: map[string]*l5x.RoutineLogic{rep.Program + "/" + rep.Routine: {Type: s.routType, Rungs: s.rungs, Text: text}}}
	// Only the routine this edit replaces: the side program's routine (and
	// any other) is not sent, so it is not compared either.
	key := rep.Program + "/" + rep.Routine
	rep.Diffs = l5x.LogicDiff(have, &l5x.Logic{Tags: want.Tags, Routines: map[string]*l5x.RoutineLogic{key: want.Routines[key]}})
	if len(rep.Diffs) == 0 {
		rep.Same = true
		// Not on a view the controller has moved on from.
		if again, err := s.guard(ctx, st, rep, partial); err != nil {
			return done(err)
		} else if again {
			return s.edit(ctx, src, &editState{reopened: st.reopened, prior: st.prior, base: st.base, baseRead: st.baseRead})
		}
		s.log("the controller already runs this logic")
		return done(nil)
	}

	// An online edit never writes a value: a partial that carries any
	// tag's data is refused before anything is sent (aoidata.go).
	if err := checkOnlineData(partial); err != nil {
		return done(err)
	}
	run := "edit-" + time.Now().UTC().Format("20060102-150405.000")
	xpath := logixd.RoutinePath(s.prog, s.rout)
	var rel string
	if s.t.Language == "st" {
		rel = path.Join(run, rep.Controller+".routine.L5X")
	} else {
		rel = path.Join(run, rep.Controller+".rungs.L5X")
	}
	if err := s.c.PutFile(ctx, rel, partial); err != nil {
		return done(err)
	}
	mode, merr := s.s.Mode(ctx)
	if sessionGone(merr) && !st.reopened {
		s.log("the agent no longer holds the online session; reopening it once")
		s.drop()
		return s.edit(ctx, src, &editState{reopened: true, prior: st.prior, base: st.base, baseRead: st.baseRead})
	}
	rep.ModeBefore = string(mode)
	if again, err := s.guard(ctx, st, rep, partial); err != nil {
		return done(err)
	} else if again {
		return s.edit(ctx, src, &editState{reopened: st.reopened, prior: st.prior, base: st.base, baseRead: st.baseRead})
	}
	// The point of no return (outcome.go, #1404): a cancel before here
	// changed nothing; from the import on, only the deadline stops it.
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
	stays := stayLines(heldInputs(s.ctrl, gen), onlineWroteNoData)
	s.log("%d difference(s) from the controller; replacing %s/%s online (FinalizeEdits)", len(rep.Diffs), s.prog, s.rout)
	wctx, cancel := committed(ctx)
	defer cancel()
	// inDoubt is a failure from the import on that leaves the routine
	// unknown: the session's rungs may no longer be the controller's, and
	// an edit against them would replace the wrong count. The session is
	// dropped, so the next edit reopens it and reads the controller first.
	inDoubt := func(step string, err error) (*Report, error) {
		s.drop()
		rep.Warnings = append(rep.Warnings, stays...)
		return done(&OutcomeUnknownError{Step: step, Err: err})
	}
	var replaced uint32
	step := "online rung import"
	var evs []logixd.Event
	var ierr error
	if s.t.Language == "st" {
		// A routine imports INTO its program: the target path is the
		// container, and the routine's own path would make the SDK
		// overwrite the routine with itself and fall over.
		step = "online routine import"
		evs, ierr = s.s.ImportWithTarget(wctx, logixd.ProgramPath(s.prog), s.rout, rel, logixd.FinalizeEdits)
		replaced = uint32(len(s.lines))
	} else {
		var ir logixd.ImportRungsResult
		ir, evs, ierr = s.s.ImportRungs(wctx, xpath, 0, uint32(len(s.rungs)), rel, logixd.FinalizeEdits)
		replaced = ir.ReplaceCount
	}
	if ierr != nil {
		ierr = importFailed(step, ierr, evs)
		if sessionGone(ierr) && !st.reopened {
			// The agent's word that it did not import: nothing changed.
			s.log("the agent no longer holds the online session; reopening it once")
			s.drop()
			return s.edit(ctx, src, &editState{reopened: true, prior: st.prior, base: st.base, baseRead: st.baseRead})
		}
		if unsettled(ierr) {
			return inDoubt(step, ierr)
		}
		if logixd.IsFatal(ierr) { // a refused token: nothing was done
			s.drop()
			return done(&UnchangedError{ierr})
		}
		// The SDK's word that the import did not take (a rung that does
		// not verify, say): nothing changed. The routine is read back all
		// the same (an export, about a second), so the next edit replaces
		// what the controller runs and never a count only that word
		// vouches for; if it cannot be read, the session is dropped and
		// the next edit reopens it.
		//
		// The word alone is not certain, though: the routine read back is
		// what makes it so. Only a controller that holds the routine it held
		// before, and a text sent that differs from it, make the failure an
		// UnchangedError; a failed read, a changed routine, or a text sent
		// no different from the old one (the compare then proves nothing)
		// leave it a plain failure.
		certain := false
		if now, err := s.exportRoutine(wctx, xpath, path.Join(run, "routine.L5X")); err != nil {
			s.drop()
		} else {
			certain = routineHeld(s.routines[s.prog+"/"+s.rout], now, want.Routines[rep.Program+"/"+rep.Routine])
			s.adopt(now)
			s.rebase(wctx, false, rep)
		}
		if certain {
			return done(&UnchangedError{ierr})
		}
		return done(ierr)
	}
	if err := checkImport(step, evs); err != nil {
		// The routine went in; a tag's data did not. Not repeated, and
		// the session re-reads the controller before the next edit.
		return inDoubt(step, err)
	}
	after, merr := s.s.Mode(wctx)
	modeUnread(rep, merr, false, s.log)
	rep.Applied, rep.Replaced, rep.ModeAfter = Online, replaced, string(after)

	// Verify from the controller: export the routine and compare rungs.
	s.log("edit finalized, controller %s; verifying from the controller", after)
	now, err := s.exportRoutine(wctx, xpath, path.Join(run, "routine.L5X"))
	if err != nil {
		return inDoubt("verify", err)
	}
	wantR := want.Routines[rep.Program+"/"+rep.Routine]
	// A partial export carries the routine as context, without its Type;
	// the type is what was sent.
	nowCmp := *now
	if nowCmp.Type == "" {
		nowCmp.Type = wantR.Type
	}
	d, notes := l5x.LogicDiffRead(
		&l5x.Logic{Tags: map[string]string{}, Routines: map[string]*l5x.RoutineLogic{"r": wantR}},
		&l5x.Logic{Tags: map[string]string{}, Routines: map[string]*l5x.RoutineLogic{"r": &nowCmp}},
	)
	if len(d) > 0 {
		return inDoubt("verify", &VerifyError{Diffs: d})
	}
	for _, n := range notes {
		s.log("%s", strings.Replace(n, "routine r:", "routine "+s.prog+"/"+s.rout+":", 1))
	}
	s.adopt(&nowCmp)
	rep.Verified, rep.HeldFile = true, s.ctrl
	rep.Warnings = append(rep.Warnings, stays...)
	// An online edit writes no tag data: what the controller held before
	// it, it holds still.
	rep.HeldPresets = j.held
	rep.stampPresets(s.ctrl)
	s.rebase(wctx, true, rep)
	s.log("online edit live and verified: %s/%s replaced online, controller %s, %s", s.prog, s.rout, after, time.Since(started).Round(time.Millisecond))
	return done(nil)
}

// routineHeld says the controller still holds the routine it held before an
// import the SDK answered with an error: before is what the session read
// earlier, now what it reads back, sent what the edit sent. When sent is no
// different from before the compare proves nothing, and it is false.
func routineHeld(before, now, sent *l5x.RoutineLogic) bool {
	if before == nil || now == nil || sent == nil {
		return false
	}
	typed := func(r *l5x.RoutineLogic) *l5x.Logic {
		c := *r
		if c.Type == "" {
			c.Type = sent.Type
		}
		return &l5x.Logic{Tags: map[string]string{}, Routines: map[string]*l5x.RoutineLogic{"r": &c}}
	}
	if d, _ := l5x.LogicDiffRead(typed(sent), typed(before)); len(d) == 0 {
		return false
	}
	d, _ := l5x.LogicDiffRead(typed(before), typed(now))
	return len(d) == 0
}

// exportRoutine reads the edited routine back from the controller: a
// partial export, as the verify and a refused import's read-back do.
func (s *Session) exportRoutine(ctx context.Context, xpath, out string) (*l5x.RoutineLogic, error) {
	if _, err := s.s.PartialExport(ctx, xpath, out); err != nil {
		return nil, fmt.Errorf("export: %w", err)
	}
	raw, err := s.c.GetFile(ctx, out)
	if err != nil {
		return nil, err
	}
	exp, err := l5x.Parse(raw)
	if err != nil {
		return nil, err
	}
	now := l5x.LogicOf(exp).Routines[s.prog+"/"+s.rout]
	if now == nil {
		return nil, &VerifyError{Diffs: []string{"routine " + s.prog + "/" + s.rout + ": not in the controller's export"}}
	}
	s.exported = nil
	for _, p := range exp.Controller.Programs {
		for _, r := range p.Routines {
			if strings.EqualFold(p.Name, s.prog) && strings.EqualFold(r.Name, s.rout) {
				s.exported = r
			}
		}
	}
	return now, nil
}

// preStale reports whether a code value names a block whose preset logic
// on the controller may have written since the session's upload.
func (s *Session) preStale(code []writer.CodeValue) bool {
	for _, v := range code {
		if v.AOI == "" && v.Kind != "MESSAGE" && s.preWritten[strings.ToLower(v.Tag)] {
			return true
		}
	}
	return false
}

// adopt makes r what the session's routine runs. A partial export carries
// the routine without its Type; the type stays what it was.
func (s *Session) adopt(r *l5x.RoutineLogic) {
	c := *r
	if c.Type == "" {
		c.Type = s.routType
	}
	s.routines[s.prog+"/"+s.rout] = &c
	for k := range preWrites(map[string]*l5x.RoutineLogic{"r": &c}) {
		s.preWritten[k] = true
	}
	s.rungs = c.Rungs
	s.lines = strings.Split(strings.TrimRight(c.Text, "\n"), "\n")
	s.routType = c.Type
	// The upload's copy too, which the next edit's heldInputs reads.
	for _, p := range s.ctrl.Controller.Programs {
		for _, r := range p.Routines {
			if strings.EqualFold(p.Name, s.prog) && strings.EqualFold(r.Name, s.rout) {
				r.Rungs, r.Text = c.Rungs, c.Text
			}
		}
	}
}

// aoiRoutinesOf keeps only the Add-On Instruction routines of a logic
// view.
func aoiRoutinesOf(l *l5x.Logic) map[string]*l5x.RoutineLogic {
	out := map[string]*l5x.RoutineLogic{}
	for k, r := range l.Routines {
		if strings.HasPrefix(k, "AOI:") {
			out[k] = r
		}
	}
	return out
}
