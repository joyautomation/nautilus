package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/internal/stproject"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/importer"
	"github.com/joyautomation/nautilus/logix/stmap"
	"github.com/joyautomation/nautilus/logix/writer"
)

const logixUsage = `naut logix — Allen-Bradley Logix project tools

Reads L5X exports: the XML Logix Designer writes on File → Export. Pure Go,
so none of this needs Studio 5000, a licence, or Windows.

Usage:
  naut logix import <file.L5X>     Generate logix_types.st (the project's
                                       UDTs as IEC types) and a nautilus tag
                                       file WITH the controller's own tag
                                       descriptions — which a live CIP browse
                                       cannot recover.
  naut logix import --project <dir> <file.L5X>
                                       Brownfield: the whole export as a
                                       nautilus project — manifest, tags,
                                       types, every ladder, ST and FBD
                                       routine as a PROGRAM (an FBD main
                                       routine of JSRs alone as the task
                                       order), every Add-On Instruction as
                                       a FUNCTION_BLOCK in lib/, and the I/O
                                       modules as hardware.L5X. Rungs and
                                       FBD sheets with no nautilus form are
                                       kept as comments and reported, never
                                       guessed at.
                                       Experimental, with the Logix target.
  naut logix graph <file.L5X|-> [routine]
                                       Emit an RLL routine's ladder render
                                       model as JSON: the same shape
                                       "naut ld graph" emits for a .ld
                                       file, so the ladder preview and the
                                       revision diff work on Logix rungs.
                                       A routine written in FBD emits the
                                       shape "naut fbd graph" emits, one
                                       network per sheet; one in ST emits
                                       its text and scope.
                                       "-" reads the export from stdin,
                                       which is how the diff graphs a git
                                       revision. -aois includes the
                                       routines inside Add-On Instructions.
  naut logix graph --list <file.L5X|->
                                       Emit the project outline as JSON:
                                       tasks, programs, every routine with
                                       its language, and each Add-On
                                       Instruction with its routines and
                                       the tags that are instances of it.
                                       What the extension's Logix tree
                                       and routine picker are built from.
  naut logix normalize <file.L5X>  Pin the attributes that move on every
                                       export (ExportDate and friends), so two
                                       exports of unchanged code compare equal.
                                       The basis of drift detection.
  naut logix info <file.L5X>       Summarize what the export contains.
  naut logix write <program.ld|.st> Write a nautilus ladder or ST program as a
                                       Logix L5X project (experimental:
                                       docs/design/logix-authoring.md). The
                                       v1 subset is enforced; a construct it
                                       lacks is a diagnostic naming the
                                       alternative, and nothing is written.
                                       A project's task program is written
                                       as deploy would send it: target:
                                       logix and the tags' seeds from
                                       nautilus.yaml, flags overriding.
                                       "naut logix write -h" for the flags.
  naut logix write --project <dir> --onto <upload.L5X> [-o <out.L5X>]
                                       A project of several Logix routines:
                                       write what it changed onto a fresh
                                       upload of the controller. Everything
                                       else in the upload stays as it is, and
                                       a routine that changed on both sides is
                                       refused by name. --overwrite NAME sends
                                       one it cannot tell about. With -o it notes
                                       in logix-base.json what it sent.
  naut logix pull --project <dir> [--comm-path <p>] [--take <file>] [--json]
                                       Upload what the controller runs and bring
                                       the project up to it: a fresh directory is
                                       imported; an existing project takes each
                                       file only the controller changed, keeps
                                       each only the project changed, and STOPS
                                       (exit 5, nothing written) when both did or
                                       nautilus.yaml would need an edit, which it
                                       never rewrites. A ladder file written
                                       by hand gets only the rungs that changed;
                                       --take <file> takes the import's whole.
                                       Ends with the diff.
                                       Reads the controller only.
  naut logix base --accept <PROGRAM/ROUTINE> --from <upload.L5X> [--project <dir>]
                                       Record that the project has taken in the
                                       controller's change to this routine (or
                                       block setting, PROGRAM.TAG.PRE, or a tag
                                       deleted there, PROGRAM.TAG), in
                                       logix-base.json. Reads the upload and
                                       says what it accepts.
  naut logix emulate --l5x <file.L5X> [--listen 127.0.0.1:44818]
                   [--values seed.json] [--ramp] [--name <controller>]
  naut logix emulate --surface <surface.json> [...]
                                       Serve the export's tags as a
                                       ControlLogix over EtherNet/IP — no PLC
                                       needed for naut eip browse|import or a
                                       driver: {type: eip} project. UDTs and
                                       AOIs become templates, program tags
                                       read as Program:<prog>.<tag>, initial
                                       values come from the export.
                                       "naut logix emulate -h" for the flags.
  naut logix serve --host <plc>    Serve a running controller's tags on the
                                       nautilus runtime API: live values and
                                       set-value in VS Code, over EtherNet/IP.
                                       Set-value needs --project with
                                       target.logix.writes: allowed.
                                       "naut logix serve -h" for flags.

Everything above is pure Go and works on an L5X already on disk. The verbs
below drive a Logix PROJECT, which needs the Studio 5000 SDK — so they talk
to a logixd agent on the licensed Windows machine (tools/logixd):

  naut logix probe                 Is the SDK usable, and if not, which
                                       licensing gate failed?
  naut logix agent                 Agent health and open sessions.
  naut logix browse                Comm paths the agent knows, each marked
                                       live, STALE or no answer.
  naut logix convert <in> <out>    ACD <-> L5X <-> L5K, either direction.
  naut logix build <project.ACD>   Compile the logic. No controller, no
                                       risk — this is CI for control code.
  naut logix push <project> <rungs.L5X>
                                       Import rungs into a routine offline.
  naut logix push --comm-path <path> --project <dir> <rungs.L5X>
                                       ONLINE EDIT: import rungs into the
                                       program the controller is RUNNING.
                                       Takes no project file — it uploads
                                       what is running, edits that, and with
                                       --finalize sends it back and assembles.
                                       --project's target.logix names the
                                       controller and says writes: allowed.
  naut logix download <proj.ACD>   Download a project to a controller.
                                       Prints what it would lose and keeps the controller's
                                       own project in a file; then --yes --confirm <name>
                                       --plan <token> STOPS it and resets tags. Needs
                                       --project <dir> whose target.logix names the
                                       controller and says downloads: allowed
                                       (its agent and serial, when set, must match);
                                       records an audit entry in its audit.path.
  naut logix mode [--yes run|program] (<project-dir> | --comm-path <p> [--project <dir>])
                                       Read the controller's mode, or
                                       change it (--yes: Program stops the
                                       logic, Run starts it). The project's
                                       target: logix names the controller;
                                       a change needs the project, saying
                                       writes: allowed; with its audit.path,
                                       a change is recorded there (intent,
                                       outcome).
  naut logix drift <repo.L5X>      Does the controller still match the
                                       repo? --comm-path names the controller;
                                       --logic compares logic only, never
                                       the tag values a running controller
                                       keeps changing.
  naut logix diff [--project dir] [-v] [--json] [--ignore-values] <upload.L5X>
                                       Would the L5X the writer sends for the
                                       project change anything in this
                                       upload? Per item: SAME,
                                       EQUIVALENT-TEXT (comments, case,
                                       16#FF vs 255: listed, exit 0),
                                       CHANGED (exit 1), REFUSED or
                                       NOT-CARRIED (exit 3), usage or a
                                       file that does not parse (exit 2).
                                       --ignore-values leaves the tags'
                                       values out, which a running controller
                                       moves, and lists the block settings that
                                       differ: enough before an online edit,
                                       not before a download.
  naut logix upload (<project-dir> | --comm-path <p>) [-o file.L5X [--keep-acd]]
                                       What is really in the controller,
                                       as L5X (stdout by default; --detailed
                                       for a detailed export). Reads only.
  naut logix deploy [dir]          Write the project's ladder program as a
                                       Logix project, build it, and put it
                                       on the controller named by
                                       target: logix — as an online edit
                                       (--online) or a download
                                       (--download prints its plan and the
                                       command that confirms it). Experimental.
                                       "naut logix deploy -h" for the flags.

Import flags:
  --out         Output directory (default ".")
  --types-out   Type declarations file (default "logix_types.st")
  --tags-out    Tag file to emit (default "tags/logix.yaml"); compose it
                with tag-files:
  --scope       Tags to emit: "" for controller-scoped (default), a program
                name, or "*" for every scope
  --skip        Comma-separated globs to leave OUT of the tag file, for tags
                the project declares by hand
  --constants   Include Logix Constant tags (left out by default: the
                controller will not let anything write them)
  --all-types   Also emit the module-defined and product-defined shapes the
                export carries. There are hundreds and none is project code.

Graph flags:
  --aois        Include routines inside Add-On Instruction definitions

Normalize flags:
  -o            Write here instead of stdout
  --pin-ids     Also pin DataExchangeId and ProjectSN. Both are real
                identity and stable across a re-export, so they survive by
                default.
  --drop-l5k    Drop the redundant <Data Format="L5K"> copy of every value.
                Halves the diff of a value change; the result no longer
                imports, so it is for comparison, not round-tripping.
  --check       Compare against a second export and exit 1 if they differ
                once normalized. Drift detection, in one command.
  --logic       With --check: compare logic only — programs, routines,
                rung text and comments, tag names, scopes and types, never
                values — and list each difference. The comparison for a
                write-back against the export it was imported from.
`

