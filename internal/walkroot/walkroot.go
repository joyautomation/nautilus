// Package walkroot walks a project directory that may itself be a link.
//
// filepath.WalkDir does not enter a root that is a symlink: it reports the link
// once and stops, so a walk of "projects/current" (a link to the real
// directory) finds nothing, and a check or a deploy built on it passes on a
// part of the project, or none. Only the root is resolved; links inside the
// tree keep the rules each caller already has (the walk does not follow them,
// and sim-only refuses those that lead outside).
//
// Paths handed to fn stay as the caller typed the root, not the resolved one.
// Standard library only.
package walkroot

import (
	"io/fs"
	"os"
	"path/filepath"
)

// Dir is filepath.WalkDir(root, fn) for a root that may be a link to a
// directory. A root that is not a link, or whose link cannot be resolved, is
// walked as it is, so fn sees the same error it always did.
func Dir(root string, fn fs.WalkDirFunc) error {
	real := root
	if fi, err := os.Lstat(root); err == nil && fi.Mode()&fs.ModeSymlink != 0 {
		if to, err := filepath.EvalSymlinks(root); err == nil {
			real = to
		}
	}
	if real == root {
		return filepath.WalkDir(root, fn)
	}
	return filepath.WalkDir(real, func(p string, d fs.DirEntry, err error) error {
		rel, rerr := filepath.Rel(real, p)
		if rerr != nil || rel == "." {
			return fn(root, d, err)
		}
		return fn(filepath.Join(root, rel), d, err)
	})
}
