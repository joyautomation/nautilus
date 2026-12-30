package main

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/deploy"
	"github.com/joyautomation/nautilus/logix/importer"
)

// pullDoc is the export of controller Tank; side is Side's first rung.
func pullDoc(side string) string {
	d := strings.NewReplacer("@NAME@", "Tank", "@CPU@", "1756-L85E", "@CNT@", baseCnt).Replace(baseDoc)
	return strings.Replace(d, `<Routine Name="Side" Type="RLL"><RLLContent>
<Rung Number="0" Type="N"><Text><![CDATA[XIC(A)OTE(Y);]]>`, `<Routine Name="Side" Type="RLL"><RLLContent>
<Rung Number="0" Type="N"><Text><![CDATA[`+side+`]]>`, 1)
}

type pulled struct {
	Schema  int  `json:"schema"`
	OK      bool `json:"ok"`
	Stopped bool `json:"stopped"`
	Fresh   bool `json:"fresh"`
	Items   []struct {
		Kind, Name, Verdict string
		Details             []string
	} `json:"items"`
	Written  []string        `json:"written"`
	Warnings []string        `json:"warnings"`
	Error    string          `json:"error"`
	Diff     json.RawMessage `json:"diff"`
}

// runPull pulls into dir from a controller holding doc; stdout must be one
// JSON object and nothing else.
func pullFrom(t *testing.T, dir, doc string) (pulled, int) {
	t.Helper()
	f, url, stop := newFakeLogixd(t)
	defer stop()
	f.controllerL5X = doc
	var code int
	out := captureStdout(t, func() int {
		_, code = captureStderr(t, func() int {
			return runLogixPull([]string{"--agent", url, "--comm-path", `AB_ETH-1\192.0.2.10`, "--project", dir, "--json"})
		})
		return code
	})
	dec := json.NewDecoder(strings.NewReader(out))
	var p pulled
	if err := dec.Decode(&p); err != nil {
		t.Fatalf("stdout is not a JSON object: %v\n%s", err, out)
	}
	if dec.More() {
		t.Fatalf("stdout holds more than one object:\n%s", out)
	}
	return p, code
}

// pullSays is what naut logix pull prints without --json.
func pullSays(t *testing.T, dir, doc string) string {
	t.Helper()
	f, url, stop := newFakeLogixd(t)
	defer stop()
	f.controllerL5X = doc
	return captureStdout(t, func() int {
		_, code := captureStderr(t, func() int {
			return runLogixPull([]string{"--agent", url, "--comm-path", `AB_ETH-1\192.0.2.10`, "--project", dir})
		})
		return code
	})
}

func (p pulled) verdict(name string) string {
	for _, it := range p.Items {
		if it.Name == name {
			return it.Verdict
		}
	}
	return ""
}

func treeOf(t *testing.T, dir string) map[string]string {
	t.Helper()
	m := map[string]string{}
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			b, _ := os.ReadFile(p)
			m[p] = string(b)
		}
		return nil
	})
	return m
}

func pullSameTree(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func sideFile(t *testing.T, dir string) string {
	t.Helper()
	var found string
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".ld") {
			if b, _ := os.ReadFile(p); bytes.Contains(b, []byte("OTE")) || true {
				if strings.Contains(strings.ToLower(filepath.Base(p)), "side") {
					found = p
				}
			}
		}
		return nil
	})
	if found == "" {
		t.Fatalf("no Side routine file in %v", treeOf(t, dir))
	}
	return found
}

