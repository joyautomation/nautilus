package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"time"

	"github.com/joyautomation/nautilus/auth"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/internal/stproject"
	"github.com/joyautomation/nautilus/logix/deploy"
	"github.com/joyautomation/nautilus/logix/logixd"
	"github.com/joyautomation/nautilus/logix/writer"
	"github.com/joyautomation/nautilus/runtime"
)

const logixDeployUsage = `naut logix deploy — put a nautilus ladder program on a Logix controller

Usage:
  naut logix deploy [flags] [project-dir]

Reads the project's nautilus.yaml (target: logix), writes its task program
as a Logix L5X project, imports and builds it with the Studio 5000 SDK
through logixd, and then — on request — puts it on the controller:

  (no flag)    Build only, and say whether the running controller could
               take the change as an online edit or needs a download.
               For a project that records its Logix programs
               (target.logix.programs): upload the controller, list what
               --online would send, what it would not and why, and send
               nothing. --routine and --overwrite count here too.
  --online     ONLINE EDIT: replace the routine's rungs in the running
               program and finalize them, keeping the controller in its
               mode. Refused when the tag set changed, because an online
               edit cannot create tags. An FBD program (.fbd) goes as an
               online import of the routine target.logix names, and is
               refused when it names a tag the controller lacks (a block
               the edit adds included), when a stored setting it states
               differs from the controller's, or when it is an import
               that did not carry every sheet. Needs
               target.logix.writes: allowed in the manifest (the default
               is refused: exit 4, nothing sent), at the target's
               comm-path and, when it sets target.logix.agent, through
               that logixd.
               A project that records its Logix programs
               (target.logix.programs) sends ONE routine: the one it
               changed, or the one --routine names. The plan lists what
               else differs, and who changed a routine is told by
               logix-base.json, as in naut logix write --onto. Before the
               import the edit is noted there. A routine that was sent
               before, when the controller holds the version from before
               that, goes only with --overwrite: somebody may have taken
               it back. It needs
               target.logix.host: nothing is sent when the controller's
               change counters cannot be read, or moved since the upload.
               A timer's or counter's preset tuned on the controller (an
               HMI) is kept, and said in one line, while the source still
               holds the value logix-base.json recorded at the last
               verified download or online edit; changed in the source it
               needs a download, changed on both sides it is refused, and
               without a record any difference is refused. A verified
               download or online edit of a one-routine project records
               there the presets the controller holds at the project's
               value (commit it); one in doubt clears them.
  --download   DOWNLOAD: stops the controller and replaces its project.
               Without --yes it prints the PLAN and sends nothing: the
               controller's mode and what happens to it (Run → Program,
               and it stays in Program), its name, processor and serial,
               its I/O modules (every output goes to its Program-mode
               state) and any the download would remove, the tag values
               kept and reset, the logic differences, and a plan token.
               --yes goes, with the controller's name typed (--confirm
               NAME) and that token (--plan TOKEN), and only to a target
               whose manifest says target.logix.downloads: allowed:
               --yes is a download confirmed by flags (a script, a
               pipeline, a shell history), and the default is refused.
               Allowed, a loud line (DOWNLOAD CONFIRMED BY FLAGS) goes
               before anything is sent, naming the controller, its path and the logixd,
               and every check below still applies. It leaves an audit
               entry in the project's journal (audit.path, which it
               needs: without one, or with a journal it cannot write,
               it is refused, exit 4, nothing sent); the loud line names
               the entry and the journal. Refused (exit 4): a
               --comm-path that is not the target's, and, when the
               manifest sets target.logix.agent, a logixd (--agent or
               $NAUTILUS_LOGIXD_URL) that is not that one. A controller in Run
               also needs --program-mode. --plan TOKEN is the plan you
               read: the download is refused if the controller, the
               project or the options changed since. Without --plan,
               --yes sends nothing (exit 1); for a one-file project, with
               the name right and a plan that is not refused, it prints
               the plan and the command that confirms it.
               Refused before anything is sent: a controller holding
               another project (name) or another processor, a download
               that would remove an I/O module the project does not list
               (unless --remove-modules), a download that would replace
               the configuration (ConfigTag, RPI, connections) of an I/O
               module the controller has with the project's (unless
               --change-modules), a project that lacks the
               controller's embedded Discrete_IO module (Logix Designer
               adds it back at its defaults; --remove-modules does not
               cover it), a controller that stays in Run
               when asked for Program mode (its keyswitch), and, with
               target.logix.serial set, another unit. --run-after puts a
               controller that was in Run back in Run once the download
               is verified. Tag values are KEPT: the
               running controller is uploaded first and its values go into
               the project before the build, for every tag whose name,
               scope, type and dimensions are unchanged (a structure's or
               Add-On Instruction's definition too) and that is not a
               constant. A TIMER's or COUNTER's preset comes from the
               project; its accumulator is kept. An Add-On Instruction
               instance whose body's literal timer or counter presets
               changed keeps its parameters, and its locals start at the
               new definition (accumulators included). New tags and
               changed ones start at the project's values, and each
               changed one is reported. --reset-values starts every tag
               at the project's value instead.
               An FBD program's download is built on the controller's
               own project: its upload is copied, the routine imported
               into it, and that downloaded. Every value is kept as of
               the upload except the stored settings the source states
               (listed in the plan); I/O never changes. The built copy is
               read back first and the download refused, every difference
               named, on any change the plan does not list. Refused too:
               a controller with no project, --reset-values, a tag the
               routine retypes, a new tag of a type whose data is not
               measured yet, and a setting whose place in packed data is
               not known.

Every path ends with a verification: the controller's program is uploaded
again and its logic compared with what was sent (naut logix drift --logic).

Exit status: 0 done; 1 refused or failed, --yes without --plan included;
2 usage, or --download without --yes; 4 a download confirmed by flags that
target.logix.downloads does not allow, or aimed by --comm-path at another
controller or by --agent or $NAUTILUS_LOGIXD_URL at another logixd (nothing
sent).

Flags:
  --online, --download, --yes, --confirm, --plan, --program-mode,
  --reset-values, --remove-modules, --change-modules, --run-after
                as above
  --comm-path   FactoryTalk Linx path to the controller (default: the
                manifest's target.logix.comm-path)
  --agent       logixd URL (default: $NAUTILUS_LOGIXD_URL, then the
                manifest's target.logix.agent)
  --token       logixd bearer token (default: $NAUTILUS_LOGIXD_TOKEN)
  --keep DIR    keep the generated L5X, the built ACD and the controller's
                before/after uploads here
`

