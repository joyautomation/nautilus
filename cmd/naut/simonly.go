package main

import (
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/internal/vcs"
)

// lateSimOnly finds --sim-only among the arguments after the first path,
// where the flag package no longer reads flags. Left alone it would be a
// path at best and nothing at worst, and the person would believe they had
// what it promises.
func lateSimOnly(args []string) string {
	for _, a := range args {
		if name, _, _ := strings.Cut(strings.TrimLeft(a, "-"), "="); strings.HasPrefix(a, "-") && name == "sim-only" {
			return a
		}
	}
	return ""
}

// enterSimOnly is naut check --sim-only, once the flags are read and before
// anything of the project is. ok is false when the check ends here, with the
// exit code to end it with.
func enterSimOnly(fset *flag.FlagSet, manifest string) (code int, ok bool) {
	usage := func(format string, a ...any) (int, bool) {
		fmt.Fprintf(os.Stderr, "naut check: --sim-only "+format+"\n", a...)
		return 2, false
	}
	dir := "."
	if fset.NArg() > 0 {
		dir = fset.Arg(0)
	}
	if fset.NArg() > 1 {
		return usage("takes one directory, the one that holds the manifest, not %d paths", fset.NArg())
	}
	render := false
	fset.Visit(func(f *flag.Flag) { render = render || f.Name == "render" && f.Value.String() == "true" })
	if render {
		return usage("starts no browser: leave --render out")
	}
	label := manifestLabel(manifest)
	if clean := path.Clean(filepath.ToSlash(label)); !fs.ValidPath(clean) {
		return usage("reads only files of the project, and -m %s is not in it", label)
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return usage("takes the directory that holds the manifest, and %s is not a directory", dir)
	}

	vcs.NeverFetch()
	problems, err := project.EnterSimOnly(dir)
	if err != nil {
		return usage("cannot start: %v", err)
	}
	renderScreens = false
	chk.sim = &checkSimOnly{Replaced: []project.SimReplaced{}}
	if err := project.SimPath(dir, label); err != nil {
		return usage("cannot use -m %s: %v", label, err)
	}
	for _, p := range problems {
		dbare(filepath.Join(dir, filepath.FromSlash(p.File)), p.ID, "%s", p.Msg)
	}
	if len(problems) > 0 {
		// Nothing is read from a tree that leads out of itself.
		say("naut check: 0 file(s), %d with errors\n", len(problems))
		chk.setRender(renderOff)
		return 1, false
	}
	if st, err := os.Stat(filepath.Join(dir, filepath.FromSlash(label))); err != nil || st.IsDir() {
		return usage("takes the directory that holds the manifest, and %s has no %s", dir, label)
	}
	return 0, true
}

// readNamed reads a file that something in the project names, relative to dir.
// In sim-only it comes from the project or not at all, links included.
func readNamed(dir, name string) ([]byte, error) {
	if !project.SimOnly() {
		return os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
	}
	if err := project.SimPath(dir, name); err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: err}
	}
	return fs.ReadFile(project.DirFS(dir), path.Clean(filepath.ToSlash(name)))
}

// simID is the diagnostic ID of err: its own when sim-only refused something,
// else id.
func simID(err error, id string) string {
	if sim := (*project.SimError)(nil); errors.As(err, &sim) {
		return sim.ID
	}
	return id
}
