package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing/fstest"
	"time"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/deploy"
	"github.com/joyautomation/nautilus/logix/diff"
	"github.com/joyautomation/nautilus/logix/importer"
	"github.com/joyautomation/nautilus/logix/logixd"
	"github.com/joyautomation/nautilus/logix/writer"
)

// exitPullStopped is the exit code of a pull that stopped: both sides changed
// something, or the manifest would need an edit. Nothing was written.
const exitPullStopped = 5

func sumOf(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// pullItem is one thing a pull looked at.
type pullItem struct {
	Kind    string   `json:"kind"` // routine, tags, types, aoi, definitions, file, manifest
	Name    string   `json:"name"`
	Verdict string   `json:"verdict"` // SAME, TAKEN, ADDED, KEPT, STOPPED, MANIFEST
	Details []string `json:"details"`
}

// pullReport is the one JSON object `naut logix pull --json` prints.
type pullReport struct {
	// read is when the upload began: what the controller held then is what
	// the pull takes (markRead).
	read       time.Time
	Schema     int             `json:"schema"`
	OK         bool            `json:"ok"`
	Stopped    bool            `json:"stopped"`
	Fresh      bool            `json:"fresh"`
	Controller string          `json:"controller"`
	CommPath   string          `json:"comm_path"`
	Summary    map[string]int  `json:"summary"`
	Items      []pullItem      `json:"items"`
	Written    []string        `json:"written"`
	Warnings   []string        `json:"warnings"`
	Error      string          `json:"error,omitempty"`
	Diff       json.RawMessage `json:"diff"`
	DiffError  string          `json:"diff_error,omitempty"`
	Notes      []string        `json:"notes"`
}

func (r *pullReport) add(kind, name, verdict string, details ...string) {
	if details == nil {
		details = []string{}
	}
	r.Items = append(r.Items, pullItem{kind, name, verdict, details})
	r.Summary[strings.ToLower(verdict)]++
}

func pullKind(name string, results []importer.RoutineResult) string {
	for _, rr := range results {
		if rr.File == name {
			return "routine"
		}
	}
	switch {
	case strings.HasPrefix(name, "lib/"):
		return "aoi"
	case name == importer.DefinitionsFile:
		return "definitions"
	case strings.HasSuffix(name, ".yaml"):
		return "tags"
	case name == "logix_types.st" || strings.HasSuffix(name, "_types.st"):
		return "types"
	}
	return "file"
}

// runLogixPull is `naut logix pull --project dir [--comm-path P] [--json]`:
// upload what the controller runs, bring the project up to it, and say what
// still differs. Into an empty directory it is `naut logix import --project`
// of a fresh upload. Into an existing project it is a three-way take:
// a file only the controller changed is rewritten, one only the project
// changed is kept, one both changed stops the pull with nothing written,
// and so does anything nautilus.yaml would need changed. nautilus.yaml is
// never rewritten. It only reads the controller.
func runLogixPull(args []string) int {
	fs := flag.NewFlagSet("logix pull", flag.ContinueOnError)
	agent, token := agentFlags(fs)
	dir := fs.String("project", "", "the nautilus project to bring up to the controller (made when it does not exist)")
	commPath := fs.String("comm-path", "", "controller to upload from (default: the project's target.logix.comm-path)")
	host := fs.String("host", "", "a new project's target.logix.host")
	var take []string
	fs.Func("take", "take the controller's version of this project `file` whole, over one written by hand: its comments and rung names are replaced (repeatable; never one the project changed since the last deploy)", func(v string) error {
		take = append(take, filepath.ToSlash(filepath.Clean(v)))
		return nil
	})
	asJSON := fs.Bool("json", false, "print one JSON object on stdout instead of text")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	rep := &pullReport{Schema: 1, Summary: map[string]int{}, Items: []pullItem{}, Written: []string{}, Warnings: []string{}, Notes: []string{}, Diff: json.RawMessage("null")}
	finish := func(code int, err error) int {
		if err != nil {
			rep.Error = err.Error()
		}
		rep.OK = code == 0
		rep.Stopped = code == exitPullStopped
		emitPull(rep, *asJSON)
		return code
	}
	if fs.NArg() != 0 || *dir == "" {
		fmt.Fprintln(os.Stderr, "usage: naut logix pull --project <dir> [--comm-path <path>] [--take <file>] [--json]")
		return 2
	}
	_, statErr := os.Stat(filepath.Join(*dir, project.ManifestName))
	rep.Fresh = statErr != nil
	var local *project.Manifest
	if !rep.Fresh {
		// Only the manifest is read: a project with a file deleted is still
		// one to pull into.
		m, err := project.ReadManifest(os.DirFS(*dir), "")
		if err != nil {
			return finish(2, err)
		}
		if m.Target == nil || m.Target.Logix == nil {
			return finish(2, fmt.Errorf("%s declares no target: logix section", filepath.Join(*dir, project.ManifestName)))
		}
		local = m
		tgt := m.Target.Logix
		if *commPath == "" {
			*commPath = tgt.CommPath
		} else if tgt.CommPath != "" && *commPath != tgt.CommPath {
			return finish(2, fmt.Errorf("--comm-path %s is not the project's target.logix.comm-path %s; pass one or the other", *commPath, tgt.CommPath))
		}
		if *agent == "" && os.Getenv("NAUTILUS_LOGIXD_URL") == "" {
			*agent = tgt.Agent
		}
	}
	if *commPath == "" {
		return finish(2, errors.New("no controller: pass --comm-path, or a project whose target.logix names one"))
	}
	rep.CommPath = *commPath

	c := logixd.New(*agent, *token)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	rep.read = time.Now()
	upRaw, evs, err := c.UploadL5XKeepACD(ctx, *commPath, newRunID(), false, "", nil)
	printEvents(evs)
	if err != nil {
		var e *logixd.Error
		if errors.As(err, &e) {
			printEvents(e.Events)
		}
		return finish(1, fmt.Errorf("upload from %s: %w", *commPath, err))
	}
	uf, err := l5x.Parse(upRaw)
	if err != nil || uf.Controller == nil || uf.Partial() {
		return finish(1, fmt.Errorf("the controller's export does not read as a whole controller: %v", err))
	}
	rep.Controller = uf.Controller.Name
	// Between Accept and Assemble the upload has the old and the new rung:
	// neither is what to take, and both together are not the program.
	if zones, err := l5x.OnlineEdits(upRaw); err != nil {
		return finish(1, err)
	} else if len(zones) > 0 {
		return finish(1, fmt.Errorf("%s has online edits that are not assembled: %s. Assemble or cancel them in Studio 5000, then pull; nothing was written", rep.Controller, strings.Join(zones, "; ")))
	}

	opts := importer.Options{CommPath: *commPath, Host: *host}
	if local != nil && local.Target != nil && local.Target.Logix != nil {
		opts.Host = local.Target.Logix.Host
	}
	staged, stagedManifest, err := pullImport(uf, upRaw, local, opts)
	if err != nil {
		return finish(1, err)
	}
	for _, n := range staged.Notes {
		rep.Notes = append(rep.Notes, fmt.Sprint(n))
	}

	if rep.Fresh {
		if len(take) > 0 {
			return finish(2, errors.New("--take is for a project that has the file; this pull makes a new one"))
		}
		if code, err := pullWriteFresh(rep, *dir, staged, uf, upRaw); err != nil || code != 0 {
			return finish(code, err)
		}
	} else if code, err := pullUpdate(rep, *dir, staged, stagedManifest, uf, upRaw, local, take); err != nil || code != 0 {
		rep.Diff, rep.DiffError = pullDiff(*dir, upRaw)
		return finish(code, err)
	}
	rep.Diff, rep.DiffError = pullDiff(*dir, upRaw)
	return finish(0, nil)
}

// pullDiff is `naut logix diff --json --ignore-values` of the project as it
// stands against the upload, for the report.
func pullDiff(dir string, upRaw []byte) (json.RawMessage, string) {
	r, cause, err := logixDiffReport(dir, upRaw, true)
	if err != nil {
		return json.RawMessage("null"), err.Error()
	}
	var buf bytes.Buffer
	if err := r.WriteJSON(&buf, cause); err != nil {
		return json.RawMessage("null"), err.Error()
	}
	return json.RawMessage(bytes.TrimSpace(buf.Bytes())), ""
}

// pullQuietly runs fn with what it prints to stdout sent to stderr, so stdout
// stays the one JSON object.
func pullQuietly(fn func()) {
	old := os.Stdout
	os.Stdout = os.Stderr
	defer func() { os.Stdout = old }()
	fn()
}

func pullWriteFresh(rep *pullReport, dir string, p *importer.Project, uf *l5x.File, upRaw []byte) (int, error) {
	names := pullSortedKeys(p.Files)
	// A directory with files of the project's names is not a place to start
	// one: nothing is written over them.
	var clash []string
	for _, name := range append(append([]string{}, names...), pullRecordName, deploy.BaseName) {
		if !filepath.IsLocal(filepath.FromSlash(name)) {
			return 1, fmt.Errorf("the import names a file outside the project (%q): nothing written", name)
		}
		if old, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name))); err == nil && !bytes.Equal(old, p.Files[name]) {
			clash = append(clash, name)
		}
	}
	if len(clash) > 0 {
		return 2, fmt.Errorf("%s has no nautilus.yaml but already holds %s: pull into an empty directory, or into the project", dir, strings.Join(clash, ", "))
	}
	if err := writeAllOrNone(dir, p.Files); err != nil {
		return 1, err
	}
	for _, name := range names {
		rep.Written = append(rep.Written, name)
		if name != project.ManifestName {
			rep.add(pullKind(name, p.RoutineResults), name, "ADDED")
		}
	}
	// The base is part of the project: a project that records its programs
	// and has no base would ask for every changed routine by name. Not
	// written is an error, as it is for an update.
	b, err := importBase(dir, uf, upRaw)
	if err != nil {
		return 1, fmt.Errorf("files written, but %s is not: %w; import the project again from a fresh upload", deploy.BaseName, err)
	}
	if b != nil {
		if err := b.Write(dir); err != nil {
			return 1, fmt.Errorf("files written, but %s is not: %w; import the project again from a fresh upload", deploy.BaseName, err)
		}
		rep.Written = append(rep.Written, deploy.BaseName)
	}
	if err := writePullRecord(dir, uf.Controller.Name, p.Files); err != nil {
		return 1, err
	}
	markRead(dir, rep.read)
	rep.Written = append(rep.Written, pullRecordName)
	return 0, nil
}

