package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/joyautomation/nautilus/devbind"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/internal/stproject"
)

// portOutText is what naut check (and the migrate report) say of a free
// port's raw process data out written in members mode.
func portOutText(p devbind.PortOutPath) string {
	return fmt.Sprintf("%s: in device-commands: members a port's process data out is written only by its port device; give port %d a ports: entry, or keep device-commands: tags", p.Path, p.Port)
}

// portOutFinding is one place a project names a port's process data out as
// its master's command.
type portOutFinding struct{ at, text string }

// portOutWrites finds, in the project's data files (YAML and JSON among the
// files naut devices migrate reads: screens, mimics, suites), each use of a
// path PortOutPaths lists. Sources are told where they fail to compile
// (portOutInSource).
func portOutWrites(dir string, ds *devbind.Set) []portOutFinding {
	paths := ds.PortOutPaths()
	if len(paths) == 0 {
		return nil
	}
	files, _, err := migratable(dir, nil, nil)
	if err != nil {
		return nil
	}
	var out []portOutFinding
	for _, f := range files {
		switch strings.ToLower(filepath.Ext(f.path)) {
		case ".yaml", ".yml", ".json":
		default:
			continue
		}
		raw, err := os.ReadFile(f.path)
		if err != nil {
			continue
		}
		out = append(out, portOutIn(f.path, string(raw), paths)...)
	}
	return out
}

// portOutInSource is portOutWrites for one source file that did not
// compile: the fix beside the compiler's "no such member". Its project's
// manifest is read once per root.
func portOutInSource(file, src string, cache map[string][]devbind.PortOutPath) []portOutFinding {
	root := stproject.ProjectRoot(file)
	paths, ok := cache[root]
	if !ok {
		if m, err := project.ReadManifest(os.DirFS(root), ""); err == nil {
			paths = m.DeviceSet().PortOutPaths()
		}
		cache[root] = paths
	}
	return portOutIn(file, src, paths)
}

// portOutIn finds each path in src as a whole word in any case (IEC
// identifiers are case-insensitive).
func portOutIn(file, src string, paths []devbind.PortOutPath) []portOutFinding {
	low := strings.ToLower(src)
	var out []portOutFinding
	for _, p := range paths {
		needle := strings.ToLower(p.Path)
		for i := 0; ; {
			j := strings.Index(low[i:], needle)
			if j < 0 {
				break
			}
			at := i + j
			if wordAt(src, at, len(needle)) {
				out = append(out, portOutFinding{at: fmt.Sprintf("%s:%d", file, strings.Count(src[:at], "\n")+1), text: portOutText(p)})
			}
			i = at + len(needle)
		}
	}
	return out
}
