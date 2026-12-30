package main

// naut agents: the guidance for AI coding assistants (AGENTS.md, and the
// CLAUDE.md that imports it for Claude Code) is part of the binary, not a
// one-time copy. `naut new` writes it through agentsWrite; `naut agents`
// adds it to a project that predates it and refreshes it when this naut's
// text is newer; `naut check` warns when a project's copy is stale or
// broken; the VS Code extension asks `naut agents -check -json` and offers
// to run the rest.
//
// The nautilus text sits between two HTML comment markers. A refresh
// replaces only what is between them, so a project's own notes above or
// below survive. A file with no markers is adopted when it is a text some
// naut wrote (agentsPrevious), alone or followed by the project's own
// notes. A file that holds nautilus guidance naut cannot place (broken
// markers, or an older copy edited in the middle) is a conflict for a
// person to settle. Anything else is somebody's own file, left alone unless
// told -append or -force.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/joyautomation/nautilus/devprofile"
	"github.com/joyautomation/nautilus/internal/lsp"
	"github.com/joyautomation/nautilus/internal/project"
)

const (
	agentsFileName  = "AGENTS.md"
	claudeFileName  = "CLAUDE.md"
	agentsBeginMark = "<!-- nautilus:begin"
	agentsEndMark   = "<!-- nautilus:end -->"
	// agentsSignature is a line every text of the guidance has carried. An
	// unmarked file that has it but is no text naut wrote is an older copy
	// somebody edited: appending would leave two sets of rules in it.
	agentsSignature = "For AI coding agents in this nautilus"
)

// agentsPrevious holds the SHA-256 of every earlier text of
// templates/AGENTS.md.tmpl that `naut new` wrote without markers (LF line
// endings, one trailing newline), so a project made by an older naut is
// recognised as ours and refreshed rather than refused. When the template
// changes, add the hash of the text it replaces:
// TestAgentsPreviousCoversHistory checks this list against git.
var agentsPrevious = map[string]string{
	"4f88a56f4a1d73731abe610253d3d42e80949fed498a74be02b580a20273f90b": "#556, 2026-11-04",
	"988ff1b0879bc462564de93cb79b4f8fce489509210af48709c9499e1f2c3e61": "#630, 2026-11-04",
	"48b0f7363093b8aad723de24d03827c83e438431dc5f2584921d175f809a3f07": "#671, 2026-11-13",
	"7b2ccc530cc3d72c574123fc219908c0589de2235f60235e58bc4bad041ed961": "#675, 2026-11-13",
	"203b531badb16fcfab9aa6fed2edf0133e78e1ded81bf8f623ff9bdc2ea5b9ba": "#676, 2026-11-14",
	"55db2a5b4956b7e9d40210efb0e022ff137005d35ea8bc1ae22ad84c6ffbe642": "#677, 2026-11-14",
	"b8f3cc9632fba2da35f08e7dbc41dce0461e3f1b3aaea849968d2af7deab8bee": "#679, 2026-11-14",
	"7e5a3fb2d1a0309c8434b4ca2811668139accb50a81a553030491a0e2b9b9aea": "#680, 2026-11-14",
	"7c557ebb9a4dcfc0f0bd78e1623ccb49655de0ac2909b95ed891136b5d7054f2": "screen-layout, 2026-11-14",
	"a79539ad97705baf70beab9518a579f4b1a55e6fd92c6dbdc170e36013cdd4c2": "screen-overlap, 2026-11-14",
	"27c8be051e99ad18b7e4be03f1c7c7cedce4bf1a4dbccaeaf0ced7b10fbcdc83": "#683, 2026-11-14",
	"6e72b62574da6eab309b1921f5c378192a2f5911794bab5c2489efbfbc2127ac": "#684, 2026-11-14",
	"bc415b0fbb9d69a72aed28ac1d6c45d440c01e5a43ddfee7b349351635da8465": "#685, 2026-11-14",
	"daee8ac3136a6c59d77c73b376499ab67c6f929936bdf5d7594705c05a420726": "#689, 2026-11-14",
	"49ca1271bf5c8b1fe7d61a939529a83a46cf3e665d50f1fd381201e117fe1bdb": "panels, 2026-11-15",
	"fe1c1a177f900b6315a6816239f016883e17824419697ed32e0f0b1a299ddfba": "tank marks, 2026-11-15",
	"730f32f5079ce9becdd91e6610d425f4caec003cf9deb85ac2df4b8f4489963a": "operator cues, 2026-11-15",
	"6289dbfe81240e561f74429f3120150cab6f9b0b1179000d4212ab77bc2f6915": "kit pass, 2026-11-15",
	"ff1fcb05159816e0bb65530b81671ad551644e498dfb243e530bbc2449d36cc8": "web text, 2026-11-15",
	"6feb178febd78f2c86f2e94f12ff43a50e95bb2f34bc9b71306136198dee879b": "ranges, 2026-11-15",
	"9c470e2c1045d75cff72039e397e9cd27957f86a7515cc0db15c78c8576be692": "pump stack, 2026-11-16",
	"4abb24568714bf891d333ed924c8dbf8885e7602480c907834b07281c485a527": "plain On/Off, 2026-11-16",
	"26b563d51068d64cc392fc5c8b5deffed38ea440b9c4d8ef9604b86633651dc4": "intuitive labels, 2026-11-16",
	"7853952eb79b350e6c2f45058c6daa75274d591a6c2ac250481db35dcad6b815": "#697, 2026-11-16",
	"52a38d7987d10ec03b530d28cba5d2881a9b55a44e75deef24197a604cced6f6": "before the project-aware sections, #1076, 2026-11-20",
	"fdf077fc6f8cc7e9e8d7b091787381f1591e0bf59dec15605c614762a98bc178": "before the unclear-spec section, 2026-12-06",
	"a8a7d60db759cf3271f70ca7a29e25fb13477c12112e0573807c80ec8acef310": "unclear-spec section, first wording, 2026-12-06",
	"e59972f501b1011a617a96a25e46249c8b854bb4712c0f06f8fa6fd025c2e992": "retain with no store, 2026-12-28",
}

