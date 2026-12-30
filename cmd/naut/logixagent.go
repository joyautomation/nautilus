package main

// The agent-backed half of `naut logix`.
//
// `logix import|graph|normalize|info` (logix.go) are pure Go: they read an
// L5X that is already on disk and need nothing else. The verbs here drive a
// Logix PROJECT, which means the Studio 5000 SDK, which means Windows and a
// licence — so they talk to a logixd agent (tools/logixd) instead.
//
// Every one of them moves files for you. The agent owns a work directory and
// its API is relative to it, so a local path is uploaded before the operation
// and the result is fetched after. Running on the same machine as the agent
// (a self-hosted CI runner, say) works the same way; the copy is just cheap.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"time"

	"github.com/joyautomation/nautilus/audit"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/deploy"
	"github.com/joyautomation/nautilus/logix/logixd"
)

const logixAgentUsage = `naut logix — agent-backed verbs (need a logixd agent)

  naut logix probe            Is the SDK actually usable on the agent's
                                  machine, and if not, which of the three
                                  licensing gates failed?
  naut logix agent            Agent health, open sessions, work directory.
  naut logix browse           Every comm path the agent knows (its
                                  LOGIXD_COMM_ALLOW list and what FactoryTalk
                                  Linx saved), each checked with one
                                  ListIdentity: live, STALE (a different
                                  device answers there now), no answer.
                                  --json for tools.
  naut logix convert <in> <out>
                                  Convert between ACD, L5K and L5X in either
                                  direction. --detailed adds References,
                                  Context, ProductDefinedTypes and IOTags to
                                  an L5X; the default lean export diffs better.
  naut logix build <project>  Compile the controller's routines. No
                                  controller involved and no risk — this is
                                  CI for control logic. Needs a v37+ project.
                                  -o writes the built project back.
  naut logix push <project> <rungs.L5X>
                                  Import rungs into a routine. With
                                  --comm-path and --finalize this is an
                                  ONLINE EDIT of a running controller.
  naut logix download <project.ACD>
                                  Replace a controller's whole project with
                                  an ACD: a backup, or one made in Studio.
                                  STOPS IT, and every tag starts at the
                                  file's value. Without --yes it prints what
                                  would be lost, keeps the controller's own
                                  project in a file (--keep <dir>) and sends
                                  nothing. Then --yes --confirm <name> --plan
                                  <token>, within 15 minutes. Needs --project
                                  <dir> whose target.logix names the
                                  controller and says downloads: allowed; its
                                  agent (the default logixd) and serial, when
                                  set, must match. --discard-edits lets it
                                  lose pending online edits, --replaces
                                  <name> replace a project of another name.
                                  A safety controller is refused.
  naut logix drift <local.L5X>
                                  Upload what is really in the controller,
                                  normalize both sides, and report whether
                                  the controller matches the repo.
  naut logix upload --comm-path <path> [-o file.L5X [--keep-acd]]
                                  Upload what is really in the controller
                                  and write it as L5X (stdout by default).
                                  Reads only. A project directory in place
                                  of --comm-path uses its target: logix.

Common flags:
  --agent      logixd base URL (default $NAUTILUS_LOGIXD_URL, else
               http://127.0.0.1:8188)
  --token-file a file holding the bearer token (copy %ProgramData%\logixd\logixd.token
               from the agent's machine; keep it readable by you alone)
  --token      bearer token (default $NAUTILUS_LOGIXD_TOKEN); shows in the
               process list, so prefer --token-file or the variable
`

// agentFlags registers the flags every agent-backed verb shares. The token
// comes from --token-file (read as the flags are parsed, so it is never in
// argv), --token, or NAUTILUS_LOGIXD_TOKEN (logixd.New's default). --token
// still works, and warns: any process list shows a command line.
func agentFlags(fs *flag.FlagSet) (agent, token *string) {
	agent, token, _ = agentFlagsFile(fs)
	return
}

// agentFlagsFile is agentFlags with the --token-file the token was read
// from, "" when --token gave it.
func agentFlagsFile(fs *flag.FlagSet) (agent, token, tokenFile *string) {
	agent = fs.String("agent", "", "logixd base URL")
	token, tokenFile = new(string), new(string)
	fs.Func("token", "logixd bearer token: shows in the process list; prefer --token-file or $NAUTILUS_LOGIXD_TOKEN", func(v string) error {
		fmt.Fprintln(os.Stderr, "naut logix: warning: --token puts the token in the process list (ps, /proc/<pid>/cmdline); use --token-file <file> or NAUTILUS_LOGIXD_TOKEN")
		*token, *tokenFile = v, ""
		return nil
	})
	fs.Func("token-file", "a file holding the logixd bearer token (its first line)", func(path string) error {
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		line, _, _ := strings.Cut(string(raw), "\n")
		if line = strings.TrimSpace(line); line == "" {
			return fmt.Errorf("%s holds no token", path)
		}
		*token, *tokenFile = line, path
		return nil
	})
	return
}

func printEvents(evs []logixd.Event) {
	for _, e := range evs {
		// Progress chatter is noise on a terminal; status and error are
		// the diagnosis, which is the whole reason the agent returns them.
		if e.Kind == "progress" {
			continue
		}
		fmt.Fprintln(os.Stderr, "  "+e.String())
	}
}

// reportErr prints an agent error the way a person needs to read it: the
// message, whether the session died, and the SDK's own events, which are
// where a failed import actually explains itself.
func reportErr(verb string, err error) int {
	fmt.Fprintf(os.Stderr, "naut logix %s: %v\n", verb, err)
	var e *logixd.Error
	if errors.As(err, &e) {
		printEvents(e.Events)
		if e.Kind == "unreachable" {
			fmt.Fprintln(os.Stderr,
				"\nIs logixd running? It must live on the licensed Windows machine;\n"+
					"see tools/logixd/README.md. Point nautilus at it with --agent or\n"+
					"NAUTILUS_LOGIXD_URL.")
		}
	}
	return 1
}

// stage uploads a local file into the agent's work directory under a
// per-run prefix and returns the agent-relative path.
func stage(ctx context.Context, c *logixd.Client, runID, local string) (string, error) {
	raw, err := os.ReadFile(local)
	if err != nil {
		return "", err
	}
	rel := path.Join(runID, filepath.Base(local))
	if err := c.PutFile(ctx, rel, raw); err != nil {
		return "", err
	}
	return rel, nil
}

// fetch downloads an agent-relative path to a local file.
func fetch(ctx context.Context, c *logixd.Client, rel, local string) error {
	raw, err := c.GetFile(ctx, rel)
	if err != nil {
		return err
	}
	if dir := filepath.Dir(local); dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return os.WriteFile(local, raw, 0o644)
}

func newRunID() string { return "run-" + time.Now().UTC().Format("20060102-150405.000") }

// --- probe / agent --------------------------------------------------------

func runLogixProbe(args []string) int {
	fs := flag.NewFlagSet("logix probe", flag.ContinueOnError)
	agent, token := agentFlags(fs)
	asJSON := fs.Bool("json", false, "emit the raw probe result")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	c := logixd.New(*agent, *token)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	p, err := c.Probe(ctx)
	if err != nil {
		return reportErr("probe", err)
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(p)
		if !p.Usable {
			return 1
		}
		return 0
	}
	for _, g := range p.Gates {
		mark := "ok  "
		if !g.OK {
			mark = "FAIL"
		}
		fmt.Printf("%s  %-22s %s\n", mark, g.Name, g.Detail)
		// The answer to "now what?" belongs next to the thing that failed,
		// not in a guide the reader has to go and find.
		if !g.OK && g.Remedy != "" {
			for _, line := range wrapIndent(g.Remedy, 72, "        ") {
				fmt.Println(line)
			}
		}
	}
	if p.Usable {
		for _, g := range p.Gates {
			if g.Name == "create-project" && !g.OK {
				fmt.Println("\nThe SDK answers, but creating a project failed (create-project above), so this probe did not show that a deploy works. That call sometimes fails on a machine that works: run the probe again.")
				return 0
			}
		}
		fmt.Println("\nThe SDK is usable.")
		return 0
	}
	if p.Licence != "" {
		fmt.Fprintf(os.Stderr, "\nThe SDK is NOT usable: the licence is missing. The SDK said: %q\n", p.Licence)
		if p.Hint != "" {
			fmt.Fprintln(os.Stderr, p.Hint)
		}
		return 1
	}
	fmt.Fprintln(os.Stderr, "\nThe SDK is NOT usable.")
	if p.Hint != "" {
		fmt.Fprintln(os.Stderr, p.Hint)
	}
	return 1
}