func TestLogixPullFreshThenControllerOnlyThenBoth(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tank")
	p, code := pullFrom(t, dir, pullDoc("XIC(A)OTE(Y);"))
	if code != 0 || !p.OK || !p.Fresh || len(p.Written) == 0 {
		t.Fatalf("fresh pull: exit %d %+v", code, p)
	}
	if _, err := os.Stat(filepath.Join(dir, pullRecordName)); err != nil {
		t.Fatal("no pull record:", err)
	}
	side := sideFile(t, dir)
	before, _ := os.ReadFile(side)

	// Nothing changed anywhere: nothing written but the record.
	if p, code = pullFrom(t, dir, pullDoc("XIC(A)OTE(Y);")); code != 0 || p.verdict(filepath.ToSlash(mustRel(t, dir, side))) != "SAME" {
		t.Fatalf("same pull: exit %d %+v", code, p)
	}

	// Said in words, the record alone is not a file written.
	if said := pullSays(t, dir, pullDoc("XIC(A)OTE(Y);")); !strings.Contains(said, "no project file written") || strings.Contains(said, "1 written") {
		t.Errorf("same pull says %q", said)
	}

	// The controller changes Side only: the project takes it.
	if p, code = pullFrom(t, dir, pullDoc("XIO(A)OTE(Y);")); code != 0 {
		t.Fatalf("controller-only pull: exit %d %+v", code, p)
	}
	after, _ := os.ReadFile(side)
	if bytes.Equal(before, after) || p.verdict(filepath.ToSlash(mustRel(t, dir, side))) != "TAKEN" {
		t.Fatalf("Side was not taken: %+v", p)
	}

	// The project changes Side, the controller does not: kept.
	mine := append(after, []byte("\n// mine\n")...)
	os.WriteFile(side, mine, 0o644)
	if p, code = pullFrom(t, dir, pullDoc("XIO(A)OTE(Y);")); code != 0 || p.verdict(filepath.ToSlash(mustRel(t, dir, side))) != "KEPT" {
		t.Fatalf("kept pull: exit %d %+v", code, p)
	}
	if got, _ := os.ReadFile(side); !bytes.Equal(got, mine) {
		t.Fatal("a kept file was rewritten")
	}

	// Both change it: stopped, and not one byte of the tree moves.
	tree := treeOf(t, dir)
	p, code = pullFrom(t, dir, pullDoc("XIC(A)OTL(Y);"))
	if code != exitPullStopped || !p.Stopped || p.OK || p.verdict(filepath.ToSlash(mustRel(t, dir, side))) != "STOPPED" {
		t.Fatalf("both-sides pull: exit %d %+v", code, p)
	}
	if !pullSameTree(tree, treeOf(t, dir)) {
		t.Fatal("a stopped pull changed the project")
	}
}

