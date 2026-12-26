package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/logix/deploy"
	"github.com/joyautomation/nautilus/logix/facade"
	"github.com/joyautomation/nautilus/logix/logixd"
)

// The tests' deploys mark a directory of their own, never the user's.
func init() {
	sentRoot = func() (string, error) { return filepath.Join(os.TempDir(), "naut-test-cache"), nil }
}

// marks are the project's, as naut logix serve --project lists them.
func marks(t *testing.T, dir string) []facade.SentDeploy {
	t.Helper()
	m, err := project.ReadManifest(os.DirFS(dir), "")
	if err != nil {
		t.Fatal(err)
	}
	return sentDeploys(dir, m.Target.Logix.CommPath)
}

// A terminal's deploy is marked for a serve of the project whichever way it
// goes, with how it ended; one that sends nothing leaves no mark. Every one
// verified writes logix-pulled.json too.
func TestATerminalsDeployIsMarked(t *testing.T) {
	check := func(t *testing.T, dir string, n int, download, verified bool) {
		t.Helper()
		ms := marks(t, dir)
		if len(ms) != n {
			t.Fatalf("%d marks, want %d: %+v", len(ms), n, ms)
		}
		if n == 0 {
			return
		}
		var last facade.SentDeploy
		for _, m := range ms {
			if m.At.After(last.At) {
				last = m
			}
		}
		if last.Download != download || last.Verified != verified || last.Ended.Before(last.At) || last.ID == "" {
			t.Errorf("mark %+v, want download %v, verified %v and its end", last, download, verified)
		}
		if _, err := os.Stat(filepath.Join(dir, pullRecordName)); err != nil {
			t.Errorf("no pull record: %v", err)
		}
	}
	t.Run("one program", func(t *testing.T) {
		h := newHandProject(t)
		h.download(timerFillSrc)
		check(t, h.dir, 1, true, true)
		h.online(timerFillEdited)
		check(t, h.dir, 2, false, true)
		h.online(timerFillEdited) // nothing to send
		check(t, h.dir, 2, false, true)
		if _, _, code := deployOnline(t, h.url, h.dir); code != 0 { // a preview
			t.Fatalf("preview: exit %d", code)
		}
		check(t, h.dir, 2, false, true)
		h.write(timerFillSrc)
		h.f.importFails = sdkStopped
		if _, _, code := deployOnline(t, h.url, h.dir, "--online"); code == 0 {
			t.Fatal("a deploy in doubt: exit 0")
		}
		check(t, h.dir, 3, false, false)
	})
	t.Run("recorded online edit", func(t *testing.T) {
		up := splitUpload(t)
		proj, f := lineProject(t, up), newLineController(t, up)
		editProject(t, proj, "Line_Ladder.ld", "GT(", "GE(")
		if stdout, stderr, code := f.edit(proj, "--routine", "Line/Ladder"); code != 0 {
			t.Fatalf("exit %d\n%s%s", code, stdout, stderr)
		}
		check(t, proj, 1, false, true)
	})
	t.Run("recorded download", func(t *testing.T) {
		up := splitUpload(t)
		proj, d := downloadProject(t, up), newLineDownloader(t, up)
		editProject(t, proj, "Line_Calc.st", "1000", "2000")
		name, token, _ := d.plan(proj)
		check(t, proj, 0, false, false)
		if stdout, stderr, code := d.confirm(proj, name, token); code != 0 {
			t.Fatalf("exit %d\n%s%s", code, stdout, stderr)
		}
		check(t, proj, 1, true, true)
	})
	t.Run("from the editor", func(t *testing.T) { // serve knows its own
		h := newHandProject(t)
		h.download(timerFillSrc)
		h.warm(timerFillEdited)
		check(t, h.dir, 1, true, true)
	})
}