func runLogixAgent(args []string) int {
	fs := flag.NewFlagSet("logix agent", flag.ContinueOnError)
	agent, token := agentFlags(fs)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	c := logixd.New(*agent, *token)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	h, err := c.Health(ctx)
	if err != nil {
		return reportErr("agent", err)
	}
	fmt.Printf("%s %s at %s\n", h.Service, h.Version, logixd.BareURL(c.BaseURL))
	fmt.Printf("SDK client %s, %d open session(s)\n", h.SDKClient, h.Sessions)
	switch h.SDKService {
	case "": // a logixd older than #1759 does not say
	case "stopped":
		fmt.Println("Logix Designer SDK service: STOPPED. Every SDK call fails until it runs; it may have crashed (see the\n" +
			"  Application event log on the agent's machine). Start it there: Start-Service LdSdkService")
	default:
		fmt.Printf("Logix Designer SDK service: %s\n", h.SDKService)
	}
	if h.SDKServiceRestarts > 0 {
		fmt.Printf("  it has restarted %d time(s) since the agent started: the sessions open then lost their projects\n", h.SDKServiceRestarts)
	}
	if len(h.CommAllowlist) > 0 {
		fmt.Printf("comm-path allowlist: %s\n", strings.Join(h.CommAllowlist, ", "))
	} else {
		fmt.Println("comm-path allowlist: (empty — reads reach any controller, controller writes are refused; set LOGIXD_COMM_ALLOW)")
	}
	if wd, err := c.WorkDir(ctx); err == nil {
		fmt.Printf("work directory: %s\n", wd)
	}
	if ss, err := c.Sessions(ctx); err == nil && len(ss) > 0 {
		fmt.Println("open sessions:")
		for _, s := range ss {
			fmt.Printf("  %s  %s  (idle %s)\n", s.ID, s.Project,
				time.Since(s.LastUsed).Round(time.Second))
		}
	}
	return 0
}

// --- browse ---------------------------------------------------------------

func runLogixBrowse(args []string) int {
	fs := flag.NewFlagSet("logix browse", flag.ContinueOnError)
	agent, token := agentFlags(fs)
	asJSON := fs.Bool("json", false, "print the rows as JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	c := logixd.New(*agent, *token)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	b, err := c.Browse(ctx)
	if err != nil {
		return reportErr("browse", err)
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(b); err != nil {
			return reportErr("browse", err)
		}
		if len(b.Rows) == 0 {
			return 1
		}
		return 0
	}
	for _, w := range b.Warnings {
		fmt.Fprintln(os.Stderr, "warning: "+printable(w))
	}
	if len(b.Rows) == 0 {
		fmt.Fprintln(os.Stderr,
			"No controllers found: the agent has no LOGIXD_COMM_ALLOW list and its FactoryTalk Linx\n"+
				"configuration names none. Browse to the controller once in the FactoryTalk Linx Network\n"+
				"Browser, or name it in the agent's LOGIXD_COMM_ALLOW.")
		return 1
	}
	printBrowse(os.Stdout, b)
	return 0
}

// A product name comes straight off the wire, and a newline or an ANSI
// escape in it could forge a row or repaint the screen: every field goes
// through printable (opcuacerts.go). --json needs nothing, the encoder
// escapes them.

// printBrowse writes one line per path (path, status, the controller FT
// Linx saved there, where the path came from) and the reason under it.
func printBrowse(w io.Writer, b logixd.Browsed) {
	width := 0
	for _, r := range b.Rows {
		width = max(width, len(r.Path))
	}
	for _, r := range b.Rows {
		status := r.Status
		if status == logixd.StatusStale {
			status = "STALE"
		}
		saved := "-"
		if r.Controller != "" {
			saved = r.Controller
			if r.Catalog != "" {
				saved += " (" + r.Catalog + ")"
			}
		}
		var from []string
		for _, src := range r.Sources {
			switch src {
			case logixd.SourceAllowlist:
				from = append(from, "allowlist")
			case logixd.SourceFTLinx:
				from = append(from, "FT Linx")
			}
		}
		access := "agent: reads only"
		switch r.Access {
		case logixd.AccessReadWrite:
			access = "agent: reads + writes"
		case logixd.AccessRefused:
			access = "agent refuses this path"
		}
		fmt.Fprintf(w, "%-*s  %-10s  %s  [%s; %s]\n", width, printable(r.Path), status, printable(saved), strings.Join(from, ", "), access)
		if r.Detail != "" {
			fmt.Fprintf(w, "    %s\n", printable(r.Detail))
		}
	}
	fmt.Fprintf(w, "\n"+
		"Controller names are as FactoryTalk Linx saved them. live/STALE come from one\n"+
		"ListIdentity to the address in each path: they prove the device AT that address,\n"+
		"not the controller in a slot behind it. STALE means a different device answers\n"+
		"there now than the one FT Linx saved.\n")
	if len(b.Allowlist) == 0 {
		fmt.Fprintln(w, "This agent has no LOGIXD_COMM_ALLOW, so it changes no controller (reads only).")
	} else {
		fmt.Fprintln(w, "This agent reaches only the paths in its LOGIXD_COMM_ALLOW; it refuses every other one, reads included.")
	}
	fmt.Fprintln(w, "Pass a path as --comm-path to `naut logix push`, `drift` or `upload`.")
}

// --- convert --------------------------------------------------------------

func runLogixConvert(args []string) int {
	fs := flag.NewFlagSet("logix convert", flag.ContinueOnError)
	agent, token := agentFlags(fs)
	detailed := fs.Bool("detailed", false, "include References, Context, ProductDefinedTypes and IOTags in an L5X")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 2 {
		fmt.Fprintln(os.Stderr, "usage: naut logix convert [flags] <input> <output>")
		return 2
	}
	in, out := fs.Arg(0), fs.Arg(1)
	c := logixd.New(*agent, *token)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()

	runID := newRunID()
	inRel, err := stage(ctx, c, runID, in)
	if err != nil {
		return reportErr("convert", err)
	}
	outRel := path.Join(runID, filepath.Base(out))
	res, evs, err := c.Convert(ctx, inRel, outRel, *detailed)
	printEvents(evs)
	if err != nil {
		return reportErr("convert", err)
	}
	if err := fetch(ctx, c, outRel, out); err != nil {
		return reportErr("convert", err)
	}
	fmt.Printf("wrote %s (%d bytes)\n", out, res.Bytes)
	return 0
}

// --- build ----------------------------------------------------------------

func runLogixBuild(args []string) int {
	fs := flag.NewFlagSet("logix build", flag.ContinueOnError)
	agent, token := agentFlags(fs)
	target := fs.String("target", "default", "build target: default, physical, echo")
	outPath := fs.String("o", "", "write the built project back to this path")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: naut logix build [flags] <project.ACD>")
		return 2
	}
	var bt logixd.BuildTarget
	switch strings.ToLower(*target) {
	case "", "default":
		bt = logixd.BuildDefault
	case "physical":
		bt = logixd.BuildPhysical
	case "echo":
		bt = logixd.BuildEcho
	default:
		fmt.Fprintln(os.Stderr, "naut logix build: --target must be default, physical or echo")
		return 2
	}

	c := logixd.New(*agent, *token)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Minute)
	defer cancel()

	runID := newRunID()
	rel, err := stage(ctx, c, runID, fs.Arg(0))
	if err != nil {
		return reportErr("build", err)
	}
	s, err := c.Open(ctx, rel)
	if err != nil {
		return reportErr("build", err)
	}
	defer s.Close(context.Background())

	res, evs, err := s.Build(ctx, bt)
	printEvents(evs)
	if err != nil {
		return reportErr("build", err)
	}
	fmt.Printf("build ok — target %s, %s\n", res.Target, time.Duration(res.ElapsedMs)*time.Millisecond)
	if *outPath != "" {
		if _, err := s.Save(ctx, "", false); err != nil {
			return reportErr("build", err)
		}
		if err := fetch(ctx, c, rel, *outPath); err != nil {
			return reportErr("build", err)
		}
		fmt.Printf("wrote %s\n", *outPath)
	}
	return 0
}

