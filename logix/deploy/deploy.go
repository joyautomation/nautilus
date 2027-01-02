// Package deploy puts a nautilus ladder program on a Logix controller: the
// deploy flow of docs/design/logix-authoring.md Phase B, shared by
// `naut logix deploy` and the facade's PUT /api/program (the editor's
// Download button).
//
// The flow, every time:
//
//  1. Write the program as an L5X project (logix/writer), import and build
//     it with the Studio 5000 SDK through logixd. No controller involved,
//     no risk; this is the half that is CI (logix-target.md §15.2).
//  2. Upload what the controller runs and compare LOGIC (lang/l5x.LogicOf):
//     rung differences can go as an online edit; a tag added, removed or
//     retyped needs a download, because an online edit cannot create tags.
//  3. Do the one asked for. An online edit replaces the routine's rungs in
//     the running program with FinalizeEdits and leaves the controller's
//     mode alone. A download stops the controller and replaces its
//     project; the caller confirms it, never this package. Unless asked to
//     reset them, a download keeps the controller's tag values (values.go):
//     the upload of step 2 comes first, and its values go into the project
//     before the build.
//  4. Upload again and compare with what was sent. A deploy that cannot
//     prove it landed is reported as failed.
package deploy

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/logixd"
	"github.com/joyautomation/nautilus/logix/writer"
)

// Mode is what the deploy does after building.
type Mode int

const (
	// BuildOnly imports and builds, then reports what the controller would
	// need (when a comm path is set) and stops.
	BuildOnly Mode = iota
	// Online replaces the routine's rungs in the running program.
	Online
	// Download sends the whole project. Stops the controller.
	Download
)

func (m Mode) String() string {
	switch m {
	case Online:
		return "online edit"
	case Download:
		return "download"
	}
	return "build"
}

// Target is the controller and project envelope, usually from the
// manifest's target: logix section.
type Target struct {
	Controller, Processor, Revision string
	Program, Routine, Task          string
	PeriodMs                        int
	CommPath                        string
	// Libs are library sources in scope for the parse.
	Libs []string
	// LibNames is what a refusal inside a library's block calls it
	// (writer.Options.LibNames).
	LibNames map[string]string
	// Inits and Descs are the manifest's tag seeds and descriptions, for
	// the controller tags the program declares VAR_EXTERNAL.
	Inits   map[string]any
	Descs   map[string]string
	Aliases map[string]string
	// LogixAttrs are the manifest tags' logix: attributes (writer.Options.LogixAttrs).
	LogixAttrs map[string]writer.TagAttrs
	// ProgramTags are the manifest tags that are a Logix program's own
	// (writer.Options.ProgramTags).
	ProgramTags map[string]writer.ProgramTag
	// Tags are the manifest's tags and their IEC types (writer.Options.Tags):
	// a rung naming one without VAR_EXTERNAL still gets its controller tag.
	Tags map[string]string
	// AllTags writes every manifest tag, named by the program or not
	// (writer.Options.AllTags); ControllerScoped the program variables
	// written at controller scope (writer.Options.ControllerScoped).
	AllTags          bool
	ControllerScoped []string
	// Channels and Messages are the manifest's channels: and
	// target.logix.messages, for the MSG a READ or WRITE is written as
	// (writer.Options.Channels, .Messages).
	Channels []writer.Channel
	Messages []writer.Message
	// Side is the side code to emit (writer.Side).
	Side writer.Side
	// Hardware is the project's I/O configuration (writer.Options.Hardware);
	// nil writes the controller's Local module only.
	Hardware *writer.Hardware
	// ControllerAttrs are target.logix.controller-attributes
	// (writer.Options.ControllerAttrs).
	ControllerAttrs map[string]string
	// Definitions are the types and Add-On Instructions no program uses,
	// as the controller had them, with what stands in the way of sending
	// them (writer.Options.Definitions); nil for none. A download sends them
	// in the whole project. An online edit and an FBD download of one
	// routine send none: the controller keeps its own.
	Definitions *writer.Carried
	// Quiet is the Logix warning rules the project switches off
	// (nautilus.yaml check: disable:); writer.Options.Quiet.
	Quiet map[string]bool
	// Language is the program's language, "ld" (default) or "st".
	Language string
	// Serial, when set, pins the controller a download may go to: its
	// serial number (16#00C0_FFEE or decimal) must be the one readIdentity
	// reads (target.logix.serial).
	Serial string
}

// write lowers src in the target's language.
func (t Target) write(src string, w writer.Options) ([]byte, []writer.Diag, error) {
	if t.Language == "st" {
		return writer.WriteST(src, w)
	}
	return writer.Write(src, w)
}

// withKept is gen, what the project writes, with the definitions no program
// uses beside it, the ones a download is refused for too: what an online edit
// is compared with, since the controller has them and the edit leaves them
// alone.
func (t Target) withKept(src string, w writer.Options, gen *l5x.File) *l5x.File {
	if w.Definitions = t.Definitions.AsTheControllerHas(); w.Definitions == nil {
		return gen
	}
	raw, diags, err := t.write(src, w)
	if err != nil || len(diags) > 0 {
		return gen
	}
	if f, err := l5x.Parse(raw); err == nil {
		return f
	}
	return gen
}

// keptMissing names the definitions a download sent as the controller had
// them that after does not have; nil when none were sent.
func (t Target) keptMissing() func(after *l5x.File) []string {
	if t.Definitions == nil || len(t.Definitions.Definitions) == 0 {
		return nil
	}
	return func(after *l5x.File) []string {
		has := map[string]bool{}
		if after != nil && after.Controller != nil {
			for _, d := range writer.DefinitionsOf(after.Controller) {
				has[strings.ToLower(d.Name)] = true
			}
		}
		var out []string
		for _, d := range t.Definitions.Definitions {
			if !has[strings.ToLower(d.Name)] {
				out = append(out, fmt.Sprintf("%s, kept in %s: not on the controller", d.Name, t.Definitions.File))
			}
		}
		return out
	}
}

// writerOptions is the target as the writer takes it; its warnings go to
// rep, once each (a deploy's partial writes warn again).
func (t Target) writerOptions(rep *Report) writer.Options {
	major, minor, _ := strings.Cut(t.Revision, ".")
	return writer.Options{
		Controller: t.Controller, Program: t.Program, Routine: t.Routine, Task: t.Task,
		PeriodMs: t.PeriodMs, ProcessorType: t.Processor, MajorRev: major, MinorRev: minor, Libs: t.Libs, LibNames: t.LibNames,
		Inits: t.Inits, Descs: t.Descs, Aliases: t.Aliases, LogixAttrs: t.LogixAttrs, ProgramTags: t.ProgramTags, Tags: t.Tags, Side: t.Side,
		AllTags: t.AllTags, ControllerScoped: t.ControllerScoped, Hardware: t.Hardware, ControllerAttrs: t.ControllerAttrs,
		Channels: t.Channels, Messages: t.Messages, Quiet: t.Quiet, Definitions: t.Definitions,
		Warn: func(w string) {
			if !slices.Contains(rep.Warnings, w) {
				rep.Warnings = append(rep.Warnings, w)
			}
		},
	}
}