// agentsState is what a project's AGENTS.md is, as far as naut is concerned.
type agentsState string

const (
	agentsMissing   agentsState = "missing"   // no AGENTS.md
	agentsCurrent   agentsState = "current"   // the nautilus block holds this naut's text
	agentsUnstamped agentsState = "unstamped" // no markers, but this naut's text (maybe with notes after it): stamped on the next write
	agentsStale     agentsState = "stale"     // the block, or an unmarked copy, holds an older naut's text
	agentsConflict  agentsState = "conflict"  // nautilus guidance naut cannot place: broken markers, or an older copy edited inside
	agentsUnmanaged agentsState = "unmanaged" // somebody's own AGENTS.md, with none of the guidance
)

// ok reports whether the state needs nothing done.
func (s agentsState) ok() bool { return s == agentsCurrent || s == agentsUnstamped }

// public is the state as `naut agents -check -json` reports it: unstamped
// is current to anyone asking.
func (s agentsState) public() string {
	if s == agentsUnstamped {
		return string(agentsCurrent)
	}
	return string(s)
}

// claudeState is what a project's CLAUDE.md is.
type claudeState string

const (
	claudeMissing  claudeState = "missing"  // no CLAUDE.md
	claudeImports  claudeState = "current"  // it imports AGENTS.md
	claudeNoImport claudeState = "noimport" // it exists but does not import AGENTS.md
)

// embeddedText reads an embedded template as LF text with one trailing newline.
func embeddedText(name string) string {
	raw, err := templates.ReadFile("templates/" + name)
	if err != nil {
		panic(err) // embedded; cannot happen in a built binary
	}
	return oneNewline(lf(string(raw)))
}

// agentsFeatures is what a project uses, which decides what its guidance
// carries: the AI reads AGENTS.md on every turn, so a project with no
// screens does not pay for 180 lines about them. A kind the project does
// not use gets a short stub that says how to get the full text.
type agentsFeatures struct {
	ST, LD, FBD, SFC, Screens, Devices, IO, Reqs bool
	// Target is the deploy target the manifest names ("logix"), or "" for
	// none. A target that refuses part of the language table gets a section
	// before the table that says what it accepts (agents/target-<t>.md).
	Target string
}

// agentsAll is every section: the text of a project with none of the
// signs below (no program yet, so no way to know what it will use).
var agentsAll = agentsFeatures{ST: true, LD: true, FBD: true, SFC: true, Screens: true, Devices: true, IO: true, Reqs: true}

