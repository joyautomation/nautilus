package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/siemens/importer"
	"github.com/joyautomation/nautilus/siemens/tiad"
)

const siemensPullUsage = `naut siemens pull — bring a change made on the CPU back into the project

Usage:
  naut siemens pull [--check] --trust-certificate SHA256 [flags] [dir]

Uploads the CPU's program into a scratch project on the agent and compares
it, block by block, with TIA Portal's export of the project its last deploy
loaded (the deploy record's archive), or with what the last pull took since.
On the CPU it reads only: nothing is loaded or changed there.

A block only the CPU changed is brought into the project's .st file: the
statements that changed become ST, everything else in the file stays as it
is, comments included. The new ST is then written to SCL again, and the pull
goes ahead only when that is what the CPU has. An edit that is not written
as nautilus writes it (n := n + 1, a timer's Q read from the timer, +=) is
taken too, and said: the next deploy writes it nautilus's way.

All or nothing: when a block is STOPPED no file changes. That is a block
changed on both sides, or a change a pull does not take: a call, a loop or
an instruction (only their constants), a declaration, a tag (the lines for
nautilus.yaml are shown), a block of the project's library, a ladder,
function block diagram or chart, a block that is new or gone.

What was taken is noted in ` + siemensPulledName + `; commit it with the change.
The next deploy still asks for --accept-outside-changes.

Only blocks named with the block prefix (naut_) are compared; others are
named when they differ. Running values do not count. Not covered: hardware,
users, certificates, tag tables and their user constants, software and
safety units, and technology objects. A block TIA will not export (know-how
protected, not consistent) fails the whole pull.

Flags:
  --check       only say what changed on the CPU since the last deploy, with
                a line diff; write nothing
  --trust-certificate SHA256  the CPU's communication certificate, compared
                              before the upload (required)
  --agent URL   tiad URL (default: $NAUTILUS_TIAD_URL, then
                target.siemens.agent, then ` + tiad.DefaultURL + `)
  --json        print one JSON object on stdout instead of text

Secrets come from the environment (or NAME_FILE), never flags:
  NAUTILUS_TIAD_TOKEN                      the agent's token
  NAUTILUS_SIEMENS_FULL_ACCESS_PASSWORD    the CPU user "nautilus", when the
                                           CPU asks credentials going online

Verdicts: SAME, TAKEN (the CPU's change is in the project), KEPT (only the
project changed), CHANGED (on the CPU, not taken), OUTSIDE (not nautilus's
block), STOPPED. With --check: SAME, CHANGED, ADDED, OUTSIDE, and STOPPED
for a block of ours that could not be read.

Exit status: 0 done, 1 it failed, 2 a usage or configuration error, 5 a
block is STOPPED and no file changed.
`

type siemensPullOptions struct {
	dir, agentFlag, trustCertificate string
	asJSON, checkOnly                bool
	getenv                           func(string) string
	stdout, stderr                   io.Writer
}

// siemensPullReport is the one JSON object --json prints.
type siemensPullReport struct {
	Schema   int            `json:"schema"`
	OK       bool           `json:"ok"`
	Stopped  bool           `json:"stopped"`
	Address  string         `json:"address"`
	Deploy   string         `json:"deploy"`
	Summary  map[string]int `json:"summary"`
	Items    []pullItem     `json:"items"`
	Files    []string       `json:"files,omitempty"` // the project files a pull changed
	Warnings []string       `json:"warnings"`
	Error    string         `json:"error,omitempty"`
}

