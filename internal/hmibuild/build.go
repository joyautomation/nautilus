// Package hmibuild builds an operator screen with no Node and no npm: a
// SvelteKit-style app (src/routes, src/lib, static/, app.html) or, for a
// project with mimics and no app, a default one with a page per mimic.
// esbuild's Go API bundles, Svelte's own compiler runs in goja
// (compiler.go), and a small router follows SvelteKit's file conventions
// on the client (router.go). Go is the only backend: an app is a
// client-only SPA that talks to the controller's tag API, which is how
// every example HMI already ran (ssr = false, adapter-static).
//
// Imports resolve against a closed set of packages naut carries
// (packs.go): Svelte, the HMI kit, the 3D kit, three and Threlte. A
// project's own node_modules is never read.
package hmibuild

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing/fstest"
	"time"

	"github.com/evanw/esbuild/pkg/api"

	"github.com/joyautomation/nautilus/internal/mimicdoc"
)

// Packages is the closed set an HMI may import (and their own subpaths).
var Packages = []string{
	"svelte",
	"@joyautomation/nautilus-hmi",
	"@joyautomation/nautilus-hmi-3d",
	"three",
	"@threlte/core",
	"@threlte/extras",
}

// Options says what to build.
type Options struct {
	// Project is the project root (absolute). The default app finds the
	// project's *.mimic.json and their components under it.
	Project string
	// App is a SvelteKit-style app's directory (absolute), the one with
	// src/routes in it. "" builds the default app from the mimics.
	App string
	// Title names the default app (the project's name).
	Title string
	// Assets are asset descriptors (the kit's AssetDescriptor, as JSON) for
	// the default app's asset pages, beside those its mimics' equipment make:
	// a device row's, from the caller.
	Assets []json.RawMessage
	// Areas are the plant model's areas ({id, label, assets: [ids]}) for the
	// default app's area pages; one with a mimic named for it links to it.
	Areas []json.RawMessage
	// Style is the project's style values and what the kit needs to read
	// them (hmi/src/lib/style.ts StyleData), nil for none: the built app
	// hands it to the kit before it mounts.
	Style json.RawMessage
	// Minify the output (on for serving; off reads better when debugging).
	Minify bool
	// PWA names and themes the installed app (#722). nil still builds an
	// installable HMI, named by Title; an app with its own
	// static/manifest.webmanifest or static/sw.js keeps its own.
	PWA *PWA
	// NoPWA builds the HMI without the manifest and worker: for a build
	// that is not served from the root of its own origin (the browser
	// playground).
	NoPWA bool
	// Checkout adds the I/O checkout page, its screen entry and the standing
	// force banner to the default app (#719): the project has a checkout:
	// section. Off, nothing of it is built.
	Checkout bool
	// OptionSweep adds OptionsRoute, the page naut check --render tries the
	// style options of the project's components on. A served screen has none.
	OptionSweep bool
	// Confined refuses every file outside Project, which must be set: an
	// import, a glob, a url() or a static file that leads out of it, by its
	// path or over a link, fails the build by name, and so does one in a .git
	// (confined.go).
	Confined bool
	// LeaveOut has a Confined build put a module of naut's own, which only
	// throws, in the place of each one that it does not judge (NotJudged),
	// where it otherwise fails: the pages that need one are left out
	// (Result.LeftOut) and the others run. The text is the start of what is
	// thrown, before the reason. "" fails the build. So does any other mistake,
	// and a build with no page left.
	LeaveOut string
	// OwnFiles refuses the same files, and otherwise builds all that a build
	// without it does: an import() of a pattern, a directory whose
	// package.json names its file. The bundler may still open a package.json
	// above the project to find its way; nothing of one is shown. Project
	// must be set. Confined implies it.
	OwnFiles bool
	// Shared are directories (absolute) outside the project whose files an
	// OwnFiles build may use too. A Confined build has none.
	Shared []string
	// Packs says where naut's own packages are unpacked when the user's cache
	// directory cannot have them. It is asked only then. Nil is the system's
	// temporary directory for a user without a cache directory, and an error
	// for one whose cache directory cannot be written. The first build of the
	// process decides.
	Packs func() (string, error)
}