// agentsFeaturesFor reads a project directory for the files each section is
// about. A project with no program file at all gets every section.
func agentsFeaturesFor(dir string) agentsFeatures {
	var f agentsFeatures
	root := project.DirFS(dir)
	target := agentsTargetFor(root)
	// The loader's own rules (project.scanScreens): no dot-directories,
	// node_modules, build or dist, and no nested project (it has its own
	// nautilus.yaml). Extensions are compared lower-cased, as the loader
	// does, so Main.ST counts.
	fs.WalkDir(root, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		n := d.Name()
		if d.IsDir() {
			if p != "." {
				if strings.HasPrefix(n, ".") || n == "node_modules" || n == "build" || n == "dist" {
					return fs.SkipDir
				}
				if _, err := fs.Stat(root, p+"/"+project.ManifestName); err == nil {
					return fs.SkipDir
				}
			}
			return nil
		}
		switch n = strings.ToLower(n); {
		case strings.HasSuffix(n, ".st"):
			f.ST = true
		case strings.HasSuffix(n, ".ld"):
			f.LD = true
		case strings.HasSuffix(n, ".fbd"):
			f.FBD = true
		case strings.HasSuffix(n, ".sfc"):
			f.SFC = true
		case strings.HasSuffix(n, ".mimic.json"):
			f.Screens = true
		case strings.HasSuffix(n, ".yaml") && strings.HasPrefix(p, devprofile.ProjectDir+"/"):
			f.Devices = true
		case n == "io.yaml":
			f.IO = true
		case n == "requirements.yaml":
			f.Reqs = true
		}
		return nil
	})
	f.Target = target
	if !f.ST && !f.LD && !f.FBD && !f.SFC {
		all := agentsAll
		all.Target = target
		return all
	}
	return f
}

// agentsTargetFor is the deploy target the project's manifest names, when
// that target has guidance of its own. The manifest is the one place a
// target is chosen, so the text and `naut check` (which holds the program
// to the target) cannot disagree about it.
func agentsTargetFor(root fs.FS) string {
	m, err := project.ReadManifest(root, "")
	if err != nil || m.Target == nil {
		return ""
	}
	if m.Target.Logix != nil {
		return "logix"
	}
	return ""
}

// agentsLanguageHeading starts the language table in templates/AGENTS.md.tmpl;
// a target's section goes just above it, so the agent reads what its target
// accepts before the table that says what to pick.
const agentsLanguageHeading = "## Pick the language for new logic"

// agentsStub is what a section the project does not use says in its place.
func agentsStub(title, kind, doc string) string {
	return "## " + title + " (not used in this project yet)\n\n" +
		"No " + kind + " here, so its rules are left out to keep this file short. Once you add\n" +
		"the first one, run `naut agents` and the full rules appear in this file.\n" +
		"Until then: " + doc + "\n"
}

// agentsText is this naut's guidance for a project that uses f.
func agentsText(f agentsFeatures) string {
	const docs = "https://nautilus.joyautomation.com"
	var b strings.Builder
	core := strings.TrimRight(embeddedText("AGENTS.md.tmpl"), "\n")
	if f.Target != "" {
		if at := strings.Index(core, agentsLanguageHeading); at >= 0 {
			core = core[:at] + strings.TrimRight(embeddedText("agents/target-"+f.Target+".md"), "\n") + "\n\n" + core[at:]
		}
	}
	b.WriteString(core)
	for _, sec := range []struct {
		on                bool
		file, title, kind string
		doc               string
	}{
		{f.ST, "st.md", "Structured Text (`.st`)", "Structured Text file", docs + "/languages/structured-text/"},
		{f.LD, "ld.md", "Ladder (`.ld`)", "ladder program", docs + "/languages/ladder/"},
		{f.FBD, "fbd.md", "Function Block Diagram (`.fbd`)", "function block diagram", docs + "/languages/function-block/"},
		{f.SFC, "sfc.md", "Sequential Function Chart (`.sfc`)", "sequential function chart", docs + "/languages/sfc/"},
		{f.Screens, "screens.md", "Operator screens", "operator screen (`*.mimic.json`; this section does not cover 3D scenes or a hand-built `hmi/` app)", docs + "/guides/operator-screens/"},
		{f.Devices, "devices.md", "Field devices (`devices:` and `profiles/`)", "device profile in `profiles/`", "`naut devices help`"},
		{f.IO, "io.md", "The I/O list (`io.yaml`)", "I/O list (`io.yaml`)", docs + "/guides/io-list/"},
		{f.Reqs, "requirements.md", "Requirements (`requirements.yaml`)", "requirements file (`requirements.yaml`)",
			"when a control narrative numbers its requirements (R1, R3.2), create `requirements.yaml`, name it in nautilus.yaml (`requirements: requirements.yaml`), and run `naut agents`."},
	} {
		b.WriteString("\n\n")
		if sec.on {
			b.WriteString(strings.TrimRight(embeddedText("agents/"+sec.file), "\n"))
		} else {
			b.WriteString(strings.TrimRight(agentsStub(sec.title, sec.kind, sec.doc), "\n"))
		}
	}
	b.WriteString("\n\n")
	b.WriteString(embeddedText("agents/tail.md"))
	return oneNewline(b.String())
}