func mustRel(t *testing.T, dir, p string) string {
	r, err := filepath.Rel(dir, p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// The manifest is the user's: a pull never rewrites it, and a controller
// that no longer matches it stops the pull.
func TestLogixPullNeverRewritesTheManifest(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tank")
	if _, code := pullFrom(t, dir, pullDoc("XIC(A)OTE(Y);")); code != 0 {
		t.Fatal("fresh pull failed")
	}
	mf := filepath.Join(dir, "nautilus.yaml")
	raw, _ := os.ReadFile(mf)
	raw = append(raw, []byte("# writes stays as I set it\n")...)
	os.WriteFile(mf, raw, 0o644)
	if p0, code := pullFrom(t, dir, pullDoc("XIO(A)OTE(Y);")); code != 0 {
		t.Fatalf("pull failed %+v", p0.Items)
	}
	if got, _ := os.ReadFile(mf); !bytes.Equal(got, raw) {
		t.Fatal("nautilus.yaml was rewritten")
	}
	// Another controller's name: a manifest item, nothing written.
	other := strings.ReplaceAll(pullDoc("XIC(A)OTE(Y);"), "Tank", "Pond")
	tree := treeOf(t, dir)
	p, code := pullFrom(t, dir, other)
	if code != exitPullStopped || p.verdict("target.logix.controller") != "MANIFEST" {
		t.Fatalf("exit %d %+v", code, p)
	}
	if !pullSameTree(tree, treeOf(t, dir)) {
		t.Fatal("a stopped pull changed the project")
	}
}

// drift --json is one object with the exit code the text form gives.
func TestLogixDriftJSON(t *testing.T) {
	repo := filepath.Join("..", "..", "lang", "l5x", "testdata", "demoline.L5X")
	changed, err := os.ReadFile(filepath.Join("..", "..", "lang", "l5x", "testdata", "demoline.v80.L5X"))
	if err != nil {
		t.Fatal(err)
	}
	same, _ := os.ReadFile(repo)
	for _, c := range []struct {
		controller string
		code       int
		drift      bool
	}{{string(same), 0, false}, {string(changed), 1, true}} {
		f, url, stop := newFakeLogixd(t)
		f.controllerL5X = c.controller
		var code int
		out := captureStdout(t, func() int {
			code = runLogixDrift([]string{"--agent", url, "--comm-path", `AB_ETH-1\10.0.0.5`, "--json", repo})
			return code
		})
		stop()
		var o struct {
			Schema      int
			OK, Drift   bool
			Differences []string
		}
		if err := json.Unmarshal([]byte(out), &o); err != nil || code != c.code || o.Drift != c.drift || o.OK == c.drift || o.Schema != 1 || o.Differences == nil {
			t.Errorf("exit %d, %v, %+v:\n%s", code, err, o, out)
		}
	}
}

const sideRoutine = `<Routine Name="Side" Type="RLL"><RLLContent>
<Rung Number="0" Type="N"><Text><![CDATA[XIC(A)OTE(Y);]]></Text></Rung>
</RLLContent></Routine>`

func freshPulled(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "tank")
	if _, code := pullFrom(t, dir, pullDoc("XIC(A)OTE(Y);")); code != 0 {
		t.Fatal("fresh pull failed")
	}
	return dir
}

// A routine the controller gained is not in nautilus.yaml: a stop, not a
// project nothing can run.
func TestLogixPullNewRoutineStopsOnTheManifest(t *testing.T) {
	dir := freshPulled(t)
	tree := treeOf(t, dir)
	doc := strings.Replace(pullDoc("XIC(A)OTE(Y);"), sideRoutine, sideRoutine+strings.Replace(sideRoutine, `"Side"`, `"Extra"`, 1), 1)
	p, code := pullFrom(t, dir, doc)
	if code != exitPullStopped || p.OK {
		t.Fatalf("exit %d %+v", code, p.Items)
	}
	found := false
	for _, it := range p.Items {
		found = found || it.Verdict == "MANIFEST" && strings.Contains(strings.Join(it.Details, " "), "Fill/Extra")
	}
	if !found || !pullSameTree(tree, treeOf(t, dir)) {
		t.Fatalf("no MANIFEST item for Fill/Extra, or the tree moved: %+v", p.Items)
	}
}

// A routine deleted on the controller is a top-level GONE and not ok.
func TestLogixPullDeletedRoutineIsGone(t *testing.T) {
	dir := freshPulled(t)
	tree := treeOf(t, dir)
	p, code := pullFrom(t, dir, strings.Replace(pullDoc("XIC(A)OTE(Y);"), sideRoutine, "", 1))
	gone := false
	for _, it := range p.Items {
		gone = gone || it.Verdict == "GONE" && strings.Contains(it.Name, "Side")
	}
	if code != exitPullStopped || p.OK || !gone || !pullSameTree(tree, treeOf(t, dir)) {
		t.Fatalf("exit %d ok %v: %+v", code, p.OK, p.Items)
	}
	rec, _ := os.ReadFile(filepath.Join(dir, pullRecordName))
	if !strings.Contains(string(rec), "Side") {
		t.Error("the record dropped the deleted routine's entry")
	}
}

// A file the user deleted is theirs to have deleted: not written back.
func TestLogixPullDeletedLocallyIsKept(t *testing.T) {
	dir := freshPulled(t)
	side := sideFile(t, dir)
	os.Remove(side)
	p, code := pullFrom(t, dir, pullDoc("XIC(A)OTE(Y);"))
	rel := filepath.ToSlash(mustRel(t, dir, side))
	if code != 0 || p.verdict(rel) != "KEPT" {
		t.Fatalf("exit %d %+v", code, p.Items)
	}
	if _, err := os.Stat(side); err == nil {
		t.Fatal("a file the project deleted was written back")
	}
	p, code = pullFrom(t, dir, pullDoc("XIO(A)OTE(Y);"))
	if code != exitPullStopped || p.verdict(rel) != "STOPPED" {
		t.Fatalf("deleted here and changed there: exit %d %+v", code, p.Items)
	}
}

// Fresh mode does not write over what is in the directory.
func TestLogixPullFreshRefusesToOverwrite(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tank")
	os.MkdirAll(filepath.Join(dir, "tags"), 0o755)
	mine := filepath.Join(dir, "tags", "logix.yaml")
	os.WriteFile(mine, []byte("mine"), 0o644)
	if _, code := pullFrom(t, dir, pullDoc("XIC(A)OTE(Y);")); code != 2 {
		t.Fatalf("exit %d, want 2", code)
	}
	if b, _ := os.ReadFile(mine); string(b) != "mine" {
		t.Fatal("overwrote the file")
	}
}

// All files are staged before any is put in place.
func TestWriteAllOrNoneWritesNothingOnAFailure(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "sub"), []byte("a file, not a directory"), 0o644)
	err := writeAllOrNone(dir, map[string][]byte{"a.txt": []byte("a"), "sub/b.txt": []byte("b")})
	if err == nil {
		t.Fatal("no error")
	}
	if _, e := os.Stat(filepath.Join(dir, "a.txt")); e == nil {
		t.Error("a.txt was written though sub/b.txt could not be")
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 1 {
		t.Errorf("temporary files left: %v", ents)
	}
}