func runLogix(args []string) int {
	if len(args) < 1 {
		fmt.Fprint(os.Stderr, logixUsage)
		return 2
	}
	switch args[0] {
	case "-h", "--help", "help":
		fmt.Print(logixUsage)
		return 0
	case "import":
		return runLogixImport(args[1:])
	case "graph":
		return runLogixGraph(args[1:])
	case "normalize":
		return runLogixNormalize(args[1:])
	case "info":
		return runLogixInfo(args[1:])
	case "write":
		return runLogixWrite(args[1:])
	case "deploy":
		return runLogixDeploy(args[1:])
	case "mode":
		return runLogixMode(args[1:])
	case "emulate":
		return runLogixEmulate(args[1:])
	case "serve":
		return runLogixServe(args[1:])
	case "probe":
		return runLogixProbe(args[1:])
	case "agent":
		return runLogixAgent(args[1:])
	case "browse":
		return runLogixBrowse(args[1:])
	case "convert":
		return runLogixConvert(args[1:])
	case "build":
		return runLogixBuild(args[1:])
	case "push":
		return runLogixPush(args[1:])
	case "download":
		return runLogixDownload(args[1:])
	case "drift":
		return runLogixDrift(args[1:])
	case "diff":
		return runLogixDiff(args[1:])
	case "base":
		return runLogixBase(args[1:])
	case "pull":
		return runLogixPull(args[1:])
	case "upload":
		return runLogixUpload(args[1:])
	default:
		fmt.Fprintf(os.Stderr, "naut logix: unknown subcommand %q\n\n%s\n%s",
			args[0], logixUsage, logixAgentUsage)
		return 2
	}
}

