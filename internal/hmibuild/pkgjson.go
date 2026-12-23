package hmibuild

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/joyautomation/nautilus/internal/walkroot"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// EmptyPackageJSONNote is what a build says when it ignored an empty
// package.json.
const EmptyPackageJSONNote = "package.json is empty: not read as an HMI app"

// The bundler reads the nearest package.json for every file it resolves, and
// fails each one on an empty or broken file: 47 identical errors on a plant
// project whose root held a zero-byte package.json, which is what a
// sandboxed agent's tools leave there. An empty file is not an app (an app
// has src/routes), so a project's is set aside for the build; a broken one is
// one error, said once, before the bundler starts.

// packageJSON classifies dir/package.json: "" when absent or valid, "empty"
// for a file of only whitespace, and else an error message for one that is
// not JSON, as "package.json:line:col: ...".
func packageJSON(dir string) (state, msg string) {
	raw, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil {
		return "", ""
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return "empty", ""
	}
	var v any
	err = json.Unmarshal(raw, &v)
	if err == nil {
		return "", ""
	}
	off := len(raw)
	var se *json.SyntaxError
	var ue *json.UnmarshalTypeError
	switch {
	case errors.As(err, &se):
		off = int(se.Offset)
	case errors.As(err, &ue):
		off = int(ue.Offset)
	}
	if off > len(raw) {
		off = len(raw)
	}
	line := 1 + bytes.Count(raw[:off], []byte("\n"))
	col := off - (bytes.LastIndexByte(raw[:off], '\n') + 1)
	if col < 1 {
		col = 1
	}
	return "invalid", fmt.Sprintf("package.json:%d:%d: not valid JSON (%v)", line, col, err)
}

// maxShadowFile is the largest file copied into a shadow project: the build
// reads drawings, components and sources, not data.
const maxShadowFile = 8 << 20

// shadowProject copies dir without its package.json (and without .git,
// node_modules and files over maxShadowFile; links stay links) to a new temporary directory,
// and returns it with the cleanup to call.
func shadowProject(dir string) (string, func(), error) {
	tmp, err := os.MkdirTemp("", "naut-hmi-*")
	if err != nil {
		return "", nil, err
	}
	if real, err := filepath.EvalSymlinks(tmp); err == nil {
		tmp = real // as the bundler names the files in it
	}
	err = walkroot.Dir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		if rel == "." {
			return nil
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return os.MkdirAll(filepath.Join(tmp, rel), 0o755)
		}
		if d.Type()&fs.ModeSymlink != 0 && rel != "package.json" && d.Name() != ".git" && d.Name() != "node_modules" {
			copyLink(dir, tmp, rel)
			return nil
		}
		if !d.Type().IsRegular() || (rel == "package.json") {
			return nil
		}
		if fi, err := d.Info(); err != nil || fi.Size() > maxShadowFile {
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		return os.WriteFile(filepath.Join(tmp, rel), raw, 0o644)
	})
	if err != nil {
		os.RemoveAll(tmp)
		return "", nil, err
	}
	return tmp, func() { os.RemoveAll(tmp) }, nil
}

// copyLink makes the link rel of dir in tmp too, so that the build judges it as
// it does in the project: one to a place in the project leads to its copy, any
// other to where it led. Where links cannot be made there is none.
func copyLink(dir, tmp, rel string) {
	to := filepath.Join(dir, rel) // a link to nothing still leads to nothing
	if real, err := filepath.EvalSymlinks(to); err == nil {
		to = real
		if root, err := filepath.EvalSymlinks(dir); err == nil && within(root, real) {
			in, _ := filepath.Rel(root, real)
			to = filepath.Join(tmp, in)
		}
	}
	_ = os.Symlink(to, filepath.Join(tmp, rel))
}

// withProjectPackageJSON runs build with a project whose package.json cannot
// trip the bundler. An invalid one is a single *Error. An empty one in a
// generated (no app) build is set aside: the build runs on a shadow copy,
// its messages name the real paths again, and the result carries a note.
// An empty one in an app's own root is that app's file to fix: one error.
func withProjectPackageJSON(o Options, build func(Options) (*Result, error)) (*Result, error) {
	dir := o.Project
	if o.App != "" {
		dir = o.App
	}
	if dir == "" {
		return build(o)
	}
	if linkedOut(filepath.Join(dir, "package.json"), func(p string) bool { return o.inside(p, "") }) {
		return build(o) // not the project's to quote; the bundler's own word on it is not shown
	}
	switch state, msg := packageJSON(dir); state {
	case "invalid":
		return nil, &Error{Messages: []string{msg}}
	case "empty":
		if o.App != "" {
			return nil, &Error{Messages: []string{"package.json:1:1: the app's package.json is empty: write {} or remove it"}}
		}
		shadow, cleanup, err := shadowProject(dir)
		if err != nil {
			return nil, err
		}
		defer cleanup()
		so := o
		so.Project = shadow
		res, err := build(so)
		back := func(s string) string { return strings.ReplaceAll(s, shadow, dir) }
		if err != nil {
			var be *Error
			if errors.As(err, &be) {
				for i, m := range be.Messages {
					be.Messages[i] = back(m)
				}
			}
			return nil, err
		}
		for i, w := range res.Warnings {
			res.Warnings[i] = back(w)
		}
		res.Notes = append(res.Notes, EmptyPackageJSONNote)
		return res, nil
	}
	return build(o)
}