// Serve tells a change by the name nautilus.yaml has for the controller, by
// which the editor finds the project to pull into.
func TestAServesPlaneNamesTheController(t *testing.T) {
	h := newHandProject(t)
	one, release := servePlane(t, h.dir, h.url)
	defer release()
	p, err := loadLogixRecord(lineProject(t, splitUpload(t)))
	if err != nil {
		t.Fatal(err)
	}
	many, release2 := recordedProgramPlane(t.TempDir(), p, logixd.New(h.url, ""))
	defer release2()
	if one.Controller != "Line" || many.Controller == "" || many.Controller != p.target.Controller {
		t.Errorf("one program's plane names %q, a recorded project's %q", one.Controller, many.Controller)
	}
}

// The mark is there before the deploy sends, open, once the hook it wraps
// let the deploy go; another controller's and an old one are not listed.
func TestSentMark(t *testing.T) {
	dir := t.TempDir()
	no := &sentMark{CommPath: "A"}
	if _, err := no.markBefore(dir, func(*deploy.Report) (string, error) { return "", errors.New("no") })(nil); err == nil {
		t.Fatal("the refusal is lost")
	}
	no.markEnded(nil, errors.New("no"))
	m := &sentMark{CommPath: "A"}
	if note, err := m.markBefore(dir, func(*deploy.Report) (string, error) { return "kept", nil })(nil); err != nil || note != "kept" {
		t.Fatalf("the wrapped hook's answer became %q, %v", note, err)
	}
	if ms := sentDeploys(dir, "A"); len(ms) != 1 || !ms[0].Ended.IsZero() || ms[0].Verified {
		t.Fatalf("marks while it runs: %+v", ms)
	}
	if ms := sentDeploys(dir, "B"); len(ms) != 0 {
		t.Errorf("another controller's marks: %+v", ms)
	}
	old := time.Now().Add(-2 * sentKeep)
	if err := os.Chtimes(m.path, old, old); err != nil {
		t.Fatal(err)
	}
	n := &sentMark{CommPath: "A"}
	if _, err := n.markBefore(dir, nil)(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(m.path); !os.IsNotExist(err) {
		t.Errorf("an old mark is kept: %v", err)
	}
}

// inEdit is an upload taken between Accept and Assemble in Studio 5000: the
// routine's old rung and its new one, side by side.
func inEdit(t *testing.T, doc string) string {
	t.Helper()
	at := strings.Index(doc, `Type="N"`)
	from := strings.LastIndex(doc[:max(at, 0)], "<Rung ")
	end := strings.Index(doc[max(at, 0):], "</Rung>")
	if at < 0 || from < 0 || end < 0 {
		t.Fatal("no rung in the upload")
	}
	end += at + len("</Rung>")
	r := doc[from:end]
	return doc[:from] + strings.Replace(r, `Type="N"`, `Type="IR"`, 1) + strings.Replace(r, `Type="N"`, `Type="rR"`, 1) + doc[end:]
}

// A pull while an online edit is not assembled writes nothing and names the
// routine, into a project and into a new one.
func TestLogixPullRefusesAnOnlineEditNotAssembled(t *testing.T) {
	h := newHandProject(t)
	h.download(timerFillSrc)
	whole := h.f.controllerL5X
	h.f.controllerL5X = inEdit(t, whole)
	tree := treeOf(t, h.dir)
	fresh := filepath.Join(t.TempDir(), "new")
	for name, run := range map[string]func() (pulled, int){
		"into the project": func() (pulled, int) { return h.pull() },
		"into a new one":   func() (pulled, int) { return pullOf(t, h.url, fresh, "--comm-path", "Line") },
	} {
		p, code := run()
		for _, want := range []string{"online edits that are not assembled", "has rung", "(IR)", "Assemble or cancel them in Studio 5000, then pull"} {
			if code != 1 || !strings.Contains(p.Error, want) {
				t.Errorf("%s: exit %d, error %q does not say %q", name, code, p.Error, want)
			}
		}
	}
	if !pullSameTree(tree, treeOf(t, h.dir)) {
		t.Error("the refused pull changed the project")
	}
	if _, err := os.Stat(fresh); !os.IsNotExist(err) {
		t.Errorf("the refused pull made a project: %v", err)
	}
	h.f.controllerL5X = whole
	if p, code := h.pull(); code != 0 {
		t.Errorf("assembled: exit %d\n%s", code, said(p))
	}
}