// claudeText is the CLAUDE.md a project gets when it has none.
func claudeText() string { return embeddedText("CLAUDE.md.tmpl") }

func lf(s string) string         { return strings.ReplaceAll(s, "\r\n", "\n") }
func oneNewline(s string) string { return strings.TrimRight(s, "\n") + "\n" }

// eol gives text back in the line endings of the file it came from.
func eol(text, like string) string {
	if strings.Contains(like, "\r\n") {
		return strings.ReplaceAll(lf(text), "\n", "\r\n")
	}
	return text
}

func sha(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// agentsBlock is the nautilus text between its markers. The version on the
// begin line is for people; staleness is decided by the text alone.
func agentsBlock(f agentsFeatures) string {
	return agentsBeginMark + " (naut " + lsp.Version + "): `naut agents` keeps the text between these markers current. Write this project's own notes above or below them. -->\n" +
		agentsText(f) + agentsEndMark + "\n"
}

// agentsSpan finds the nautilus block in an LF document: the byte offsets
// of the start of its begin line and the end of its end line (after the
// newline, if any), and the text between the two marker lines. found is
// false with no marker at all; err is set when the markers are broken.
func agentsSpan(doc string) (start, end int, body string, found bool, err error) {
	// Every marker in the file is counted: exactly one begin, then exactly
	// one end, or the block is not ours to rewrite.
	lines := strings.SplitAfter(doc, "\n")
	off, begin, endLine, begins, ends := 0, -1, -1, 0, 0
	for i, line := range lines {
		t := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(t, agentsBeginMark):
			begins++
			begin, start = i, off
		case t == agentsEndMark:
			ends++
			if begin < 0 {
				return 0, 0, "", true, errors.New("its nautilus:end marker comes before any nautilus:begin")
			}
			endLine, end = i, off+len(line)
		}
		off += len(line)
	}
	switch {
	case begins == 0 && ends == 0:
		return 0, 0, "", false, nil
	case begins > 1 || ends > 1:
		return 0, 0, "", true, errors.New("it has more than one nautilus block")
	case ends == 0:
		return 0, 0, "", true, errors.New("its nautilus:begin marker has no nautilus:end")
	}
	return start, end, strings.Join(lines[begin+1:endLine], ""), true, nil
}

// knownPrefix finds a text some naut wrote at the start of an unmarked LF
// document: today's (current true) or an earlier one. It returns the
// length of that text in doc, so what follows it is the project's own.
func knownPrefix(doc string, f agentsFeatures) (n int, current, ok bool) {
	if cur := agentsText(f); strings.HasPrefix(oneNewline(doc), cur) {
		return min(len(cur), len(doc)), true, true
	}
	// An earlier text is known only by its hash: try every line boundary.
	for i := 0; i < len(doc); {
		j := strings.IndexByte(doc[i:], '\n')
		if j < 0 {
			j = len(doc)
		} else {
			j += i + 1
		}
		if _, hit := agentsPrevious[sha(oneNewline(doc[:j]))]; hit {
			// The text ends at its own last newline; blank lines after it
			// (which oneNewline folded into the match) belong to what follows.
			// Keep going: the longest match wins.
			n, ok = min(len(strings.TrimRight(doc[:j], "\n"))+1, len(doc)), true
		}
		i = j
	}
	return n, false, ok
}