func pullSortedKeys(m map[string][]byte) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// pullUpdate judges every file of the staged import against the project and
// the record, and writes only if nothing stops it. takeWhole names the files
// of the project's own that may be replaced by the import's.
func pullUpdate(rep *pullReport, dir string, p *importer.Project, staged *project.Manifest, uf *l5x.File, upRaw []byte, local *project.Manifest, takeWhole []string) (int, error) {
	if b, err := deploy.ReadBase(dir); err == nil && b != nil {
		if err := b.CheckController(uf); err != nil {
			rep.add("manifest", project.ManifestName, "MANIFEST", fmt.Sprintf("%v: the project was made from another controller; import it again from this one's export", err))
		}
	}
	// What nautilus.yaml would need.
	if staged != nil && staged.Target != nil && staged.Target.Logix != nil && local != nil && local.Target != nil && local.Target.Logix != nil {
		sl, ll := staged.Target.Logix, local.Target.Logix
		pullManifestDiff(rep, sl, ll)
		pullTasksDiff(rep, staged.Tasks, local.Tasks)
	}
	rec, err := readPullRecord(dir)
	if err != nil {
		return 1, err
	}
	asked := map[string]bool{}
	for _, name := range takeWhole {
		asked[name] = true
	}
	// Ladder files of the project's own that only the controller changed get
	// its changed rungs. What the project would then be is what is compared.
	// One that agrees as it is needs none: the import may show what only runs
	// (a preset the logic writes).
	hand := handChanged(dir, p, rec, asked)
	var agreed *agreement
	if len(hand) > 0 {
		if agreed, err = agreementOf(dir, upRaw, true); err != nil {
			agreed = &agreement{failed: err}
		}
		hand = slices.DeleteFunc(hand, func(name string) bool { return agreed.file(name, p.RoutineResults) })
	}
	merges := mergePulled(dir, hand, p, uf, upRaw, local)
	compared := dir
	if len(merges.files) > 0 {
		agreed = nil
		staged, done, err := stagedProject(dir, merges.files)
		if err != nil {
			return 1, err
		}
		defer done()
		compared = staged
	}
	// Compared once more at most, and only when a file's text does not settle it.
	agree := func() *agreement {
		if agreed == nil {
			var err error
			if agreed, err = agreementOf(compared, upRaw, true); err != nil {
				agreed = &agreement{failed: err}
			}
		}
		return agreed
	}
	next := newPullRecord(uf.Controller.Name)
	if rec != nil {
		next.Presets = rec.Presets
	}
	// The sources the project's files say they are from (headedAs).
	var sources []string
	for _, name := range pullSortedKeys(p.Files) {
		if !filepath.IsLocal(filepath.FromSlash(name)) {
			continue
		}
		b, _ := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
		if words := sourceWords(b); words != "" && !slices.Contains(sources, words) {
			sources = append(sources, words)
		}
	}
	var take []string
	for _, name := range pullSortedKeys(p.Files) {
		if name == project.ManifestName {
			continue
		}
		if !filepath.IsLocal(filepath.FromSlash(name)) {
			return 1, fmt.Errorf("the import names a file outside the project (%q): nothing written", name)
		}
		kind := pullKind(name, p.RoutineResults)
		ctl := p.Files[name]
		cur, rerr := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
		was := ""
		if rec != nil {
			was = rec.Files[name]
		}
		next.Files[name] = sumOf(ctl)
		// ctl is compared under the date the project's file has; a file
		// taken gets the upload's own.
		dated := datedAs(ctl, cur)
		if rec.deployed(name) {
			// The project's own file, as a deploy left the two.
			curSum := noProjectFile
			if rerr == nil {
				curSum = sumOf(cur)
			}
			mine := curSum != rec.Project[name]
			same := controllerSame(rec, name, dated)
			// An import's own file is taken as any; a hand-written one
			// only when it is asked for by name.
			ours := rerr == nil && handWritten(rec, name, cur)
			_, isMerged := merges.files[name]
			var added []string // tags no file can take
			if !same && agree().file(name, p.RoutineResults) {
				added = agree().newTags(rec, name, p.RoutineResults)
			}
			switch {
			case same && !mine:
				rep.add(kind, name, "SAME", rec.Asides[name]...)
				next.carry(rec, name)
			case len(added) > 0 && !asked[name]:
				out := "--take " + name + " leaves the tag there and this file as it is, and later pulls say it"
				if isMerged {
					out = "take the controller's file whole with --take " + name + ", which replaces its comments and rung names"
				}
				rep.add(kind, name, "STOPPED", append(append([]string{"changed on the controller since the last deploy, by what this file cannot hold"}, added...), "take the tag out in Studio 5000 or give it another type and pull again, or "+out)...)
			case same:
				rep.add(kind, name, "KEPT", "changed in the project only; the controller's is as at the last deploy")
				next.carry(rec, name)
			case isMerged && agree().file(name, p.RoutineResults):
				rep.add(kind, name, "TAKEN", append([]string{"changed on the controller only; the rungs it did not change are as they were"}, append(merges.did[name], agree().asides(name, p.RoutineResults)...)...)...)
				take = append(take, name)
				next.settle(name, ctl, sumOf(merges.files[name]), agree().asides(name, p.RoutineResults))
			case !isMerged && agree().file(name, p.RoutineResults):
				rep.add(kind, name, "SAME", append([]string{"both sides hold the change"}, agree().asides(name, p.RoutineResults)...)...)
				next.settle(name, ctl, sumIf(cur, rerr), agree().asides(name, p.RoutineResults))
				if len(added) > 0 {
					delete(asked, name) // it took the tag into the record
				}
			case mine:
				rep.add(kind, name, "STOPPED", "changed on both sides since the last deploy: put the controller's change in the project by hand and pull again")
			case rerr != nil:
				rep.add(kind, name, "STOPPED", append([]string{"changed on the controller since the last deploy, and the project keeps this in files of its own: put the change in by hand and pull again"}, agree().lines(name)...)...)
			case ours && !asked[name] && kind != "routine":
				rep.add(kind, name, "STOPPED", append(append([]string{"changed on the controller only, but this file has comments or a layout of the project's own, which a pull would replace"}, agree().lines(name)...), "put the change in by hand and pull again, or take the controller's file whole with --take "+name)...)
			case ours && !asked[name]:
				why := merges.failed[name]
				if isMerged {
					why = "with the controller's rungs put in, it still does not compare the same as the controller"
				}
				rep.add(kind, name, "STOPPED", "changed on the controller only, but this file is the project's own text, and the change could not be put into it: "+why, "put the change in by hand and pull again, or take the controller's file whole with --take "+name+", which replaces its comments and rung names")
			default:
				rep.add(kind, name, "TAKEN", append([]string{"changed on the controller only"}, agree().asides(name, p.RoutineResults)...)...)
				take = append(take, name)
				delete(asked, name)
			}
			continue
		}
		// The controller's text as the project has it, and recorded so where
		// its file stays.
		as := headedAs(dated, cur, was, sources)
		switch {
		case rerr != nil && was == "" && kind == "tags" && !namesTagFile(local, name):
			// Written beside the manifest's own tags, it would declare each
			// of them twice.
			if agree().file(name, p.RoutineResults) {
				rep.add(kind, name, "SAME", "the project declares the controller's tags in files of its own")
				next.settle(name, ctl, "", nil)
				break
			}
			rep.add(kind, name, "STOPPED", append([]string{"the project declares its tags in files of its own, and they differ from the controller's: put the difference in by hand and pull again"}, agree().lines(name)...)...)
		case rerr != nil && was == "":
			rep.add(kind, name, "ADDED", "the controller has it, the project does not")
			take = append(take, name)
		case rerr != nil && sumOf(as) == was:
			next.Files[name] = was
			rep.add(kind, name, "KEPT", "deleted in the project only; the controller's is as at the last import or pull")
		case rerr != nil:
			rep.add(kind, name, "STOPPED", "deleted in the project, and changed on the controller since the last import or pull")
		case bytes.Equal(cur, as):
			next.Files[name] = sumOf(as)
			rep.add(kind, name, "SAME")
		case was != "" && sumOf(as) == was:
			next.Files[name] = was
			rep.add(kind, name, "KEPT", "changed in the project only; the controller's is as at the last import or pull")
		case sumOf(cur) == was:
			rep.add(kind, name, "TAKEN", "changed on the controller only")
			take = append(take, name)
		case kind == "routine" && agree().file(name, p.RoutineResults):
			rep.add(kind, name, "SAME", append([]string{"written differently, and the same on both sides"}, agree().asides(name, p.RoutineResults)...)...)
			next.settle(name, ctl, sumOf(cur), agree().asides(name, p.RoutineResults))
		case was == "":
			rep.add(kind, name, "STOPPED", "it differs from the controller's, and "+pullRecordName+" does not say who changed it: import the project again from a fresh upload, or take the controller's by deleting the file and pulling")
		default:
			rep.add(kind, name, "STOPPED", "changed on both sides since the last import or pull: put the controller's change in the project by hand, then `naut logix base --accept` or pull again")
		}
	}
	for _, name := range pullSortedNames(asked) {
		rep.add(pullKind(name, p.RoutineResults), name, "STOPPED", "--take names it, and there is nothing to take: it is not a project file that only the controller changed since the last deploy")
	}
	pullTakenPresets(rep, dir, p, uf, upRaw, local, merges)
	rep.Warnings = append(rep.Warnings, presetChanges(dir, rec, uf)...)
	// A file the last import or pull made that the controller no longer
	// has: the routine, tag file or type was deleted there. Never deleted
	// here: it stops the pull until the project drops it too.
	if rec != nil {
		var recorded []string
		for name := range rec.Files {
			recorded = append(recorded, name)
		}
		sort.Strings(recorded)
		for _, name := range recorded {
			if _, there := p.Files[name]; there || !filepath.IsLocal(filepath.FromSlash(name)) {
				continue
			}
			if rec.Project[name] == noProjectFile {
				rep.add(pullKind(name, nil), name, "STOPPED", "the controller no longer has what an import calls "+name+": take it out of the project's own files, and take this name out of "+pullRecordName)
			} else if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(name))); err == nil {
				rep.add(pullKind(name, nil), name, "GONE", "the controller no longer has it: delete the file (and its entry in nautilus.yaml, for a routine) and pull again; kept in "+pullRecordName+" until then")
			}
		}
	}
	if rep.Summary["stopped"]+rep.Summary["manifest"]+rep.Summary["gone"] > 0 {
		return exitPullStopped, nil
	}
	// All judged: stage every file beside its place, rename them all, and
	// write the base and the record last.
	files := map[string][]byte{}
	for _, name := range take {
		if files[name] = p.Files[name]; merges.files[name] != nil {
			files[name] = merges.files[name]
		}
	}
	if err := writeAllOrNone(dir, files); err != nil {
		return 1, err
	}
	rep.Written = append(rep.Written, take...)
	// logix-base.json takes each routine pulled, as base --accept does. It
	// holds fingerprints of routines, block settings and the names of what
	// the controller had; it keeps no text of tags, types or Add-On
	// Instructions, so those need nothing more than the files. A project of
	// one routine records none: its base holds presets only, and a pull that
	// takes its routine is a base's first, as a verified deploy's is: the
	// pull saw what the controller holds (review of #2182). A project with
	// no base that the pull cannot make one of (its programs run in more
	// than one task) is told nothing: there is no base to update.
	if b, err := deploy.ReadBase(dir); err == nil && len(take) > 0 && !recordsPrograms(dir) {
		had := b != nil
		if !had {
			b = deploy.NewBase()
		}
		wrote, perr := pullPresets(dir, b, uf, take)
		if perr != nil && had {
			// The next edit of a preset is then refused, never sent.
			rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s is not updated with the presets pulled: %v", deploy.BaseName, perr))
		}
		if wrote {
			rep.Written = append(rep.Written, deploy.BaseName)
		}
	} else if err == nil && b != nil && len(take) > 0 {
		m, merr := recordedProject(dir)
		if merr != nil {
			return 1, fmt.Errorf("files written, but logix-base.json could not be updated: %w; run naut logix base --accept for each routine pulled", merr)
		}
		r := logixRenderRecorded(dir, m, uf, diff.Options{NotCarried: logixNotCarriedIn(uf)})
		for _, rr := range p.RoutineResults {
			for _, n := range take {
				if rr.File != "" && rr.File == n {
					if _, aerr := b.Accept(rr.Program+"/"+rr.Routine, upRaw, r.pieces, r.opts, r.settings); aerr != nil {
						return 1, fmt.Errorf("files written, but logix-base.json did not take %s/%s: %w; run naut logix base --accept for it", rr.Program, rr.Routine, aerr)
					}
				}
			}
		}
		b.SetHad(uf)
		if err := b.Write(dir); err != nil {
			return 1, fmt.Errorf("files written, but logix-base.json is not: %w; run naut logix base --accept for each routine pulled", err)
		}
		rep.Written = append(rep.Written, deploy.BaseName)
	}
	if err := next.save(dir); err != nil {
		return 1, err
	}
	markRead(dir, rep.read)
	rep.Written = append(rep.Written, pullRecordName)
	return 0, nil
}

