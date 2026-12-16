package hmibuild

import (
	"errors"
	"fmt"
	"io/fs"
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

// inside reports whether p is in the project, or in naut's packages, after
// every link on the way. What is not there yet is judged by the nearest
// directory above it that is.
func (b *builder) inside(p string) bool {
	if !b.opts.Confined {
		return true
	}
	for at := p; ; {
		if _, err := os.Lstat(at); err == nil {
			real, err := filepath.EvalSymlinks(at)
			return err == nil && (within(b.opts.Project, real) && !inGit(b.opts.Project, real) || within(b.packs, real))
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

const outsideText = "is outside the project or in its .git, and this build reads only files of the project"

func outsideProject(what string) error { return fmt.Errorf("%q %s", what, outsideText) }

// RefusedOutside reports whether a message of an Error is a confined build's
// refusal of a file outside the project.
func RefusedOutside(message string) bool { return strings.Contains(message, outsideText) }

const notJudgedText = "this build does not judge the screen that needs it"

// NotJudged reports whether a message of an Error is about something a
// confined build leaves alone and a plain one may well build: it says nothing
// about the screen.
func NotJudged(message string) bool { return strings.Contains(message, notJudgedText) }

// confine is the first plugin of a confined build. The bundler gets every file
// of the project from it and opens none itself: it finds them, and reads them.
// The bundler's own search opens the package.json of every directory it
// passes, the ones above the project too, follows what they say to other
// places, and quotes a broken one in its error. So a package.json of the
// project counts for nothing here, and an import that no rule below names is
// refused, not left to that search. Only naut's own packages are.
func (b *builder) confine() api.Plugin {
	return api.Plugin{Name: "nautilus-confined", Setup: func(pb api.PluginBuild) {
		pb.OnResolve(api.OnResolveOptions{Filter: `.*`}, func(a api.OnResolveArgs) (api.OnResolveResult, error) {
			next := api.OnResolveResult{} // the second plugin, and then the bundler's search
			p := filepath.FromSlash(a.Path)
			switch {
			case a.PluginData == "pack", a.Namespace == "file" && within(b.packs, a.Importer):
				return next, nil // in naut's packages, or between them
			case strings.HasPrefix(a.Path, "nx:"), strings.HasPrefix(a.Path, "$app/"):
				return next, nil // a module naut provides, or the second plugin's error
			case strings.HasPrefix(a.Path, "//"), strings.HasPrefix(a.Path, "http://"), strings.HasPrefix(a.Path, "https://"),
				a.Kind == api.ResolveCSSURLToken && (strings.HasPrefix(a.Path, "#") || strings.HasPrefix(a.Path, "data:")):
				return api.OnResolveResult{Path: a.Path, External: true}, nil // the browser's, as the bundler has it
			case a.Path == "$lib" || strings.HasPrefix(a.Path, "$lib/"):
				p = filepath.Join(b.app.dir, "src", "lib", strings.TrimPrefix(p, "$lib"))
			case filepath.IsAbs(p):
			case strings.HasPrefix(p, ".") && a.ResolveDir != "":
				p = filepath.Join(a.ResolveDir, p)
			case packagePath.MatchString(a.Path) && path.Clean(a.Path) == a.Path:
				return next, nil // a package: one of the closed set, or the second plugin's error
			default:
				return next, fmt.Errorf("%q is not a file of the project, $lib or a package by its name, and "+notJudgedText, a.Path)
			}
			if !b.inside(p) {
				return next, outsideProject(a.Path)
			}
			file, suffix, byName := findFile(p)
			if _, err := os.Lstat(filepath.Join(p, "package.json")); err == nil && !byName {
				return next, fmt.Errorf("%q is a directory whose package.json says what it means, and "+notJudgedText, a.Path)
			}
			if file == "" {
				return next, fmt.Errorf("could not find %q", a.Path)
			}
			if !b.inside(file) {
				return next, outsideProject(a.Path)
			}
			return api.OnResolveResult{Path: file, Suffix: suffix}, nil
		})
		pb.OnLoad(api.OnLoadOptions{Filter: `.*`, Namespace: "file"}, func(a api.OnLoadArgs) (api.OnLoadResult, error) {
			if !b.inside(a.Path) {
				return api.OnLoadResult{}, outsideProject("an import")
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
		return nil
	}
	loader := api.LoaderJS
	switch ext := filepath.Ext(file); ext {
	case "", ".js", ".mjs", ".cjs", ".svelte":
	case ".jsx":
		loader = api.LoaderJSX
	case ".ts", ".mts", ".cts":
		loader = api.LoaderTS
	case ".tsx":
		loader = api.LoaderTSX
	default:
		return nil // no script
	}
	if strings.HasSuffix(file, ".svelte.ts") {
		loader = api.LoaderJS // compiled
	}
	// Only with a format does the parser look at require.
	r := api.Transform(text, api.TransformOptions{Loader: loader, Format: api.FormatESModule, Target: bundleTarget, Define: bundleDefine,
		MinifySyntax: b.opts.Minify, TsconfigRaw: "{}", LogLevel: api.LogLevelSilent, LogLimit: -1,
		LogOverride: map[string]api.LogLevel{"unsupported-dynamic-import": api.LogLevelWarning, "unsupported-require-call": api.LogLevelWarning}})
	for i, m := range append(r.Errors, r.Warnings...) {
		at := ""
		if m.Location != nil && !strings.Contains(file, ".svelte") { // those are compiled: not the file's own lines
			at = fmt.Sprintf("%d:%d: ", m.Location.Line, m.Location.Column+1)
		}
		switch {
		case i < len(r.Errors):
			return fmt.Errorf("%s%s", at, m.Text)
		case strings.Contains(m.Text, "not a string literal"):
			return fmt.Errorf("%simport() or require() of something that is not a plain string: "+notJudgedText+" (import.meta.glob finds files by a pattern)", at)
		}
	}
	return nil
}

// notOurs reports whether a confined build must not say what is in a file: the
// bundler looks for a package.json above naut's packages too, up to the root,
// where the project has no say and the user's files are.
func (b *builder) notOurs(p string) bool {
	return b.opts.Confined && filepath.IsAbs(p) && !within(b.opts.Project, p) && !within(b.packs, p)
}

// svelteFile is what the second plugin compiles.
var svelteFile = regexp.MustCompile(`\.svelte(\.(js|ts))?$`)

// findFile is the file an import of p means, by its real path, as the bundler
// finds it: p, p with an extension, a TypeScript source by the name of what it
// compiles to, the index of a directory. "" is none. A ?query or #fragment
// that is not part of a name is the suffix. byName is false for an index.
func findFile(p string) (file, suffix string, byName bool) {
	find := func(try ...string) string {
		for _, p := range try {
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
