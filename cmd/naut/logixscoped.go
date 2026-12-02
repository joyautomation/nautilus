package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/internal/stproject"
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
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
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
