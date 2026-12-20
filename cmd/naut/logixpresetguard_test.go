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

	"slices"

	"github.com/joyautomation/nautilus/audit"
	"github.com/joyautomation/nautilus/logix/deploy"
	"github.com/joyautomation/nautilus/logix/facade"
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

	// The SDK's word alone is not certain: the one-shot edit does not read
	// the controller back, so the record stays cleared, with a line, and the
	// next online edit refuses what it would have kept.
	t.Run("an import the SDK says did not take, not looked at, leaves the record cleared", func(t *testing.T) {
		f, url, dir, stop := timerFillProject(t, nil)
		defer stop()
		baseWith(t, dir, "2000")
		f.importFails = sdkRefused
		var seen []string
		atImport(f, dir, &seen)
		writeFiles2(t, dir, map[string]string{"Fill.ld": timerFillEdited})
		out, errOut, code := deployOnline(t, url, dir, "--online")
		if code == 0 {
			t.Fatal("exit 0 for a refused import")
		}
		if len(seen) != 1 || seen[0] != "" {
			t.Errorf("the record when the import arrived: %q, want it cleared", seen)
		}
		if got := presetBaseFile(t, dir); got != "" {
			t.Errorf("the base holds d at %q, want the record left cleared", got)
		}
		if !strings.Contains(out+errOut, "preset record in") || !strings.Contains(out+errOut, "was cleared") {
			t.Errorf("no line says the record was cleared:\n%s%s", out, errOut)
		}
	})

	// The blocker of the review: the SDK answers with a refusal, and the
	// controller holds the sent routine all the same, its logic moving the
	// preset. The record must not come back, or the next edit keeps that
	// value as tuned on the controller.
	t.Run("an import answered with a refusal that took anyway: the next edit refuses the preset", func(t *testing.T) {
		f, url, dir, stop := timerFillProject(t, nil)
		defer stop()
		baseWith(t, dir, "2000")
		f.importFails = sdkRefused
		f.hook = func(r *http.Request) {
			if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/import-rungs") {
				f.controllerL5X = tuned(t, builtTimerFill(t, timerFillEdited))
			}
		}
		writeFiles2(t, dir, map[string]string{"Fill.ld": timerFillEdited})
		deployOnline(t, url, dir, "--online")
		f.importFails, f.seen = nil, nil
		out, errOut, code := deployOnline(t, url, dir, "--online")
		if code == 0 || imported(f) || strings.Contains(out+errOut, "the online edit keeps the controller's value") || !strings.Contains(out+errOut, "d.PRE") {
			t.Errorf("exit %d, imported %v; the next edit must refuse d.PRE, not keep it\n%s%s", code, imported(f), out, errOut)
		}
	})

	t.Run("the editor's edit: a refusal that took anyway leaves the record cleared", func(t *testing.T) {
		f, url, dir, stop := timerFillProject(t, nil)
		defer stop()
		baseWith(t, dir, "2000")
		f.importFails = sdkRefused
		f.hook = func(r *http.Request) {
			if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/import-rungs") {
				f.controllerL5X = tuned(t, builtTimerFill(t, timerFillEdited))
			}
		}
		var err1, err2 error
		var lines []string
		captureStderr(t, func() int {
			pl, release := servePlane(t, dir, url)
			defer release()
			_, err1 = pl.Deploy(context.Background(), timerFillEdited, func(l string) { lines = append(lines, l) })
			f.importFails, f.seen = nil, nil
			_, err2 = pl.Deploy(context.Background(), timerFillEdited, func(l string) { lines = append(lines, l) })
			return 0
		})
		if err1 == nil {
			t.Error("the first edit did not fail")
		}
		if err2 == nil || imported(f) || strings.Contains(strings.Join(lines, "\n"), "the online edit keeps the controller's value") {
			t.Errorf("the second edit: err %v, imported %v; it must refuse d.PRE\n%s", err2, imported(f), strings.Join(lines, "\n"))
		}
		if got := presetBaseFile(t, dir); got != "" {
			t.Errorf("the base holds d at %q, want it cleared", got)
		}
	})

	// The session reads the routine back: an unchanged controller is certain.
	t.Run("the editor's edit: a refusal and a controller read back unchanged gives the record back", func(t *testing.T) {
		f, url, dir, stop := timerFillProject(t, nil)
		defer stop()
		baseWith(t, dir, "2000")
		f.importFails = sdkRefused
		writeFiles2(t, dir, map[string]string{"Fill.ld": timerFillEdited})
		captureStderr(t, func() int {
			pl, release := servePlane(t, dir, url)
			defer release()
			if _, err := pl.Deploy(context.Background(), timerFillEdited, func(string) {}); err == nil {
				t.Error("the edit did not fail")
			}
			return 0
		})
		if got := presetBaseFile(t, dir); got != "2000" {
			t.Errorf("the base holds d at %q after an import that changed nothing, want 2000 back", got)
		}
	})

	t.Run("the editor's edit: a refusal and a controller read back changed stays cleared", func(t *testing.T) {
		f, url, dir, stop := timerFillProject(t, nil)
		defer stop()
		baseWith(t, dir, "2000")
		f.importFails = sdkRefused
		f.hook = func(r *http.Request) {
			if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/import-rungs") {
				f.controllerL5X = builtTimerFill(t, timerFillEdited)
			}
		}
		captureStderr(t, func() int {
			pl, release := servePlane(t, dir, url)
			defer release()
			_, _ = pl.Deploy(context.Background(), timerFillEdited, func(string) {})
			return 0
		})
		if got := presetBaseFile(t, dir); got != "" {
			t.Errorf("the base holds d at %q though the controller holds the sent routine, want it cleared", got)
		}
	})

	t.Run("the editor's edit: a refused token is certain and gives the record back", func(t *testing.T) {
		f, url, dir, stop := timerFillProject(t, nil)
		defer stop()
		baseWith(t, dir, "2000")
		f.importFails = map[string]any{"kind": "unauthorized", "fatal": true, "message": "token refused"}
		captureStderr(t, func() int {
			pl, release := servePlane(t, dir, url)
			defer release()
			_, _ = pl.Deploy(context.Background(), timerFillEdited, func(string) {})
			return 0
		})
		if got := presetBaseFile(t, dir); got != "2000" {
			t.Errorf("the base holds d at %q after a refused token, want 2000 back", got)
		}
	})

	// A retry after the agent dropped the session judges by what the first
	// pass read, not by the record the first pass cleared.
	t.Run("the agent drops the session at the import: the retry keeps the tune and sends", func(t *testing.T) {
		f, url, dir, stop := timerFillProject(t, tuned)
		defer stop()
		baseWith(t, dir, "2000")
		prev := f.hook
		n := 0
		f.hook = func(r *http.Request) {
			if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/import-rungs") {
				n++
				if n == 1 {
					f.importFails = map[string]any{"kind": "not_found", "fatal": false, "message": "no such session"}
				} else {
					f.importFails = nil
				}
			}
			if prev != nil {
				prev(r)
			}
		}
		var lines []string
		var err error
		captureStderr(t, func() int {
			pl, release := servePlane(t, dir, url)
			defer release()
			_, err = pl.Deploy(context.Background(), timerFillEdited, func(l string) { lines = append(lines, l) })
			return 0
		})
		if err != nil || n != 2 {
			t.Fatalf("err %v after %d imports; want the retry to send\n%s", err, n, strings.Join(lines, "\n"))
		}
		if !strings.Contains(strings.Join(lines, "\n"), "d.PRE: tuned on the controller, from 2000 to 7000") {
			t.Errorf("the retry did not judge by the first read:\n%s", strings.Join(lines, "\n"))
		}
		if got := presetBaseFile(t, dir); got != "2000" {
			t.Errorf("after the verify the base holds d at %q, want 2000", got)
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

// Where each ending leaves the file, and whether it says so.
func TestPresetGuardEndings(t *testing.T) {
	verified := &deploy.Report{Verified: true, HeldPresets: map[string]string{"Fill.d.PRE": "3000"}}
	unknown := &deploy.OutcomeUnknownError{Step: "download", Err: errors.New("x")}
	for _, c := range []struct {
		name  string
		rep   *deploy.Report
		err   error
		want  string
		saysI bool // one line says the record was cleared
	}{
		{"verified", verified, nil, "3000", false},
		{"in doubt", nil, unknown, "", true},
		{"a plain failure after the hook", nil, errors.New("x"), "", true},
		{"the controller was not in the start state", nil, &deploy.StartStateError{Raw: errors.New("x")}, "2000", false},
		{"the keyswitch kept it in Run", nil, &deploy.KeyswitchError{Mode: "Run"}, "2000", false},
		{"refused: not what was planned", nil, &deploy.PlanMismatchError{Why: "x", Stopped: true}, "2000", false},
		{"the controller was read back unchanged", nil, fmt.Errorf("w: %w", &deploy.UnchangedError{Err: errors.New("x")}), "2000", false},
		// Certain and in doubt in one error: in doubt wins, either way round.
		{"unchanged wrapping in doubt", nil, &deploy.UnchangedError{Err: unknown}, "", true},
		{"in doubt wrapping unchanged", nil, &deploy.OutcomeUnknownError{Step: "x", Err: &deploy.UnchangedError{Err: errors.New("x")}}, "", true},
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
			line, warning := g.settle(c.rep, c.err)
			if got := presetBaseFile(t, dir); got != c.want {
				t.Errorf("the base holds %q, want %q", got, c.want)
			}
			says := strings.Contains(line, "the preset record in ") && strings.Contains(line, "was cleared")
			if says != c.saysI || warning != "" {
				t.Errorf("line %q, warning %q; says cleared: want %v", line, warning, c.saysI)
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

// A clear that fails is the guard's own refusal: not worded as an audit
// entry's failure, and the journal ends "refused", nothing sent.
func TestPresetClearFailureIsRefusedNothingSent(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	f, url, stop := newFakeLogixd(t)
	defer stop()
	dir := writesFillProject(t, url, "allowed", auditPathLine)
	writeFiles2(t, dir, map[string]string{"Fill.ld": timerFillSrc})
	runsFill(t, f, url, dir)
	baseWith(t, dir, "2000")
	writeFiles2(t, dir, map[string]string{"Fill.ld": timerFillEdited})
	if err := os.MkdirAll(filepath.Join(dir, "journal"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o755)
	if f, err := os.CreateTemp(dir, "probe"); err == nil {
		f.Close()
		t.Skip("the folder is writable whatever its mode (root)")
	}
	out, errOut, code := deployOnline(t, url, dir, "--online")
	os.Chmod(dir, 0o755)
	if code == 0 || imported(f) {
		t.Fatalf("exit %d, imported %v\n%s%s", code, imported(f), out, errOut)
	}
	if strings.Contains(errOut, "audit entry could not be written") || !strings.Contains(errOut, "could not be cleared of the presets it records") || !strings.Contains(errOut, "nothing sent") {
		t.Errorf("the refusal is worded as an audit failure, or not as the guard's:\n%s", errOut)
	}
	entries := journalOf(t, filepath.Join(dir, "journal"))
	if len(entries) == 0 {
		t.Fatal("no journal entry")
	}
	last := entries[len(entries)-1]
	if last.Result != audit.ResultRefused || last.Detail["outcome"] != outcomeRefused {
		t.Errorf("the journal ends %s %v, want refused, nothing sent", last.Result, last.Detail)
	}
}

// A keyswitch that keeps the controller in Run sends nothing: the record
// goes back, and the next online edit keeps the tune.
func TestPresetKeyswitchGivesTheRecordBack(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	f, url, stop := newFakeLogixd(t)
	defer stop()
	dir := writesFillProject(t, url, "allowed", withDownloads(auditPathLine))
	writeFiles2(t, dir, map[string]string{"Fill.ld": timerFillSrc})
	runsFill(t, f, url, dir)
	f.controllerL5X = tuned(t, f.controllerL5X)
	baseWith(t, dir, "2000")
	writeFiles2(t, dir, map[string]string{"Fill.ld": strings.Replace(timerFillEdited, "T#2S", "T#9S", 1)})
	args := withPlan(t, dir, append(slices.Clone([]string{"--download", "--yes", "--program-mode", "--confirm", "Line"}), "--agent", url)...)
	f.mode = "Run"
	f.modeSetFails = map[string]any{"kind": "operation_failed", "fatal": false, "message": "the keyswitch is in RUN"}
	out, errOut, code := deployOnline(t, url, dir, args...)
	if code == 0 || !strings.Contains(errOut+out, "Nothing was downloaded") {
		t.Fatalf("exit %d; want the keyswitch refusal\n%s%s", code, out, errOut)
	}
	if got := presetBaseFile(t, dir); got != "2000" {
		t.Errorf("the base holds d at %q after a download that sent nothing, want 2000", got)
	}
}

// A download finds the record cleared when it reaches the controller, from
// the command and from the editor, and writes it after the verify.
func TestPresetRecordIsClearedWhenADownloadArrives(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	built := builtTimerFill(t, timerFillSrc)
	for _, serve := range []bool{true, false} {
		t.Run(fmt.Sprintf("serve=%v", serve), func(t *testing.T) {
			f, url, stop := newFakeLogixd(t)
			defer stop()
			dir := writesFillProject(t, url, "allowed", withDownloads(auditPathLine))
			writeFiles2(t, dir, map[string]string{"Fill.ld": timerFillSrc})
			f.controllerL5X, f.mode = tuned(t, built), "Program"
			baseWith(t, dir, "2000")
			var seen []string
			f.hook = func(r *http.Request) {
				if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/download") {
					seen = append(seen, presetBaseFile(t, dir))
					f.controllerL5X = built
				}
			}
			if serve {
				captureStderr(t, func() int {
					pl, release := servePlane(t, dir, url)
					defer release()
					if _, err := pl.Download(context.Background(), timerFillSrc, facade.DownloadOptions{ProgramMode: true, Confirm: "Line"}, func(string) {}); err != nil {
						t.Errorf("download: %v", err)
					}
					return 0
				})
			} else {
				args := withPlan(t, dir, append(slices.Clone([]string{"--download", "--yes", "--program-mode", "--confirm", "Line"}), "--agent", url)...)
				if out, errOut, code := deployOnline(t, url, dir, args...); code != 0 {
					t.Fatalf("exit %d\n%s%s", code, out, errOut)
				}
			}
			if len(seen) != 1 || seen[0] != "" {
				t.Errorf("the record when the download arrived: %q, want it cleared", seen)
			}
			if got := presetBaseFile(t, dir); got != "2000" {
				t.Errorf("after the verify the base holds d at %q, want 2000", got)
			}
		})
	}
}
