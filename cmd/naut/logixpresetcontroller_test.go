package main

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/deploy"
	"github.com/joyautomation/nautilus/logix/facade"
)

// The preset record of a one-routine project is the controller's own fact:
// it names the controller it was made from, and another controller does not
// believe it. A base made new, by an online edit or a download of a recorded
// project, names it too.

// presetBaseController is the controller name in the base of dir.
func presetBaseController(t *testing.T, dir string) string {
	t.Helper()
	b, err := deploy.ReadBase(dir)
	if err != nil || b == nil {
		t.Fatalf("logix-base.json: %v %v", b, err)
	}
	return b.Controller
}

func TestLogixOnlineEditRecordsThePresetsOfItsController(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	t.Run("a base made new", func(t *testing.T) {
		f, url, dir, stop := timerFillProject(t, nil)
		defer stop()
		writeFiles2(t, dir, map[string]string{"Fill.ld": timerFillEdited})
		out, errOut, code := deployOnline(t, url, dir, "--online")
		if code != 0 || !imported(f) {
			t.Fatalf("exit %d\n%s%s", code, out, errOut)
		}
		if got := presetBaseController(t, dir); got != "Line" {
			t.Errorf("the base names controller %q, want Line", got)
		}
	})
	t.Run("another controller's record is stamped over by the edit", func(t *testing.T) {
		f, url, dir, stop := timerFillProject(t, nil)
		defer stop()
		b := deploy.NewBase()
		b.Controller, b.Settings["Fill.d.PRE"] = "Elsewhere", "9000"
		if err := b.Write(dir); err != nil {
			t.Fatal(err)
		}
		writeFiles2(t, dir, map[string]string{"Fill.ld": timerFillEdited})
		out, errOut, code := deployOnline(t, url, dir, "--online")
		if code != 0 || !imported(f) {
			t.Fatalf("exit %d\n%s%s", code, out, errOut)
		}
		if got := presetBaseController(t, dir); got != "Line" || presetBaseFile(t, dir) != "2000" {
			t.Errorf("the base names %q and holds d at %q, want Line and 2000", got, presetBaseFile(t, dir))
		}
	})
	t.Run("a record of another controller is not believed", func(t *testing.T) {
		f, url, dir, stop := timerFillProject(t, tuned)
		defer stop()
		b := deploy.NewBase()
		b.Controller, b.Settings["Fill.d.PRE"] = "Elsewhere", "2000"
		if err := b.Write(dir); err != nil {
			t.Fatal(err)
		}
		writeFiles2(t, dir, map[string]string{"Fill.ld": timerFillEdited})
		out, errOut, code := deployOnline(t, url, dir, "--online")
		if code == 0 || imported(f) {
			t.Fatalf("the tune of another controller's record was kept: exit %d\n%s%s", code, out, errOut)
		}
		all := out + errOut
		for _, want := range []string{`records presets of controller "Elsewhere"`, `this is controller "Line"`, "d.PRE: 7000 on the controller, 2000 in the project", "naut logix base --controller Line --from UPLOAD.L5X"} {
			if !strings.Contains(all, want) {
				t.Errorf("no %q in:\n%s", want, all)
			}
		}
		if strings.Contains(all, "tuned on the controller") {
			t.Errorf("a tune is kept:\n%s", all)
		}
	})
}

func TestLogixServeDownloadRecordsThePresetsOfItsController(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	built := builtTimerFill(t, timerFillSrc)
	for _, c := range []struct{ name, was string }{{"a base made new", ""}, {"over another controller's", "Elsewhere"}} {
		t.Run(c.name, func(t *testing.T) {
			f, url, stop := newFakeLogixd(t)
			defer stop()
			dir := writesFillProject(t, url, "allowed", withDownloads(noExtra))
			writeFiles2(t, dir, map[string]string{"Fill.ld": timerFillSrc})
			f.controllerL5X, f.mode = tuned(t, built), "Program"
			if c.was != "" {
				b := deploy.NewBase()
				b.Controller, b.Settings["Fill.d.PRE"] = c.was, "9000"
				if err := b.Write(dir); err != nil {
					t.Fatal(err)
				}
			}
			f.hook = func(r *http.Request) {
				if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/download") {
					f.controllerL5X = built
				}
			}
			var err error
			captureStderr(t, func() int {
				pl, release := servePlane(t, dir, url)
				defer release()
				_, err = pl.Download(context.Background(), timerFillSrc, facade.DownloadOptions{ProgramMode: true, Confirm: "Line"}, func(string) {})
				return 0
			})
			if err != nil {
				t.Fatal(err)
			}
			if got := presetBaseController(t, dir); got != "Line" || presetBaseFile(t, dir) != "2000" {
				t.Errorf("the base names %q and holds d at %q, want Line and 2000", got, presetBaseFile(t, dir))
			}
			if _, err := os.Stat(filepath.Join(dir, deploy.BaseName)); err != nil {
				t.Error(err)
			}
		})
	}
}

// The two bases a recorded project's transfer makes new name their controller.
func TestLogixRecordedProjectTransfersNameTheirNewBase(t *testing.T) {
	up := splitUpload(t)
	t.Run("an online edit", func(t *testing.T) {
		proj := lineProject(t, up)
		editProject(t, proj, "Line_Calc.st", "1000", "2000")
		dropBase(t, proj)
		f := newLineController(t, up)
		if out, stderr, code := f.edit(proj, "--overwrite", "Line/Calc"); code != 0 || len(f.imports) != 1 {
			t.Fatalf("exit %d, %d import(s):\n%s%s", code, len(f.imports), out, stderr)
		}
		if b := baseOf(t, proj); b == nil || b.Controller != "Mini" {
			t.Errorf("the base after it: %+v", b)
		}
	})
	t.Run("a download", func(t *testing.T) {
		proj := downloadProject(t, up)
		d := newLineDownloader(t, up)
		editProject(t, proj, "Line_Ladder.ld", "GT(", "GE(")
		dropBase(t, proj)
		name, token, _ := d.plan(proj, "--overwrite", "Line/Ladder")
		if out, stderr, code := d.confirm(proj, name, token, "--overwrite", "Line/Ladder"); code != 0 || d.downloads != 1 {
			t.Fatalf("exit %d, %d download(s):\n%s%s", code, d.downloads, out, stderr)
		}
		if b := baseOf(t, proj); b == nil || b.Controller != "Mini" {
			t.Errorf("the base after it: %+v", b)
		}
	})
}
