package main

import (
	"errors"
	"flag"
	"fmt"
	"github.com/joyautomation/nautilus/internal/walkroot"
	"github.com/joyautomation/nautilus/logix/pragma"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/joyautomation/nautilus/acceptance"
	"github.com/joyautomation/nautilus/alarm"
	"github.com/joyautomation/nautilus/devbind"
	"github.com/joyautomation/nautilus/internal/docs"
	"github.com/joyautomation/nautilus/internal/hmibuild"
	"github.com/joyautomation/nautilus/internal/iolist"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/internal/stproject"
	"github.com/joyautomation/nautilus/internal/writable"
	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/lang/fbd"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/lang/ld"
	"github.com/joyautomation/nautilus/lang/lint"
	"github.com/joyautomation/nautilus/lang/sfc"
	"github.com/joyautomation/nautilus/lang/st"
	"github.com/joyautomation/nautilus/logix/writer"
	opcuaserver "github.com/joyautomation/nautilus/opcua/server"
	"github.com/joyautomation/nautilus/quorum/node"
	"github.com/joyautomation/nautilus/retain"
	"github.com/joyautomation/nautilus/runtime"
	swriter "github.com/joyautomation/nautilus/siemens/writer"
	"github.com/joyautomation/nautilus/sparkplug"
	"github.com/joyautomation/nautilus/virtdev"
	"github.com/joyautomation/nautilus/wirebind"
	"github.com/joyautomation/nautilus/wiring"
)

// runCheck compiles every program (.st, .ld, .fbd, .sfc) under the given paths (files or
// directories; default ".") and prints gcc-style diagnostics:
//
//	path/to/program.st:12:5: undeclared identifier "y" ...
//
// checkVerbose is naut check -v.
var checkVerbose bool

// Exit code 0 = clean, 1 = diagnostics found, 2 = usage/IO error.
func runCheck(args []string) int {
	jsonOut := false
	rest := make([]string, 0, len(args))
	for _, a := range args {
		if a == "--json" || a == "-json" || a == "--json=true" {
			jsonOut = true
			continue
		}
		rest = append(rest, a)
	}
	chk = &checkSink{out: os.Stdout, json: jsonOut}
	if !jsonOut {
		return runCheckBody(rest)
	}
	// JSON mode: stdout carries the one object and nothing else, so any
	// stray print from a deeper package goes to stderr.
	realOut := os.Stdout
	os.Stdout = os.Stderr
	code := runCheckBody(rest)
	os.Stdout = realOut
	if code != 2 {
		var out io.Writer = realOut
		if project.SimOnly() {
			out = plainJSON{realOut}
		}
		chk.writeJSON(out, chk.target, chk.files)
	}
	return code
}

