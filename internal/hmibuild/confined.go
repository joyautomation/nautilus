package hmibuild

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/evanw/esbuild/pkg/api"
)

// A confined build (Options.Confined) reads nothing from outside the project
// but naut's own packages, and nothing from its .git. The bundler has its own file access and follows
// whatever an import, a url() or a link says, so each file is judged twice:
// before the bundler looks for it, and again, by the path it found, before
// it is read.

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

// confine is the first plugin of a confined build.
func (b *builder) confine() api.Plugin {
	return api.Plugin{Name: "nautilus-confined", Setup: func(pb api.PluginBuild) {
		pb.OnResolve(api.OnResolveOptions{Filter: `.*`}, func(a api.OnResolveArgs) (api.OnResolveResult, error) {
			p := filepath.FromSlash(a.Path)
			switch {
			case filepath.IsAbs(p):
			case strings.HasPrefix(p, "."):
				p = filepath.Join(a.ResolveDir, p)
			case strings.HasPrefix(a.Path, "$lib"):
				p = filepath.Join(b.app.dir, "src", "lib", strings.TrimPrefix(p, "$lib"))
			default:
				return api.OnResolveResult{}, nil // a package, or a module naut provides
			}
			if !b.inside(p) {
				return api.OnResolveResult{}, outsideProject(a.Path)
			}
			return api.OnResolveResult{}, nil
		})
		pb.OnLoad(api.OnLoadOptions{Filter: `.*`, Namespace: "file"}, func(a api.OnLoadArgs) (api.OnLoadResult, error) {
			if !b.inside(a.Path) {
				return api.OnLoadResult{}, outsideProject(filepath.Base(a.Path))
			}
			return api.OnLoadResult{}, nil
		})
	}}
}