// Options configure one deploy.
type Options struct {
	Client *logixd.Client
	Target Target
	Mode   Mode
	// ProgramMode asks the SDK to put the controller in Program mode
	// before a download; the SDK will not do it on its own.
	ProgramMode bool
	// ResetValues makes a download start every tag at the project's
	// value. By default a download keeps the controller's values of the
	// tags that survive it unchanged (PlanValues has the rule).
	ResetValues bool
	// Confirm is the controller's name, typed by the person who confirms
	// a download (plan.go): wrong, the download is refused; missing, it is
	// refused for a controller that is in Run (or whose mode cannot be
	// read) and is asked into Program mode.
	Confirm string
	// ByFlags is set by a caller whose download is confirmed by flags
	// (`naut logix deploy --download --yes --confirm NAME --plan TOKEN`: a
	// script, a pipeline or a shell history) rather than by a name a person types at
	// a prompt (the editor), and says what target.logix.downloads allows.
	// ByFlagsRefused refuses the download once the plan is printed, nothing
	// sent (FlagDownloadsRefusedError); ByFlagsAllowed lets it go with a
	// loud line, and a download confirmed by flags always needs Confirm,
	// whatever the controller's mode. Typed: a name a person typed in the
	// editor, whose target allows downloads; TypedRefused: one whose
	// target does not (#1795), refused. The zero value (Unconfirmed) refuses a download: every caller says which.
	ByFlags FlagDownloads
	// Writes says what target.logix.writes allows: an online edit (Mode
	// Online, and every session Connect opens) goes only with
	// WritesAllowed. WritesRefused refuses it, nothing sent
	// (WritesRefusedError); the zero value, WritesUnset, refuses it too
	// (WritesUnsetError): a caller that does not say is a bug, never an
	// edit. The caller gates first, with its own words and journal; this
	// is the backstop. A download and a build ignore it.
	Writes Writes
	// Plan is the token of the plan the person reviewed, "" for none: a
	// download whose plan no longer matches the controller is refused.
	Plan string
	// RemoveModules lets a download take away I/O modules the project
	// does not list; without it, such a download is refused.
	RemoveModules bool
	// ChangeModules lets a download replace the configuration of I/O
	// modules the controller has (ConfigTag, RPI, connections) with the
	// project's; without it, such a download is refused (#1893).
	ChangeModules bool
	// RunAfter puts the controller back in Run once the download is
	// verified, and only if it was in Run before.
	RunAfter bool
	// RunCommand is the command that puts the controller back in Run, and
	// ModeCommand the one that reads its mode, for a download refused after
	// naut had stopped it (PlanMismatchError).
	RunCommand, ModeCommand string
	// Keep, when set, receives every artifact: the generated L5X files,
	// the built ACD, the controller's before/after exports.
	Keep func(name string, raw []byte)
	// Log, when set, receives progress lines as they happen.
	Log func(format string, a ...any)
	// ChangeSignal, when set, reads the controller's change counters and
	// the serial of the controller they come from (eip/logix
	// Controller.ChangeSignature, IdentityVendor and IdentitySerial; the
	// caller dials it). A download reads them before its upload and again just before
	// it changes the controller, and refuses, nothing sent, when they
	// moved: an online edit or a download made since the upload, which
	// the download would replace (ControllerChangedError). Unset, a first
	// read that fails, or counters from a controller whose vendor and
	// serial are not the ones the comm path reaches (readIdentity), leave
	// that unchecked, and the plan says so. A plan made checked never confirms an unchecked download.
	ChangeSignal func(ctx context.Context) (Signal, error)
	// BeforeDownload, when set, is called once per download after its
	// last check, right before anything changes the controller (the
	// Program-mode step included), with the report as it stands (its
	// plan: the controller, serial, token). An error refuses the download,
	// nothing sent (RecordError): the caller records an audit entry here
	// and a download it cannot record does not go (#1784). The note it
	// returns is added to the loud line.
	BeforeDownload func(rep *Report) (note string, err error)
	// BeforeEdit, when set, is called once per online edit at its point
	// of no return, right before the import, with the report as it
	// stands (controller, program, routine, rungs, the differences, the
	// mode before). An error refuses the edit, nothing sent
	// (RecordError): the caller records an audit entry here, and an edit
	// it cannot record does not go. The note it returns is logged. A
	// Session takes it from Connect's options; EditBefore sets it for one
	// edit.
	BeforeEdit func(rep *Report) (note string, err error)
	// PresetBase, when set, reads the base of a one-routine project
	// (logix-base.json): the value of each timer's and counter's preset a
	// verified download or online edit left on the controller. An online
	// edit (and a build's word on whether one would go) judges a preset
	// the project and the controller differ on by it (judgeCodeValues):
	// tuned on the controller, kept; changed in the source, a download;
	// both, refused. Unset, nil, or an error is no base: any difference
	// refuses. A Session reads it once per edit.
	PresetBase func() (*Base, error)
}

// presetBase is the project's base for its presets, nil for none: one
// that cannot be read is none, and says so.
func (o Options) presetBase(logf func(string, ...any)) *Base {
	if o.PresetBase == nil {
		return nil
	}
	b, err := o.PresetBase()
	if err != nil {
		logf("warning: %v; a preset the controller and the project differ on is refused", err)
		return nil
	}
	return b
}

// stampPresets names the controller the held presets are of.
func (r *Report) stampPresets(f *l5x.File) {
	if f != nil && f.Controller != nil && f.Controller.Name != "" {
		r.PresetController, r.PresetProcessor = f.Controller.Name, f.Controller.ProcessorType
	}
}

// beforeEdit runs an online edit's BeforeEdit hook (nil: nothing to
// run), turning its error into a RecordError.
func beforeEdit(hook func(*Report) (string, error), rep *Report, logf func(string, ...any)) error {
	if hook == nil {
		return nil
	}
	note, err := hook(rep)
	if err != nil {
		return hookRefused(err)
	}
	if note = strings.TrimPrefix(note, "; "); note != "" {
		logf("%s", note)
	}
	return nil
}

// RecordError refuses a download whose Options.BeforeDownload failed:
// its record could not be written before it, so nothing was sent.
type RecordError struct{ Err error }

func (e *RecordError) Error() string {
	return fmt.Sprintf("its audit entry could not be written before it (%v): nothing sent", e.Err)
}

func (e *RecordError) Unwrap() error { return e.Err }

// PresetRecordError is a hook's refusal because the project's preset record
// (logix-base.json) could not be cleared before the transfer: nothing was
// sent. It is not an audit entry's failure, and is not worded as one.
type PresetRecordError struct{ Err error }

func (e *PresetRecordError) Error() string { return e.Err.Error() + ": nothing sent" }
func (e *PresetRecordError) Unwrap() error { return e.Err }

// hookRefused is the error of a BeforeDownload or BeforeEdit hook that
// refused: the preset guard's own, else an audit entry that was not written.
func hookRefused(err error) error {
	var pe *PresetRecordError
	if errors.As(err, &pe) {
		return err
	}
	return &RecordError{Err: err}
}

// Signal is one read of Options.ChangeSignal: the vendor and serial of
// the controller that answered (a serial is unique within one vendor
// only), and its change counters.
type Signal struct {
	Vendor   uint16
	Serial   uint32
	Counters string
}

