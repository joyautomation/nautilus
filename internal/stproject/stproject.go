// Package stproject defines what "the project" means when compiling one
// Structured Text file: every other file in the same directory that is a
// pure library — TYPE / FUNCTION_BLOCK / FUNCTION declarations with no
// PROGRAM — is in scope. This mirrors how a runtime composes sources (e.g. a
// generated eip_types.st concatenated with program.st), so the LSP and
// `naut check` agree with what actually runs.
//
// A library need not be Structured Text. A `.ld` or `.fbd` file with no
// PROGRAM is a library too: its FUNCTION_BLOCKs are ladder (or netlist)
// SUBROUTINES, transpiled to ST on the way into the prelude so everything
// downstream sees ordinary blocks. That is what lets a program call a
// ladder-written block — the IEC answer to a JSR.
//
// COMPOSITION ORDER, which matters because declarations may reference one
// another across files: every `.st` library first, in file-name order, then
// every transpiled `.ld`/`.fbd` library, in file-name order. ST first
// because it is where a project's TYPE declarations live and a graphical
// block's pin may name a UDT; within a tier, name order so the composition
// is deterministic and a rebuild diffs clean. Blocks may reference each
// other in EITHER direction regardless of order — the ST front-end resolves
// every FUNCTION_BLOCK signature in the composed source before it lowers
// any body — so the order only decides what a duplicate-name collision
// reports, never whether a call resolves.
//
// Join is the single definition of that composition. The runtime (main.go),
// the LSP prelude, the VS Code online-edit download, and `naut pull` all
// route through it, so a program can be composed to send and split back apart
// losslessly — the round-trip guarantee `naut pull` relies on.
package stproject

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/devprofile"
	"github.com/joyautomation/nautilus/internal/dialect"
	"gopkg.in/yaml.v3"

	"github.com/joyautomation/nautilus/lang/fbd"
	"github.com/joyautomation/nautilus/lang/ld"
	"github.com/joyautomation/nautilus/lang/st"
)

// Join composes a project's canonical source: each library ahead of the
// program body, every library ensured to end in a newline so declarations
// never run together. Passing an empty program yields just the prelude —
// exactly the prefix SplitProgram strips.
func Join(libraries []string, program string) string {
	var b strings.Builder
	for _, lib := range libraries {
		b.WriteString(lib)
		if !strings.HasSuffix(lib, "\n") {
			b.WriteByte('\n')
		}
	}
	b.WriteString(program)
	return b.String()
}

// SplitProgram recovers the program body from composed source given the
// prelude that Join placed ahead of it — the inverse of Join for a known
// prelude. It tolerates a trailing-newline difference at the seam (a hand
// composition that added one); anything more divergent means the composed
// source's libraries don't match this project, and ok is false.
func SplitProgram(composed, prelude string) (program string, ok bool) {
	if strings.HasPrefix(composed, prelude) {
		return composed[len(prelude):], true
	}
	trimmed := strings.TrimRight(prelude, "\n")
	if trimmed != prelude && strings.HasPrefix(composed, trimmed) {
		rest := composed[len(trimmed):]
		return strings.TrimPrefix(rest, "\n"), true
	}
	return "", false
}

// Composition is a project decomposed the way the runtime composes it.
type Composition struct {
	Composed    string // Join(Libraries, ProgramBody)
	Prelude     string // Join(Libraries, "") — the SplitProgram prefix
	ProgramFile string // base name of the .st file holding the PROGRAM
	ProgramBody string // that file's source
	Libraries   []string
}

// POU extracts the `PROGRAM <Name>` POU name from IEC source, "" if none.
// On a multi-task controller the POU name is a program's identity — pull
// and online edits match programs to files by it.
//
// It reads lexical tokens, not lines: a comment that happens to wrap onto a
// line beginning "PROGRAM is a project library…" must not name a POU "is"
// (and, in a library's prelude, give every task that name).
func POU(src string) string {
	toks := st.Lex(src)
	for i, t := range toks {
		if t.Type != st.TokenProgram {
			continue
		}
		if i+1 < len(toks) && toks[i+1].Type == st.TokenIdent {
			return toks[i+1].Literal
		}
		return ""
	}
	return ""
}

