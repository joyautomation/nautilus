package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	goruntime "runtime"
	"sort"
	"strings"
	"time"

	"github.com/joyautomation/nautilus/internal/hmibuild"
	"github.com/joyautomation/nautilus/internal/hmicheck"
	"github.com/joyautomation/nautilus/internal/nbhmi"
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
	if hmiSource(proj) == "" {
		return nil, nil
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	opts := hmibuild.Options{Project: abs, Title: proj.Name, Minify: true, Checkout: proj.Checkout != nil, Assets: append(plantAssets(proj), deviceAssets(proj)...)}
	opts.Areas = plantAreas(proj, opts.Assets)
	if proj.PWA != nil || proj.PWAIcon != nil {
		opts.PWA = &hmibuild.PWA{Icon: proj.PWAIcon}
		if c := proj.PWA; c != nil {
			opts.PWA.Name, opts.PWA.ShortName, opts.PWA.ThemeColor = c.Name, c.ShortName, c.ThemeColor
		}
	}
	if proj.HMIApp != "" {
		opts.App = filepath.Join(abs, filepath.FromSlash(proj.HMIApp))
	}
	return hmibuild.Build(opts)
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
			fmt.Fprintln(stderr, n)
		}
	}
	res, err := buildHMI(proj, dir)
	if err != nil {
		fmt.Fprintf(stderr, "naut run: hmi: %s didn't build, so the built-in dashboard has \"/\":\n", src)
		printBuildError(stderr, "  ", err)
		return ""
	}
	if res == nil {
		return ""
	}
	proj.Server.HMI = res.FS()
	printBuildWarnings(stderr, "naut run: hmi: ", res.Warnings)
	return fmt.Sprintf("hmi (%s, %s, built in %s)", src, plural(len(res.Pages), "page"), res.Took.Round(100*time.Millisecond))
}

func printBuildError(w io.Writer, indent string, err error) {
	var be *hmibuild.Error
	if errors.As(err, &be) {
		for _, m := range be.Messages {
			fmt.Fprintln(w, indent+m)
		}
		return
	}
	fmt.Fprintln(w, indent+err.Error())
}

func printBuildWarnings(w io.Writer, prefix string, warnings []string) {
	const show = 5
	for i, m := range warnings {
		if i == show {
			fmt.Fprintf(w, "%s(and %d more warnings: naut hmi build lists them)\n", prefix, len(warnings)-show)
			return
		}
		fmt.Fprintln(w, prefix+"warning: "+m)
	}
}

const hmiUsage = `usage: naut hmi build [-o dir] [project]
       naut hmi scheme [-update] [-area id] [project]   (a process scheme from plant.yaml)
       naut hmi import-nb --out dir source-directory
       naut hmi export-nb --out dir [--bindings tags.json] screen.mimic.json
       naut hmi nb-inspect package.pkg
       naut hmi nb-build --offline [--target NB10W-TW01B] --reference seed.pkg --out test.pkg project
       naut hmi nb-probe --endpoint ipv4[:port]
       naut hmi nb-download --endpoint ipv4[:port] package.pkg

Build the project's operator screen the way naut run serves it, with no
Node and no npm, and say what's wrong with it: the app server.hmi names (a
SvelteKit-style app: src/routes, src/lib, static/), or, with no server.hmi,
a page for each *.mimic.json. Imports resolve against the packages naut
carries: ` + "svelte, @joyautomation/nautilus-hmi, @joyautomation/nautilus-hmi-3d, three, @threlte/core and @threlte/extras" + `.

  -o dir   also write the built files there (for any static host)

import-nb converts an NB-Designer DBVersion 137 source directory to a
Nautilus project. The destination must be new.

export-nb creates a new NB10W screen model from a Nautilus mimic. It
requires explicit NB bit addresses for live tag bindings.

nb-inspect validates the structure of an NB10W user project and lists its
compiled screens.

nb-build --offline builds an experimental NB10W-TW01B package for Omron's
offline simulator with text, vector shapes, BMP/PNG/JPEG/WebP images,
navigation, local decimal inputs, and LB or CIO lamps and toggle
switches. Decimal inputs and toggles support the stock confirmation dialog.

nb-probe reads an Omron panel's version over Ethernet.
nb-download transfers an NB10W-TW01B user project and its required runtime
resources over Ethernet. Both commands default to UDP port 21845.
`