// ControllerChangedError refuses a download or an online edit whose controller was edited
// or downloaded to since its upload (its change counters moved), whose
// counters, read before the upload, could not be read again, or whose
// plan was checked when this run's counters are not (Unchecked, why).
// Nothing was sent.
type ControllerChangedError struct {
	Before, Now Signal
	Err         error
	Unchecked   string
	// Online says it was an online edit that was refused, not a download.
	Online bool
}

func (e *ControllerChangedError) Error() string {
	if e.Online {
		if e.Unchecked != "" {
			return fmt.Sprintf("whether the controller is changed from elsewhere during this edit cannot be checked (%s), and the edit could replace such a change: nothing sent", e.Unchecked)
		}
		if e.Err != nil {
			return fmt.Sprintf("the controller's change counters, read before its upload, could not be read again before the online edit (%v): nothing sent", e.Err)
		}
		return "the controller was edited or downloaded to since its upload (its change counters moved), and the online edit could replace that change. Nothing sent: run it again"
	}
	if e.Unchecked != "" {
		return fmt.Sprintf("the plan was confirmed with the controller's change counters read, and this run could not use them (%s): nothing sent; plan again, or confirm a plan that says NOT CHECKED", e.Unchecked)
	}
	if e.Err != nil {
		return fmt.Sprintf("the controller's change counters, read before its upload, could not be read again before the download (%v): nothing sent", e.Err)
	}
	return "the controller was edited or downloaded to since its upload (its change counters moved): the download would replace that change. Nothing sent: plan again"
}

// readSignal reads the change counters once, before the upload a
// download rests on.
func (rep *Report) readSignal(ctx context.Context, o Options) {
	if rep.signalTried {
		return
	}
	rep.signalTried = true
	if o.ChangeSignal == nil {
		rep.signalNote = "no change signal (target.logix.host is not set)"
		return
	}
	s, err := o.ChangeSignal(ctx)
	if err != nil {
		rep.signalNote = "the change counters could not be read (" + err.Error() + ")"
		return
	}
	rep.signal, rep.signalOK = s, true
}

// bindSignal keeps the counters only when they are the comm path's
// controller's: the vendor and serial that answered at
// target.logix.host must be the ones the plan read over the comm path.
func (rep *Report) bindSignal(id *logixd.Identity, note string) {
	if !rep.signalOK {
		return
	}
	if why := signalUnbound(rep.signal, id, note); why != "" {
		rep.signalOK, rep.signalNote = false, why
	}
}

// signalUnbound says why counters read at target.logix.host (s) are not
// known to be the comm path's controller's, whose identity readIdentity
// read (or could not: id nil, note says why); "" when they are. A serial
// is unique within one vendor only, so both must match (#1762).
func signalUnbound(s Signal, id *logixd.Identity, note string) string {
	if id == nil {
		return "the controller's serial could not be read over its comm path (" + note + "), so the change counters at target.logix.host are not known to be its"
	}
	if id.Serial != s.Serial {
		return fmt.Sprintf("the change counters at target.logix.host are controller %s's, and the comm path reaches %s", formatSerial(s.Serial), formatSerial(id.Serial))
	}
	if id.Vendor != s.Vendor {
		return fmt.Sprintf("the change counters at target.logix.host are vendor %d's controller %s, and the comm path reaches vendor %d's", s.Vendor, formatSerial(s.Serial), id.Vendor)
	}
	return ""
}

// recheckSignal reads the counters again, just before the download or the
// online import.
func (rep *Report) recheckSignal(ctx context.Context, o Options) error {
	if !rep.signalOK {
		return nil
	}
	if o.ChangeSignal == nil {
		return &PlanAgainError{Why: "target.logix.host, where the change counters are read, was taken out since the plan"}
	}
	now, err := o.ChangeSignal(ctx)
	if err != nil {
		return &ControllerChangedError{Err: err, Online: o.Mode == Online}
	}
	if now != rep.signal {
		return &ControllerChangedError{Before: rep.signal, Now: now, Online: o.Mode == Online}
	}
	return nil
}

// Report is what happened.
type Report struct {
	// signal is the controller's change counters read before the upload
	// (signalOK), or signalNote why they were not.
	signal                Signal
	signalNote            string
	signalOK, signalTried bool
	// who is the controller an online edit was planned on, nil when it
	// could not be read (whoNote).
	who                          *logixd.Identity
	whoNote                      string
	Controller, Program, Routine string
	// Warnings are the writer's (writer.Options.Warn): written on purpose,
	// differently from nautilus.
	Warnings []string
	// ModeWarning is set when the controller's mode could not be read
	// after the write (#1404): the verify proves the program, not the
	// mode, and a controller left in Program mode has stopped the plant.
	ModeWarning string
	Rungs       int
	// Build is the SDK's own build time; ImportBuild the whole import +
	// build leg as seen from here.
	Build, ImportBuild time.Duration
	// Diffs are the logic differences between the controller (first) and
	// the program (second) before anything was sent. Same means none.
	Diffs          []string
	Same           bool
	TagsChanged    bool
	RoutineMissing bool
	// CodeDiffs are the project's code values (a literal preset, a
	// MESSAGE's parameters) that the controller does not hold, one
	// sentence each (codevalues.go): an online edit cannot change them.
	CodeDiffs []string
	// KeptPresets are the presets tuned on the controller that an online
	// edit leaves as they are, one line each (judgeCodeValues).
	KeptPresets []string
	// HeldPresets, set once a download or an online edit of a one-routine
	// project is verified, is what its base's presets become, as a whole
	// (Base.HoldPresets), by "Program.Tag.PRE": each preset the controller
	// holds at the project's value, and each tune an online edit kept at
	// the base's value. nil when there is nothing to record.
	HeldPresets map[string]string
	// PresetController and PresetProcessor are the controller whose
	// upload HeldPresets was read from: what the base is stamped with
	// (Base.MadeFrom), so that another controller does not believe it.
	PresetController, PresetProcessor string
	// records says HeldPresets is set at the verify: the project's
	// presets (presets), from the judgement before an online edit
	// (judged: an online edit writes no tag data, so a tune made during
	// it changes nothing), or from the upload after a download.
	records bool
	// sends is the hash of the built project as it was last written in the
	// agent's work directory, "" when the agent did not say (plancheck.go).
	sends   string
	presets []writer.CodeValue
	judged  map[string]string
	// Applied is what was done to the controller, BuildOnly for nothing.
	Applied               Mode
	ModeBefore, ModeAfter string
	Replaced              uint32
	Verified              bool
	Elapsed               time.Duration
	// Held is the controller's whole export as this run itself read it: the
	// upload that verified the transfer, or, with Same, the one the project
	// was compared with. nil when there was none. Before is the upload the
	// transfer was planned against. HeldFile stands in for Held after an
	// online session's edit: the session's upload with the routine as read
	// back, its tag data as old as the session.
	Held, Before []byte
	HeldFile     *l5x.File
	// Values is what a download did with the controller's tag values (for
	// a build, what one would do); nil when they were not looked at — an
	// online edit, a reset, or a controller with nothing to upload.
	Values *ValuePlan
	// ModuleIO are the module I/O tags whose data a download keeps from
	// the controller (moduledata.go; for a build, would keep).
	ModuleIO []string
	// ModuleIONotKept are the module I/O tags whose data the download
	// sends from the project, over the controller's (moduledata.go).
	ModuleIONotKept []string
	// Plan is what a download does (did, or would do: a build reports
	// it), nil for an online edit or a target with no comm path.
	Plan *DownloadPlan
}