func runSiemensPull(args []string) int {
	o := siemensPullOptions{getenv: os.Getenv, stdout: os.Stdout, stderr: os.Stderr}
	if err := parseSiemensPullFlags(&o, args, os.Stderr); err != nil {
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return siemensPull(ctx, o)
}

// parseSiemensPullFlags fills o from the command line.
func parseSiemensPullFlags(o *siemensPullOptions, args []string, stderr io.Writer) error {
	fs := flag.NewFlagSet("siemens pull", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, siemensPullUsage) }
	fs.BoolVar(&o.checkOnly, "check", false, "report what changed on the CPU; write nothing")
	fs.StringVar(&o.trustCertificate, "trust-certificate", "", "the CPU's communication certificate, SHA-256")
	fs.StringVar(&o.agentFlag, "agent", "", "tiad URL")
	fs.BoolVar(&o.asJSON, "json", false, "print one JSON object")
	if err := fs.Parse(args); err != nil {
		return err
	}
	refuse := func(msg string) error {
		fmt.Fprintln(stderr, "naut siemens pull: "+msg)
		return errors.New(msg)
	}
	switch {
	case fs.NArg() > 1:
		return refuse("one project directory at most")
	case o.trustCertificate == "":
		return refuse("--trust-certificate is required: the upload trusts only the CPU certificate you name")
	case !validPin(o.trustCertificate):
		return refuse("--trust-certificate is not a SHA-256 fingerprint")
	}
	o.dir = "."
	if fs.NArg() == 1 {
		o.dir = fs.Arg(0)
	}
	return nil
}

// siemensPuller is one run's state.
type siemensPuller struct {
	o      siemensPullOptions
	client *tiad.Client
	rep    siemensPullReport
	prefix string
}

// say is the running account: with --json stdout holds the object alone.
func (p *siemensPuller) say(f string, a ...any) {
	w := p.o.stdout
	if p.o.asJSON {
		w = p.o.stderr
	}
	fprintf(w, f+"\n", a...)
}

func (p *siemensPuller) warn(f string, a ...any) {
	s := fmt.Sprintf(f, a...)
	p.rep.Warnings = append(p.rep.Warnings, s)
	p.say("WARNING: %s", s)
}

