// `naut test`: acceptance tests for a manifest project, with no Go and
// no toolchain. The suites are `*_test.yaml` beside nautilus.yaml; the
// runtime drives them in virtual time, so a ten-second interlock delay and
// a loop's settling time are asserted exactly, in milliseconds.

package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"regexp"
	"strings"

	"context"
	"time"

	"github.com/joyautomation/nautilus/acceptance"
	"github.com/joyautomation/nautilus/audit"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/internal/reqs"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/facade"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/virtdev"
)

// liveTarget is the facade a `--target logix` run reads and writes
// through; opened once per invocation, on the first suite.
var liveTarget *acceptance.Live

// liveStop closes its connections; the command leaves that to its exit.
var liveStop context.CancelFunc

// liveLogix browses the project's Logix controller and returns the live
// resource the scenarios run against. The program's tags are served as
// <Program>_<Tag>, which Resolve maps scenario names onto.
func liveLogix(dir string, proj *project.Project) (*acceptance.Live, error) {
	if liveTarget != nil {
		return liveTarget, nil
	}
	p, err := loadLogixProject(dir)
	if err != nil {
		return nil, err
	}
	if p.host == "" {
		return nil, fmt.Errorf("target.logix.host is not set: the controller's EtherNet/IP address")
	}
	// The tests write tag values to the running controller (each input's
	// seed, every given): only where target.logix.writes allows it, decided
	// before the controller is browsed, and journalled when the manifest
	// sets audit.path (#1894).
	wt := p.writeTarget()
	if gate := wt.tagGate(p.host, p.slot, p.port, "", true); gate != nil {
		journalWriteRefusal(wt, "naut test --target logix", actionTagWrite, "",
			map[string]any{"host": logixEndpoint(p.host, p.slot, p.port)}, gate.Error())
		return nil, gate
	}
	// Allowed: one entry for the run, before anything is written (one per
	// value would put an fsync in every timed step). A journal that cannot
	// take it refuses the run, nothing sent.
	rec, err := openOptionalAudit(wt.audit, "naut test --target logix", actionTagWrite, "the test run's tag writes", os.Getenv, os.Stderr)
	if err != nil {
		return nil, err
	}
	if rec != nil {
		rec.setTarget(wt.controller)
		e := rec.entry(actionTagWrite, audit.ResultOK, map[string]any{"host": logixEndpoint(p.host, p.slot, p.port),
			"writes": "each input's seed and every given, for the run"})
		if _, err := rec.record(e); err != nil {
			return nil, fmt.Errorf("the audit journal (audit.path) cannot take the test run's entry, and the run is not started without it: %v; nothing sent", err)
		}
	}
	poll := 100 * time.Millisecond
	fmt.Fprintf(os.Stderr, "browsing %s (slot %d)...\n", p.host, p.slot)
	bctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	f, err := facade.New(bctx, facade.Options{Host: p.host, Slot: p.slot, Port: p.port, Poll: poll,
		TagWrites: func(tw facade.TagWrite) error {
			if gate := wt.tagGate(p.host, p.slot, p.port, tw.Name, false); gate != nil {
				return gate
			}
			return nil
		}})
	if err != nil {
		return nil, err
	}
	var run context.Context
	run, liveStop = context.WithCancel(context.Background())
	go f.Run(run)
	rctx, rcancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer rcancel()
	if err := f.Ready(rctx); err != nil {
		return nil, fmt.Errorf("the controller at %s answered no poll in 30 s", p.host)
	}
	program := p.target.Program
	if program == "" {
		program = runtime.POUOf(p.source)
	}
	fmt.Fprintf(os.Stderr, "live: %d tags, program %s, poll %s\n", f.Tags(), program, poll)
	scan := time.Duration(p.target.PeriodMs) * time.Millisecond
	// Every test starts with the inputs at their manifest seeds, as the
	// virtual runtime starts each test — the controller would otherwise
	// hand the next test whatever the last one left.
	seeds := map[string]any{}
	if m, err := project.ReadManifest(os.DirFS(dir), ""); err == nil {
		for _, tg := range m.Tags {
			if tg.Role == "input" && tg.Init != nil {
				seeds[tg.Name] = tg.Init
			}
		}
	}
	liveTarget = &acceptance.Live{
		Runtime: f.Runtime(), Write: f.Write, Poll: poll, Scan: scan,
		Resolve: liveNames(f.Served, program, acceptance.ResolveLogix(f.Runtime(), program)), Libraries: proj.Runtime.Libraries,
		Heartbeat: p.target.Side.Heartbeat, Seeds: seeds,
	}
	if liveTarget.Heartbeat != "" {
		if _, err := f.Runtime().Tags().ReadGlobal(liveTarget.Heartbeat); err != nil {
			fmt.Fprintf(os.Stderr, "live: the controller has no heartbeat tag %s (deploy the side code first); scans: will be time-based\n", liveTarget.Heartbeat)
			liveTarget.Heartbeat = ""
		}
	}
	return liveTarget, nil
}