// DiagError carries the writer's rule diagnostics: the program is outside
// the v1 subset and nothing was sent.
type DiagError struct{ Diags []writer.Diag }

func (e *DiagError) Error() string {
	var parts []string
	for _, d := range e.Diags {
		parts = append(parts, d.String())
	}
	return fmt.Sprintf("%d construct(s) outside the Logix v1 subset: %s", len(e.Diags), strings.Join(parts, "; "))
}

// NeedsDownloadError says an online edit was asked for but the change
// needs a download.
type NeedsDownloadError struct {
	// Diffs are the tag-set differences.
	Diffs          []string
	RoutineMissing bool
	// Values are the code values the controller does not hold, one
	// sentence each (codevalues.go).
	Values []string
	// FBD says the program is FBD: its download is built on the
	// controller's own project (fbddownload.go).
	FBD bool
	// Reason, when set, is the whole of it, in words.
	Reason string
}

func (e *NeedsDownloadError) Error() string {
	return e.message()
}

func (e *NeedsDownloadError) message() string {
	if e.Reason != "" {
		return e.Reason + ": a download is needed"
	}
	if e.RoutineMissing {
		return "the controller does not run this program's routine yet: a download is needed"
	}
	var parts []string
	if len(e.Diffs) > 0 {
		// The tag differences named, so the editor (which shows only this
		// text) says what changed: an alias retarget (#1700) is otherwise
		// a mystery. Routine differences carry rung text; the CLI prints
		// those in full already.
		var named []string
		for _, d := range e.Diffs {
			if strings.HasPrefix(d, "tag ") {
				named = append(named, d)
			}
		}
		if len(named) > 5 {
			named = append(named[:5:5], fmt.Sprintf("and %d more tag difference(s)", len(named)-5))
		}
		what := ""
		if len(named) > 0 {
			what = ": " + strings.Join(named, "; ")
		}
		parts = append(parts, fmt.Sprintf("the tag set changed (%d difference(s)%s); an online edit cannot create or retype these tags, so a download is needed", len(e.Diffs), what))
	}
	if len(e.Values) > 0 {
		parts = append(parts, fmt.Sprintf("%d value(s) the program decides differ from the controller's, and an online edit never changes a value, so a download is needed: %s", len(e.Values), strings.TrimSuffix(strings.Join(e.Values, " "), ".")))
	}
	return strings.Join(parts, "; ")
}

// VerifyError says the controller does not run what was sent.
type VerifyError struct{ Diffs []string }

func (e *VerifyError) Error() string {
	return fmt.Sprintf("verification failed: the controller does not run what was sent (%d difference(s))", len(e.Diffs))
}

// StartStateError says the controller refused a download because of the
// mode it is in: the SDK's RxE_INVALID_START_STATE ("Invalid start
// state. Internal error."), which is what a download to a controller in
// Run answers when it was not asked to switch to Program mode first. Raw
// is the SDK's own error with its status lines, for the record.
type StartStateError struct {
	// Mode is the controller's mode before the download, when it was read.
	Mode string
	Raw  error
}

func (e *StartStateError) Error() string {
	mode := "is not in Program mode"
	if e.Mode != "" {
		mode = "is in " + e.Mode + " mode"
	}
	return "the controller " + mode + ", and a download needs it in Program mode: download again with " +
		"a new plan (\"Show a New Plan…\" in the editor; naut logix deploy --download --program-mode), " +
		"or put the controller in Program mode first"
}

func (e *StartStateError) Unwrap() error { return e.Raw }

// controllerMode reads the controller's mode through a session on its
// uploaded project, "" when it cannot be read: a failed read must not
// block a download.
func controllerMode(ctx context.Context, c *logixd.Client, acdRel, commPath string) string {
	s, err := c.Open(ctx, acdRel)
	if err != nil {
		return ""
	}
	defer s.Close(context.Background())
	if _, err := s.SetCommPath(ctx, commPath); err != nil {
		return ""
	}
	mode, err := s.Mode(ctx)
	if err != nil {
		return ""
	}
	return string(mode)
}

// inRun says a controller mode is Run or Remote Run.
func inRun(mode string) bool {
	m := strings.ToLower(strings.TrimSpace(mode))
	return m == "run" || m == "remote run"
}

// invalidStartState recognizes the SDK's refusal to download to a
// controller in the wrong mode.
func invalidStartState(err error) bool {
	return err != nil && strings.Contains(err.Error(), "RxE_INVALID_START_STATE")
}