func runLogixImport(args []string) int {
	fs := flag.NewFlagSet("logix import", flag.ContinueOnError)
	outDir := fs.String("out", ".", "output directory")
	typesOut := fs.String("types-out", "logix_types.st", "type declarations file")
	tagsOut := fs.String("tags-out", "tags/logix.yaml", "tag file to emit")
	scope := fs.String("scope", "", `tags to emit: "" controller-scoped, a program name, or "*"`)
	skip := fs.String("skip", "", "comma-separated globs to leave OUT of the tag file")
	constants := fs.Bool("constants", false, "include Logix Constant tags")
	allTypes := fs.Bool("all-types", false, "also emit module- and product-defined shapes")
	projectDir := fs.String("project", "", "write the export as a whole nautilus project into this directory")
	programs := fs.String("programs", "", "with --project: comma-separated Logix programs to import (default all)")
	commPath := fs.String("comm-path", "", "with --project: the FactoryTalk Linx path for the manifest's target")
	host := fs.String("host", "", "with --project: the controller's EtherNet/IP address for the manifest's target")
	verbose := fs.Bool("verbose", false, "with --project: list every note, not one line per kind of \"not measured on a controller\" note")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: naut logix import [flags] <file.L5X>")
		return 2
	}
	raw, err := os.ReadFile(fs.Arg(0))
	if err != nil {
		fmt.Fprintln(os.Stderr, "naut logix import:", err)
		return 1
	}
	f, err := l5x.Parse(raw)
	if err != nil {
		fmt.Fprintf(os.Stderr, "naut logix import: %s: %v\n", fs.Arg(0), err)
		return 1
	}
	if *projectDir != "" {
		if code := runLogixImportProject(f, *projectDir, importer.Options{
			Programs: splitPatterns(*programs), CommPath: *commPath, Host: *host, Source: filepath.Base(fs.Arg(0)),
			KeptTags: keptTagsByImport(raw),
		}, *verbose); code != 0 {
			return code
		}
		writeImportBase(*projectDir, f, raw)
		return 0
	}

	// The types the tags actually bind are the roots, so the generated
	// file declares what the tag file refers to and not a controller's
	// worth of shapes nothing uses.
	opts := l5x.TypesOptions{All: *allTypes}
	if !*allTypes {
		opts.Roots = typeRoots(f, *scope)
	}
	src, unresolved, err := l5x.Types(f, opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, "naut logix import:", err)
		return 1
	}
	// A tag may only claim a type the generated file declares. One that
	// cannot be rendered — an opaque firmware structure — leaves its tag
	// untyped rather than pointing at something that does not exist.
	known := declaredTypes(src)
	tagsYAML, err := l5x.TagsYAML(f, l5x.TagsOptions{
		Scope:      *scope,
		Skip:       splitPatterns(*skip),
		KnownTypes: known,
		Constants:  *constants,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "naut logix import:", err)
		return 1
	}

	typesPath := filepath.Join(*outDir, *typesOut)
	tagsPath := filepath.Join(*outDir, *tagsOut)
	if err := writeUnder(typesPath, []byte(logixTypesHeader(f)+src)); err != nil {
		fmt.Fprintln(os.Stderr, "naut logix import:", err)
		return 1
	}
	if err := writeUnder(tagsPath, tagsYAML); err != nil {
		fmt.Fprintln(os.Stderr, "naut logix import:", err)
		return 1
	}

	for _, u := range unresolved {
		fmt.Fprintf(os.Stderr, "  unresolved type: %s (members of it are omitted, not guessed)\n", u)
	}
	fmt.Printf("wrote %s (%d types) and %s (%d tags)\n",
		typesPath, len(known), tagsPath, countTags(tagsYAML))
	fmt.Printf("compose the tags with `tag-files: [%s]`\n", *tagsOut)
	return 0
}

// runLogixImportProject writes the brownfield import and its report.
func runLogixImportProject(f *l5x.File, dir string, opts importer.Options, verbose bool) int {
	opts.Written = writtenByImport
	p, err := importer.Import(f, opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, "naut logix import:", err)
		return 1
	}
	if p.Files[importer.DefinitionsFile] != nil {
		// Checked before anything is written: a file of that name somebody
		// else put there is not the import's to replace.
		old := filepath.Join(dir, importer.DefinitionsFile)
		if raw, err := os.ReadFile(old); err == nil && !strings.Contains(string(raw), importer.DefinitionsMark) {
			fmt.Fprintf(os.Stderr, "naut logix import: %s is not from an import, and this one writes a file of that name: move yours away and run the import again; nothing written\n", old)
			return 1
		}
	}
	names := make([]string, 0, len(p.Files))
	for name := range p.Files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if err := writeUnder(filepath.Join(dir, filepath.FromSlash(name)), p.Files[name]); err != nil {
			fmt.Fprintln(os.Stderr, "naut logix import:", err)
			return 1
		}
		fmt.Println("wrote", filepath.Join(dir, filepath.FromSlash(name)))
	}
	if err := writePullRecord(dir, f.Controller.Name, p.Files); err != nil {
		fmt.Fprintf(os.Stderr, "naut logix import: warning: %s is not written, so a later pull cannot tell who changed a file: %v\n", pullRecordName, err)
	}
	if p.Files[importer.DefinitionsFile] == nil {
		if err := removeStaleDefinitions(dir, importer.DefinitionsFile, importer.DefinitionsMark); err != nil {
			fmt.Fprintf(os.Stderr, "naut logix import: warning: an older %s is left: %v\n", importer.DefinitionsFile, err)
		}
	}
	fmt.Printf("%s, %d complete; %s, %d carried\n",
		plural(p.Routines, "ladder routine"), p.Complete, plural(p.Rungs, "rung"), p.Imported)
	if p.ProtectedRoutines+p.ProtectedPrograms > 0 {
		var what []string
		if p.ProtectedRoutines > 0 {
			what = append(what, plural(p.ProtectedRoutines, "routine"))
		}
		if p.ProtectedPrograms > 0 {
			what = append(what, plural(p.ProtectedPrograms, "program"))
		}
		fmt.Printf("+ %s source-protected, not carried: naut cannot read them; a write onto an upload keeps them as the controller has them, and no tag they may name is taken for unused (see the notes)\n", strings.Join(what, " and "))
	}
	if n := p.CarriedTypes + p.CarriedAOIs; n > 0 {
		fmt.Printf("%s and %s no program here uses are kept as the controller has them in %s; %s\n", plural(p.CarriedTypes, "type"), plural(p.CarriedAOIs, "Add-On Instruction"), importer.DefinitionsFile, howKeptGoBack(dir))
	}
	if p.KeptTags > 0 {
		verb := "hold"
		if p.KeptTags == 1 {
			verb = "holds"
		}
		fmt.Printf("%s %s values the program files cannot state; %s keeps their data as the export has it, and a download that starts such a tag at the project's value starts it there instead\n", plural(p.KeptTags, "tag"), verb, importer.DefinitionsFile)
	}
	for _, u := range p.UnkeptTags {
		fmt.Printf("%s does not keep the data of tag %s, so naut logix diff reads it REFUSED as before\n", importer.DefinitionsFile, u)
	}
	if rs := p.KeptReasons(); len(rs) > 0 {
		fmt.Printf("%s of them kept as Logix text (@logix verbatim: written back unchanged, never run by nautilus), by reason: %s\n", plural(p.Verbatim, "rung"), strings.Join(rs, ", "))
	}
	if rs := p.Reasons(); len(rs) > 0 {
		fmt.Println("rungs not carried, by reason:", strings.Join(rs, ", "))
	}
	fbdTotal, fbdComplete := 0, 0
	for _, r := range p.RoutineResults {
		if r.Language == "fbd" && r.File != "" {
			fbdTotal++
			if r.Complete {
				fbdComplete++
			}
		}
	}
	if fbdTotal > 0 {
		fmt.Printf("%s, %d complete\n", plural(fbdTotal, "FBD routine"), fbdComplete)
	}
	for _, line := range projectNoteLines(p.Notes, verbose) {
		fmt.Println(line)
	}
	fmt.Println(deployKeysLine(opts))
	switch n := p.Routines - p.Complete + fbdTotal - fbdComplete; {
	case n == 1:
		fmt.Println("1 routine is incomplete: its file says so in the header, and `naut logix deploy` of it would leave logic out.")
	case n > 1:
		fmt.Printf("%d routines are incomplete: their files say so in the header, and `naut logix deploy` of one would leave logic out.\n", n)
	}
	return 0
}