func runCheckBody(args []string) int {
	fset := flag.NewFlagSet("check", flag.ContinueOnError)
	manifest := fset.String("m", "", manifestFlagUsage)
	render := fset.Bool("render", true, "render the operator screen in the browser on this machine (Chrome, Chromium or Edge; NAUT_BROWSER names one) and report a page that throws or is blank, a pipe that draws nothing, a drawing far outside its box, sideways scroll on a phone")
	renderExternal := fset.Bool("render-external", false, "let the pages of the --render reach other origins (a CDN, a font host, another port); by default the browser reaches only the page's own origin (HTTP, WebSocket and WebRTC) and a request to any other host is refused and said (hmi/render-blocked). The browser's own background traffic (updates, Safe Browsing, metrics) stays off either way")
	target := fset.String("target", "", "also check the sources against a deploy target (experimental): \"logix\" runs the Allen-Bradley writer's rules and \"siemens\" the S7-1500 SCL writer's, so a construct the target's writer cannot express is a diagnostic here, not a download failure")
	simOnly := fset.Bool("sim-only", false, "touch nothing real, whatever the project says: no driver, peer or server of its is built, nothing outside its directory is read, and no browser starts (so --render is off). Takes one directory, the one with the manifest. What the project asks for and does not get is listed")
	verbose := fset.Bool("v", false, "verbose: list every site behind a summary warning (the Siemens target's REAL → integer conversions)")
	if err := fset.Parse(args); err != nil {
		return 2
	}
	if late := lateSimOnly(fset.Args()); late != "" {
		if strings.Contains(late, "sim-only") {
			fprintf(os.Stderr, "naut check: %s after the path has no effect: write it before (naut check --sim-only DIR)\n", late)
		} else {
			fprintf(os.Stderr, "naut check: %s is a flag of naut run, not of naut check\n", late)
		}
		return 2
	}
	renderScreens = *render
	renderExternalOrigins = *renderExternal
	if *simOnly {
		end, err := plainOutput()
		if err != nil {
			fprintln(os.Stderr, "naut check: --sim-only cannot start:", err)
			return 2
		}
		defer end()
		chk.out = os.Stdout
		defer func() { simPacksDone() }()
		if code, ok := enterSimOnly(fset, *manifest); !ok {
			return code
		}
	}
	defer func() { chk.target = *target }()
	checkVerbose = *verbose
	if *target != "" && *target != "logix" && *target != "siemens" {
		fprintf(os.Stderr, "naut check: unknown target %q (the targets are: logix, siemens)\n", *target)
		return 2
	}
	paths0 := fset.Args()
	if len(paths0) == 0 {
		paths0 = []string{"."}
	}
	// A project that declares a deploy target is checked against it
	// without being asked: the point of the target's rules is to fire on
	// the keystroke, not on the flag.
	if *target == "" {
		if dir, ok := manifestDir(paths0, *manifest); ok {
			if m, err := project.ReadManifest(project.DirFS(dir), *manifest); err == nil && m.Target != nil {
				switch {
				case m.Target.Logix != nil:
					*target = "logix"
				case m.Target.Siemens != nil:
					*target = "siemens"
				}
			}
		}
	}
	paths := fset.Args()
	if len(paths) == 0 {
		paths = []string{"."}
	}
	// The Siemens writer works on a whole project (its tags DB, its tasks'
	// OBs), so its rules need the manifest.
	if *target == "siemens" {
		if _, ok := manifestDir(paths, *manifest); !ok {
			fprintf(os.Stderr, "naut check: --target siemens checks a project: run it on the directory that holds %s\n", manifestLabel(*manifest))
			return 2
		}
	}

	var files []string
	defer func() { chk.files = len(files) }()
	var manifestDirs []string // every directory holding a manifest: the named-files rule runs on each
	var deviceDirs []string   // directories that may have virtual devices: a virtual-devices.yaml or a nautilus.yaml
	var walked []string       // every manifest the walk sees, for "complete"
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil {
			fprintln(os.Stderr, "naut check:", err)
			return 2
		}
		if !info.IsDir() {
			files = append(files, p)
			continue
		}
		err = walkroot.Dir(p, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if path == p {
					return nil // the directory named on the command line is checked whatever it is called
				}
				// Skip the usual dependency/VCS trees.
				switch d.Name() {
				case ".git", "node_modules", "vendor":
					return filepath.SkipDir
				}
				return nil
			}
			if d.Name() == project.ManifestName && *manifest == "" {
				manifestDirs = appendDeviceDir(manifestDirs, filepath.Dir(path))
			}
			if d.Name() == project.ManifestName || d.Name() == filepath.Base(manifestLabel(*manifest)) {
				walked = append(walked, path)
			}
			if d.Name() == virtdev.FileName || d.Name() == project.ManifestName || (*manifest != "" && d.Name() == filepath.Base(*manifest)) {
				deviceDirs = appendDeviceDir(deviceDirs, filepath.Dir(path))
			}
			if ext := strings.ToLower(filepath.Ext(path)); ext == ".st" || ext == ".fbd" || ext == ".ld" || ext == ".sfc" {
				files = append(files, path)
			}
			return nil
		})
		if err != nil {
			fprintln(os.Stderr, "naut check:", err)
			return 2
		}
	}

	// Every manifest in scope (each path argument that holds one, each one
	// the walk finds) names programs, tag files and alarm files. The walk may
	// not have found them (nothing under the path, or a program in a
	// directory it skips, like vendor/), and a clean check must still mean
	// they were read: a missing one is an error, reported with the rest of
	// the check; an existing program the walk skipped is compiled with it.
	// A manifest that does not read is an error whichever directory it is in.
	namedBad := 0
	missingIn := map[string]bool{} // manifest dir (cleaned) → a named file is missing
	primary, hasPrimary := manifestDir(paths, *manifest)
	for _, p := range paths {
		if info, err := os.Stat(p); err == nil && info.IsDir() {
			if st, err := os.Stat(filepath.Join(p, filepath.FromSlash(manifestLabel(*manifest)))); err == nil && !st.IsDir() {
				manifestDirs = appendDeviceDir(manifestDirs, p)
			}
		}
	}
	seen := map[string]bool{}
	refusedAbs := map[string]bool{}
	for _, f := range files {
		if abs, err := filepath.Abs(f); err == nil {
			seen[abs] = true
		}
	}
	for _, dir := range manifestDirs {
		if !hasPrimary || filepath.Clean(dir) != filepath.Clean(primary) {
			if _, err := project.ReadManifest(project.DirFS(dir), *manifest); err != nil {
				emitManifestErr(newManifestLoc(dir, *manifest), err)
				namedBad++
				continue
			}
		}
		if !hasPrimary || filepath.Clean(dir) != filepath.Clean(primary) {
			noteNestedScreen(dir, *manifest)
		}
		n, named, refused := checkManifestFiles(dir, *manifest)
		for _, r := range refused {
			// reported as missing: it is not also compiled (the walk may have listed it)
			if abs, err := filepath.Abs(r); err == nil {
				refusedAbs[abs] = true
			}
		}
		if n > 0 {
			namedBad += n
			missingIn[filepath.Clean(dir)] = true
		}
		for _, f := range named {
			if abs, err := filepath.Abs(f); err == nil && !seen[abs] {
				seen[abs] = true
				files = append(files, f)
			}
		}
	}

	if len(refusedAbs) > 0 {
		kept := files[:0]
		for _, f := range files {
			if abs, err := filepath.Abs(f); err == nil && refusedAbs[abs] {
				continue
			}
			kept = append(kept, f)
		}
		files = kept
	}

	// A project's virtual devices compile into a plant of their own: their
	// process model and project-local simulators are not the controller's
	// programs, so they leave the per-file pass and the plant is compiled
	// whole instead, its errors reported against virtual-devices.yaml.
	plantBad := 0
	if len(deviceDirs) > 0 {
		skip := map[string]bool{}
		for _, dir := range deviceDirs {
			where := filepath.Join(dir, virtdev.FileName)
			if _, err := os.Stat(where); err != nil {
				where = filepath.Join(dir, project.ManifestName)
			}
			// A manifest that does not read is reported by its own check;
			// the plant is then virtual-devices.yaml's entries alone, so
			// its sources still stay out of the controller's pass.
			devs, _ := manifestDevices(dir, plantManifest(dir, paths, *manifest))
			set, err := composeVirtualDevices(dir, devs)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				plantBad++
				id := "devices/virtual-load"
				if sid := simID(err, id); sid != id {
					id, where = sid, filepath.Join(dir, virtdev.FileName)
				}
				dbare(where, id, "%v", err)
				continue
			}
			for _, f := range set.SourceFiles() {
				if abs, err := filepath.Abs(f); err == nil {
					skip[abs] = true
				}
			}
			if err := checkPlant(set); err != nil {
				plantBad++
				dbare(where, "devices/virtual-plant", "the virtual devices' plant does not compile: %v", err)
			}
		}
		kept := files[:0]
		for _, f := range files {
			if abs, err := filepath.Abs(f); err == nil && skip[abs] {
				continue
			}
			kept = append(kept, f)
		}
		files = kept
	}

	chk.manifests = manifestsInScope(manifestDirs, walked, *manifest)
	if len(files) == 0 {
		if plantBad > 0 || namedBad > 0 {
			say("naut check: 0 file(s), %d with errors\n", plantBad+namedBad)
			return 1
		}
		// A manifest in scope is checked even with nothing to compile: a
		// manifest that cannot be read, or names no program, is the
		// project's whole problem, and check is the CI gate. Only a tree
		// with no manifest may be clean for having no sources.
		if !hasPrimary {
			fprintln(os.Stderr, "naut check: no .st, .fbd, .ld, or .sfc files found")
			chk.swept = true // there was nothing to look at
			return 0
		}
		if _, err := project.ReadManifest(project.DirFS(primary), *manifest); err != nil {
			fprintln(os.Stderr, "naut check:", err)
			emitManifestErr(newManifestLoc(primary, *manifest), err)
			return 1
		}
	}

	bad, blankWarns := plantBad+namedBad, 0
	// #199: an error inside a library is reported once, on the library's
	// own line — by that file's own check when it is one of the files
	// checked, else from the first program that composes it. The programs
	// that compose a broken library say nothing more: their compile stops
	// at the library, and fixing it is the one thing to do.
	ownBad := map[string]bool{}    // abs path → its own check failed
	display := map[string]string{} // abs path → the name it is printed as
	var libErrs []libErr
	portOutRoots := map[string][]devbind.PortOutPath{} // portOutInSource's cache, by project root
	markBad := func(f string) {
		bad++
		if abs, err := filepath.Abs(f); err == nil {
			ownBad[abs] = true
		}
	}
	tagsFor := map[string][]runtime.TagDef{}
	tagsErr := map[string]error{} // root → why its manifest's tags can't be read
	tagsSaid := map[string]bool{} // manifest dir → its error is printed (a directory reads one manifest)
	projectTags := func(f string) []runtime.TagDef {
		root := stproject.ProjectRoot(f)
		if defs, ok := tagsFor[root]; ok {
			return defs
		}
		defs, mdir, mname, err := project.TagDefsForErr(f, *manifest)
		tagsFor[root] = defs
		if err != nil {
			// Reported once per project, on the manifest. Its programs are
			// not compiled against an empty tag set: that would only say
			// each tag they use is undeclared, and hide this.
			tagsErr[root] = err
			if !tagsSaid[mdir] && !missingIn[filepath.Clean(mdir)] { // once per manifest, however many directories its programs are in
				tagsSaid[mdir] = true
				shown := mdir
				if wd, werr := os.Getwd(); werr == nil && wd != string(filepath.Separator) {
					if rel, rerr := filepath.Rel(wd, mdir); rerr == nil && !strings.HasPrefix(rel, "..") {
						shown = rel
					}
				}
				emitManifestErr(newManifestLoc(shown, mname), err)
			}
		}
		return defs
	}
	structureCfg := map[string]lint.Config{} // project root → its check: settings
	structureFor := func(f string) lint.Config {
		root := stproject.ProjectRoot(f)
		cfg, ok := structureCfg[root]
		if !ok {
			cfg = project.StructureFor(f, *manifest)
			structureCfg[root] = cfg
		}
		return cfg
	}
	overlays := map[string]map[string]string{}
	verbatimOverlayFor := func(f string) map[string]string {
		root := stproject.ProjectRoot(f)
		ov, ok := overlays[root]
		if !ok {
			ov = verbatimOverlay(root)
			overlays[root] = ov
		}
		return ov
	}
	logixQuiet := map[string]map[string]bool{}
	logixTags := map[string]map[string]writer.ProgramTag{}
	// The program files the Logix rules read, by project (the directory of
	// the manifest that governs them, wherever under it they sit), for the
	// rules that span files (writer.ONSStorageShared); the manifest's name,
	// and each file's libraries.
	logixBlockSeen := map[string]bool{} // refusals inside library blocks already said
	logixFiles := map[string]map[string]string{}
	logixManifest := map[string]string{}
	logixLibs := map[string]map[string][]string{}
	logixQuietFor := func(f string) map[string]bool {
		root := stproject.ProjectRoot(f)
		q, ok := logixQuiet[root]
		if !ok {
			q = project.TargetQuietFor(f, *manifest, "logix")
			logixQuiet[root] = q
		}
		return q
	}
	logixTagsFor := func(f string) map[string]writer.ProgramTag {
		root := stproject.ProjectRoot(f)
		t, ok := logixTags[root]
		if !ok {
			t = writerProgramTags(project.LogixProgramTagsFor(f, *manifest))
			logixTags[root] = t
		}
		return t
	}
	for _, f := range files {
		if abs, err := filepath.Abs(f); err == nil {
			display[abs] = f
		}
		src, err := os.ReadFile(f)
		if err != nil {
			fprintln(os.Stderr, "naut check:", err)
			return 2
		}
		source := string(src)
		// A new, still-empty diagram file (VS Code's New File, before the
		// diagram's "initialize" writes its POU) is no program yet, and no
		// task can name it without project.Load refusing it below — so it
		// is a warning that says what to do, not a parse error. (An empty
		// .st already compiles clean; an empty .ld/.fbd is read as a
		// library by the composition, which reports it.)
		if strings.EqualFold(filepath.Ext(f), ".sfc") && strings.TrimSpace(source) == "" {
			// Said before checkManifest reads check: disable:.
			d := Diag{File: f, Line: 1, Col: 1, Sev: sevWarning, ID: "diagram/empty-chart", Msg: "empty chart — no PROGRAM yet; open it as a diagram and click \"initialize\" (or delete it)"}
			if fileDisables(f, *manifest, "diagram/empty-chart") {
				off(d, "")
				continue
			}
			blankWarns++
			emit(d)
			continue
		}
		original := source
		// Only the diagram transpilers may write the mark: it hides a
		// variable from live values (#2112).
		for _, at := range st.GeneratedMarks(original) {
			markBad(f)
			dposf(f, at.Line, at.Col, sevError, "st/generated-mark", "%s is reserved to the compiler: it would hide a variable from live values", st.GeneratedMark)
		}
		// lib/ holds libraries only. A PROGRAM there would be silently
		// dropped from every composition (it is neither a library nor a
		// task), so it is refused here, by its project-relative path.
		if inLibDir(f) && stproject.DeclaresProgram(source) {
			markBad(f)
			dbare(f, "project/library-dir-program", "declares a PROGRAM, but %s/ holds libraries only — programs belong in the root and in `tasks:`", stproject.LibDir)
			continue
		}
		// Sibling library files (TYPE/FB/FUNCTION-only .st, and .ld/.fbd
		// files with no PROGRAM) are in scope, exactly as the LSP and a
		// runtime that composes sources see it. They are resolved BEFORE the
		// transpile hops below because a ladder rung needs a user block's
		// signature to know which pins its power uses.
		prelude, libSources, segs := stproject.PreludeParts(f, nil)
		// On a Logix project a ladder file that keeps a rung as Logix text
		// composes as its analysis copy (verbatimOverlay), so the programs
		// using a block with a kept rung are checked, not refused; the
		// sources as written (libSources) are what the Logix writer's
		// rules see, as the write sees them.
		peerLibs, overlay := libSources, map[string]string(nil)
		if *target == "logix" {
			if overlay = verbatimOverlayFor(f); len(overlay) > 0 {
				prelude, peerLibs, segs = stproject.PreludeParts(f, overlay)
			}
		}
		tags := projectTags(f)
		if tagsErr[stproject.ProjectRoot(f)] != nil {
			markBad(f)
			continue
		}
		// Graphical languages compile by transpiling toward ST — LD to the
		// FBD netlist, FBD to ST — then check exactly like an .st file; the
		// composed line maps project diagnostic positions back onto the
		// original source.
		var lineMap []int
		if strings.EqualFold(filepath.Ext(f), ".sfc") {
			// SFC transpiles directly to ST (a sibling of the LD/FBD hops,
			// not a stage in their chain — docs/design/sfc.md §3). The
			// structural checks of §5.1 run first, then the ST-level
			// hop (sfc.TranspileWithLines) compiles the chart like any
			// other program.
			prog, perr := sfc.Parse(source)
			if perr != nil {
				markBad(f)
				dbare(f, "sfc/parse", "%s", perr.Error())
				continue
			}
			hasErr := false
			for _, d := range sfc.CheckWith(prog, tagNames(projectTags(f))) {
				emit(Diag{File: f, Line: d.Pos.Line, Col: d.Pos.Col, Sev: d.Severity.String(), ID: "sfc/check", Msg: d.Message})
				if d.Severity == sfc.SeverityError {
					hasErr = true
				}
			}
			if hasErr {
				markBad(f)
				continue
			}
			stSrc, lm, terr := sfc.TranspileWithLines(source)
			if terr != nil {
				markBad(f)
				dbare(f, "sfc/transpile", "%s", terr.Error())
				continue
			}
			source, lineMap = stSrc, lm
		}
		if strings.EqualFold(filepath.Ext(f), ".ld") {
			// A rung kept as Logix text is said on the rung, in a program
			// or a library alike (a library that does not compose is
			// otherwise only missing from the programs using it): on a
			// Logix project a warning, since the Logix writer sends it back
			// unchanged, and nautilus does not run or simulate it; on any
			// other an error, a hole nautilus cannot run or write. Every
			// such rung is reported, here and only here (the target rules
			// below leave it out), and the rest of the file is checked
			// through its analysis copy (ld.AnalysisSource: each kept rung
			// a read and a write of its operands, on its own line), so no
			// other diagnostic hides behind it.
			fbdSrc, lm, terr := ld.TranspileWithLines(source, libSources...)
			if ve := (*ld.VerbatimError)(nil); errors.As(terr, &ve) {
				if *target != "logix" {
					markBad(f)
				}
				allows := lint.TargetAllows(source)
				for _, kept := range verbatimRungErrors(source, ve, libSources) {
					if *target != "logix" {
						dposf(f, kept.Line, 1, sevError, "ld/verbatim-rung", "%s", kept.Error())
						continue
					}
					d := Diag{File: f, Line: kept.Line, Col: 1, Sev: sevWarning, Prefix: "logix target: ", ID: ld.VerbatimRule, ShowID: true,
						Msg: fmt.Sprintf("rung %s is kept as Logix text (@logix verbatim: %s): the Logix writer sends it back unchanged, and nautilus does not run or simulate it", kept.Rung, kept.Reason)}
					if why, ok := lint.AllowedBy(allows, ld.VerbatimRule, kept.Line); ok || logixQuietFor(f)[ld.VerbatimRule] {
						off(d, why)
						continue
					}
					blankWarns++
					emit(d)
				}
				analysis, _ := ld.AnalysisSource(source)
				fbdSrc, lm, terr = ld.TranspileWithLines(analysis, libSources...)
			}
			if terr != nil {
				markBad(f)
				dbare(f, "ld/transpile", "%s", terr.Error())
				continue
			}
			source, lineMap = fbdSrc, lm
		}
		// After the LD hop the source always carries an FBD block. SFC is
		// not in this chain — it transpiled directly to ST above.
		if strings.EqualFold(filepath.Ext(f), ".fbd") || strings.EqualFold(filepath.Ext(f), ".ld") {
			toST := fbd.TranspileWithLines
			if strings.EqualFold(filepath.Ext(f), ".ld") {
				toST = fbd.TranspileLadderWithLines // ladder text: rungs run as written
			}
			stSrc, lm, terr := toST(source)
			if terr != nil {
				markBad(f)
				dbare(f, "fbd/transpile", "%s", terr.Error())
				continue
			}
			// Compose: ST line → FBD line → (for .ld) LD line.
			if lineMap != nil {
				composed := make([]int, len(lm))
				for i, fbdLine := range lm {
					if fbdLine >= 1 && fbdLine <= len(lineMap) {
						composed[i] = lineMap[fbdLine-1]
					} else {
						composed[i] = 1
					}
				}
				lm = composed
			}
			source, lineMap = stSrc, lm
		}
		mapLine := func(line int) int {
			if lineMap == nil {
				return line
			}
			if line >= 1 && line <= len(lineMap) {
				return lineMap[line-1]
			}
			return 1
		}
		res := compileFile(source, prelude, segs, tags, project.PeersFor(f, overlay, peerLibs)...)
		if res.failed {
			for _, r := range append([]checkResult{res}, res.more...) {
				if r.inLib {
					libErrs = append(libErrs, r.lib)
					continue
				}
				markBad(f)
				pos := r.pos
				if lineMap != nil {
					pos = st.Pos{Line: mapLine(pos.Line), Col: 1}
				}
				dbarepos(f, pos.Line, pos.Col, "st/compile", "%s", r.msg)
			}
			if res.notShown > 0 {
				markBad(f)
				dbarepos(f, 1, 1, "st/compile", "%d more errors not shown (the first %d are listed)", res.notShown, st.MaxLowerErrors)
			}
			if !res.inLib || len(res.more) > 0 {
				raw, _ := os.ReadFile(f) // the file as written (a rung's ST is derived)
				for _, hint := range portOutInSource(f, string(raw), portOutRoots) {
					de(hint.at, "devices/port-out-write", hint.text)
				}
			}
			continue
		}
		// A program's own VAR of a tag's name hides the tag inside that
		// program — legal (IEC scoping), and almost never what was meant.
		for _, vd := range runtime.ShadowedTags(res.prog, tags) {
			blankWarns++
			line, col := mapLine(vd.Pos.Line), vd.Pos.Col
			if lineMap != nil {
				col = 1
			}
			dposf(f, line, col, sevWarning, "st/shadows-tag", "local %s shadows the project tag %s — this program reads and writes its own %s, not the tag; rename it, or drop the declaration to use the tag", vd.Name, vd.Name, vd.Name)
		}
		for _, w := range res.warns {
			blankWarns++
			line, col := mapLine(w.Pos.Line), w.Pos.Col
			if lineMap != nil {
				col = 1
			}
			dposf(f, line, col, sevWarning, "st/warning", "%s", w.Msg)
		}
		// An FB instance named like a FUNCTION hides it in that POU (#336).
		for _, sh := range st.InstancesShadowingFunctions(res.prog, res.composed) {
			blankWarns++
			line, col := mapLine(sh.Decl.Pos.Line), sh.Decl.Pos.Col
			if lineMap != nil {
				col = 1
			}
			dposf(f, line, col, sevWarning, "st/instance-shadows-function", "%s", sh.Message())
		}
		// A program must not assign a member its wiring reads from a device
		// or computes (from:, expr:), itself or through a block it passes
		// the instance to (#1458, design §2.4). The runtime strips such a
		// write at commit, so without this it would be silently lost.
		for _, w := range st.InstanceWrites(res.composed, runtime.WiredKinds(tags)) {
			if w.Pos.Line <= res.preludeLines {
				// Inside a library: a block that assigns a VAR_EXTERNAL
				// instance member. Said at the library's own line, once,
				// like any library error, so `naut check main.st` reports
				// it even when the library file is not named.
				// A line no library claims is still said, on the program.
				if le, ok := libWriteErr(w, res, mapLine); ok {
					libErrs = append(libErrs, le)
				} else {
					markBad(f)
					dbarepos(f, 1, 1, "st/library-write", "%s", le.msg)
				}
				continue
			}
			markBad(f)
			line, col := mapLine(w.Pos.Line-res.preludeLines), w.Pos.Col
			if lineMap != nil {
				col = 1
			}
			dposf(f, line, col, sevError, "st/external-write", "%s", w.Message(blockLocation(w, res, mapLine)))
		}
		// Diagram structure (#561): a ladder, FBD or SFC file that compiles
		// can still draw as a knot. The rules, their IDs and thresholds:
		// lang/lint and docs/structure-warnings.md.
		structure := func(sf lint.Finding) Diag {
			return Diag{File: f, Line: sf.Line, Col: sf.Col, Sev: sevWarning, ID: sf.Rule, Msg: sf.Message, ShowID: true}
		}
		kept, silenced := project.StructureAll(f, original, structureFor(f))
		for _, sf := range kept {
			blankWarns++
			emit(structure(sf))
		}
		for _, sf := range silenced {
			off(structure(sf.Finding), sf.Reason)
		}
		// An @allow pragma says why (lint.NoReasonRule); one that does not
		// still takes effect.
		for _, rf := range lint.ReasonFindings(original) {
			d := Diag{File: f, Line: rf.Line, Col: rf.Col, Sev: sevWarning, ID: rf.Rule, Msg: rf.Message, ShowID: true}
			if fileDisables(f, *manifest, lint.NoReasonRule) {
				off(d, "")
				continue
			}
			blankWarns++
			emit(d)
		}
		// A (* @logix ... *) pragma with a bad key, value or binding is an
		// error on every check, not only with --target logix: a typo must
		// not sit there unread. Other targets and the runtime ignore it.
		if _, perrs := pragma.Scan(original); len(perrs) > 0 {
			for _, pe := range perrs {
				dposf(f, pe.Line, pe.Col, sevError, "logix/pragma", "%s", pe.Msg)
			}
			markBad(f)
		}
		// The target's rules run on a file that compiles: the same
		// lowering `naut logix write` uses, so what passes here writes.
		if *target == "logix" && checkLogixTarget(f, original, libSources, logixQuietFor(f), logixTagsFor(f), logixBlockSeen) {
			markBad(f)
		}
		if *target == "logix" && stproject.DeclaresProgram(original) {
			root, mname, ok := project.GoverningManifest(f, *manifest)
			if !ok {
				root, mname = stproject.ProjectRoot(f), *manifest
			}
			if logixFiles[root] == nil {
				logixFiles[root], logixLibs[root] = map[string]string{}, map[string][]string{}
			}
			logixFiles[root][f], logixLibs[root][f], logixManifest[root] = original, libSources, mname
		}
	}
	// A carried ONS's storage bit that another program file names, or an
	// alias: every program file of the project is read, whichever were
	// named (naut logix write One.ld checks One.ld), and the refusals are
	// said on the files checked.
	for _, root := range slices.Sorted(maps.Keys(logixFiles)) {
		files, libs, checked := maps.Clone(logixFiles[root]), maps.Clone(logixLibs[root]), map[string]bool{}
		for f := range files {
			if abs, err := filepath.Abs(f); err == nil {
				checked[abs] = true
			}
		}
		var aliases map[string]string
		if m, err := project.ReadManifest(project.DirFS(root), logixManifest[root]); err == nil {
			aliases = manifestAliases(m)
			for _, t := range m.Tasks {
				p := filepath.Join(root, filepath.FromSlash(t.Program))
				abs, err := filepath.Abs(p)
				if err != nil || checked[abs] {
					continue
				}
				if src, err := os.ReadFile(p); err == nil && stproject.DeclaresProgram(string(src)) {
					if wd, err := os.Getwd(); err == nil {
						if rel, err := filepath.Rel(wd, abs); err == nil {
							p = rel // named as the files given are
						}
					}
					files[p] = string(src)
					_, libs[p], _ = stproject.PreludeParts(p, nil)
				}
			}
		}
		shared := writer.ONSStorageShared(files, aliases, libs)
		for _, f := range slices.Sorted(maps.Keys(shared)) {
			if _, ok := logixFiles[root][f]; !ok {
				continue // another file's refusal is said when it is checked
			}
			for _, d := range shared[f] {
				emit(Diag{File: f, Line: d.Line, Col: 1, Sev: sevError, Implicit: true, Prefix: "logix target: ", ID: d.Rule, Msg: d.Message, ShowID: true})
			}
			if abs, err := filepath.Abs(f); err != nil || !ownBad[abs] {
				markBad(f)
			}
		}
	}

	// Library errors that surfaced only through a program that composes
	// the library: reported at the library's own line, once.
	seenLib, libCounted := map[string]bool{}, map[string]bool{}
	for _, le := range libErrs {
		if ownBad[le.path] {
			continue // its own check already reported it, on its own line
		}
		key := fmt.Sprintf("%s:%d:%d: %s", le.path, le.line, le.col, le.msg)
		if seenLib[key] {
			continue
		}
		seenLib[key] = true
		name, ok := display[le.path]
		if !ok {
			name = le.path
			if wd, err := os.Getwd(); err == nil {
				if rel, err := filepath.Rel(wd, le.path); err == nil {
					name = rel
				}
			}
		}
		dbarepos(name, le.line, le.col, "st/library-error", "%s", le.msg)
		if !libCounted[le.path] {
			libCounted[le.path] = true
			bad++
		}
	}

	// Compiling every file proves each one is well-formed. It says nothing
	// about whether the tag set and the logic agree — which is the thing a
	// generated manifest most needs checked, and the reason composition
	// (tag-files) and verification landed together.
	manifestErrs, manifestWarns := 0, 0
	if bad == 0 {
		manifestErrs, manifestWarns = checkManifest(paths, *manifest, *target)
		bad += manifestErrs
		chk.swept = true
	} else if hasPrimary {
		chk.setRender(renderOff) // errors stopped the check before the screens: they were not looked at
	}
	manifestWarns += blankWarns

	say("naut check: %d file(s), %d with errors", len(files), bad)
	if manifestWarns > 0 {
		say(", %d warning(s)", manifestWarns)
	}
	say("\n")
	if bad > 0 {
		return 1
	}
	return 0
}

