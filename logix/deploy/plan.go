package deploy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/diff"
	"github.com/joyautomation/nautilus/logix/logixd"
	"github.com/joyautomation/nautilus/logix/writer"
)

// The download plan (Logix part 4): what a download will do to the
// controller, made before anything is sent, so the person sees it and
// confirms it by typing the controller's name.
//
// A download stops the controller (Program mode), replaces its whole
// project and, unless the values are kept, starts its tags at the
// project's values; every output goes to the state its module's
// configuration gives Program mode. The plan names all of that, and is
// refused outright before any write when:
//
//   - the controller holds a project with another name, or another
//     processor type, than the one being sent (MismatchError);
//   - the download would remove an I/O module the controller has, unless
//     the caller says so (ModulesRemovedError, Options.RemoveModules);
//   - the download would replace the configuration of an I/O module the
//     controller has (its ConfigTag, RPI, connections) with the
//     project's, unless the caller says so (ModulesChangedError,
//     Options.ChangeModules, #1893);
//   - the project lacks the controller's embedded Discrete_IO module (a
//     CompactLogix 5370 L1), which Logix Designer would add back at its
//     default configuration over the controller's own: always, since it
//     is not a removal (EmbeddedModuleResetError);
//   - target.logix.serial is set and the controller is another unit, or
//     its serial cannot be read (MismatchError);
//   - the typed confirmation is not the controller's name, or is missing
//     for a controller in Run (ConfirmError);
//   - it is confirmed by flags and names no plan (PlanFirstError);
//   - the plan the person confirmed no longer describes the controller
//     (PlanChangedError): its logic, I/O, tag set or identity changed, or
//     the source or the options did.
//
// The plan's token covers the logic, the I/O modules (and the controller's
// configuration of each, without its I/O data), the tag set (names,
// types, dimensions), the controller's identity, the source and the
// options that change what is sent, and whether the change counters are
// checked (a plan that said so never confirms a download that cannot
// read them). Never a tag's value: on a controller in Run those move
// every scan, and a plan would be stale before anyone could read it.
// Values are in the plan's text only (what is kept, what is reset). The
// one exception is an FBD download's settings (fbddownload.go): each
// setting the source states, with the controller's value of it, is in
// the token, so a setting written between the plan and its confirmation
// (an HMI) stales the plan instead of being downloaded over unshown.

// DownloadPlan is what a download will do.
type DownloadPlan struct {
	CommPath string `json:"commPath"`
	// Controller, Processor and Revision are the controller's own, from
	// its upload; Empty says it holds no project (a first download).
	Controller string `json:"controller"`
	Processor  string `json:"processor"`
	Revision   string `json:"revision"`
	Empty      bool   `json:"empty"`
	// Serial is the controller's serial number as readIdentity reads it,
	// "" when it could not be read; SerialNote says why not.
	Serial     string `json:"serial,omitempty"`
	SerialNote string `json:"serialNote,omitempty"`
	// Project* are what the download sends.
	ProjectController string `json:"projectController"`
	ProjectProcessor  string `json:"projectProcessor"`
	ProjectRevision   string `json:"projectRevision"`
	// Mode is the controller's mode now, "" when it could not be read.
	Mode string `json:"mode"`
	// ProgramMode, ResetValues, RemoveModules, ChangeModules and RunAfter
	// are the options asked for.
	ProgramMode   bool `json:"programMode"`
	ResetValues   bool `json:"resetValues"`
	RemoveModules bool `json:"removeModules"`
	ChangeModules bool `json:"changeModules"`
	RunAfter      bool `json:"runAfter"`
	// Modules are the controller's I/O modules (its own Local module left
	// out), "Name (catalog, slot S)"; Removed and Added are what the
	// download takes away from that and puts there.
	Modules []string `json:"modules"`
	Removed []string `json:"modulesRemoved"`
	Added   []string `json:"modulesAdded"`
	// Reset are the controller's embedded modules (writer.IsEmbeddedDiscreteIO)
	// the project lacks: not removed, since Logix Designer adds such a
	// module back when it imports the project, at its default
	// configuration, over the controller's own. Never in Removed.
	Reset []string `json:"modulesReset,omitempty"`
	// Changed are the controller's modules the project has too, with the
	// same identity, whose configuration the download replaces with the
	// one it sends (#1893): "Name (catalog, slot S): what differs,
	// controller → project".
	Changed []string `json:"modulesChanged,omitempty"`
	// Unread are such modules whose configuration could not be read on
	// one side, saying why: nothing says the download leaves it as it is,
	// so it is refused, --change-modules or not (fail closed).
	Unread []string `json:"modulesUnread,omitempty"`
	// Dropped are the data types and Add-On Instructions the controller has
	// that the project does not send, which the download takes away with
	// the project it replaces: "Add-On Instruction A, B", "data type C".
	Dropped []string `json:"definitionsDropped,omitempty"`
	// Repacked are the data types both sides have with the same members
	// that the download writes over with another layout: "Panel". Diffs
	// does not count them.
	Repacked []string `json:"typesRepacked,omitempty"`
	// Diffs are the logic differences, controller first; nil when they
	// were not worked out (they come after the build).
	Diffs []string `json:"diffs"`
	// ModuleIOKept are the module I/O tags (a connection's InputTag or
	// OutputTag) whose data the download keeps from the controller, never
	// the image the project's hardware file was exported with.
	ModuleIOKept []string `json:"moduleIOKept,omitempty"`
	// ModuleIONotKept are the I/O tags of modules the controller has too
	// whose data the download sends from the project, saying why it is
	// not the controller's: refused unless ChangeModules.
	ModuleIONotKept []string `json:"moduleIONotKept,omitempty"`
	// Values is what the download does with the tag values; nil with
	// ResetValues, or a controller with nothing to keep.
	Values *ValuePlan `json:"-"`
	// Token names this plan: a download sent with it is refused when the
	// controller no longer matches it.
	Token string `json:"token"`
	// Refused, on a build's plan, is why the download would be refused
	// before anything is sent ("" for none).
	Refused string `json:"refused,omitempty"`
	// FBD says the download is an FBD program's, built on the
	// controller's own project (fbddownload.go): its I/O modules never
	// change, and every value is kept as of the upload except Settings,
	// the stored settings the source states that the download changes.
	FBD      bool     `json:"fbd,omitempty"`
	Settings []string `json:"settings,omitempty"`
	// Recorded says the download is a recorded project's
	// (projectdownload.go): built on the controller's own project, uploaded
	// at UploadedAt, like an FBD program's, and its I/O modules never change.
	// Notes are its plan's own lines (what stays only on the controller, what
	// is not checked).
	// FromUpload names each tag the download starts at the value the
	// import's upload had (target.logix.definitions.tags), or at the
	// project's value though the import kept the upload's, with why.
	FromUpload []string  `json:"fromUpload,omitempty"`
	Recorded   bool      `json:"recorded,omitempty"`
	UploadedAt time.Time `json:"uploadedAt,omitempty"`
	Notes      []string  `json:"notes,omitempty"`
	// Unchecked, when set, is why an edit made on the controller after
	// its upload would not be seen before the download (no change
	// signal, or its first read failed): the person reads it before
	// typing the name.
	Unchecked string `json:"unchecked,omitempty"`
	// NotRechecked, when set, is why the agent does not compare the file
	// and the controller with the plan right before the download
	// (plancheck.go). Not in the token: the download says what was compared.
	NotRechecked string `json:"notRechecked,omitempty"`
	// who is the controller's identity, nil when it was not read.
	who *logixd.Identity
	// ByFlags is Options.ByFlags: the plan of a download confirmed by
	// flags says what target.logix.downloads allows. Not in the token: it
	// is the caller's, never the controller's, and the download reads it
	// again (confirm).
	ByFlags FlagDownloads `json:"-"`
	// checkedToken is the token this plan would have with its change
	// counters checked, when they are not: a confirmed token that matches
	// it was made checked, and confirm says so.
	checkedToken string
	// uncheckedToken is the token this plan would have with its change
	// counters not read, when they are: a confirmed token that matches it
	// was made NOT CHECKED, and confirm says so.
	uncheckedToken string
}

