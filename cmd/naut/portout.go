package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/joyautomation/nautilus/devbind"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/internal/stproject"
	"github.com/joyautomation/nautilus/lang/st"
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
		src := string(raw)
		if ext := strings.ToLower(filepath.Ext(f.path)); ext == ".yaml" || ext == ".yml" {
			src = blankYAMLComments(src) // a comment that names a path is no write
		}
		out = append(out, portOutIn(f.path, src, paths)...)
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
		if m, err := project.ReadManifest(project.DirFS(root), ""); err == nil && m.DeviceSet().Members() {
			paths = m.DeviceSet().PortOutPaths()
		}
		cache[root] = paths
	}
	return portOutIn(file, src, paths)
}

// portOutIn finds each path in src as a whole word in any case (IEC
// identifiers are case-insensitive).
func portOutIn(file, src string, paths []devbind.PortOutPath) []portOutFinding {
	var out []portOutFinding
	for _, p := range paths {
		for _, at := range wordsAt(file, src, p.Path) {
			out = append(out, portOutFinding{at: at, text: portOutText(p)})
		}
	}
	return out
}

// wordsAt is where word stands in src as a whole word in any case, as
// file:line.
func wordsAt(file, src, word string) []string {
	low, needle := strings.ToLower(src), strings.ToLower(word)
	var out []string
	for i := 0; ; {
		j := strings.Index(low[i:], needle)
		if j < 0 {
			break
		}
		at := i + j
		if wordAt(src, at, len(needle)) {
			out = append(out, fmt.Sprintf("%s:%d", file, strings.Count(src[:at], "\n")+1))
		}
		i = at + len(needle)
	}
	return out
}

// twinWrites finds, in a tags-mode project's sources and data files (YAML
// comments left out), each use of a twin's command tag (#1550): a writable
// point of a port that has a device, other than the pd-out the gate drives.
// The tag stays declared, so the project loads, but its writes never reach
// the master; naut check warns with the fix.
func twinWrites(dir string, ds *devbind.Set) []portOutFinding {
	twins := ds.TwinTags()
	if len(twins) == 0 {
		return nil
	}
	files, _, err := migratable(dir, nil, nil)
	if err != nil {
		return nil
	}
	var out []portOutFinding
	for _, f := range files {
		ext := strings.ToLower(filepath.Ext(f.path))
		st := ext == ".st"
		switch ext {
		case ".st", ".ld", ".fbd", ".sfc", ".yaml", ".yml", ".json":
		default:
			continue // notes and pages name tags without writing them
		}
		raw, err := os.ReadFile(f.path)
		if err != nil {
			continue
		}
		src := string(raw)
		switch {
		case st:
			src = blankSTComments(src)
		case ext == ".yaml" || ext == ".yml":
			src = blankYAMLComments(src)
		}
		for _, tw := range twins {
			for _, at := range wordsAt(f.path, src, tw.Tag) {
				if st && !assignedAt(src, at, tw.Tag) {
					continue // ST: a read is no write
				}
				out = append(out, portOutFinding{at: at, text: devbind.TwinText(tw.Tag, tw.Port, tw.Master, tw.Num)})
			}
		}
	}
	return out
}

// assignedAt reports whether the use of word at the file:line at is written
// on that line: the target of an assignment (word := or a bit of it,
// word.3 :=) or a function block's output bound to it (=> word).
func assignedAt(src, at, word string) bool {
	line := 0
	if i := strings.LastIndexByte(at, ':'); i >= 0 {
		fmt.Sscan(at[i+1:], &line)
	}
	lines := strings.Split(src, "\n")
	if line < 1 || line > len(lines) {
		return false
	}
	l, w := strings.ToLower(lines[line-1]), strings.ToLower(word)
	for i := 0; ; {
		j := strings.Index(l[i:], w)
		if j < 0 {
			return false
		}
		k := i + j + len(w)
		if wordAt(lines[line-1], i+j, len(w)) {
			rest := l[k:]
			if strings.HasPrefix(rest, ".") { // a bit: word.3
				rest = strings.TrimLeft(rest[1:], "0123456789")
			}
			if strings.HasPrefix(strings.TrimLeft(rest, " \t"), ":=") || strings.HasSuffix(strings.TrimRight(l[:i+j], " \t"), "=>") {
				return true
			}
		}
		i = k
	}
}

// blankSTComments turns ST comments ((* *), /* */ and //) into spaces, keeping
// each line's length and the line breaks.
func blankSTComments(src string) string {
	b := []byte(src)
	for i := 0; i < len(b); i++ {
		switch {
		case st.BlockCommentOpens(src, i):
			// (* … *) (nested) or /* … */, as lang/st reads them.
			end, _ := st.BlockCommentEnd(src, i)
			for ; i < end; i++ {
				if b[i] != '\n' {
					b[i] = ' '
				}
			}
			i--
		case b[i] == '/' && i+1 < len(b) && b[i+1] == '/':
			for ; i < len(b) && b[i] != '\n'; i++ {
				b[i] = ' '
			}
		case b[i] == '\'':
			for i++; i < len(b) && b[i] != '\'' && b[i] != '\n'; i++ {
			}
		}
	}
	return string(b)
}

// blankYAMLComments turns every YAML comment into spaces, keeping each line's
// length: a # at a line's start or after whitespace, outside quotes, to the
// end of its line.
func blankYAMLComments(src string) string {
	b := []byte(src)
	var quote byte
	for i := 0; i < len(b); i++ {
		c := b[i]
		switch {
		case c == '\n':
			quote = 0
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
		case c == '#' && (i == 0 || b[i-1] == ' ' || b[i-1] == '\t' || b[i-1] == '\n'):
			for ; i < len(b) && b[i] != '\n'; i++ {
				b[i] = ' '
			}
			i--
		}
	}
	return string(b)
}

// portOutUses finds, in a tags-mode project about to move to members mode,
// each use of a port's process data out under its command tag
// (<Master>_<point>), told in naut check's words.
func portOutUses(files []projectFile, paths []devbind.PortOutPath) []portOutFinding {
	if len(paths) == 0 {
		return nil
	}
	tags := make([]devbind.PortOutPath, 0, len(paths))
	for _, p := range paths {
		q := p
		q.Path = strings.Replace(p.Path, ".Cmd.", "_", 1)
		tags = append(tags, q)
	}
	var out []portOutFinding
	for _, f := range files {
		raw, err := os.ReadFile(f.path)
		if err != nil {
			continue
		}
		src := string(raw)
		if ext := strings.ToLower(filepath.Ext(f.path)); ext == ".yaml" || ext == ".yml" {
			src = blankYAMLComments(src)
		}
		out = append(out, portOutIn(f.path, src, tags)...)
	}
	return out
}