// deployKeysLine says which target.logix keys the import left out and what
// each is for, and only calls one needed that is: a deploy needs the
// comm-path. The agent is optional ($NAUTILUS_LOGIXD_URL, then the default
// URL; a key pins it), and the host is for `naut logix serve` and online
// edits. writes, downloads and serial are left out on purpose: they are the
// user's own edit.
func deployKeysLine(opts importer.Options) string {
	var parts []string
	if opts.CommPath == "" {
		parts = append(parts, "comm-path is needed to deploy (the FactoryTalk Linx path to the controller; set it, or import again with --comm-path)")
	}
	if opts.Host == "" {
		parts = append(parts, "host is for naut logix serve and online edits (the controller's address; set it, or import again with --host)")
	}
	parts = append(parts, "agent is optional: the logixd URL comes from $NAUTILUS_LOGIXD_URL, then the default, unless you pin one with agent")
	return "target.logix in " + project.ManifestName + ": " + strings.Join(parts, "; ") + ". writes:, downloads: and serial: are yours to add when you want them; the import never sets them"
}

// projectNoteLines are the import's notes that are not about one rung, one
// line each, except that notes that say the same thing in the same words (the
// "not measured on a controller" ones, #1842, repeated once per routine)
// fold into one line: the note, a count and the places. Notes that differ in
// any word, in the instruction they name or in whether nautilus faults the
// scan, stay on lines of their own, so what a note says is never only behind
// --verbose. verbose keeps every note on a line of its own.
func projectNoteLines(notes []importer.Note, verbose bool) []string {
	var lines []string
	type group struct {
		first  importer.Note
		owners []string
		n      int
		at     int // its place in lines
	}
	groups := map[string]*group{}
	for _, n := range notes {
		if n.Rung >= 0 {
			continue
		}
		if verbose || !strings.Contains(n.Text, stmap.NotMeasured) {
			lines = append(lines, "  note: "+n.String())
			continue
		}
		key := n.Reason + "\x00" + n.Why + "\x00" + n.Text
		g := groups[key]
		if g == nil {
			g = &group{first: n, at: len(lines)}
			groups[key] = g
			lines = append(lines, "")
		}
		g.n++
		if n.Owner != "" && !slices.Contains(g.owners, n.Owner) {
			g.owners = append(g.owners, n.Owner)
		}
	}
	for _, g := range groups {
		if g.n == 1 {
			lines[g.at] = "  note: " + g.first.String()
			continue
		}
		one := g.first
		one.Owner = ""
		lines[g.at] = fmt.Sprintf("  note: %s (%s; in %s; --verbose lists each)", one.String(), plural(g.n, "time"), strings.Join(g.owners, ", "))
	}
	return lines
}

// howKeptGoBack says what sends the kept definitions of the project in dir.
func howKeptGoBack(dir string) string {
	m, err := project.ReadManifest(os.DirFS(dir), "")
	switch {
	case err == nil && m.Target != nil && m.Target.Logix != nil && len(m.Target.Logix.Programs) > 0:
		return "naut logix write --onto and an online edit leave the controller's own in place"
	case err == nil && len(m.Tasks) == 1 && writer.Language(m.Tasks[0].Program) == "fbd":
		return "a download or an online edit of the program leaves the controller's own in place"
	case err == nil && len(m.Tasks) == 1:
		return "a write or download of the whole project sends them back unchanged"
	}
	return severalTasks
}