// A program or routine name cannot put a file outside the project.
func TestLogixPullNamesStayInsideTheProject(t *testing.T) {
	for _, name := range []string{"../evil", "a/b", "/abs", `..\win`} {
		root := t.TempDir()
		dir := filepath.Join(root, "p")
		doc := strings.NewReplacer(`Program Name="Fill"`, `Program Name="`+name+`"`, `ScheduledProgram Name="Fill"`, `ScheduledProgram Name="`+name+`"`).Replace(pullDoc("XIC(A)OTE(Y);"))
		pullFrom(t, dir, doc)
		filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if rel, _ := filepath.Rel(dir, p); err == nil && !d.IsDir() && strings.HasPrefix(rel, "..") {
				t.Errorf("%q wrote %s outside the project", name, p)
			}
			return nil
		})
		if _, err := os.Stat(filepath.Join(root, "evil")); err == nil {
			t.Errorf("%q escaped", name)
		}
	}
}

// The controller renamed: one MANIFEST item for it, not two.
func TestLogixPullRenameIsOneManifestItem(t *testing.T) {
	dir := freshPulled(t)
	p, code := pullFrom(t, dir, strings.ReplaceAll(pullDoc("XIC(A)OTE(Y);"), "Tank", "Pond"))
	n := 0
	for _, it := range p.Items {
		if it.Verdict == "MANIFEST" && it.Name == "target.logix.controller" {
			n++
		}
	}
	if code != exitPullStopped || n != 1 {
		t.Fatalf("exit %d, %d controller items: %+v", code, n, p.Items)
	}
}

// A rename that fails after others went through leaves no temporary file,
// keeps what was put in place, and says how many that was.
func TestWriteAllOrNoneFailureMidwayThroughTheRenames(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "z.txt", "inside"), 0o755) // a directory where a file goes: its rename fails
	err := writeAllOrNone(dir, map[string][]byte{"a.txt": []byte("a"), "z.txt": []byte("z")})
	if err == nil || !strings.Contains(err.Error(), "1 file(s) were already in place") {
		t.Fatalf("error %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(b) != "a" {
		t.Error("the file renamed before the failure is not in place")
	}
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), ".pull-") {
			t.Errorf("temporary file left: %s", e.Name())
		}
	}
}

