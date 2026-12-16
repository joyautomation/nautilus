package main

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"

	"github.com/joyautomation/nautilus/internal/project"
	"gopkg.in/yaml.v3"
)

// manifestRef is one file a manifest names, with where the name sits.
type manifestRef struct {
	key       string // "tasks[].program", "tag-files" or "alarm-files"
	path      string // as written, relative to the project directory
	line, col int
	program   bool // a task's program: it must be compiled, not only exist
}

// manifestRefs lists every program, tag file and alarm file the manifest at
// dir names, read from the YAML itself so it works when the rest of the
// manifest does not load. A manifest that does not parse names nothing here:
// the load reports it.
func manifestRefs(dir, manifestName string) []manifestRef {
	raw, err := readNamed(dir, manifestLabel(manifestName))
	if err != nil {
		return nil
	}
	var doc yaml.Node
	if yaml.Unmarshal(raw, &doc) != nil || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil
	}
	var out []manifestRef
	top := doc.Content[0].Content
	for i := 0; i+1 < len(top); i += 2 {
		seq := top[i+1]
		if seq.Kind != yaml.SequenceNode {
			continue
		}
		switch top[i].Value {
		case "tasks":
			for _, t := range seq.Content {
				if t.Kind != yaml.MappingNode {
					continue
				}
				for j := 0; j+1 < len(t.Content); j += 2 {
					if v := t.Content[j+1]; t.Content[j].Value == "program" && v.Kind == yaml.ScalarNode && v.Value != "" {
						out = append(out, manifestRef{"tasks[].program", v.Value, v.Line, v.Column, true})
					}
				}
			}
		case "tag-files", "alarm-files":
			for _, v := range seq.Content {
				if v.Kind == yaml.ScalarNode && v.Value != "" {
					out = append(out, manifestRef{top[i].Value, v.Value, v.Line, v.Column, false})
				}
			}
		}
	}
	return out
}

// checkManifestFiles is the first thing check says about a manifest: every
// program, tag file and alarm file it names must be a file inside the
// project. One that is not is an error at the manifest line that names it
// (manifest/missing-file); a clean check must mean the named files were read,
// whatever the directory walk found. It returns the errors, and the programs
// that exist, and the paths it refused (the walk may have found one, as a dangling symlink), so the caller compiles them even where the walk skips (vendor/).
func checkManifestFiles(dir, manifestName string) (errs int, programs, refused []string) {
	loc := newManifestLoc(dir, manifestName)
	for _, r := range manifestRefs(dir, manifestName) {
		clean := path.Clean(filepath.ToSlash(r.path))
		full := filepath.Join(dir, filepath.FromSlash(clean))
		var problem string
		if !fs.ValidPath(clean) {
			problem = "is outside the project"
		} else if project.SimPath(dir, clean) != nil {
			problem = "is in node_modules or .git, which sim-only does not read"
		} else if st, err := os.Stat(full); err != nil {
			problem = "does not exist"
		} else if st.IsDir() {
			problem = "is a directory, not a file"
		}
		if problem != "" {
			errs++
			refused = append(refused, full)
			emit(Diag{File: loc.file, Line: r.line, Col: r.col, Sev: sevError, ID: "manifest/missing-file",
				Msg: r.key + " names " + quote(r.path) + ", which " + problem})
			continue
		}
		if r.program {
			programs = append(programs, full)
		}
	}
	return errs, programs, refused
}

func quote(s string) string { return `"` + s + `"` }