// verbatimRungErrors is a refusal for every rung of src kept as Logix
// text, in order: the graph carries each (Transpile stops at the first,
// ve, which is all there is when the graph cannot be read).
func verbatimRungErrors(src string, ve *ld.VerbatimError, libs []string) []*ld.VerbatimError {
	m, err := ld.Graph(src, libs...)
	if err != nil {
		return []*ld.VerbatimError{ve}
	}
	var out []*ld.VerbatimError
	for _, r := range m.Rungs {
		if r.Verbatim != nil {
			out = append(out, &ld.VerbatimError{Line: r.Line, Rung: r.Name, Vendor: r.Verbatim.Vendor, Reason: r.Verbatim.Reason})
		}
	}
	if len(out) == 0 {
		return []*ld.VerbatimError{ve}
	}
	return out
}

// logixLibNames names each library of file's project from the working
// directory, for a refusal inside one of its blocks.
func logixLibNames(file string) map[string]string {
	names := stproject.LibraryNames(file, nil)
	wd, err := os.Getwd()
	if err != nil {
		return names
	}
	for src, path := range names {
		if rel, err := filepath.Rel(wd, path); err == nil {
			names[src] = rel
		}
	}
	return names
}

// checkLogixTarget reports every construct in one source file that the
// Allen-Bradley writer (logix/writer) cannot express, in the same
// gcc-style lines as a compile error. Ladder and ST programs are in the
// subset; a program in another language is one diagnostic naming the
// phase that adds it. tags are the project's tags that are a Logix
// program's own. Returns true when anything was reported. The editor
// runs the same check (internal/lsp/logix.go); the two must agree.
func checkLogixTarget(f, source string, libs []string, quiet map[string]bool, tags map[string]writer.ProgramTag, seen map[string]bool) bool {
	// A library, in any language, is checked where a program uses it: the
	// writer checks the types and blocks a program actually reaches.
	if !stproject.DeclaresProgram(source) {
		return false
	}
	if writer.Language(f) == "" {
		emit(Diag{File: f, Sev: sevError, Implicit: true, Prefix: "logix target: ", ID: "logix/language-unsupported", Msg: "only ladder (.ld), structured text (.st) and FBD (.fbd) programs are in the Logix subset; SFC comes later"})
		return true
	}
	diags, warnings, allowed, err := writer.CheckProgramAll(f, source, tags, libs...)
	if err != nil {
		emit(Diag{File: f, Sev: sevError, Implicit: true, Prefix: "logix target: ", ID: "logix/check-failed", Msg: err.Error()})
		return true
	}
	if len(diags) > 0 {
		writer.NameLibs(diags, logixLibNames(f))
	}
	for _, d := range diags {
		file, line, msg := d.At(f)
		// Two programs that use one block are told of its line once.
		if d.Lib != "" {
			key := fmt.Sprintf("%s:%d: %s [%s]", file, line, msg, d.Rule)
			if seen[key] {
				continue
			}
			seen[key] = true
		}
		emit(Diag{File: file, Line: line, Col: 1, Sev: sevError, Implicit: true, Prefix: "logix target: ", ID: d.Rule, Msg: msg, ShowID: true})
	}
	for _, d := range append(warnings, allowed...) {
		if d.Rule == ld.VerbatimRule {
			continue // said on every kept rung, at its own line, by the ladder hop
		}
		w := Diag{File: f, Line: d.Line, Col: 1, Sev: sevWarning, Prefix: "logix target: ", ID: d.Rule, Msg: d.Message, ShowID: true}
		if d.Off || quiet[d.Rule] { // an @allow, or check: disable: in nautilus.yaml
			off(w, d.Why)
			continue
		}
		emit(w)
	}
	return len(diags) > 0
}

// logixAliasDiags is logix/io-module and logix/alias-shared over the
// project's aliases, the rules the write runs (writer.AliasProblems over
// the same manifestAliases and target.logix.hardware), so check refuses
// what the write would: an I/O list's rack row at its io.yaml row, a
// hand-written alias at the manifest. A hardware file that does not read
// is reported as the write reports it; with no target.logix there is no
// hardware configuration, as with no hardware: (the write of a project's
// program carries its aliases either way).
func logixAliasDiags(dir string, loc manifestLoc, m *project.Manifest) []Diag {
	var hw *writer.Hardware
	var err error
	if m.Target != nil && m.Target.Logix != nil {
		hw, err = logixHardware(dir, m.Target.Logix)
	}
	if err != nil {
		chk.stopped() // the alias rules need the hardware
		return []Diag{{File: loc.file, Sev: sevError, Implicit: true, Prefix: "logix target: ", ID: simID(err, writer.HardwareRule), Msg: err.Error(), ShowID: true}}
	}
	rows := map[string]Diag{}
	if set := m.IOListSet(); set != nil {
		for i, sig := range set.File.Signals {
			if tag := set.TagOf(i); tag != "" {
				rows[ir.NameKey(tag)] = Diag{File: filepath.Join(loc.dir, filepath.FromSlash(set.File.Name)), Line: sig.Line, Col: 1}
			}
		}
	}
	var out []Diag
	for _, p := range writer.AliasProblems(hw, manifestAliases(m)) {
		d, ok := rows[ir.NameKey(p.Tag)]
		if !ok {
			d = Diag{File: loc.file}
		}
		d.Sev, d.Prefix, d.ID, d.Msg, d.ShowID = sevError, "logix target: ", p.Rule, p.Msg, true
		if p.Warning {
			d.Sev = sevWarning
		}
		out = append(out, d)
	}
	if hw != nil {
		if msg := writer.EmbeddedModuleWarning(hw, m.Target.Logix.Processor); msg != "" {
			out = append(out, Diag{File: loc.file, Sev: sevWarning, Prefix: "logix target: ", ID: writer.LocalModuleRule, Msg: msg, ShowID: true})
		}
	}
	return out
}

// checkSiemensTarget reports every construct the S7-1500 SCL writer
// (siemens/writer) refuses in the project in dir, in check's gcc-style
// lines: the writer itself runs, so check and the deploy share one rule
// table. A diagnostic with no line (a task, a block name) is reported
// against the manifest. Returns the number of errors.
func checkSiemensTarget(dir, manifestName, manifestFile string) int {
	// Either failure means the writer's rules did not run.
	fail := func(d Diag) int {
		emit(d)
		chk.stopped()
		return 1
	}
	in, err := siemensWriterInput(dir, manifestName)
	if err != nil {
		return fail(Diag{File: manifestFile, Sev: sevError, Implicit: true, Prefix: "siemens target: ", ID: "siemens/input", Msg: err.Error()})
	}
	out, diags, err := swriter.Write(in)
	if err != nil {
		return fail(Diag{File: manifestFile, Sev: sevError, Implicit: true, Prefix: "siemens target: ", ID: "siemens/write", Msg: err.Error()})
	}
	at := func(p string) string {
		if p == "" || p == project.ManifestName {
			return manifestFile
		}
		return p
	}
	silence := func(d swriter.Diag) {
		w := Diag{File: at(d.Path), Sev: sevWarning, ID: d.Rule, Msg: d.Message}
		if d.Line > 0 {
			w.Line, w.Col = d.Line, 1
		}
		off(w, d.Reason)
	}
	report := func(d swriter.Diag) {
		where := at(d.Path)
		dd := Diag{File: where, Sev: sevError, Implicit: true, Prefix: "siemens target: ", ID: d.Rule, Msg: d.Message, ShowID: true}
		if d.Line > 0 {
			dd.Line, dd.Col = d.Line, 1
		}
		emit(dd)
	}
	for _, d := range diags {
		report(d)
	}
	// Where the CPU can behave differently from nautilus (writer.Output
	// Warnings): warnings, not errors, and check: disable: switches one
	// off (an @allow pragma did in the writer).
	ws, nbad := out.Warnings, 0
	if m, err := project.ReadManifest(project.DirFS(dir), manifestName); err == nil {
		quiet, bad := siemensQuiet(m.Check)
		nbad = len(bad)
		for _, msg := range bad {
			emit(Diag{File: manifestFile, Sev: sevError, ID: "siemens/check-disable-unknown", Msg: msg, ShowID: true})
		}
		var quieted []swriter.Diag
		ws, quieted = withoutQuiet(ws, quiet)
		for _, d := range quieted {
			silence(d)
		}
	}
	for _, d := range out.Silenced {
		silence(d)
	}
	for _, l := range siemensWarningLines(ws, at, checkVerbose) {
		emit(Diag{Raw: l, Sev: sevWarning, ID: "siemens/output-warning", Msg: l})
	}
	return len(diags) + nbad
}