// logixProject is a manifest project with a Logix target, resolved to
// what a deploy needs: the program source and the target.
type logixProject struct {
	dir, program string
	source       string
	target       deploy.Target
	// definitions are the types and Add-On Instructions no program uses, as
	// a write of the whole project sends them (projectDefinitions); nil for
	// none, and for a project read one task or one file at a time.
	definitions *logixDefs
	// prints, when not nil, gets what the writer writes of each tag
	// (writer.Options.TagPrints).
	prints map[string]string
	// tags are the kept tags' data a render of one file of a recorded
	// project carries (target.logix.definitions.tags), nil for none.
	tags       *writer.Carried
	host       string
	slot, port int
	agent      string
	// auth is the manifest's auth: block, compiled; nil without one.
	auth *auth.Policy
	// tls is the manifest's server.tls, nil without one; stateDir and name
	// say where a self-signed one is kept (auth.state-dir, the project's).
	tls            *project.TLSConfig
	stateDir, name string
	// downloads is target.logix.downloads: allowed (DownloadsAllowed).
	downloads bool
	// writes is target.logix.writes: allowed (WritesAllowed).
	writes bool
	// audit is the manifest's audit: section, where a download confirmed
	// by flags records its entry (#1784); nil without one.
	audit *project.AuditConfig
}

// hardwareError is a target.logix.hardware file that cannot be read.
type hardwareError struct{ err error }

func (e *hardwareError) Error() string { return "target.logix.hardware: " + e.err.Error() }
func (e *hardwareError) Unwrap() error { return e.err }

// projectError is a target: logix project whose values cannot be written:
// `naut logix write` says so rather than write the program without the
// project's tags and initial values. (An instance's set: that cannot be
// nested: wirebind refuses every such shape when the manifest is read, so
// this is a guard, not a path a project that checks clean takes.)
type projectError struct{ err error }

func (e *projectError) Error() string { return e.err.Error() }
func (e *projectError) Unwrap() error { return e.err }

// loadLogixProject reads nautilus.yaml and the one task program the v1
// target takes.
func loadLogixProject(dir string) (*logixProject, error) {
	return loadLogixProjectTask(dir, 0, true)
}

// loadLogixProjectTask is loadLogixProject for the idx-th task's program;
// onlyOne false lets a project with several tasks be read one task at a
// time (naut logix diff renders each on its own).
func loadLogixProjectTask(dir string, idx int, onlyOne bool) (*logixProject, error) {
	m, err := project.ReadManifest(os.DirFS(dir), "")
	if err != nil {
		return nil, err
	}
	if m.Target == nil || m.Target.Logix == nil {
		return nil, fmt.Errorf("%s declares no target: logix section", filepath.Join(dir, project.ManifestName))
	}
	tgt := m.Target.Logix
	if onlyOne && len(tgt.Programs) > 0 {
		// Written as one task's program, the record's program would lose its
		// main routine and its other routines: refused until the writer
		// gives the program back whole.
		return nil, fmt.Errorf("%s: target.logix.programs records a Logix program of several routines, which this command does not handle yet (naut logix diff compares it, naut logix deploy --online sends one of its routines, and naut logix write --project DIR --onto UPLOAD.L5X -o OUT.L5X writes it onto the controller's export)", project.ManifestName)
	}
	if onlyOne && len(m.Tasks) != 1 {
		return nil, fmt.Errorf("the Logix v1 target takes exactly one task; %s declares %d", project.ManifestName, len(m.Tasks))
	}
	if probs := logixRecordProblems(dir, m); len(probs) > 0 {
		return nil, &projectError{fmt.Errorf("%s: %s", filepath.Join(dir, project.ManifestName), probs[0])}
	}
	if idx < 0 || idx >= len(m.Tasks) {
		return nil, fmt.Errorf("%s declares no task %d", project.ManifestName, idx+1)
	}
	task := m.Tasks[idx]
	p, err := loadLogixProjectFile(dir, m, task.Program, task.Scan)
	if err != nil || !onlyOne {
		return p, err
	}
	if p.definitions, err = projectDefinitions(dir, m); err != nil {
		return nil, err
	}
	p.target.Definitions = p.definitions.send()
	return p, nil
}