// --- push (the online edit) -----------------------------------------------

func runLogixPush(args []string) (code int) {
	fs := flag.NewFlagSet("logix push", flag.ContinueOnError)
	agent, token := agentFlags(fs)
	program := fs.String("program", "", "program holding the routine (required)")
	routine := fs.String("routine", "", "RLL routine to import into (required)")
	at := fs.Uint("at", 0, "rung number to insert at")
	replace := fs.Uint("replace", 0, "how many existing rungs to replace, starting at --at")
	commPath := fs.String("comm-path", "", "controller to go online to; omit to stay offline")
	accept := fs.Bool("accept", false, "REFUSED (#1645): use --finalize")
	finalize := fs.Bool("finalize", false, "online: accept, send, and assemble if the controller is in Run")
	outPath := fs.String("o", "", "write the modified project back to this path")
	projDir := fs.String("project", "", "online: the project directory whose nautilus.yaml names the controller and says target.logix.writes: allowed")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	// An ONLINE edit edits what is running, so it takes no project file.
	// An OFFLINE import edits a project on disk, so it needs one.
	online := *commPath != ""
	wantArgs := 2
	if online {
		wantArgs = 1
	}
	if fs.NArg() != wantArgs || *program == "" || *routine == "" {
		fmt.Fprintln(os.Stderr,
			"usage: naut logix push [flags] <project.ACD> <rungs.L5X>   (offline)\n"+
				"       naut logix push --comm-path <path> --project <dir> [flags] <rungs.L5X>   (online)\n"+
				"       --program and --routine are required\n\n"+
				"An online edit takes no project file: it edits the program the\n"+
				"controller is running, so it needs --project, whose nautilus.yaml names\n"+
				"the controller and says target.logix.writes: allowed. Use -o to keep a\n"+
				"copy of the result.")
		return 2
	}
	var projArg, rungArg string
	if online {
		rungArg = fs.Arg(0)
	} else {
		projArg, rungArg = fs.Arg(0), fs.Arg(1)
	}
	// --accept (the SDK's AcceptEdits) is refused before the agent is
	// asked anything (#1645). It sends the edits to the controller WITHOUT
	// assembling them, and accepted edits lock the program: every later
	// online import fails, and the SDK has no call to assemble or cancel
	// them, so only Studio 5000 or a download gets the program back.
	// Measured on Echo in Run. The flag stays so a script that passes it
	// gets this explanation instead of "flag provided but not defined".
	if *accept {
		fmt.Fprintln(os.Stderr,
			"naut logix push: --accept is refused. It sends the edits to the controller without\n"+
				"assembling them, and accepted-but-unassembled edits LOCK the program: every later\n"+
				"online import fails until they are assembled or cancelled, and the Logix Designer SDK\n"+
				"can do neither (only Studio 5000 or a download, which stops the controller, can).\n"+
				"Use --finalize: it accepts, sends and, in Run, assembles in one step.")
		return 2
	}
	opt := logixd.LeaveEdits
	if *finalize {
		opt = logixd.FinalizeEdits
	}
	if opt != logixd.LeaveEdits && *commPath == "" {
		fmt.Fprintln(os.Stderr,
			"naut logix push: --finalize changes a RUNNING controller, so\n"+
				"--comm-path is required. Without it the import is offline and the option\n"+
				"would be silently ignored.")
		return 2
	}
	if !online && *projDir != "" {
		fmt.Fprintln(os.Stderr, "naut logix push: --project is for an online push (--comm-path); an offline import edits the project file it is given")
		return 2
	}
	// An online push changes the program the controller runs: only where
	// target.logix.writes allows it, at the comm path and through the
	// logixd the manifest names. Refused, and journalled when the manifest
	// sets audit.path, before anything is asked of the controller.
	// An online push the manifest allows leaves its pair in the project's
	// journal when it sets audit.path (#1795): opened before the agent is
	// asked anything, the intent written right before the import.
	var rec *downloadAudit
	if online {
		if *projDir == "" {
			fmt.Fprintln(os.Stderr, "naut logix push: an online push needs --project <dir>, whose nautilus.yaml names this controller and says target.logix.writes: allowed; nothing sent")
			return 4
		}
		w, err := readWriteTarget(*projDir)
		if err != nil {
			fmt.Fprintln(os.Stderr, "naut logix push:", err)
			return 2
		}
		if *agent == "" && os.Getenv("NAUTILUS_LOGIXD_URL") == "" {
			*agent = w.agent
		}
		effective := logixd.New(*agent, "").BaseURL
		if gate := w.gate(*commPath, effective, false, ""); gate != nil {
			fmt.Fprintln(os.Stderr, "naut logix push: "+gate.Error())
			journalWriteRefusal(w, "naut logix push", actionLogixEdit, "",
				map[string]any{"commPath": w.commPath, "askedCommPath": *commPath, "program": *program, "routine": *routine, "agent": agentURL(effective)}, gate.Error(), *token)
			return 4
		}
		rec, err = openOptionalAudit(w.audit, "naut logix push", actionLogixEdit, "an online push", os.Getenv, os.Stderr)
		if err != nil {
			fmt.Fprintf(os.Stderr, "naut logix push: %s: %v\n", filepath.Join(*projDir, project.ManifestName), err)
			return 4
		}
		defer func() { rec.Close(code) }()
		rec.keepSecret(*token)
		rec.keepSecret(os.Getenv("NAUTILUS_LOGIXD_TOKEN"))
		rec.setTarget(w.controller)
		rec.set(map[string]any{"commPath": w.commPath, "agent": agentURL(effective), "program": *program, "routine": *routine,
			"at": *at, "replace": *replace, "rungsFile": filepath.Base(rungArg), "finalize": *finalize})
	}

	c := logixd.New(*agent, *token)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()

	runID := newRunID()

	// Upload the RUNNING project rather than sending one from disk. A
	// project file cannot go online even when its logic matches the
	// controller byte for byte: downloading stamps match information
	// into the project, and that copy lives in the agent's working
	// directory, not in the file on the operator's laptop. Sending the
	// repo's own ACD fails with RxCL_E_CANNOT_UPLOAD_PHYS_ADDR, which
	// says nothing about the real cause.
	var projRel string
	var err error
	if online {
		projRel = path.Join(runID, "controller.ACD")
		evs, upErr := c.UploadToNew(ctx, *commPath, projRel)
		printEvents(evs)
		if upErr != nil {
			return reportErr("push", upErr)
		}
	} else {
		if projRel, err = stage(ctx, c, runID, projArg); err != nil {
			return reportErr("push", err)
		}
	}
	rungRel, err := stage(ctx, c, runID, rungArg)
	if err != nil {
		return reportErr("push", err)
	}
	s, err := c.Open(ctx, projRel)
	if err != nil {
		return reportErr("push", err)
	}
	defer s.Close(context.Background())

	if *commPath != "" {
		if _, err := s.SetCommPath(ctx, *commPath); err != nil {
			return reportErr("push", err)
		}
		st, err := s.GoOnline(ctx)
		if err != nil {
			return reportErr("push", err)
		}
		mode, err := s.Mode(ctx)
		if err != nil {
			return reportErr("push", err)
		}
		fmt.Printf("online to %s — controller is %s, connection %s\n", *commPath, mode, st.Connected)
	}

	xpath := logixd.RoutinePath(*program, *routine)
	if online {
		// The point of no return: the intent first, or nothing is sent.
		note, err := rec.Intent()
		if err != nil {
			rec.Refused(fmt.Sprintf("the intent could not be journalled: %v", err))
			fmt.Fprintf(os.Stderr, "naut logix push: the online edit's audit entry could not be written before it (%v): nothing sent\n", err)
			return 4
		}
		if note != "" {
			fmt.Fprintln(os.Stderr, strings.TrimPrefix(note, "; "))
		}
	}
	res, evs, err := s.ImportRungs(ctx, xpath, uint32(*at), uint32(*replace), rungRel, opt)
	printEvents(evs)
	if err != nil {
		code := reportErr("push", err)
		// The import (with --finalize, its accept and assemble too) is one
		// SDK call: a failure in it, settled or not, may have left rungs on
		// the controller, so after the intent it is never "nothing sent".
		rec.Outcome(audit.ResultUnknown, outcomeUnknown, map[string]any{"reason": capText(err.Error(), 2000), "settled": !deploy.Unsettled(err)})
		// Online, an import the agent did not settle may have reached the
		// controller (#1759): in doubt, never "did not take".
		if *commPath != "" && deploy.Unsettled(err) {
			fmt.Fprintf(os.Stderr, "\nOUTCOME UNKNOWN: the controller at %s may hold the rungs, in part or in whole, in %s/%s.\n"+
				"Check what it runs before anything else: `naut logix drift --logic --comm-path ... <project.L5X>` compares\n"+
				"it with a project and changes nothing.\n", *commPath, *program, *routine)
		}
		return code
	}
	fmt.Printf("imported rungs at %d (replacing %d) in %s/%s — %s, %s\n",
		res.InsertPosition, res.ReplaceCount, *program, *routine, res.OnlineOption,
		time.Duration(res.ElapsedMs)*time.Millisecond)
	// push does not read the routine back: imported, never "verified".
	// An import whose own log says it dropped data or hit an error took
	// in some part only: in doubt, as a deploy's is.
	if ierr := deploy.CheckImport("import", evs); ierr != nil {
		rec.Outcome(audit.ResultUnknown, outcomeUnknown, map[string]any{"reason": capText(ierr.Error(), 2000), "replaced": res.ReplaceCount, "onlineOption": res.OnlineOption})
		fmt.Fprintf(os.Stderr, "warning: %v\n", ierr)
	} else {
		rec.Outcome(audit.ResultOK, outcomeImported, map[string]any{"replaced": res.ReplaceCount, "onlineOption": res.OnlineOption})
	}

	if *commPath != "" {
		if mode, err := s.Mode(ctx); err == nil {
			fmt.Printf("controller is %s\n", mode)
		}
		if _, err := s.GoOffline(ctx); err != nil {
			fmt.Fprintf(os.Stderr, "warning: going offline: %v\n", err)
		}
	}
	if *outPath != "" {
		if _, err := s.Save(ctx, "", false); err != nil {
			return reportErr("push", err)
		}
		if err := fetch(ctx, c, projRel, *outPath); err != nil {
			return reportErr("push", err)
		}
		fmt.Printf("wrote %s\n", *outPath)
	}
	return 0
}