// Confirmation is what the person must type: the controller's own name,
// or, for a controller with no project, the project's.
func (p *DownloadPlan) Confirmation() string {
	if p.Empty || p.Controller == "" {
		return p.ProjectController
	}
	return p.Controller
}

// Lines is the plan in words, the same for the CLI and the editor.
func (p *DownloadPlan) Lines() []string {
	var out []string
	add := func(format string, a ...any) { out = append(out, fmt.Sprintf(format, a...)) }
	add("DOWNLOAD to %s at %s (plan %s)", p.Confirmation(), p.CommPath, p.Token)
	if p.Refused != "" {
		add("  REFUSED: %s", p.Refused)
	}
	if p.Empty {
		add("  controller: holds no project (a first download); the project is %s, %s rev %s", p.ProjectController, p.ProjectProcessor, p.ProjectRevision)
	} else {
		serial := p.Serial
		if serial == "" {
			serial = "not read"
			if p.SerialNote != "" {
				serial += " (" + p.SerialNote + ")"
			}
		}
		add("  controller: %s, %s rev %s, serial %s", p.Controller, p.Processor, p.Revision, serial)
		add("  project:    %s, %s rev %s", p.ProjectController, p.ProjectProcessor, p.ProjectRevision)
	}
	switch {
	case inRun(p.Mode):
		after := "it STAYS in Program mode afterwards"
		if p.RunAfter {
			after = "back to Run once the download is verified (--run-after)"
		}
		add("  mode: %s now → Program for the download → %s", p.Mode, after)
		add("  THE CONTROLLER STOPS: the logic stops scanning and every output goes to the state its module's configuration gives Program mode")
	case p.Mode == "":
		add("  mode: could not be read; a download needs Program mode, and the controller stays in Program afterwards")
	default:
		add("  mode: %s (stopped already); it stays in Program mode afterwards", p.Mode)
	}
	if p.Recorded {
		add("  built on the controller's own project, uploaded at %s (%s ago); every routine, tag and definition the plan does not send stays as that upload has it", p.UploadedAt.Format("15:04:05"), downloadClock().Sub(p.UploadedAt).Round(time.Second))
	}
	switch {
	case p.Recorded && len(p.Modules) == 0:
		add("  I/O modules: none besides the controller's own; this download never changes them")
	case p.Recorded:
		add("  I/O modules, unchanged by this download (outputs go to their Program-mode state): %s", strings.Join(p.Modules, "; "))
	case p.FBD && len(p.Modules) == 0:
		add("  I/O modules: none besides the controller's own; an FBD download never changes them")
	case p.FBD:
		add("  I/O modules, unchanged by an FBD download (outputs go to their Program-mode state): %s", strings.Join(p.Modules, "; "))
	case len(p.Modules) == 0:
		add("  I/O modules: none besides the controller's own")
	default:
		add("  I/O modules (outputs go to their Program-mode state): %s", strings.Join(p.Modules, "; "))
	}
	if len(p.Removed) > 0 {
		add("  REMOVED by the download (not in the project): %s", strings.Join(p.Removed, "; "))
	}
	if len(p.Dropped) > 0 {
		add("  DROPPED from the controller by the download (the project does not send them): %s", strings.Join(p.Dropped, "; "))
	}
	for _, c := range p.Changed {
		add("  CHANGED by the download, its configuration replaced with the project's (controller → project): %s", c)
	}
	for _, c := range p.Unread {
		add("  NOT READ, so it may be changed by the download: %s", c)
	}
	if len(p.Reset) > 0 {
		add("  RESET to Logix Designer's defaults by the download (embedded; it cannot be removed): %s", strings.Join(p.Reset, "; "))
	}
	if len(p.Added) > 0 {
		add("  added by the download: %s", strings.Join(p.Added, "; "))
	}
	if len(p.ModuleIOKept) > 0 {
		add("  module I/O data: %d kept from the controller, never the project's stored image: %s", len(p.ModuleIOKept), strings.Join(p.ModuleIOKept, "; "))
	}
	for _, n := range p.ModuleIONotKept {
		add("  module I/O data NOT kept, the project's image is sent: %s", n)
	}
	switch {
	case p.Recorded:
		add("  tag values: EVERY tag goes back to its value at that upload: what the process has moved since (totals, counts) is lost")
		for _, st := range p.Settings {
			add("    but this setting the project changes: %s", st)
		}
		add("  open connections (HMI, messages) drop during the download; going back to Run runs the prescan and first-scan logic")
	case p.FBD && len(p.Settings) == 0:
		add("  tag values: all kept as of the controller's upload")
	case p.FBD:
		add("  tag values: all kept as of the controller's upload, except these settings the source states:")
		for _, st := range p.Settings {
			add("    %s", st)
		}
	case p.ResetValues:
		add("  tag values: RESET, every tag starts at the project's value (--reset-values)")
	case p.Empty:
		add("  tag values: every tag starts at the project's value (nothing to keep)")
	case p.Values != nil:
		add("  tag values: %d kept from the controller", len(p.Values.Kept))
		for _, r := range p.Values.ByName {
			add("    %s", r)
		}
		for _, r := range p.Values.Reset {
			add("    reset to the project's value: %s", r)
		}
		for _, r := range p.Values.Fresh {
			add("    %s", r)
		}
		for _, r := range p.Values.Inputs {
			add("    set to the project's value: %s", r)
		}
		for _, r := range p.Values.InputsKept {
			add("    %s", r)
		}
		for _, r := range p.Values.Unsure {
			add("    %s", r)
		}
	}
	for _, l := range p.FromUpload {
		add("    %s", l)
	}
	for _, t := range p.Repacked {
		add("  data type %s: packed otherwise than on the controller, and the download writes the project's layout over it", t)
	}
	if p.Diffs != nil {
		add("  logic: %d difference(s) from what the controller runs", len(p.Diffs))
		for i, d := range p.Diffs {
			if i == 20 {
				add("    … and %d more", len(p.Diffs)-20)
				break
			}
			add("    %s", d)
		}
	}
	for _, n := range p.Notes {
		add("  %s", n)
	}
	switch p.ByFlags {
	case ByFlagsAllowed:
		add("  downloads confirmed by flags: allowed (target.logix.downloads)")
	case ByFlagsRefused:
		add("  downloads confirmed by flags: refused (target.logix.downloads)")
	}
	switch {
	case p.Empty:
	case p.Unchecked != "":
		add("  NOT CHECKED for edits since the upload: %s. An online edit made on the controller after its upload is replaced by the download", p.Unchecked)
	default:
		add("  edits since the upload: the controller's change counters are read again just before the download, and an online edit or a download made since refuses it, nothing sent")
	}
	if p.NotRechecked != "" {
		add(notRecheckedLine, p.NotRechecked)
	}
	return out
}