// countTags counts the entries in a rendered tag file.
func countTags(raw []byte) int {
	n := 0
	for _, line := range bytes.Split(raw, []byte("\n")) {
		if bytes.HasPrefix(line, []byte("- { name:")) {
			n++
		}
	}
	return n
}

// typeRoots collects the types the emitted tags actually bind.
func typeRoots(f *l5x.File, scope string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(t *l5x.Tag) {
		if t.DataType == "" || seen[t.DataType] {
			return
		}
		seen[t.DataType] = true
		out = append(out, t.DataType)
	}
	if f.Controller == nil {
		return nil
	}
	if scope == "" || scope == "*" {
		for _, t := range f.Controller.Tags {
			add(t)
		}
	}
	for _, p := range f.Controller.Programs {
		if scope == "*" || scope == p.Name {
			for _, t := range p.Tags {
				add(t)
			}
		}
	}
	// Every hand-authored UDT comes along regardless: they are the
	// project's own vocabulary, and a project usually wants the type even
	// where no tag of it happens to be declared yet.
	for _, dt := range f.Controller.DataTypes {
		if dt.User() && !seen[dt.Name] {
			seen[dt.Name] = true
			out = append(out, dt.Name)
		}
	}
	sort.Strings(out)
	return out
}

// declaredTypes reads back the names the generated ST actually declares.
func declaredTypes(src string) map[string]bool {
	out := map[string]bool{}
	for _, line := range strings.Split(src, "\n") {
		name, rest, ok := strings.Cut(strings.TrimSpace(line), " : ")
		if ok && strings.HasPrefix(rest, "STRUCT") {
			out[name] = true
		}
	}
	return out
}

func logixTypesHeader(f *l5x.File) string {
	name := f.TargetName
	if name == "" && f.Controller != nil {
		name = f.Controller.Name
	}
	return fmt.Sprintf(`(* Generated by `+"`naut logix import`"+` from the %s L5X export.
   Do not edit — re-run the import.

   These are the controller's own UDTs as IEC types. A Logix UDT's BOOL
   members are exported as BIT overlays on a hidden byte host; the bits are
   declared as the BOOLs they were authored as, each with the host and bit it
   is (@logix bit), so a write of the type gives the hosts back. *)
`, name)
}

func writeUnder(path string, data []byte) error {
	if dir := filepath.Dir(path); dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return os.WriteFile(path, data, 0o644)
}

// runLogixGraph mirrors `naut ld graph`: the render model as JSON on
// stdout, {"error": "..."} and exit 1 on failure, so an editor can consume
// either without special-casing the source language.
func runLogixGraph(args []string) int {
	fs := flag.NewFlagSet("logix graph", flag.ContinueOnError)
	aois := fs.Bool("aois", false, "include Add-On Instruction routines")
	list := fs.Bool("list", false, "emit the project outline instead of a routine")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	var err error
	enc := json.NewEncoder(os.Stdout)
	if fs.NArg() < 1 || fs.NArg() > 2 {
		fmt.Fprint(os.Stderr, logixUsage)
		return 2
	}
	// The outline is the whole project: a routine to select would be
	// ignored, and ignoring an argument reads like it was obeyed.
	if *list && fs.NArg() == 2 {
		fmt.Fprintln(os.Stderr, "naut logix graph: --list outlines the whole project; drop the routine name")
		return 2
	}
	if *list && *aois {
		fmt.Fprintln(os.Stderr, "naut logix graph: --list always lists Add-On Instructions; drop -aois")
		return 2
	}
	// "-" reads the export from stdin, exactly as `naut ld graph -`
	// does. That is not a convenience: the revision diff graphs a git blob,
	// which has no path, so without stdin the diff cannot work on L5X.
	var f *l5x.File
	if fs.Arg(0) == "-" {
		raw, rerr := io.ReadAll(os.Stdin)
		if rerr != nil {
			_ = enc.Encode(map[string]string{"error": rerr.Error()})
			return 2
		}
		f, err = l5x.Parse(raw)
	} else {
		f, err = l5x.ParseFile(fs.Arg(0))
	}
	if err != nil {
		_ = enc.Encode(map[string]string{"error": err.Error()})
		return 2
	}
	if *list {
		_ = enc.Encode(l5x.ProjectOutline(f))
		return 0
	}
	routine := ""
	if fs.NArg() == 2 {
		routine = fs.Arg(1)
	}
	// An FBD routine draws as the FBD model, which the extension renders
	// in the FBD preview; an ST routine as its text; everything else as
	// the ladder model.
	m, err := l5x.Draw(f, l5x.LadderOptions{Routine: routine, AOIs: *aois})
	if err != nil {
		// "no-ladder" lets a viewer tell an export with nothing to draw as
		// ladder (hardware only, or other languages only) from a broken one.
		var nl *l5x.NoLadderError
		if errors.As(err, &nl) {
			_ = enc.Encode(map[string]any{"error": err.Error(), "kind": "no-ladder", "routines": len(nl.Routines)})
			return 1
		}
		_ = enc.Encode(map[string]string{"error": err.Error()})
		return 1
	}
	_ = enc.Encode(m)
	return 0
}