// --- download -------------------------------------------------------------

// A download is the one verb here that can stop a plant, and this one
// replaces the whole project. So it takes two runs: without --yes it prints
// the plan (deploy.PlanACD) and sends nothing, and --yes needs that plan's
// token and the controller's name typed. And --yes --confirm is a download
// confirmed by flags, so, as with naut logix deploy, it goes only to a
// controller a project's manifest names and opts in for
// (target.logix.downloads: allowed, #1758): --project, whose
// target.logix.agent and serial, when set, bind it too.
func runLogixDownload(args []string) (code int) {
	fs := flag.NewFlagSet("logix download", flag.ContinueOnError)
	agent, token, tokenFile := agentFlagsFile(fs)
	commPath := fs.String("comm-path", "", "controller to download to (default: the project's target.logix.comm-path)")
	programMode := fs.Bool("program-mode", false,
		"put the controller in Program mode first; the SDK will NOT do this for you")
	yes := fs.Bool("yes", false, "confirm: this stops the controller and replaces its project")
	confirm := fs.String("confirm", "", "the controller's name, typed to confirm which controller stops")
	planToken := fs.String("plan", "", "the token of the plan you read (printed without --yes)")
	discardEdits := fs.Bool("discard-edits", false, "let the download lose online edits pending on the controller")
	replaces := fs.String("replaces", "", "the project on the controller, when it is not the one this file is")
	keepDir := fs.String("keep", "", "where to keep what was on the controller (default: $XDG_STATE_HOME/nautilus/<project>/logix-before)")
	projectDir := fs.String("project", "", "the project whose target.logix names this controller and allows downloads confirmed by flags")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 || *commPath == "" && *projectDir == "" {
		fmt.Fprintln(os.Stderr, "usage: naut logix download --project <dir> [--comm-path <path>] [--program-mode] [--discard-edits] [--replaces <name>] [--keep <dir>] [--yes --confirm <controller name> --plan <token>] <project.ACD>")
		return 2
	}
	typed := typedArgs{dir: fs.Arg(0), agent: *agent, tokenFile: *tokenFile, token: *token != "" && *tokenFile == ""}
	m, refusal, code := downloadTarget(*projectDir, *commPath)
	if code != 0 && refusal == "" {
		return code
	}
	tgt := m.Target.Logix
	// The project allows it, so it leaves an audit entry (#1784): the
	// journal first, and one that cannot be opened is a refusal. A plan
	// sends nothing and leaves none.
	var rec *downloadAudit
	var err error
	if *yes {
		rec, err = openDownloadAudit(m.Audit, filepath.Join(*projectDir, project.ManifestName), "naut logix download", os.Getenv, os.Stderr)
	}
	if err != nil {
		if refusal != "" {
			fmt.Fprintln(os.Stderr, "naut logix download: "+refusal)
		}
		fmt.Fprintln(os.Stderr, "naut logix download: refusing a download confirmed by flags:", err)
		return 4
	}
	defer func() { rec.Close(code) }()
	rec.keepSecret(*token)
	rec.keepSecret(os.Getenv("NAUTILUS_LOGIXD_TOKEN"))
	rec.setTarget(tgt.Controller)
	if *commPath == "" {
		*commPath = tgt.CommPath
	}
	rec.set(map[string]any{"commPath": *commPath, "confirm": *confirm, "file": filepath.Base(fs.Arg(0)), "plan": *planToken,
		"options": map[string]any{"programMode": *programMode, "discardEdits": *discardEdits, "replaces": *replaces}})
	if refusal != "" {
		rec.Refused(refusal)
		fmt.Fprintln(os.Stderr, "naut logix download: "+refusal)
		return code
	}
	*commPath = tgt.CommPath
	fail := func(err error) int {
		rec.Refused(err.Error())
		return reportErr("download", err)
	}
	if *yes && strings.TrimSpace(*confirm) == "" {
		rec.Refused("no --confirm")
		fmt.Fprintf(os.Stderr,
			"naut logix download: refusing without --confirm.\n\n"+
				"  Type the name of the controller at %s that this download stops\n"+
				"  (--confirm <controller name>): it is checked against the controller\n"+
				"  and against the project before anything is sent.\n", *commPath)
		return 2
	}

	// The project's logixd unless --agent or the environment names one;
	// a manifest that names its logixd is the only one this goes through
	// (two identical skids, the same name and address behind two logixds).
	if *agent == "" && os.Getenv("NAUTILUS_LOGIXD_URL") == "" {
		*agent = tgt.Agent
	}
	c := logixd.New(*agent, *token)
	rec.set(map[string]any{"agent": agentURL(c.BaseURL)})
	if msg := otherAgent(c.BaseURL, tgt.Agent); msg != "" {
		rec.Refused(msg)
		fmt.Fprintln(os.Stderr, "naut logix download: "+msg)
		return 4
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Minute)
	defer cancel()

	raw, err := os.ReadFile(fs.Arg(0))
	if err != nil {
		return fail(err)
	}
	o := deploy.Options{Client: c, Target: deploy.Target{CommPath: *commPath, Serial: tgt.Serial}, ProgramMode: *programMode,
		Confirm: *confirm, Plan: *planToken, ByFlags: deploy.ByFlagsAllowed}
	o.ChangeSignal = sessionSignal(&logixProject{host: tgt.Host, slot: tgt.Slot, port: tgt.Port})
	fmt.Fprintln(os.Stderr, "reading the controller and the file (nothing is sent)")
	plan, err := deploy.PlanACD(ctx, o, deploy.ACDDownload{File: filepath.Base(fs.Arg(0)), Raw: raw, DiscardEdits: *discardEdits, Replaces: *replaces})
	if err != nil {
		return fail(err)
	}
	rec.set(map[string]any{"serial": plan.Serial, "planNow": plan.Token, "modeBefore": plan.Mode, "sha256": plan.SHA256,
		"editsDiscarded": strings.Join(plan.Edits, ", ")})
	for _, l := range plan.Lines() {
		fmt.Println(l)
	}
	// The opt-in is for the controller target.logix names: the one this file
	// is of, or the one that is there now, which the plan then refuses to
	// replace by another project unless --replaces names it.
	if !strings.EqualFold(plan.ProjectController, tgt.Controller) && (plan.Empty || !strings.EqualFold(plan.Controller, tgt.Controller)) {
		msg := fmt.Sprintf("refusing a download confirmed by flags: %s is project %q, and the target.logix.downloads opt-in in %s covers controller %q; nothing sent",
			filepath.Base(fs.Arg(0)), plan.ProjectController, filepath.Join(*projectDir, project.ManifestName), tgt.Controller)
		rec.Refused(msg)
		fmt.Fprintln(os.Stderr, "naut logix download: "+msg)
		return 4
	}
	// keepBefore writes what is on the controller now to a file: the way back.
	before := ""
	keepBefore := func() error {
		if plan.Empty {
			return nil
		}
		acd, err := plan.Before(ctx)
		if err == nil {
			before, err = writeBefore(*keepDir, m.Name, plan.Controller, acd)
		}
		if err != nil {
			return fmt.Errorf("what is on the controller now could not be kept (--keep <dir> puts it elsewhere): %w; nothing sent", err)
		}
		rec.set(map[string]any{"before": before})
		fmt.Printf("  what is on the controller now is kept in %s\n    (an ACD, values included; --keep <dir> puts it elsewhere)\n", before)
		return nil
	}
	if err := plan.Confirm(); err != nil || !*yes {
		code := 1
		if !*yes {
			code, err = 2, errors.New("refusing a download without --yes; nothing sent")
			if plan.Refused != "" {
				err = fmt.Errorf("this download would be refused: %s; nothing sent", plan.Refused)
			}
		}
		rec.Refused(err.Error())
		readPlan := !*yes || errors.As(err, new(*deploy.ACDPlanAgainError))
		if plan.Refused == "" && readPlan {
			if kerr := keepBefore(); kerr != nil {
				fmt.Fprintln(os.Stderr, "naut logix download:", kerr)
				return 1
			}
		}
		fmt.Fprintln(os.Stderr, "naut logix download:", err)
		if plan.Refused == "" && readPlan {
			cmd := "naut logix download --yes"
			if inRunMode(plan.Mode) || plan.Mode == "" && !plan.Empty || *programMode {
				cmd += " --program-mode"
			}
			if *discardEdits {
				cmd += " --discard-edits"
			}
			for _, f := range [][2]string{{"replaces", *replaces}, {"keep", *keepDir}, {"project", *projectDir}} {
				if f[1] != "" {
					cmd += " --" + f[0] + " " + commandArg(goruntime.GOOS, f[1])
				}
			}
			cmd += fmt.Sprintf(" --confirm %s --plan %s", plan.Confirmation(), plan.Token)
			fmt.Fprint(os.Stderr, confirmLines(confirmLead, cmd, typed))
		}
		return code
	}
	if err := keepBefore(); err != nil {
		return fail(err)
	}

	s, err := plan.Open(ctx)
	if err != nil {
		return fail(err)
	}
	defer s.Close(context.Background())

	if _, err := s.SetCommPath(ctx, *commPath); err != nil {
		return fail(err)
	}
	mode, _ := s.Mode(ctx)
	if err := plan.Recheck(ctx, string(mode)); err != nil {
		return fail(err)
	}
	// The intent, durable before the controller is changed: a journal
	// that cannot take it refuses the download, nothing sent.
	note, err := rec.Intent()
	if err != nil {
		return fail(&deploy.RecordError{Err: err})
	}
	fmt.Println(deploy.LoudLine(*confirm, *commPath, c.BaseURL) + note)
	checked, evs, err := plan.Send(rec.withRef(ctx), s, string(mode))
	printEvents(evs)
	if errors.As(err, new(*deploy.PlanMismatchError)) {
		return fail(err) // the agent compared first: nothing was changed
	}
	if err != nil {
		// A plain download to a controller in Run: the SDK refused it
		// before it began, and nothing changed. The kind first: an answer
		// that the SDK service died is in doubt whatever it quotes.
		if !*programMode && !deploy.Unsettled(err) && strings.Contains(err.Error(), "RxE_INVALID_START_STATE") {
			return fail(err)
		}
		// Anything else may follow a partial download, or the switch to
		// Program mode the agent makes in the same call: in doubt, never
		// a plain failure.
		rec.Outcome(audit.ResultUnknown, outcomeUnknown, map[string]any{"step": "download", "reason": capText(err.Error(), 2000)})
		reportErr("download", err)
		fmt.Fprintf(os.Stderr, "\nOUTCOME UNKNOWN: the controller at %s may hold part or all of %s, and be stopped in Program mode.\n"+
			"Check what it runs before anything else: `naut logix drift --logic --comm-path ... <project.L5X>` compares\n"+
			"it with a project and changes nothing; `naut logix mode` reads its mode.\n", *commPath, filepath.Base(fs.Arg(0)))
		if before != "" {
			fmt.Fprintf(os.Stderr, "What was on the controller before is in %s.\n", before)
		}
		return 1
	}
	fmt.Printf("downloaded %s to %s\n%s\n", filepath.Base(fs.Arg(0)), *commPath, checked)
	modeAfter := ""
	if mode, err := s.Mode(ctx); err == nil {
		modeAfter = string(mode)
		fmt.Printf("controller is now %s — the SDK does not put it back in Run for you\n", mode)
	}
	// This command does not read the controller back: what it says is
	// that the download was taken, never that it was verified.
	rec.Outcome(audit.ResultOK, outcomeNotVerified, map[string]any{"modeAfter": modeAfter})
	if before != "" {
		back := "naut logix download"
		if !strings.EqualFold(plan.Controller, plan.ProjectController) {
			back += " --replaces " + plan.ProjectController
		}
		for _, f := range [][2]string{{"keep", *keepDir}, {"project", *projectDir}} {
			if f[1] != "" {
				back += " --" + f[0] + " " + commandArg(goruntime.GOOS, f[1])
			}
		}
		typed.dir = before
		fmt.Printf("what was on the controller before is in %s\n%s", before, confirmLines("This plans putting it back:", back, typed))
	}
	if _, err := s.GoOffline(context.Background()); err != nil {
		fmt.Fprintf(os.Stderr, "warning: going offline: %v\n", err)
	}
	return 0
}

