package writer

import (
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/lang/ld"
	"github.com/joyautomation/nautilus/logix/pragma"
)

// ONSStorageShared is the rest of logix/ons-storage, across the program
// files of one project: the storage bit an @logix ONS marker names, when
// it is a project tag (no variable of the program's own), is named by no
// other program either. An import gives each routine of a Logix program a file
// of its own, so the routine beside the one-shot's is another file; a
// contact there would read a bit nautilus never sets. Nor is such a tag an
// alias, nor what an alias names: through the alias the controller's ONS
// writes another tag, or a reader sees the bit by another name. files
// maps a path to its source (the project's program files, any language);
// aliases maps an alias tag to what it names (the manifest's alias:); libs
// maps a path to the library sources its program compiles against (a
// program in a subfolder sees other ones than the root's); the result holds
// the refusals of each ladder file, by path. A file that does not read is
// left to its own check.
func ONSStorageShared(files map[string]string, aliases map[string]string, libs map[string][]string) map[string][]Diag {
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	models := map[string]*ld.Model{}
	for _, p := range paths {
		if Language(p) == "ld" {
			if m, err := ld.Graph(files[p], libs[p]...); err == nil {
				models[p] = m
			}
		}
	}
	out := map[string][]Diag{}
	for _, p := range paths {
		m := models[p]
		if m == nil {
			continue
		}
		for _, r := range m.Rungs {
			if r.POU != "" {
				continue // a block's storage is its own local
			}
			for _, s := range pragma.OneShots(r.Comment) {
				if s.Instr != "ONS" || local(m.Vars, s.Storage) {
					continue
				}
				if why := AliasedStorage(aliases, s.Storage); why != "" {
					out[p] = append(out[p], Diag{Rule: ruleONSStorage, Line: r.Line, Rung: r.Name,
						Message: "@logix ONS " + s.Edge + "=" + s.Storage + ": " + why + ": nautilus never writes an ONS's storage bit, so the controller and nautilus would part; give the one-shot a bit nothing else names, or drop the marker"})
					continue
				}
				for _, q := range paths {
					if q == p {
						continue
					}
					if where := namedInProgram(q, files[q], models[q], s.Storage); where != "" {
						out[p] = append(out[p], Diag{Rule: ruleONSStorage, Line: r.Line, Rung: r.Name,
							Message: "@logix ONS " + s.Edge + "=" + s.Storage + ": " + where + " also names " + s.Storage + ": nautilus never writes an ONS's storage bit, so the controller and nautilus would part; give the one-shot a bit nothing else names, or drop the marker"})
						break
					}
				}
			}
		}
	}
	return out
}

// AliasedStorage says why an alias stands in the way of st, "" when none
// does: st's tag is an alias (the ONS would write what it names), or an
// alias names st (a reader of the alias reads the bit).
func AliasedStorage(aliases map[string]string, st string) string {
	root := refRoot(norm(st))
	names := namer(st)
	for _, a := range slices.Sorted(maps.Keys(aliases)) {
		switch {
		case norm(a) == root:
			return refRoot(st) + " is an alias of " + aliases[a]
		case names(aliases[a]):
			return "the alias " + a + " names " + st
		}
	}
	return ""
}

// local says whether the program of a ladder file has a variable of its
// own named as st's tag: one it does not take VAR_EXTERNAL, which is
// another tag than the project's.
func local(vars []ld.VarDecl, st string) bool {
	root := refRoot(norm(st))
	for _, v := range vars {
		if v.POU == "" && !strings.EqualFold(v.Section, "VAR_EXTERNAL") && norm(v.Name) == root {
			return true
		}
	}
	return false
}

// namedInProgram says where the program of another file names st, ""
// for nowhere or when it has a variable of its own of that name (another
// tag). A ladder file is read as the
// writer reads one; another language by its text, outside comments,
// strings and declarations.
func namedInProgram(path, src string, m *ld.Model, st string) string {
	if m != nil {
		if local(m.Vars, st) {
			return ""
		}
		if w := onsNamed(m, ld.Rung{Line: -1}, st); w != "" {
			return "in " + path + ", " + w
		}
		return ""
	}
	if Language(path) == "" {
		return ""
	}
	text := stComment.ReplaceAllString(src, " ")
	root := refRoot(norm(st))
	decl := regexp.MustCompile(`(?i)(^|[\s;,])` + regexp.QuoteMeta(root) + `\s*[:,]`)
	for _, blk := range varBlock.FindAllStringSubmatch(text, -1) {
		if !strings.EqualFold(blk[1], "VAR_EXTERNAL") && decl.MatchString(blk[2]) {
			return ""
		}
	}
	if namer(st)(varBlock.ReplaceAllString(text, " ")) {
		return path
	}
	return ""
}

var (
	// stComment is a comment or a string of ST or FBD text.
	stComment = regexp.MustCompile(`(?s)\(\*.*?\*\)|//[^\n]*|'[^'\n]*'|"[^"\n]*"`)
	// varBlock is a declaration block: its keyword and its body.
	varBlock = regexp.MustCompile(`(?is)\b(VAR(?:_[A-Z]+)?)\b(?:\s+(?:RETAIN|CONSTANT|PERSISTENT))*(.*?)\bEND_VAR\b`)
)
