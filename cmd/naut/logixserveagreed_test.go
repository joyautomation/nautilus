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

// writePulled writes a logix-pulled.json for Fill.ld into dir.
func writePulled(t *testing.T, dir, controller string, files, proj map[string]string) {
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

	writePulled(t, dir, "Line", map[string]string{"Fill.ld": sumOf([]byte(pulled))}, nil)
	src, at, ok := plane()
	st, _ := os.Stat(filepath.Join(dir, pullRecordName))
	if !ok || src != pulled || !at.Equal(st.ModTime()) {
		t.Fatalf("after a pull: ok %v at %v src %q", ok, at, src)
	}

	writePulled(t, dir, "Line", map[string]string{"Fill.ld": "0"}, map[string]string{"Fill.ld": sumOf([]byte(pulled))})
	if src, _, ok := plane(); !ok || src != pulled {
		t.Fatalf("after a deploy from elsewhere: ok %v", ok)
	}

	writePulled(t, dir, "Other", map[string]string{"Fill.ld": sumOf([]byte(pulled))}, nil)
	if _, _, ok := plane(); ok {
		t.Error("ok on another controller's record")
	}

	writePulled(t, dir, "Line", map[string]string{"Fill.ld": sumOf([]byte(pulled))}, nil)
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
	if src, _, ok := agreed(); !ok || src != timerFillEdited {
		t.Errorf("after the terminal's online edit: ok %v, src %q", ok, src)
	}
}
