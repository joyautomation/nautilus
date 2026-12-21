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
)

// pullRecordName is the file beside nautilus.yaml that says what the
// controller's side of every imported file was at the last import or pull:
// its SHA-256. With it a file that differs from the controller's now can be
// told apart: the controller changed it, the project did, or both. It is
// committed with the project, like logix-base.json.
const pullRecordName = "logix-pulled.json"

// exitPullStopped is the exit code of a pull that stopped: both sides changed
// something, or the manifest would need an edit. Nothing was written.
const exitPullStopped = 5

type pullRecord struct {
	About      string            `json:"about"`
	Controller string            `json:"controller"`
	Files      map[string]string `json:"files"`
}

func sumOf(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func readPullRecord(dir string) (*pullRecord, error) {
	raw, err := os.ReadFile(filepath.Join(dir, pullRecordName))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r pullRecord
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, fmt.Errorf("%s: %w", pullRecordName, err)
	}
	return &r, nil
}

// writePullRecord notes the controller's side of the project's files, those
// an import or pull just made (manifest excluded: it is the user's).
func writePullRecord(dir, controller string, files map[string][]byte) error {
	r := pullRecord{
		About:      "naut logix import and naut logix pull note here what the controller held of each project file, so a later pull can tell who changed a file. Commit it.",
		Controller: controller,
		Files:      map[string]string{},
	}
	for name, b := range files {
		if name == project.ManifestName {
			continue
		}
		r.Files[name] = sumOf(b)
	}
	raw, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return writeUnder(filepath.Join(dir, pullRecordName), append(raw, '\n'))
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
		fmt.Fprintln(os.Stderr, "usage: naut logix pull --project <dir> [--comm-path <path>] [--json]")
		return 2
	}
	_, statErr := os.Stat(filepath.Join(*dir, project.ManifestName))
	rep.Fresh = statErr != nil
	var local *project.Manifest
	if !rep.Fresh {
		p, err := loadLogixProjectTask(*dir, 0, false)
		if err != nil {
			return finish(2, err)
		}
		local, _ = project.ReadManifest(os.DirFS(*dir), "")
		if *commPath == "" {
			*commPath = p.target.CommPath
		} else if p.target.CommPath != "" && *commPath != p.target.CommPath {
			return finish(2, fmt.Errorf("--comm-path %s is not the project's target.logix.comm-path %s; pass one or the other", *commPath, p.target.CommPath))
		}
		if *agent == "" && os.Getenv("NAUTILUS_LOGIXD_URL") == "" {
			*agent = p.agent
		}
	}
	if *commPath == "" {
		return finish(2, errors.New("no controller: pass --comm-path, or a project whose target.logix names one"))
	}
	rep.CommPath = *commPath

	c := logixd.New(*agent, *token)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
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

	opts := importer.Options{CommPath: *commPath, Host: *host, Source: "pull from " + rep.Controller, KeptTags: keptTagsByImport(upRaw)}
	if local != nil && local.Target != nil && local.Target.Logix != nil {
		opts.Host = local.Target.Logix.Host
	}
	opts.Written = writtenByImport
	staged, err := importer.Import(uf, opts)
	if err != nil {
		return finish(1, err)
	}
	for _, n := range staged.Notes {
		rep.Notes = append(rep.Notes, fmt.Sprint(n))
	}

	if rep.Fresh {
		if code, err := pullWriteFresh(rep, *dir, staged, uf, upRaw); err != nil || code != 0 {
			return finish(code, err)
		}
	} else if code, err := pullUpdate(rep, *dir, staged, uf, upRaw, local); err != nil || code != 0 {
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
	for _, name := range names {
		if err := writeUnder(filepath.Join(dir, filepath.FromSlash(name)), p.Files[name]); err != nil {
			return 1, err
		}
		rep.Written = append(rep.Written, name)
		if name != project.ManifestName {
			rep.add(pullKind(name, p.RoutineResults), name, "ADDED")
		}
	}
	pullQuietly(func() { writeImportBase(dir, uf, upRaw) })
	if _, err := os.Stat(filepath.Join(dir, deploy.BaseName)); err == nil {
		rep.Written = append(rep.Written, deploy.BaseName)
	}
	if err := writePullRecord(dir, uf.Controller.Name, p.Files); err != nil {
		return 1, err
	}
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
// the record, and writes only if nothing stops it.
func pullUpdate(rep *pullReport, dir string, p *importer.Project, uf *l5x.File, upRaw []byte, local *project.Manifest) (int, error) {
	if b, err := deploy.ReadBase(dir); err == nil && b != nil {
		if err := b.CheckController(uf); err != nil {
			rep.add("manifest", project.ManifestName, "MANIFEST", fmt.Sprintf("%v: the project was made from another controller; import it again from this one's export", err))
		}
	}
	// What nautilus.yaml would need.
	if staged, err := project.ReadManifest(fsOf(p.Files), ""); err == nil && staged.Target != nil && staged.Target.Logix != nil && local != nil && local.Target != nil && local.Target.Logix != nil {
		sl, ll := staged.Target.Logix, local.Target.Logix
		if ll.Controller != "" && !strings.EqualFold(sl.Controller, ll.Controller) {
			rep.add("manifest", "target.logix.controller", "MANIFEST", fmt.Sprintf("the controller is called %q, nautilus.yaml says %q: set target.logix.controller to %q if it was renamed", sl.Controller, ll.Controller, sl.Controller))
		}
		have := map[string]bool{}
		for _, lp := range ll.Programs {
			have[strings.ToLower(lp.Name)] = true
		}
		got := map[string]bool{}
		for _, sp := range sl.Programs {
			got[strings.ToLower(sp.Name)] = true
			if !have[strings.ToLower(sp.Name)] {
				rep.add("manifest", "target.logix.programs", "MANIFEST", fmt.Sprintf("program %s is on the controller and not in nautilus.yaml: add it under target.logix.programs, or import again", sp.Name))
			}
		}
		for _, lp := range ll.Programs {
			if !got[strings.ToLower(lp.Name)] {
				rep.add("manifest", "target.logix.programs", "MANIFEST", fmt.Sprintf("program %s is in nautilus.yaml and no longer on the controller: take it out of target.logix.programs", lp.Name))
			}
		}
	}
	rec, err := readPullRecord(dir)
	if err != nil {
		return 1, err
	}
	var take []string
	for _, name := range pullSortedKeys(p.Files) {
		if name == project.ManifestName {
			continue
		}
		kind := pullKind(name, p.RoutineResults)
		ctl := p.Files[name]
		cur, rerr := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
		switch {
		case rerr != nil:
			rep.add(kind, name, "ADDED", "the controller has it, the project does not")
			take = append(take, name)
		case bytes.Equal(cur, ctl):
			rep.add(kind, name, "SAME")
		case rec == nil || rec.Files[name] == "":
			rep.add(kind, name, "STOPPED", "it differs from the controller's, and "+pullRecordName+" does not say who changed it: import the project again from a fresh upload, or take the controller's by deleting the file and pulling")
		default:
			was := rec.Files[name]
			switch {
			case sumOf(ctl) == was:
				rep.add(kind, name, "KEPT", "changed in the project only; the controller's is as at the last import or pull")
			case sumOf(cur) == was:
				rep.add(kind, name, "TAKEN", "changed on the controller only")
				take = append(take, name)
			default:
				rep.add(kind, name, "STOPPED", "changed on both sides since the last import or pull: put the controller's change in the project by hand, then `naut logix base --accept` or pull again")
			}
		}
	}
	if rep.Summary["stopped"]+rep.Summary["manifest"] > 0 {
		return exitPullStopped, nil
	}
	// All judged: now write.
	for _, name := range take {
		if err := writeUnder(filepath.Join(dir, filepath.FromSlash(name)), p.Files[name]); err != nil {
			return 1, err
		}
		rep.Written = append(rep.Written, name)
	}
	// logix-base.json takes each routine pulled, as base --accept does.
	if b, err := deploy.ReadBase(dir); err == nil && b != nil {
		m, merr := recordedProject(dir)
		if merr == nil {
			r := logixRenderRecorded(dir, m, uf, diff.Options{NotCarried: logixNotCarriedIn(uf)})
			for _, rr := range p.RoutineResults {
				for _, n := range take {
					if rr.File != "" && rr.File == n {
						if _, aerr := b.Accept(rr.Program+"/"+rr.Routine, upRaw, r.pieces, r.opts, r.settings); aerr != nil {
							rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s: %v", rr.Program+"/"+rr.Routine, aerr))
						}
					}
				}
			}
			if werr := b.Write(dir); werr != nil {
				rep.Warnings = append(rep.Warnings, werr.Error())
			} else if len(take) > 0 {
				rep.Written = append(rep.Written, deploy.BaseName)
			}
		}
	}
	if err := writePullRecord(dir, uf.Controller.Name, p.Files); err != nil {
		return 1, err
	}
	rep.Written = append(rep.Written, pullRecordName)
	return 0, nil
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
	switch {
	case rep.Error != "":
		fmt.Fprintln(os.Stderr, "naut logix pull:", rep.Error)
	case rep.Stopped:
		fmt.Println("stopped: nothing was written")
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