// DeclaresProgram reports whether src contains a PROGRAM declaration,
// deciding by lexical token: the word in a comment or a string does not
// count. Works on every IEC language's source — .ld and .fbd open their
// POUs with the same keywords ST does.
func DeclaresProgram(src string) bool {
	for _, t := range st.Lex(src) {
		if t.Type == st.TokenProgram {
			return true
		}
	}
	return false
}

// ProgramFile is one program file in a (possibly multi-program) project.
type ProgramFile struct {
	File string // base name
	Body string // file source
	POU  string // `PROGRAM <Name>`
}

// MultiComposition is a project decomposed task-style: shared libraries
// plus every program file, each identified by POU name — the workspace
// shape of a multi-task controller (one program file per task).
type MultiComposition struct {
	Prelude   string // Join(Libraries, "") — the SplitProgram prefix
	Libraries []string
	Programs  []ProgramFile // sorted by file name
}

// ComposeAll reads a project directory and decomposes it: the root-level
// files with a PROGRAM — .st, .fbd, .ld, or .sfc — are the programs (sorted
// by name); the PROGRAM-less .st/.ld/.fbd files in the root and anywhere
// under lib/ are the libraries shared by every program, in the order
// LibraryPaths gives. override maps a project-relative slash path (for a
// root file, just its base name) to in-editor content so unsaved buffers win
// over disk.
//
// A PROGRAM under lib/ is neither: it is skipped here, and `naut check` /
// project loading report it.
func ComposeAll(dir string, override map[string]string) (MultiComposition, error) {
	read := overrideReader(dir, override)
	var m MultiComposition
	progs, err := Programs(dir, override)
	if err != nil {
		return MultiComposition{}, err
	}
	m.Programs = progs

	stRel, gRel, err := LibraryPaths(os.DirFS(dir))
	if err != nil {
		return MultiComposition{}, err
	}
	type libFile struct{ name, src string }
	var graphical []libFile // .ld / .fbd libraries, transpiled below
	var raw []string        // every library's ORIGINAL text, for FB signatures
	for _, rel := range stRel {
		src, ok := read(rel)
		if !ok || hasProgram(src) || !IsLibrary(src) {
			continue
		}
		m.Libraries = append(m.Libraries, src)
		raw = append(raw, src)
	}
	// A PROGRAM-less .ld/.fbd is a library of graphical blocks. (A .sfc is
	// a chart, never a library: it has no declaration form.)
	for _, rel := range gRel {
		src, ok := read(rel)
		if !ok || hasProgram(src) {
			continue
		}
		graphical = append(graphical, libFile{rel, src})
		raw = append(raw, src)
	}
	// ST libraries lead; the graphical ones follow, transpiled. A file that
	// won't transpile is skipped here and reports its own error when it is
	// opened or checked — the same posture a broken .st library gets.
	for _, f := range graphical {
		stSrc, err := LibraryST(f.name, f.src, raw...)
		if err != nil {
			continue
		}
		m.Libraries = append(m.Libraries, stSrc)
	}
	m.Prelude = Join(m.Libraries, "")
	return m, nil
}

// overrideReader reads a project-relative slash path from dir, preferring
// override's in-editor content.
func overrideReader(dir string, override map[string]string) func(rel string) (string, bool) {
	return func(rel string) (string, bool) {
		if src, ok := override[rel]; ok {
			return src, true
		}
		raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			return "", false
		}
		return string(raw), true
	}
}

// Programs lists a project's program files: the root-level .st, .fbd, .ld
// and .sfc files that declare a PROGRAM, sorted by name. override is as for
// ComposeAll.
func Programs(dir string, override map[string]string) ([]ProgramFile, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	read := overrideReader(dir, override)
	var names []string
	for _, e := range entries {
		ext := strings.ToLower(filepath.Ext(e.Name()))
		if e.IsDir() || (ext != ".st" && ext != ".fbd" && ext != ".ld" && ext != ".sfc") {
			continue
		}
		names = append(names, e.Name())
	}
	sort.Strings(names)
	var out []ProgramFile
	for _, n := range names {
		if src, ok := read(n); ok && hasProgram(src) {
			out = append(out, ProgramFile{File: n, Body: src, POU: POU(src)})
		}
	}
	return out, nil
}