// checkManifest cross-checks a manifest project's declared tags against the
// tags its programs actually bind, in both directions. Returns (errors,
// warnings).
//
// The asymmetry is deliberate:
//
//   - a program READS a tag the manifest never declares → error. Undeclared
//     means unseeded and not driver-fed, so the first read faults the scan.
//     This is the failure that used to wait until commissioning.
//   - a program only WRITES an undeclared tag → warning. It runs, but it
//     reaches an HMI with no unit and no description.
//   - the manifest declares a tag no program binds → warning. Often correct
//     (driver- or HMI-only tags are real), so it cannot be an error — but it
//     is also what a stale generated tag file looks like.
func checkManifest(paths []string, manifestName, target string) (errs, warns int) {
	dir, ok := manifestDir(paths, manifestName)
	if !ok {
		return 0, 0 // not a manifest project; compiling the files was the whole job
	}
	loc := newManifestLoc(dir, manifestName)
	if raw, err := project.ReadManifest(project.DirFS(dir), manifestName); err == nil {
		chk.off = raw.Check.WarningsDisabled()
		// The callers count what they emit; what was not said comes off.
		droppedAt := chk.dropped
		defer func() {
			warns -= chk.dropped - droppedAt
			chk.off = nil
		}()
	}
	var fsys fs.FS = project.DirFS(dir)
	if target == "logix" {
		// A rung kept as Logix text is analysed as its operands, read and
		// written (analysisFS); a runtime is built here only to check it.
		fsys = analysisFS{fsys}
	}
	proj, err := project.Load(fsys, manifestName)
	if err != nil {
		emitManifestErr(loc, err)
		return 1, 0
	}
	if chk.sim != nil {
		chk.sim.Replaced = append(chk.sim.Replaced, proj.SimReplaced...)
		for _, r := range proj.SimReplaced {
			emit(Diag{File: loc.file, Sev: sevInfo, ID: "sim/replaced", Msg: "sim-only: " + r.String()})
		}
	}

	// A driver's own non-fatal findings: an unset credential variable, a
	// missing secret file, a weak SNMP auth. Warnings, never errors — this
	// runs on laptops that have none of the secrets a controller will.
	for _, w := range driverWarnings(proj.Runtime.Driver) {
		warns++
		dw(loc.file, "driver/warning", w)
	}
	if name, in, out := project.MemoryOwned(proj.Runtime.Driver); len(in)+len(out) > 0 {
		tags := slices.Concat(in, out)
		slices.Sort(tags)
		emit(Diag{File: loc.file, Sev: sevInfo, ID: "driver/memory-tags", Msg: fmt.Sprintf("memory driver %q owns the tags no other driver binds (no device reads or writes them): %s", name, strings.Join(tags, ", "))})
	}
	for _, w := range sharedHostWarnings(proj.Runtime.Driver) {
		warns++
		dw(loc.file, "driver/shared-host", w)
	}
	for _, w := range sendBudgetWarnings(proj) {
		warns++
		dw(loc.file, "driver/send-budget", w)
	}
	for _, w := range leaseWarnings(proj) {
		warns++
		dw(loc.file, "redundancy/lease", w)
	}
	for _, w := range peerTLSWarnings(proj, os.Getenv) {
		warns++
		dw(loc.file, "driver/peer-tls", w)
	}

	// A test's skip: ran out its day: the test runs again, and the file
	// should say so (#1507).
	for _, w := range expiredSkipWarnings(dir, time.Now()) {
		warns++
		emit(Diag{Raw: w, Sev: sevWarning, ID: "tests/skip-expired", Msg: w})
	}

	// The project's guidance for AI assistants is not this naut's text for
	// the project, conflicted, or not imported by CLAUDE.md (agents.go; a missing or
	// home-grown AGENTS.md is deliberately not a warning).
	for _, w := range agentsWarnings(dir) {
		warns++
		dw(loc.file, "agents/stale", w)
	}

	// The served HMI predates an edit it compiles in (a mimic, a scene,
	// its own code): what the operator sees is not what the files say.
	if !proj.HMIMissing && proj.HMIApp == "" {
		if src := project.StaleHMISource(project.DirFS(dir), proj.HMIDir); src != "" {
			warns++
			emit(Diag{File: loc.file, Sev: sevWarning, ID: "hmi/stale-build", Msg: fmt.Sprintf("server.hmi: %s is older than %s — run npm run build in %s", proj.HMIDir, src, project.HMIBuildHint(proj.HMIDir)), Fix: "npm run build in " + project.HMIBuildHint(proj.HMIDir)})
		}
	}

	// A deploy target's own section (target.siemens's station spec, its
	// agent URL): loading is lenient so the editor keeps every tag while
	// a station is half typed, and the problems are errors here.
	if raw, rerr := project.ReadManifest(project.DirFS(dir), manifestName); rerr == nil {
		for _, p := range raw.Target.Problems() {
			errs++
			de(loc.file, "target/station-problem", p.String())
		}
	}

	// A device row is realised by the nautilus runtime's drivers and its
	// adapter, which computes the struct and its derived members. Neither
	// writer carries them: the type would be written and nothing on the
	// controller would fill it, so no member (a derived one included) could
	// be trusted. A gap, named, rather than a device that never updates.
	if (target == "logix" || target == "siemens") && proj.Devices().Len() > 0 {
		errs++
		de(loc.file, "target/devices-unsupported", devicesOnTargetMessage(target))
	}

	// A wired instance (#1458) is filled and commanded by the nautilus
	// runtime's drivers. Neither writer carries wiring yet: the TYPE would be
	// written and nothing on the controller would fill its members. Our gap,
	// named, with the issue that closes it (design §14).
	// (The Siemens writer's own input refuses it too, so the Siemens
	// target's rules below report it as well; Logix is said here.)
	if target == "logix" {
		var quiet map[string]bool
		if m, err := project.ReadManifest(project.DirFS(dir), manifestName); err == nil {
			quiet = m.Check.TargetDisabled("logix")
			for _, msg := range logixQuietErrors(quiet) {
				errs++
				de(loc.file, "logix/check-disable-unknown", msg)
			}
			if err := project.WiredOnTarget(m, target); err != nil {
				errs++
				de(loc.file, "target/wired-unsupported", err.Error())
			}
			if m.Target != nil && m.Target.Logix != nil {
				if ok, err := m.Target.Logix.DownloadsAllowed(); err != nil {
					errs++
					de(loc.file, "logix/downloads", err.Error())
				} else if ok {
					for _, w := range logixDownloadPinWarnings(m.Target.Logix) {
						d := Diag{File: loc.file, Sev: sevWarning, ID: w.rule, Msg: w.msg, ShowID: true}
						if quiet[w.rule] {
							off(d, "")
							continue
						}
						warns++
						emit(d)
					}
				}
			}
			if m.Target != nil && m.Target.Logix != nil {
				if _, err := m.Target.Logix.WritesAllowed(); err != nil {
					errs++
					de(loc.file, "logix/writes", err.Error())
				}
				for _, msg := range logixRecordProblems(dir, m) {
					errs++
					de(loc.file, "logix/programs", msg)
				}
			}
			for _, name := range undeclaredControllerScoped(dir, m) {
				errs++
				de(loc.file, "logix/controller-scoped-undeclared", undeclaredScopedMessage(name))
			}
			if m.Target != nil && m.Target.Logix != nil {
				t := m.Target.Logix
				if p := writer.ControllerAttributeProblem(t.Processor, t.Revision, t.ControllerAttributes); p != "" {
					errs++
					de(loc.file, writer.ControllerAttributeRule, p)
				}
			}
			for _, d := range append(logixAliasDiags(dir, loc, m), logixDefinitionDiags(dir, loc, m)...) {
				if d.Sev == sevWarning {
					if quiet[d.ID] {
						off(d, "") // check: disable: in nautilus.yaml
						continue
					}
					warns++
				} else {
					errs++
				}
				emit(d)
			}
		}
		// A memory-only instance is written as a controller tag (Q15), and
		// a Logix tag keeps its value across a power cycle: the members
		// nautilus starts over on a restart do not (Q1 of slice 17).
		for _, w := range logixRestartWarnings(proj.Wired(), proj.Retain != nil) {
			d := Diag{File: loc.file, Sev: sevWarning, ID: writer.RestartRule, Msg: w, ShowID: true}
			if quiet[writer.RestartRule] {
				off(d, "")
				continue
			}
			warns++
			emit(d)
		}
	}

	// Retained memory members (#1458 slice 6) with no retain: section are
	// kept by nothing: each starts from its initial value on every restart,
	// as a setpoint does (design §7, Q3). Said once, naming them. Not on a
	// Logix target: the controller keeps every tag's value, and the Logix
	// warning above says so for the same members.
	if w := retainedMemoryWarning(proj.Wired(), proj.Retain != nil); w != "" && target != "logix" {
		warns++
		dw(loc.file, "wiring/retained-memory-unkept", w)
	}
	es, ws := checkRetainStore(loc, dir, manifestName, target)
	errs, warns = errs+es, warns+ws
	// A member the wiring leaves out is retained memory (design §1): one
	// line listing them, so a forgotten entry is seen. Not a warning: it is
	// how user members on a wired type need no wiring at all.
	if l := implicitMemoryInfo(proj.Wired()); l != "" {
		emit(Diag{File: loc.file, Sev: sevInfo, ID: "wiring/implicit-memory", Msg: l})
	}
	// An expr: member's bare name that reads a sibling where a project tag
	// of that name exists: the sibling wins (one-struct-model §6).
	for _, w := range proj.ExprShadows() {
		warns++
		dw(loc.file, "wiring/expr-shadows-tag", w)
	}
	for _, w := range proj.WiringWarnings() {
		warns++
		dw(loc.file, "wiring/warning", w)
	}
	// A profile's event: point in tags mode is a level command (#1538).
	for _, w := range proj.Devices().TagsModeWarnings() {
		warns++
		dw(loc.file, "devices/tags-mode-event", w)
	}

	// Members mode: an IO-Link master's ports' process data out is no master
	// command (#1458 slice 16, ruling A); a file that writes one is told the
	// fix, beside the compiler's "no such member".
	if ds := proj.Devices(); ds.Members() {
		for _, msg := range portOutWrites(dir, ds) {
			errs++
			de(msg.at, "devices/port-out-write", msg.text)
		}
	}
	// Tags mode: a twin of a port's process data out (the ice3's PdoU32) is
	// still declared, so the project loads, but its writes are dropped
	// (#1550): a warning with the fix (an error from the next minor).
	if ds := proj.Devices(); !ds.Members() {
		for _, msg := range twinWrites(dir, ds) {
			warns++
			dw(msg.at, "devices/twin-write", msg.text)
		}
	}

	// The rows still make command tags: say once, with the one to start from,
	// that Cmd members are the way forward (device-commands: members).
	if ds := proj.Devices(); ds.Len() > 0 && !ds.Members() && ds.MembersRefusal() == nil && filepath.Base(loc.file) == project.ManifestName {
		if rs := append(commandRenames(ds), portRenames(ds)...); len(rs) > 0 {
			warns++
			dwf(loc.file, "devices/command-tags-migrate", "devices: rows still make command tags (%s); run `naut devices migrate` to use %s", rs[0].old, rs[0].new)
		}
	}

	// Without an alarms: section nothing watches the devices: the profiles'
	// alarms and every device's comms-loss alarm are alarms like the rest.
	if proj.Devices().Len() > 0 && proj.Alarms == nil {
		warns++
		dwf(loc.file, "devices/no-alarms-section", "devices: rows are declared but there is no alarms: section, so a device that stops answering raises nothing (add `alarms: {}` to get the devices' comms-loss and profile alarms)")
	}
	// The same for the instances: their connections' comms-loss alarms and
	// the wirings' alarms are alarms like the rest.
	if wiredConnections(proj.Wired()) && proj.Alarms == nil {
		warns++
		dwf(loc.file, "instances/no-alarms-section", "instances read devices or their wirings declare alarms, but there is no alarms: section, so nothing is raised (add `alarms: {}` to get the instances' comms-loss and wiring alarms)")
	}

	// The Siemens writer's rules, on the project it would write.
	if target == "siemens" {
		errs += checkSiemensTarget(dir, manifestName, loc.file)
	}

	// The first task's name: key is a footgun, not a choice: Load (like
	// Sources, for a warm swap) assigns the first task runtime.MainTaskName
	// unconditionally, so a manifest author who names it — e.g. expecting
	// suspend: [that name] to work in an acceptance test — gets no
	// diagnostic here, just a task whose declared name silently does
	// nothing, and a confusing "no task \"that name\"" failure later at
	// `naut test` or `naut run`. Flagged here instead, while it's cheap to
	// fix — a warning, not an error: the key never changed behaviour, so a
	// manifest that carried it kept working and must keep passing check.
	if raw, rerr := project.ReadManifest(project.DirFS(dir), manifestName); rerr == nil &&
		len(raw.Tasks) > 0 && raw.Tasks[0].Name != "" {
		warns++
		dwf(loc.file, "manifest/first-task-name", "%s's first task names itself %q, but the first task "+
			"is always %q — the name: key on it is ignored; drop it (or move the "+
			"program to a later task if it should be named %q)", manifestLabel(manifestName), raw.Tasks[0].Name, runtime.MainTaskName, raw.Tasks[0].Name)
	}

	rt, err := runtime.New(proj.Runtime)
	if err != nil {
		// The per-file pass already reported real compile errors; reaching
		// here means the composed resource failed for some other reason.
		dbare(loc.tag(tagNamedInError(err)), "tags/invalid", "%s", err)
		return 1, 0
	}
	if err := globalInstanceGaps(proj, rt); err != nil {
		dbare(loc.file, "project/global-instance-gap", "%s", err)
		return 1, 0
	}
	warns += checkRetainInstances(proj, rt, dir, manifestName, target)

	// A pair's state stream (#710 S1b): an image too big to send at all,
	// or too big for the budget at 10 a second.
	for _, w := range streamWarnings(proj) {
		warns++
		dw(loc.file, "streams/warning", w)
	}

	// A READ or WRITE whose ID names no channel would fail every request
	// with STATUS -1; say so now, with the fix.
	for _, id := range rt.UnknownChannels() {
		errs++
		def(loc.file, "channels/undeclared", "a READ or WRITE names channel %q, which channels: does not "+
			"declare — add it to %s (name: %s, type: cip, host: …) or fix the ID", id, manifestLabel(manifestName), id)
	}

	// A protocol input reads as its init: (or the zero of its type) until
	// its device first answers — but only when some type is knowable for
	// it. One with none stays absent until then, which faults nothing (no
	// program reads it, or the program would have typed it) but leaves an
	// HMI or a Sparkplug birth with no value for it. Say so, with the fix.
	for _, name := range rt.UntypedCommsInputs() {
		if project.SimOnly() {
			// Its real driver may well know the type; nobody asked it.
			emit(Diag{File: loc.tag(name), Sev: sevInfo, ID: "comms/untyped-input", Fix: "give the tag an init: or a type:",
				Msg: fmt.Sprintf("input %q has no init: and no type: and no program declares it, so it has no value while its driver is simulated", name)})
			continue
		}
		warns++
		dwf(loc.tag(name), "comms/untyped-input", "input %q comes from a communications driver but has no "+
			"knowable type (no type:, no program declares it, the driver cannot say), "+
			"so it has no value until the device first delivers one — give it a type: "+
			"to have it read as zero until then", name)
	}

	// A declared tag and a driver binding that differ only in case. Program
	// identifiers are case-insensitive, but the driver delivers (and accepts
	// writes for) its binding's exact spelling and the tag store matches
	// exactly, so `m1_kw` never receives what the driver delivers as
	// `M1_KW`, and nothing else says so (#544).
	for _, m := range caseOnlyBindings(proj.Runtime.Tags, proj.Runtime.Driver) {
		errs++
		def(loc.tag(m.tag), "driver/binding-case", "tag %q is spelled %q in the driver's bindings — the driver "+
			"matches names exactly, so this tag would never %s; spell both the same", m.tag, m.binding, m.never)
	}

	// sparkplug.writable against the names a command can carry: a pattern
	// that matches none is a typo, a renamed tag, or an old character
	// class ("Pump[12]") that is an array index now.
	for _, w := range sparkplug.WritableWarnings(rt, proj.SparkplugWritable()) {
		warns++
		dw(loc.file, "sparkplug/writable", w)
	}
	// Under an auth: block a command writes only what auth.sparkplug
	// allows (#708 PR 8b): sparkplug.writable with no grant opens nothing.
	if sparkplugGrantMissing(proj) {
		warns++
		dwf(loc.file, "sparkplug/write-grant-missing", "sparkplug.writable opens tags, but the auth: block's sparkplug: grants no write "+
			"(no grant, or a role without write such as viewer), so every Sparkplug command write is refused; "+
			"set `sparkplug: operator` (or a role with write, with areas) under auth:")
	}

	// What the auth: block's compiler found odd but not wrong: an
	// auth.oidc.groups key that looks like a display name.
	if proj.Auth != nil {
		for _, w := range proj.Auth.Warnings() {
			warns++
			dw(loc.file, "auth/warning", w)
		}
	}

	// auth: + an OPC UA server + anonymous: none: clients with no user or
	// mapped certificate read nothing (#1131).
	if msg := strings.TrimSpace(opcuaAnonymousReadsNotice(proj)); msg != "" {
		warns++
		dw(loc.file, "auth/warning", strings.Join(strings.Fields(strings.TrimPrefix(msg, "auth: ")), " "))
	}

	// opcua.writable against the tags it is meant to open: a pattern that
	// opens nothing, or only inputs (never writable), is a list that does
	// not say what its author thinks; an output a program writes is open to
	// a client only until the next commit.
	if proj.OPCUA != nil {
		for _, w := range opcuaserver.WritableWarnings(rt, proj.OPCUA.Writable) {
			warns++
			dw(loc.file, "opcua/writable", w)
		}
		if w := opcuaserver.AnonymousWritesWarning(proj.OPCUA.AnonymousWrites, proj.OPCUA.Writable, proj.OPCUA.Endpoint); w != "" {
			warns++
			dw(loc.file, "opcua/anonymous-writes", w)
		}
	}

	// Keyed by ir.NameKey: tag names are case-insensitive identifiers, so a
	// program's `level` binds the manifest's Level.
	declared := make(map[string]bool, len(proj.Runtime.Tags))
	for _, d := range proj.Runtime.Tags {
		declared[ir.NameKey(d.Name)] = true
	}
	// A task's dt-tag is written by the runtime every scan, so a program may
	// read it without any tag entry. It is declared in the manifest — just
	// not under tags: — and reporting it would be a false alarm on the one
	// tag the manifest is most certain about.
	if proj.Runtime.DtTag != "" {
		declared[ir.NameKey(proj.Runtime.DtTag)] = true
	}
	for _, t := range proj.Runtime.Tasks {
		if t.DtTag != "" {
			declared[ir.NameKey(t.DtTag)] = true
		}
	}
	// The substitute table's tags are declared by the runtime when it
	// starts (runtime.Options.Substitutable), not under tags:.
	if len(proj.Runtime.Substitutable) > 0 {
		for _, n := range project.SubstituteCompanionNames(proj.Runtime.Substitutable) {
			declared[ir.NameKey(n)] = true
		}
	}
	uses := rt.GlobalUses()

	for _, name := range sortedNames(rt.Globals()) {
		if declared[ir.NameKey(name)] {
			continue
		}
		switch {
		case uses.Read[name]:
			errs++
			def(loc.file, "tags/read-undeclared", "the programs read %q, which %s declares no tag for — "+
				"an undeclared tag is never seeded and never driver-fed, so the first "+
				"read faults the scan", name, manifestLabel(manifestName))
		default:
			warns++
			dwf(loc.file, "tags/written-undeclared", "the programs write %q, which %s declares no tag for — "+
				"it will reach an HMI with no unit and no description", name, manifestLabel(manifestName))
		}
	}

	// An UNTYPED output with no init: is never seeded: it holds nothing
	// until a program writes it, and a read before that faults the scan
	// with "undefined tag" (nautilus#560). A typed one starts at the zero
	// of its type (nautilus#696), so its reads are never early. A seal-in
	// reads its own coil first, so it faults on scan one and — the faulting
	// rung being the one that writes the tag — on every scan after. Only a program's own earlier
	// write counts (runtime.ReadBeforeWrite). An error when some path the
	// scan can take reaches the read unwritten; a warning when it is
	// unwritten only if a loop runs zero times.
	readFirst := map[string][]runtime.EarlyRead{}
	for name, reads := range rt.ReadBeforeWrite() {
		readFirst[ir.NameKey(name)] = append(readFirst[ir.NameKey(name)], reads...)
	}
	writtenAnywhere := map[string]bool{}
	for name := range uses.Written {
		writtenAnywhere[ir.NameKey(name)] = true
	}
	for _, d := range proj.Runtime.Tags {
		if d.Role != runtime.RoleOutput || d.Init != nil || d.Type != "" {
			continue
		}
		var sure, maybe []runtime.EarlyRead
		for _, r := range readFirst[ir.NameKey(d.Name)] {
			if r.Sure {
				sure = append(sure, r)
			} else {
				maybe = append(maybe, r)
			}
		}
		switch {
		case len(sure) > 0:
			errs++
			def(loc.tag(d.Name), "tags/output-untyped", "output %q has no init: or type:, and %s — an untyped output with "+
				"no init: holds nothing until it is written, so that read faults the scan with "+
				"\"undefined tag %s\"; give it an init:%s, or a type: to start it at that type's zero", d.Name, earlyReads(sure, writtenAnywhere[ir.NameKey(d.Name)]), d.Name, initHint(d, rt))
		case len(maybe) > 0:
			warns++
			dwf(loc.tag(d.Name), "tags/output-untyped-maybe", "output %q has no init: or type:, and %s — if a read comes "+
				"first it faults the scan with \"undefined tag %s\"; give it an init:%s, or a "+
				"type: to start it at that type's zero", d.Name, earlyReads(maybe, true), d.Name, initHint(d, rt))
		}
	}

	// An alias input the logic reads that no driver delivers (#1754): an
	// alias is the I/O point itself, so it gets no start value and a read
	// faults the scan ("undefined tag") until a driver delivers it.
	if raw, rerr := project.ReadManifest(project.DirFS(dir), manifestName); rerr == nil {
		for _, name := range undeliveredAliasInputs(proj.Runtime.Tags, manifestAliases(raw), proj.Runtime.Driver, uses.Read) {
			warns++
			dwf(loc.tag(name), "tags/alias-undelivered", "input %q is an alias (%s) the programs read, and no driver delivers it, "+
				"so it has no value and the first read faults the scan with \"undefined tag %s\": add an I/O driver "+
				"under driver: or drivers: that delivers %s (the rack's, or a simulated one for a first run)",
				name, manifestAliases(raw)[name], name, name)
		}
	}

	bound := map[string]bool{}
	for name := range rt.Globals() {
		bound[ir.NameKey(name)] = true
	}
	// A screen or 3D scene that binds or writes a tag uses it, and so does an
	// alarm on it, whatever the programs do. All are reported on further down.
	sreports, serrs, swarns, sceneErr := proj.CheckScenes(project.DirFS(dir), rt)
	for _, r := range sreports {
		for _, name := range r.Tags {
			bound[ir.NameKey(name)] = true
		}
	}
	mreports, merrs, mwarns := proj.CheckMimics(project.DirFS(dir), rt, manifestName == project.ManifestName)
	for _, r := range mreports {
		for _, name := range r.Tags {
			bound[ir.NameKey(name)] = true
		}
	}
	defs, aerrs, awarns, alarmErr := proj.CheckAlarms(rt)
	for _, d := range defs {
		root := d.Tag
		if i := strings.IndexAny(root, ".["); i >= 0 {
			root = root[:i]
		}
		bound[ir.NameKey(root)] = true
	}
	// A writable list names an outside writer: what it opens is used.
	var opcuaOpen writable.Patterns
	if proj.OPCUA != nil {
		opcuaOpen = proj.OPCUA.Writable
	}
	sparkplugOpen := writable.Patterns(proj.SparkplugWritable())
	unread := unreadMembers(proj.Runtime.Driver)
	for _, d := range proj.Runtime.Tags {
		allows, notes := entryAllows(loc.comments[ir.NameKey(d.Name)])
		for _, n := range notes {
			warns++
			emit(Diag{File: loc.tag(d.Name), Sev: sevWarning, ID: n.Rule, Msg: n.Message, ShowID: true})
		}
		_, ranged := rt.Tags().Range(d.Name)
		for _, msg := range bareTimes(d.Name, rt.Tags().TypeOf(d.Name), d.Init, ranged) {
			if why, ok := allows[bareTimeRule]; ok {
				off(Diag{File: loc.tag(d.Name), ID: bareTimeRule, Msg: msg}, why)
				continue
			}
			warns++
			dwf(loc.tag(d.Name), "tags/time-bare-number", "%s", msg)
		}
		if msg := unread[ir.NameKey(d.Name)]; msg != "" {
			if why, ok := allows[unreadMemberRule]; ok {
				off(Diag{File: loc.tag(d.Name), ID: unreadMemberRule, Msg: msg}, why)
			} else {
				warns++
				dwf(loc.tag(d.Name), "sparkplug/member-unread", "%s", msg)
			}
		}
		if bound[ir.NameKey(d.Name)] {
			continue
		}
		// An INPUT no program binds is not a defect: the driver fills it and
		// an HMI or Sparkplug republishes it, which is what most of an
		// imported tag list is for. client60 is the proof — every one of its
		// unbound tags is telemetry, and warning on all of them would teach
		// people to ignore this warning before it ever caught anything.
		//
		// The other roles have no such excuse. A setpoint or state exists to
		// be read by logic, and an output that nothing writes ships its seed
		// to the field forever.
		if d.Role == runtime.RoleInput {
			continue
		}
		// An I/O list row with bindings off declares its input as state (a
		// bench sim writes it): it is still a field input, and IO010 is the
		// rule for one nothing reads.
		if d.Role == runtime.RoleState && proj.DeclaredByIOList(d.Name) {
			continue
		}
		// A device's command tag that no program writes is not shipped
		// either: the driver records its first push as the baseline and
		// sends only changes, so an unwritten command never reaches the
		// device. A profile offers every writable point; a project uses
		// some (device-library.md §3.2).
		if proj.Devices().IsCommand(d.Name) {
			continue
		}
		// A device's struct tag is an input in tags mode (skipped above) and
		// holds its commands in members mode: a project may read none of it.
		if proj.Devices().Members() && proj.Devices().IsDevice(d.Name) {
			continue
		}
		if t := rt.Tags().TypeOf(d.Name); writerOpens(opcuaOpen, d.Name, t, true) || writerOpens(sparkplugOpen, d.Name, t, false) {
			continue
		}
		if why, ok := allows[unboundRule]; ok {
			off(Diag{File: loc.tag(d.Name), ID: unboundRule, Msg: d.Name + " is not bound by any program"}, why)
			continue
		}
		warns++
		// Named by the file that declares it: a tag file's tag is not
		// declared by the manifest, whatever lists the tag file.
		declarer := manifestLabel(manifestName)
		if f := loc.tagFile(d.Name); f != "" {
			declarer = f
		}
		dwf(loc.tag(d.Name), "tags/declared-unbound", "%s declares %s %q, which no program binds — "+
			"dead, or a stale generated entry", declarer, roleName(d.Role), d.Name)
	}

	// A tag-meta key that matched a tag was folded into that tag's own
	// documentation by Load; what survives in Meta matched nothing. A dotted
	// key is a field path and legitimate, so only bare names are reported —
	// which is where a typo in a hand-written documentation block shows up.
	for _, key := range sortedNames(proj.Runtime.Meta) {
		if strings.Contains(key, ".") || declared[ir.NameKey(key)] {
			continue
		}
		warns++
		dwf(loc.file, "tag-meta/unknown-tag", "tag-meta documents %q, which is not a declared tag — "+
			"documentation for a tag that does not exist reaches nothing", key)
	}

	// Alarms: the rules really expand, the templates really interpolate,
	// and every condition path really names a BOOL. Offline — no engine is
	// constructed, nothing is opened.
	if alarmErr != nil {
		errs++
		de(loc.file, "alarms/invalid", "alarms: "+alarmErr.Error())
		return errs, warns
	}
	for _, m := range aerrs {
		errs++
		de(loc.file, "alarms/error", m)
	}
	for _, m := range awarns {
		warns++
		dw(loc.file, "alarms/warning", m)
	}
	if proj.Alarms != nil {
		// The contacts and secrets on this machine, when it has them: a
		// person a level pages with no address for the channel is an
		// error here, a failed send (no-contact) on a running controller.
		sd := ""
		if !project.SimOnly() { // the machine's files are not the project's
			sd, _ = controllerStateDir("the alarm contacts", proj.AuthStateDir, proj.Name, dir, true, os.Getenv)
		}
		cerrs, cwarns := checkContacts(proj.Alarms, sd, false)
		// Web Push pages a person's phone: with no one able to sign in, no
		// phone can be subscribed and every page fails no-contact.
		if proj.Alarms.Channels != nil && proj.Alarms.Channels.Push != nil && (proj.Auth == nil || !(proj.Auth.HasUsers() || proj.Auth.OIDC())) {
			cwarns = append(cwarns, "alarms.channels.push: nobody can sign in (no auth: users or auth.oidc), and a push subscription belongs to a signed-in person, so every page would fail no-contact: add an auth: block with users (naut users add)")
		}
		aerr2, awarn2 := ackLinkChecks(proj)
		cerrs, cwarns = append(cerrs, aerr2...), append(cwarns, awarn2...)
		for _, m := range cwarns {
			warns++
			dw(loc.file, "alarms/ack-link", m)
		}
		for _, m := range cerrs {
			errs++
			de(loc.file, "alarms/contact", m)
		}
		// The count is the auditable half of "a few rules cover thousands
		// of alarms": `naut alarms list` dumps what they became.
		say("%s: %d alarm definitions\n", loc.file, len(defs))
	}

	// Substitutes: every rule's value really fits its tag's type (the rules
	// themselves were resolved against the input tags when the project
	// loaded, so one matching nothing is already an error).
	for _, m := range proj.CheckSubstitutes(rt) {
		errs++
		de(loc.file, "substitutes/error", m)
	}
	for _, w := range substituteAckWarnings(dir, proj.Substitutes()) {
		w.File = loc.file
		if !w.Off {
			warns++
		}
		emit(w)
	}
	if n := len(proj.Substitutes()); n > 0 {
		say("%s: %d substitutable inputs\n", loc.file, n)
	}

	// Checkout (#719): the sheet's points name tags the project has, a
	// forced point is a declared output, and a single-person sign-off warns.
	cerrs, cwarns := proj.CheckCheckout(rt)
	for _, m := range cerrs {
		errs++
		de(loc.file, "checkout/error", m)
	}
	for _, m := range cwarns {
		warns++
		dw(loc.file, "checkout/warning", m)
	}
	if sh := proj.CheckoutSheet(); sh != nil {
		say("%s: %d checkout points\n", loc.file, len(sh.Points))
	}

	// Cameras (#724): each names equipment the plant has, and a camera that
	// needs credentials has them in the secrets file.
	camErrs, camWarns := proj.CheckCameras()
	ce, cw := checkCameraAlarms(proj, defs)
	camErrs, camWarns = append(camErrs, ce...), append(camWarns, cw...)
	if len(proj.Cameras) > 0 {
		sd, _ := controllerStateDir("the camera credentials", proj.AuthStateDir, proj.Name, dir, true, os.Getenv)
		e2, w2 := checkCameraSecrets(proj, sd, false)
		camErrs, camWarns = append(camErrs, e2...), append(camWarns, w2...)
	}
	for _, m := range camErrs {
		errs++
		de(loc.file, "cameras/error", m)
	}
	for _, m := range camWarns {
		warns++
		dw(loc.file, "cameras/warning", m)
	}
	if n := len(proj.Cameras); n > 0 {
		say("%s: %d cameras\n", loc.file, n)
	}

	// Scenes: every *.scene.json at the root really binds struct tags the
	// manifest declares, and every kind really finds its members on them.
	// Same offline discipline as alarms; docs/design/spatial-hmi.md §3b.
	if sceneErr != nil {
		errs++
		de(loc.file, "scenes/invalid", "scenes: "+sceneErr.Error())
		return errs, warns
	}
	for _, m := range serrs {
		errs++
		de(loc.file, "scenes/error", m)
	}
	for _, m := range swarns {
		warns++
		dw(loc.file, "scenes/warning", m)
	}
	for _, r := range sreports {
		say("%s: scene %s: %d nodes, %d pipes\n", loc.file, r.File, r.Nodes, r.Pipes)
	}

	// Screens: every *.mimic.json binds tags the project declares, its
	// controls write tags the API lets them, its pipes end on ports that
	// exist; then the screen is built, as naut run would serve it, so a
	// component that won't compile (or would throw when it mounts) is an
	// error here and not a blank box on the operator's screen.
	for _, m := range merrs {
		errs++
		de(loc.file, "mimics/error", m)
	}
	for _, m := range mwarns {
		warns++
		dw(loc.file, "mimics/warning", m)
	}
	for _, r := range mreports {
		say("%s: screen %s: %d equipment, %d pipes\n", loc.file, r.File, r.Equipment, r.Pipes)
		for _, m := range r.Unpiped {
			warns++
			dw(loc.file, "mimics/unpiped", m)
		}
		for _, m := range r.PortsOutside {
			warns++
			dw(loc.file, "mimics/port-outside", m)
		}
	}

	// The plant model (plant:): its own rules, its tags and devices, the
	// alarms' equipment and what the drawings name (docs/design/plant-model.md).
	var eqKeys []string
	for _, d := range defs {
		eqKeys = append(eqKeys, alarm.EquipmentOf(d))
	}
	if prep, perrs, pwarns := proj.CheckPlant(project.DirFS(dir), rt, eqKeys); proj.Plant != nil {
		for _, m := range perrs {
			errs++
			de(loc.file, "plant/error", m)
		}
		for _, m := range pwarns {
			warns++
			dw(loc.file, "plant/warning", m)
		}
		// a pragma with no reason is warned of once, whichever rule it names
		noted := map[string]bool{}
		assetWarn := func(typ string, d Diag) {
			file, why, allowed, notes := assetTypeAllow(dir, manifestName, typ, d.ID)
			if !noted[file] {
				noted[file] = true
				for _, n := range notes {
					warns++
					emit(Diag{File: file, Line: n.Line, Col: n.Col, Sev: sevWarning, ID: n.Rule, Msg: n.Message, ShowID: true})
				}
			}
			d.File = file
			if allowed {
				off(d, why)
				return
			}
			warns++
			emit(d)
		}
		for _, key := range slices.Sorted(maps.Keys(proj.Plant.Types)) {
			t := proj.Plant.Types[key]
			if _, problem := proj.Plant.Base(t); problem != "" {
				assetWarn(t.Type, Diag{Sev: sevWarning, ID: "plant/asset-base", ShowID: true, Msg: problem})
			}
		}
		for _, typ := range prep.NoAlarms {
			assetWarn(typ, Diag{Sev: sevWarning, ID: "plant/no-alarms", ShowID: true, Msg: fmt.Sprintf("asset type %s declares alarms and the manifest has no alarms: section, so none is raised: add `alarms: {}` to %s", typ, filepath.Base(loc.file))})
		}
		say("%s: plant: %s, %d %s, %s, %s\n", loc.file, plural(prep.Areas, "area"), prep.Equipment, map[bool]string{true: "piece of equipment", false: "pieces of equipment"}[prep.Equipment == 1], plural(prep.Flows, "flow"), plural(prep.Types, "asset type"))
	}
	// The style file (style:) and the symbols' option lists.
	{
		e, w := checkStyle(loc, dir, proj)
		errs += e
		warns += w
	}
	// The I/O list (io-list:): its own rules ran at load (IO001..IO009), so
	// a project that got here passed them. The rules that need the programs,
	// the alarms and the screens run here (IO010, IO012, IO020, IO021).
	if set := proj.IOList(); set != nil {
		ierrs, iwarns := proj.CheckIOListAll(project.DirFS(dir), rt, defs, func(p iolist.Problem, why string) {
			off(ioDiagOf(loc, sevWarning, p), why)
		})
		for _, p := range ierrs {
			errs++
			emit(ioDiagOf(loc, sevError, p))
		}
		for _, p := range iwarns {
			warns++
			emit(ioDiagOf(loc, sevWarning, p))
		}
		say("%s: %s\n", loc.file, ioListSummary(set))
	}
	// The requirements file (requirements:): its own rules, its references
	// and the trace from the tests that cite it (REQ001..REQ008).
	{
		e, w := checkRequirements(loc, dir, proj, rt, defs, time.Now())
		errs += e
		warns += w
	}
	// The docs: introductions: what the printable page cannot render.
	warns += checkDocsIntro(loc, dir, proj)
	if hmiSource(proj) == "" && proj.Server.HMI != nil {
		// A screen naut did not build: server.hmi names a finished build, or
		// a build sits in .naut/hmi. Nothing of it is opened.
		page, how := proj.HMIDir, "name the app's source in server.hmi (the folder with src/routes in it) and naut builds it"
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(project.BuiltHMIDir), "index.html")); err == nil {
			page, how = project.BuiltHMIDir, "check the project's source with no "+project.BuiltHMIDir+" in it and naut builds it"
		}
		chk.skip(page, "prebuilt")
		if renderScreens {
			say("%s: hmi: screen %s not looked at (prebuilt: naut did not build it, so no page was opened); to have it checked, %s\n", loc.file, page, how)
		}
	}
	if src := hmiSource(proj); src != "" {
		res, err := buildHMIForCheck(proj, dir, renderScreens)
		var be *hmibuild.Error
		switch {
		case errors.As(err, &be):
			wrong := false
			for i, m := range be.Messages {
				if be.Kind(i) == hmibuild.NotJudged {
					warns++
					emit(hmiDiag(loc.file, "sim/screen-not-judged", sevWarning, m))
					continue
				}
				wrong = true
				errs++
				id := "hmi/error"
				if be.Kind(i) == hmibuild.Outside {
					id = "hmi/outside-project"
					if project.SimOnly() {
						id = project.SimOutsideProject
					}
				}
				emit(hmiDiag(loc.file, id, sevError, m))
			}
			if wrong {
				chk.setRender(renderFailed) // the screen does not build: not looked at, and an error
			} else {
				chk.setRender(renderOff) // nothing is known to be wrong with it
			}
		case err != nil:
			errs++
			chk.setRender(renderOff)
			de(loc.file, "hmi/build-failed", "hmi: "+err.Error())
		default:
			for _, w := range res.Warnings {
				warns++
				emit(hmiDiag(loc.file, "hmi/warning", sevWarning, w))
			}
			for _, n := range res.Notes {
				emit(Diag{File: loc.file, Sev: sevInfo, ID: "hmi/empty-package-json", Msg: "hmi: " + n})
			}
			say("%s: hmi: %s builds: %s (%s)\n", loc.file, src, plural(len(res.Pages), "page"), strings.Join(res.Pages, " "))
			for _, h := range res.HiddenPages() {
				errs++
				chk.setRender(renderFailed)
				emit(hmiDiag(loc.file, "hmi/error", sevError, hiddenPageText(h)))
			}
			switch {
			case !renderScreens:
				chk.setRender(renderOff)
			case generatedScreen(proj):
				chk.setRender(renderOff)
				emit(Diag{File: loc.file, Sev: sevInfo, Implicit: true, ID: "hmi/not-rendered", Msg: "hmi: not rendered: every page is generated from plant.yaml (no app, no mimic), and nothing in them is the project's to lay out"})
			default:
				e, w := renderHMI(loc.file, proj, res, pagesOf(res), checkDisables(dir, manifestName, project.RenderBlockedRule))
				errs += e
				warns += w
			}
		}
	}
	chk.crossed = append(chk.crossed, dir) // the last line: a return above leaves it out
	return errs, warns
}