// runHMI is `naut hmi`.
func runHMI(args []string) int {
	if len(args) > 0 && args[0] == "scheme" {
		return runHMIScheme(args[1:])
	}
	if len(args) > 0 && args[0] == "import-nb" {
		return runHMIImportNB(args[1:])
	}
	if len(args) > 0 && args[0] == "export-nb" {
		return runHMIExportNB(args[1:])
	}
	if len(args) > 0 && args[0] == "nb-inspect" {
		return runHMIInspectNB(args[1:])
	}
	if len(args) > 0 && args[0] == "nb-build" {
		return runHMIBuildNB(args[1:])
	}
	if len(args) > 0 && args[0] == "nb-probe" {
		return runHMINBNetwork(args[1:], false)
	}
	if len(args) > 0 && args[0] == "nb-download" {
		return runHMINBNetwork(args[1:], true)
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
		fmt.Fprintln(os.Stderr, "naut hmi build:", err)
		return 1
	}
	src := hmiSource(proj)
	if src == "" {
		switch {
		case proj.HMIDir != "":
			fmt.Fprintf(os.Stderr, "naut hmi build: server.hmi (%s) is an HMI built elsewhere (no src/routes beside it); naut serves it as it is\n", proj.HMIDir)
		default:
			fmt.Fprintln(os.Stderr, "naut hmi build: nothing to build: no server.hmi app, no *.mimic.json and no plant model equipment in the project")
		}
		return 1
	}
	res, err := buildHMI(proj, dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "naut hmi build: %s didn't build:\n", src)
		printBuildError(os.Stderr, "  ", err)
		return 1
	}
	for _, w := range res.Warnings {
		fmt.Fprintln(os.Stderr, "warning: "+w)
	}
	if *out != "" {
		if err := writeBuiltFiles(*out, res.Files); err != nil {
			fmt.Fprintln(os.Stderr, "naut hmi build:", err)
			return 1
		}
	}
	fmt.Printf("built %s: %s (%s), %s, %d Svelte files compiled, in %s\n", src, plural(len(res.Pages), "page"),
		strings.Join(res.Pages, " "), plural(len(res.Warnings), "warning"), res.Compiled, res.Took.Round(100*time.Millisecond))
	return 0
}

func runHMIImportNB(args []string) int {
	fl := flag.NewFlagSet("naut hmi import-nb", flag.ContinueOnError)
	fl.SetOutput(os.Stderr)
	fl.Usage = func() { fmt.Fprintln(os.Stderr, "usage: naut hmi import-nb --out dir source-directory") }
	out := fl.String("out", "", "create a Nautilus project in this new directory")
	if err := fl.Parse(args); err != nil {
		return 2
	}
	if *out == "" || fl.NArg() != 1 {
		fl.Usage()
		return 2
	}
	result, err := nbhmi.Import(fl.Arg(0), *out)
	if err != nil {
		fmt.Fprintln(os.Stderr, "naut hmi import-nb:", err)
		return 1
	}
	fmt.Printf("imported %s: %d windows, %d components, %d PLC tags into %s\n",
		result.Source, result.Windows, result.Components, result.Tags, *out)
	return 0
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

// renderScreens is naut check -render (on unless -render=false).
var renderScreens = true

// renderHMI serves the built screen from naut's own server over a runtime
// that never scans (no driver, no write reaches anything; every tag at
// its initial value) and looks at each page in the machine's browser, at
// desktop and phone size. No browser is a note, not a failure.
func renderHMI(file string, proj *project.Project, res *hmibuild.Result) (errs, warns int) {
	path := hmicheck.FindBrowser()
	if path == "" {
		fmt.Printf("%s: hmi: not rendered: no Chrome, Chromium or Edge on this machine (NAUT_BROWSER names one)\n", file)
		return 0, 0
	}
	rt, err := runtime.New(proj.Runtime)
	if err != nil {
		return 0, 0 // the program's own errors are reported above
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	srv := server.New(rt, server.Options{HMI: res.FS()})
	go srv.Run(ctx)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Printf("%s: hmi: not rendered: %v\n", file, err)
		return 0, 0
	}
	hs := &http.Server{Handler: srv.Handler()}
	go hs.Serve(ln)
	defer hs.Close()
	t0 := time.Now()
	found, err := hmicheck.Render(ctx, path, "http://"+ln.Addr().String(), res.Pages)
	for _, f := range found {
		if f.Error {
			errs++
			fmt.Printf("%s: error: hmi: %s\n", file, f)
		} else {
			warns++
			fmt.Printf("%s: warning: hmi: %s\n", file, f)
		}
	}
	if err != nil {
		fmt.Printf("%s: hmi: not rendered: %s: %v\n", file, filepath.Base(path), err)
		return errs, warns
	}
	fmt.Printf("%s: hmi: rendered %s at desktop and phone size in %s: %s\n", file, plural(len(res.Pages), "page"),
		time.Since(t0).Round(100*time.Millisecond), plural(errs, "error")+", "+plural(warns, "warning"))
	return errs, warns
}