func runLogixNormalize(args []string) int {
	fs := flag.NewFlagSet("logix normalize", flag.ContinueOnError)
	out := fs.String("o", "", "write here instead of stdout")
	pinIDs := fs.Bool("pin-ids", false, "also pin DataExchangeId and ProjectSN")
	dropL5K := fs.Bool("drop-l5k", false, "drop the redundant L5K copy of every value")
	check := fs.String("check", "", "compare against this export and exit 1 if they differ")
	logic := fs.Bool("logic", false, "with --check: compare logic only, and list each difference")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: naut logix normalize [flags] <file.L5X>")
		return 2
	}
	if *logic && *check == "" {
		fmt.Fprintln(os.Stderr, "naut logix normalize: --logic compares two exports; give the second with --check")
		return 2
	}
	opts := l5x.NormalizeOptions{PinIDs: *pinIDs, DropL5K: *dropL5K}
	raw, err := os.ReadFile(fs.Arg(0))
	if err != nil {
		fmt.Fprintln(os.Stderr, "naut logix normalize:", err)
		return 1
	}
	if *check != "" {
		other, err := os.ReadFile(*check)
		if err != nil {
			fmt.Fprintln(os.Stderr, "naut logix normalize:", err)
			return 1
		}
		if *logic {
			return logicCheck(fs.Arg(0), raw, *check, other)
		}
		if l5x.Equivalent(raw, other, opts) {
			fmt.Printf("%s and %s are the same project\n", fs.Arg(0), *check)
			return 0
		}
		fmt.Printf("%s and %s differ\n", fs.Arg(0), *check)
		return 1
	}
	norm := l5x.Normalize(raw, opts)
	if *out == "" {
		os.Stdout.Write(norm)
		return 0
	}
	if err := writeUnder(*out, norm); err != nil {
		fmt.Fprintln(os.Stderr, "naut logix normalize:", err)
		return 1
	}
	fmt.Fprintf(os.Stderr, "wrote %s\n", *out)
	return 0
}

// logicCheck is `normalize --check --logic`: drift --logic's comparison
// between two exports on disk — programs, routines, every rung's text and
// comment, every tag's name, scope and type; never a value — with each
// difference listed. It is how a write-back is compared with the export
// it was imported from, whose envelope (a full project against a lean
// export, attribute order, the L5K copy of each value) always differs.
func logicCheck(aPath string, a []byte, bPath string, b []byte) int {
	fa, err := l5x.Parse(a)
	if err != nil {
		fmt.Fprintln(os.Stderr, "naut logix normalize:", aPath, err)
		return 1
	}
	fb, err := l5x.Parse(b)
	if err != nil {
		fmt.Fprintln(os.Stderr, "naut logix normalize:", bPath, err)
		return 1
	}
	diffs := l5x.LogicDiff(l5x.LogicOf(fa), l5x.LogicOf(fb))
	if len(diffs) == 0 {
		fmt.Printf("%s and %s have the same logic\n", aPath, bPath)
		return 0
	}
	fmt.Printf("%d logic difference(s) between %s (first) and %s (second):\n", len(diffs), aPath, bPath)
	for _, d := range diffs {
		fmt.Println("  " + d)
	}
	return 1
}

func runLogixInfo(args []string) int {
	fs := flag.NewFlagSet("logix info", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: naut logix info <file.L5X>")
		return 2
	}
	f, err := l5x.ParseFile(fs.Arg(0))
	if err != nil {
		fmt.Fprintln(os.Stderr, "naut logix info:", err)
		return 1
	}
	c := f.Controller
	kind := "whole project"
	if f.Partial() {
		kind = "partial export of a " + strings.ToLower(f.TargetType)
	}
	fmt.Printf("%s — %s, Studio 5000 %s\n", f.TargetName, kind, f.SoftwareRevision)
	fmt.Printf("controller %s (%s, v%s.%s), exported %s\n",
		c.Name, c.ProcessorType, c.MajorRev, c.MinorRev, f.ExportDate)

	user, other := 0, 0
	for _, dt := range c.DataTypes {
		if dt.User() {
			user++
		} else {
			other++
		}
	}
	documented := 0
	for _, t := range c.Tags {
		if t.Description != "" {
			documented++
		}
	}
	fmt.Printf("%d user UDTs (%d module- and product-defined), %d AOIs\n", user, other, len(c.AOIs))
	fmt.Printf("%d controller tags, %d documented\n", len(c.Tags), documented)
	for _, p := range c.Programs {
		byType := map[string]int{}
		rungs := 0
		for _, r := range p.Routines {
			byType[r.Type]++
			rungs += len(r.Rungs)
		}
		kinds := make([]string, 0, len(byType))
		for k, n := range byType {
			kinds = append(kinds, fmt.Sprintf("%d %s", n, k))
		}
		sort.Strings(kinds)
		fmt.Printf("program %s: %d tags, %s, %d rungs\n",
			p.Name, len(p.Tags), strings.Join(kinds, ", "), rungs)
	}
	return 0
}