// programList names programs for a diagnostic: "Interlocks", "Interlocks
// and Alarms", "A, B and C".
// earlyReads says which programs read an output before writing it, and
// why, one clause per program in task order. writtenAnywhere is whether
// any program writes it.
func earlyReads(reads []runtime.EarlyRead, writtenAnywhere bool) string {
	var parts []string
	for _, r := range reads {
		var part string
		switch {
		case !r.Sure:
			part = r.Program + " may read it before writing it (it is written first only inside a loop that may run zero times)"
		case !r.Writes && writtenAnywhere:
			part = r.Program + " reads it, and only another task writes it (tasks start together, so the read can come first)"
		case !r.Writes:
			part = r.Program + " reads it, and no program writes it"
		default:
			part = r.Program + " reads it before writing it (" + readCause(r) + ")"
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, "; ")
}

// readCause is why a program's read of a tag comes before its own write.
func readCause(r runtime.EarlyRead) string {
	switch r.Cause {
	case ir.CauseSelfAssign:
		if r.Lang == "ld" {
			return "a seal-in or set/reset coil reads its own coil"
		}
		return "the assignment that writes it reads it first"
	case ir.CauseCompound:
		return "setting a member, element or bit of it reads the whole tag first"
	case ir.CauseSomePaths:
		return "it is written only on some paths before this read"
	}
	return "the read comes before the first write"
}

// initHint is " (init: <the zero of the tag's type>)" for a diagnostic
// that asks for an init:, "" when the type has no one-word zero.
func initHint(d runtime.TagDef, rt *runtime.Runtime) string {
	var t *ir.Type
	for name, gt := range rt.Globals() {
		if ir.NameKey(name) == ir.NameKey(d.Name) {
			t = gt
			break
		}
	}
	if t == nil || t.Enum != nil {
		return ""
	}
	zero := map[ir.TypeKind]string{
		ir.TypeBool: "false", ir.TypeInt: "0", ir.TypeReal: "0.0",
		ir.TypeTime: "T#0s", ir.TypeString: "''",
	}[t.Kind]
	if zero == "" {
		return ""
	}
	return " (init: " + zero + ")"
}

func roleName(r runtime.TagRole) string {
	switch r {
	case runtime.RoleInput:
		return "input"
	case runtime.RoleOutput:
		return "output"
	case runtime.RoleSetpoint:
		return "setpoint"
	case runtime.RoleState:
		return "state"
	}
	return "tag"
}

// manifestDir finds the single directory to cross-check: the first checked
// path that is a directory holding the manifest. Checking a bare file, or a
// tree with no manifest, skips this pass entirely.
func manifestDir(paths []string, manifestName string) (string, bool) {
	name := manifestName
	if name == "" {
		name = project.ManifestName
	}
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil || !info.IsDir() {
			continue
		}
		if st, err := os.Stat(filepath.Join(p, filepath.FromSlash(name))); err == nil && !st.IsDir() {
			return p, true
		}
	}
	return "", false
}

