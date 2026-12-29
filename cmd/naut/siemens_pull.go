package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/siemens/tiad"
)

const siemensPullUsage = `naut siemens pull --check — what changed on the CPU since its last deploy?

Usage:
  naut siemens pull --check --trust-certificate SHA256 [flags] [dir]

Uploads the CPU's program into a scratch project on the agent and compares
it, block by block, with TIA Portal's export of the project its last deploy
loaded (the deploy record's archive, not your local files: what you have
edited since does not count). Changed blocks are shown with a line diff.
It reads only: nothing is loaded or changed on the CPU, and no project file
or deploy project is written.

Only blocks named with the block prefix (naut_) are compared; others are
named when they differ. Running values do not count. Not covered: hardware,
users, certificates, tag tables and their user constants, software and
safety units, and technology objects. A block TIA will not export (know-how
protected, not consistent) fails the whole check. Writing a change back into
the project is not built yet, so --check is required.

Flags:
  --trust-certificate SHA256  the CPU's communication certificate, compared
                              before the upload (required)
  --agent URL   tiad URL (default: $NAUTILUS_TIAD_URL, then
                target.siemens.agent, then ` + tiad.DefaultURL + `)
  --json        print one JSON object on stdout instead of text

Secrets come from the environment (or NAME_FILE), never flags:
  NAUTILUS_TIAD_TOKEN                      the agent's token
  NAUTILUS_SIEMENS_FULL_ACCESS_PASSWORD    the CPU user "nautilus", when the
                                           CPU asks credentials going online

Verdicts: SAME, CHANGED, ADDED, OUTSIDE (not nautilus's block), STOPPED (a
block of ours that could not be read).

Exit status: 0 the check ran (with or without changes), 1 it failed, 2 a
usage or configuration error, 5 it ran and a block is STOPPED.
`

type siemensPullOptions struct {
	dir, agentFlag, trustCertificate string
	asJSON                           bool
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
	check := fs.Bool("check", false, "report what changed on the CPU; write nothing")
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
	case !*check:
		return refuse("writing a change into the project is not built yet: pass --check to see what changed")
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

// siemensPuller is one check's state.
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

	p.rep.Items = compareSiemensExports(p.prefix, deployed, cpu)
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

func (p *siemensPuller) print() {
	for _, it := range p.rep.Items {
		p.say("  %-7s %s %s", it.Verdict, it.Kind, it.Name)
		for _, d := range it.Details {
			p.say("            %s", d)
		}
	}
	n := p.rep.Summary
	switch {
	case n["stopped"] > 0:
		p.say("STOPPED: %d block(s) could not be read; %d changed, %d new, %d outside nautilus's, %d the same", n["stopped"], n["changed"], n["added"], n["outside"], n["same"])
	case n["changed"]+n["added"]+n["outside"] > 0:
		p.say("CHANGED: %d block(s) changed, %d new and %d outside nautilus's on the CPU since deploy %s; %d the same", n["changed"], n["added"], n["outside"], p.rep.Deploy, n["same"])
	case n["same"] > 0:
		p.say("SAME: the CPU's blocks are those of deploy %s", p.rep.Deploy)
	}
	if n["same"]+n["changed"]+n["added"]+n["stopped"] == 0 {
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