// runLogixWrite is the nautilus → Logix writer: one ladder program in,
// one L5X controller project out. The flags are the project envelope the
// program lands in. For the task program of a project with target: logix
// the envelope, the tags' seeds and the hardware configuration
// (target.logix.hardware) come from nautilus.yaml, as for a deploy, and a
// flag given overrides one of them.
func runLogixWrite(args []string) int {
	fs := flag.NewFlagSet("logix write", flag.ContinueOnError)
	out := fs.String("o", "", "write the L5X here (default: stdout)")
	controller := fs.String("controller", "", "controller (project) name (default: the PROGRAM name)")
	program := fs.String("program", "", "Logix program name (default: the PROGRAM name)")
	routine := fs.String("routine", "MainRoutine", "ladder routine name")
	task := fs.String("task", "MainTask", "task name")
	period := fs.Int("period", 0, "periodic task rate in ms (0: continuous)")
	processor := fs.String("processor", "1756-L85E", "controller catalog number")
	revision := fs.String("revision", "38.11", "firmware revision, major.minor")
	software := fs.String("software", "", "Logix Designer version the export claims (default: the revision's own, 36.00 for a v36 target, 38.01 for v38)")
	date := fs.String("date", "", "ExportDate attribute (default: \"(pinned)\", so a regeneration of unchanged logic is byte-identical)")
	onto := fs.String("onto", "", "with --project: write what the project changed onto this fresh upload of the controller (a project of several Logix routines)")
	projectDir := fs.String("project", "", "with --onto: the project to write")
	var overwrite stringList
	fs.Var(&overwrite, "overwrite", "with --onto: send this routine (PROGRAM/ROUTINE) or setting (PROGRAM.TAG.PRE) though it is not known who changed it; repeatable")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *onto != "" || *projectDir != "" || len(overwrite) > 0 {
		var bad []string
		fs.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "onto", "project", "overwrite", "o":
			default:
				bad = append(bad, "--"+f.Name)
			}
		})
		switch {
		case *onto == "" || *projectDir == "" || fs.NArg() > 0:
			fmt.Fprintln(os.Stderr, "usage: naut logix write --project DIR --onto UPLOAD.L5X -o OUT.L5X [--overwrite PROGRAM/ROUTINE]...")
			if *onto == "" && *projectDir != "" {
				if left := protectedRoutinesOf(*projectDir); left != "" {
					fmt.Fprintf(os.Stderr, "naut logix write: a project is written onto a fresh upload of the controller (--onto), never alone: it is without %s, which nothing but Logix reads, so only the upload has them\n", left)
				}
			}
			return 2
		case len(bad) > 0:
			fmt.Fprintf(os.Stderr, "naut logix write: %s: not with --onto; the project and the upload say it\n", strings.Join(bad, ", "))
			return 2
		}
		return runLogixWriteOnto(*projectDir, *onto, *out, overwrite)
	}
	// Flags may follow the file too (naut logix write main.ld -o out.L5X):
	// Go's flag package stops at the first argument that is not one.
	if fs.NArg() >= 1 {
		path := fs.Arg(0)
		if err := fs.Parse(fs.Args()[1:]); err != nil {
			return 2
		}
		args = append([]string{path}, fs.Args()...)
	} else {
		args = nil
	}
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: naut logix write [flags] <program.ld>")
		return 2
	}
	path := args[0]
	raw, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, "naut logix write:", err)
		return 2
	}
	if code := checkBeforeWrite("naut logix write", path, "logix", "nothing written"); code != 0 {
		return code
	}
	_, libs, _ := stproject.PreludeSources(path, nil)
	opts := writer.Options{
		Controller: *controller, Program: *program, Routine: *routine, Task: *task,
		PeriodMs: *period, ProcessorType: *processor,
		SoftwareRevision: *software, ExportDate: *date, Libs: libs, LibNames: logixLibNames(path),
	}
	// In a project, the manifest's tags are controller tags the program may
	// name without declaring them (#177/#210).
	if dir, ok := projectDirOf(path); ok {
		m, err := project.ReadManifest(os.DirFS(dir), "")
		if err != nil {
			// A project whose manifest does not read: written without it,
			// the program would lose the tags' types, initial values and
			// descriptions without a word. naut check says what is wrong.
			fmt.Fprintf(os.Stderr, "naut logix write: the project in %s does not read: %v; fix the project (naut check), or write the program outside it\n", dir, err)
			return 2
		}
		// One routine of a recorded Logix program (target.logix.programs):
		// written alone, it would be a program of its own, its program's
		// tags controller tags. Refused until the writer gives the program
		// back whole. The path is made absolute first (projectDirOf's dir
		// is), and a path that does not place under the project fails
		// closed: refused, never written unchecked.
		if m.Target != nil && m.Target.Logix != nil && len(m.Target.Logix.Programs) > 0 {
			abs, aerr := filepath.Abs(path)
			rel, rerr := filepath.Rel(dir, abs)
			if aerr != nil || rerr != nil {
				fmt.Fprintf(os.Stderr, "naut logix write: %s cannot be placed in the project in %s, which records its Logix programs (target.logix.programs); not written\n", path, dir)
				return 2
			}
			if prog, rout := m.Target.Logix.ProgramOf(filepath.ToSlash(rel)); prog != nil {
				fmt.Fprintf(os.Stderr, "naut logix write: %s is routine %s of Logix program %s (target.logix.programs in %s), and is not written alone: it would be a program of its own. Write the project onto a fresh upload of the controller: naut logix write --project DIR --onto UPLOAD.L5X -o OUT.L5X%s\n", rel, rout.Name, prog.Name, project.ManifestName, protectedNote(prog))
				return 2
			}
		}
		{
			if opts.Tags, err = logixTagTypes(m); err != nil {
				fmt.Fprintf(os.Stderr, "naut logix write: %s: %v\n", filepath.Join(dir, project.ManifestName), err)
				return 2
			}
			// The Logix warnings the project switches off (check: disable:).
			opts.Quiet = m.Check.TargetDisabled("logix")
			// Where a READ or WRITE points, for any program of the project.
			opts.Channels = writerChannels(m.Channels)
			if m.Target != nil && m.Target.Logix != nil {
				opts.Messages = writerMessages(m.Target.Logix.Messages)
				opts.ControllerAttrs = m.Target.Logix.ControllerAttributes
				if opts.Hardware, err = logixHardware(dir, m.Target.Logix); err != nil {
					fmt.Fprintln(os.Stderr, "naut logix write:", err)
					return 2
				}
				// The hardware's Local module is held to the processor, so
				// every program of the project takes the target's processor
				// and revision with it (a flag given still wins), not only
				// the task's program below.
				set := map[string]bool{}
				fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
				if t := m.Target.Logix; !set["processor"] && t.Processor != "" {
					opts.ProcessorType = t.Processor
				}
				if t := m.Target.Logix; !set["revision"] && t.Revision != "" {
					*revision = t.Revision
				}
			}
			// The project's aliases (tags: and tag files, the I/O list's
			// rack rows), for every program of it, not only the task's: a
			// program written without them would carry each as a plain tag.
			opts.Aliases = manifestAliases(m)
			opts.LogixAttrs = manifestLogixAttrs(m)
		}
		// The project's deployed program: write what `naut logix deploy`
		// would send — the target: logix envelope, the task's rate and the
		// tags' seeds, descriptions and aliases — so an imported project
		// writes back where it came from (#276). A flag given still wins.
		if p, err := loadLogixProject(dir); err == nil && samePath(p.program, path) {
			set := map[string]bool{}
			fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
			from := func(name string, dst *string, v string) {
				if !set[name] && v != "" {
					*dst = v
				}
			}
			t := p.target
			from("controller", &opts.Controller, t.Controller)
			from("program", &opts.Program, t.Program)
			from("routine", &opts.Routine, t.Routine)
			from("task", &opts.Task, t.Task)
			from("processor", &opts.ProcessorType, t.Processor)
			from("revision", revision, t.Revision)
			if !set["period"] {
				opts.PeriodMs = t.PeriodMs
			}
			opts.Inits, opts.Descs, opts.Aliases, opts.Side = t.Inits, t.Descs, t.Aliases, t.Side
			opts.LogixAttrs, opts.ProgramTags = t.LogixAttrs, t.ProgramTags
			opts.AllTags, opts.ControllerScoped, opts.Hardware = t.AllTags, t.ControllerScoped, t.Hardware
			opts.Definitions = p.definitions.send()
		} else if he, pe, de := (*hardwareError)(nil), (*projectError)(nil), (*definitionsError)(nil); errors.As(err, &he) || errors.As(err, &pe) || errors.As(err, &de) {
			// A hardware configuration, a definitions file or an
			// instance's set:, that cannot be read: say so rather than write the project without it.
			fmt.Fprintln(os.Stderr, "naut logix write:", err)
			return 2
		} else if err := definitionsLeftOut(dir, filepath.Base(path), m); err != nil {
			fmt.Fprintln(os.Stderr, "naut logix write:", err)
			return 2
		}
	}
	opts.MajorRev, opts.MinorRev, _ = strings.Cut(*revision, ".")
	if w := writer.LocalModuleWarning(opts.ProcessorType, opts.MajorRev); w != "" && opts.Hardware == nil && !opts.Quiet[writer.LocalModuleRule] {
		fmt.Fprintf(os.Stderr, "naut logix write: warning: %s [%s]\n", w, writer.LocalModuleRule)
	}
	opts.Warn = func(w string) { fmt.Fprintln(os.Stderr, "naut logix write: warning:", w) }
	doc, diags, err := writer.WriteProgram(path, string(raw), opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", path, err)
		return 2
	}
	if len(diags) > 0 {
		for _, d := range diags {
			file, line, msg := d.At(path)
			fmt.Printf("%s:%d:1: logix target: %s [%s]\n", file, line, msg, d.Rule)
		}
		fmt.Fprintf(os.Stderr, "naut logix write: %d construct(s) outside the Logix v1 subset; nothing written\n", len(diags))
		return 1
	}
	if *out == "" {
		os.Stdout.Write(doc)
		return 0
	}
	if err := os.WriteFile(*out, doc, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "naut logix write:", err)
		return 2
	}
	fmt.Fprintf(os.Stderr, "wrote %s\n", *out)
	return 0
}