// Run deploys one ladder program. The Report is returned with whatever
// was measured even when err is set.
func Run(ctx context.Context, src string, o Options) (*Report, error) {
	started := time.Now()
	rep := &Report{}
	done := func(err error) (*Report, error) {
		rep.Elapsed = time.Since(started)
		return rep, err
	}
	logf := o.Log
	if logf == nil {
		logf = func(string, ...any) {}
	}
	keep := o.Keep
	if keep == nil {
		keep = func(string, []byte) {}
	}
	if o.Client == nil {
		return done(errors.New("deploy: no logixd client"))
	}
	// An online edit, of any language, only where target.logix.writes
	// allows it: before the controller is read, nothing sent.
	if o.Mode == Online {
		if err := o.writesGate(); err != nil {
			return done(err)
		}
		// The controller the manifest pins, as a download's plan checks it.
		if o.Target.CommPath != "" {
			if err := CheckSerial(ctx, o.Client, o.Target.CommPath, o.Target.Serial); err != nil {
				return done(err)
			}
		}
	}
	t := o.Target
	wopts := t.writerOptions(rep)
	if t.Language == "fbd" {
		if o.Mode != Online {
			return runFBDDownload(ctx, src, o, wopts, rep, done)
		}
		return runFBDOnline(ctx, src, o, wopts, rep, done)
	}
	if o.Mode == Online {
		wopts.Definitions = nil // none are sent, so none can refuse the edit
	}
	full, diags, err := t.write(src, wopts)
	if err != nil {
		return done(err)
	}
	if len(diags) > 0 {
		return done(&DiagError{Diags: diags})
	}
	rungs, err := onlinePartial(t.Language, src, wopts)
	if err != nil {
		return done(err)
	}
	gen, err := l5x.Parse(full)
	if err != nil {
		return done(fmt.Errorf("generated L5X does not parse: %w", err))
	}
	// What the project writes, before any value is kept: the source and
	// the manifest (tags, inits, aliases, hardware) both, for the plan's
	// token. The writer pins ExportDate, so the same project writes the
	// same bytes.
	written := string(full)
	rep.Controller = gen.Controller.Name
	rep.Program = gen.Controller.Programs[0].Name
	rep.Routine = gen.Controller.Programs[0].Routines[0].Name
	routine := gen.Controller.Programs[0].Routines[0]
	rep.Rungs = len(routine.Rungs)
	if t.Language == "st" {
		keep(rep.Controller+".routine.L5X", rungs)
		logf("wrote %s: program %s, ST routine %s, %d line(s)", rep.Controller, rep.Program, rep.Routine, strings.Count(routine.Text, "\n"))
	} else {
		keep(rep.Controller+".rungs.L5X", rungs)
		logf("wrote %s: program %s, routine %s, %d rung(s)", rep.Controller, rep.Program, rep.Routine, rep.Rungs)
	}
	// An online edit never writes a value: a partial that carries any
	// tag's data is refused before anything is built or sent (aoidata.go).
	if o.Mode == Online {
		if err := checkOnlineData(rungs); err != nil {
			return done(err)
		}
	}

	c := o.Client
	runID := "deploy-" + time.Now().UTC().Format("20060102-150405.000")
	rel := func(name string) string { return path.Join(runID, name) }
	partialName := rep.Controller + ".rungs.L5X"
	if t.Language == "st" {
		partialName = rep.Controller + ".routine.L5X"
	}
	fullRel, rungsRel, acdRel := rel(rep.Controller+".L5X"), rel(partialName), rel(rep.Controller+".ACD")

	upload := uploader(c, t.CommPath, rel, keep)
	var before *l5x.File
	var beforeRaw []byte
	uploadBefore := func() error {
		var err error
		before, beforeRaw, err = upload(ctx, "before")
		if err != nil {
			if !controllerEmpty(err) {
				return err
			}
			// A controller with no project in it cannot be uploaded from
			// (RxE_NOT_FOUND). That is not a failure: it is the first
			// download, and the comparison below is against nothing.
			logf("the controller at %s has no project in it", t.CommPath)
			before, beforeRaw = &l5x.File{Controller: &l5x.Controller{}}, nil
		}
		return nil
	}

	// 0. A download keeps the controller's values: upload what runs
	// first and write its values into the project before the build, so
	// the download carries them. (The values are the upload's: a value
	// the program changes between the upload and the download, about
	// the import + build's time, is not carried.)
	var plan *ValuePlan
	var ioPlan *ModuleIOPlan
	if o.Mode == Download && t.CommPath != "" {
		rep.readSignal(ctx, o)
		if err := uploadBefore(); err != nil {
			return done(err)
		}
		if beforeRaw != nil {
			rep.ModeBefore = controllerMode(ctx, c, rel("before.ACD"), t.CommPath)
		}
		// A plain download to a controller in Run is refused by the SDK
		// only after the whole import and build (~76 s on a real
		// controller): refuse it now, in seconds (#391).
		if !o.ProgramMode && inRun(rep.ModeBefore) {
			logf("the controller at %s is in %s mode; a download needs Program mode", t.CommPath, rep.ModeBefore)
			return done(&StartStateError{Mode: rep.ModeBefore})
		}
		if beforeRaw != nil && !o.ResetValues {
			if plan, err = PlanValues(gen, beforeRaw); err != nil {
				return done(err)
			}
			if full, err = plan.Apply(full); err != nil {
				return done(fmt.Errorf("keeping tag values: %w", err))
			}
			rep.Values = plan
		}
		// The modules' I/O data is the controller's, never the image a
		// hardware file was exported with (moduledata.go).
		if beforeRaw != nil {
			if ioPlan, err = PlanModuleIO(gen, before, full, beforeRaw); err != nil {
				return done(err)
			}
			if full, err = ioPlan.Apply(full); err != nil {
				return done(fmt.Errorf("keeping module I/O data: %w", err))
			}
			rep.ModuleIO, rep.ModuleIONotKept = ioPlan.Kept, ioPlan.NotKept
		}
		// The plan, and its refusals, before anything is built or sent.
		dp := planFor(ctx, o, written, gen, before, full, sentDocs(src, t, wopts, full), beforeRaw, beforeRaw == nil, rep, rel("before.ACD"))
		for _, l := range dp.Lines() {
			logf("%s", l)
		}
		if err := dp.check(o); err != nil {
			return done(err)
		}
		if err := dp.confirm(o); err != nil {
			return done(err)
		}
		if err := ctx.Err(); err != nil {
			return done(err)
		}
	}
	keep(rep.Controller+".L5X", full)

	// 1. Import + build.
	if err := c.PutFile(ctx, fullRel, full); err != nil {
		return done(err)
	}
	if err := c.PutFile(ctx, rungsRel, rungs); err != nil {
		return done(err)
	}
	t0 := time.Now()
	var built *logixd.Session
	if writer.UsesAOIs("program."+langOf(t), src, wopts) {
		// The SDK takes an Add-On Instruction instance into an existing
		// project, not as part of a whole-project import. So: the
		// project with the program emptied, then the program over it.
		skeleton, _, _ := writer.WriteSkeleton("program."+langOf(t), src, wopts)
		program, _, _ := writer.WriteProgramPartial("program."+langOf(t), src, wopts)
		if plan != nil {
			if skeleton, err = plan.Apply(skeleton); err != nil {
				return done(fmt.Errorf("keeping tag values: %w", err))
			}
			if program, err = plan.Apply(program); err != nil {
				return done(fmt.Errorf("keeping tag values: %w", err))
			}
		}
		if skeleton, err = ioPlan.Apply(skeleton); err != nil {
			return done(fmt.Errorf("keeping module I/O data: %w", err))
		}
		skelRel, progRel := rel(rep.Controller+".skeleton.L5X"), rel(rep.Controller+".program.L5X")
		keep(rep.Controller+".skeleton.L5X", skeleton)
		keep(rep.Controller+".program.L5X", program)
		if err := c.PutFile(ctx, skelRel, skeleton); err != nil {
			return done(err)
		}
		if err := c.PutFile(ctx, progRel, program); err != nil {
			return done(err)
		}
		if r, evs, err := c.Convert(ctx, skelRel, acdRel, false); err != nil {
			return done(importFailed("SDK import (skeleton)", err, evs))
		} else if err := checkImport("SDK import (skeleton)", evs); err != nil {
			return done(err) // before the download: nothing was sent
		} else {
			rep.sends = r.SHA256
		}
		built, err = openWritten(ctx, c, acdRel, rep.sends)
		if err != nil {
			return done(err)
		}
		if evs, err := built.PartialImport(ctx, "Controller/Programs", progRel, logixd.Overwrite, true); err != nil {
			_ = built.Close(context.Background())
			return done(importFailed("SDK import (program)", err, evs))
		} else if err := checkImport("SDK import (program)", evs); err != nil {
			_ = built.Close(context.Background())
			return done(err)
		}
		if _, err := built.Save(ctx, "", false); err != nil {
			_ = built.Close(context.Background())
			return done(err)
		}
		rep.sends = built.Saved
	} else {
		if r, evs, err := c.Convert(ctx, fullRel, acdRel, false); err != nil {
			return done(importFailed("SDK import", err, evs))
		} else if err := checkImport("SDK import", evs); err != nil {
			return done(err)
		} else {
			rep.sends = r.SHA256
		}
		built, err = openWritten(ctx, c, acdRel, rep.sends)
		if err != nil {
			return done(err)
		}
	}
	res, evs, err := built.Build(ctx, logixd.BuildDefault)
	if err != nil {
		_ = built.Close(context.Background())
		return done(withEvents("build", err, evs))
	}
	rep.Build = time.Duration(res.ElapsedMs) * time.Millisecond
	rep.ImportBuild = time.Since(t0)
	logf("imported and built in %s (build %s)", rep.ImportBuild.Round(time.Millisecond), rep.Build)
	if o.Keep != nil {
		if _, err := built.Save(ctx, "", false); err == nil {
			rep.sends = built.Saved
			if raw, err := c.GetFile(ctx, acdRel); err == nil {
				keep(rep.Controller+".ACD", raw)
			}
		}
	}
	_ = built.Close(context.Background())
	if t.CommPath == "" {
		return done(nil)
	}

	// 2. What is running.
	if before == nil {
		if o.Mode == Online {
			rep.editSignal(ctx, o)
		}
		if err := uploadBefore(); err != nil {
			return done(err)
		}
		if o.Mode == BuildOnly && beforeRaw != nil {
			// What a download would do with the values, for the report.
			if p, err := PlanValues(gen, beforeRaw); err == nil {
				rep.Values = p
				logf("on a download, %s", p.Summary())
			}
			if p, err := PlanModuleIO(gen, before, full, beforeRaw); err == nil {
				rep.ModuleIO, rep.ModuleIONotKept = p.Kept, p.NotKept
			} else {
				rep.ModuleIONotKept = []string{"every module's I/O data: " + err.Error()}
			}
		}
	}
	rep.Before = beforeRaw
	want := l5x.LogicOf(gen)
	if o.Mode == Online {
		want = l5x.LogicOf(t.withKept(src, wopts, gen))
	}
	have := l5x.LogicOf(before)
	rep.Diffs = l5x.LogicDiff(have, want)
	code, err := writer.CodeValues("program."+langOf(t), src, wopts)
	if err != nil {
		return done(err)
	}
	// An online edit, or a build's word on whether one would go, judges a
	// preset by the project's base; a download sends the project's.
	var base *Base
	if o.Mode != Download {
		base = o.presetBase(logf)
	}
	j := judgeCodeValues(code, before, base)
	rep.CodeDiffs, rep.KeptPresets = j.diffs, j.kept
	for _, n := range j.notes {
		logf("%s", n)
	}
	rep.records, rep.presets = true, presetsOf(code)
	if o.Mode == Online {
		rep.judged = j.held
	}
	rep.Same = len(rep.Diffs) == 0 && len(rep.CodeDiffs) == 0
	for _, k := range rep.KeptPresets {
		logf("%s", k)
	}
	for _, d := range rep.Diffs {
		// A tag difference, or any difference in an Add-On Instruction,
		// is structural: an online rung edit cannot carry it.
		if strings.HasPrefix(d, "tag ") || strings.Contains(d, "AOI:") {
			rep.TagsChanged = true
		}
	}
	running := have.Routines[rep.Program+"/"+rep.Routine]
	rep.RoutineMissing = running == nil
	switch {
	case rep.Same:
		logf("the controller at %s already runs this logic", t.CommPath)
	case rep.RoutineMissing:
		logf("the controller has no %s/%s: a download is needed", rep.Program, rep.Routine)
	case rep.TagsChanged:
		logf("%d difference(s); the tag set changed, so this needs a download", len(rep.Diffs))
	case len(rep.CodeDiffs) == 0:
		logf("%d logic difference(s); this can go as an online edit", len(rep.Diffs))
	}
	if len(rep.CodeDiffs) > 0 && !rep.RoutineMissing {
		logf("%d value(s) the program decides differ from the controller's, so this needs a download:", len(rep.CodeDiffs))
		for _, d := range rep.CodeDiffs {
			logf("  %s", d)
		}
	}
	if o.Mode == BuildOnly {
		// What a download would do, and whether it would be refused.
		dp := planFor(ctx, o, written, gen, before, full, sentDocs(src, t, wopts, full), beforeRaw, beforeRaw == nil, rep, rel("before.ACD"))
		dp.Diffs = append([]string{}, rep.Diffs...)
		if err := dp.check(o); err != nil {
			dp.Refused = err.Error()
		}
		return done(nil)
	}
	if rep.Plan != nil {
		rep.Plan.Diffs = append([]string{}, rep.Diffs...)
	}
	if rep.Same && o.Mode == Online {
		rep.Held = beforeRaw
		return done(nil)
	}
	if o.Mode == Online && (rep.TagsChanged || rep.RoutineMissing || len(rep.CodeDiffs) > 0) {
		nd := &NeedsDownloadError{RoutineMissing: rep.RoutineMissing, Values: rep.CodeDiffs}
		if rep.TagsChanged {
			nd.Diffs = rep.Diffs
		}
		return done(nd)
	}

	// 3. Put it on the controller. A deploy stopped before here changed
	// nothing; from the write on, it runs to its end on wctx (the
	// caller's deadline, not its cancel), and a failure is in doubt
	// (outcome.go, #1404).
	if o.Mode == Online {
		im := routineImport{project: rel("before.ACD"), file: rungsRel, rungs: t.Language != "st", running: len(running.Rungs)}
		err := importOnline(ctx, o, rep, im, logf, func(wctx context.Context) error {
			_, err := verifyAgainst(wctx, t.CommPath, rep, want, nil, upload, logf, done)
			return err
		})
		if doubt := (*OutcomeUnknownError)(nil); rep.Applied == Online || errors.As(err, &doubt) {
			rep.Warnings = append(rep.Warnings, stayLines(heldInputs(before, gen), onlineWroteNoData)...)
		}
		return done(err)
	}
	extra := func(after *l5x.File) []string { return plan.heldUnset(after) }
	if missing := t.keptMissing(); missing != nil {
		extra = func(after *l5x.File) []string { return append(missing(after), plan.heldUnset(after)...) }
	}
	return downloadBuilt(ctx, o, rep, rel, acdRel, beforeRaw != nil, want, extra, upload, logf, done, nil)
}