// pullTakenPresets says, of each routine taken from the controller, the
// presets it takes, and when it takes more than its presets, the rungs that
// changed besides: VS Code's question about presets says when its pull takes
// logic too, and the report lists both.
func pullTakenPresets(rep *pullReport, dir string, p *importer.Project, uf *l5x.File, upRaw []byte, local *project.Manifest, merges *pullMerges) {
	var settings []diff.SettingDiff
	read := false
	for i, it := range rep.Items {
		if it.Verdict != "TAKEN" || it.Kind != "routine" {
			continue
		}
		var rr *importer.RoutineResult
		for j := range p.RoutineResults {
			if p.RoutineResults[j].File == it.Name {
				rr = &p.RoutineResults[j]
			}
		}
		if rr == nil {
			continue
		}
		if !read {
			settings, _ = logixSettingDiffs(dir, upRaw)
			read = true
		}
		var lines []string
		for _, s := range settings {
			if strings.EqualFold(s.Routine, rr.Program+"/"+rr.Routine) {
				lines = append(lines, fmt.Sprintf("preset %s: %s on the controller, %s in the project", s.Name, s.Upload, s.Project))
			}
		}
		if len(lines) == 0 {
			continue
		}
		// A file merged rung by rung already says which rungs it takes.
		if _, merged := merges.files[it.Name]; !merged {
			if _, did, err := mergePulledFile(dir, it.Name, p, uf, local, nil); err == nil && len(did) > 0 {
				lines = append(lines, "and its logic, besides the presets:")
				lines = append(lines, did...)
			}
		}
		rep.Items[i].Details = append(rep.Items[i].Details, lines...)
	}
}