// agentsClassify says what an existing AGENTS.md is; err explains a
// conflict.
func agentsClassify(doc string, f agentsFeatures) (agentsState, error) {
	doc = lf(doc)
	_, _, body, found, err := agentsSpan(doc)
	if err != nil {
		return agentsConflict, err
	}
	if found {
		if oneNewline(body) == agentsText(f) {
			return agentsCurrent, nil
		}
		return agentsStale, nil
	}
	if _, current, ok := knownPrefix(doc, f); ok {
		if current {
			return agentsUnstamped, nil
		}
		return agentsStale, nil
	}
	if strings.Contains(doc, agentsSignature) {
		return agentsConflict, errors.New("it is an older naut's guidance with edits inside it, so naut cannot tell its text from yours")
	}
	return agentsUnmanaged, nil
}

// agentsMode is how naut agents treats an AGENTS.md it cannot update.
type agentsMode int

const (
	agentsRefuse agentsMode = iota // leave it alone and say how to proceed
	agentsAppend                   // add the nautilus block below somebody's own file
	agentsForce                    // replace the file
)

// agentsRender returns the AGENTS.md to write, given the one that exists
// (exists false: none), and a word for what changed. changed is false when
// the file is already current and stamped, so nothing need be written.
func agentsRender(f agentsFeatures, existing string, exists bool, mode agentsMode) (out, did string, changed bool, err error) {
	if !exists {
		return agentsBlock(f), "wrote", true, nil
	}
	doc := lf(existing)
	state, cerr := agentsClassify(doc, f)
	switch state {
	case agentsCurrent:
		return existing, "already current", false, nil
	case agentsStale, agentsUnstamped:
		did := "updated"
		if state == agentsUnstamped {
			did = "stamped"
		}
		if start, end, _, found, _ := agentsSpan(doc); found {
			return eol(doc[:start]+agentsBlock(f)+doc[end:], existing), did, true, nil
		}
		n, _, _ := knownPrefix(doc, f)
		return eol(agentsBlock(f)+doc[n:], existing), did, true, nil
	}
	if mode == agentsForce {
		return eol(agentsBlock(f), existing), "replaced", true, nil
	}
	if state == agentsConflict {
		return "", "", false, fmt.Errorf("%s: %v; move your own notes out of the nautilus text (above or below it), then run naut agents -force to replace the file", agentsFileName, cerr)
	}
	if mode == agentsAppend {
		sep := "\n"
		if !strings.HasSuffix(doc, "\n") {
			sep = "\n\n"
		}
		return eol(doc+sep+agentsBlock(f), existing), "added the nautilus guidance below your text", true, nil
	}
	return "", "", false, fmt.Errorf("%s is not one naut wrote, so naut agents leaves it alone: -append adds the nautilus guidance below your text, -force replaces the file", agentsFileName)
}

// claudeClassify says whether a CLAUDE.md imports AGENTS.md.
func claudeClassify(doc string) claudeState {
	for _, line := range strings.Split(lf(doc), "\n") {
		switch strings.TrimSpace(line) {
		case "@AGENTS.md", "@./AGENTS.md":
			return claudeImports
		}
	}
	return claudeNoImport
}

// claudeRender returns the CLAUDE.md to write: the template when there is
// none, the existing one with the import added when it lacks it.
func claudeRender(existing string, exists bool) (out, did string, changed bool) {
	if !exists {
		return claudeText(), "wrote", true
	}
	if claudeClassify(existing) == claudeImports {
		return existing, "already imports AGENTS.md", false
	}
	sep := "\n"
	if !strings.HasSuffix(existing, "\n") {
		sep = "\n\n"
	}
	return existing + eol(sep+"@AGENTS.md\n", existing), "added @AGENTS.md", true
}

// readIfThere reads a file; a file that is not there is not an error.
func readIfThere(path string) (string, bool, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return string(b), true, nil
}

// agentsInspect reads a project's two files. why explains a conflict; err
// is a file that is there but cannot be read.
func agentsInspect(dir string) (as agentsState, why error, cs claudeState, err error) {
	doc, ok, err := readIfThere(filepath.Join(dir, agentsFileName))
	if err != nil {
		return "", nil, "", err
	}
	as = agentsMissing
	if ok {
		as, why = agentsClassify(doc, agentsFeaturesFor(dir))
	}
	cdoc, ok, err := readIfThere(filepath.Join(dir, claudeFileName))
	if err != nil {
		return "", nil, "", err
	}
	cs = claudeMissing
	if ok {
		cs = claudeClassify(cdoc)
	}
	return as, why, cs, nil
}