func (p *siemensPuller) finish(code int, err error) int {
	p.rep.OK = code == 0
	p.rep.Stopped = code == exitPullStopped
	if err != nil {
		p.rep.Error = err.Error()
		fmt.Fprintf(p.o.stderr, "naut siemens pull: %v\n", err)
	}
	if p.o.asJSON {
		enc := json.NewEncoder(p.o.stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(p.rep)
	}
	return code
}

// Scratch projects. The dot is what siemensProjectName never writes, so
// neither is ever a deploy's own project.
const (
	siemensPullDeployed = ".pull-deployed"
	siemensPullCPU      = ".pull-cpu"
	siemensPullDir      = "naut-pull"
)

func siemensPull(ctx context.Context, o siemensPullOptions) int {
	p := &siemensPuller{o: o, rep: siemensPullReport{Schema: 1, Summary: map[string]int{}, Items: []pullItem{}, Warnings: []string{}}}
	manifest := filepath.Join(o.dir, project.ManifestName)
	m, err := project.ReadManifest(os.DirFS(o.dir), "")
	if err != nil {
		return p.finish(2, err)
	}
	if m.Target == nil || m.Target.Siemens == nil {
		return p.finish(2, fmt.Errorf("%s declares no target: siemens section", manifest))
	}
	tgt := m.Target.Siemens
	p.prefix = tgt.Prefix()
	st, _, err := siemensStation(o.dir, tgt.Station)
	if err != nil {
		return p.finish(2, err)
	}
	address := st.CPU.Address
	if address == "" {
		return p.finish(2, fmt.Errorf("%s: target.siemens.station.cpu.address is empty: no CPU to read", manifest))
	}
	p.rep.Address = address
	if p.client, err = siemensTiadClient(o.getenv, o.agentFlag, tgt.Agent); err != nil {
		return p.finish(2, err)
	}
	password, err := siemensSecret(o.getenv, "NAUTILUS_SIEMENS_FULL_ACCESS_PASSWORD")
	if err != nil {
		return p.finish(2, err)
	}
	var online *tiad.OnlineSecrets
	if password != "" {
		online = &tiad.OnlineSecrets{FullAccessPassword: password}
	}

	// The project first: one that does not write has nothing to compare.
	var proj importer.Project
	if !o.checkOnly {
		if proj, err = siemensPullProject(o.dir); err == nil {
			_, err = proj.Write(proj.Files)
		}
		if err != nil {
			return p.finish(2, err)
		}
	}

	// An agent from before #2218 takes a pin it compared with nothing.
	h, err := p.client.Health(ctx)
	if err != nil {
		return p.finish(1, fmt.Errorf("the agent: %s", tiadMessage(err)))
	}
	if !h.CertificateCheck {
		return p.finish(1, fmt.Errorf("%s; nothing was sent to the CPU", oldCertificateMessage))
	}

	list, err := p.client.Deploys(ctx, address)
	if err != nil {
		return p.finish(1, fmt.Errorf("the deploy record: %w", err))
	}
	rec := latestLoad(list)
	if rec == nil {
		return p.finish(1, fmt.Errorf("no deploy record for the CPU at %s: nothing to compare with (naut siemens deploy --download makes one)", address))
	}
	p.rep.Deploy = rec.ID
	p.say("checking the CPU at %s against deploy %s (%s, %s)", address, rec.ID, rec.Status, rec.At)
	if !o.checkOnly && (rec.Status != tiad.DeployLoaded || list.UnreadableLines > 0) {
		// The CPU may then hold an older program than the archive, and a
		// pull would take the newest deploy back out of the project.
		return p.finish(1, fmt.Errorf("deploy %s is in doubt (status %s, %d journal line(s) the agent cannot read): a pull cannot tell an edit on the CPU from it; deploy again, or look with --check", rec.ID, rec.Status, list.UnreadableLines))
	}
	if rec.Status != tiad.DeployLoaded {
		p.warn("deploy %s is in doubt: a change may be its unfinished load", rec.ID)
	}
	if list.UnreadableLines > 0 {
		p.warn("%d journal line(s) the agent cannot read: one may be a newer deploy", list.UnreadableLines)
	}

	name := siemensProjectName(m.Name)
	// A directory of this run's own: TIA does not export over a file, and a
	// run that was interrupted leaves some behind.
	exports := fmt.Sprintf("%s/%d", name, time.Now().UnixNano())

	// What was deployed first: a broken archive then fails before the CPU
	// is reached.
	p.say("reading what deploy %s loaded (its archive, on the agent)...", rec.ID)
	ad, err := p.client.AdoptProject(ctx, tiad.AdoptRequest{Name: name + siemensPullDeployed, Deploy: rec.ID, Replace: true, Address: address})
	if err != nil {
		return p.finish(1, fmt.Errorf("the archive of deploy %s: %s", rec.ID, tiadMessage(err)))
	}
	s, err := p.client.Open(ctx, ad.Project)
	if err != nil {
		return p.finish(1, fmt.Errorf("open the archive of deploy %s: %s", rec.ID, tiadMessage(err)))
	}
	deployed, err := p.export(ctx, s, exports+"/deployed")
	err = errors.Join(err, p.close(ctx, s))
	if err != nil {
		return p.finish(1, err)
	}

	// Never into the adopted copy: its own certificate is one the agent
	// refuses to compare a pin with (#2223).
	p.say("uploading the CPU's program (read-only)...")
	host := tiad.Station{CPU: st.CPU}
	host.CPU.ConfigurationProtection = tiad.ProtectNone
	host.CPU.AccessControl = tiad.AccessKeep
	s, err = p.client.CreateProject(ctx, name+siemensPullCPU, host, tiad.Secrets{})
	if err != nil {
		return p.finish(1, fmt.Errorf("the project to upload into: %s", tiadMessage(err)))
	}
	var cpu map[string][]byte
	ur, err := s.UploadWith(ctx, tiad.UploadRequest{TrustCertificate: o.trustCertificate, Secrets: online})
	if err != nil {
		err = fmt.Errorf("upload: %s", tiadMessage(err))
	} else {
		if line := certificateLine(ur.CertificateCheck, o.trustCertificate); strings.HasPrefix(line, "WARNING: ") {
			p.warn("%s", strings.TrimPrefix(line, "WARNING: "))
		} else {
			p.say("  %s", line)
		}
		for _, q := range ur.TrustedBlindly {
			p.warn("the agent trusted blindly: %s", q)
		}
		if ur.CPUError != "" {
			p.warn("the uploaded project's CPU could not be read: %s", ur.CPUError)
		}
		cpu, err = p.export(ctx, s, exports+"/cpu")
	}
	err = errors.Join(err, p.close(ctx, s))
	if err != nil {
		return p.finish(1, err)
	}

	if o.checkOnly {
		p.rep.Items = compareSiemensExports(p.prefix, deployed, cpu)
	} else if err := p.write(proj, deployed, cpu); err != nil {
		return p.finish(1, err)
	}
	code := 0
	for _, it := range p.rep.Items {
		p.rep.Summary[strings.ToLower(it.Verdict)]++
		if it.Verdict == siemensStopped {
			code = exitPullStopped
		}
	}
	p.print()
	return p.finish(code, nil)
}

// write brings what the CPU changed into the project's files, or stops.
func (p *siemensPuller) write(proj importer.Project, deployed, cpu map[string][]byte) error {
	had, err := readSiemensPulled(p.o.dir, p.rep.Deploy)
	if err != nil {
		return err
	}
	plan, err := planSiemensPull(proj, deployed, cpu, had)
	if err != nil {
		return err
	}
	p.rep.Items = plan.items
	if plan.stopped() {
		return nil
	}
	if err := plan.apply(p.o.dir, proj.Files); err != nil {
		p.rep.Items = []pullItem{} // none of them holds
		return err
	}
	p.rep.Files = slices.Sorted(maps.Keys(plan.files))
	return nil
}

func (p *siemensPuller) print() {
	for _, it := range p.rep.Items {
		p.say("  %-7s %s %s", it.Verdict, it.Kind, it.Name)
		for _, d := range it.Details {
			p.say("            %s", d)
		}
	}
	n := p.rep.Summary
	switch {
	case !p.o.checkOnly && n["stopped"] > 0:
		p.say("STOPPED: %d block(s), see above; no file was changed", n["stopped"])
	case !p.o.checkOnly && n["taken"] > 0:
		p.say("TAKEN: %d block(s) from the CPU, into %s; %d kept, %d the same", n["taken"], strings.Join(p.rep.Files, ", "), n["kept"], n["same"])
		p.say("  look at the change and commit it with %s; the next deploy still asks for --accept-outside-changes", siemensPulledName)
	case !p.o.checkOnly:
		p.say("SAME: the CPU has no change the project lacks; %d kept, %d the same, no file was changed", n["kept"], n["same"])
	case n["stopped"] > 0:
		p.say("STOPPED: %d block(s) could not be read; %d changed, %d new, %d outside nautilus's, %d the same", n["stopped"], n["changed"], n["added"], n["outside"], n["same"])
	case n["changed"]+n["added"]+n["outside"] > 0:
		p.say("CHANGED: %d block(s) changed, %d new and %d outside nautilus's on the CPU since deploy %s; %d the same", n["changed"], n["added"], n["outside"], p.rep.Deploy, n["same"])
	case n["same"] > 0:
		p.say("SAME: the CPU's blocks are those of deploy %s", p.rep.Deploy)
	}
	if n["same"]+n["changed"]+n["added"]+n["stopped"]+n["taken"]+n["kept"] == 0 {
		p.warn("no block named %q... on either side: nothing of nautilus's was compared (has target.siemens.block-prefix changed since the deploy?)", p.prefix)
	}
	p.say("  not covered: hardware, users, certificates, running values, tag tables and user constants, software and safety units, technology objects")
}

// export exports the session's blocks and types as XML and fetches them.
func (p *siemensPuller) export(ctx context.Context, s *tiad.Session, sub string) (map[string][]byte, error) {
	dir := siemensPullDir + "/" + sub
	res, err := s.Export(ctx, tiad.ExportRequest{Dir: dir, Blocks: "xml"})
	if err != nil {
		return nil, fmt.Errorf("export: %s", tiadMessage(err))
	}
	out := map[string][]byte{}
	for _, f := range res.Files {
		b, err := p.client.GetFile(ctx, f)
		if err != nil {
			return nil, fmt.Errorf("fetch %s: %s", f, tiadMessage(err))
		}
		out[strings.TrimPrefix(f, dir+"/")] = b
		if err := p.client.DeleteFile(context.WithoutCancel(ctx), f); err != nil {
			p.warn("%s was not removed from the agent (%v)", f, err)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("export: the agent wrote no block")
	}
	return out, nil
}

// close closes s without saving, also once ctx ended: an open session
// makes the next command busy.
func (p *siemensPuller) close(ctx context.Context, s *tiad.Session) error {
	if err := s.Close(context.WithoutCancel(ctx)); err != nil {
		return fmt.Errorf("the session %s is left open (%v): close it (DELETE /v1/sessions/%s)", s.ID, err, s.ID)
	}
	return nil
}