// controllerSame says the controller's side of a file a deploy recorded is as
// it was then, but for its values.
func controllerSame(rec *pullRecord, name string, ctl []byte) bool {
	return sumOf(ctl) == rec.Files[name] || pullShape(name, ctl) == rec.Shapes[name]
}

// handWritten says the project's file, of those a deploy recorded, is not
// the import's text.
func handWritten(rec *pullRecord, name string, cur []byte) bool {
	return sumOf(cur) != rec.Files[name] && pullShape(name, cur) != rec.Shapes[name]
}

// handChanged are the project's own files that only the controller changed
// since the last deploy, but for those asked for whole.
func handChanged(dir string, p *importer.Project, rec *pullRecord, whole map[string]bool) []string {
	var out []string
	for _, rr := range p.RoutineResults {
		name := rr.File
		if name == "" || whole[name] || !rec.deployed(name) || !filepath.IsLocal(filepath.FromSlash(name)) {
			continue
		}
		cur, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
		if err != nil || sumOf(cur) != rec.Project[name] || controllerSame(rec, name, p.Files[name]) || !handWritten(rec, name, cur) {
			continue
		}
		out = append(out, name)
	}
	return out
}

// sumIf is a file's SHA-256, "" for one that did not read.
func sumIf(b []byte, err error) string {
	if err != nil {
		return ""
	}
	return sumOf(b)
}