// A one-routine project whose base holds presets only (what a deploy
// leaves): a pull that takes its program ends well, with the base at the
// preset both sides hold now and a record the next pull believes.
func TestLogixPullOneRoutineWithAPresetBase(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	was, now := builtTimerFill(t, timerFillSrc), builtTimerFill(t, strings.Replace(timerFillSrc, "T#2S", "T#5S", 1))
	dir := filepath.Join(t.TempDir(), "line")
	if p, code := pullFrom(t, dir, was); code != 0 {
		t.Fatalf("fresh pull: exit %d %+v", code, p)
	}
	if recordsPrograms(dir) {
		t.Fatal("not a one-routine project")
	}
	b := deploy.NewBase()
	b.Controller = "Line"
	b.Settings["Fill.d.PRE"] = "2000"
	if err := b.Write(dir); err != nil {
		t.Fatal(err)
	}
	// Nothing changed: the base is left alone.
	if p, code := pullFrom(t, dir, was); code != 0 || slices.Contains(p.Written, deploy.BaseName) || presetBaseFile(t, dir) != "2000" {
		t.Fatalf("pull of the same: exit %d %+v", code, p)
	}
	p, code := pullFrom(t, dir, now)
	if code != 0 || !p.OK || p.Error != "" || len(p.Warnings) != 0 || p.verdict("Fill.ld") != "TAKEN" {
		t.Fatalf("pull of the changed preset: exit %d %+v", code, p)
	}
	if got := presetBaseFile(t, dir); got != "5000" || !slices.Contains(p.Written, deploy.BaseName) {
		t.Errorf("the base holds d at %q, want 5000; written %v", got, p.Written)
	}
	tree := treeOf(t, dir)
	if p, code = pullFrom(t, dir, now); code != 0 || p.verdict("Fill.ld") != "SAME" || !pullSameTree(tree, treeOf(t, dir)) {
		t.Errorf("the pull after it: exit %d %+v", code, p.Items)
	}
}

// An import's first line names the export file, a pull's the controller.
// Of a controller that has not changed, that is no change: SAME, and not
// one byte moves. A real change still is taken, with the new first line.
func TestLogixPullAfterImportIgnoresTheSourceLine(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	up := filepath.Join(t.TempDir(), "tank-upload.L5X")
	if err := os.WriteFile(up, []byte(pullDoc("XIC(A)OTE(Y);")), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "tank")
	captureStdout(t, func() int { return runLogixImport([]string{"--project", dir, up}) })
	side := sideFile(t, dir)
	name := filepath.ToSlash(mustRel(t, dir, side))
	imported, _ := os.ReadFile(side)
	if !bytes.Contains(imported, []byte("imported from tank-upload.L5X")) {
		t.Fatalf("the import's first line is not as expected:\n%s", imported)
	}
	tree := treeOf(t, dir)
	for range 2 {
		p, code := pullFrom(t, dir, pullDoc("XIC(A)OTE(Y);"))
		if code != 0 || !p.OK {
			t.Fatalf("pull of the unchanged controller: exit %d %+v", code, p)
		}
		for _, it := range p.Items {
			if it.Verdict != "SAME" {
				t.Errorf("%s: %s %v, want SAME", it.Name, it.Verdict, it.Details)
			}
		}
		after := treeOf(t, dir)
		for f, b := range tree {
			if filepath.Base(f) != pullRecordName && after[f] != b {
				t.Errorf("an unchanged controller rewrote %s", f)
			}
		}
	}

	// The project's edit is kept while the controller stays as it was.
	mine := append(bytes.Clone(imported), "\n// mine\n"...)
	os.WriteFile(side, mine, 0o644)
	if p, code := pullFrom(t, dir, pullDoc("XIC(A)OTE(Y);")); code != 0 || p.verdict(name) != "KEPT" {
		t.Fatalf("project-only change: exit %d %+v", code, p)
	}
	os.WriteFile(side, imported, 0o644)

	p, code := pullFrom(t, dir, pullDoc("XIO(A)OTE(Y);"))
	if code != 0 || p.verdict(name) != "TAKEN" {
		t.Fatalf("controller change: exit %d %+v", code, p)
	}
	after, _ := os.ReadFile(side)
	if !bytes.Contains(after, []byte("imported from pull from Tank by")) || bytes.Contains(after, []byte("tank-upload.L5X")) {
		t.Errorf("a taken file's first line did not change:\n%s", after)
	}
}

