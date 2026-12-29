package main

// retain: true and VAR RETAIN keep nothing without a retain: section: the
// section is the only thing that names a store. A tag file's
// or the manifest's retain: true says what the project wants and is an error;
// VAR RETAIN in code may come with a shared block, so it is a warning.

import (
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/internal/stproject"
	"github.com/joyautomation/nautilus/lang/lint"
	"github.com/joyautomation/nautilus/lang/st"
)

// checkRetainStore is naut check's pass for a project with no retain:
// section. A Logix controller keeps every tag's value itself. A Siemens CPU
// keeps what the writer marks RETAIN: a program's VAR RETAIN, and nothing
// else without the section.
func checkRetainStore(loc manifestLoc, dir, manifestName, target string) (errs, warns int) {
	fsys := project.DirFS(dir)
	m, err := project.ReadManifest(fsys, manifestName)
	if err != nil || m.Retain != nil || target == "logix" {
		return 0, 0
	}
	const fix = "add `retain: {}` to %s, which keeps them in retain.json"
	var tags []string
	for _, t := range m.Tags {
		if t.Retain {
			tags = append(tags, t.Name)
		}
	}
	if len(tags) > 0 {
		errs++
		def(loc.file, "retain/no-store", "tags with retain: true (%s) are kept by nothing: the project has no retain: section, so each starts from its initial value on every restart; "+fix, strings.Join(tags, ", "), filepath.Base(loc.file))
	}
	var files []string
	for _, t := range m.Tasks {
		files = append(files, path.Clean(t.Program))
	}
	stLibs, graphical, err := stproject.LibraryPaths(fsys)
	if err == nil {
		files = append(files, append(stLibs, graphical...)...)
	}
	slices.Sort(files)
	for _, f := range slices.Compact(files) {
		raw, err := fs.ReadFile(fsys, f)
		if err != nil || strings.EqualFold(path.Ext(f), ".l5x") {
			continue
		}
		allows := lint.TargetAllows(string(raw))
		toks := st.Lex(string(raw))
		inBlock := false
		for i := range toks {
			switch toks[i].Type {
			case st.TokenFunctionBlock:
				inBlock = true
			case st.TokenEndFunctionBlock:
				inBlock = false
			}
			if i == 0 || toks[i].Type != st.TokenRetain {
				continue
			}
			kw := toks[i-1]
			if kw.Type != st.TokenVarGlobal && (kw.Type != st.TokenVar || target == "siemens") {
				continue
			}
			if slices.ContainsFunc(allows, func(a lint.TargetAllow) bool { return a.Covers("retain/unkept", kw.Line) }) {
				continue
			}
			warns++
			msg := "VAR RETAIN is kept by nothing: the project has no retain: section, so these variables start over on every restart; add `retain: {}` to " + filepath.Base(loc.file) + ", which keeps them in retain.json"
			// with a store, a block's VAR RETAIN is kept in every instance in a
			// program; a global instance is saved only when it is retained itself
			if inBlock && kw.Type == st.TokenVar {
				msg = "VAR RETAIN in a function block is kept by nothing: the project has no retain: section; add `retain: {}` to " + filepath.Base(loc.file) + ", which keeps them for every instance in a program; a global instance also needs `retain: true` on its tag"
			}
			emit(Diag{File: filepath.Join(dir, filepath.FromSlash(f)), Line: kw.Line, Col: kw.Col, Sev: sevWarning, ID: "retain/unkept", ShowID: true, Msg: msg})
		}
	}
	return errs, warns
}