// namesTagFile says the manifest reads the tag file name.
func namesTagFile(m *project.Manifest, name string) bool {
	return m != nil && slices.ContainsFunc(m.TagFiles, func(f string) bool { return filepath.ToSlash(filepath.Clean(f)) == name })
}

func pullSortedNames(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// pullPresets puts the presets of the one-routine project in dir, whose
// program a pull just took, into its base b: both sides hold them now. It
// says whether it wrote the base.
func pullPresets(dir string, b *deploy.Base, uf *l5x.File, take []string) (bool, error) {
	p, err := loadLogixProject(dir)
	if err != nil {
		return false, err
	}
	rel, err := filepath.Rel(dir, p.program)
	if err != nil {
		return false, err
	}
	if !slices.Contains(take, filepath.ToSlash(rel)) {
		return false, nil // the project's own program: who set its presets is as it was
	}
	code, err := writer.CodeValues(p.program, p.source, logixWriterOptions(p, p.target.Program, p.target.Routine, uf, &diff.Options{Refuse: map[string]string{}}))
	if err != nil {
		return false, err
	}
	if !b.HoldPresets(deploy.HeldPresets(code, uf)) {
		return false, nil
	}
	b.MadeFrom(uf)
	if err := b.Write(dir); err != nil {
		return false, err
	}
	return true, nil
}

// writeAllOrNone writes every file to a temporary file in its own directory
// first, which is where a write fails (a full disk, a directory that is a
// file, no permission), and renames them into place only when all were
// written. A rename that fails after others went through is reported with
// the files already in place.
func writeAllOrNone(dir string, files map[string][]byte) error {
	type staged struct{ tmp, dst string }
	var done []staged
	undo := func() {
		for _, s := range done {
			os.Remove(s.tmp)
		}
	}
	for _, name := range pullSortedKeys(files) {
		dst := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			undo()
			return err
		}
		f, err := os.CreateTemp(filepath.Dir(dst), ".pull-*")
		if err != nil {
			undo()
			return err
		}
		_, werr := f.Write(files[name])
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		done = append(done, staged{f.Name(), dst})
		if werr != nil {
			undo()
			return fmt.Errorf("%s: %w; nothing written", name, werr)
		}
	}
	for i, s := range done {
		if err := os.Rename(s.tmp, s.dst); err != nil {
			for _, rest := range done[i:] {
				os.Remove(rest.tmp)
			}
			return fmt.Errorf("%s: %w (%d file(s) were already in place)", s.dst, err, i)
		}
	}
	return nil
}

