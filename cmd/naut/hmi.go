package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	goruntime "runtime"
	"sort"
	"strings"
	"time"

	"github.com/joyautomation/nautilus/internal/assetpages"
	"github.com/joyautomation/nautilus/internal/hmibuild"
	"github.com/joyautomation/nautilus/internal/hmicheck"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/server"
)

// hmiSource says what naut builds for this project, or "" for nothing: the
// app server.hmi names (its src/routes), or the default app from the
// project's mimics.
func hmiSource(proj *project.Project) string {
	switch {
	case proj.HMIApp != "":
		return proj.HMIApp + "/"
	case proj.HMIScreens:
		return "the project's mimics"
	case proj.HMIPlant:
		return "the plant model's pages"
	}
	return ""
}

// buildHMI builds the project's HMI with naut's own build (no npm), or
// returns nil when there is nothing for naut to build.
func buildHMI(proj *project.Project, dir string) (*hmibuild.Result, error) {
	return buildHMILeavingOut(proj, dir, "")
}

// buildHMIForCheck is the screen naut check renders: with the options page
// (hmibuild.Options.OptionSweep), which no served screen has.
func buildHMIForCheck(proj *project.Project, dir string, sweep bool) (*hmibuild.Result, error) {
	return buildHMIWith(proj, dir, "", sweep)
}

// buildHMILeavingOut is buildHMI for naut run --sim-only: with a text it
// leaves out the pages that need what sim-only does not judge, and they say
// the text and why (hmibuild.Options.LeaveOut).
func buildHMILeavingOut(proj *project.Project, dir, text string) (*hmibuild.Result, error) {
	return buildHMIWith(proj, dir, text, false)
}