// Library is one project library file as it joins the prelude.
type Library struct {
	Path string // project-relative slash path (lib/motor.ld)
	ST   string // what it contributes: .st verbatim, .ld/.fbd transpiled
	// Kept: ST is the file as written, ladder text holding a rung kept as
	// Logix text (ComposeLibraries only).
	Kept bool
}

// Libraries is the runtime's library set for a project, strictly: every
// PROGRAM-less .st/.ld/.fbd file in the root and under lib/, .st verbatim in
// path order, then .ld/.fbd transpiled in path order (see the package doc).
// Unlike ComposeAll, which is forgiving because it serves an editor mid-edit,
// a library that will not transpile is an error, and so is a PROGRAM under
// lib/ — this is the composition `naut check`, `run`, `build`, `test` and
// the controller use, and silently dropping a block would fail later as
// "unknown type" in whichever program used it. Errors name the file by its
// project-relative path.
//
// override maps a project-relative slash path to in-editor content; nil
// reads fsys only.
func Libraries(fsys fs.FS, override map[string]string) ([]Library, error) {
	return libraries(fsys, override, LibraryST)
}

// ComposeLibraries is Libraries for `naut compose` alone. On a project whose
// deploy target is Logix, a ladder library that keeps a rung as Logix text
// (@logix verbatim) joins as its ladder text, as written, instead of being
// refused: the Logix writer sends that rung back unchanged, so the project
// composes. A nautilus controller refuses the composed source, naming the
// rung (runtime.Compile finds the ladder text), so what this returns is
// never run (naut compose checks that of the joined source: KeptRefused).
// The library's other errors are still errors, and with any
// other target, or none, it is Libraries.
func ComposeLibraries(fsys fs.FS, override map[string]string) ([]Library, error) {
	if !logixTarget(fsys) {
		return Libraries(fsys, override)
	}
	asWritten := map[string]bool{}
	out, err := libraries(fsys, override, func(name, src string, libs ...string) (string, error) {
		stSrc, err := LibraryST(name, src, libs...)
		var kept *ld.VerbatimError
		if !errors.As(err, &kept) || kept.Vendor != "logix" {
			return stSrc, err
		}
		// The kept rung hid whatever comes after it: compile the rest for its
		// error only. The ST it gives has a hole where the rung is and goes
		// nowhere.
		fbdSrc, _, err := ld.TranspileWithOptions(src, ld.TranspileOptions{AllowVerbatim: true}, libs...)
		if err == nil {
			_, err = fbd.TranspileLadder(fbdSrc)
		}
		if err != nil {
			return "", fmt.Errorf("%s: %w", name, err)
		}
		asWritten[name] = true
		return src, nil
	})
	for i := range out {
		out[i].Kept = asWritten[out[i].Path]
	}
	return out, err
}

// KeptRefused reports whether a nautilus controller refuses source, a
// composition with a Kept library in it: it must read it as ladder and fail
// to transpile it. A comment left open in another library can swallow the
// kept one, and the controller would then run a program without it.
func KeptRefused(source string) bool {
	if !ld.HasBlock(source) {
		return false
	}
	_, err := ld.Transpile(source)
	return err != nil
}

// logixTarget reports whether the project's manifest declares a Logix deploy
// target (target: logix:). It reads that key alone: a manifest with an
// error elsewhere is `naut check`'s, and the Logix write's, to refuse.
func logixTarget(fsys fs.FS) bool {
	raw, err := fs.ReadFile(fsys, "nautilus.yaml")
	if err != nil {
		return false
	}
	var m struct {
		Target struct {
			Logix *struct{} `yaml:"logix"`
		} `yaml:"target"`
	}
	return yaml.Unmarshal(raw, &m) == nil && m.Target.Logix != nil
}