// pullManifestDiff names what nautilus.yaml lacks of the controller's
// programs and routines, or holds that the controller no longer has.
func pullManifestDiff(rep *pullReport, sl, ll *project.LogixTarget) {
	if ll.Controller != "" && !strings.EqualFold(sl.Controller, ll.Controller) {
		rep.add("manifest", "target.logix.controller", "MANIFEST", fmt.Sprintf("the controller is called %q, nautilus.yaml says %q: set target.logix.controller to %q if it was renamed", sl.Controller, ll.Controller, sl.Controller))
	}
	have := map[string]project.LogixProgram{}
	for _, lp := range ll.Programs {
		have[strings.ToLower(lp.Name)] = lp
	}
	got := map[string]bool{}
	for _, sp := range sl.Programs {
		got[strings.ToLower(sp.Name)] = true
		lp, ok := have[strings.ToLower(sp.Name)]
		if !ok {
			rep.add("manifest", "target.logix.programs", "MANIFEST", fmt.Sprintf("program %s is on the controller and not in nautilus.yaml: add it under target.logix.programs", sp.Name))
			continue
		}
		names := func(p project.LogixProgram) map[string]bool {
			m := map[string]bool{}
			for _, r := range p.Routines {
				m["routine "+strings.ToLower(r.Name)] = true
			}
			for _, r := range p.Protected {
				m["protected "+strings.ToLower(r)] = true
			}
			return m
		}
		a, b := names(sp), names(lp)
		for _, r := range sp.Routines {
			if !b["routine "+strings.ToLower(r.Name)] {
				rep.add("manifest", "target.logix.programs."+sp.Name, "MANIFEST", fmt.Sprintf("routine %s/%s is new on the controller and not in nautilus.yaml: add it under that program's routines, with its file", sp.Name, r.Name))
			}
		}
		for _, r := range lp.Routines {
			if !a["routine "+strings.ToLower(r.Name)] {
				rep.add("manifest", "target.logix.programs."+sp.Name, "MANIFEST", fmt.Sprintf("routine %s/%s is in nautilus.yaml and no longer on the controller: take it out", sp.Name, r.Name))
			}
		}
		for k := range a {
			if !b[k] && strings.HasPrefix(k, "protected ") {
				rep.add("manifest", "target.logix.programs."+sp.Name, "MANIFEST", fmt.Sprintf("%s/%s is source-protected on the controller: add it under protected", sp.Name, strings.TrimPrefix(k, "protected ")))
			}
		}
		for k := range b {
			if !a[k] && strings.HasPrefix(k, "protected ") {
				rep.add("manifest", "target.logix.programs."+sp.Name, "MANIFEST", fmt.Sprintf("%s/%s is listed as protected and is not on the controller as such: take it out", sp.Name, strings.TrimPrefix(k, "protected ")))
			}
		}
	}
	for _, lp := range ll.Programs {
		if !got[strings.ToLower(lp.Name)] {
			rep.add("manifest", "target.logix.programs", "MANIFEST", fmt.Sprintf("program %s is in nautilus.yaml and no longer on the controller: take it out of target.logix.programs", lp.Name))
		}
	}
}

