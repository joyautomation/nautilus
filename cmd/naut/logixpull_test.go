package main

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
	Written []string        `json:"written"`
	Diff    json.RawMessage `json:"diff"`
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
	if _, code := pullFrom(t, dir, pullDoc("XIO(A)OTE(Y);")); code != 0 {
		t.Fatal("pull failed")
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
