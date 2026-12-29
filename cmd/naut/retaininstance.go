package main

// A global block instance is saved only when its tag is retained (retain:
// true, or VAR_GLOBAL RETAIN), whatever its block declares: the VAR RETAIN of
// a local instance is kept with its program, a global one belongs to none.
// runtime/globalinst_unretained_test.go shows the loss.

import (
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/internal/stproject"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/lang/lint"
	"github.com/joyautomation/nautilus/lang/st"
	"github.com/joyautomation/nautilus/runtime"
)

// checkRetainInstances warns, at each block's VAR RETAIN, of the global
// instances whose values there a restart loses. Only with a retain: section
// (without one retain/unkept says it) and only on naut's own target: a vendor
// controller keeps what its own rules say.
func checkRetainInstances(proj *project.Project, rt *runtime.Runtime, dir, manifestName, target string) (warns int) {
	if proj.Retain == nil || target != "" {
		return 0
	}
	lost := map[string][]string{} // block name (folded) -> instance names
	for _, name := range rt.GlobalInstances() {
		kept := slices.ContainsFunc(proj.Runtime.Tags, func(d runtime.TagDef) bool {
			return ir.SameName(d.Name, name) && d.Retain
		})
		v, err := rt.Tags().ReadGlobal(name)
		if kept || err != nil || v.FB == nil || v.FB.Def.KeepsTime() {
			continue // a timer is not kept, retained or not
		}
		blocks := map[string]bool{}
		retainingBlocks(v.FB.Def, blocks)
		for b := range blocks {
			lost[b] = append(lost[b], name)
		}
	}
	if len(lost) == 0 {
		return 0
	}
	fsys := project.DirFS(dir)
	m, err := project.ReadManifest(fsys, manifestName)
	if err != nil {
		return 0
	}
	for _, f := range retainSources(fsys, m) {
		raw, err := fs.ReadFile(fsys, f)
		if err != nil {
			continue
		}
		allows := lint.TargetAllows(string(raw))
		toks := st.Lex(string(raw))
		block := ""
		for i := range toks {
			switch {
			case toks[i].Type == st.TokenFunctionBlock && i+1 < len(toks):
				block = strings.ToLower(toks[i+1].Literal)
			case toks[i].Type == st.TokenEndFunctionBlock:
				block = ""
			case toks[i].Type == st.TokenRetain && i > 0 && toks[i-1].Type != st.TokenConstant && len(lost[block]) > 0:
				kw := toks[i-1]
				names := lost[block]
				delete(lost, block) // once, at the block's first
				if slices.ContainsFunc(allows, func(a lint.TargetAllow) bool { return a.Covers("retain/global-instance-unkept", kw.Line) }) {
					continue
				}
				warns++
				emit(Diag{File: filepath.Join(dir, filepath.FromSlash(f)), Line: kw.Line, Col: kw.Col, Sev: sevWarning, ID: "retain/global-instance-unkept", ShowID: true,
					Msg: "VAR RETAIN is kept by nothing for " + plural(len(names), "global instance") + " (" + strings.Join(names, ", ") + ")" +
						", which the project does not retain, so these variables start over on every restart; add `retain: true` to the tag (or declare it under VAR_GLOBAL RETAIN), which keeps its variables (timers and PIDs still start over, and an array of blocks keeps only its blocks' VAR RETAIN)"})
			}
		}
	}
	return warns
}

// retainSources is the files a project's VAR RETAIN may be written in.
func retainSources(fsys fs.FS, m *project.Manifest) []string {
	var files []string
	for _, t := range m.Tasks {
		files = append(files, path.Clean(t.Program))
	}
	stLibs, graphical, err := stproject.LibraryPaths(fsys)
	if err == nil {
		files = append(files, append(stLibs, graphical...)...)
	}
	slices.Sort(files)
	return slices.DeleteFunc(slices.Compact(files), func(f string) bool { return strings.EqualFold(path.Ext(f), ".l5x") })
}

// retainingBlocks adds to out the name (folded) of d, and of every block it
// holds, that declares VAR RETAIN.
func retainingBlocks(d *ir.FBDef, out map[string]bool) {
	var walk func(t *ir.Type)
	walk = func(t *ir.Type) {
		switch {
		case t == nil:
		case t.Kind == ir.TypeFB && t.FB != nil:
			retainingBlocks(t.FB, out)
		case t.Kind == ir.TypeArray:
			walk(t.Elem)
		case t.Kind == ir.TypeStruct && t.Struct != nil:
			for _, f := range t.Struct.Fields {
				walk(f.Type)
			}
		}
	}
	for _, s := range slices.Concat(d.Inputs, d.Outputs, d.Internals) { // an in-out holds nothing of its own
		if s.Retain && keptWhole(s.Type) {
			out[strings.ToLower(d.Name)] = true
		}
		walk(s.Type)
	}
}

// keptWhole reports whether a retained variable of type t has anything saved
// as it is: not a timer, and not an array of blocks, which keeps only what
// its blocks declare VAR RETAIN (the walk above finds those).
func keptWhole(t *ir.Type) bool {
	switch {
	case t == nil:
		return false
	case t.Kind == ir.TypeFB:
		return t.FB != nil && !t.FB.KeepsTime()
	case t.Kind == ir.TypeArray:
		return t.Elem != nil && t.Elem.Kind != ir.TypeFB && keptWhole(t.Elem)
	case t.Kind == ir.TypeStruct && t.Struct != nil:
		return slices.ContainsFunc(t.Struct.Fields, func(f ir.StructField) bool { return keptWhole(f.Type) })
	}
	return true
}