// beforeClock is the time in a kept project's name. Tests set it.
var beforeClock = time.Now

// writeBefore writes the controller's project as it was before a download to
// a file of its own in dir, and says where. An existing file is never
// written over.
func writeBefore(dir, project, controller string, acd []byte) (string, error) {
	if dir == "" {
		// This is a person's or a pipeline's command, never a controller: the
		// systemd variables its shell may carry say nothing about it.
		sd, err := controllerStateDir("the controller's project", "", project, "", true, func(k string) string {
			return map[string]string{"XDG_STATE_HOME": os.Getenv("XDG_STATE_HOME")}[k]
		})
		if err != nil {
			return "", err
		}
		dir = filepath.Join(sd, "logix-before")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if len(acd) == 0 {
		return "", errors.New("the agent sent an empty file")
	}
	path := filepath.Join(dir, controller+"-"+beforeClock().Format("20060102-150405.000")+".ACD")
	f, err := os.OpenFile(path+".part", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	// Under its own name only once it is whole: nobody takes half a project
	// for the way back.
	defer os.Remove(f.Name())
	if _, err = f.Write(acd); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return "", err
	}
	if back, err := os.ReadFile(f.Name()); err != nil || !bytes.Equal(back, acd) {
		return "", errors.Join(fmt.Errorf("%s does not read back as written", f.Name()), err)
	}
	if _, err := os.Lstat(path); err == nil {
		return "", fmt.Errorf("%s exists already", path)
	}
	return path, os.Rename(f.Name(), path)
}

// downloadTarget is the target.logix a download confirmed by flags goes
// to: the project's, which must name the controller, allow downloads
// confirmed by flags, and be the controller at commPath ("" for the
// target's own). Anything else is refused, nothing sent: the exit status
// (4; 2 for a manifest that does not read) and the message are printed.
func downloadTarget(dir, commPath string) (m *project.Manifest, refusal string, code int) {
	refuse := func(format string, a ...any) (*project.Manifest, string, int) {
		fmt.Fprintf(os.Stderr, "naut logix download: refusing a download confirmed by flags: "+format+"; nothing sent\n", a...)
		return nil, "", 4
	}
	if dir == "" {
		return refuse("pass --project <dir>, a project whose nautilus.yaml has target.logix with this controller's comm-path and controller name and downloads: allowed. " +
			"--yes --confirm is what a script or pipeline can type, so the opt-in lives in a reviewed project file, never on the command line")
	}
	m, err := project.ReadManifest(os.DirFS(dir), "")
	if err != nil {
		fmt.Fprintln(os.Stderr, "naut logix download:", err)
		return nil, "", 2
	}
	manifest := filepath.Join(dir, project.ManifestName)
	if m.Target == nil || m.Target.Logix == nil {
		return refuse("%s declares no target: logix section", manifest)
	}
	tgt := m.Target.Logix
	allowed, err := tgt.DownloadsAllowed()
	if err != nil {
		fmt.Fprintf(os.Stderr, "naut logix download: %s: %v\n", manifest, err)
		return nil, "", 2
	}
	if !allowed {
		return refuse("%s does not allow it (target.logix.downloads is not allowed; the default is refused). Set target.logix.downloads: allowed to let a script or pipeline download to this controller", manifest)
	}
	// Allowed: the refusals from here on are the caller's to record in
	// the project's journal before it says them.
	why := ""
	switch {
	case tgt.CommPath == "":
		why = fmt.Sprintf("%s sets no target.logix.comm-path: the opt-in covers the controller it names", manifest)
	case strings.TrimSpace(tgt.Controller) == "":
		why = fmt.Sprintf("%s sets no target.logix.controller: the opt-in covers the controller it names", manifest)
	case commPath != "" && !sameCommPath(commPath, tgt.CommPath):
		why = fmt.Sprintf("--comm-path %s is not %s's target.logix.comm-path %q, and the opt-in covers that controller only", commPath, manifest, tgt.CommPath)
	}
	if why != "" {
		return m, "refusing a download confirmed by flags: " + why + "; nothing sent", 4
	}
	return m, "", 0
}

// --- drift ----------------------------------------------------------------

func runLogixDrift(args []string) int {
	fs := flag.NewFlagSet("logix drift", flag.ContinueOnError)
	agent, token := agentFlags(fs)
	commPath := fs.String("comm-path", "", "controller to upload from (required)")
	keep := fs.String("keep", "", "also write the controller's L5X here")
	asJSON := fs.Bool("json", false, "print one JSON object on stdout (schema, ok, drift, logic, differences) instead of text; the exit codes stay")
	logic := fs.Bool("logic", false, "compare logic only — programs, routines, rungs and tag shapes, never tag values, which move on a running controller")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 || *commPath == "" {
		fmt.Fprintln(os.Stderr, "usage: naut logix drift --comm-path <path> <repo.L5X>")
		return 2
	}
	repoPath := fs.Arg(0)
	repoRaw, err := os.ReadFile(repoPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "naut logix drift:", err)
		return 1
	}
	// A detailed export and a basic one of the SAME project differ by
	// megabytes of module- and product-defined types, so the controller's
	// export has to be the same kind as the file we are comparing it with.
	repoFile, err := l5x.Parse(repoRaw)
	if err != nil {
		fmt.Fprintln(os.Stderr, "naut logix drift:", repoPath, err)
		return 1
	}
	if repoFile.Partial() {
		fmt.Fprintf(os.Stderr, "naut logix drift: %s is a partial export (TargetType=%q); "+
			"drift needs a whole-controller export\n", repoPath, repoFile.TargetType)
		return 2
	}
	detailed := repoFile.Detailed()

	c := logixd.New(*agent, *token)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Minute)
	defer cancel()

	runID := newRunID()
	acdRel := path.Join(runID, "controller.ACD")
	l5xRel := path.Join(runID, "controller.L5X")

	// Upload what is ACTUALLY in the controller, then render it as L5X so
	// it can be compared with the repo on equal terms.
	evs, err := c.UploadToNew(ctx, *commPath, acdRel)
	printEvents(evs)
	if err != nil {
		return reportErr("drift", err)
	}
	res, evs, err := c.Convert(ctx, acdRel, l5xRel, detailed)
	printEvents(evs)
	if err != nil {
		return reportErr("drift", err)
	}
	ctrlRaw, err := c.GetFile(ctx, l5xRel)
	if err != nil {
		return reportErr("drift", err)
	}
	if *keep != "" {
		if err := os.WriteFile(*keep, ctrlRaw, 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "warning: --keep: %v\n", err)
		}
	}
	_ = res

	if *logic {
		ctrlFile, err := l5x.Parse(ctrlRaw)
		if err != nil {
			fmt.Fprintln(os.Stderr, "naut logix drift: controller export:", err)
			return 1
		}
		diffs := l5x.LogicDiff(l5x.LogicOf(repoFile), l5x.LogicOf(ctrlFile))
		if *asJSON {
			return driftJSON(len(diffs) > 0, true, diffs, *commPath, repoPath)
		}
		if len(diffs) == 0 {
			fmt.Printf("no logic drift — the controller at %s runs the logic in %s\n", *commPath, repoPath)
			return 0
		}
		fmt.Printf("LOGIC DRIFT — %d difference(s) between %s (first) and the controller at %s (second)\n", len(diffs), repoPath, *commPath)
		for _, d := range diffs {
			fmt.Println("  " + d)
		}
		return 1
	}

	// Normalization is what makes this a comparison rather than a diff of
	// timestamps: every export stamps a new ExportDate.
	opts := l5x.NormalizeOptions{}
	if *asJSON {
		return driftJSON(!l5x.Equivalent(repoRaw, ctrlRaw, opts), false, nil, *commPath, repoPath)
	}
	if l5x.Equivalent(repoRaw, ctrlRaw, opts) {
		fmt.Printf("no drift — the controller at %s matches %s\n", *commPath, repoPath)
		return 0
	}
	fmt.Printf("DRIFT — the controller at %s does not match %s\n", *commPath, repoPath)
	a, b := l5x.Normalize(repoRaw, opts), l5x.Normalize(ctrlRaw, opts)
	fmt.Printf("  repo:       %d bytes normalized\n", len(a))
	fmt.Printf("  controller: %d bytes normalized\n", len(b))
	if *keep != "" {
		fmt.Printf("  the controller's export is at %s — diff it against %s\n", *keep, repoPath)
	} else {
		fmt.Println("  re-run with --keep <path> to get the controller's export and diff it")
	}
	return 1
}