// loadLogixProjectFile is the Logix project for one program file of the
// manifest, scheduled at scan. A file target.logix.programs names is
// written under its Logix program and routine names. The caller has
// checked the record (logixRecordProblems).
func loadLogixProjectFile(dir string, m *project.Manifest, file string, scan project.Duration) (*logixProject, error) {
	tgt := m.Target.Logix
	program, routine := tgt.Program, tgt.Routine
	if rp, rr := tgt.ProgramOf(file); rp != nil {
		program, routine = rp.Name, rr.Name
	}
	progPath := filepath.Join(dir, filepath.FromSlash(file))
	if writer.Language(progPath) == "" {
		return nil, fmt.Errorf("%s: only ladder (.ld), structured text (.st) and FBD (.fbd) programs are in the Logix subset", progPath)
	}
	src, err := os.ReadFile(progPath)
	if err != nil {
		return nil, err
	}
	_, libs, _ := stproject.PreludeSources(progPath, nil)
	inits, descs, aliases := map[string]any{}, map[string]string{}, manifestAliases(m)
	tags, err := logixTagTypes(m)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Join(dir, project.ManifestName), err)
	}
	for _, tg := range m.Tags {
		if tg.Init != nil {
			inits[tg.Name] = tg.Init
		}
		if tg.Desc != "" {
			descs[tg.Name] = tg.Desc
		}
	}
	// A memory-only instance is a controller tag of its type, its set:
	// the tag's init: (Q15; a wired one was refused by logixTagTypes).
	// A Logix array starts at 0 (the writer refuses any other), so a set:
	// index is its position.
	defs, err := project.TagDefs(m)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Join(dir, project.ManifestName), err)
	}
	sets, err := instanceInits(defs, func(string, string) int { return 0 })
	if err != nil {
		return nil, &projectError{fmt.Errorf("%s: %w", filepath.Join(dir, project.ManifestName), err)}
	}
	for name, v := range sets {
		inits[name] = v
	}
	if bad := undeclaredControllerScoped(dir, m); len(bad) > 0 {
		return nil, &projectError{fmt.Errorf("%s: %s", filepath.Join(dir, project.ManifestName), undeclaredScopedMessage(bad[0]))}
	}
	var scoped []string
	for _, cs := range tgt.ControllerScoped {
		scoped = append(scoped, cs.Name)
		if cs.Desc != "" {
			descs[cs.Name] = cs.Desc
		}
	}
	var side writer.Side
	if tgt.Side != nil {
		side.Heartbeat = tgt.Side.Heartbeat
	}
	hw, err := logixHardware(dir, tgt)
	if err != nil {
		return nil, err
	}
	downloads, err := tgt.DownloadsAllowed()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Join(dir, project.ManifestName), err)
	}
	writes, err := tgt.WritesAllowed()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Join(dir, project.ManifestName), err)
	}
	period := int(time.Duration(scan) / time.Millisecond)
	if tgt.Continuous {
		period = 0
	}
	return &logixProject{
		dir: dir, program: progPath, source: string(src),
		target: deploy.Target{
			Controller: tgt.Controller, Processor: tgt.Processor, Revision: tgt.Revision,
			Program: program, Routine: routine, Task: tgt.Task,
			PeriodMs: period,
			CommPath: tgt.CommPath, Serial: tgt.Serial, Libs: libs, Inits: inits, Descs: descs, Aliases: aliases, LogixAttrs: manifestLogixAttrs(m), ProgramTags: manifestProgramTags(m), Tags: tags, Side: side,
			AllTags: tgt.AllTags, ControllerScoped: scoped, Hardware: hw, ControllerAttrs: tgt.ControllerAttributes,
			Channels: writerChannels(m.Channels), Messages: writerMessages(tgt.Messages),
			Language: writer.Language(progPath), Quiet: m.Check.TargetDisabled("logix"),
		},
		host: tgt.Host, slot: tgt.Slot, port: tgt.Port, agent: tgt.Agent,
		auth: m.AuthPolicy(),
		tls:  m.Server.TLS, stateDir: m.AuthStateDir(), name: m.Name,
		downloads: downloads,
		writes:    writes,
		audit:     m.Audit,
	}, nil
}

// writerChannels and writerMessages hand the manifest's channels: and
// target.logix.messages to the writer, for the MSG a READ or WRITE is
// written as.
func writerChannels(cs []project.ChannelConfig) []writer.Channel {
	var out []writer.Channel
	for _, c := range cs {
		out = append(out, writer.Channel{Name: c.Name, Type: c.Type, Host: c.Host, Slot: c.Slot, Port: c.Port})
	}
	return out
}

func writerMessages(ms []project.LogixMessage) []writer.Message {
	var out []writer.Message
	for _, m := range ms {
		out = append(out, writer.Message{Name: m.Name, ConnectedFlag: m.ConnectedFlag, CacheConnections: m.CacheConnections, ConnectionPath: m.ConnectionPath})
	}
	return out
}