// libraries is Libraries with the way a graphical library becomes prelude
// text.
func libraries(fsys fs.FS, override map[string]string, graphical func(name, src string, libs ...string) (string, error)) ([]Library, error) {
	stNames, gNames, err := LibraryPaths(fsys)
	if err != nil {
		return nil, err
	}
	type libFile struct{ name, src string }
	var stLibs, gLibs []libFile
	var sources []string // every library as written: a ladder file resolves its siblings' blocks
	read := func(n string) (string, bool, error) {
		src, ok := override[n]
		if !ok {
			raw, err := fs.ReadFile(fsys, n)
			if err != nil {
				return "", false, err
			}
			src = string(raw)
		}
		if DeclaresProgram(src) {
			if InLibDir(n) {
				return "", false, fmt.Errorf("%s declares a PROGRAM, but %s/ holds libraries only — "+
					"programs belong in the root and in `tasks:`", n, LibDir)
			}
			return "", false, nil
		}
		return src, true, nil
	}
	// The dialect's blocks come first: a project library may build on them.
	dl, err := dialectLibraries(fsys)
	if err != nil {
		return nil, err
	}
	for _, l := range dl {
		stLibs = append(stLibs, libFile{l.Path, l.ST})
		sources = append(sources, l.ST)
	}
	for _, n := range stNames {
		src, ok, err := read(n)
		if err != nil {
			return nil, err
		}
		if ok {
			stLibs = append(stLibs, libFile{n, src})
			sources = append(sources, src)
		}
	}
	for _, n := range gNames {
		src, ok, err := read(n)
		if err != nil {
			return nil, err
		}
		if ok {
			gLibs = append(gLibs, libFile{n, src})
			sources = append(sources, src)
		}
	}
	var libs []Library
	for _, l := range stLibs {
		libs = append(libs, Library{Path: l.name, ST: l.src})
	}
	for _, l := range gLibs {
		stSrc, err := graphical(l.name, l.src, sources...)
		if err != nil {
			return nil, err
		}
		libs = append(libs, Library{Path: l.name, ST: stSrc})
	}
	return libs, nil
}

// LibraryST is the ST text a project library file contributes to the
// prelude: an .st library verbatim, an .ld or .fbd library transpiled
// through its own front-end. libs are the project's other library sources
// (in their ORIGINAL languages), which a ladder file needs to place a rung's
// power on a block defined in another file.
//
// One definition, because both sides of `naut pull` must produce the
// same bytes: the workspace composes with ComposeAll and the controller with
// internal/project's libraries(), and a round-trip that disagreed by one
// character would report every program as dirty.
func LibraryST(name, src string, libs ...string) (string, error) {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".ld":
		fbdSrc, err := ld.Transpile(src, libs...)
		if err != nil {
			return "", fmt.Errorf("%s: %w", name, err)
		}
		stSrc, err := fbd.TranspileLadder(fbdSrc)
		if err != nil {
			return "", fmt.Errorf("%s: %w", name, err)
		}
		return stSrc, nil
	case ".fbd":
		stSrc, err := fbd.Transpile(src)
		if err != nil {
			return "", fmt.Errorf("%s: %w", name, err)
		}
		return stSrc, nil
	}
	return src, nil
}

// IsGraphicalLibrary reports whether a file name is one of the graphical
// languages that can supply a project library.
func IsGraphicalLibrary(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".ld" || ext == ".fbd"
}

// Compose reads a project directory and decomposes it: the .st files with no
// PROGRAM (sorted by name) are libraries, and the single file with a PROGRAM
// — .st or .fbd (the runtime accepts both) — is the program. Errors when
// there isn't exactly one program file — the single-program target must be
// unambiguous (multi-program projects use ComposeAll).
func Compose(dir string, override map[string]string) (Composition, error) {
	m, err := ComposeAll(dir, override)
	if err != nil {
		return Composition{}, err
	}
	if len(m.Programs) == 0 {
		return Composition{}, fmt.Errorf("no .st or .fbd file with a PROGRAM in %s", dir)
	}
	if len(m.Programs) > 1 {
		return Composition{}, fmt.Errorf("multiple PROGRAM files in %s — pull needs exactly one", dir)
	}
	p := m.Programs[0]
	return Composition{
		Composed:    Join(m.Libraries, p.Body),
		Prelude:     m.Prelude,
		ProgramFile: p.File,
		ProgramBody: p.Body,
		Libraries:   m.Libraries,
	}, nil
}