// driftJSON is drift --json: one object, the exit code the text form gives.
// differences lists each difference with --logic and is empty without it
// (the whole-export comparison says only that they differ).
func driftJSON(drift, logic bool, diffs []string, commPath, repo string) int {
	if diffs == nil {
		diffs = []string{}
	}
	out := map[string]any{"schema": 1, "ok": !drift, "drift": drift, "logic_only": logic, "comm_path": commPath, "repo": repo, "differences": diffs}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(out)
	if drift {
		return 1
	}
	return 0
}

// --- upload ---------------------------------------------------------------

// runLogixUpload writes what is actually in a controller as L5X: the
// project a reader or a viewer starts from when there is no repo file, or
// none it trusts. It only reads the controller.
func runLogixUpload(args []string) int {
	fs := flag.NewFlagSet("logix upload", flag.ContinueOnError)
	agent, token := agentFlags(fs)
	commPath := fs.String("comm-path", "", "controller to upload from")
	out := fs.String("o", "-", "where to write the L5X (- is stdout)")
	detailed := fs.Bool("detailed", false, "a detailed export (References, Context, ProductDefinedTypes, IOTags); the default lean export diffs better")
	keepACD := fs.Bool("keep-acd", false, "also keep the uploaded ACD, the backup Studio 5000 restores from, as <-o without its extension>.ACD; an existing file is overwritten, like -o (needs -o)")
	// Flags may follow the project directory, as they may follow the file of
	// `naut logix diff`.
	var dirs []string
	for {
		if err := fs.Parse(args); err != nil {
			return 2
		}
		if fs.NArg() == 0 {
			break
		}
		dirs = append(dirs, fs.Arg(0))
		args = fs.Args()[1:]
	}
	acdDst := ""
	if *keepACD {
		if *out == "-" {
			fmt.Fprintln(os.Stderr, "naut logix upload: --keep-acd needs -o file.L5X to put the ACD beside")
			return 2
		}
		acdDst = strings.TrimSuffix(*out, filepath.Ext(*out)) + ".ACD"
		if acdDst == *out {
			fmt.Fprintf(os.Stderr, "naut logix upload: -o %s would be overwritten by the ACD; name the L5X something else\n", *out)
			return 2
		}
	}
	// Either --comm-path, or a project directory whose target: logix names
	// the controller (and, failing --agent and the variable, the agent).
	if len(dirs) == 1 {
		// An upload only reads: a project of several tasks, or a recorded
		// Logix program (target.logix.programs), still names its controller.
		p, err := loadLogixProjectTask(dirs[0], 0, false)
		if err != nil {
			fmt.Fprintln(os.Stderr, "naut logix upload:", err)
			return 2
		}
		if *commPath == "" {
			*commPath = p.target.CommPath
		} else if p.target.CommPath != "" && *commPath != p.target.CommPath {
			fmt.Fprintf(os.Stderr, "naut logix upload: --comm-path %s is not the project's target.logix.comm-path %s; pass one or the other\n", *commPath, p.target.CommPath)
			return 2
		}
		if *agent == "" && os.Getenv("NAUTILUS_LOGIXD_URL") == "" {
			*agent = p.agent
		}
	}
	if len(dirs) == 1 && *commPath == "" {
		fmt.Fprintf(os.Stderr, "naut logix upload: %s names no controller: set target.logix.comm-path (the FactoryTalk Linx path) in its nautilus.yaml, or pass --comm-path\n", dirs[0])
		return 2
	}
	if len(dirs) > 1 || *commPath == "" {
		fmt.Fprintln(os.Stderr, "usage: naut logix upload [-o file.L5X [--keep-acd]] [--detailed] (--comm-path <path> | <project-dir>)")
		return 2
	}

	c := logixd.New(*agent, *token)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	// The L5X is written before the ACD is renamed into place.
	wroteL5X := false
	var writeL5X func([]byte) error
	if acdDst != "" {
		writeL5X = func(raw []byte) error {
			if err := os.WriteFile(*out, raw, 0o644); err != nil {
				return &l5xWriteError{err}
			}
			wroteL5X = true
			return nil
		}
	}
	raw, evs, err := c.UploadL5XKeepACD(ctx, *commPath, newRunID(), *detailed, acdDst, writeL5X)
	printEvents(evs)
	var acdErr *logixd.ACDKeepError
	var l5xErr *l5xWriteError
	if errors.As(err, &l5xErr) {
		fmt.Fprintln(os.Stderr, "naut logix upload:", l5xErr.err)
		return 1
	}
	if err != nil && !errors.As(err, &acdErr) {
		return reportErr("upload", err)
	}
	if *out == "-" {
		if _, err := os.Stdout.Write(raw); err != nil {
			fmt.Fprintln(os.Stderr, "naut logix upload:", err)
			return 1
		}
		return 0
	}
	if !wroteL5X {
		if err := os.WriteFile(*out, raw, 0o644); err != nil {
			fmt.Fprintln(os.Stderr, "naut logix upload:", err)
			return 1
		}
	}
	fmt.Fprintf(os.Stderr, "uploaded %s → %s (%d bytes)\n", *commPath, *out, len(raw))
	if acdErr != nil {
		fmt.Fprintf(os.Stderr, "naut logix upload: the L5X was written but the ACD was NOT kept (%v); %s was not written or changed\n", acdErr.Err, acdDst)
		return 1
	}
	if acdDst != "" {
		fi, _ := os.Stat(acdDst)
		fmt.Fprintf(os.Stderr, "kept the ACD → %s (%d bytes)\n", acdDst, fi.Size())
	}
	return 0
}