// notRecheckedLine is the plan's line on an agent that does not check it.
const notRecheckedLine = "  NOT CHECKED by this logixd right before the download, whether the file and the controller are still the plan's: %s"

// MismatchError refuses a download to a controller that is not the one
// the project is for: another project name, another processor type, or
// another unit than target.logix.serial pins; or an online edit to another
// unit than it was planned on ("planned"). Nothing was sent.
type MismatchError struct {
	What, Controller, Project string
	// Note says why the serial could not be checked.
	Note string
}

func (e *MismatchError) Error() string {
	if e.What == "planned" {
		if e.Note != "" {
			return fmt.Sprintf("it was planned on controller %s, and who the comm path reaches now could not be read (%s): nothing sent. Plan it again", e.Project, e.Note)
		}
		return fmt.Sprintf("it was planned on controller %s, and the comm path reaches %s now: this is another controller, nothing sent", e.Project, e.Controller)
	}
	if e.Note != "" {
		return fmt.Sprintf("target.logix.serial pins %s, but the controller's serial could not be read (%s): nothing sent; remove the pin to download without the check", e.Project, e.Note)
	}
	switch e.What {
	case "name":
		return fmt.Sprintf("the controller holds project %q, and this project is %q: a download would replace another project, so nothing was sent; if that is what you mean, set target.logix.controller to %q", e.Controller, e.Project, e.Controller)
	case "processor":
		return fmt.Sprintf("the controller is a %s, and this project is for a %s: nothing sent; set target.logix.processor to the controller's", e.Controller, e.Project)
	}
	return fmt.Sprintf("the controller's serial is %s, and target.logix.serial pins %s: this is another controller, nothing sent", e.Controller, e.Project)
}

// ModulesRemovedError refuses a download that would take I/O modules
// away from the controller: the project's hardware does not list them.
type ModulesRemovedError struct{ Modules []string }

func (e *ModulesRemovedError) Error() string {
	return fmt.Sprintf("the download would REMOVE %d I/O module(s) the controller has, because the project does not list them: %s. Nothing sent: list them in target.logix.hardware, or pass --remove-modules when you mean it", len(e.Modules), strings.Join(e.Modules, "; "))
}

// ModulesChangedError refuses a download that would replace the
// configuration of I/O modules the controller has with the project's
// (DownloadPlan.Changed): input filters, the outputs' Program and Fault
// mode states, RPIs. A download puts the controller in Program mode, so
// the outputs go to the Program mode states the new configuration gives.
type ModulesChangedError struct{ Modules []string }

func (e *ModulesChangedError) Error() string {
	return fmt.Sprintf("the download would CHANGE the configuration of %d I/O module(s) the controller has, replacing the controller's with the project's (controller → project): %s. Nothing sent: put the controller's configuration in target.logix.hardware (export the whole project from Logix Designer, its modules included, and re-run naut logix import), or, when the project's configuration is the one you mean, download with naut logix deploy --download --change-modules", len(e.Modules), strings.Join(e.Modules, " | "))
}

// ModuleIONotKeptError refuses a download that would send the project's
// I/O image for modules the controller has (DownloadPlan.ModuleIONotKept)
// instead of keeping the controller's: an old output image, from a
// hardware file exported earlier, over the controller's.
type ModuleIONotKeptError struct{ Tags []string }

func (e *ModuleIONotKeptError) Error() string {
	return fmt.Sprintf("the download would send the project's I/O image for %d module I/O tag(s) the controller has, instead of keeping the controller's: %s. Nothing sent: put the controller's modules in target.logix.hardware (export the whole project from Logix Designer and re-run naut logix import), or, when the project's image is the one you mean, download with naut logix deploy --download --change-modules", len(e.Tags), strings.Join(e.Tags, " | "))
}