// hasProgram reports whether src declares a PROGRAM (parses to a PROGRAM top,
// with a lexical fallback so a program that doesn't parse mid-edit — or a
// graphical source, which the ST parser can't read — is still recognized
// without mistaking a comment that mentions PROGRAM for one).
//
// TopKeyword is the file's FIRST POU, so a parse alone misses a program file
// that defines a FUNCTION_BLOCK ahead of its PROGRAM; the lexical check
// answers for that one too.
func hasProgram(src string) bool {
	if prog, err := st.Parse(src); err == nil && prog.TopKeyword == "PROGRAM" {
		return true
	}
	return DeclaresProgram(src)
}

// Prelude gathers the library sources that should precede file when
// compiling it. override maps absolute paths to in-editor content (unsaved
// buffers win over disk). Returns the concatenated prelude (empty when the
// file has no library siblings) and its line count for diagnostic remapping.
//
// A sibling qualifies when it parses cleanly and contains no PROGRAM and no
// top-level statements; anything else — programs, broken files — is skipped
// and surfaces its own diagnostics when opened or checked itself. `.ld` and
// `.fbd` siblings with no PROGRAM join too, transpiled, in the tier order
// the package doc states: every .st first, then the graphical ones.
func Prelude(file string, override map[string]string) (string, int) {
	prelude, _, n := PreludeSources(file, override)
	return prelude, n
}

// PreludeSources is Prelude plus the library sources in their ORIGINAL
// languages — what a ladder file needs to resolve a block defined in a
// sibling, before that sibling has been transpiled.
func PreludeSources(file string, override map[string]string) (prelude string, sources []string, lines int) {
	prelude, sources, _ = PreludeParts(file, override)
	return prelude, sources, strings.Count(prelude, "\n")
}

// Segment is one library's span of a composed prelude: the file it came
// from and the prelude lines it occupies. A compile error positioned in
// the prelude belongs to the library whose segment holds its line — where
// it is reported, once, instead of on every file that composes it (#199).
type Segment struct {
	Path      string // absolute path; a dialect block library's embedded name
	StartLine int    // 1-based first prelude line of this library
	Lines     int    // line count it contributes
	// Transpiled marks a .ld/.fbd library: its lines are generated ST,
	// so a position in it does not map back onto the file's own lines.
	Transpiled bool
}

// Locate maps a 1-based prelude line to the library it falls in and the
// line within that library's contribution.
func Locate(segs []Segment, line int) (Segment, int, bool) {
	for _, sg := range segs {
		if line >= sg.StartLine && line < sg.StartLine+sg.Lines {
			return sg, line - sg.StartLine + 1, true
		}
	}
	return Segment{}, 0, false
}

// PreludeParts is PreludeSources with the prelude's per-library segments.
func PreludeParts(file string, override map[string]string) (prelude string, sources []string, segs []Segment) {
	abs, err := filepath.Abs(file)
	if err != nil {
		return "", nil, nil
	}
	root := ProjectRoot(abs)
	stRel, gRel, err := LibraryPaths(os.DirFS(root))
	if err != nil {
		return "", nil, nil
	}
	self := false // file is itself one of the project's library files
	toAbs := func(rels []string) []string {
		var out []string
		for _, r := range rels {
			if p := filepath.Join(root, filepath.FromSlash(r)); p != abs {
				out = append(out, p)
			} else {
				self = true
			}
		}
		return out
	}
	stNames, gNames := toAbs(stRel), toAbs(gRel)

	read := func(p string) (string, bool) {
		if src, ok := override[p]; ok {
			return src, true
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return "", false
		}
		return string(raw), true
	}

	// Pass one: gather the library sources as written, so a ladder library
	// can resolve blocks the others define (in either direction). The
	// dialect's blocks come first.
	type libFile struct{ path, src string }
	var stLibs, gLibs []libFile
	if dl, err := dialectLibraries(os.DirFS(root)); err == nil {
		for _, l := range dl {
			stLibs = append(stLibs, libFile{l.Path, l.ST})
			sources = append(sources, l.ST)
		}
	}
	for _, p := range stNames {
		src, ok := read(p)
		if !ok || !IsLibrary(src) {
			continue
		}
		stLibs = append(stLibs, libFile{p, src})
		sources = append(sources, src)
	}
	for _, p := range gNames {
		src, ok := read(p)
		if !ok || hasProgram(src) {
			continue
		}
		gLibs = append(gLibs, libFile{p, src})
		sources = append(sources, src)
	}

	var b strings.Builder
	line := 1
	write := func(path, src string, transpiled bool) {
		b.WriteString(src)
		if !strings.HasSuffix(src, "\n") {
			b.WriteByte('\n')
		}
		n := strings.Count(src, "\n")
		if !strings.HasSuffix(src, "\n") {
			n++
		}
		segs = append(segs, Segment{Path: path, StartLine: line, Lines: n, Transpiled: transpiled})
		line += n
	}
	for _, l := range stLibs {
		write(l.path, l.src, false)
	}
	// file is no part of its own prelude, but a graphical library may call a
	// block it declares, and cannot be translated without that block's pins.
	known := sources
	if self {
		if src, ok := read(abs); ok && !hasProgram(src) {
			known = append(slices.Clone(sources), src)
		}
	}
	for _, l := range gLibs {
		stSrc, err := LibraryST(l.path, l.src, known...)
		if err != nil {
			continue
		}
		write(l.path, stSrc, true)
	}
	return b.String(), sources, segs
}

