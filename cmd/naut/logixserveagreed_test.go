package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/logix/logixd"
)

// writePulled writes a logix-pulled.json for Fill.ld into dir, and when read
// is not zero, the mark of a pull that read the controller then.
func writePulled(t *testing.T, dir, controller string, read time.Time, files, proj map[string]string) {
	t.Helper()
	rec := newPullRecord(controller)
	rec.Files, rec.Project = files, proj
	b, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, pullRecordName), b, 0o644); err != nil {
		t.Fatal(err)
	}
	if !read.IsZero() {
		markRead(dir, read)
	}
}

// serve's program view takes the program file when logix-pulled.json says
// the controller holds it: after a pull (Files) or a deploy from elsewhere
// (Project), and on no other word.
func TestServeAgreedReadsThePullRecord(t *testing.T) {
	_, url, stop := newFakeLogixd(t)
	defer stop()
	dir := modeProject(t, url, func(string) string { return "" })
	p, err := loadLogixProject(dir)
	if err != nil {
		t.Fatal(err)
	}
	var plane func() (string, time.Time, bool)
	captureStderr(t, func() int {
		pl, release := logixProgramPlane(dir, p, logixd.New(url, ""))
		defer release()
		plane = pl.Agreed
		return 0
	})
	if plane == nil {
		t.Fatal("serve's program plane has no Agreed")
	}
	file := filepath.Join(dir, "Fill.ld")
	pulled := strings.Replace(fillLadder, "END_PROGRAM", "(* pulled *)\nEND_PROGRAM", 1)
	if err := os.WriteFile(file, []byte(pulled), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := plane(); ok {
		t.Fatal("ok with no record")
	}

	read := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	writePulled(t, dir, "Line", read, map[string]string{"Fill.ld": sumOf([]byte(pulled))}, nil)
	src, at, ok := plane()
	if !ok || src != pulled || !at.Equal(read) {
		t.Fatalf("after a pull: ok %v at %v src %q", ok, at, src)
	}

	writePulled(t, dir, "Line", time.Time{}, map[string]string{"Fill.ld": sumOf([]byte(pulled))}, map[string]string{"Fill.ld": sumOf([]byte(pulled))})
	if _, _, ok := plane(); ok {
		t.Error("ok on a record no pull or deploy marked (an import from a file, a git checkout)")
	}

	writePulled(t, dir, "Line", read, map[string]string{"Fill.ld": "0"}, map[string]string{"Fill.ld": sumOf([]byte(pulled))})
	if src, _, ok := plane(); !ok || src != pulled {
		t.Fatalf("after a deploy from elsewhere: ok %v", ok)
	}

	writePulled(t, dir, "Other", read, map[string]string{"Fill.ld": sumOf([]byte(pulled))}, nil)
	if _, _, ok := plane(); ok {
		t.Error("ok on another controller's record")
	}

	writePulled(t, dir, "Line", read, map[string]string{"Fill.ld": sumOf([]byte(pulled))}, nil)
	if err := os.WriteFile(file, []byte(pulled+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := plane(); ok {
		t.Error("ok on a file edited since the record")
	}
}

// A terminal's online edit records what it sent; serve's view takes it.
func TestServeAgreedFollowsATerminalDeploy(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	f, url, dir, stop := timerFillProject(t, nil)
	defer stop()
	p, err := loadLogixProject(dir)
	if err != nil {
		t.Fatal(err)
	}
	var agreed func() (string, time.Time, bool)
	captureStderr(t, func() int {
		pl, release := logixProgramPlane(dir, p, logixd.New(url, ""))
		defer release()
		agreed = pl.Agreed
		return 0
	})
	writeFiles2(t, dir, map[string]string{"Fill.ld": timerFillEdited})
	if src, _, ok := agreed(); ok && src == timerFillEdited {
		t.Fatal("the edited file is taken before any deploy")
	}
	out, errOut, code := deployOnline(t, url, dir, "--online")
	if code != 0 || !imported(f) {
		t.Fatalf("exit %d, imported %v\n%s%s", code, imported(f), out, errOut)
	}
	src, first, ok := agreed()
	if !ok || src != timerFillEdited || time.Since(first) > time.Minute {
		t.Fatalf("after the terminal's online edit: ok %v, at %v, src %q", ok, first, src)
	}

	// A later pull or deploy, then a git checkout of the file and its
	// record: both are new on disk, but no mark is for that record, so
	// serve's view does not take it for newer (review of #2184).
	recFile := filepath.Join(dir, pullRecordName)
	kept, err := os.ReadFile(recFile)
	if err != nil {
		t.Fatal(err)
	}
	writePulled(t, dir, "Line", first.Add(time.Minute), map[string]string{"Fill.ld": "later"}, nil)
	if err := os.WriteFile(recFile, kept, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := agreed(); ok {
		t.Error("ok on a record git restored")
	}
}

// A pull marks when it read the controller, from before its upload on, also
// when it changes nothing in the project.
func TestLogixPullRecordsWhenItRead(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	was := builtTimerFill(t, timerFillSrc)
	dir := filepath.Join(t.TempDir(), "line")
	before := time.Now()
	if p, code := pullFrom(t, dir, was); code != 0 {
		t.Fatalf("fresh pull: exit %d %+v", code, p)
	}
	readOf := func() time.Time {
		raw, err := os.ReadFile(filepath.Join(dir, pullRecordName))
		if err != nil {
			t.Fatal(err)
		}
		at, ok := readAt(dir, raw)
		if !ok {
			t.Fatal("no mark for the pull's record")
		}
		return at
	}
	fresh := readOf()
	if fresh.Before(before) || fresh.After(time.Now()) {
		t.Fatalf("fresh pull: read at %v, began %v", fresh, before)
	}
	tree := treeOf(t, dir)
	if p, code := pullFrom(t, dir, was); code != 0 {
		t.Fatalf("second pull: exit %d %+v", code, p)
	}
	if again := readOf(); !again.After(fresh) || !pullSameTree(tree, treeOf(t, dir)) {
		t.Fatalf("a pull that changed nothing: read at %v, first %v; the project the same: %v", again, fresh, pullSameTree(tree, treeOf(t, dir)))
	}
}