// liveNames resolves a scenario's tag name to the served one (facade.Served):
// the tag of that name, else the program's, by the name the project has for
// it (`retain_` for a tag retain). A name the controller has in neither place
// goes to other, whose answer the failure then names.
func liveNames(served func(string) (string, bool), program string, other func(string) string) func(string) string {
	return func(name string) string {
		if s, ok := served(name); ok {
			return s
		}
		if s, ok := served(l5x.Ident(program) + "_" + name); ok {
			return s
		}
		return other(name)
	}
}

func runTest(args []string) int {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	run := fs.String("run", "", "only run tests whose name matches this regexp")
	reqFlag := fs.String("req", "", "only run tests that cite these requirements (comma-separated IDs; a parent selects its leaves)")
	verbose := fs.Bool("v", false, "print virtual elapsed time and scan counts for passing tests")
	asJSON := fs.Bool("json", false, "emit one NDJSON event per test (for editors and CI tooling)")
	list := fs.Bool("list", false, "list the tests (suite, name, line) without running them")
	manifest := fs.String("m", "", manifestFlagUsage)
	noSkip := fs.Bool("no-skip", false, "run the tests marked skip: anyway")
	failOnSkip := fs.Bool("fail-on-skip", false, "exit non-zero when any test was skipped (for CI)")
	target := fs.String("target", "", "run the scenarios against the deployed controller instead of the nautilus runtime (experimental): \"logix\" drives the project's target: logix controller over EtherNet/IP, in real time; it writes tag values, so it needs target.logix.writes: allowed")
	fs.Usage = func() {
		fmt.Fprint(fs.Output(), "usage: naut test [flags] [dir]\n\nRuns a manifest project's acceptance tests (*_test.yaml).\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if len(args) > 0 && (args[0] == "-h" || args[0] == "--help") {
		fs.SetOutput(os.Stdout)
		fs.Usage()
		return 0
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *target != "" && *target != "logix" {
		fmt.Fprintf(os.Stderr, "naut test: unknown target %q (the targets are: logix)\n", *target)
		return 2
	}
	dir := "."
	if fs.NArg() > 0 {
		dir = fs.Arg(0)
	}
	fsys := os.DirFS(dir)

	// A compile failure is a suite failure, carrying the diagnostic: there
	// is no point reporting assertions about a program that does not build.
	// Listing skips it — an editor asks what tests exist while the program
	// is still mid-edit, and answering "it doesn't compile" would empty the
	// test explorer on every keystroke.
	proj, err := project.Load(fsys, *manifest)
	if err != nil {
		fmt.Fprintln(os.Stderr, "naut test:", err)
		return 1
	}
	if !*list {
		if _, err := runtime.New(proj.Runtime); err != nil {
			fmt.Fprintln(os.Stderr, "naut test: compile:", err)
			return 1
		}
	}

	paths, err := acceptance.DiscoverSuites(fsys)
	if err != nil {
		fmt.Fprintln(os.Stderr, "naut test:", err)
		return 1
	}
	if len(paths) == 0 {
		fmt.Fprintf(os.Stderr, "naut test: no *%s files in %s\n", acceptance.SuffixTest, dir)
		return 1
	}

	var filter *regexp.Regexp
	if *run != "" {
		if filter, err = regexp.Compile(*run); err != nil {
			fmt.Fprintln(os.Stderr, "naut test: bad -run pattern:", err)
			return 2
		}
	}

	// The requirements file (docs/design/requirements.md §5): the block
	// after the summary, and -req's selection.
	var reqFile *reqs.File
	var reqNote string
	if proj.Requirements != "" {
		reqFile, reqNote = testRequirements(fsys, proj.Requirements)
	}
	var reqSel map[string]bool
	if *reqFlag != "" {
		switch {
		case proj.Requirements == "":
			fmt.Fprintln(os.Stderr, "naut test: -req: the manifest names no requirements file (requirements:)")
			return 2
		case reqFile == nil:
			fmt.Fprintf(os.Stderr, "naut test: -req: %s\n", reqNote)
			return 2
		}
		var ids []string
		for _, id := range strings.Split(*reqFlag, ",") {
			if id = strings.TrimSpace(id); id != "" {
				ids = append(ids, id)
			}
		}
		if len(ids) == 0 {
			fmt.Fprintln(os.Stderr, "naut test: -req: give requirement IDs, comma-separated (-req R4.1,R5)")
			return 2
		}
		if reqSel, err = reqs.Select(reqFile, ids); err != nil {
			fmt.Fprintln(os.Stderr, "naut test: -req:", err)
			return 2
		}
	}

	// The project's virtual devices, when it has any: a suite with
	// `devices: true` runs against them, in process and in virtual time.
	runOpts := []acceptance.Option{acceptance.WithAlarms(proj.AlarmEngine), acceptance.WithSubstitutes(proj.AcceptanceSubstitutes())}
	if *noSkip {
		runOpts = append(runOpts, acceptance.WithRunSkipped())
	}
	if set, err := composeVirtualDevices(dir, proj.Devices()); err != nil && !errors.Is(err, os.ErrNotExist) && !*list {
		fmt.Fprintln(os.Stderr, "naut test:", err)
		return 1
	} else if err == nil && !*list {
		drivers := proj.Drivers()
		runOpts = append(runOpts, acceptance.WithDevices(func(clk runtime.Clock) (acceptance.DeviceDriver, error) {
			return virtdev.NewInProcess(set, clk, drivers)
		}))
	}

	var results []acceptance.Result
	var all []reqs.TestRef // every test, for the block's "n of m tests run"
	for _, p := range paths {
		suite, err := acceptance.LoadSuite(fsys, p)
		if err != nil {
			fmt.Fprintln(os.Stderr, "naut test:", err)
			return 1
		}
		for _, t := range suite.Tests {
			all = append(all, reqs.TestRef{File: p, Line: t.Line, Name: t.Name})
		}
		if filter != nil || reqSel != nil {
			kept := suite.Tests[:0]
			for _, t := range suite.Tests {
				if (filter == nil || filter.MatchString(t.Name)) && (reqSel == nil || reqs.Cites(t.Name, reqSel)) {
					kept = append(kept, t)
				}
			}
			if len(kept) == 0 {
				continue
			}
			suite.Tests = kept
		}
		if *list {
			listSuite(suite)
			continue
		}
		var rs []acceptance.Result
		if *target == "logix" {
			live, lerr := liveLogix(dir, proj)
			if lerr != nil {
				fmt.Fprintln(os.Stderr, "naut test:", lerr)
				if errors.As(lerr, new(*TagWritesRefusedError)) {
					return 4 // refused, as a write naut logix refuses
				}
				return 1
			}
			rs, err = acceptance.RunSuiteLive(suite, *live, runOpts...)
		} else {
			// The manifest's own alarms, over each test's own runtime and
			// virtual clock, with an in-memory journal and no notifiers — a
			// test must never write to the site's alarm database.
			rs, err = acceptance.RunSuite(suite, proj.Runtime, runOpts...)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "naut test:", err)
			return 1
		}
		results = append(results, rs...)
	}

	if *list {
		return 0
	}
	if len(results) == 0 {
		switch {
		case *reqFlag != "" && *run != "":
			fmt.Fprintf(os.Stderr, "naut test: no test that cites %s matched %q\n", *reqFlag, *run)
		case *reqFlag != "":
			fmt.Fprintf(os.Stderr, "naut test: no test cites %s\n", *reqFlag)
		default:
			fmt.Fprintf(os.Stderr, "naut test: no tests matched %q\n", *run)
		}
		return 1
	}
	var failed int
	if *asJSON {
		failed = acceptance.ReportJSON(os.Stdout, results)
	} else {
		failed = acceptance.Report(os.Stdout, results, *verbose)
	}
	reportCoverage(reqFile, reqNote, all, results, filter != nil || reqSel != nil, *asJSON)
	if failed > 0 {
		return 1
	}
	if *failOnSkip {
		n := 0
		for _, r := range results {
			if r.Skipped {
				n++
			}
		}
		if n > 0 {
			fmt.Fprintf(os.Stderr, "naut test: %d skipped (-fail-on-skip)\n", n)
			return 1
		}
	}
	return 0
}

// listSuite emits one NDJSON record per test without running anything:
// acceptance.ReportListJSON, shared with the browser playground.
func listSuite(s *acceptance.Suite) {
	acceptance.ReportListJSON(os.Stdout, s)
}