// uploader uploads the controller at commPath into a new project and
// converts it: the export, parsed and raw.
func uploader(c *logixd.Client, commPath string, rel func(string) string, keep func(string, []byte)) func(context.Context, string) (*l5x.File, []byte, error) {
	return func(ctx context.Context, name string) (*l5x.File, []byte, error) {
		acd, lx := rel(name+".ACD"), rel(name+".L5X")
		if evs, err := c.UploadToNew(ctx, commPath, acd); err != nil {
			return nil, nil, withEvents("upload "+name, err, evs)
		}
		if _, evs, err := c.Convert(ctx, acd, lx, false); err != nil {
			return nil, nil, withEvents("convert "+name, err, evs)
		}
		raw, err := c.GetFile(ctx, lx)
		if err != nil {
			return nil, nil, err
		}
		keep(name+".L5X", raw)
		f, err := l5x.Parse(raw)
		return f, raw, err
	}
}

// verifyAgainst is step 4. Verify, after the write: on the write's
// context, and a failure is in doubt.
func verifyAgainst(ctx context.Context, commPath string, rep *Report, want *l5x.Logic, extra func(*l5x.File) []string, upload func(context.Context, string) (*l5x.File, []byte, error), logf func(string, ...any), done func(error) (*Report, error)) (*Report, error) {
	after, raw, err := upload(ctx, "after")
	if err != nil {
		return done(&OutcomeUnknownError{Step: "verify", Err: err})
	}
	d, notes := l5x.LogicDiffRead(want, l5x.LogicOf(after))
	if extra != nil {
		d = append(d, extra(after)...)
	}
	if len(d) > 0 {
		return done(&OutcomeUnknownError{Step: "verify", Err: &VerifyError{Diffs: d}})
	}
	for _, n := range notes {
		logf("%s", n)
	}
	rep.Verified, rep.Held = true, raw
	if rep.records {
		rep.HeldPresets = rep.judged
		if rep.HeldPresets == nil {
			rep.HeldPresets = heldPresets(rep.presets, after)
		}
		rep.stampPresets(after)
	}
	logf("verified: the controller at %s runs what was sent", commPath)
	return done(nil)
}