// samePath reports whether two paths name the same file.
func samePath(a, b string) bool {
	x, err1 := filepath.Abs(a)
	y, err2 := filepath.Abs(b)
	return err1 == nil && err2 == nil && filepath.Clean(x) == filepath.Clean(y)
}

// projectDirOf is the directory holding the manifest that governs a source
// file: its own, or the nearest one above it.
func projectDirOf(file string) (string, bool) {
	abs, err := filepath.Abs(file)
	if err != nil {
		return "", false
	}
	dir := stproject.ProjectRoot(abs)
	if _, err := os.Stat(filepath.Join(dir, project.ManifestName)); err != nil {
		return "", false
	}
	return dir, true
}

// checkBeforeWrite runs the check `naut check --target <target>` runs
// (target "logix" or "siemens"), on the file or project being written
// (check finds its project and libraries itself), before a command
// writes or downloads from source (#1821, #1826). noun is what the refusal
// says did not happen: "nothing written" or "nothing written or downloaded".
// An error refuses: the command's
// exit code is check's, the errors are printed by file:line, nothing is
// written. Warnings print and do not block; @allow and check: disable
// silence them as in check. Standard output is moved to standard error
// while it runs, so an L5X on stdout stays clean.
func checkBeforeWrite(who, path, target, noun string) int {
	prevRender, prevVerbose, prevOut := renderScreens, checkVerbose, os.Stdout
	os.Stdout = os.Stderr
	code := runCheck([]string{"-render=false", "--target", target, path})
	os.Stdout, renderScreens, checkVerbose = prevOut, prevRender, prevVerbose
	if code != 0 {
		fmt.Fprintf(os.Stderr, "%s: naut check refuses this program (see above); %s\n", who, noun)
	}
	return code
}

// protectedNote says what a write leaves out of a program with
// source-protected routines (project.LogixProgram.Protected): "" for none.
func protectedNote(p *project.LogixProgram) string {
	if len(p.Protected) == 0 {
		return ""
	}
	return fmt.Sprintf("; program %s also has source-protected routine(s) %s, which nothing but Logix reads and no write of this project carries: the controller keeps them", p.Name, strings.Join(p.Protected, ", "))
}

// protectedRoutinesOf names the source-protected routines the project in
// dir records, "Program/Routine, ...": "" for none, or a manifest that does
// not read.
func protectedRoutinesOf(dir string) string {
	m, err := project.ReadManifest(os.DirFS(dir), "")
	if err != nil || m.Target == nil || m.Target.Logix == nil {
		return ""
	}
	var names []string
	for _, p := range m.Target.Logix.Programs {
		for _, r := range p.Protected {
			names = append(names, p.Name+"/"+r)
		}
	}
	return strings.Join(names, ", ")
}