// manifestsInScope is the directories whose manifest a complete check has
// cross-checked: manifestDirs, and the directory of every other manifest the
// walk saw. With -m those include manifests manifestDirs leaves out: a
// nested project's, under either name.
func manifestsInScope(manifestDirs, walked []string, manifestName string) []string {
	named := map[string]bool{}
	for _, dir := range manifestDirs {
		named[filepath.Join(dir, filepath.FromSlash(manifestLabel(manifestName)))] = true
	}
	out := slices.Clone(manifestDirs)
	for _, file := range walked {
		if !named[filepath.Clean(file)] {
			out = appendDeviceDir(out, filepath.Dir(file))
		}
	}
	return out
}

func manifestLabel(manifestName string) string {
	if manifestName == "" {
		return project.ManifestName
	}
	return manifestName
}

func sortedNames[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// tagNames lists the tags' names.
func tagNames(tags []runtime.TagDef) []string {
	out := make([]string, 0, len(tags))
	for _, d := range tags {
		out = append(out, d.Name)
	}
	return out
}

// libErr is a compile error positioned in a library, by the library's
// own path and line.
type libErr struct {
	path      string
	line, col int
	msg       string
}

// checkResult is one file's compile verdict.
type checkResult struct {
	failed bool
	msg    string
	pos    st.Pos // in the checked file
	// inLib: the error lies in a library the file composes, at lib.
	inLib bool
	lib   libErr
	prog  *st.Program // the file's own parse, when it compiled
	// preludeLines is how many lines of composed the library prelude
	// takes; segs locate each library in it.
	preludeLines int
	segs         []stproject.Segment
	// composed is the library prelude and the file parsed together (prog
	// when there is no prelude).
	composed *st.Program
	// warns are what the file's lowering accepted but flagged (an integer
	// where a TIME is expected), positioned in the checked file.
	warns []st.LowerWarning
	// more are the lowering errors after the first, in source order, each
	// placed like res itself; notShown counts those past st.MaxLowerErrors.
	more     []checkResult
	notShown int
}

// compileFile runs the same parse+lower pipeline as the LSP: the prelude
// (the project's libraries, segs locating each) joins ahead of src, and
// the project's tags are in scope as the runtime puts them there
// (runtime.ResolveTagScope). Positions in src are reported in src's
// coordinates; an error inside the prelude is attributed to its library.
//
// peers are the project's programs (project.PeersFor): a reference to
// another task's variable is then explained, as runtime.New explains it.
func compileFile(src, prelude string, segs []stproject.Segment, tags []runtime.TagDef, peers ...st.PeerProgram) checkResult {
	prog, err := st.Parse(src)
	if err != nil {
		// Anchor on the parser-reported position (shared with the LSP via
		// st.ParseErrorPos) instead of always 1:1.
		pos := st.Pos{Line: 1, Col: 1}
		if p, ok := st.ParseErrorPos(err); ok {
			pos = p
		}
		return checkResult{failed: true, msg: err.Error(), pos: pos}
	}
	lowerProg, preludeLines := prog, 0
	if prelude != "" {
		if combined, cerr := st.Parse(prelude + src); cerr == nil {
			lowerProg, preludeLines = combined, strings.Count(prelude, "\n")
		}
	}
	var opts st.LowerOpts
	if len(tags) > 0 {
		types, _ := st.Types(lowerProg)
		scope, _ := runtime.ResolveTagScope(tags, types)
		opts = scope.LowerOpts()
	}
	opts.Peers = peers
	var warns []st.LowerWarning
	opts.Warn = func(w st.LowerWarning) {
		// A warning inside the library prelude belongs to the library's
		// own check, where it is reported in the library's coordinates.
		if w.Pos.Line > preludeLines {
			w.Pos.Line -= preludeLines
			warns = append(warns, w)
		}
	}
	if _, err := st.LowerWithOpts(lowerProg, opts); err != nil {
		// Every error lowering found, in source order (#1843): the first
		// leads the result, the rest follow in more.
		les, notShown := st.AllLowerErrors(err)
		if len(les) == 0 {
			les = []*st.LowerError{{Err: err}}
		}
		var first checkResult
		for i, le := range les {
			pos, msg := st.Pos{Line: 1, Col: 1}, le.Err.Error()
			if le.Pos.Line > 0 {
				// Print the unwrapped message: the position prefix that
				// LowerError.Error() adds is already in the path:line:col.
				pos = le.Pos
			} else if len(les) == 1 {
				msg = err.Error()
			}
			r := lowerFailure(pos, msg, preludeLines, segs)
			if i == 0 {
				first = r
				continue
			}
			first.more = append(first.more, r)
		}
		first.notShown = notShown
		return first
	}
	return checkResult{prog: prog, composed: lowerProg, warns: warns, preludeLines: preludeLines, segs: segs}
}

// lowerFailure places one lowering error: in the checked file, or in the
// library the composed source took it from.
func lowerFailure(pos st.Pos, msg string, preludeLines int, segs []stproject.Segment) checkResult {
	switch {
	case pos.Line > preludeLines:
		pos.Line -= preludeLines
	case preludeLines > 0:
		if sg, line, ok := stproject.Locate(segs, pos.Line); ok {
			col := pos.Col
			if sg.Transpiled {
				line, col = 1, 1
			}
			return checkResult{failed: true, inLib: true, msg: msg,
				lib: libErr{path: sg.Path, line: line, col: col, msg: msg}}
		}
		pos, msg = st.Pos{Line: 1, Col: 1}, "in project library files: "+msg
	}
	return checkResult{failed: true, msg: msg, pos: pos}
}

// inLibDir reports whether f lies under the lib/ directory of a manifest
// project.
func inLibDir(f string) bool {
	abs, err := filepath.Abs(f)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(stproject.ProjectRoot(abs), abs)
	return err == nil && stproject.InLibDir(filepath.ToSlash(rel))
}

// caseMismatch is a declared tag whose driver binding is spelled differently.
type caseMismatch struct {
	tag, binding string
	never        string // what the tag would never do: receive values / reach the device
}

// caseOnlyBindings finds the declared inputs and outputs that no driver
// binding names exactly but one names in another case. A tag the driver names exactly is
// fine even if another binding differs only in case from it.
func caseOnlyBindings(tags []runtime.TagDef, d nio.Driver) []caseMismatch {
	type namer interface {
		InputNames() []string
		OutputNames() []string
	}
	n, ok := d.(namer)
	if !ok {
		return nil
	}
	exact := map[string]bool{}
	byKey := map[string]string{} // NameKey → a binding's spelling
	for _, name := range append(n.InputNames(), n.OutputNames()...) {
		exact[name] = true
		if _, seen := byKey[ir.NameKey(name)]; !seen {
			byKey[ir.NameKey(name)] = name
		}
	}
	var out []caseMismatch
	for _, t := range tags {
		// Only inputs and outputs meet the driver; a state or setpoint tag
		// beside an undeclared binding of the same name is not wired to it.
		if t.Role != runtime.RoleInput && t.Role != runtime.RoleOutput {
			continue
		}
		if exact[t.Name] {
			continue
		}
		b, ok := byKey[ir.NameKey(t.Name)]
		if !ok {
			continue
		}
		never := "receive the driver's values"
		if t.Role == runtime.RoleOutput {
			never = "reach the device"
		}
		out = append(out, caseMismatch{tag: t.Name, binding: b, never: never})
	}
	return out
}

// shortestMeasuredLease is the shortest pair lease measured on ARM-class
// controllers under normal scan load with no lapse (#710's soak): naut
// check warns below it.
const shortestMeasuredLease = time.Second

// leaseWarnings: a pair's explicit lease under shortestMeasuredLease.
func leaseWarnings(proj *project.Project) []string {
	r := proj.Redundancy
	if !r.Pair() || r.Lease == "" {
		return nil
	}
	lease := r.LeaseTime()
	if lease >= shortestMeasuredLease || mutNaut("lease_check_unwarned") {
		return nil
	}
	dn, ms := r.FenceParts()
	return []string{fmt.Sprintf("redundancy.lease %s is under %s, the shortest lease measured on ARM controllers: a leader stalled over about %s (a busy host, a slow disk) stops writing its outputs and loses its lease, and a link outage to the peer and the witness of about %s costs the lease and the plant a takeover. Use it only where the hosts and the links have been measured at it; the witness takes the same --lease", lease, shortestMeasuredLease, stallTolerance(lease, dn+ms).Round(time.Millisecond), (lease / 2).Round(time.Millisecond))}
}

// stallTolerance is the shortest stall of a leader that closes its write
// gate (its lease follows): a lease runs lease×(1-ρ) from the send of the
// round that renewed it, the gate closes the fence margin before its end,
// and a renewal goes every quarter lease, so a stall that starts just
// before a renewal was due has the rest. One that starts just after has a
// quarter lease more. A link outage costs less: a lost renewal is retried
// only at the next quarter lease, so about half a lease can cost it.
func stallTolerance(lease, fence time.Duration) time.Duration {
	return time.Duration(float64(lease)*(1-node.DefaultRho)) - fence - lease/4
}

// sendBudgetWarnings names, on a redundant pair, each source that takes
// writes whose manifest SETS a request timeout longer than the pair's send
// budget (a default is nothing the operator chose; every write on a pair
// is cut at its send deadline whatever the timeout)
// (design §3.4): on a healthy leader, a write such a device answers that
// slowly is abandoned at its deadline and its connection reset (a Modbus
// write is then sent again; an SNMP or Redfish command is reported
// failed).
func sendBudgetWarnings(proj *project.Project) []string {
	if !proj.Redundancy.Pair() {
		return nil
	}
	budget, lease := proj.Redundancy.SendBudget(), proj.Redundancy.LeaseTime()
	var out []string
	var walk func(prefix string, d nio.Driver)
	walk = func(prefix string, d nio.Driver) {
		switch drv := d.(type) {
		case *nio.Multi:
			for _, c := range drv.Children() {
				walk(prefix+c.Name+": ", c.Driver)
			}
		case interface {
			WriteTimeouts() map[string]time.Duration
		}:
			if nb, ok := d.(interface {
				NeighbourTimeouts() map[string]time.Duration
			}); ok {
				neighbours := nb.NeighbourTimeouts()
				ids := make([]string, 0, len(neighbours))
				for id := range neighbours {
					ids = append(ids, id)
				}
				sort.Strings(ids)
				for _, id := range ids {
					if t := neighbours[id]; t > budget {
						out = append(out, fmt.Sprintf("%ssource %s: it shares one connection with a source whose request timeout is %s, longer than this pair's send budget (as little as %s at the %s lease): a write of this source can wait that long behind the neighbour's unanswered request, so it is cut at its send deadline and dropped or sent again. Lower the neighbour's timeout below the budget, or lengthen redundancy.lease", prefix, id, t, budget.Round(time.Millisecond), lease))
					}
				}
			}
			wt := drv.WriteTimeouts()
			ids := make([]string, 0, len(wt))
			for id := range wt {
				ids = append(ids, id)
			}
			sort.Strings(ids)
			for _, id := range ids {
				if t := wt[id]; t > budget {
					out = append(out, fmt.Sprintf("%ssource %s: the request timeout it sets (%s) is longer than this pair's send budget (as little as %s at the %s lease): every write is cut at that budget, so on a healthy leader a write the device answers slower is abandoned at its deadline and its connection reset (a Modbus or EtherNet/IP write is sent again; an SNMP or Redfish command is reported outcome unknown). Lower the source's timeout below the budget if the device answers in time, or lengthen redundancy.lease", prefix, id, t, budget.Round(time.Millisecond), lease))
				}
			}
		}
	}
	walk("", proj.Runtime.Driver)
	return out
}

// sharedHostWarnings names a Modbus host:port two drivers: entries both
// use. Sources of one driver share one connection to a host; two drivers
// do not (each dials its own), so a device that allows one connection is
// refused the second (#1531).
func sharedHostWarnings(d nio.Driver) []string {
	byHost := map[string][]string{} // host:port -> "driver: source"
	var walk func(prefix string, d nio.Driver)
	walk = func(prefix string, d nio.Driver) {
		switch drv := d.(type) {
		case *nio.Multi:
			for _, c := range drv.Children() {
				walk(c.Name, c.Driver)
			}
		case interface{ LinkHosts() map[string][]string }:
			for host, ids := range drv.LinkHosts() {
				for _, id := range ids {
					byHost[host] = append(byHost[host], prefix+": "+id)
				}
			}
		}
	}
	walk("", d)
	hosts := make([]string, 0, len(byHost))
	for h := range byHost {
		hosts = append(hosts, h)
	}
	sort.Strings(hosts)
	var out []string
	for _, h := range hosts {
		drivers := map[string]bool{}
		for _, who := range byHost[h] {
			drivers[strings.SplitN(who, ": ", 2)[0]] = true
		}
		if len(drivers) < 2 {
			continue
		}
		sort.Strings(byHost[h])
		out = append(out, fmt.Sprintf("modbus host %s is used by %d drivers (%s): sources of one driver share one connection to a host, drivers do not, so a device that allows one connection refuses the second; put every source of that host in one drivers: entry", h, len(drivers), strings.Join(byHost[h], ", ")))
	}
	return out
}

// driverWarnings collects Warnings() from a driver, recursing into a
// multi-driver set so each child's findings carry its name.
func driverWarnings(d nio.Driver) []string {
	switch drv := d.(type) {
	case nil:
		return nil
	case *nio.Multi:
		var out []string
		for _, c := range drv.Children() {
			for _, w := range driverWarnings(c.Driver) {
				out = append(out, c.Name+": "+w)
			}
		}
		return out
	case interface{ Warnings() []string }:
		return drv.Warnings()
	}
	return nil
}

// checkPlant compiles a set's plant: its simulators and process model over
// the devices' tags.
func checkPlant(set *virtdev.Set) error {
	plant, err := virtdev.NewPlant(set)
	if err != nil {
		return err
	}
	_, err = runtime.New(plant.Options())
	return err
}

// appendDeviceDir adds dir, once, to the directories whose virtual devices
// check compiles: one with a virtual-devices.yaml, or a nautilus.yaml (its
// devices: rows are virtual devices too; one without any has none).
func appendDeviceDir(dirs []string, dir string) []string {
	for _, d := range dirs {
		if d == dir {
			return dirs
		}
	}
	return append(dirs, dir)
}

// plantManifest is the manifest whose devices: dir's virtual devices come
// from: -m's for the project it names, nautilus.yaml for any other.
func plantManifest(dir string, paths []string, manifest string) string {
	if manifest == "" {
		return ""
	}
	if mdir, ok := manifestDir(paths, manifest); ok && filepath.Clean(mdir) == filepath.Clean(dir) {
		return manifest
	}
	return ""
}

// streamWarnings sizes a pair's state stream image (#710 S1b) from the
// project's frames and retained tags at their initial values (strings
// empty, so a project that fills long STRINGs streams more): a warning
// when it is over runtime.MaxImageBytes (the leader would send none), or
// when ten a second would be over redundancy.stream-budget (the leader
// sends them less often, so a takeover's values are older).
func streamWarnings(proj *project.Project) []string {
	if !proj.Redundancy.Pair() {
		return nil
	}
	// A runtime of its own with a store that keeps nothing: the image's
	// retain section is what a controller with a retain: section saves.
	opts := proj.Runtime
	if proj.Retain != nil {
		opts.Retain = sizingStore{}
	}
	rt, err := runtime.New(opts)
	if err != nil {
		return nil // the check reports the compile error itself
	}
	img, err := rt.ImageNow()
	if err != nil {
		return []string{fmt.Sprintf("redundancy: the state stream's image could not be sized: %v", err)}
	}
	var tb *runtime.ImageTooBigError
	b, err := runtime.EncodeImage(nil, img)
	switch {
	case errors.As(err, &tb):
		return []string{fmt.Sprintf("redundancy: the state stream's image is about %d bytes (%s), over the %d-byte limit: the leader would send none, and a takeover would load the standby's own older retained values. Make the retained and program state smaller (fewer or shorter arrays and STRINGs)", tb.Bytes, tb.What, runtime.MaxImageBytes)}
	case err != nil:
		return []string{fmt.Sprintf("redundancy: the state stream's image could not be sized: %v", err)}
	}
	budget := proj.Redundancy.StreamBudgetBytes()
	if int64(len(b))*10 > budget {
		every := time.Duration(int64(len(b)) * int64(time.Second) / budget)
		return []string{fmt.Sprintf("redundancy: the state stream's image is about %d bytes, so ten a second (%d B/s) is over redundancy.stream-budget (%d B/s): the leader sends one every %s instead of every 100 ms, and a setpoint written in that time before a crash is lost. Raise stream-budget if the link carries it, or make the state smaller", len(b), int64(len(b))*10, budget, every.Round(time.Millisecond))}
	}
	return nil
}

// sizingStore is a retain store that holds nothing (streamWarnings).
type sizingStore struct{}

func (sizingStore) Load() (retain.State, error) { return retain.State{}, nil }
func (sizingStore) Save(retain.State) error     { return nil }
func (sizingStore) Kind() string                { return "none" }

// retainedMemoryWarning names the instances whose retained memory members
// nothing keeps, because the project has no retain: section; "" when it
// has one or there are none.
func retainedMemoryWarning(set *wirebind.Set, hasRetain bool) string {
	if hasRetain {
		return ""
	}
	var parts []string
	for _, in := range set.InstancesList() {
		if r := in.Retained(); len(r) > 0 {
			parts = append(parts, in.Name+" ("+strings.Join(r, ", ")+")")
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "instances " + strings.Join(parts, "; ") + ": these members are retained memory (a member the wiring leaves out is too), " +
		"but the project has no retain: section, so nothing keeps them and each starts from its initial value on every restart; " +
		"add `retain: {}` to keep them (it keeps the setpoints too), or mark a member `memory: initial`"
}

// logixQuietErrors says why each Logix ID check: disable: names is not
// switched off: an error of the target (no setting switches one off) or
// no rule of it.
func logixQuietErrors(quiet map[string]bool) []string {
	ids := make([]string, 0, len(quiet))
	for id := range quiet {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var out []string
	for _, id := range ids {
		switch warning, known := writer.IsWarningRule(id); {
		case !known:
			out = append(out, fmt.Sprintf("check.disable: %s is not a Logix target rule; the warnings it can switch off are %s", id, strings.Join(writer.WarningRules(), ", ")))
		case !warning:
			out = append(out, fmt.Sprintf("check.disable: %s is an error of the Logix target, and no setting switches an error off: the writer cannot write what it reports, so change the construct", id))
		}
	}
	return out
}

// logixRestartWarnings names, per memory-only instance, the members
// nautilus starts from their initial value on every restart (memory:
// initial; every memory member when there is no retain: section): a
// Logix controller keeps every tag's value across a power cycle, so on
// that target they keep theirs. A wired instance is refused, not warned.
func logixRestartWarnings(set *wirebind.Set, hasRetain bool) []string {
	if set == nil {
		return nil
	}
	var out []string
	for _, in := range set.InstancesList() {
		if in.Wired() {
			continue
		}
		var restart []string
		if !hasRetain {
			restart = append(restart, in.Implicit...)
		}
		for _, m := range in.Members {
			if m.Kind == wiring.Memory && (!hasRetain || m.MemoryMode == wiring.Initial) {
				restart = append(restart, m.Path)
			}
		}
		if len(restart) == 0 {
			continue
		}
		sort.Strings(restart)
		what, keep := restart[0]+" from its initial value", "it keeps the value it had"
		if len(restart) > 1 {
			what, keep = strings.Join(restart, ", ")+" from their initial values", "they keep the values they had"
		}
		why := "memory: initial"
		if !hasRetain {
			why = "the project has no retain: section"
		}
		out = append(out, fmt.Sprintf("instance %s: Logix keeps every tag's value across a power cycle; nautilus restarts %s (%s), so on this target %s", in.Name, what, why, keep))
	}
	return out
}

// implicitMemoryInfo lists the members each instance with a source leaves
// out of its wiring: they are retained memory. "" when there are none.
func implicitMemoryInfo(set *wirebind.Set) string {
	var parts []string
	for _, in := range set.InstancesList() {
		if len(in.Implicit) > 0 && len(in.Conns) > 0 {
			parts = append(parts, in.Name+" ("+strings.Join(in.Implicit, ", ")+")")
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "instances " + strings.Join(parts, "; ") + ": the wiring does not name these members, so they are retained memory; " +
		"if one is the device's, give it an entry"
}

// devicesOnTargetMessage is the refusal for devices: rows on a target whose
// writer does not realise them.
func devicesOnTargetMessage(target string) string {
	return "devices: rows run on the nautilus runtime (its drivers poll the device and its adapter computes the struct, derived members included); the " +
		target + " writer does not carry them, so the device's tag would never be filled on the controller. " +
		"Not supported on this target yet: remove the devices: rows, or run the project on nautilus"
}

// libWriteErr places a refused write inside the library prelude at its
// library's own line. ok is false when no library claims the line: le.msg
// is then the error to say on the program instead, never dropped.
func libWriteErr(w st.InstanceWrite, res checkResult, mapLine func(int) int) (le libErr, ok bool) {
	msg := "error: " + w.Message(blockLocation(w, res, mapLine))
	sg, line, ok := stproject.Locate(res.segs, w.Pos.Line)
	if !ok {
		return libErr{msg: "error: in project library files: " + w.Message(blockLocation(w, res, mapLine))}, false
	}
	col := w.Pos.Col
	if sg.Transpiled {
		line, col = 1, 1
	}
	return libErr{path: sg.Path, line: line, col: col, msg: msg}, true
}

// blockLocation says where the block assignment behind a refused write is:
// a line of the checked file, or a library's path and line.
func blockLocation(w st.InstanceWrite, res checkResult, mapLine func(int) int) string {
	if w.BlockPos.Line == 0 {
		return ""
	}
	if w.BlockPos.Line > res.preludeLines {
		return fmt.Sprintf("line %d", mapLine(w.BlockPos.Line-res.preludeLines))
	}
	if sg, line, ok := stproject.Locate(res.segs, w.BlockPos.Line); ok {
		if sg.Transpiled {
			return sg.Path
		}
		return fmt.Sprintf("%s:%d", sg.Path, line)
	}
	return ""
}

// wiredConnections says whether any instance reads or writes a device or
// has a wiring alarm: what an alarms: section would raise.
func wiredConnections(set *wirebind.Set) bool {
	for _, in := range set.InstancesList() {
		if in.FromRow() {
			continue // a devices: row has its own line
		}
		if len(in.Conns) > 0 || len(in.Alarms) > 0 {
			return true
		}
	}
	return false
}

// expiredSkipWarnings lists, as "file:line: warning: ..." lines, the tests
// whose `skip-until:` day has passed in a project's suites. A suite that
// does not load is left to `naut test`, which names the problem.
func expiredSkipWarnings(dir string, today time.Time) []string {
	fsys := project.DirFS(dir)
	paths, err := acceptance.DiscoverSuites(fsys)
	if err != nil {
		return nil
	}
	var out []string
	for _, p := range paths {
		s, err := acceptance.LoadSuite(fsys, p)
		if err != nil {
			continue
		}
		for _, e := range acceptance.ExpiredSkips(s, today) {
			out = append(out, fmt.Sprintf("%s:%d: warning: the skip on test %q expired on %s (%q), so it runs again: fix the test and remove skip:, or set a later skip-until:",
				e.Suite, e.Line, e.Test, e.Until, e.Reason))
		}
	}
	return out
}

// undeliveredAliasInputs names the declared input tags with an alias: and
// no init:, that a program reads, which the project's driver does not name
// among its inputs. A driver that does not declare its inputs is trusted
// (it may deliver any); the memory loopback, and a driver whose inputs
// miss the tag, are not.
func undeliveredAliasInputs(tags []runtime.TagDef, aliases map[string]string, d nio.Driver, read map[string]bool) []string {
	delivered := map[string]bool{}
	if n, ok := d.(interface{ InputNames() []string }); ok {
		for _, name := range n.InputNames() {
			delivered[ir.NameKey(name)] = true
		}
	} else if _, mem := d.(*nio.Memory); !mem && d != nil {
		return nil
	}
	// A memory entry beside other drivers delivers no input, as alone.
	_, memIn, _ := project.MemoryOwned(d)
	for _, name := range memIn {
		delete(delivered, ir.NameKey(name))
	}
	readKey := map[string]bool{}
	for name, r := range read {
		if r {
			readKey[ir.NameKey(name)] = true
		}
	}
	var out []string
	for _, t := range tags {
		if t.Role != runtime.RoleInput || t.Init != nil || aliases[t.Name] == "" {
			continue
		}
		if readKey[ir.NameKey(t.Name)] && !delivered[ir.NameKey(t.Name)] {
			out = append(out, t.Name)
		}
	}
	return out
}

// logixDownloadPinWarnings is what a project that allows downloads
// confirmed by flags leaves unpinned (#1795): without target.logix.agent
// the logixd is whichever --agent or NAUTILUS_LOGIXD_URL names, and
// without target.logix.serial any controller with the right name at the
// path takes the download. One warning per missing key.
func logixDownloadPinWarnings(t *project.LogixTarget) []struct{ rule, msg string } {
	var out []struct{ rule, msg string }
	add := func(rule, msg string) {
		out = append(out, struct{ rule, msg string }{rule, msg})
	}
	if strings.TrimSpace(t.Agent) == "" {
		add(writer.DownloadsNoAgentRule, "target.logix.downloads is allowed but target.logix.agent is not set, so a download confirmed by flags goes to whichever logixd --agent or NAUTILUS_LOGIXD_URL names: set target.logix.agent to the logixd's URL")
	}
	if strings.TrimSpace(t.Serial) == "" {
		add(writer.DownloadsNoSerialRule, "target.logix.downloads is allowed but target.logix.serial is not set, so any controller with the right name at that path takes the download: set target.logix.serial to the controller's serial number")
	}
	return out
}

// noteNestedScreen records the screen of a project the check found below the
// one it was given: it is not rendered (naut check checks the project in the
// directory it is given), so a caller that cares about screens is told.
func noteNestedScreen(dir, manifestName string) {
	proj, err := project.Load(project.DirFS(dir), manifestLabel(manifestName))
	if err == nil && proj.Server.HMI == nil && hmiSource(proj) == "" {
		return // no screen
	}
	chk.skip(filepath.ToSlash(dir), "nested-project")
}

// checkDocsIntro warns, with the line, of each part of a docs: introduction
// the HTML document cannot render (tables, images, raw HTML, links that are
// not http, https or mailto). Each file is read once however many documents
// use it. It returns how many warnings it gave.
func checkDocsIntro(loc manifestLoc, dir string, proj *project.Project) int {
	if proj.Docs == nil {
		return 0
	}
	fsys := project.DirFS(dir)
	seen := map[string]bool{}
	n := 0
	for _, kind := range []string{"io", "spec", "fat"} {
		d, err := proj.Docs.Meta(fsys, kind)
		if err != nil || d.IntroFile == "" || seen[d.IntroFile] {
			continue
		}
		seen[d.IntroFile] = true
		for _, is := range docs.IntroIssues(d.Intro) {
			w := Diag{File: filepath.Join(dir, filepath.FromSlash(d.IntroFile)), Line: is.Line, Col: 1, Sev: sevWarning, ID: "docs/intro-not-rendered", ShowID: true, Msg: is.Msg}
			if proj.DocsIntroDisabled {
				off(w, "")
				continue
			}
			n++
			emit(w)
		}
	}
	return n
}

// fileDisables is checkDisables for the manifest that governs file, which may
// sit folders above it.
func fileDisables(file, manifestName, id string) bool {
	root, name, ok := project.GoverningManifest(file, manifestName)
	return ok && checkDisables(root, name, id)
}

// checkDisables reports whether the manifest in dir lists id under check:
// disable:.
func checkDisables(dir, manifestName, id string) bool {
	raw, err := project.ReadManifest(project.DirFS(dir), manifestName)
	if err != nil || raw.Check == nil {
		return false
	}
	for _, d := range raw.Check.Disable {
		if strings.EqualFold(strings.TrimSpace(d), id) {
			return true
		}
	}
	return false
}
