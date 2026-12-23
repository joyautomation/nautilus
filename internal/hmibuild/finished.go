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
// leads out of the project, and a file that private, given its real path, says
// is naut's own. refused is told once of each file or link that is, by its
// path in dir ("." for dir itself). A named pipe or a device is refused too.
//
// Every file is judged as it is opened: a build may be replaced while it is
// served. One swapped between the two, by a process that writes in the project
// at that moment, is opened if it is in the project, whatever it is.
func Finished(project, dir string, shared []string, private func(real string) bool, refused func(name string, why Refusal)) fs.FS {
	return &finished{project: project, dir: dir, shared: shared, private: private, refused: refused}
}

// Refusal is why Finished refuses a file.
type Refusal string

const (
	LeadsOut  Refusal = "it leads out of the project, or into .git"
	ToNothing Refusal = "it is a link that leads to nothing"
	Private   Refusal = "it is one of naut's own keys or audit files"
	NotAFile  Refusal = "it is not a regular file"
)

type finished struct {
	project, dir string
	shared       []string
	private      func(string) bool
	refused      func(string, Refusal)
	told         sync.Map
}

func (f *finished) Open(name string) (fs.File, error) {
	fail := func(err error) (fs.File, error) { return nil, &fs.PathError{Op: "open", Path: name, Err: err} }
	if !fs.ValidPath(name) {
		return fail(fs.ErrInvalid)
	}
	refuse := func(at string, why Refusal) (fs.File, error) {
		if _, again := f.told.LoadOrStore(at, true); !again && f.refused != nil {
			f.refused(at, why)
		}
		return fail(fs.ErrPermission)
	}
	if _, err := os.Lstat(f.dir); err != nil {
		return fail(fs.ErrNotExist)
	}
	base, rel, why := f.within(f.dir)
	if why != "" {
		return refuse(".", why)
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
			if base, rel, why = f.within(p); why != "" {
				return refuse(at, why)
			}
		}
	}
	// Opening a named pipe would not return until somebody writes to it.
	if st, err := os.Stat(filepath.Join(base, rel)); err == nil && !st.IsDir() && !st.Mode().IsRegular() {
		return refuse(name, NotAFile)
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
// shared directory, or why it is refused.
func (f *finished) within(p string) (base, rel string, why Refusal) {
	real, err := filepath.EvalSymlinks(p)
	if errors.Is(err, fs.ErrNotExist) {
		return "", "", ToNothing
	}
	if err != nil || within(f.project, real) && inGit(f.project, real) {
		return "", "", LeadsOut
	}
	for _, d := range append([]string{f.project}, f.shared...) {
		if d, err := filepath.EvalSymlinks(d); err == nil && within(d, real) && !inGit(d, real) {
			if f.private != nil && f.private(real) {
				return "", "", Private
			}
			if rel, err := filepath.Rel(d, real); err == nil {
				return d, rel, ""
			}
		}
	}
	return "", "", LeadsOut
}