// ModuleConfigUnreadError refuses a download when the configuration of a
// module both sides have could not be read (DownloadPlan.Unread): the
// plan cannot say whether the download changes it, so --change-modules,
// which says a change shown is meant, does not cover it.
type ModuleConfigUnreadError struct{ Modules []string }

func (e *ModuleConfigUnreadError) Error() string {
	return fmt.Sprintf("the configuration of %d I/O module(s) could not be read, so the plan cannot say whether the download changes it: %s. Nothing sent, --change-modules or not: report this with the controller's upload and the project's L5X (naut logix deploy --keep <dir>)", len(e.Modules), strings.Join(e.Modules, " | "))
}

// EmbeddedModuleResetError refuses a download whose project lacks the
// controller's embedded Discrete_IO module (DownloadPlan.Reset). Logix
// Designer cannot remove an embedded module: it adds it back when it
// imports the project, at its default configuration, so the download
// would replace the controller's own (input filters, the outputs' Program
// and Fault mode states). --remove-modules does not cover it, since that
// says "remove"; the only way on is the module in the project's hardware
// configuration.
type EmbeddedModuleResetError struct{ Modules []string }

func (e *EmbeddedModuleResetError) Error() string {
	return fmt.Sprintf("the download would RESET the controller's embedded I/O module %s to Logix Designer's default configuration, because the project does not list it: Logix Designer adds an embedded module the project lacks back at its defaults, over the controller's own configuration (input filters, the outputs' Program and Fault mode states). It cannot be removed, so --remove-modules does not cover it. Nothing sent: put the module in target.logix.hardware, by exporting the whole project from Logix Designer (its modules included) and re-running naut logix import, or by adding it to the hardware configuration by hand when its configuration is the one you mean", strings.Join(e.Modules, "; "))
}

// FlagDownloads is Options.ByFlags: whether a download is confirmed by
// flags, and if so what target.logix.downloads says.
type FlagDownloads int

const (
	// Unconfirmed is the zero value: a caller that does not say how its
	// download is confirmed. A download refuses it, nothing sent: the gate
	// fails closed, so a new caller that forgets ByFlags never downloads.
	Unconfirmed FlagDownloads = iota
	// Typed: the confirmation is a name a person typed at a prompt (the
	// editor), set explicitly.
	Typed
	// ByFlagsRefused: confirmed by flags, and target.logix.downloads is
	// refused or absent.
	ByFlagsRefused
	// ByFlagsAllowed: confirmed by flags, and target.logix.downloads is
	// allowed.
	ByFlagsAllowed
	// TypedRefused: a name a person typed in the editor, and
	// target.logix.downloads is refused or absent (#1795). naut logix
	// serve refuses such a download before it starts; this is the
	// backstop.
	TypedRefused
)

// FlagDownloadsRefusedError refuses a download confirmed by flags to a
// target whose target.logix.downloads is not allowed. The plan was
// printed; nothing was sent. The editor's download and its Run button
// (naut logix serve) are refused by the same setting (#1795): Editor
// says the download came from the editor, Run that it is the Run button.
// From the editor, Agent and WantAgent say the setting does allow it but
// the editor reaches the controller through another logixd (Agent) than
// the manifest's target.logix.agent (WantAgent), which the opt-in covers;
// both are printed without credentials, query or fragment. With Run,
// NowCommPath says the manifest names another controller now than the
// download the Run button follows (CommPath).
type FlagDownloadsRefusedError struct {
	Controller, CommPath string
	Editor, Run          bool
	Agent, WantAgent     string
	NowCommPath          string
}

func (e *FlagDownloadsRefusedError) Error() string {
	what := "a download from the editor"
	if e.Run {
		what = "a mode change from the editor"
	}
	switch {
	case e.WantAgent != "":
		return fmt.Sprintf("refusing %s through the logixd at %s: target.logix.agent is %s, and target.logix.downloads covers the controller behind that logixd only "+
			"(naut logix serve's --agent or $NAUTILUS_LOGIXD_URL name another); nothing sent", what, logixd.BareURL(e.Agent), logixd.BareURL(e.WantAgent))
	case e.Run && e.NowCommPath != "":
		return fmt.Sprintf("refusing to put %s at %s in Run from the editor: target.logix.comm-path is %s now, and the Run button only follows the download it was offered after; nothing sent. "+
			"Use naut logix mode to change the mode of the controller the manifest names", e.Controller, e.CommPath, e.NowCommPath)
	case e.Run:
		return fmt.Sprintf("refusing to put %s at %s in Run from the editor: target.logix.downloads is not allowed (the default is refused); nothing sent. "+
			"Set target.logix.downloads: allowed in the project's nautilus.yaml to let the editor change the controller's mode", e.Controller, e.CommPath)
	case e.Editor:
		return fmt.Sprintf("refusing a download from the editor of %s at %s: target.logix.downloads is not allowed (the default is refused); nothing sent. "+
			"To let the editor download to this controller, set target.logix.downloads: allowed in the project's nautilus.yaml; every other check still applies", e.Controller, e.CommPath)
	}
	return fmt.Sprintf("refusing a download confirmed by flags of %s at %s: target.logix.downloads is not allowed (the default is refused); nothing sent. "+
		"To let a script or pipeline download to this controller, set target.logix.downloads: allowed in the project's manifest; every other check still applies", e.Controller, e.CommPath)
}

// UnconfirmedError refuses a download whose caller did not say how it
// was confirmed (Options.ByFlags left at its zero value): a caller's bug,
// never a person's, and refused rather than read as either.
type UnconfirmedError struct{}

func (e *UnconfirmedError) Error() string {
	return "refusing a download whose caller does not say how it was confirmed (deploy.Options.ByFlags is unset); nothing sent"
}

// LoudLine is what a download confirmed by flags prints just before the
// controller is changed: which controller, where, and through which
// logixd.
func LoudLine(controller, commPath, agent string) string {
	return fmt.Sprintf("DOWNLOAD CONFIRMED BY FLAGS of %s at %s via %s (target.logix.downloads: allowed)", controller, commPath, logixd.BareURL(agent))
}