// l5xWriteError is the L5X of an upload that could not be written, so
// the ACD beside it was not put in place either.
type l5xWriteError struct{ err error }

func (e *l5xWriteError) Error() string { return e.err.Error() }

// wrapIndent breaks text to width and prefixes every line, so a remedy sits
// under its gate as a readable block rather than one long line.
func wrapIndent(text string, width int, indent string) []string {
	words := strings.Fields(text)
	if len(words) == 0 {
		return nil
	}
	var out []string
	line := words[0]
	for _, w := range words[1:] {
		if len(line)+1+len(w) > width {
			out = append(out, indent+line)
			line = w
			continue
		}
		line += " " + w
	}
	return append(out, indent+line)
}

// --- mode -----------------------------------------------------------------

// runLogixMode reads or changes a controller's mode. A change is a
// consequential act — Program stops the logic, Run starts it against
// whatever the outputs are wired to — so it needs --yes, like download,
// and a project whose manifest names the controller and says
// target.logix.writes: allowed: the project form, or --project beside
// --comm-path, which must then be the manifest's. Given a manifest that
// sets audit.path, a change leaves an intent in its journal before it is
// asked of the controller, then how it ended (#1795): a journal it cannot
// write refuses it. Reading the mode needs no project.
func runLogixMode(args []string) (code int) {
	fs := flag.NewFlagSet("logix mode", flag.ContinueOnError)
	agent, token := agentFlags(fs)
	commPath := fs.String("comm-path", "", "controller (required)")
	projFlag := fs.String("project", "", "project directory whose nautilus.yaml names the controller (a mode change needs one)")
	yes := fs.Bool("yes", false, "confirm a mode change")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	// Either --comm-path, or a project directory whose target: logix names
	// the controller — the form with no quoting at all, which is what a
	// shell permission rule can match.
	args = fs.Args()
	projDir := *projFlag
	if projDir == "" && *commPath == "" && len(args) > 0 {
		if st, err := os.Stat(args[len(args)-1]); err == nil && st.IsDir() {
			projDir, args = args[len(args)-1], args[:len(args)-1]
		}
	}
	var proj *writeTarget
	if projDir != "" {
		w, err := readWriteTarget(projDir)
		if err != nil {
			fmt.Fprintln(os.Stderr, "naut logix mode:", err)
			return 2
		}
		proj = &w
	}
	asked := *commPath
	if *commPath == "" && proj != nil {
		*commPath = proj.commPath
	}
	if len(args) > 1 || *commPath == "" {
		fmt.Fprintln(os.Stderr, "usage: naut logix mode [--yes run|program|test] (<project-dir> | --comm-path <path> [--project <dir>])")
		return 2
	}
	var want logixd.RequestedMode
	if len(args) == 1 {
		switch strings.ToLower(args[0]) {
		case "run":
			want = logixd.ModeRun
		case "program":
			want = logixd.ModeProgram
		case "test":
			want = logixd.ModeTest
		default:
			fmt.Fprintln(os.Stderr, "naut logix mode: the modes are run, program and test")
			return 2
		}
		if !*yes {
			fmt.Fprintf(os.Stderr, "naut logix mode: refusing to put %s in %s without --yes\n", *commPath, want)
			return 2
		}
		if proj == nil {
			fmt.Fprintln(os.Stderr, "naut logix mode: a mode change needs --project <dir> (or the project directory), whose nautilus.yaml names this controller and says target.logix.writes: allowed; nothing sent")
			return 4
		}
	}

	// A project that names its logixd (target.logix.agent) is read and
	// changed through that one: --agent or the environment may only
	// repeat it (#1835).
	if proj != nil {
		if *agent == "" && os.Getenv("NAUTILUS_LOGIXD_URL") == "" {
			*agent = proj.agent
		}
		if want == "" {
			if msg := otherModeAgent(logixd.New(*agent, "").BaseURL, proj.agent); msg != "" {
				fmt.Fprintln(os.Stderr, "naut logix mode: "+msg)
				return 4
			}
		}
	}
	c := logixd.New(*agent, *token)
	// A change goes only where target.logix.writes allows it, at the comm
	// path and through the logixd the manifest names: refused, and
	// journalled when the manifest sets audit.path, before anything is
	// asked of the controller.
	if want != "" {
		if gate := proj.gate(asked, c.BaseURL, false, string(want)); gate != nil {
			fmt.Fprintln(os.Stderr, "naut logix mode: "+gate.Error())
			journalWriteRefusal(*proj, "naut logix mode", actionLogixMode, "",
				map[string]any{"commPath": proj.commPath, "askedCommPath": asked, "modeWanted": string(want), "agent": agentURL(c.BaseURL)}, gate.Error(), *token)
			return 4
		}
	}
	// A change to a project's controller leaves its entries in the
	// project's journal, when the manifest names one.
	var rec *downloadAudit
	if want != "" {
		var err error
		rec, err = openOptionalAudit(proj.audit, "naut logix mode", actionLogixMode, "a mode change", os.Getenv, os.Stderr)
		if err != nil {
			fmt.Fprintf(os.Stderr, "naut logix mode: %s: %v\n", filepath.Join(projDir, project.ManifestName), err)
			return 4
		}
		defer func() { rec.Close(code) }()
		rec.keepSecret(*token)
		rec.keepSecret(os.Getenv("NAUTILUS_LOGIXD_TOKEN"))
		rec.setTarget(proj.controller)
		rec.set(map[string]any{"commPath": *commPath, "modeWanted": string(want), "agent": agentURL(c.BaseURL)})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	// The SDK changes a controller's mode through a project that is
	// correlated with it, so the project comes from the controller.
	rel := path.Join(newRunID(), "controller.ACD")
	if evs, err := c.UploadToNew(ctx, *commPath, rel); err != nil {
		printEvents(evs)
		return reportErr("mode", err)
	}
	s, err := c.Open(ctx, rel)
	if err != nil {
		return reportErr("mode", err)
	}
	defer s.Close(context.Background())
	if _, err := s.SetCommPath(ctx, *commPath); err != nil {
		return reportErr("mode", err)
	}
	mode, err := s.Mode(ctx)
	if err != nil {
		return reportErr("mode", err)
	}
	if want == "" {
		fmt.Printf("%s is %s\n", *commPath, mode)
		return 0
	}
	rec.set(map[string]any{"modeBefore": string(mode)})
	note, err := rec.Intent()
	if err != nil {
		rec.Refused(fmt.Sprintf("the intent could not be journalled: %v", err))
		fmt.Fprintf(os.Stderr, "naut logix mode: the mode change's audit entry could not be written before it (%v): nothing sent\n", err)
		return 4
	}
	if note != "" {
		fmt.Fprintln(os.Stderr, strings.TrimPrefix(note, "; "))
	}
	after, err := s.SetMode(rec.withRef(ctx), want)
	if err != nil {
		code := reportErr("mode", err)
		if deploy.Unsettled(err) { // #1759
			rec.Outcome(audit.ResultUnknown, outcomeUnknown, map[string]any{"reason": capText(err.Error(), 2000)})
			fmt.Fprintf(os.Stderr, "\nOUTCOME UNKNOWN: the controller at %s may have changed to %s, or be changing.\n"+
				"Read its mode before anything else: `naut logix mode --comm-path ...` changes nothing.\n", *commPath, want)
		} else if now, rerr := s.Mode(ctx); rerr == nil && now == mode {
			// The agent answered, and the controller is still in the
			// mode it was in: the SDK refused the change.
			rec.Refused(err.Error())
		} else {
			// logixd changes the mode and then reads it back in one
			// call: an error from the read-back may follow a change.
			// Still in doubt unless the controller says it did not move.
			rec.Outcome(audit.ResultUnknown, outcomeUnknown, map[string]any{"reason": capText(err.Error(), 2000), "modeNow": string(now)})
			fmt.Fprintf(os.Stderr, "\nOUTCOME UNKNOWN: the agent answered with an error, but the controller at %s is no longer in %s (or its mode cannot be read).\n"+
				"Read its mode before anything else: `naut logix mode --comm-path ...` changes nothing.\n", *commPath, mode)
		}
		return code
	}
	rec.Outcome(audit.ResultOK, outcomeModeChanged, map[string]any{"modeAfter": string(after)})
	fmt.Printf("%s: %s → %s\n", *commPath, mode, after)
	return 0
}