// downloadBuilt is step 3 of a download: the built project at acdRel to
// the controller (the mode read again first, Program mode as a step of
// its own), then the verify against want (and extra, when set: what
// else the controller must hold), then Run when asked. last, when set, is
// the caller's own check right before the controller is changed. hadProject says
// the controller held a project when it was planned.
func downloadBuilt(ctx context.Context, o Options, rep *Report, rel func(string) string, acdRel string, hadProject bool, want *l5x.Logic, extra func(*l5x.File) []string, upload func(context.Context, string) (*l5x.File, []byte, error), logf func(string, ...any), done func(error) (*Report, error), last func(context.Context) error) (*Report, error) {
	c, t := o.Client, o.Target
	verify := func(ctx context.Context) (*Report, error) {
		return verifyAgainst(ctx, t.CommPath, rep, want, extra, upload, logf, done)
	}
	s, err := openWritten(ctx, c, acdRel, rep.sends)
	if err != nil {
		return done(err)
	}
	defer s.Close(context.Background())
	if _, err := s.SetCommPath(ctx, t.CommPath); err != nil {
		return done(err)
	}
	modeNow := ""
	if mode, err := s.Mode(ctx); err == nil {
		modeNow = string(mode)
	}
	// The mode is read again after the build, before anything changes
	// the controller: one that stopped or started since its plan is not
	// the download that was confirmed.
	if rep.Plan != nil && hadProject {
		if err := modeMoved(rep.Plan.Mode, modeNow); err != nil {
			return done(err)
		}
	}
	if modeNow != "" {
		rep.ModeBefore = modeNow
	}
	if err := ctx.Err(); err != nil {
		return done(err)
	}
	// The change counters again: an online edit or a download since the
	// upload would be replaced by this one.
	if err := rep.recheckSignal(ctx, o); err != nil {
		return done(err)
	}
	// The caller's own last checks (nil for none).
	if last != nil {
		if err := last(ctx); err != nil {
			return done(err)
		}
	}
	// The record, then the loud line, after the build and every check,
	// right before the controller is changed: never for a download a
	// check refused, and a record that cannot be written refuses it.
	note := ""
	if o.BeforeDownload != nil {
		n, err := o.BeforeDownload(rep)
		if err != nil {
			return done(hookRefused(err))
		}
		note = n
	}
	if o.ByFlags == ByFlagsAllowed {
		logf("%s%s", LoudLine(o.Confirm, t.CommPath, c.BaseURL), note)
	} else if note != "" {
		logf("%s", strings.TrimPrefix(note, "; "))
	}
	wctx, cancel := committed(ctx)
	defer cancel()
	// now is the mode naut expects: the one it read, or put it in.
	now, stopped, atStop := rep.ModeBefore, false, ""
	if o.ProgramMode && hadProject && (inRun(rep.ModeBefore) || rep.ModeBefore == "") {
		// Program mode as a step of its own, read back: a controller that
		// will not leave Run (its keyswitch) is refused with nothing
		// downloaded, instead of a download that fails in doubt.
		mode, check, err := toProgram(wctx, c, rel("before.ACD"), t.CommPath, rep.ModeBefore, rep.Plan)
		if err != nil {
			return done(err)
		}
		now, stopped = mode, true
		// The project open for the stop is the upload, not the file it sends.
		if atStop = notChecked(check, logixd.FactFile, logixd.FactChanges); atStop != "" {
			logf("NOT CHECKED by logixd before the controller was stopped: %s", atStop)
		}
		logf("the controller at %s is in %s mode for the download", t.CommPath, mode)
	}
	checked, evs, err := s.Download(wctx, o.ProgramMode, rep.Plan.sending(now, rep.sends))
	if err != nil {
		// Refused before the download: the controller is as naut left it.
		if m := mismatch(err, rep.Plan); m != nil {
			m.Stopped, m.Mode, m.RunCommand, m.ModeCommand = stopped, now, o.RunCommand, o.ModeCommand
			if m.StillStopped() {
				rep.ModeAfter = now
			}
			return done(m)
		}
		err = withEvents("download", err, evs)
		// A plain download to a controller in Run: the SDK refused it
		// before it began, and nothing changed.
		// The kind first: an answer that the service died may quote the
		// refusal's code and still be in doubt.
		if !o.ProgramMode && !unsettled(err) && invalidStartState(err) {
			return done(&StartStateError{Mode: rep.ModeBefore, Raw: err})
		}
		// Any other failure may follow a partial download, or the switch
		// to Program mode the agent makes in the same call (asked for
		// Program mode and still refused: a keyswitch in RUN, a fault).
		return done(&OutcomeUnknownError{Step: "download", Err: err})
	}
	mode, merr := s.Mode(wctx)
	modeUnread(rep, merr, o.ProgramMode, logf)
	_, _ = s.GoOffline(context.Background())
	rep.Applied, rep.ModeAfter = Download, string(mode)
	logf("downloaded %s to %s — controller is %s (the SDK does not put it back in Run)", rep.Controller, t.CommPath, mode)
	logf("%s", checkedLine(checked, atStop))
	if _, err := verify(wctx); err != nil || !o.RunAfter {
		return rep, err
	}
	// Verified, and asked to: back to Run, as it was before.
	if now, _, err := setMode(wctx, c, rel("after.ACD"), t.CommPath, logixd.ModeRun, nil); err != nil {
		rep.ModeWarning = "the download is verified, but putting the controller back in Run failed (" + err.Error() + "): it is STOPPED; put it in Run when the process is ready"
		logf("warning: %s", rep.ModeWarning)
	} else if !inRun(now) {
		rep.ModeAfter = now
		rep.ModeWarning = "the download is verified, but asked for Run the controller reads " + now + ": it is STOPPED; put it in Run when the process is ready"
		logf("warning: %s", rep.ModeWarning)
	} else {
		rep.ModeAfter = now
		logf("the controller at %s is back in %s", t.CommPath, now)
	}
	return done(nil)
}

// planFor makes a download's plan and puts it in the report.
//
// sentDocs are the documents a download of src sends: full, or, when the
// program uses Add-On Instructions, the skeleton and the program it is
// built in two steps from (what the plan's check of the kept tags' data
// must read).
func sentDocs(src string, t Target, wopts writer.Options, full []byte) [][]byte {
	if !writer.UsesAOIs("program."+langOf(t), src, wopts) {
		return [][]byte{full}
	}
	skeleton, _, _ := writer.WriteSkeleton("program."+langOf(t), src, wopts)
	program, _, _ := writer.WriteProgramPartial("program."+langOf(t), src, wopts)
	return [][]byte{skeleton, program}
}