func buildHMIWith(proj *project.Project, dir, text string, sweep bool) (*hmibuild.Result, error) {
	if hmiSource(proj) == "" {
		return nil, nil
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	opts := hmibuild.Options{Project: abs, Title: proj.Name, Minify: true, Checkout: proj.Checkout != nil, OwnFiles: true, Confined: project.SimOnly(), LeaveOut: text, OptionSweep: sweep}
	if opts.Shared, err = hmiShared(runEnv(hmiSharedEnv)); err != nil {
		return nil, err
	}
	opts.Packs = simPacks(abs)
	opts.Assets, opts.Areas = assetpages.For(proj.Plant, proj.Devices().DevicePoints(), proj.AssetSignals())
	if opts.Style, err = styleData(proj, abs); err != nil {
		return nil, err
	}
	if proj.PWA != nil || proj.PWAIcon != nil {
		opts.PWA = &hmibuild.PWA{Icon: proj.PWAIcon}
		if c := proj.PWA; c != nil {
			opts.PWA.IconFile = c.Icon
			opts.PWA.Name, opts.PWA.ShortName, opts.PWA.ThemeColor = c.Name, c.ShortName, c.ThemeColor
		}
	}
	if proj.HMIApp != "" {
		opts.App = filepath.Join(abs, filepath.FromSlash(proj.HMIApp))
	}
	return hmibuild.Build(opts)
}

// hmiSharedEnv names directories outside the project whose files its screens
// may use, for a repository where projects share code. The person who starts
// naut sets it: the manifest has no key for it, since a project would then
// give itself the permission. --sim-only ignores it.
const hmiSharedEnv = "NAUT_HMI_SHARED"

const hmiInsideHint = "move the file into the project"

const hmiSharedHint = hmiInsideHint + ", or name its directory in " + hmiSharedEnv + " when you start naut"

// hmiShared is the directories v lists, as PATH does.
func hmiShared(v string) ([]string, error) {
	if project.SimOnly() {
		return nil, nil
	}
	var out []string
	for _, d := range filepath.SplitList(v) {
		if d == "" {
			continue
		}
		abs, err := filepath.Abs(d)
		if err != nil {
			return nil, err
		}
		if st, err := os.Stat(abs); err != nil || !st.IsDir() {
			return nil, fmt.Errorf("%s: %s is not a directory", hmiSharedEnv, d)
		}
		out = append(out, abs)
	}
	return out, nil
}

// refusedOutside reports whether err refuses a file outside the project.
func refusedOutside(err error) bool {
	var be *hmibuild.Error
	if errors.As(err, &be) {
		for i := range be.Messages {
			if be.Kind(i) == hmibuild.Outside {
				return true
			}
		}
	}
	return false
}

// hmiArch is the architecture naut is running on (a variable so a test can say another).
var hmiArch = goruntime.GOARCH

// slowBoxNotice is what `naut run` says before it builds the screens on a small ARM
// board: the build is about four seconds on a desktop and was still going at full use
// of both cores after 90 seconds on a two-core Cortex-A53 board, and nothing is served
// until it ends. A controller built off the box (`naut build`, or `naut deploy`, which
// builds and ships it) carries its screens already built and never builds them.
func slowBoxNotice(goarch string) string {
	if goarch != "arm" && goarch != "arm64" {
		return ""
	}
	return "naut run: building the screens first; on a small ARM board this can take minutes of every core before anything is served. " +
		"Build off the board instead: `naut build` (or `naut deploy`, which does it for you) ships the screens built and the controller never rebuilds them."
}

// buildHMIForRun builds the HMI `naut run` serves at "/", or says why it
// can't and leaves the built-in dashboard there. The banner suffix it
// returns names what was built.
func buildHMIForRun(proj *project.Project, dir string, stderr io.Writer) string {
	if dir == "" {
		return ""
	}
	src := hmiSource(proj)
	if src != "" {
		if n := slowBoxNotice(hmiArch); n != "" {
			fprintln(stderr, n)
		}
	}
	leave := ""
	if project.SimOnly() {
		leave = notShownInSim
	}
	res, err := buildHMILeavingOut(proj, dir, leave)
	simScreens(proj, res, err)
	if err != nil {
		why := "didn't build"
		if hmiNotJudged(err) {
			why = "is not judged in sim-only"
		}
		fprintf(stderr, "naut run: hmi: %s %s, so the built-in dashboard has \"/\":\n", src, why)
		printBuildError(stderr, "  ", err)
		if refusedOutside(err) {
			proj.Server.HMINotice = "This project's screens are not shown: they use a file outside the project, and naut refused to build them. " +
				"This is the built-in dashboard. What naut printed when it started names the file and what to do."
		}
		return ""
	}
	if res == nil {
		serveFinished(proj, dir, stderr)
		return ""
	}
	proj.Server.HMI = res.FS()
	printBuildWarnings(stderr, "naut run: hmi: ", res.Warnings)
	pages := plural(len(res.Pages), "page")
	if len(res.LeftOut) > 0 {
		said := leftOutText(res)
		pages += ", " + said
		fprintf(stderr, "naut run: hmi: %s: %s in sim-only:\n", src, said)
		for _, l := range res.LeftOut {
			fprintf(stderr, "  page %s: %s\n", l.Page, l.Reason)
		}
		fprintln(stderr, "naut run: hmi: what is not judged:")
		for _, m := range res.NotJudged {
			fprintln(stderr, "  "+m)
		}
	}
	if proj.HMIApp != "" {
		src = quotedInSim(src)
	}
	return fmt.Sprintf("hmi (%s, %s, built in %s)", src, pages, res.Took.Round(100*time.Millisecond))
}

// finishedHMI is the finished build of the screens the project has, as naut may
// serve it (hmibuild.Finished), and its directory in the project; nil when it
// has none.
func finishedHMI(proj *project.Project, dir string, refused func(name string, why hmibuild.Refusal)) (fs.FS, string, error) {
	if proj.Server.HMI == nil {
		return nil, "", nil
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, "", err
	}
	shared, err := hmiShared(runEnv(hmiSharedEnv))
	if err != nil {
		return nil, "", err
	}
	in := proj.HMIDir
	if _, err := os.Stat(filepath.Join(abs, filepath.FromSlash(project.BuiltHMIDir), "index.html")); err == nil {
		in = project.BuiltHMIDir // as project.Load has it
	}
	return hmibuild.Finished(abs, filepath.Join(abs, filepath.FromSlash(in)), shared, privateIn(abs), refused), in, nil
}

// finishedRefused says that a file of a finished build is not served.
func finishedRefused(in, name string, why hmibuild.Refusal) string {
	fix := "remove it"
	if why == hmibuild.LeadsOut {
		fix = hmiSharedHint
		if project.SimOnly() { // which ignores the variable
			fix = hmiInsideHint
		}
	}
	return fmt.Sprintf("hmi: %s is not served: %s; to fix it: %s", path.Join(in, name), why, fix)
}

// finishedLinksOut says which links of server.hmi's finished build naut run
// would not serve: naut build refuses them too.
func finishedLinksOut(proj *project.Project, dir string) (refused []string, err error) {
	if proj.HMIDir == "" || proj.HMIMissing || proj.HMIApp != "" {
		return nil, nil
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	shared, err := hmiShared(runEnv(hmiSharedEnv))
	if err != nil {
		return nil, err
	}
	at := filepath.Join(abs, filepath.FromSlash(proj.HMIDir))
	hmi := hmibuild.Finished(abs, at, shared, privateIn(abs), func(name string, why hmibuild.Refusal) {
		refused = append(refused, finishedRefused(proj.HMIDir, name, why))
	})
	err = fs.WalkDir(hmi, ".", func(p string, d fs.DirEntry, err error) error {
		switch {
		case errors.Is(err, fs.ErrPermission) && p == ".":
			return nil // in refused
		case err != nil:
			return err
		case d.IsDir() && p != "." && (embedSkipDirs[d.Name()] || isPKIStore(filepath.Join(at, filepath.FromSlash(p)))):
			return fs.SkipDir // naut build packs nothing of it
		case d.Type()&fs.ModeSymlink != 0:
			if f, err := hmi.Open(p); err == nil {
				f.Close()
			}
		}
		return nil
	})
	return refused, err
}

// serveFinished has naut run serve a finished build within the project. One
// that is somewhere else altogether leaves "/" to the built-in dashboard.
func serveFinished(proj *project.Project, dir string, stderr io.Writer) {
	var in string
	var whole hmibuild.Refusal
	hmi, in, err := finishedHMI(proj, dir, func(name string, why hmibuild.Refusal) {
		if name == "." {
			whole = why // said below
			return
		}
		slog.Warn(finishedRefused(in, name, why))
	})
	if err == nil && hmi != nil {
		if _, serr := fs.Stat(hmi, "."); errors.Is(serr, fs.ErrPermission) {
			err = errors.New(finishedRefused(in, ".", whole))
		}
	}
	if err != nil {
		fprintf(stderr, "naut run: %v\n", err)
		proj.Server.HMINotice = "This project's screens are not shown: naut refused to serve them. " +
			"This is the built-in dashboard. What naut printed when it started says why and what to do."
		hmi = nil
	}
	proj.Server.HMI = hmi
}

// hmiNotJudged reports whether nothing is known to be wrong with a screen
// that sim-only did not build.
func hmiNotJudged(err error) bool {
	var be *hmibuild.Error
	if !errors.As(err, &be) || len(be.Messages) == 0 {
		return false
	}
	for i := range be.Messages {
		if be.Kind(i) != hmibuild.NotJudged {
			return false
		}
	}
	return true
}

func printBuildError(w io.Writer, indent string, err error) {
	var be *hmibuild.Error
	if errors.As(err, &be) {
		for _, m := range be.Messages {
			fprintln(w, indent+m)
		}
		if refusedOutside(err) && !project.SimOnly() {
			fprintln(w, indent+"to fix it: "+hmiSharedHint)
		}
		return
	}
	fprintln(w, indent+err.Error())
}

func printBuildWarnings(w io.Writer, prefix string, warnings []string) {
	const show = 5
	for i, m := range warnings {
		if i == show {
			fprintf(w, "%s(and %d more warnings: naut hmi build lists them)\n", prefix, len(warnings)-show)
			return
		}
		fprintln(w, prefix+"warning: "+m)
	}
}

const hmiUsage = `usage: naut hmi build [-o dir] [project]
       naut hmi scheme [-update] [-area id] [project]   (a process scheme from plant.yaml)
       naut hmi copy <Symbol> <NewName> [project]       (a kit symbol as your own, to change)
       naut hmi style [--json] [project]                  (what an editor needs to draw with style.yaml)

Build the project's operator screen the way naut run serves it, with no
Node and no npm, and say what's wrong with it: the app server.hmi names (a
SvelteKit-style app: src/routes, src/lib, static/), or, with no server.hmi,
a page for each *.mimic.json. Imports resolve against the packages naut
carries: ` + "svelte, @joyautomation/nautilus-hmi, @joyautomation/nautilus-hmi-3d, three, @threlte/core and @threlte/extras" + `.

  -o dir   also write the built files there (for any static host)
`

// runHMI is `naut hmi`.
func runHMI(args []string) int {
	if len(args) > 0 && args[0] == "scheme" {
		return runHMIScheme(args[1:])
	}
	if len(args) > 0 && args[0] == "copy" {
		return runHMICopy(args[1:], os.Stdout)
	}
	if len(args) > 0 && args[0] == "style" {
		return runHMIStyle(args[1:])
	}
	if len(args) > 0 && (args[0] == "-h" || args[0] == "--help" || args[0] == "help") {
		fmt.Print(hmiUsage)
		return 0
	}
	if len(args) == 0 || args[0] != "build" {
		fmt.Fprint(os.Stderr, hmiUsage)
		return 2
	}
	fl := flag.NewFlagSet("naut hmi build", flag.ContinueOnError)
	fl.SetOutput(os.Stderr)
	fl.Usage = func() { fmt.Fprint(os.Stderr, hmiUsage) }
	out := fl.String("o", "", "write the built files to this directory")
	if err := fl.Parse(args[1:]); err != nil {
		return 2
	}
	dir := "."
	if fl.NArg() > 0 {
		dir = fl.Arg(0)
	}
	proj, err := project.Load(os.DirFS(dir), project.ManifestName)
	if err != nil {
		fprintln(os.Stderr, "naut hmi build:", err)
		return 1
	}
	src := hmiSource(proj)
	if src == "" {
		switch {
		case proj.HMIDir != "":
			fprintf(os.Stderr, "naut hmi build: server.hmi (%s) is an HMI built elsewhere (no src/routes beside it); naut serves it as it is\n", proj.HMIDir)
		default:
			fprintln(os.Stderr, "naut hmi build: nothing to build: no server.hmi app, no *.mimic.json and no plant model equipment in the project")
		}
		return 1
	}
	res, err := buildHMI(proj, dir)
	if err != nil {
		fprintf(os.Stderr, "naut hmi build: %s didn't build:\n", src)
		printBuildError(os.Stderr, "  ", err)
		return 1
	}
	for _, w := range res.Warnings {
		fprintln(os.Stderr, "warning: "+w)
	}
	hidden := res.HiddenPages()
	for _, h := range hidden {
		fprintln(os.Stderr, "error: "+hiddenPageText(h))
	}
	// What naut check says about the screens' bindings, controls and pipes,
	// at the same level (#1568: check named a binding to an undeclared tag,
	// this said 0 warnings).
	// The runtime gives the tags' types, for a written member. A program
	// that doesn't compile still builds, unless a screen writes one.
	rt, rtErr := runtime.New(proj.Runtime)
	if rtErr != nil {
		rt = nil
	}
	_, merrs, mwarns := proj.CheckMimics(os.DirFS(dir), rt, true, rtErr)
	for _, m := range merrs {
		fprintln(os.Stderr, "error: "+m)
	}
	for _, m := range mwarns {
		fprintln(os.Stderr, "warning: "+m)
	}
	if *out != "" {
		if err := writeBuiltFiles(*out, res.Files); err != nil {
			fprintln(os.Stderr, "naut hmi build:", err)
			return 1
		}
	}
	fmt.Printf("built %s: %s (%s), %s, %d Svelte files compiled, in %s\n", src, plural(len(res.Pages), "page"),
		strings.Join(res.Pages, " "), plural(len(merrs)+len(hidden), "error")+", "+plural(len(res.Warnings)+len(mwarns), "warning"), res.Compiled, res.Took.Round(100*time.Millisecond))
	if len(merrs)+len(hidden) > 0 {
		return 1
	}
	return 0
}

func hiddenPageText(h hmibuild.HiddenPage) string {
	return fmt.Sprintf("screen %s: its address is also a file of the build (%s: from static/, or one the build writes), which the server sends in place of the page, so an operator can't open it: rename the page's folder or the file", h.ID, h.File)
}

func writeBuiltFiles(dir string, files map[string][]byte) error {
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		p := filepath.Join(dir, filepath.FromSlash(n))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, files[n], 0o644); err != nil {
			return err
		}
	}
	return nil
}