// ConfirmError refuses a download whose typed confirmation is missing or
// is not the controller's name.
type ConfirmError struct {
	Want, Got string
	Mode      string
	// ByFlags: the download is confirmed by flags, which always need the
	// name, whatever the controller's mode.
	ByFlags bool
}

func (e *ConfirmError) Error() string {
	if e.Got == "" && e.ByFlags {
		return fmt.Sprintf("a download confirmed by flags needs the controller's name typed: --confirm %s; nothing sent", e.Want)
	}
	if e.Got == "" {
		return fmt.Sprintf("the controller is in %s mode, and a download stops it: type its name to confirm (--confirm %s); nothing sent", e.Mode, e.Want)
	}
	return fmt.Sprintf("the confirmation %q is not the controller's name %q: nothing sent", e.Got, e.Want)
}

// planFirst is why a download confirmed by flags without its plan's token
// is refused. Two runs, always: what goes is a plan an earlier run printed.
const planFirst = "plan first: `naut logix deploy --download` without --yes prints the plan and sends nothing, and the command it ends with confirms that plan by its token (--plan)"

// PlanFirstError refuses a download confirmed by flags that names no plan
// (Options.Plan): nobody read the one it would go on. Nothing was sent.
type PlanFirstError struct{}

func (e *PlanFirstError) Error() string { return "download refused, nothing sent: " + planFirst }

// PlanChangedError refuses a download whose confirmed plan no longer
// describes the controller.
type PlanChangedError struct{ Confirmed, Now string }

func (e *PlanChangedError) Error() string {
	return fmt.Sprintf("the controller changed since the plan you confirmed (plan %s, now %s): its logic, I/O, tags or identity are not what you reviewed. Nothing sent: review the new plan and confirm again", e.Confirmed, e.Now)
}

// PlanUncheckedError refuses a download whose confirmed plan said NOT
// CHECKED for edits since the upload, on a run that reads the change
// counters: the plan was made without them, so it never described the
// guarded download. Nothing was sent.
type PlanUncheckedError struct{}

func (e *PlanUncheckedError) Error() string {
	return "the plan was confirmed as NOT CHECKED for edits since the upload, and this run reads the controller's change counters: nothing sent; plan again, and confirm a plan that is checked"
}

// KeyswitchError says the controller did not leave Run when asked for
// Program mode: its keyswitch is in RUN (or something holds it there).
// Nothing was downloaded, and the controller still runs.
type KeyswitchError struct {
	Mode string
	Err  error
}

func (e *KeyswitchError) Error() string {
	msg := "asked for Program mode, the controller stayed in " + e.Mode + ": is its keyswitch in RUN? Turn it to REM or PROG. Nothing was downloaded, and the controller still runs"
	if e.Err != nil {
		msg += " (" + e.Err.Error() + ")"
	}
	return msg
}

func (e *KeyswitchError) Unwrap() error { return e.Err }

// RunAfterError refuses --run-after for a controller that was not
// running: nautilus puts it back in Run only when it was in Run before.
type RunAfterError struct{ Mode string }

func (e *RunAfterError) Error() string {
	mode := e.Mode
	if mode == "" {
		mode = "a mode that could not be read"
	}
	return fmt.Sprintf("--run-after: the controller is in %s now, and nautilus puts a controller back in Run only when it was running before the download; nothing sent", mode)
}

// moduleLabel names a module for the plan.
func moduleLabel(m *l5x.Module) string {
	where := m.Slot()
	switch {
	case where == "":
	case strings.Contains(where, "."):
		where = ", at " + where
	default:
		where = ", slot " + where
	}
	parent := ""
	if m.ParentModule != "" && m.ParentModule != "Local" {
		parent = " under " + m.ParentModule
	}
	return fmt.Sprintf("%s (%s%s%s)", m.Name, m.CatalogNumber, where, parent)
}

// ioModules are a project's modules other than the controller's own.
func ioModules(f *l5x.File) map[string]*l5x.Module {
	out := map[string]*l5x.Module{}
	if f == nil || f.Controller == nil {
		return out
	}
	for _, m := range f.Controller.Modules {
		if m.Name != "Local" {
			out[strings.ToLower(m.Name)] = m
		}
	}
	return out
}

// moduleKey is what makes two modules the same for the plan: the name,
// the catalog number and where it sits.
func moduleKey(m *l5x.Module) string {
	return strings.ToLower(strings.Join([]string{m.Name, m.CatalogNumber, m.ParentModule, m.Slot()}, "|"))
}

// configChanges are the modules (keys, the same identity on both sides)
// whose configuration the download changes, as DownloadPlan.Changed. It
// compares the controller's upload with the writer's L5X, what is sent,
// through logix/diff's own reading of a module's configuration. Fail
// closed: a configuration that cannot be read on either side is in
// unread, saying why, never unchanged. An FBD download (no genRaw)
// changes no module.
func configChanges(in planInput, have map[string]*l5x.Module, same []string) (changed, unread []string) {
	if in.genRaw == nil || in.empty || len(same) == 0 {
		return nil, nil
	}
	hc, herr := diff.ModuleConfigs(in.beforeRaw)
	wc, werr := diff.ModuleConfigs(in.genRaw)
	for _, k := range same {
		label := moduleLabel(have[k])
		var h, w *diff.ModuleConfig
		if herr == nil {
			h = hc[k]
		}
		if werr == nil {
			w = wc[k]
		}
		switch {
		case herr != nil:
			unread = append(unread, fmt.Sprintf("%s: the controller's configuration could not be read (%v)", label, herr))
		case werr != nil:
			unread = append(unread, fmt.Sprintf("%s: the project's configuration could not be read (%v)", label, werr))
		case h == nil:
			unread = append(unread, label+": the controller's configuration could not be read (no such module in its L5X)")
		case w == nil:
			unread = append(unread, label+": the project's configuration could not be read (no such module in its L5X)")
		default:
			if d := diff.ConfigChanges(h, w); len(d) > 0 {
				changed = append(changed, label+": "+strings.Join(d, "; "))
			}
		}
	}
	return changed, unread
}

