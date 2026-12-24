package hmibuild

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/evanw/esbuild/pkg/api"
)

// A confined build (Options.Confined) reads nothing from outside the project
// but naut's own packages, and nothing from its .git. The bundler has its own
// file access, and follows whatever an import, a url(), a package.json or a
// link says, so it finds and reads nothing of the project itself: confine
// does, and refuses what it has no rule for.
//
// A build of the project's own files (Options.OwnFiles) refuses the same files
// and still builds what the bundler alone can find: own judges what a page
// names, and then every file the bundler is about to load.

// ownFiles reports whether the build refuses files outside the project.
func (o Options) ownFiles() bool { return o.Confined || o.OwnFiles }

// inside reports whether p is in the project, in naut's packages or in a
// shared directory, after every link on the way. What is not there yet is
// judged by the nearest directory above it that is.
func (b *builder) inside(p string) bool { return b.opts.inside(p, b.packs) }

func (o Options) inside(p, packs string) bool {
	if !o.ownFiles() {
		return true
	}
	for at := p; ; {
		if _, err := os.Lstat(at); err == nil {
			real, err := filepath.EvalSymlinks(at)
			return err == nil && (o.holds(real) || within(packs, real))
		} else if !errors.Is(err, fs.ErrNotExist) && !notADirectory(err) {
			return false
		}
		up := filepath.Dir(at)
		if up == at {
			return false
		}
		at = up
	}
}

// holds reports whether the project, or a shared directory, has p, by its real
// path and outside .git.
func (o Options) holds(p string) bool {
	dirs := []string{o.Project}
	if !o.Confined {
		dirs = append(dirs, o.Shared...)
	}
	return slices.ContainsFunc(dirs, func(d string) bool { return within(d, p) && !inGit(d, p) })
}

// linkedOut reports whether p is there and is refused.
func linkedOut(p string, inside func(string) bool) bool {
	_, err := os.Lstat(p)
	return err == nil && !inside(p)
}

// inGit reports whether p, in dir, is in a .git: git's, and no source. The
// address of a remote in its config may hold a password, and the app is served.
func inGit(dir, p string) bool {
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	rel, err := filepath.Rel(dir, p)
	return err != nil || slices.ContainsFunc(strings.Split(filepath.ToSlash(rel), "/"), func(n string) bool { return strings.EqualFold(n, ".git") })
}

// notADirectory: a path that goes on below a file is not there either.
func notADirectory(err error) bool {
	var pe *fs.PathError
	return errors.As(err, &pe) && strings.Contains(pe.Err.Error(), "not a directory")
}