// agentsNeedsWork is -check's verdict: something naut agents (or a person)
// should do. Somebody's own AGENTS.md and a missing CLAUDE.md are choices,
// not faults.
func agentsNeedsWork(as agentsState, cs claudeState) bool {
	switch as {
	case agentsMissing, agentsStale, agentsConflict:
		return true
	}
	return cs == claudeNoImport && as.ok()
}

// agentsWarnings are naut check's findings for a manifest project. Only a
// project that carries the guidance hears about it: a stale or conflicted
// copy, or a CLAUDE.md that does not import a current one. A project
// without AGENTS.md, or with only its own, gets nothing here. Plenty of
// projects (an import, a test fixture, a team that writes its own) have no
// use for it, and a warning that never goes away teaches people to ignore
// warnings. The VS Code extension offers the missing file instead, and
// `naut agents -check` answers a script.
func agentsWarnings(dir string) []string {
	as, why, cs, err := agentsInspect(dir)
	if err != nil {
		return []string{"cannot read the AI assistant guidance: " + err.Error()}
	}
	var w []string
	switch as {
	case agentsStale:
		w = append(w, agentsStaleWarning(dir))
	case agentsConflict:
		w = append(w, "AGENTS.md: "+why.Error()+" — move your own notes above or below the nautilus text, then run naut agents -force")
	}
	if cs == claudeNoImport && (as.ok() || as == agentsStale) {
		w = append(w, "CLAUDE.md does not import AGENTS.md, so Claude Code does not read the nautilus guidance — run naut agents to add @AGENTS.md")
	}
	return w
}

// agentsStaleWarning says why a stale copy is stale. A block that is this
// naut's text for another set of files is not old: the project has since
// gained (or lost) a kind of file. Anything else is an older naut's text or
// an edited one, which the file alone cannot tell apart.
func agentsStaleWarning(dir string) string {
	const kept = " (notes outside the nautilus text are kept)"
	doc, _, err := readIfThere(filepath.Join(dir, agentsFileName))
	if err == nil {
		if _, _, body, found, err := agentsSpan(lf(doc)); found && err == nil {
			now := agentsFeaturesFor(dir)
			if was, ok := agentsFeaturesOfText(oneNewline(body), now.Target); ok {
				what := "AGENTS.md's nautilus guidance does not match what the project now uses"
				if gained := agentsGained(was, now); gained != "" {
					what = "AGENTS.md's nautilus guidance does not cover " + gained + ", which the project now uses"
				}
				return what + " — run naut agents to update it" + kept
			}
		}
	}
	return "AGENTS.md's nautilus guidance is not what this naut writes (an older naut's, or edited) — run naut agents to replace it" + kept
}

// agentsFeaturesOfText finds the feature set this naut writes text for,
// trying the manifest's target first and then the others.
func agentsFeaturesOfText(text, target string) (agentsFeatures, bool) {
	for _, t := range []string{target, "", "logix"} {
		for bits := range 1 << 8 {
			on := func(i int) bool { return bits&(1<<i) != 0 }
			f := agentsFeatures{ST: on(0), LD: on(1), FBD: on(2), SFC: on(3),
				Screens: on(4), Devices: on(5), IO: on(6), Reqs: on(7), Target: t}
			if agentsText(f) == text {
				return f, true
			}
		}
	}
	return agentsFeatures{}, false
}

// agentsGained names the sections now has and was did not.
func agentsGained(was, now agentsFeatures) string {
	var names []string
	for _, s := range []struct {
		name     string
		was, now bool
	}{
		{"ST", was.ST, now.ST}, {"ladder", was.LD, now.LD}, {"FBD", was.FBD, now.FBD}, {"SFC", was.SFC, now.SFC},
		{"screens", was.Screens, now.Screens}, {"devices", was.Devices, now.Devices},
		{"the I/O list", was.IO, now.IO}, {"requirements", was.Reqs, now.Reqs},
	} {
		if s.now && !s.was {
			names = append(names, s.name)
		}
	}
	return strings.Join(names, ", ")
}

