package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/deploy"
)

// The preset record's crash window: the record is cleared on disk before
// anything is sent and written again only after the verify, so every way of
// dying in between leaves no record.

func baseWith(t *testing.T, dir, pre string) {
	t.Helper()
	b := deploy.NewBase()
	b.Settings["Fill.d.PRE"] = pre
	if err := b.Write(dir); err != nil {
		t.Fatal(err)
	}
}

// atImport records the record on disk at the moment the import reaches the
// controller.
func atImport(f *fakeLogixd, dir string, got *[]string) {
	prev := f.hook
	f.hook = func(r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/import-rungs") {
			pre := ""
			if b, _ := deploy.ReadBase(dir); b != nil {
				pre = b.Settings["Fill.d.PRE"]
			}
			*got = append(*got, pre)
		}
		if prev != nil {
			prev(r)
		}
	}
}

func TestPresetRecordIsClearedBeforeTheSend(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	t.Run("a tune kept by the edit that clears the record is in the held set after it", func(t *testing.T) {
		f, url, dir, stop := timerFillProject(t, tuned)
		defer stop()
		baseWith(t, dir, "2000")
		var seen []string
		atImport(f, dir, &seen)
		writeFiles2(t, dir, map[string]string{"Fill.ld": timerFillEdited})
		out, errOut, code := deployOnline(t, url, dir, "--online")
		if code != 0 || !imported(f) {
			t.Fatalf("exit %d\n%s%s", code, out, errOut)
		}
		if !strings.Contains(out, "d.PRE: tuned on the controller, from 2000 to 7000: the online edit keeps the controller's value") {
			t.Errorf("the edit did not judge by the record it read before the clear:\n%s", out)
		}
		if len(seen) != 1 || seen[0] != "" {
			t.Errorf("the record when the import arrived: %q, want it cleared", seen)
		}
		if got := presetBaseFile(t, dir); got != "2000" {
			t.Errorf("after the verify the base holds d at %q, want 2000", got)
		}
	})

	t.Run("a verify that fails leaves no record", func(t *testing.T) {
		f, url, dir, stop := timerFillProject(t, nil)
		defer stop()
		baseWith(t, dir, "2000")
		// The import is answered and the controller holds something else.
		f.hook = func(r *http.Request) {
			if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/import-rungs") {
				f.controllerL5X = builtTimerFill(t, timerFillSrc)
			}
		}
		writeFiles2(t, dir, map[string]string{"Fill.ld": timerFillEdited})
		out, errOut, code := deployOnline(t, url, dir, "--online")
		if code != 1 || !strings.Contains(errOut, "OUTCOME UNKNOWN") {
			t.Fatalf("exit %d; want a verify in doubt\n%s%s", code, out, errOut)
		}
		if got := presetBaseFile(t, dir); got != "" {
			t.Errorf("the base holds d at %q after a failed verify, want no record", got)
		}
	})

	t.Run("an import the SDK says did not take gives the record back", func(t *testing.T) {
		f, url, dir, stop := timerFillProject(t, nil)
		defer stop()
		baseWith(t, dir, "2000")
		f.importFails = sdkRefused
		var seen []string
		atImport(f, dir, &seen)
		writeFiles2(t, dir, map[string]string{"Fill.ld": timerFillEdited})
		if _, _, code := deployOnline(t, url, dir, "--online"); code == 0 {
			t.Fatal("exit 0 for a refused import")
		}
		if len(seen) != 1 || seen[0] != "" {
			t.Errorf("the record when the import arrived: %q, want it cleared", seen)
		}
		if got := presetBaseFile(t, dir); got != "2000" {
			t.Errorf("the base holds d at %q after an import that changed nothing, want 2000 back", got)
		}
	})

	t.Run("a record that cannot be cleared stops the edit before anything is sent", func(t *testing.T) {
		f, url, dir, stop := timerFillProject(t, nil)
		defer stop()
		baseWith(t, dir, "2000")
		writeFiles2(t, dir, map[string]string{"Fill.ld": timerFillEdited})
		// A folder that takes no new file: the atomic write cannot start.
		if err := os.Chmod(dir, 0o555); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(dir, 0o755)
		if f, err := os.CreateTemp(dir, "probe"); err == nil {
			f.Close()
			t.Skip("the folder is writable whatever its mode (root)")
		}
		out, errOut, code := deployOnline(t, url, dir, "--online")
		if code == 0 || imported(f) || !strings.Contains(errOut, "could not be cleared of the presets it records before the transfer") || !strings.Contains(errOut, "nothing sent") {
			t.Errorf("exit %d, imported %v; want a refusal, nothing sent\n%s%s", code, imported(f), out, errOut)
		}
		if got := presetBaseFile(t, dir); got != "2000" {
			t.Errorf("the base holds d at %q, want it as it was", got)
		}
	})

	t.Run("the editor's edit clears it too", func(t *testing.T) {
		f, url, dir, stop := timerFillProject(t, tuned)
		defer stop()
		baseWith(t, dir, "2000")
		var seen []string
		atImport(f, dir, &seen)
		captureStderr(t, func() int {
			pl, release := servePlane(t, dir, url)
			defer release()
			if _, err := pl.Deploy(context.Background(), timerFillEdited, func(string) {}); err != nil {
				t.Errorf("edit: %v", err)
			}
			return 0
		})
		if len(seen) != 1 || seen[0] != "" {
			t.Errorf("the record when the import arrived: %q, want it cleared", seen)
		}
		if got := presetBaseFile(t, dir); got != "2000" {
			t.Errorf("after the verify the base holds d at %q, want 2000", got)
		}
	})
}

// Where each ending leaves the file.
func TestPresetGuardEndings(t *testing.T) {
	verified := &deploy.Report{Verified: true, HeldPresets: map[string]string{"Fill.d.PRE": "3000"}}
	for _, c := range []struct {
		name string
		rep  *deploy.Report
		err  error
		want string
	}{
		{"verified", verified, nil, "3000"},
		{"in doubt", nil, &deploy.OutcomeUnknownError{Step: "download", Err: errors.New("x")}, ""},
		{"a plain failure after the hook", nil, errors.New("x"), ""},
		{"the controller was not in the start state", nil, &deploy.StartStateError{Raw: errors.New("x")}, "2000"},
		{"the SDK said the import did not take", nil, fmt.Errorf("w: %w", &deploy.UnchangedError{Err: errors.New("x")}), "2000"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			baseWith(t, dir, "2000")
			g := &presetGuard{dir: dir}
			if _, err := g.before(nil)(&deploy.Report{}); err != nil {
				t.Fatal(err)
			}
			if got := presetBaseFile(t, dir); got != "" {
				t.Fatalf("after the hook the base holds %q, want it cleared", got)
			}
			// A second hook (the session reopened) keeps the first record.
			if _, err := g.before(nil)(&deploy.Report{}); err != nil {
				t.Fatal(err)
			}
			g.settle(c.rep, c.err)
			if got := presetBaseFile(t, dir); got != c.want {
				t.Errorf("the base holds %q, want %q", got, c.want)
			}
		})
	}
	t.Run("a refusing hook leaves the record", func(t *testing.T) {
		dir := t.TempDir()
		baseWith(t, dir, "2000")
		g := &presetGuard{dir: dir}
		_, err := g.before(func(*deploy.Report) (string, error) { return "", errors.New("no audit") })(&deploy.Report{})
		if err == nil || presetBaseFile(t, dir) != "2000" {
			t.Errorf("err %v, base %q", err, presetBaseFile(t, dir))
		}
	})
	_ = filepath.Join
}
