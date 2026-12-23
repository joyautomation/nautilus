package hmibuild

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
)

// Finished is a finished build of the screens in dir, a directory of project,
// as the files naut may serve: those whose real path is in the project or in a
// shared directory, and not in a .git, as for a build of the project's own
// files. Any other is fs.ErrPermission, and so is all of it when dir itself
// leads out of the project. refused is told once of each
// file or link that is, by its path in dir ("." for dir itself).
//
// Every file is judged as it is opened: a build may be replaced while it is
// served.
func Finished(project, dir string, shared []string, refused func(name string)) fs.FS {
	return &finished{project: project, dir: dir, shared: shared, refused: refused}
}

type finished struct {
	project, dir string
	shared       []string
	refused      func(string)
	told         sync.Map
}

func (f *finished) Open(name string) (fs.File, error) {
	fail := func(err error) (fs.File, error) { return nil, &fs.PathError{Op: "open", Path: name, Err: err} }
	if !fs.ValidPath(name) {
		return fail(fs.ErrInvalid)
	}
	refuse := func(at string) (fs.File, error) {
		if _, again := f.told.LoadOrStore(at, true); !again && f.refused != nil {
			f.refused(at)
		}
		return fail(fs.ErrPermission)
	}
	if _, err := os.Lstat(f.dir); err != nil {
		return fail(fs.ErrNotExist)
	}
	base, rel, ok := f.within(f.dir)
	if !ok {
		return refuse(".")
	}
	// From the top: the first link that leads out is what is refused, and
	// whether anything is behind it does not show.
	if name != "." {
		at := ""
		for _, part := range strings.Split(name, "/") {
			at = path.Join(at, part)
			local, err := filepath.Localize(at)
			if err != nil {
				return fail(fs.ErrInvalid)
			}
			p := filepath.Join(f.dir, local)
			if _, err := os.Lstat(p); err != nil {
				if errors.Is(err, fs.ErrPermission) {
					return fail(fs.ErrPermission)
				}
				return fail(fs.ErrNotExist)
			}
			if base, rel, ok = f.within(p); !ok {
				return refuse(at)
			}
		}
	}
	// By the real path, under a root that no link leaves.
	file, err := os.OpenInRoot(base, rel)
	if err != nil {
		var pe *fs.PathError
		if errors.As(err, &pe) {
			err = pe.Err
		}
		return fail(err)
	}
	return file, nil
}

// within is where p really is: rel in base, which is the project or a
// shared directory. ok is false when it is in none of them, or in a .git.
func (f *finished) within(p string) (base, rel string, ok bool) {
	real, err := filepath.EvalSymlinks(p)
	if err != nil || within(f.project, real) && inGit(f.project, real) {
		return "", "", false
	}
	for _, d := range append([]string{f.project}, f.shared...) {
		if d, err := filepath.EvalSymlinks(d); err == nil && within(d, real) && !inGit(d, real) {
			rel, err := filepath.Rel(d, real)
			return d, rel, err == nil
		}
	}
	return "", "", false
}