// agentsFollow is for a naut command that adds files to a project: call it
// before writing, and the func it returns after. When the new files change
// what the guidance covers, the generated block is rewritten, but only if it
// was exactly this naut's text for the project as it was: an edited, older
// or unmarked copy is left alone, and naut check says so. Nothing outside
// the block changes, and CLAUDE.md is not touched. A failure is reported on
// w and does not fail the command, whose own files are already written.
func agentsFollow(dir string) func(w io.Writer) {
	ap := filepath.Join(dir, agentsFileName)
	before := agentsFeaturesFor(dir)
	// owned returns the file and where naut's block is in it, as the file
	// is on disk, when the block is this naut's text for before. A symlink
	// is not followed: it may point outside the project.
	owned := func() (doc string, start, end int, ok bool) {
		if fi, err := os.Lstat(ap); err != nil || !fi.Mode().IsRegular() {
			return "", 0, 0, false
		}
		doc, ok, err := readIfThere(ap)
		if err != nil || !ok {
			return "", 0, 0, false
		}
		start, end, body, found, err := agentsSpan(doc)
		return doc, start, end, found && err == nil && oneNewline(lf(body)) == agentsText(before)
	}
	if _, _, _, ok := owned(); !ok {
		return func(io.Writer) {}
	}
	return func(w io.Writer) {
		now := agentsFeaturesFor(dir)
		doc, start, end, ok := owned()
		if !ok || agentsText(now) == agentsText(before) {
			return
		}
		// Only the block is re-encoded, in its own line endings: every
		// byte outside it stays as it was.
		old := doc[start:end]
		block := eol(agentsBlock(now), old)
		if !strings.HasSuffix(old, "\n") {
			block = strings.TrimRight(block, "\r\n")
		}
		err := replaceFile(ap, []byte(doc[:start]+block+doc[end:]), []byte(doc))
		switch {
		case err != nil:
			fmt.Fprintf(w, "%s not updated: %v (run naut agents)\n", agentsFileName, err)
		default:
			what := ""
			if gained := agentsGained(before, now); gained != "" {
				what = ": " + gained + " guidance"
			}
			fmt.Fprintf(w, "updated %s%s\n", agentsFileName, what)
		}
	}
}