// The first line is a person's to delete, and a file too: with the words of
// another file's line, the controller is still seen not to have changed.
func TestLogixPullAfterImportWithTheSourceLineGone(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	up := filepath.Join(t.TempDir(), "tank-upload.L5X")
	if err := os.WriteFile(up, []byte(pullDoc("XIC(A)OTE(Y);")), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		what string
		edit func(side string, b []byte)
	}{
		{"line deleted", func(side string, b []byte) {
			_, rest, _ := bytes.Cut(b, []byte("\n"))
			os.WriteFile(side, rest, 0o644)
		}},
		{"file deleted", func(side string, _ []byte) { os.Remove(side) }},
	} {
		dir := filepath.Join(t.TempDir(), "tank")
		captureStdout(t, func() int { return runLogixImport([]string{"--project", dir, up}) })
		side := sideFile(t, dir)
		name := filepath.ToSlash(mustRel(t, dir, side))
		b, _ := os.ReadFile(side)
		c.edit(side, b)
		tree := treeOf(t, dir)
		for range 2 {
			p, code := pullFrom(t, dir, pullDoc("XIC(A)OTE(Y);"))
			if code != 0 || p.verdict(name) != "KEPT" {
				t.Fatalf("%s: exit %d %+v", c.what, code, p.Items)
			}
		}
		after := treeOf(t, dir)
		delete(tree, filepath.Join(dir, pullRecordName))
		delete(after, filepath.Join(dir, pullRecordName))
		if !pullSameTree(tree, after) {
			t.Errorf("%s: the pull wrote a file", c.what)
		}
	}
}

// Every upload has its own export date, and definitions.L5X carries it beside
// the tag values it keeps: a later date alone is no change.
func TestLogixPullOfALaterExportIsSame(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	raw, err := os.ReadFile(keptUpload)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "kept")
	captureStdout(t, func() int { return runLogixImport([]string{"--project", dir, keptUpload}) })
	defs := filepath.Join(dir, importer.DefinitionsFile)
	if b, err := os.ReadFile(defs); err != nil || !bytes.Contains(b, []byte(` ExportDate="`)) {
		t.Fatalf("no dated definitions file: %v", err)
	}
	later := regexp.MustCompile(` ExportDate="[^"]*"`).ReplaceAll(raw, []byte(` ExportDate="Tue Dec 29 09:00:00 2026"`))
	if bytes.Equal(raw, later) {
		t.Fatal("the upload has no export date to move")
	}
	tree := treeOf(t, dir)
	p, code := pullFrom(t, dir, string(later))
	if code != 0 || !p.OK {
		t.Fatalf("exit %d %+v", code, p)
	}
	for _, it := range p.Items {
		if it.Verdict != "SAME" {
			t.Errorf("%s: %s %v, want SAME", it.Name, it.Verdict, it.Details)
		}
	}
	after := treeOf(t, dir)
	delete(tree, filepath.Join(dir, pullRecordName))
	delete(after, filepath.Join(dir, pullRecordName))
	if !pullSameTree(tree, after) {
		t.Error("a later export date rewrote a project file")
	}
}