func runLogixDeploy(args []string) (code int) {
	fs := flag.NewFlagSet("logix deploy", flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, logixDeployUsage) }
	agent, token, tokenFile := agentFlagsFile(fs)
	online := fs.Bool("online", false, "online edit of the running program")
	download := fs.Bool("download", false, "download: stops the controller")
	yes := fs.Bool("yes", false, "confirm a download")
	confirm := fs.String("confirm", "", "the controller's name, typed to confirm a download that stops it")
	planToken := fs.String("plan", "", "the token of the plan a download was reviewed on, which --yes needs: refused if the controller changed since")
	programMode := fs.Bool("program-mode", false, "put the controller in Program mode before a download")
	resetValues := fs.Bool("reset-values", false, "a download starts every tag at the project's value instead of keeping the controller's")
	removeModules := fs.Bool("remove-modules", false, "let a download remove I/O modules the project does not list")
	changeModules := fs.Bool("change-modules", false, "let a download replace the configuration of I/O modules the controller has with the project's")
	runAfter := fs.Bool("run-after", false, "put the controller back in Run once the download is verified (only if it was in Run)")
	commPath := fs.String("comm-path", "", "FactoryTalk Linx path to the controller")
	keep := fs.String("keep", "", "directory to keep artifacts in")
	routine := fs.String("routine", "", "with --online or its preview, the routine to send (PROGRAM/ROUTINE), in a project that records its Logix programs")
	var overwrite stringList
	fs.Var(&overwrite, "overwrite", "with --online, --download or the preview, send this routine although the project cannot tell who changed it (PROGRAM/ROUTINE)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 1 {
		fs.Usage()
		return 2
	}
	if *online && *download {
		fmt.Fprintln(os.Stderr, "naut logix deploy: --online and --download are alternatives")
		return 2
	}
	dir := "."
	if fs.NArg() == 1 {
		dir = fs.Arg(0)
	}
	typed := typedArgs{dir: fs.Arg(0), agent: *agent, tokenFile: *tokenFile, token: *token != "" && *tokenFile == ""}
	// A project that records its Logix programs sends one routine of them,
	// and without --online says which; --download sends all it changed.
	records := recordsPrograms(dir)
	recorded := !*download && records
	recordedDownload := *download && records
	if !records && (*routine != "" || len(overwrite) > 0) {
		fmt.Fprintln(os.Stderr, "naut logix deploy: --routine and --overwrite go with a project that records its Logix programs (target.logix.programs)")
		return 2
	}
	if recordedDownload && *routine != "" {
		fmt.Fprintln(os.Stderr, "naut logix deploy: --routine goes with --online or its preview: a download sends every routine the project changed")
		return 2
	}
	load := loadLogixProject
	var edit deploy.ProjectEdit
	var dl deploy.ProjectDownload
	if records {
		load = loadLogixRecord
	}
	p, err := load(dir)
	if err == nil && recorded {
		edit, err = logixProjectEdit("naut logix deploy", dir, *routine, overwrite, os.Stdout)
	}
	if err == nil && recordedDownload {
		dl, err = logixProjectDownload("naut logix deploy", dir, overwrite, os.Stdout)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "naut logix deploy:", err)
		return 2
	}
	// --yes is a download confirmed by flags: nothing reads a name a
	// person types here, so the manifest's opt-in decides (#1758), and no
	// flag widens it to a controller the manifest does not name.
	byFlags := *download && *yes
	// One the manifest allows leaves an audit entry (#1784): its journal
	// is opened first, and one that cannot be is a refusal, nothing sent.
	var rec *downloadAudit
	if byFlags && p.downloads {
		rec, err = openDownloadAudit(p.audit, filepath.Join(dir, project.ManifestName), "naut logix deploy --download", os.Getenv, os.Stderr)
		if err != nil {
			fmt.Fprintln(os.Stderr, "naut logix deploy: refusing a download confirmed by flags:", err)
			return 4
		}
		defer func() { rec.Close(code) }()
		rec.keepSecret(*token)
		rec.keepSecret(os.Getenv("NAUTILUS_LOGIXD_TOKEN"))
		rec.setTarget(p.target.Controller)
		rec.set(map[string]any{"commPath": p.target.CommPath, "confirm": *confirm, "plan": *planToken,
			"options": map[string]any{"programMode": *programMode, "resetValues": *resetValues, "removeModules": *removeModules, "changeModules": *changeModules, "runAfter": *runAfter}})
	}
	refuse := func(code int, format string, a ...any) int {
		msg := fmt.Sprintf(format, a...)
		fmt.Fprintln(os.Stderr, "naut logix deploy: "+msg)
		rec.Refused(msg)
		return code
	}
	if code := checkBeforeWrite("naut logix deploy", dir, "logix", "nothing written or downloaded"); code != 0 {
		rec.Refused("naut check found errors in the project")
		return code
	}
	// An online edit changes the program the controller runs: only one
	// target.logix.writes allows, at the comm path and through the logixd
	// the manifest names. Refused before the controller is read.
	// The preview asks it too, so that it promises nothing this refuses.
	var gate *deploy.WritesRefusedError
	if *online || recorded {
		eff := *agent
		if eff == "" && os.Getenv("NAUTILUS_LOGIXD_URL") == "" {
			eff = p.agent
		}
		effective := logixd.New(eff, "").BaseURL
		if gate = p.writeTarget().gate(*commPath, effective, false, ""); gate != nil && *online {
			fmt.Fprintln(os.Stderr, "naut logix deploy: "+gate.Error())
			journalWriteRefusal(p.writeTarget(), "naut logix deploy --online", actionLogixEdit, "",
				map[string]any{"commPath": p.target.CommPath, "askedCommPath": *commPath, "agent": agentURL(effective)}, gate.Error(), *token)
			return 4
		}
	}
	// An online edit the manifest allows leaves its pair in the project's
	// journal when it sets audit.path: opened first, so a journal that
	// refuses it costs nothing.
	var erec *downloadAudit
	if *online {
		erec, err = openOptionalAudit(p.audit, "naut logix deploy --online", actionLogixEdit, "an online edit", os.Getenv, os.Stderr)
		if err != nil {
			fmt.Fprintf(os.Stderr, "naut logix deploy: %s: %v\n", filepath.Join(dir, project.ManifestName), err)
			return 4
		}
		defer func() { erec.Close(code) }()
		erec.keepSecret(*token)
		erec.keepSecret(os.Getenv("NAUTILUS_LOGIXD_TOKEN"))
		erec.setTarget(p.target.Controller)
		erec.set(map[string]any{"commPath": p.target.CommPath})
		if len(overwrite) > 0 {
			erec.set(map[string]any{"overwrite": overwrite})
		}
	}
	if byFlags && *commPath != "" && !sameCommPath(*commPath, p.target.CommPath) {
		return refuse(4, "refusing a download confirmed by flags at --comm-path %s: target.logix.comm-path is %q, and target.logix.downloads covers that controller only; nothing sent", *commPath, p.target.CommPath)
	}
	// The manifest's spelling of a path the flag names too: what the
	// plan, the loud line and the agent see is the reviewed file's.
	if *commPath != "" && !sameCommPath(*commPath, p.target.CommPath) {
		p.target.CommPath = *commPath
	}
	if *agent == "" && os.Getenv("NAUTILUS_LOGIXD_URL") == "" {
		*agent = p.agent
	}
	// The same controller name and private address can sit behind two
	// logixds (two identical skids at two sites): a manifest that names
	// its logixd is the only one a download confirmed by flags goes
	// through, whatever --agent or the environment says.
	rec.set(map[string]any{"agent": agentURL(logixd.New(*agent, "").BaseURL)})
	erec.set(map[string]any{"agent": agentURL(logixd.New(*agent, "").BaseURL)})
	if byFlags {
		if msg := otherAgent(logixd.New(*agent, "").BaseURL, p.agent); msg != "" {
			return refuse(4, "%s", msg)
		}
	}
	if (*online || *download || recorded) && p.target.CommPath == "" {
		return refuse(2, "no comm path — set target.logix.comm-path or pass --comm-path")
	}
	if w := writer.LocalModuleWarning(p.target.Processor, p.target.Revision); w != "" && !records && p.target.Hardware == nil && !p.target.Quiet[writer.LocalModuleRule] {
		fmt.Fprintf(os.Stderr, "naut logix deploy: warning: %s [%s]\n", w, writer.LocalModuleRule)
	}
	mode := deploy.BuildOnly
	switch {
	case *online:
		mode = deploy.Online
	case *download:
		mode = deploy.Download
	}
	opts := deploy.Options{
		Client: logixd.New(*agent, *token), Target: p.target, Mode: mode, ProgramMode: *programMode, ResetValues: *resetValues,
		Confirm: *confirm, Plan: *planToken, RemoveModules: *removeModules, ChangeModules: *changeModules, RunAfter: *runAfter,
		RunCommand:   modeCommand(p.dir, typed, true),
		ModeCommand:  modeCommand(p.dir, typed, false),
		ByFlags:      flagDownloads(*download, p.downloads),
		Writes:       writesOf(p.writes),
		Log:          func(format string, a ...any) { fmt.Printf(format+"\n", a...) },
		ChangeSignal: sessionSignal(p),
	}
	opts.BeforeEdit = editHook(erec)
	if rec != nil {
		opts.BeforeDownload = func(rep *deploy.Report) (string, error) {
			rec.fromReport(rep)
			return rec.Intent()
		}
	}
	guard := &presetGuard{dir: dir}
	pulled := newDeployRecord(dir)
	notePulled := func(rep *deploy.Report, err error) {
		line, warning := pulled.settle(rep, err)
		if warning != "" {
			fmt.Fprintln(os.Stderr, "naut logix deploy: warning:", warning)
		}
		if line != "" {
			fmt.Println(line)
		}
	}
	if !records {
		opts.PresetBase = presetBaseOf(dir)
		// Last, after the audit record: the preset record is cleared
		// right before the send.
		opts.BeforeDownload, opts.BeforeEdit = guard.before(opts.BeforeDownload), guard.before(opts.BeforeEdit)
	}
	// Last of all: a serve of this project must know the change for ours.
	sent := &sentMark{CommPath: p.target.CommPath, Download: *download}
	opts.BeforeDownload, opts.BeforeEdit = sent.markBefore(dir, opts.BeforeDownload), sent.markBefore(dir, opts.BeforeEdit)
	// A recorded project's download refuses the missing token itself,
	// before its upload.
	noPlan := byFlags && *planToken == "" && !recordedDownload
	if *download && (!*yes || !p.downloads || noPlan) {
		// The plan first: what the download would do, built and compared,
		// nothing sent. Then the refusal, saying how to go on: without
		// --yes, confirmed by flags to a target that does not allow it
		// (exit 4, whatever else the plan would refuse), or confirmed by
		// flags without the token of a plan (exit 1). deploy.Run's own
		// gate is the backstop.
		opts.Mode, opts.Log = deploy.BuildOnly, func(string, ...any) {}
		opts.PresetBase = nil // a download sends the project's presets
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Minute)
		defer cancel()
		var rep *deploy.Report
		if recordedDownload {
			rep, err = deploy.RunProjectDownload(ctx, opts, dl)
		} else {
			rep, err = deploy.Run(ctx, p.source, opts)
		}
		var plan *deploy.DownloadPlan
		if err == nil && rep.Plan != nil {
			plan = rep.Plan
			for _, l := range plan.Lines() {
				fmt.Println(l)
			}
		} else if err != nil && recordedDownload && (errors.As(err, new(*deploy.ProjectDownloadRefusedError)) || errors.As(err, new(*deploy.BuildRefusedError))) {
			fmt.Fprintf(os.Stderr, "naut logix deploy: %v\n", err)
		} else if err != nil {
			reportErr("deploy", fmt.Errorf("could not work out the download's plan: %w", err))
		}
		if *yes && !p.downloads {
			fr := &deploy.FlagDownloadsRefusedError{Controller: p.target.Controller, CommPath: p.target.CommPath}
			if plan != nil {
				fr.Controller = plan.Confirmation()
			}
			if fr.Controller == "" {
				fr.Controller = "the controller"
			}
			fmt.Fprintf(os.Stderr, "naut logix deploy: %v\n", fr)
			return 4
		}
		if noPlan {
			if plan != nil {
				if err = plan.CheckConfirmation(opts); plan.Refused != "" {
					err = errors.New(plan.Refused)
				}
				fmt.Fprintf(os.Stderr, "naut logix deploy: %v\n", err)
				if errors.As(err, new(*deploy.PlanFirstError)) {
					fmt.Fprint(os.Stderr, confirmingCommand(plan, *programMode, typed))
				}
			}
			rec.deployOutcome(rep, err)
			return 1
		}
		refusal := downloadRefusal(p.target.CommPath, plan, *programMode, p.downloads, recordedDownload, typed)
		if recordedDownload {
			// The routines named are part of the plan: the command repeats them.
			var named string
			for _, n := range overwrite {
				named += " --overwrite " + n
			}
			refusal = strings.Replace(refusal, " --confirm ", named+" --confirm ", 1)
			if err == nil && rep.Same {
				notePulled(rep, err)
				fmt.Println("nothing to download: the project changes nothing on the controller")
				return 0
			}
		}
		fmt.Fprint(os.Stderr, refusal)
		return 2
	}
	if *keep != "" {
		opts.Keep = func(name string, raw []byte) {
			_ = os.MkdirAll(*keep, 0o755)
			if err := os.WriteFile(filepath.Join(*keep, name), raw, 0o644); err != nil {
				fmt.Fprintf(os.Stderr, "warning: --keep: %v\n", err)
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Minute)
	defer cancel()
	if recorded && !*online {
		return previewProjectEdit(ctx, opts, edit, gate)
	}
	var rep *deploy.Report
	switch {
	case recorded:
		rep, err = deploy.RunProjectEdit(ctx, opts, edit)
	case recordedDownload:
		rep, err = deploy.RunProjectDownload(rec.withRef(ctx), opts, dl)
	default:
		rep, err = deploy.Run(rec.withRef(ctx), p.source, opts)
	}
	sent.markEnded(rep, err)
	rec.deployOutcome(rep, err)
	erec.editOutcome(rep, err)
	for _, w := range rep.Warnings {
		fmt.Fprintln(os.Stderr, "naut logix deploy: warning:", w)
	}
	if !records { // its plan has said them
		for _, d := range rep.Diffs {
			fmt.Println("  " + d)
		}
		// A verified transfer records its presets; one in doubt clears
		// them (holdPresets).
		line, warning := guard.settle(rep, err)
		if warning != "" {
			fmt.Fprintln(os.Stderr, "naut logix deploy: warning:", warning)
		}
		if line != "" {
			fmt.Println(line)
		}
	}
	if *online || *download { // a preview writes nothing
		notePulled(rep, err)
	}
	if err != nil {
		var fr *deploy.FlagDownloadsRefusedError
		if errors.As(err, &fr) || errors.As(err, new(*deploy.WritesRefusedError)) {
			fmt.Fprintf(os.Stderr, "naut logix deploy: %v\n", err)
			return 4
		}
		var de *deploy.DiagError
		if errors.As(err, &de) {
			source, _ := os.ReadFile(p.program)
			for _, d := range de.Diags {
				file, line, msg := logixAt(p.program, string(source), d)
				fmt.Printf("%s:%d:1: logix target: %s [%s]\n", file, line, msg, d.Rule)
			}
			fmt.Fprintf(os.Stderr, "naut logix deploy: %d construct(s) outside the Logix v1 subset; nothing sent\n", len(de.Diags))
			return 1
		}
		var ou *deploy.OutcomeUnknownError
		if errors.As(err, &ou) {
			// Before the verify's own branch: a verify that failed after
			// the write is in doubt first (#1404).
			fmt.Fprintf(os.Stderr, "naut logix deploy: %v\n", err)
			var ve *deploy.VerifyError
			if errors.As(err, &ve) {
				for _, d := range ve.Diffs {
					fmt.Fprintln(os.Stderr, "  "+d)
				}
			}
			return 1
		}
		var ve *deploy.VerifyError
		if errors.As(err, &ve) {
			fmt.Printf("VERIFY FAILED — %d difference(s) between what was sent and what runs:\n", len(ve.Diffs))
			for _, d := range ve.Diffs {
				fmt.Println("  " + d)
			}
			return 1
		}
		var nd *deploy.NeedsDownloadError
		if errors.As(err, &nd) && recorded {
			fmt.Fprintf(os.Stderr, "naut logix deploy: %v. %s\n", err, downloadRecorded)
			return 1
		}
		if errors.As(err, &nd) {
			fmt.Fprintf(os.Stderr, "naut logix deploy: %v; naut logix deploy --download prints the plan of a download, and the command that confirms it%s\n", err, downloadsHint(p.downloads))
			return 1
		}
		return reportErr("deploy", err)
	}
	if rep.ModeWarning != "" {
		fmt.Fprintln(os.Stderr, "naut logix deploy: WARNING: "+rep.ModeWarning)
	}
	if recordedDownload && rep.Same {
		fmt.Println("nothing to download: the project changes nothing on the controller")
		return 0
	}
	if rep.Applied != deploy.BuildOnly {
		fmt.Printf("%s done and verified in %s since the command started\n", rep.Applied, rep.Elapsed.Round(time.Millisecond))
	} else if rep.Plan != nil {
		fmt.Println("if this were downloaded (--download prints this and sends nothing):")
		for _, l := range rep.Plan.Lines() {
			fmt.Println("  " + l)
		}
	} else if p.target.CommPath == "" {
		fmt.Println("no comm path: built only")
	}
	if rep.Applied == deploy.BuildOnly {
		// Whether --online would go, before anyone tries it.
		fmt.Printf("online edits: %s (target.logix.writes)\n", allowedWord(p.writes))
	}
	return 0
}

// downloadRecorded is how a change of a project that records its Logix
// programs gets to the controller when no online edit carries it.
const downloadRecorded = "naut logix deploy --download sends it: onto a copy of the controller's own project, uploaded first, every routine the project changed (without --yes it prints the plan and sends nothing)"

// previewProjectEdit is naut logix deploy without a mode, on a project that
// records its Logix programs: what --online would do now, and nothing sent.
// gate is what --online would refuse before it reads the controller.
func previewProjectEdit(ctx context.Context, o deploy.Options, e deploy.ProjectEdit, gate *deploy.WritesRefusedError) int {
	pv, err := deploy.PreviewProjectEdit(ctx, o, e)
	if err != nil {
		return reportErr("deploy", err)
	}
	for _, w := range pv.Warnings {
		fmt.Fprintln(os.Stderr, "naut logix deploy: warning:", w)
	}
	if gate != nil {
		fmt.Printf("--online would be refused: %v\n", gate)
	}
	switch {
	case pv.Refused != nil:
		fmt.Printf("nothing sent, and --online would send nothing now: %v\n", pv.Refused)
		if errors.As(pv.Refused, new(*deploy.NeedsDownloadError)) {
			fmt.Println(downloadRecorded)
		}
	case pv.Routine != "" && gate != nil:
		fmt.Printf("nothing sent; the routine it would be about is %s\n", pv.Routine)
	case pv.Routine != "":
		fmt.Printf("nothing sent; --online would send routine %s as an online edit\n", pv.Routine)
	default:
		fmt.Println("nothing sent, and nothing to send")
	}
	if gate == nil {
		fmt.Println("online edits: allowed (target.logix.writes)")
	}
	return 0
}

// allowedWord is a manifest opt-in as its value reads.
func allowedWord(allowed bool) string {
	if allowed {
		return "allowed"
	}
	return "refused"
}

// flagDownloads is deploy.Options.ByFlags for the CLI: every download it
// makes is confirmed by flags (--yes), so the manifest's opt-in decides.
// Only allowed is allowed.
func flagDownloads(download, allowed bool) deploy.FlagDownloads {
	switch {
	case !download:
		return deploy.Typed // no download: nothing to confirm
	case allowed:
		return deploy.ByFlagsAllowed
	}
	return deploy.ByFlagsRefused
}

// downloadsHint is what a hint to download with --yes adds while the
// target does not allow a download confirmed by flags.
func downloadsHint(allowed bool) string {
	if allowed {
		return ""
	}
	return " (with target.logix.downloads: allowed in the manifest: a download confirmed by flags is refused by default)"
}

// otherAgent is why a download confirmed by flags through the logixd at
// effective is refused when the manifest names its logixd (want, its
// target.logix.agent); "" lets it go, and a manifest that names none.
func otherAgent(effective, want string) string {
	if strings.TrimSpace(want) == "" || sameAgentURL(effective, want) {
		return ""
	}
	return fmt.Sprintf("refusing a download confirmed by flags through the logixd at %s: target.logix.agent is %s, and target.logix.downloads covers the controller behind that logixd only (--agent and $NAUTILUS_LOGIXD_URL name another); nothing sent", agentURL(effective), agentURL(want))
}

// otherModeAgent is why naut logix mode on a project is refused when
// --agent or $NAUTILUS_LOGIXD_URL names another logixd than the
// manifest's target.logix.agent (#1835); "" lets it go.
func otherModeAgent(effective, want string) string {
	if strings.TrimSpace(want) == "" || sameAgentURL(effective, want) {
		return ""
	}
	return fmt.Sprintf("refusing to reach the controller through the logixd at %s: target.logix.agent is %s, and the controller named by the project is behind that logixd only (--agent and $NAUTILUS_LOGIXD_URL name another); nothing sent", agentURL(effective), agentURL(want))
}

// sameAgentURL says two logixd base URLs name the same agent: trailing
// slashes, surrounding space and the case of the scheme and host aside.
func sameAgentURL(a, b string) bool {
	norm := func(s string) string {
		s = strings.TrimRight(strings.TrimSpace(s), "/")
		if u, err := url.Parse(s); err == nil && u.Host != "" {
			u.Scheme, u.Host = strings.ToLower(u.Scheme), strings.ToLower(u.Host)
			return u.String()
		}
		return s
	}
	return norm(a) == norm(b)
}

// sameCommPath says two FactoryTalk Linx paths name the same route: the
// same text, case and surrounding space aside.
func sameCommPath(a, b string) bool {
	return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
}

// downloadRefusal is the answer to --download without --yes: nothing was
// sent, and how to go on once the plan is read.
//
// recorded is a project that records its Logix programs: its download goes
// onto the controller's own project, its values as at that upload, and is
// always confirmed by the plan's token.
func downloadRefusal(commPath string, p *deploy.DownloadPlan, programMode, allowed, recorded bool, typed typedArgs) string {
	var b strings.Builder
	fmt.Fprintf(&b, "naut logix deploy: refusing a download without --yes; nothing sent.\n\n"+
		"  A download STOPS the controller at %s and replaces its project:\n"+
		"  every output goes to its Program-mode state, and the controller stays in\n"+
		"  Program mode afterwards (--run-after puts it back in Run once verified).\n", commPath)
	if recorded {
		b.WriteString("  Every tag goes back to its value at the upload the confirming command takes\n  first, but for the settings the plan sends.\n")
	} else {
		b.WriteString("  Tag values are kept where the tag is unchanged; --reset-values resets them all.\n")
	}
	if !allowed {
		b.WriteString("  --yes is a download confirmed by flags, and this target refuses those: set\n  target.logix.downloads: allowed in the manifest to let one go.\n")
	}
	if p == nil && recorded {
		b.WriteString("  Once what refuses it is resolved, run `naut logix deploy --download` again:\n  it prints the plan and the command that confirms it (--confirm NAME --plan\n  TOKEN).\n")
		return b.String()
	}
	if p == nil {
		b.WriteString("  Once the plan can be worked out, this command ends with the one that\n  confirms it (--confirm NAME --plan TOKEN); use --online for a change that\n  keeps it running.\n")
		return b.String()
	}
	if p.Refused != "" {
		fmt.Fprintf(&b, "\n  This download would be refused: %s\n", p.Refused)
		return b.String()
	}
	b.WriteString(confirmingCommand(p, programMode, typed))
	return b.String()
}

// typedArgs are the planning command's arguments the confirming one
// repeats, so that it runs as printed. A --token is never repeated.
type typedArgs struct {
	dir, agent, tokenFile string
	token                 bool
}

// confirmingCommand is how to download what the plan just printed says.
func confirmingCommand(p *deploy.DownloadPlan, programMode bool, typed typedArgs) string {
	cmd := "naut logix deploy --download --yes"
	if inRunMode(p.Mode) || programMode {
		cmd += " --program-mode"
	}
	// The options are part of the plan's token: the command repeats them.
	if p.ResetValues {
		cmd += " --reset-values"
	}
	if p.RemoveModules {
		cmd += " --remove-modules"
	}
	if p.ChangeModules {
		cmd += " --change-modules"
	}
	if p.RunAfter {
		cmd += " --run-after"
	}
	cmd += fmt.Sprintf(" --confirm %s --plan %s", p.Confirmation(), p.Token)
	return confirmLines(confirmLead, cmd, typed)
}

// modeCommand puts the project's controller back in Run, or reads its mode:
// what a download refused after naut had stopped the controller prints.
func modeCommand(dir string, typed typedArgs, run bool) string {
	cmd, note := "naut logix mode", ""
	if run {
		cmd += " --yes"
	}
	if typed.agent != "" {
		cmd += " --agent " + commandArg(goruntime.GOOS, agentURL(typed.agent))
	}
	if typed.tokenFile != "" {
		cmd += " --token-file " + commandArg(goruntime.GOOS, typed.tokenFile)
	}
	if typed.token {
		note = "\n  Add logixd's token (--token-file <file>, or NAUTILUS_LOGIXD_TOKEN): it is not printed."
	}
	if run {
		cmd += " run"
	}
	return cmd + " " + commandArg(goruntime.GOOS, dir) + note
}

const confirmLead = "To download what the plan above says, type the controller's name:"

// confirmLines is the command cmd with the arguments it repeats, its
// directory or file last, under a line (lead) that says what it is for.
func confirmLines(lead, cmd string, typed typedArgs) string {
	note := ""
	if typed.agent != "" {
		cmd += " --agent " + commandArg(goruntime.GOOS, agentURL(typed.agent))
		if strings.ContainsAny(typed.agent, "@?") {
			note += "  Put the credentials back in --agent: they are not printed.\n"
		}
	}
	if typed.tokenFile != "" {
		cmd += " --token-file " + commandArg(goruntime.GOOS, typed.tokenFile)
	}
	if typed.token {
		note += "  Add the --token you gave again: it is not printed.\n"
	}
	if typed.dir != "" {
		cmd += " " + commandArg(goruntime.GOOS, typed.dir)
	}
	return "\n  " + lead + "\n    " + cmd + "\n" + note
}

// commandArg quotes s for a command someone pastes: double quotes on
// Windows, for cmd.exe and PowerShell both, else a POSIX shell's.
func commandArg(goos, s string) string {
	plain := strings.ReplaceAll(s, `\`, "/")
	if goos != "windows" {
		return shellQuote(s)
	} else if shellQuote(plain) == plain {
		return s
	}
	return `"` + strings.TrimRight(s, `\`) + `"`
}

// inRunMode says a controller mode is Run or Remote Run.
func inRunMode(mode string) bool {
	m := strings.ToLower(strings.TrimSpace(mode))
	return m == "run" || m == "remote run"
}

// manifestAliases are the manifest's alias bindings (tag name -> alias
// target), for writer.Options.Aliases and naut check's logix/io-module: a
// tag's alias:, written by hand or derived from an I/O list's rack row.
func manifestAliases(m *project.Manifest) map[string]string {
	out := map[string]string{}
	for _, tg := range m.Tags {
		if tg.Alias != "" {
			out[tg.Name] = tg.Alias
		}
	}
	return out
}

// manifestProgramTags are the manifest tags that are a Logix program's own,
// for writer.Options.ProgramTags.
func manifestProgramTags(m *project.Manifest) map[string]writer.ProgramTag {
	return writerProgramTags(m.LogixProgramTags())
}

func writerProgramTags(tags map[string]project.LogixProgramTag) map[string]writer.ProgramTag {
	if len(tags) == 0 {
		return nil
	}
	out := make(map[string]writer.ProgramTag, len(tags))
	for k, t := range tags {
		out[k] = writer.ProgramTag(t)
	}
	return out
}

// manifestLogixAttrs are the tags' logix: attributes (ExternalAccess,
// Radix, Constant, an alias tag's DataExchangeId) by tag name, for writer.Options.LogixAttrs.
func manifestLogixAttrs(m *project.Manifest) map[string]writer.TagAttrs {
	out := map[string]writer.TagAttrs{}
	for _, tg := range m.Tags {
		if l := tg.Logix; l != nil && (l.ExternalAccess != "" || l.Radix != "" || l.Constant || l.DataExchangeID != "" || l.Message != "") {
			out[tg.Name] = writer.TagAttrs{ExternalAccess: l.ExternalAccess, Radix: l.Radix, Constant: l.Constant, DataExchangeID: l.DataExchangeID, Message: l.Message}
		}
	}
	// A tag a program declares is not in the tag file: its attributes ride
	// on its controller-scoped entry.
	if m.Target != nil && m.Target.Logix != nil {
		for _, cs := range m.Target.Logix.ControllerScoped {
			if l := cs.Logix; l != nil && (l.ExternalAccess != "" || l.Radix != "" || l.Constant) {
				out[cs.Name] = writer.TagAttrs{ExternalAccess: l.ExternalAccess, Radix: l.Radix, Constant: l.Constant}
			}
		}
	}
	return out
}

// logixHardware reads target.logix.hardware, nil when the target names
// none; an error is a *hardwareError.
func logixHardware(dir string, tgt *project.LogixTarget) (*writer.Hardware, error) {
	if tgt.Hardware == "" {
		return nil, nil
	}
	raw, err := readNamed(dir, tgt.Hardware)
	if err != nil {
		return nil, &hardwareError{err}
	}
	hw, err := writer.ParseHardware(tgt.Hardware, raw)
	if err != nil {
		return nil, &hardwareError{err}
	}
	return hw, nil
}

// logixTagTypes is the manifest's tags with the IEC type each has in scope
// in a program (runtime.ResolveTagScope's rule: type:, else what init:
// implies), for writer.Options.Tags. A tag with neither is left out: the
// compiler already refuses a program that names it undeclared. A manifest
// the runtime would refuse (a tag with no role:, say) is an error naming
// the tag, never a write with every manifest tag untyped.
func logixTagTypes(m *project.Manifest) (map[string]string, error) {
	if err := project.WiredOnTarget(m, "logix"); err != nil {
		return nil, err
	}
	defs, err := project.TagDefs(m)
	if err != nil {
		return nil, err
	}
	scope, _ := runtime.ResolveTagScope(defs, nil)
	out := map[string]string{}
	for _, d := range defs {
		if d.Type != "" {
			out[d.Name] = d.Type
			continue
		}
		if t := scope.Implicit[d.Name]; t != nil {
			out[d.Name] = t.String()
		}
	}
	return out, nil
}