// agentsWrite brings a project's AGENTS.md and CLAUDE.md up to date and
// returns a line per file saying what it did.
func agentsWrite(dir string, mode agentsMode) ([]string, error) {
	ap := filepath.Join(dir, agentsFileName)
	old, exists, err := readIfThere(ap)
	if err != nil {
		return nil, err
	}
	out, did, changed, err := agentsRender(agentsFeaturesFor(dir), old, exists, mode)
	if err != nil {
		return nil, err
	}
	cp := filepath.Join(dir, claudeFileName)
	cold, cexists, err := readIfThere(cp)
	if err != nil {
		return nil, err
	}
	if changed {
		if err := os.WriteFile(ap, []byte(out), 0o644); err != nil {
			return nil, err
		}
	}
	cout, cdid, cchanged := claudeRender(cold, cexists)
	if cchanged {
		if err := os.WriteFile(cp, []byte(cout), 0o644); err != nil {
			return nil, err
		}
	}
	lines := []string{agentsFileName + ": " + did, claudeFileName + ": " + cdid}
	if agentsTargetFor(project.DirFS(dir)) == "logix" {
		line, err := logixTasksWrite(dir)
		if err != nil {
			return nil, err
		}
		lines = append(lines, line)
		// The diff task's export, ignored whether tasks.json was written now
		// or earlier.
		line, err = logixIgnoreExport(dir)
		if err != nil {
			return nil, err
		}
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines, nil
}

// logixTasksFile is where a Logix project's editor tasks go.
const logixTasksFile = ".vscode/tasks.json"

// logixTasksWrite gives a Logix-target project the editor tasks an assistant
// in VS Code runs for the pull, diff and deploy-plan steps (no MCP: a task
// is a command a person can read). Every task reads the controller or writes
// project files; none carries a flag that sends. An existing tasks.json is
// the project's own and is never touched, and nothing checks for the file,
// so a project that has none or does not want one stays quiet.
func logixTasksWrite(dir string) (string, error) {
	p := filepath.Join(dir, filepath.FromSlash(logixTasksFile))
	if _, err := os.Stat(p); err == nil {
		return logixTasksFile + ": kept (yours); the Logix tasks are in naut's templates/agents/logix-tasks.json, add the ones you want", nil
	} else if !os.IsNotExist(err) {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(p, []byte(embeddedText("agents/logix-tasks.json")), 0o644); err != nil {
		return "", err
	}
	return logixTasksFile + ": written", nil
}

// logixExportIgnore keeps the diff task's export, a whole controller, out of
// git. naut new's .gitignore has it (templates/gitignore.tmpl).
const logixExportIgnore = "/.naut-controller.L5X"

// logixIgnoreExport appends logixExportIgnore to the project's .gitignore,
// creating the file if there is none. It returns no line when the file
// already has it.
func logixIgnoreExport(dir string) (string, error) {
	p := filepath.Join(dir, ".gitignore")
	old, _, err := readIfThere(p)
	if err != nil {
		return "", err
	}
	for _, l := range strings.Split(old, "\n") {
		switch strings.TrimRight(l, " \t\r") {
		case logixExportIgnore, strings.TrimPrefix(logixExportIgnore, "/"):
			return "", nil
		}
	}
	add := logixExportIgnore + "\n"
	if old != "" && !strings.HasSuffix(old, "\n") {
		add = "\n" + add
	}
	if err := os.WriteFile(p, []byte(old+eol(add, old)), 0o644); err != nil {
		return "", err
	}
	return ".gitignore: added " + logixExportIgnore, nil
}

const agentsUsage = `naut agents [-check [-json]] [-append | -force] [-m manifest] [dir]

Adds or updates the guidance for AI coding assistants in a nautilus project:
AGENTS.md (read by Codex, Cursor, Copilot and others) and a CLAUDE.md that
imports it for Claude Code. The text comes from this naut, so it matches
the checks this naut runs. naut new writes it; this adds it to a project
that predates it, and refreshes it when naut has newer guidance.

Only the text between AGENTS.md's nautilus:begin and nautilus:end markers
is naut's; notes above or below them are kept. An AGENTS.md naut did not
write is left alone unless -append or -force says otherwise.

  -check   say what the files are; write nothing. Exits 1 when AGENTS.md is
           missing, stale or conflicted, or CLAUDE.md does not import it;
           0 otherwise (your own AGENTS.md, or no CLAUDE.md, is a choice).
  -json    with -check: {"agentsMd": "missing|current|stale|conflict|unmanaged",
           "claudeMd": "missing|current|noimport", "version": "..."}
  -append  an AGENTS.md naut did not write: add the guidance below it
  -force   replace AGENTS.md whatever it holds
`

func runAgents(args []string) int {
	fset := flag.NewFlagSet("agents", flag.ContinueOnError)
	fset.Usage = func() { fmt.Fprint(os.Stderr, agentsUsage) }
	check := fset.Bool("check", false, "")
	asJSON := fset.Bool("json", false, "")
	appendF := fset.Bool("append", false, "")
	force := fset.Bool("force", false, "")
	manifest := fset.String("m", "", manifestFlagUsage)
	if err := fset.Parse(args); err != nil {
		return 2
	}
	if *appendF && *force {
		fmt.Fprintln(os.Stderr, "naut agents: -append and -force are two answers to one question; pick one")
		return 2
	}
	if *asJSON && !*check {
		fmt.Fprintln(os.Stderr, "naut agents: -json goes with -check")
		return 2
	}
	if fset.NArg() > 1 {
		fmt.Fprint(os.Stderr, agentsUsage)
		return 2
	}
	dir := "."
	if fset.NArg() == 1 {
		dir = fset.Arg(0)
	}
	if _, ok := manifestDir([]string{dir}, *manifest); !ok {
		fmt.Fprintf(os.Stderr, "naut agents: %s has no %s; AGENTS.md describes a nautilus manifest project, so it goes beside the manifest\n", dir, manifestLabel(*manifest))
		return 2
	}

	if *check {
		as, why, cs, err := agentsInspect(dir)
		if err != nil {
			fmt.Fprintln(os.Stderr, "naut agents:", err)
			return 2
		}
		if *asJSON {
			b, _ := json.Marshal(map[string]string{"agentsMd": as.public(), "claudeMd": string(cs), "version": lsp.Version})
			fmt.Println(string(b))
		} else {
			line := agentsFileName + ": " + as.public()
			if why != nil {
				line += " (" + why.Error() + ")"
			}
			fmt.Println(line)
			fmt.Println(claudeFileName + ": " + string(cs))
		}
		if agentsNeedsWork(as, cs) {
			return 1
		}
		return 0
	}

	mode := agentsRefuse
	switch {
	case *appendF:
		mode = agentsAppend
	case *force:
		mode = agentsForce
	}
	report, err := agentsWrite(dir, mode)
	if err != nil {
		fmt.Fprintln(os.Stderr, "naut agents:", err)
		return 1
	}
	for _, r := range report {
		fmt.Println(r)
	}
	return 0
}