// Result is a built app: its files, by slash path from the app's root.
type Result struct {
	Files map[string][]byte
	Pages []string // route ids, "/" first
	// Sources is the project's file behind a page, by route id (@allow is
	// read from it). A page naut writes itself has none.
	Sources  map[string]string
	Warnings []string // "file:line:col: message (code)"
	Took     time.Duration
	Compiled int // Svelte files compiled
	// Notes are things the build set aside that the person did not cause
	// (see EmptyPackageJSONNote): information, not warnings.
	Notes []string
	// LeftOut are the pages that need a module this build does not judge, and
	// NotJudged what it says of each such module (Options.LeaveOut).
	LeftOut   []LeftOut
	NotJudged []string
}

// FS serves the built files (an fs.FS for server.Options.HMI).
func (r *Result) FS() fs.FS { return mapFS(r.Files) }

// Error is a build that failed: every message, each "file:line:col: text".
type Error struct {
	Messages []string
	kinds    map[int]Kind   // by the message's index; none is Wrong
	reasons  map[int]string // by the message's index; see Reason
}

// Kind is what message i is about.
func (e *Error) Kind(i int) Kind { return e.kinds[i] }

// Reason is message i without what the project's file says there, where the
// build has it so ("file:line:col: the rule", for NotJudged), else message i.
func (e *Error) Reason(i int) string {
	if r := e.reasons[i]; r != "" {
		return r
	}
	return e.Messages[i]
}

func (e *Error) Error() string {
	if len(e.Messages) == 1 {
		return e.Messages[0]
	}
	return fmt.Sprintf("%s (and %d more)", e.Messages[0], len(e.Messages)-1)
}

// IsApp says whether dir is a SvelteKit-style app naut can build: it has
// src/routes.
func IsApp(dir string) bool {
	st, err := os.Stat(filepath.Join(dir, "src", "routes"))
	return err == nil && st.IsDir()
}

// Build builds the app. A failed build returns *Error.
func Build(o Options) (*Result, error) {
	if o.App != "" && linkedOut(o.App, func(p string) bool { return o.inside(p, "") }) {
		return nil, outsideError((&builder{opts: o}).rel(o.App))
	}
	// Judged in the project itself.
	if o.PWA != nil && o.PWA.IconFile != "" && linkedOut(filepath.Join(o.Project, filepath.FromSlash(o.PWA.IconFile)), func(p string) bool { return o.inside(p, "") }) {
		return nil, outsideError(o.PWA.IconFile)
	}
	if o.ownFiles() {
		if o.Title == "" { // the default is the directory's name, as it was given
			o.Title = filepath.Base(o.Project)
			if o.App != "" {
				o.Title = filepath.Base(o.App)
			}
		}
		// by its real path, as every file of it is found
		for _, p := range []*string{&o.Project, &o.App} {
			if real, err := filepath.EvalSymlinks(*p); err == nil && *p != "" {
				*p = real
			}
		}
	}
	if o.Confined {
		return build(o) // a package.json of the project counts for nothing
	}
	return withProjectPackageJSON(o, build)
}

func build(o Options) (*Result, error) {
	t0 := time.Now()
	root, err := packRoot(o.Packs)
	if err != nil {
		return nil, err
	}
	comp, err := sharedCompiler(root)
	if err != nil {
		return nil, err
	}
	b := &builder{opts: o, packs: root, comp: comp}
	var app *appSource
	if o.App != "" {
		app, err = scanApp(o.App, b.inside)
		if err == nil {
			// the components page under the app's root layout, if it has one
			proj := o.Project
			if proj == "" {
				proj = o.App
			}
			var root []int
			for i, l := range app.layouts {
				if l.Dir == "" {
					root = []int{i}
				}
			}
			app.addComponentsPage(proj, root, b.inside)
			if o.OptionSweep {
				app.addOptionSweep(proj, b.inside)
			}
		}
	} else {
		app, err = defaultApp(o.Project, o.Title, o.Assets, o.Areas, o.Checkout, b.inside)
		if err == nil && o.OptionSweep {
			app.addOptionSweep(o.Project, b.inside)
		}
	}
	if err != nil {
		return nil, err
	}
	b.app = app
	app.styleData = o.Style
	// the pages were generated above, with no style
	app.virtual["nx:entry"] = vmod{app.entry(), plain}
	sidecarsIn := o.Project
	if sidecarsIn == "" {
		sidecarsIn = app.dir
	}
	if b.sidecars, err = sidecarPorts(sidecarsIn, b.inside); err != nil {
		return nil, err
	}
	res, err := b.bundle()
	if err != nil {
		return nil, err
	}
	res.Took = time.Since(t0)
	return res, nil
}

