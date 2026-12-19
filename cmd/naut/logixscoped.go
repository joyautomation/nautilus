package main

import (
	"errors"
	"fmt"
	"github.com/joyautomation/nautilus/internal/walkroot"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/internal/stproject"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/writer"
)

// undeclaredControllerScoped is each target.logix.controller-scoped entry
// that no program file of the project in dir declares as a VAR. Each
// routine's writer leaves alone an entry it does not declare (the list is
// the project's, #1665), so the project is where a mistyped or stale entry
// is caught: `naut check --target logix` and the deploy refuse it by name.
// A program file that does not parse confirms nothing (its own error is
// reported where it is checked).
func undeclaredControllerScoped(dir string, m *project.Manifest) []string {
	if m == nil || m.Target == nil || m.Target.Logix == nil || len(m.Target.Logix.ControllerScoped) == 0 {
		return nil
	}
	vars := map[string]bool{}
	_ = walkroot.Dir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if path != dir && (strings.HasPrefix(name, ".") || name == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if writer.Language(path) == "" {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil || !stproject.DeclaresProgram(string(src)) {
			return nil
		}
		_, libs, _ := stproject.PreludeSources(path, nil)
		decls, err := writer.ProgramVars(path, string(src), libs...)
		if err != nil {
			return nil
		}
		for name, section := range decls {
			if section == "VAR" {
				vars[name] = true
			}
		}
		return nil
	})
	var out []string
	for _, cs := range m.Target.Logix.ControllerScoped {
		if !vars[strings.ToLower(cs.Name)] {
			out = append(out, cs.Name)
		}
	}
	return out
}

// undeclaredScopedMessage names an entry no program declares, and the fix.
func undeclaredScopedMessage(name string) string {
	return "target.logix.controller-scoped names " + name + ", which no program in the project declares as a VAR; declare it VAR in the program that uses it, or remove the entry"
}

// logixRecordProblems is what is wrong with target.logix.programs in the
// project in dir: the record against the manifest (ProgramProblems), and a
// name two routines of one Logix program would both give a program tag. A
// VAR declared in two of a program's files is two instances in nautilus and
// would be one tag in Logix, and a VAR named like one of the program's own
// tags (logix: { program: P }) would be that tag too: refused by name,
// never merged. A file that does not read or parse adds nothing here (its
// own error is reported where it is checked).
func logixRecordProblems(dir string, m *project.Manifest) []string {
	if m == nil || m.Target == nil || m.Target.Logix == nil {
		return nil
	}
	tgt := m.Target.Logix
	out := tgt.ProgramProblems(m.Tasks, m.Tags)
	for _, rp := range tgt.Programs {
		owner := map[string]string{} // lower-case program tag -> where it comes from
		for _, t := range m.Tags {
			if t.Logix != nil && strings.EqualFold(t.Logix.Program, rp.Name) {
				if own, ok := project.ProgramTagName(t.Name, rp.Name); ok {
					owner[strings.ToLower(own)] = "tag " + t.Name
				}
			}
		}
		for _, rr := range rp.Routines {
			path := filepath.Join(dir, filepath.FromSlash(rr.File))
			src, err := readNamed(dir, rr.File)
			if err != nil {
				out = append(out, fmt.Sprintf("target.logix.programs: program %s: routine %s's file %s does not read (%v): restore it, or remove the routine from the record", rp.Name, rr.Name, rr.File, errors.Unwrap(err)))
				continue
			}
			_, libs, _ := stproject.PreludeSources(path, nil)
			vars, err := writer.ProgramVars(path, string(src), libs...)
			if err != nil {
				continue
			}
			names := make([]string, 0, len(vars))
			for name, section := range vars {
				if section == "VAR" {
					names = append(names, name)
				}
			}
			sort.Strings(names)
			for _, name := range names {
				key := strings.ToLower(l5x.LogixName(name)) // retain_ is the controller's retain
				if prev, taken := owner[key]; taken {
					out = append(out, fmt.Sprintf("target.logix.programs: program %s: %s declares VAR %s, which %s already gives the program: one Logix program has one scope, so rename one of them", rp.Name, rr.File, name, prev))
					continue
				}
				owner[key] = rr.File
			}
		}
	}
	return append(out, logixUnrecordedFiles(dir, m)...)
}

// logixUnrecordedFiles are the program files the import named as a recorded
// program's routines (<Program>_<Routine>) that neither a task nor the record
// names: a routine dropped from the record while its file stayed, which a
// write-back would lose without a word.
func logixUnrecordedFiles(dir string, m *project.Manifest) []string {
	tgt := m.Target.Logix
	if len(tgt.Programs) == 0 {
		return nil
	}
	named := map[string]bool{}
	for _, tk := range m.Tasks {
		named[strings.ToLower(path.Clean(filepath.ToSlash(tk.Program)))] = true
	}
	for _, rp := range tgt.Programs {
		for _, rr := range rp.Routines {
			named[strings.ToLower(path.Clean(rr.File))] = true
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		name := e.Name()
		ext := strings.ToLower(filepath.Ext(name))
		if e.IsDir() || (ext != ".ld" && ext != ".st" && ext != ".fbd") || named[strings.ToLower(name)] {
			continue
		}
		for _, rp := range tgt.Programs {
			if strings.HasPrefix(strings.ToLower(name), strings.ToLower(rp.Name)+"_") {
				out = append(out, fmt.Sprintf("target.logix.programs: program %s: file %s is in no task and not in the record, so a write-back would leave it out; add it to the program's routines (unscheduled: true if nothing calls it), or delete the file", rp.Name, name))
				break
			}
		}
	}
	return out
}