// moduleConfigsForToken are the controller's modules' configurations as
// the plan's token covers them; an upload that cannot be read is its
// error, so it stays the same only while it stays unreadable.
func moduleConfigsForToken(raw []byte) map[string]string {
	out := map[string]string{}
	if raw == nil {
		return out
	}
	cs, err := diff.ModuleConfigs(raw)
	if err != nil {
		out[""] = "unreadable: " + err.Error()
		return out
	}
	for k, c := range cs {
		sum := sha256.Sum256([]byte(c.Canon))
		out[k] = hex.EncodeToString(sum[:8])
	}
	return out
}

// planInput is what a plan is made of.
type planInput struct {
	o       Options
	written string    // the project's L5X before values are kept: source and manifest
	gen     *l5x.File // what the download sends
	before  *l5x.File // the controller's upload
	// genRaw and beforeRaw are gen's and before's L5X, for the modules'
	// configuration; nil for an FBD download, which changes no module.
	genRaw, beforeRaw []byte
	// sent are the documents the download sends when they are not genRaw
	// alone: the skeleton and the program of a download in two steps.
	sent [][]byte
	// moduleIO are the module I/O tags whose data is kept (Report.ModuleIO).
	moduleIO, moduleIONotKept []string
	empty                     bool // the controller holds no project
	mode                      string
	serial                    string
	note                      string
	values                    *ValuePlan
	resetsV                   bool
	// checked says the change counters were read and are the comm path
	// controller's; unchecked is why not.
	checked   bool
	unchecked string
	// who is the identity serial comes from; notRechecked is checksPlan's.
	who          *logixd.Identity
	notRechecked string
}

// makePlan works out the plan and its token. It refuses nothing; check
// does.
func makePlan(in planInput) *DownloadPlan {
	t := in.o.Target
	p := &DownloadPlan{
		CommPath: t.CommPath, Mode: in.mode, Empty: in.empty,
		Serial: in.serial, SerialNote: in.note, who: in.who, NotRechecked: in.notRechecked,
		ProgramMode: in.o.ProgramMode, ResetValues: in.o.ResetValues, RemoveModules: in.o.RemoveModules, ChangeModules: in.o.ChangeModules, RunAfter: in.o.RunAfter,
		Values: in.values, ByFlags: in.o.ByFlags, ModuleIOKept: in.moduleIO, ModuleIONotKept: in.moduleIONotKept,
	}
	sent := in.sent
	if sent == nil && in.genRaw != nil {
		sent = [][]byte{in.genRaw}
	}
	p.FromUpload = keptLines(t.Definitions, sent, in.values, in.empty || in.o.ResetValues)
	if g := in.gen.Controller; g != nil {
		p.ProjectController, p.ProjectProcessor = g.Name, g.ProcessorType
		p.ProjectRevision = strings.Trim(g.MajorRev+"."+g.MinorRev, ".")
	}
	if c := in.before.Controller; c != nil && !in.empty {
		p.Controller, p.Processor = c.Name, c.ProcessorType
		p.Revision = strings.Trim(c.MajorRev+"."+c.MinorRev, ".")
	}
	// An FBD or a recorded project's download is built on the controller's
	// own project and sends no whole document (genRaw is nil): it keeps
	// every definition it does not send.
	if !in.empty && in.genRaw != nil {
		p.Dropped = droppedDefinitions(in.before, in.gen)
		p.Repacked = repackedTypes(in.before, in.gen)
	}
	have, want := ioModules(in.before), ioModules(in.gen)
	var keys, same []string
	for k := range have {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		m := have[k]
		p.Modules = append(p.Modules, moduleLabel(m))
		if _, ok := want[k]; !ok && writer.IsEmbeddedDiscreteIO(m) {
			p.Reset = append(p.Reset, moduleLabel(m))
			continue
		}
		if w, ok := want[k]; !ok || moduleKey(w) != moduleKey(m) {
			p.Removed = append(p.Removed, moduleLabel(m))
		} else {
			same = append(same, k)
		}
	}
	p.Changed, p.Unread = configChanges(in, have, same)
	keys = keys[:0]
	for k := range want {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		w := want[k]
		if h, ok := have[k]; !ok || moduleKey(h) != moduleKey(w) {
			p.Added = append(p.Added, moduleLabel(w))
		}
	}
	p.Unchecked = in.unchecked
	p.Token = planToken(in, p)
	if !in.checked {
		c := in
		c.checked = true
		p.checkedToken = planToken(c, p)
	} else {
		c := in
		c.checked = false
		p.uncheckedToken = planToken(c, p)
	}
	return p
}

// planToken hashes what the plan rests on: no tag's value but those the
// download replaces for a reason of its own (Inputs).
func planToken(in planInput, p *DownloadPlan) string {
	var mods []string
	for _, m := range ioModules(in.before) {
		mods = append(mods, moduleKey(m)+"|"+m.Vendor+"|"+m.ProductType+"|"+m.ProductCode+"|"+m.Major+"."+m.Minor)
	}
	sort.Strings(mods)
	t := in.o.Target
	doc := struct {
		Logic                      tokenLogic
		Modules                    []string
		ModuleConfigs              map[string]string
		ModuleIONotKept            []string
		Controller, Processor, Rev string
		Serial                     string
		Empty                      bool
		Written                    string
		Program, Routine, CommPath string
		ResetValues, RemoveModules bool
		ChangeModules              bool
		// Running is the controller's state the plan was made on (run,
		// stopped, or unread): a plan that said "stopped already" never
		// confirms a download that would stop it. RunAfter changes what
		// the download ends with.
		Running  string
		RunAfter bool
		// Inputs are the plan's lines on inputs an old rung's literal set
		// (ValuePlan.Inputs): the download replaces those values, so one
		// written since the plan makes it another plan. A value that stays
		// is in no token, as any other.
		Inputs []string `json:",omitempty"`
		// Checked: a plan that said the counters are read again before
		// the download never confirms one that cannot read them.
		Checked bool
	}{
		Logic: logicForToken(in.before), Modules: mods, ModuleConfigs: moduleConfigsForToken(in.beforeRaw), ModuleIONotKept: in.moduleIONotKept,
		Controller: p.Controller, Processor: p.Processor, Rev: p.Revision, Serial: p.Serial, Empty: in.empty,
		Written: in.written, Program: t.Program, Routine: t.Routine, CommPath: t.CommPath,
		ResetValues: in.o.ResetValues, RemoveModules: in.o.RemoveModules, ChangeModules: in.o.ChangeModules,
		Running: runState(in.mode), RunAfter: in.o.RunAfter,
		Checked: in.checked,
	}
	if in.values != nil && !in.o.ResetValues {
		doc.Inputs = in.values.Inputs
	}
	raw, _ := json.Marshal(doc) // maps marshal in key order
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}