// What the JSON's "render" says: whether the screens were really looked at.
const (
	renderDone       = "done"       // every page loaded at both sizes (not proof the page works)
	renderIncomplete = "incomplete" // the browser worked, but some screens were not loaded: render_skipped says which and why
	renderOff        = "off"        // -render=false, a screen naut generates whole, or the check stopped before it got to the screen
	renderNoHMI      = "no-hmi"     // no project in scope has a screen
	renderNoBrowser  = "no-browser" // no browser, or the machine could not run one
	renderFailed     = "failed"     // a page fails the browser twice: an hmi/render-failed error
)

// What the JSON's "render_reason" says beside "render": "no-browser".
const (
	reasonNotFound      = "not-found"      // no browser on this machine, or NAUT_BROWSER=none
	reasonListen        = "listen"         // naut could not listen on loopback: the machine's fault, not a missing browser
	reasonBrowserFailed = "browser-failed" // a browser was found and could not be used
)

// renderListen is net.Listen, for a test to make fail.
var renderListen = net.Listen

// renderScreens is naut check -render (on unless -render=false).
var renderScreens = true

// renderExternalOrigins is naut check --render-external: the render's pages may
// reach hosts other than the one naut serves them from.
var renderExternalOrigins bool

// generatedScreen reports a screen naut generates whole: the plant model's
// asset and area pages in the default shell, with no app and no mimic of
// the project's. naut check builds it (a label that breaks the build is
// caught) but does not render it: the pages that carry the project's
// readings, units and ranges (/assets/[id]) are never rendered anyway (a
// route with a parameter), and the rest is the kit's own layout, which
// the project cannot change, so a render would cost the agent loop ~40 s a
// check to report what nobody can fix.
func generatedScreen(proj *project.Project) bool {
	return proj.HMIApp == "" && !proj.HMIScreens && proj.HMIPlant
}

