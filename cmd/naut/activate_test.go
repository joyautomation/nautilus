package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// POST /api/program/activate on a real naut run of a git checkout.

const (
	actManifest = "name: act\nserver: {online-edits: true}\ntag-files: [tags/plant.yaml]\ntasks:\n  - program: main.st\n    scan: 20ms\n"
	actTags     = "- { name: SP, role: setpoint, init: 5.0, desc: \"Set point\" }\n"
	actMain     = "PROGRAM Main\nVAR_EXTERNAL SP : REAL; END_VAR\nVAR Out : REAL; END_VAR\nOut := SP * 2.0;\nEND_PROGRAM\n"
)

// actRepo makes a git checkout of the act project at its first commit.
func actRepo(t *testing.T) (dir string, git func(...string) string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir = t.TempDir()
	git = func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
			"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=t@example.com")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	// The audit journal naut run keeps in the project is ignored, as a
	// project would: the boot tree is clean.
	simTree(t, dir, map[string]string{"nautilus.yaml": actManifest, "tags/plant.yaml": actTags, "main.st": actMain, ".gitignore": "audit/\n"})
	git("init", "-q", "-b", "main")
	git("add", "-A")
	git("commit", "-q", "-m", "one")
	return dir, git
}

// actCommit writes files over the checkout and commits them.
func actCommit(t *testing.T, dir string, git func(...string) string, msg string, files map[string]string) string {
	t.Helper()
	simTree(t, dir, files)
	for name := range files {
		git("add", name)
	}
	git("commit", "-q", "-m", msg)
	return git("rev-parse", "HEAD")
}

// A commit that adds a tag in a tag file and uses it in ST is not logic
// only: activated, its ST ran against a tag the controller never declared,
// and every scan faulted with "undefined tag". Activation refuses it whole,
// a dry run the same, with a 409 that names the file; the commit the
// controller booted from still activates.
func TestActivateRefusesACommitThatChangesTags(t *testing.T) {
	dir, git := actRepo(t)
	one := git("rev-parse", "HEAD")
	p := nautRun(t, dir, nil, dir)
	p.scanned()
	two := actCommit(t, dir, git, "add a tag", map[string]string{
		"tags/plant.yaml": actTags + "- { name: Gain, role: setpoint, init: 3.0, desc: \"Gain\" }\n",
		"main.st":         strings.Replace(strings.Replace(actMain, "SP : REAL;", "SP : REAL; Gain : REAL;", 1), "SP * 2.0", "SP * Gain", 1),
	})
	for _, dry := range []string{"true", "false"} {
		code, _, body := p.do("POST", "/api/program/activate", "", `{"sha":"`+two+`","dryRun":`+dry+`}`)
		var r struct {
			ID    string `json:"id"`
			Files []struct{ Path, Change string }
		}
		_ = json.Unmarshal([]byte(body), &r)
		if code != 409 || r.ID != "activate/not-logic" || len(r.Files) != 1 || r.Files[0].Path != "tags/plant.yaml" || r.Files[0].Change != "changed" {
			t.Fatalf("activate (dryRun %s) a commit that adds a tag = %d %s, want 409 activate/not-logic naming tags/plant.yaml", dry, code, body)
		}
		// The machine-output guide's sample is this body, its order of
		// fields included, with this commit's ids in it.
		var short struct{ Short string }
		_ = json.Unmarshal([]byte(body), &short)
		sample := strings.ReplaceAll(docSamples(t)[3], "747473c656725a3891b80c1f90548f0668d2d4c3", two)
		sample = strings.ReplaceAll(sample, "747473c", short.Short)
		var doc, got bytes.Buffer
		if err := json.Compact(&doc, []byte(sample)); err != nil {
			t.Fatal(err)
		}
		if err := json.Compact(&got, []byte(body)); err != nil {
			t.Fatal(err)
		}
		if doc.String() != got.String() {
			t.Errorf("the machine-output guide's activate sample is not what naut run answers.\ndoc: %s\ngot: %s", doc.String(), got.String())
		}
	}
	if _, _, st := p.do("GET", "/api/state", "", ""); strings.Contains(st, "undefined tag") {
		t.Errorf("the controller faults after a refused activation: %s", st)
	}
	if code, _, body := p.do("POST", "/api/program/activate", "", `{"sha":"`+one+`"}`); code != 200 {
		t.Errorf("activate the commit the controller booted from = %d %s, want 200", code, body)
	}
}

// A commit that changes only the programs, but reads a tag no one declares,
// is refused by the swap itself, as a hand edit naming that tag is: it
// would fault every scan.
func TestActivateAndPutRefuseAReadOfNoTag(t *testing.T) {
	dir, git := actRepo(t)
	p := nautRun(t, dir, nil, dir)
	p.scanned()
	src := strings.Replace(strings.Replace(actMain, "SP : REAL;", "SP : REAL; Gain : REAL;", 1), "SP * 2.0", "SP * Gain", 1)
	sha := actCommit(t, dir, git, "read Gain", map[string]string{"main.st": src})
	code, _, body := p.do("POST", "/api/program/activate", "", `{"sha":"`+sha+`"}`)
	if code != 422 || !strings.Contains(body, "Gain is not a tag of this controller") {
		t.Errorf("activate a commit that reads no tag = %d %s, want 422 naming Gain", code, body)
	}
	put, _ := json.Marshal(map[string]string{"source": src})
	code, _, body = p.do("PUT", "/api/program", "", string(put))
	if code != 422 || !strings.Contains(body, "Gain is not a tag of this controller") {
		t.Errorf("PUT a program that reads no tag = %d %s, want 422 naming Gain", code, body)
	}
	if _, _, st := p.do("GET", "/api/state", "", ""); strings.Contains(st, "undefined tag") {
		t.Errorf("the controller faults after the refusals: %s", st)
	}
}

// History is read again when a commit is not in it: a commit made after
// the first /history read is found, and activates; built still names the
// commit the controller booted from.
func TestActivateFindsACommitMadeAfterTheFirstRead(t *testing.T) {
	dir, git := actRepo(t)
	one := git("rev-parse", "HEAD")
	p := nautRun(t, dir, nil, dir)
	p.scanned()
	if code, _, body := p.do("GET", "/api/program/history", "", ""); code != 200 {
		t.Fatalf("history = %d %s", code, body)
	}
	sha := actCommit(t, dir, git, "gain 3", map[string]string{"main.st": strings.Replace(actMain, "2.0", "3.0", 1)})
	code, _, body := p.do("POST", "/api/program/activate", "", `{"sha":"`+sha+`"}`)
	if code != 200 {
		t.Fatalf("activate a commit made after the first history read = %d %s, want 200", code, body)
	}
	_, _, hist := p.do("GET", "/api/program/history", "", "")
	var h struct {
		Built   string `json:"built"`
		Dirty   bool   `json:"builtDirty"`
		Active  string `json:"active"`
		Commits []struct {
			Sha string `json:"sha"`
		} `json:"commits"`
	}
	if err := json.Unmarshal([]byte(hist), &h); err != nil {
		t.Fatal(err)
	}
	if h.Active != sha || len(h.Commits) != 2 || h.Built != one || h.Dirty {
		t.Errorf("history after the activation: active %q, built %q (dirty %v), %d commits; want %s, %s (clean) and 2", h.Active, h.Built, h.Dirty, len(h.Commits), sha, one)
	}
}