// runState is a mode as the plan's token sees it: whether the download
// would stop a running controller.
func runState(mode string) string {
	switch {
	case inRun(mode):
		return "run"
	case strings.TrimSpace(mode) == "":
		return "unread"
	}
	return "stopped"
}

// tokenLogic is the controller's logic as the plan's token covers it:
// LogicOf without where things sit in the export (a rung's line), plus the
// definitions LogicOf leaves out (a UDT's members, an Add-On
// Instruction's parameters, locals and revision).
type tokenLogic struct {
	Tags     map[string]string
	Routines map[string]tokenRoutine
	Types    map[string][]string
	AOIs     map[string][]string
}

type tokenRoutine struct {
	Type      string
	Rungs     []string // type, text and comment, in order
	Text, FBD string
}

func logicForToken(f *l5x.File) tokenLogic {
	lg := l5x.LogicOf(f)
	t := tokenLogic{Tags: lg.Tags, Routines: map[string]tokenRoutine{}, Types: map[string][]string{}, AOIs: map[string][]string{}}
	for k, r := range lg.Routines {
		tr := tokenRoutine{Type: r.Type, Text: r.Text, FBD: r.FBD}
		for _, g := range r.Rungs {
			tr.Rungs = append(tr.Rungs, g.Type+"\x00"+g.Text+"\x00"+g.Comment)
		}
		t.Routines[k] = tr
	}
	if f == nil || f.Controller == nil {
		return t
	}
	for _, d := range f.Controller.DataTypes {
		var ms []string
		for _, m := range d.Members {
			ms = append(ms, fmt.Sprintf("%s|%s|%d|%t|%s|%d", m.Name, m.DataType, m.Dimension, m.Hidden, m.Target, m.BitNumber))
		}
		t.Types[d.Name] = ms
	}
	for _, a := range f.Controller.AOIs {
		ds := []string{"rev " + a.Revision}
		for _, p := range a.Parameters {
			ds = append(ds, fmt.Sprintf("param %s|%s|%d|%s|%s|%t", p.Name, p.DataType, p.Dimension, p.Usage, p.TagType, p.Required))
		}
		for _, l := range a.LocalTags {
			ds = append(ds, fmt.Sprintf("local %s|%s|%s", l.Name, l.DataType, l.Dimensions))
		}
		t.AOIs[a.Name] = ds
	}
	return t
}

// ModeChangedError refuses a download whose controller left the state
// its plan was made on (running, or stopped) before anything was sent:
// stopped since, it would be downloaded and put back in Run (--run-after)
// on a plan that never said so; running since, it would be stopped on a
// plan that said it was stopped already.
type ModeChangedError struct{ Plan, Now string }

func (e *ModeChangedError) Error() string {
	now := e.Now
	if now == "" {
		now = "a mode that could not be read"
	}
	if e.Plan == "" {
		return fmt.Sprintf("the plan could not read the controller's mode, and it is in %s now: nothing sent; plan again and confirm what it says", now)
	}
	return fmt.Sprintf("the controller was in %s mode for the plan and is in %s now: nothing sent; plan again and confirm what it says", e.Plan, now)
}

// modeMoved refuses a download whose controller left its plan's state.
// One made on an unread mode did not know that the download stops a running
// controller: it holds only while that controller is stopped, or still unread.
func modeMoved(plan, now string) error {
	if runState(plan) == runState(now) || runState(plan) == "unread" && !inRun(now) {
		return nil
	}
	return &ModeChangedError{Plan: plan, Now: now}
}

// check refuses a plan the download must not go ahead with, whoever
// confirms it. Called before anything is built or sent; a build reports
// it as the plan's Refused.
func (p *DownloadPlan) check(o Options) error {
	if !p.Empty {
		if !strings.EqualFold(p.Controller, p.ProjectController) {
			return &MismatchError{What: "name", Controller: p.Controller, Project: p.ProjectController}
		}
		if p.ProjectProcessor != "" && p.Processor != "" && !strings.EqualFold(p.Processor, p.ProjectProcessor) {
			return &MismatchError{What: "processor", Controller: p.Processor, Project: p.ProjectProcessor}
		}
	}
	if err := serialPinned(o.Target.Serial, p.Serial, p.SerialNote); err != nil {
		return err
	}
	if len(p.Reset) > 0 {
		return &EmbeddedModuleResetError{Modules: p.Reset}
	}
	if len(p.Removed) > 0 && !o.RemoveModules {
		return &ModulesRemovedError{Modules: p.Removed}
	}
	if len(p.Unread) > 0 {
		return &ModuleConfigUnreadError{Modules: p.Unread}
	}
	if len(p.Changed) > 0 && !o.ChangeModules {
		return &ModulesChangedError{Modules: p.Changed}
	}
	if len(p.ModuleIONotKept) > 0 && !o.ChangeModules {
		return &ModuleIONotKeptError{Tags: p.ModuleIONotKept}
	}
	if o.RunAfter && !inRun(p.Mode) {
		return &RunAfterError{Mode: p.Mode}
	}
	return nil
}

// CheckConfirmation is confirm for a caller that holds a build's plan: why
// a download of it confirmed as o says would be refused, nil for none.
func (p *DownloadPlan) CheckConfirmation(o Options) error { return p.confirm(o) }