// genRaw and beforeRaw are what the download sends (the writer's L5X) and
// the controller's upload, for the modules' configuration; an FBD
// download, built on the controller's own modules, passes neither.
func planFor(ctx context.Context, o Options, written string, gen, before *l5x.File, genRaw []byte, sent [][]byte, beforeRaw []byte, empty bool, rep *Report, beforeACD string) *DownloadPlan {
	in := planInput{o: o, written: written, gen: gen, before: before, genRaw: genRaw, sent: sent, beforeRaw: beforeRaw, empty: empty, mode: rep.ModeBefore, values: rep.Values, moduleIO: rep.ModuleIO, moduleIONotKept: rep.ModuleIONotKept}
	if o.Mode == BuildOnly && !empty {
		// A build reads the mode for the plan; a download read it first.
		in.mode = controllerMode(ctx, o.Client, beforeACD, o.Target.CommPath)
	}
	var id *logixd.Identity
	if !empty {
		id, in.note = readIdentity(ctx, o.Client, o.Target.CommPath)
		if id != nil {
			in.who, in.serial = id, formatSerial(id.Serial)
		}
	}
	in.notRechecked = checksPlan(ctx, o.Client)
	rep.readSignal(ctx, o)
	if !empty {
		rep.bindSignal(id, in.note)
	}
	in.checked, in.unchecked = rep.signalOK, rep.signalNote
	rep.Plan = makePlan(in)
	return rep.Plan
}

// setMode changes the controller's mode through a project correlated
// with it (its upload, acdRel) and reads the mode back. e, when set, is the
// controller it must be, and the answer names what was compared.
func setMode(ctx context.Context, c *logixd.Client, acdRel, commPath string, m logixd.RequestedMode, e *logixd.Expect) (string, *logixd.PlanChecked, error) {
	s, err := c.Open(ctx, acdRel)
	if err != nil {
		return "", nil, err
	}
	defer s.Close(context.Background())
	if _, err := s.SetCommPath(ctx, commPath); err != nil {
		return "", nil, err
	}
	now, check, err := s.SetModeExpecting(ctx, m, e)
	if err != nil {
		if read, rerr := s.Mode(ctx); rerr == nil {
			return string(read), nil, err
		}
		return "", nil, err
	}
	return string(now), check, nil
}

// toProgram puts the controller, in mode was when last read, in Program
// mode before a download. A
// controller still in Run after it is refused (KeyswitchError): nothing
// changed, and so is one that is not the plan's (PlanMismatchError). Any
// other failure is in doubt: the controller may have stopped.
func toProgram(ctx context.Context, c *logixd.Client, acdRel, commPath, was string, p *DownloadPlan) (string, *logixd.PlanChecked, error) {
	mode, check, err := setMode(ctx, c, acdRel, commPath, logixd.ModeProgram, p.expect(was))
	if m := mismatch(err, p); m != nil {
		return mode, nil, m
	}
	switch {
	case inRun(mode):
		return mode, nil, &KeyswitchError{Mode: mode, Err: err}
	case err != nil:
		return mode, nil, &OutcomeUnknownError{Step: "program mode", Err: err}
	}
	return mode, check, nil
}

// PutInRun puts a controller back in Run after a verified download: the
// editor's second confirmation. It uploads the controller first (the SDK
// changes a mode through a project correlated with it) and reads its
// mode. before, when set, is called with that mode right before the
// controller is asked to change: an error refuses the change, nothing
// sent (RecordError). The caller records an audit entry there (#1837).
// modeBefore is the mode read first ("" when the command failed before
// it), mode the one read after ("" when it could not be read).
func PutInRun(ctx context.Context, c *logixd.Client, commPath string, before func(modeBefore string) error) (modeBefore, mode string, err error) {
	rel := path.Join("run-"+time.Now().UTC().Format("20060102-150405.000"), "controller.ACD")
	if evs, err := c.UploadToNew(ctx, commPath, rel); err != nil {
		return "", "", withEvents("upload", err, evs)
	}
	s, err := c.Open(ctx, rel)
	if err != nil {
		return "", "", err
	}
	defer s.Close(context.Background())
	if _, err := s.SetCommPath(ctx, commPath); err != nil {
		return "", "", err
	}
	m, err := s.Mode(ctx)
	if err != nil {
		return "", "", err
	}
	modeBefore = string(m)
	if before != nil {
		if err := before(modeBefore); err != nil {
			return modeBefore, modeBefore, &RecordError{Err: err}
		}
	}
	now, err := s.SetMode(ctx, logixd.ModeRun)
	if err != nil {
		if ctx.Err() != nil {
			// The caller gave up (a client closed its request), but
			// logixd runs the change through (#1409): read the mode
			// back on a context of our own until it has moved, so the
			// journal gets the real result.
			return modeBefore, readBackAfterCancel(ctx, s, modeBefore), err
		}
		if read, rerr := s.Mode(ctx); rerr == nil {
			return modeBefore, string(read), err
		}
		return modeBefore, "", err
	}
	mode = string(now)
	if !inRun(mode) {
		return modeBefore, mode, fmt.Errorf("asked for Run, the controller is in %s", mode)
	}
	return modeBefore, mode, nil
}

// controllerEmpty recognizes the SDK's answer to uploading from a
// controller that has never been downloaded to.
func controllerEmpty(err error) bool {
	return err != nil && strings.Contains(err.Error(), "RxE_NOT_FOUND")
}

// withEvents keeps the SDK's own event stream on an error: a failed
// import explains itself in the events, not in the exception.
func withEvents(step string, err error, evs []logixd.Event) error {
	var lines []string
	for _, e := range evs {
		if e.Kind != "progress" {
			lines = append(lines, e.String())
		}
	}
	if len(lines) == 0 {
		return fmt.Errorf("%s: %w", step, err)
	}
	return fmt.Errorf("%s: %w\n  %s", step, err, strings.Join(lines, "\n  "))
}

// langOf is the extension the writer dispatches on for a target.
func langOf(t Target) string {
	if t.Language == "st" {
		return "st"
	}
	return "ld"
}

// CancelReadBack is how long a Run whose caller went away waits for the
// controller's mode to leave the one it was in; a variable for tests.
var (
	CancelReadBack     = 60 * time.Second
	cancelReadBackPoll = 100 * time.Millisecond
)

// readBackAfterCancel reads the mode on a context that outlives the
// cancelled one, until it differs from modeBefore or CancelReadBack has
// passed. "" when it cannot be read.
func readBackAfterCancel(ctx context.Context, s *logixd.Session, modeBefore string) string {
	rctx, stop := context.WithTimeout(context.WithoutCancel(ctx), CancelReadBack)
	defer stop()
	last := ""
	for {
		if m, err := s.Mode(rctx); err == nil {
			last = string(m)
			if last != modeBefore {
				return last
			}
		}
		select {
		case <-rctx.Done():
			return last
		case <-time.After(cancelReadBackPoll):
		}
	}
}
