package project

import (
	"fmt"
	"io/fs"
	"path"
	"strings"

	"github.com/joyautomation/nautilus/internal/stproject"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/lang/st"
	"github.com/joyautomation/nautilus/runtime"
)

// Sources returns every task's composed program source — libraries joined
// ahead of the program file, exactly as Load hands them to runtime.New —
// keyed by the task names Load would assign (runtime.MainTaskName for the
// first task, then the manifest's name or the program file's basename).
//
// It exists so program activation composes the past the way boot composes
// the present: pointed at a snapshot FS of the project at some commit, it
// yields per-task sources the server can warm-swap 1:1 against the running
// resource. Only sources are read — no driver construction, no compile —
// so it also works on manifests whose commit predates a driver the running
// binary has.
func Sources(fsys fs.FS, name string) (map[string]string, error) {
	m, err := ReadManifest(fsys, name)
	if err != nil {
		return nil, err
	}
	if len(m.Tasks) == 0 {
		return nil, fmt.Errorf("%s: at least one task (a program file) is required", ManifestName)
	}
	libs, err := libraries(fsys)
	if err != nil {
		return nil, err
	}
	compose := func(src string) string {
		if len(libs) > 0 {
			return stproject.Join(libs, src)
		}
		return src
	}

	out := make(map[string]string, len(m.Tasks))
	for i, t := range m.Tasks {
		if t.Program == "" {
			return nil, fmt.Errorf("%s: every task needs a program file", ManifestName)
		}
		src, err := fs.ReadFile(fsys, path.Clean(t.Program))
		if err != nil {
			return nil, fmt.Errorf("task program %q: %w", t.Program, err)
		}
		if !hasProgramDecl(src) {
			return nil, fmt.Errorf("%s has no PROGRAM declaration", t.Program)
		}
		taskName := runtime.MainTaskName
		if i > 0 {
			taskName = t.Name
			if taskName == "" {
				taskName = strings.TrimSuffix(path.Base(t.Program), path.Ext(t.Program))
			}
		}
		out[taskName] = compose(string(src))
	}
	return out, nil
}

// LogicFiles is the set of the project's files that are logic, which an
// activation may swap (Sources composes them): every task's program file
// and every library (the .st, .ld and .fbd files in the root and under
// lib/), by project-relative path. Any other file, an activation compares
// and refuses if it changed.
func LogicFiles(fsys fs.FS, name string) (map[string]bool, error) {
	m, err := ReadManifest(fsys, name)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, t := range m.Tasks {
		if t.Program != "" {
			out[path.Clean(t.Program)] = true
		}
	}
	st, graphical, err := stproject.LibraryPaths(fsys)
	if err != nil {
		return nil, err
	}
	for _, p := range append(st, graphical...) {
		out[p] = true
	}
	return out, nil
}

// FileGlobal is a tag a library's file-level VAR_GLOBAL block declares:
// the file it is in and its declaration (type, RETAIN).
type FileGlobal struct {
	File string
	Decl string
}

// FileGlobals is every tag the project's libraries declare in file-level
// VAR_GLOBAL blocks, by name key: what Load makes of them (gvlTags). A
// constant is none: it is no tag.
func FileGlobals(fsys fs.FS) (map[string]FileGlobal, error) {
	libs, err := stproject.Libraries(fsys, nil)
	if err != nil {
		return nil, err
	}
	out := map[string]FileGlobal{}
	for _, l := range libs {
		prog, err := st.Parse(l.ST)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", l.Path, err)
		}
		for _, g := range st.FileGlobals(prog) {
			if g.Constant {
				continue
			}
			decl := strings.ToUpper(strings.Join(strings.Fields(g.Datatype), " "))
			if g.Retain {
				decl += " RETAIN"
			}
			out[ir.NameKey(g.Name)] = FileGlobal{File: l.Path, Decl: decl}
		}
	}
	return out, nil
}