// confirm refuses a download whose typed confirmation or reviewed plan
// does not match, or, confirmed by flags, names no plan.
func (p *DownloadPlan) confirm(o Options) error {
	want := p.Confirmation()
	switch o.ByFlags {
	case Typed, ByFlagsAllowed:
	case Unconfirmed:
		return &UnconfirmedError{}
	case TypedRefused:
		return &FlagDownloadsRefusedError{Controller: want, CommPath: p.CommPath, Editor: true}
	default: // ByFlagsRefused, and any value this switch does not know
		return &FlagDownloadsRefusedError{Controller: want, CommPath: p.CommPath}
	}
	switch {
	case o.Confirm == "" && o.ByFlags == ByFlagsAllowed:
		return &ConfirmError{Want: want, ByFlags: true}
	case o.Confirm != "" && o.Confirm != want:
		return &ConfirmError{Want: want, Got: o.Confirm}
	case o.Confirm == "" && o.ProgramMode && (inRun(p.Mode) || p.Mode == "") && !p.Empty:
		mode := p.Mode
		if mode == "" {
			mode = "an unread"
		}
		return &ConfirmError{Want: want, Mode: mode}
	}
	if o.Plan == "" && o.ByFlags == ByFlagsAllowed {
		return &PlanFirstError{}
	}
	if o.Plan != "" && o.Plan != p.Token {
		if p.checkedToken != "" && o.Plan == p.checkedToken {
			return &ControllerChangedError{Unchecked: p.Unchecked}
		}
		if p.uncheckedToken != "" && o.Plan == p.uncheckedToken {
			return &PlanUncheckedError{}
		}
		return &PlanChangedError{Confirmed: o.Plan, Now: p.Token}
	}
	return nil
}

// serialPinned is why a controller whose serial reads as serial ("" when
// it could not be read, note saying why) is not the unit pin
// (target.logix.serial) names; nil lets it go, and an empty pin.
func serialPinned(pin, serial, note string) error {
	pin = strings.TrimSpace(pin)
	if pin == "" {
		return nil
	}
	want, err := parseSerial(pin)
	if err != nil {
		return fmt.Errorf("target.logix.serial %q: %w", pin, err)
	}
	if serial == "" {
		return &MismatchError{What: "serial", Project: pin, Note: note}
	}
	if got, _ := parseSerial(serial); got != want {
		return &MismatchError{What: "serial", Controller: serial, Project: pin}
	}
	return nil
}

// CheckSerial asks the controller at commPath who it is and refuses it
// unless its serial is the one pin (target.logix.serial) names; an empty
// pin checks nothing. A serial that cannot be read is refused, never
// ignored: the same check a download's plan makes.
func CheckSerial(ctx context.Context, c *logixd.Client, commPath, pin string) error {
	if strings.TrimSpace(pin) == "" {
		return nil
	}
	id, note := readIdentity(ctx, c, commPath)
	serial := ""
	if id != nil {
		serial = formatSerial(id.Serial)
	}
	return serialPinned(pin, serial, note)
}

// parseSerial reads a serial number as Logix shows it (16#00C0_FFEE),
// as hex (0x00c0ffee) or as decimal.
func parseSerial(s string) (uint32, error) {
	s = strings.ReplaceAll(strings.TrimSpace(s), "_", "")
	base := 10
	switch {
	case strings.HasPrefix(s, "16#"):
		s, base = s[3:], 16
	case strings.HasPrefix(strings.ToLower(s), "0x"):
		s, base = s[2:], 16
	}
	n, err := strconv.ParseUint(s, base, 32)
	if err != nil {
		return 0, fmt.Errorf("not a serial number (16#00C0_FFEE, 0x00C0FFEE or decimal)")
	}
	return uint32(n), nil
}

// formatSerial is Logix's spelling of a serial number.
func formatSerial(n uint32) string {
	h := fmt.Sprintf("%08X", n)
	return "16#" + h[:4] + "_" + h[4:]
}

// readIdentity asks the comm path's controller who it is, or says why
// it cannot (nil, note). A path that ends at the controller's own address
// (a CompactLogix 5380, an Echo emulator: `driver\address`) asks with
// ListIdentity. A routed path (`AB_ETH-1\10.0.0.5\Backplane\2`) asks
// the controller at its END with route-identity (#1762): ListIdentity
// there would answer for the bridge. Either way the answer must be a
// controller (device type 14). Everything that is not a clean answer
// fails closed: an older agent, a refused path, no reply, a failed route
// or a CIP error leave the identity unread, so the change counters are
// not used.
func readIdentity(ctx context.Context, c *logixd.Client, commPath string) (*logixd.Identity, string) {
	parts := strings.Split(strings.Trim(commPath, `\`), `\`)
	var (
		a    logixd.Answer
		err  error
		what = "ListIdentity"
	)
	if len(parts) == 2 {
		a, err = c.ListIdentity(ctx, parts[1])
	} else {
		what = "route-identity"
		a, err = c.RouteIdentity(ctx, commPath)
		if logixd.NoIdentityRoute(err) {
			return nil, "the comm path goes through " + firstHop(parts) + " to the controller, and this logixd cannot ask past the first hop (it predates POST /v1/route-identity; update it)"
		}
	}
	if err != nil {
		return nil, what + ": " + err.Error()
	}
	if a.Identity == nil {
		why := a.Why
		if why == "" {
			why = "no answer"
		}
		return nil, what + ": " + why
	}
	if a.Identity.DeviceType != logixd.DeviceTypeController {
		return nil, fmt.Sprintf("the device at %s answers as %s (device type %d), not a controller", commPath, a.Identity.ProductName, a.Identity.DeviceType)
	}
	return a.Identity, ""
}

func firstHop(parts []string) string {
	if len(parts) > 1 {
		return parts[1]
	}
	return "a bridge"
}

// droppedDefinitions are the user-defined types and Add-On Instructions the
// controller has (before) that the project's download sends none of (gen), by
// kind, in the controller's order: a type only another dropped definition
// uses is dropped too, and so is a string type.
func droppedDefinitions(before, gen *l5x.File) []string {
	if before == nil || before.Controller == nil || gen == nil || gen.Controller == nil {
		return nil
	}
	sent := map[string]bool{}
	for _, d := range writer.DefinitionsOf(gen.Controller) {
		sent[strings.ToLower(d.Name)] = true
	}
	var aois, types []string
	for _, d := range writer.DefinitionsOf(before.Controller) {
		switch {
		case sent[strings.ToLower(d.Name)]:
		case d.AOI:
			aois = append(aois, d.Name)
		default:
			types = append(types, d.Name)
		}
	}
	var out []string
	if len(aois) > 0 {
		out = append(out, "Add-On Instruction "+strings.Join(aois, ", "))
	}
	if len(types) > 0 {
		out = append(out, "data type "+strings.Join(types, ", "))
	}
	return out
}