// IsLibrary reports whether src is a declarations-only ST source: it parses
// and has no PROGRAM and no top-level statements.
func IsLibrary(src string) bool {
	prog, err := st.Parse(src)
	if err != nil {
		return false
	}
	return prog.TopKeyword != "PROGRAM" && len(prog.Statements) == 0
}

// DeviceTypes, when set, composes the struct types of the devices: of the
// project in fsys in full: an IO-Link master's port types too, which need
// the IODD reader this package does not link (so the runtime does not
// either). ok false (no manifest, or a row the loader will refuse) falls
// back to the profiles' types alone. internal/project sets it, so naut
// check, the language server and Load see the same types.
var DeviceTypes func(fsys fs.FS) (src string, ok bool)

// dialectLibraries reads `dialect:` and `devices:` from the project's
// nautilus.yaml (those keys, leniently: the manifest's own loader validates
// the rest) and returns the dialect's embedded block library and the struct
// types of the profiles the devices use (docs/design/device-library.md
// §3.2), read from profiles/. No manifest, or neither key: nothing. A
// profile that is missing or broken is skipped here; the loader names it.
func dialectLibraries(fsys fs.FS) ([]dialect.Library, error) {
	raw, err := fs.ReadFile(fsys, "nautilus.yaml")
	if err != nil {
		return nil, nil
	}
	var m struct {
		Dialect        string `yaml:"dialect"`
		DeviceCommands string `yaml:"device-commands"`
		Devices        []struct {
			Profile string   `yaml:"profile"`
			Points  []string `yaml:"points"`
		} `yaml:"devices"`
	}

	if err := yaml.Unmarshal(raw, &m); err != nil {
		return nil, nil
	}
	var out []dialect.Library
	if m.Dialect != "" {
		if out, err = dialect.Sources(m.Dialect); err != nil {
			return nil, err
		}
	}
	var structs []devprofile.Struct
	for _, d := range m.Devices {
		if !devprofile.IsID(d.Profile) {
			continue
		}
		p, err := devprofile.ReadProject(fsys, d.Profile)
		if err != nil {
			continue
		}
		if sel, err := p.SelectAll(d.Points); err == nil {
			structs = append(structs, devprofile.Struct{Name: p.TypeName(), Points: sel.Points, Derived: sel.Derived})
		}
	}
	typesST := devprofile.TypesST
	if m.DeviceCommands == "members" {
		typesST = devprofile.TypesSTMembers // devbind.CommandsMembers
	}
	if DeviceTypes != nil {
		// The full composition, where the build links it (the IODD-derived
		// port types the profiles alone do not give).
		if src, ok := DeviceTypes(fsys); ok {
			if src != "" {
				out = append(out, dialect.Library{Path: devprofile.TypesPath, ST: src})
			}
			return out, nil
		}
	}
	if src := typesST(structs); src != "" {
		out = append(out, dialect.Library{Path: devprofile.TypesPath, ST: src})
	}
	return out, nil
}