func within(dir, p string) bool {
	if dir == "" {
		return false
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// Kind is what a message of an Error is about. The build sets it where it
// makes the message, and only one that refuses files outside the project sets
// any but Wrong. It is never read out of the text: a message quotes the
// project, which writes what it likes.
type Kind int

const (
	Wrong     Kind = iota // a mistake in the project
	Outside               // the refusal of a file outside the project
	NotJudged             // a confined build leaves it alone, a plain one may well build it: it says nothing about the screen
)

// kinded is an error that knows its Kind. The bundler hands a plugin's error
// back as it got it, in Message.Detail.
type kinded struct {
	kind   Kind
	msg    string
	reason string   // of NotJudged: "file:line:col: the rule", and nothing the file says
	site   *leaveAt // of NotJudged: what a build that leaves out puts its own module for
}

func (e *kinded) Error() string { return e.msg }

func kindOf(err error) Kind {
	var k *kinded
	if errors.As(err, &k) {
		return k.kind
	}
	return Wrong
}

// outsideText ends every message of Kind Outside.
const outsideText = "is outside the project or in its .git, and this build reads only files of the project"

func outsideProject(what string) error {
	return &kinded{kind: Outside, msg: fmt.Sprintf("%q %s", what, outsideText)}
}

// outsideError is a build refused for one file of the project's by name.
func outsideError(name string) *Error {
	return &Error{Messages: []string{outsideProject(name).Error()}, kinds: map[int]Kind{0: Outside}}
}

// unnamedOutside refuses a file only found out when it is loaded. message puts
// the import's own text in place of anImport.
const anImport = "an import"

func unnamedOutside() error { return &kinded{kind: Outside, msg: anImport + " " + outsideText} }

// refuse is the refusal of what a page, or naut's own page around it, names.
func (b *builder) refuse(a api.OnResolveArgs) error {
	name := a.Path
	if filepath.IsAbs(name) && within(b.opts.Project, name) {
		name = b.rel(name) // a file naut found itself, or a glob did
	}
	if a.Namespace == "nx" {
		return b.errorAt(a.Path, outsideProject(name)) // the project wrote no import to point at
	}
	return outsideProject(name)
}

// named is the path an import names, when it names one and not a package, a
// module of naut's or an address. asked is false for what naut's own packages
// import.
func (b *builder) named(a api.OnResolveArgs) (p string, isPath, asked bool) {
	p = filepath.FromSlash(a.Path)
	switch {
	case a.PluginData == "pack", a.Namespace == "file" && within(b.packs, a.Importer):
		return "", false, false
	case strings.HasPrefix(a.Path, "//"):
		return "", false, true
	case a.Path == "$lib" || strings.HasPrefix(a.Path, "$lib/"):
		return filepath.Join(b.app.dir, "src", "lib", strings.TrimPrefix(p, "$lib")), true, true
	case filepath.IsAbs(p):
		return p, true, true
	case strings.HasPrefix(p, ".") && a.ResolveDir != "":
		return filepath.Join(a.ResolveDir, p), true, true
	}
	return "", false, true
}

// own is the first plugin of a build of the project's own files. It finds
// nothing itself: it refuses what a page names outside the project, by that
// name, and then any other file outside that the bundler comes to load.
func (b *builder) own() api.Plugin {
	return api.Plugin{Name: "nautilus-own-files", Setup: func(pb api.PluginBuild) {
		pb.OnResolve(api.OnResolveOptions{Filter: `.*`}, func(a api.OnResolveArgs) (api.OnResolveResult, error) {
			next := api.OnResolveResult{}
			p, isPath, _ := b.named(a)
			if !isPath {
				return next, nil
			}
			if !b.inside(p) {
				return next, b.refuse(a)
			}
			if file, _, _ := findFile(p, b.inside); file != "" && !b.inside(file) {
				return next, b.refuse(a)
			}
			return next, nil
		})
		pb.OnLoad(api.OnLoadOptions{Filter: `.*`, Namespace: "file"}, func(a api.OnLoadArgs) (api.OnLoadResult, error) {
			if !b.inside(a.Path) {
				return api.OnLoadResult{}, unnamedOutside()
			}
			if within(b.packs, a.Path) || svelteFile.MatchString(a.Path) {
				return api.OnLoadResult{}, nil // the second plugin looks at what it compiles
			}
			if _, script := scriptLoader(a.Path); script {
				if raw, err := os.ReadFile(a.Path); err == nil {
					if err := b.patternsOut(a.Path, string(raw)); err != nil {
						return api.OnLoadResult{}, b.errorAt(a.Path, err)
					}
				}
			}
			return api.OnLoadResult{}, nil
		})
		// A data: module has no directory, and the bundler searches for what a
		// pattern in it means from where naut was started.
		pb.OnLoad(api.OnLoadOptions{Filter: `^data:text/javascript[;,]`, Namespace: "dataurl"}, func(a api.OnLoadArgs) (api.OnLoadResult, error) {
			if text, ok := dataText(a.Path); ok && slices.ContainsFunc(b.parse(text, api.LoaderJS).Warnings, computed) {
				return api.OnLoadResult{}, errors.New("import() or require() in a data: module takes only a plain string: move the module into a file of the project")
			}
			return api.OnLoadResult{}, nil
		})
	}}
}

// dataText is what a data: address holds, as the bundler reads it; one it
// cannot read is the bundler's to report.
func dataText(address string) (string, bool) {
	head, data, _ := strings.Cut(address, ",")
	if strings.HasSuffix(head, ";base64") {
		raw, err := base64.StdEncoding.DecodeString(data)
		return string(raw), err == nil
	}
	text, err := url.PathUnescape(data)
	return text, err == nil
}

const notJudgedText = "this build does not judge the screen that needs it"

// notJudged is a refusal of Kind NotJudged. The rule is the reason without
// anything the project wrote.
func notJudged(rule, format string, a ...any) error {
	return &kinded{kind: NotJudged, msg: fmt.Sprintf(format, a...), reason: rule}
}

// confine is the first plugin of a confined build. The bundler gets every file
// of the project from it and opens none itself: it finds them, and reads them.
// The bundler's own search opens the package.json of every directory it
// passes, the ones above the project too, follows what they say to other
// places, and quotes a broken one in its error. So a package.json of the
// project counts for nothing here, and an import that no rule below names is
// refused, not left to that search. Only naut's own packages are.
func (b *builder) confine() api.Plugin {
	return api.Plugin{Name: "nautilus-confined", Setup: func(pb api.PluginBuild) {
		b.leaveOut(pb, func(a api.OnResolveArgs) (api.OnResolveResult, error) {
			next := api.OnResolveResult{} // the second plugin, and then the bundler's search
			p, isPath, asked := b.named(a)
			switch {
			case !asked:
				return next, nil // in naut's packages, or between them
			case strings.HasPrefix(a.Path, "nx:"), strings.HasPrefix(a.Path, "$app/"):
				return next, nil // a module naut provides, or the second plugin's error
			case strings.HasPrefix(a.Path, "//"), strings.HasPrefix(a.Path, "http://"), strings.HasPrefix(a.Path, "https://"),
				a.Kind == api.ResolveCSSURLToken && (strings.HasPrefix(a.Path, "#") || strings.HasPrefix(a.Path, "data:")):
				return api.OnResolveResult{Path: a.Path, External: true}, nil // the browser's, as the bundler has it
			case isPath:
			case packagePath.MatchString(a.Path) && path.Clean(a.Path) == a.Path:
				return next, nil // a package: one of the closed set, or the second plugin's error
			default:
				return next, notJudged("an import that names no file of the project, nothing in $lib and no package", "%q is not a file of the project, $lib or a package by its name, and "+notJudgedText, a.Path)
			}
			if !b.inside(p) {
				return next, b.refuse(a)
			}
			file, suffix, byName := findFile(p, b.inside)
			if _, err := os.Lstat(filepath.Join(p, "package.json")); err == nil && !byName {
				return next, notJudged("an import of a directory whose package.json says what it means", "%q is a directory whose package.json says what it means, and "+notJudgedText, a.Path)
			}
			if file == "" {
				return next, fmt.Errorf("could not find %q", a.Path)
			}
			if !b.inside(file) {
				return next, b.refuse(a)
			}
			return api.OnResolveResult{Path: file, Suffix: suffix}, nil
		})
		pb.OnLoad(api.OnLoadOptions{Filter: `.*`, Namespace: "file"}, func(a api.OnLoadArgs) (api.OnLoadResult, error) {
			if !b.inside(a.Path) {
				return api.OnLoadResult{}, unnamedOutside()
			}
			if within(b.packs, a.Path) || strings.HasSuffix(a.Path, ".mimic.json") || svelteFile.MatchString(a.Path) {
				return api.OnLoadResult{}, nil // the bundler, or the second plugin, reads it
			}
			raw, err := os.ReadFile(a.Path)
			if err != nil {
				return api.OnLoadResult{}, fmt.Errorf("%s cannot be read", b.rel(a.Path))
			}
			text := string(raw)
			if err := b.searches(a.Path, text); err != nil {
				return api.OnLoadResult{}, b.errorAt(a.Path, err)
			}
			return api.OnLoadResult{Contents: &text, Loader: api.LoaderDefault, ResolveDir: filepath.Dir(a.Path)}, nil
		})
	}}
}

// packagePath is a package's name and what may follow it. No %: the bundler
// decodes it, to a dot too.
var packagePath = regexp.MustCompile(`^[A-Za-z0-9@][A-Za-z0-9@._/-]*$`)

// searches refuses a source of the project that asks for files by a pattern:
// import("./x/" + name), and the same of a template or of require(). The
// bundler looks for such files itself, all the way down from wherever the
// pattern starts, and asks no plugin. So both take only a plain string here.
// The bundler's own parser says which do not.
func (b *builder) searches(file, text string) error {
	if !b.opts.Confined {
		return b.patternsOut(file, text)
	}
	loader, script := scriptLoader(file)
	if !script {
		return nil
	}
	r := b.parse(text, loader)
	for i, m := range append(r.Errors, r.Warnings...) {
		at := ""
		if m.Location != nil && !strings.Contains(file, ".svelte") { // those are compiled: not the file's own lines
			at = fmt.Sprintf("%d:%d: ", m.Location.Line, m.Location.Column+1)
		}
		switch {
		case i < len(r.Errors):
			return fmt.Errorf("%s%s", at, m.Text)
		case computed(m):
			return notJudged("import() or require() of something that is not a plain string (import.meta.glob finds files by a pattern)", "%simport() or require() of something that is not a plain string: "+notJudgedText+" (import.meta.glob finds files by a pattern)", at)
		}
	}
	return nil
}

// scriptLoader is how the bundler reads a file of the project that is a
// script; a .svelte.ts is compiled by then.
func scriptLoader(file string) (loader api.Loader, script bool) {
	if strings.HasSuffix(file, ".svelte.ts") {
		return api.LoaderJS, true
	}
	switch filepath.Ext(file) {
	case "", ".js", ".mjs", ".cjs", ".svelte":
		return api.LoaderJS, true
	case ".jsx":
		return api.LoaderJSX, true
	case ".ts", ".mts", ".cts":
		return api.LoaderTS, true
	case ".tsx":
		return api.LoaderTSX, true
	}
	return 0, false
}

// parse has the bundler's parser say which import() and require() of text are
// not of a plain string (computed). Only with a format does it look at require.
func (b *builder) parse(text string, loader api.Loader) api.TransformResult {
	return api.Transform(text, api.TransformOptions{Loader: loader, Format: api.FormatESModule, Target: bundleTarget, Define: bundleDefine,
		MinifySyntax: b.opts.Minify, Charset: api.CharsetUTF8, TsconfigRaw: "{}", LogLevel: api.LogLevelSilent, LogLimit: -1,
		LogOverride: map[string]api.LogLevel{"unsupported-dynamic-import": api.LogLevelWarning, "unsupported-require-call": api.LogLevelWarning}})
}

func computed(m api.Message) bool {
	return (m.ID == "unsupported-dynamic-import" || m.ID == "unsupported-require-call") && strings.Contains(m.Text, "not a string literal")
}

// patternsOut refuses a source that asks for files by a pattern which starts
// outside the project. The bundler asks no plugin about a pattern, so it is
// judged here, by the source; each file it finds is judged as it is loaded.
func (b *builder) patternsOut(file, text string) error {
	if !b.opts.OwnFiles {
		return nil
	}
	loader, script := scriptLoader(file)
	if !script {
		return nil
	}
	r := b.parse(text, loader)
	if len(r.Errors) > 0 || !slices.ContainsFunc(r.Warnings, computed) {
		return nil // a mistake is the bundler's to report
	}
	// Once more, on what the parser printed: comments and escapes are gone, and
	// each branch of a choice is an import of its own.
	text = string(r.Code)
	lines := strings.SplitAfter(text, "\n")
	for _, m := range b.parse(text, api.LoaderJS).Warnings {
		if !computed(m) || m.Location == nil || m.Location.Line > len(lines) {
			continue
		}
		rest := strings.Join(lines[m.Location.Line-1:], "")
		start, ok := patternStart(rest[min(m.Location.Column, len(rest)):])
		if !ok {
			return errors.New("import() or require() of a path this build cannot read: write it with plain characters")
		}
		if !strings.HasPrefix(start, "./") && !strings.HasPrefix(start, "../") {
			continue // the bundler searches for no other
		}
		if strings.Contains(start, `\`) {
			return errors.New(`import() or require() of a path with a \ in it: write it with /`) // to the bundler it may be one
		}
		start = start[:strings.LastIndexByte(start, '/')+1]
		if !b.inside(filepath.Join(filepath.Dir(file), filepath.FromSlash(start))) {
			return outsideProject(start)
		}
	}
	return nil
}

// notOurs reports whether the build must not say what is in a file: the
// bundler looks for a package.json above the project and naut's packages too,
// up to the root, where the project has no say and the user's files are, and
// one in the project may be a link there.
func (b *builder) notOurs(p string) bool {
	return b.opts.ownFiles() && filepath.IsAbs(p) && (!b.opts.holds(p) && !within(b.packs, p) || linkedOut(p, b.inside))
}

// svelteFile is what the second plugin compiles.
var svelteFile = regexp.MustCompile(`\.svelte(\.(js|ts))?$`)

// findFile is the file an import of p means, by its real path, as the bundler
// finds it: p, p with an extension, a TypeScript source by the name of what it
// compiles to, the index of a directory. "" is none. A ?query or #fragment
// that is not part of a name is the suffix. byName is false for an index. The
// first name that is a link out is the file, by that name: what is behind it,
// and whether anything is, does not show.
func findFile(p string, inside func(string) bool) (file, suffix string, byName bool) {
	find := func(try ...string) string {
		for _, p := range try {
			if _, err := os.Lstat(p); err == nil && !inside(p) {
				return p
			}
			if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
				if real, err := filepath.EvalSymlinks(p); err == nil {
					return real
				}
			}
		}
		return ""
	}
	either := func(p string) (string, bool) {
		names, indexes := []string{p}, []string{}
		for _, e := range resolveExtensions {
			names, indexes = append(names, p+e), append(indexes, filepath.Join(p, "index"+e))
		}
		for js, ts := range map[string]string{".js": ".ts", ".mjs": ".mts"} {
			if base, ok := strings.CutSuffix(p, js); ok {
				names = append(names, base+ts)
			}
		}
		if f := find(names...); f != "" {
			return f, true
		}
		return find(indexes...), false
	}
	if file, byName = either(p); file != "" {
		return file, "", byName
	}
	if i := strings.IndexAny(p, "?#"); i > 0 {
		file, byName = either(p[:i])
		return file, p[i:], byName
	}
	return "", "", false
}

// ofAPackage reports whether a confined build may be wrong about what it finds
// wrong in a file: one of an npm package in the project, whose package.json
// can name other files for a browser.
func (b *builder) ofAPackage(file string) bool {
	if !b.opts.Confined || !within(b.opts.Project, file) || within(b.packs, file) {
		return false
	}
	return slices.Contains(strings.Split(filepath.ToSlash(file), "/"), "node_modules")
}