var (
	compOnce sync.Once
	compVal  *compiler
	compErr  error
)

func sharedCompiler(root string) (*compiler, error) {
	compOnce.Do(func() {
		var script []byte
		if script, compErr = os.ReadFile(filepath.Join(root, "svelte-compiler.js")); compErr == nil {
			compVal, compErr = newCompiler(string(script))
		}
	})
	return compVal, compErr
}

type builder struct {
	opts  Options
	packs string // the extracted pack: node_modules/ and svelte-compiler.js
	comp  *compiler
	app   *appSource
	// the ports each project component's {Name}.component.json declares
	// (sidecar.go), written onto a mimic's equipment as it loads
	sidecars map[string]json.RawMessage
	// what this build puts a module of its own for, by where it is asked for,
	// and that module's text; nil in the first try (leaveout.go)
	left      map[leaveAt]int
	leftTexts []string

	mu       sync.Mutex
	done     map[string]string // by file, what svelte made of it: a second try compiles nothing again
	warnings []string
	compiled int
}

func (b *builder) warn(file string, w Warning) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.warnings = append(b.warnings, fmt.Sprintf("%s:%d:%d: %s (%s)", b.rel(file), w.Line, w.Column, oneLine(w.Message), w.Code))
}

func (b *builder) rel(file string) string {
	base := b.opts.Project
	if base == "" {
		base = b.opts.App
	}
	if r, err := filepath.Rel(base, file); err == nil && !strings.HasPrefix(r, "..") {
		return filepath.ToSlash(r)
	}
	if strings.HasPrefix(file, b.packs) {
		return "(naut's packages)/" + strings.TrimPrefix(filepath.ToSlash(strings.TrimPrefix(file, b.packs)), "/node_modules/")
	}
	return file
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// svelte compiles one file for esbuild; ts strips TypeScript first (a
// .svelte.ts). A fatal warning fails the file.
func (b *builder) svelte(file string, module, ts bool) (string, error) {
	b.mu.Lock()
	js, ok := b.done[file]
	b.mu.Unlock()
	if ok {
		return js, nil
	}
	js, err := b.svelteFile(file, module, ts)
	if err != nil {
		return "", b.errorAt(file, err)
	}
	if b.opts.LeaveOut != "" {
		b.mu.Lock()
		if b.done == nil {
			b.done = map[string]string{}
		}
		b.done[file] = js
		b.mu.Unlock()
	}
	return js, nil
}

// errorAt is err with the file's own position, not the import that reached it.
func (b *builder) errorAt(file string, err error) error {
	msg, pos := oneLine(err.Error()), ""
	if regexp.MustCompile(`^\d+:\d+: `).MatchString(msg) {
		pos = ":" + msg[:strings.Index(msg, ": ")]
		msg = msg[strings.Index(msg, ": ")+2:]
	}
	at := &kinded{kind: kindOf(err), msg: located + b.rel(file) + pos + ": " + msg}
	var k *kinded
	if errors.As(err, &k) && k.kind == NotJudged {
		at.reason, at.site = b.rel(file)+pos+": "+k.reason, &leaveAt{file: file}
	}
	return at
}

// located marks an error text that already starts with its file:line:col.
const located = "\x00"

func (b *builder) svelteFile(file string, module, ts bool) (string, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	text := string(raw)
	if ts {
		t := api.Transform(text, api.TransformOptions{Loader: api.LoaderTS, Target: api.ESNext, Sourcefile: file})
		if len(t.Errors) > 0 {
			return "", fmt.Errorf("%s", t.Errors[0].Text)
		}
		text = string(t.Code)
	}
	out, err := b.comp.Compile(text, file, module)
	if err != nil {
		return "", err
	}
	b.mu.Lock()
	b.compiled++
	b.mu.Unlock()
	ours := !strings.HasPrefix(file, b.packs)
	for _, w := range out.Warnings {
		if fatalWarnings[w.Code] {
			return "", fmt.Errorf("%d:%d: %s (%s: it throws when it mounts)", w.Line, w.Column, oneLine(w.Message), w.Code)
		}
		if ours {
			b.warn(file, w)
		}
	}
	js, err := expandGlobs(out.JS, b.app.dir, filepath.Dir(file), b.inside)
	if err != nil || !ours {
		return js, err
	}
	return js, b.searches(file, js)
}

func (b *builder) plugins() []api.Plugin {
	if b.opts.Confined {
		return []api.Plugin{b.confine(), b.plugin()}
	}
	if b.opts.OwnFiles {
		return []api.Plugin{b.own(), b.plugin()}
	}
	return []api.Plugin{b.plugin()}
}

// packResolveHook sees each resolve a build asks esbuild for. A test sets it
// to count them.
var packResolveHook func(path string, kind api.ResolveKind)

// packResolver resolves a bare import from naut's packages, once for each
// name and kind in one build. esbuild runs a plugin's Resolve with no
// directory cache, so each call reads every directory from the packs up to
// the root again: asked for every import, a screen's build took minutes of
// every core.
func (b *builder) packResolver(resolve func(string, api.ResolveOptions) api.ResolveResult) func(string, api.ResolveKind) api.ResolveResult {
	type key struct {
		path string
		kind api.ResolveKind
	}
	var seen sync.Map // key -> func() api.ResolveResult
	return func(path string, kind api.ResolveKind) api.ResolveResult {
		once, _ := seen.LoadOrStore(key{path, kind}, sync.OnceValue(func() api.ResolveResult {
			if packResolveHook != nil {
				packResolveHook(path, kind)
			}
			return resolve(path, api.ResolveOptions{ResolveDir: b.packs, Kind: kind, PluginData: "pack"})
		}))
		return once.(func() api.ResolveResult)()
	}
}

func (b *builder) plugin() api.Plugin {
	return api.Plugin{Name: "nautilus-hmi", Setup: func(pb api.PluginBuild) {
		fromPacks := b.packResolver(pb.Resolve)
		// the generated modules: entry, root, router, $app/*
		pb.OnResolve(api.OnResolveOptions{Filter: `^(nx:|\$app/)`}, func(a api.OnResolveArgs) (api.OnResolveResult, error) {
			if _, ok := b.app.virtual[a.Path]; !ok {
				return api.OnResolveResult{}, fmt.Errorf("%s is not a module naut provides (it has $app/state, $app/paths, $app/navigation, $app/environment, $app/stores)", a.Path)
			}
			return api.OnResolveResult{Path: a.Path, Namespace: "nx"}, nil
		})
		pb.OnLoad(api.OnLoadOptions{Filter: `.*`, Namespace: "nx"}, func(a api.OnLoadArgs) (api.OnLoadResult, error) {
			v := b.app.virtual[a.Path]
			text := v.text
			if v.kind != plain {
				out, err := b.comp.Compile(text, a.Path, v.kind == module)
				if err != nil {
					return api.OnLoadResult{}, fmt.Errorf("naut's generated %s: %v", a.Path, err)
				}
				text = out.JS
			}
			return api.OnLoadResult{Contents: &text, Loader: api.LoaderJS, ResolveDir: b.app.dir}, nil
		})
		// $lib, as SvelteKit has it
		pb.OnResolve(api.OnResolveOptions{Filter: `^\$lib(/|$)`}, func(a api.OnResolveArgs) (api.OnResolveResult, error) {
			sub := strings.TrimPrefix(strings.TrimPrefix(a.Path, "$lib"), "/")
			r := pb.Resolve("./"+sub, api.ResolveOptions{ResolveDir: filepath.Join(b.app.dir, "src", "lib"), Kind: a.Kind})
			return api.OnResolveResult{Path: r.Path, Errors: r.Errors}, nil
		})
		// every bare import: the closed set, from naut's own packages, one
		// copy each, whoever imports it (a kit's own node_modules included)
		pb.OnResolve(api.OnResolveOptions{Filter: `^[^./$#\x00][^:]*$`}, func(a api.OnResolveArgs) (api.OnResolveResult, error) {
			if a.PluginData == "pack" {
				return api.OnResolveResult{}, nil
			}
			if !strings.HasPrefix(a.Importer, b.packs) && !allowed(a.Path) {
				return api.OnResolveResult{}, fmt.Errorf("%q is not one of the packages naut builds with (%s); an HMI imports only those, its own files and $lib", a.Path, strings.Join(Packages, ", "))
			}
			r := fromPacks(a.Path, a.Kind)
			return api.OnResolveResult{Path: r.Path, Errors: r.Errors, SideEffects: api.SideEffectsTrue}, nil
		})
		// The rest take only files.
		//
		// a screen: its components' sidecar ports go onto its equipment
		pb.OnLoad(api.OnLoadOptions{Filter: `\.mimic\.json$`, Namespace: "file"}, func(a api.OnLoadArgs) (api.OnLoadResult, error) {
			raw, err := os.ReadFile(a.Path)
			if err != nil {
				return api.OnLoadResult{}, err
			}
			// units drawn out first, so their copies get sidecar ports too
			if x, _, err := mimicdoc.ExpandUnits(raw); err == nil {
				raw = x
			} else {
				return api.OnLoadResult{}, err
			}
			text := string(withSidecarPorts(raw, b.sidecars))
			return api.OnLoadResult{Contents: &text, Loader: api.LoaderJSON, ResolveDir: filepath.Dir(a.Path)}, nil
		})
		pb.OnLoad(api.OnLoadOptions{Filter: `\.svelte$`, Namespace: "file"}, func(a api.OnLoadArgs) (api.OnLoadResult, error) {
			js, err := b.svelte(a.Path, false, false)
			if err != nil {
				return api.OnLoadResult{}, err
			}
			return api.OnLoadResult{Contents: &js, Loader: api.LoaderJS, ResolveDir: filepath.Dir(a.Path)}, nil
		})
		pb.OnLoad(api.OnLoadOptions{Filter: `\.svelte\.(js|ts)$`, Namespace: "file"}, func(a api.OnLoadArgs) (api.OnLoadResult, error) {
			js, err := b.svelte(a.Path, true, strings.HasSuffix(a.Path, ".ts"))
			if err != nil {
				return api.OnLoadResult{}, err
			}
			return api.OnLoadResult{Contents: &js, Loader: api.LoaderJS, ResolveDir: filepath.Dir(a.Path)}, nil
		})
	}}
}

// allowed reports whether a bare specifier names a package of the closed set.
func allowed(spec string) bool {
	name := spec
	if strings.HasPrefix(spec, "@") {
		parts := strings.SplitN(spec, "/", 3)
		if len(parts) >= 2 {
			name = parts[0] + "/" + parts[1]
		}
	} else if i := strings.IndexByte(spec, '/'); i > 0 {
		name = spec[:i]
	}
	for _, p := range Packages {
		if p == name {
			return true
		}
	}
	return false
}

// resolveExtensions is what an import may leave out, in order.
var resolveExtensions = []string{".js", ".ts", ".mjs", ".json", ".svelte"}

const bundleTarget = api.ES2022

var bundleDefine = map[string]string{
	"process.env.NODE_ENV": `"production"`,
	"import.meta.env.DEV":  "false", "import.meta.env.PROD": "true", "import.meta.env.SSR": "false",
	"import.meta.env.MODE": `"production"`,
}

func (b *builder) bundle() (*Result, error) {
	opts := api.BuildOptions{
		EntryPoints:       []string{"nx:entry"},
		Outdir:            "/out",
		EntryNames:        "app",
		ChunkNames:        "_app/[name]-[hash]",
		AssetNames:        "_app/[name]-[hash]",
		Bundle:            true,
		Splitting:         true,
		Format:            api.FormatESModule,
		Platform:          api.PlatformBrowser,
		Target:            bundleTarget,
		Conditions:        []string{"svelte", "browser", "import", "default"},
		MainFields:        []string{"svelte", "browser", "module", "main"},
		ResolveExtensions: resolveExtensions,
		Loader: map[string]api.Loader{
			".woff2": api.LoaderFile, ".woff": api.LoaderFile, ".ttf": api.LoaderFile, ".otf": api.LoaderFile,
			".png": api.LoaderFile, ".jpg": api.LoaderFile, ".jpeg": api.LoaderFile, ".gif": api.LoaderFile,
			".webp": api.LoaderFile, ".svg": api.LoaderFile, ".glb": api.LoaderFile, ".gltf": api.LoaderFile,
			".hdr": api.LoaderFile, ".ktx2": api.LoaderFile,
		},
		Define:            bundleDefine,
		Plugins:           b.plugins(),
		MinifySyntax:      b.opts.Minify,
		MinifyWhitespace:  b.opts.Minify,
		MinifyIdentifiers: b.opts.Minify,
		LegalComments:     api.LegalCommentsNone,
		Write:             false,
		LogLevel:          api.LogLevelSilent,
		AbsWorkingDir:     b.workDir(),
		// the project's tsconfig is for its own toolchain (it extends
		// .svelte-kit/, which npm makes); naut strips types and nothing else
		TsconfigRaw: "{}",
		// no Sourcemap: with one, the bundler opens whatever file a
		// sourceMappingURL comment of the project names
	}
	r := api.Build(opts)
	var leftOut []LeftOut
	var notJudged []string
	if len(r.Errors) > 0 {
		e, left := b.failure(r.Errors)
		if left == nil {
			return nil, e
		}
		if r, leftOut = b.withoutUnjudged(opts, left); leftOut == nil {
			return nil, e
		}
		notJudged = e.Messages
	}
	res := &Result{Files: map[string][]byte{}, Pages: b.app.pageIDs(), Sources: b.app.pageSources(), Compiled: b.compiled, LeftOut: leftOut, NotJudged: notJudged}
	for _, f := range r.OutputFiles {
		rel := strings.TrimPrefix(filepath.ToSlash(f.Path), "/out/")
		res.Files[rel] = f.Contents
	}
	for _, m := range r.Warnings {
		if m.Location != nil && strings.HasPrefix(m.Location.File, b.packs) {
			continue // naut's own packages: not the project's to fix
		}
		res.Warnings = append(res.Warnings, b.message(m))
	}
	res.Warnings = append(res.Warnings, b.warnings...)
	sort.Strings(res.Warnings)
	_, css := res.Files["app.css"]
	if err := b.app.copyStatic(res.Files, b.inside); err != nil {
		return nil, err
	}
	_, ownManifest := res.Files["manifest.webmanifest"]
	_, ownWorker := res.Files["sw.js"]
	installable := !ownManifest && !ownWorker && !b.opts.NoPWA
	head := ""
	if installable {
		theme := DefaultTheme
		if b.opts.PWA != nil && b.opts.PWA.ThemeColor != "" {
			theme = strings.ToLower(b.opts.PWA.ThemeColor)
		}
		head = pwaHead(theme)
	}
	res.Files["index.html"] = []byte(b.app.html(css, head))
	if installable {
		title := b.opts.Title
		if title == "" {
			title = filepath.Base(b.app.dir)
		}
		// after index.html: the worker's version covers it
		if err := pwaFiles(res.Files, title, b.opts.PWA); err != nil {
			return nil, err
		}
	}
	return res, nil
}

// failure is the errors of a build. left is what a second try would put naut's
// own modules for, each with its reason; nil when that cannot help.
func (b *builder) failure(errs []api.Message) (e *Error, left map[leaveAt]string) {
	e = &Error{kinds: map[int]Kind{}, reasons: map[int]string{}}
	left = map[leaveAt]string{}
	for _, m := range errs {
		text, kind, reason := b.message(m), Wrong, ""
		if err, ok := m.Detail.(error); ok {
			kind = kindOf(err)
			var k *kinded
			if errors.As(err, &k) && k.kind == NotJudged {
				reason = b.reasonOf(k, m)
			}
			if reason == "" || k.site == nil {
				left = nil
			} else if left != nil {
				if _, again := left[*k.site]; !again {
					left[*k.site] = reason
				}
			}
		} else {
			left = nil
		}
		if kind == Wrong && m.Location != nil && b.ofAPackage(b.abs(m.Location.File)) {
			text += " (in a package of the project's own node_modules: " + notJudgedText + ")"
			kind = NotJudged
		}
		if i := slices.Index(e.Messages, text); i >= 0 && e.kinds[i] == kind {
			continue // a pattern refused for each file it finds, a package.json read for each import
		}
		e.kinds[len(e.Messages)], e.reasons[len(e.Messages)] = kind, reason
		e.Messages = append(e.Messages, text)
	}
	if b.opts.LeaveOut == "" || !b.opts.Confined {
		left = nil
	}
	return e, left
}

// workDir is the bundler's working directory, which it looks around in: the
// app's, and naut's packages' in a confined build.
func (b *builder) workDir() string {
	if b.opts.Confined {
		return b.packs
	}
	return b.app.dir
}

// abs is the path of a file the bundler names.
func (b *builder) abs(file string) string {
	if !filepath.IsAbs(file) && !strings.HasPrefix(file, "nx:") {
		return filepath.Join(b.workDir(), file)
	}
	return file
}

func (b *builder) message(m api.Message) string {
	if strings.HasPrefix(m.Text, located) {
		return strings.TrimPrefix(m.Text, located)
	}
	text := oneLine(m.Text)
	if m.Location == nil {
		for _, n := range m.Notes {
			if n.Location != nil {
				return fmt.Sprintf("%s:%d:%d: %s", b.rel(n.Location.File), n.Location.Line, n.Location.Column+1, text)
			}
		}
		if m.PluginName != "" && len(m.Notes) > 0 {
			return text + ": " + oneLine(m.Notes[0].Text)
		}
		return text
	}
	file := b.abs(m.Location.File)
	if b.notOurs(file) {
		return fmt.Sprintf("%s: the bundler reads this on its way to a package or a file and cannot use it; it is not the project's, so no more is said here", b.rel(file))
	}
	if l := m.Location; text == anImport+" "+outsideText && l.Length > 0 && l.Column+l.Length <= len(l.LineText) {
		text = l.LineText[l.Column:l.Column+l.Length] + " " + outsideText // as the page has it
	}
	if at := strings.Index(text, " files: "); b.opts.Confined && at > 0 && strings.HasPrefix(text, "No loader is configured for ") {
		// the bundler's own name for the file, from its working directory: say
		// what the project wrote
		text = text[:at]
		if l := m.Location; l.Column+l.Length <= len(l.LineText) {
			text += " files: " + l.LineText[l.Column:l.Column+l.Length]
		}
	}
	// a plugin's error inside a .svelte carries the compiler's own
	// "line:col: " in front; that is the position to report
	if lc := regexp.MustCompile(`^(\d+):(\d+): (.*)$`).FindStringSubmatch(text); lc != nil {
		return fmt.Sprintf("%s:%s:%s: %s", b.rel(file), lc[1], lc[2], lc[3])
	}
	return fmt.Sprintf("%s:%d:%d: %s", b.rel(file), m.Location.Line, m.Location.Column+1, text)
}

// HiddenPage is a page whose address is a file of the build: the server
// answers it with the file, so an operator never sees the page.
type HiddenPage struct{ ID, File string }

// HiddenPages lists them. A route with a [param] has no one address.
func (r *Result) HiddenPages() []HiddenPage {
	var out []HiddenPage
	for _, id := range r.Pages {
		if strings.Contains(id, "[") {
			continue
		}
		var segs []string
		for _, seg := range strings.Split(id, "/") {
			if !isGroup(seg) {
				segs = append(segs, seg)
			}
		}
		// the address as the server reads it, decoded
		file := strings.TrimPrefix(path.Join("/", path.Join(segs...)), "/")
		// index.html is the screens themselves
		if _, ok := r.Files[file]; ok && file != "index.html" {
			out = append(out, HiddenPage{id, file})
		}
	}
	return out
}

// mapFS serves the built files.
func mapFS(files map[string][]byte) fs.FS {
	m := fstest.MapFS{}
	for k, v := range files {
		m[path.Clean(k)] = &fstest.MapFile{Data: v, Mode: 0o444}
	}
	return m
}