// renderServer is the server the browser talks to during check's render: the
// built screens over the runtime, with no auth, no audit, no project
// directory and no deploy path behind it. A test fires every mutating route
// at it (check_renderserver_test.go).
func renderServer(rt *runtime.Runtime, hmi fs.FS) *server.Server {
	return server.New(rt, server.Options{HMI: hmi})
}

// pagesOf is every page of a built screen, each at its own address.
func pagesOf(res *hmibuild.Result) []hmicheck.Page {
	// A page a file hides is not opened: the file would answer for it.
	hidden := map[string]bool{}
	for _, h := range res.HiddenPages() {
		hidden[h.ID] = true
	}
	pages := make([]hmicheck.Page, 0, len(res.Pages))
	for _, id := range res.Pages {
		if !hidden[id] {
			pages = append(pages, hmicheck.Page{ID: id, Path: hmibuild.PagePath(id), Built: true})
		}
	}
	return pages
}

// renderHMI serves the built screen from naut's own server over a runtime
// that never scans (no driver, no write reaches anything; every tag at
// its initial value) and looks at each of pages (pagesOf) in the machine's browser, at
// desktop and phone size. No browser is a note, not a failure.
func renderHMI(file string, proj *project.Project, res *hmibuild.Result, pages []hmicheck.Page, quietBlocked bool) (errs, warns int) {
	allowed, warns := pageAllows(res.Sources, pages)
	warns += unreadMimicAllows(filepath.Dir(file), res.Sources)
	path := hmicheck.FindBrowser()
	if path == "" {
		chk.noBrowser(reasonNotFound)
		emit(Diag{File: file, Sev: sevInfo, Implicit: true, ID: "hmi/not-rendered", Msg: "hmi: not rendered: no Chrome, Chromium or Edge on this machine (NAUT_BROWSER names one)"})
		return errs, warns
	}
	rt, err := runtime.New(proj.Runtime)
	if err != nil {
		chk.setRender(renderOff)
		return errs, warns // the program's own errors are reported above
	}
	budget, err := hmicheck.RenderTimeout()
	if err != nil {
		chk.noBrowser(reasonBrowserFailed)
		emit(Diag{File: file, Sev: sevInfo, Implicit: true, ID: "hmi/not-rendered", Msg: fmt.Sprintf("hmi: not rendered: %v", err)})
		return errs, warns
	}
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	srv := renderServer(rt, res.FS())
	go srv.Run(ctx)
	ln, err := renderListen("tcp", "127.0.0.1:0")
	if err != nil {
		chk.noBrowser(reasonListen)
		emit(Diag{File: file, Sev: sevInfo, Implicit: true, ID: "hmi/not-rendered", Msg: fmt.Sprintf("hmi: not rendered: %v", err)})
		return errs, warns
	}
	hs := &http.Server{Handler: srv.Handler()}
	go hs.Serve(ln)
	defer hs.Close()
	t0 := time.Now()
	rr, err := hmicheck.Render(ctx, path, "http://"+ln.Addr().String(), pages, renderExternalOrigins)
	for _, f := range rr.Findings {
		if f.Blocked {
			d := hmiDiag(file, "hmi/render-blocked", sevWarning, f.String())
			d.Page = f.Page
			if why, ok := allowed[f.Page]["hmi/render-blocked"]; ok || quietBlocked {
				off(d, why)
			} else {
				warns++
				emit(d)
			}
			continue
		}
		if f.Failed {
			errs++
			emit(hmiDiag(file, "hmi/render-failed", sevError, f.String()))
		} else if f.DeadOption {
			warns++
			emit(hmiDiag(file, "style/dead-option", sevWarning, f.String()))
		} else if f.NoWebGL {
			errs++
			emit(hmiDiag(file, "hmi/no-webgl", sevError, f.String()))
		} else if f.Error {
			errs++
			emit(hmiDiag(file, "hmi/render-error", sevError, f.String()))
		} else {
			warns += renderWarning(file, f, allowed)
		}
	}
	switch rr.Outcome {
	case hmicheck.Done:
		chk.setRender(renderDone)
	case hmicheck.PageFailed:
		chk.setRender(renderFailed)
	case hmicheck.Incomplete:
		chk.setRender(renderIncomplete)
	default:
		chk.noBrowser(reasonBrowserFailed)
	}
	chk.pages += rr.Opened
	for _, sk := range rr.Skipped {
		chk.skip(sk.Page, sk.Reason)
		say("%s: hmi: screen %s not looked at (%s)\n", file, sk.Page, sk.Reason)
	}
	if err != nil {
		emit(Diag{File: file, Sev: sevInfo, Implicit: true, ID: "hmi/not-rendered", Msg: fmt.Sprintf("hmi: not rendered: %s: %v", filepath.Base(path), err)})
		return errs, warns
	}
	say("%s: hmi: rendered %s at desktop and phone size in %s: %s\n", file, plural(len(pages), "page"),
		time.Since(t0).Round(100*time.Millisecond), plural(errs, "error")+", "+plural(warns, "warning"))
	return errs, warns
}