// pullTasksDiff names program files the controller's tasks run that no task
// of the manifest runs, and the reverse. The import leaves a task unnamed,
// so a task is its program file.
func pullTasksDiff(rep *pullReport, st, lt []project.TaskConfig) {
	l, g := map[string]bool{}, map[string]bool{}
	for _, t := range lt {
		l[t.Program] = true
	}
	for _, t := range st {
		g[t.Program] = true
		if !l[t.Program] {
			rep.add("manifest", "tasks", "MANIFEST", fmt.Sprintf("the controller runs %s and no task in nautilus.yaml does: add it under tasks", t.Program))
		}
	}
	for _, t := range lt {
		if !g[t.Program] {
			rep.add("manifest", "tasks", "MANIFEST", fmt.Sprintf("a task in nautilus.yaml runs %s, which the controller does not: take it out of tasks", t.Program))
		}
	}
}

func emitPull(rep *pullReport, asJSON bool) {
	if asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
		return
	}
	for _, it := range rep.Items {
		if it.Verdict == "SAME" {
			continue
		}
		fmt.Printf("%-8s %s %s\n", it.Verdict, it.Kind, it.Name)
		for _, d := range it.Details {
			fmt.Println("    " + d)
		}
	}
	for _, w := range rep.Warnings {
		fmt.Fprintln(os.Stderr, "naut logix pull: warning:", w)
	}
	switch {
	case rep.Error != "":
		fmt.Fprintln(os.Stderr, "naut logix pull:", rep.Error)
	case rep.Stopped:
		fmt.Println("stopped: nothing was written")
	case len(rep.Written) == 1 && rep.Written[0] == pullRecordName:
		// The record is rewritten by every pull: on its own it is no change.
		fmt.Printf("pulled %s: no project file written (%s, the pull record, is refreshed)\n", rep.Controller, pullRecordName)
	default:
		fmt.Printf("pulled %s: %d written\n", rep.Controller, len(rep.Written))
	}
}

func fsOf(files map[string][]byte) fstest.MapFS {
	m := fstest.MapFS{}
	for k, v := range files {
		m[k] = &fstest.MapFile{Data: v}
	}
	return m
}
