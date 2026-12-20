package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// A source-protected routine (<EncodedData> in its program's <Routines>;
// the shape is assumed: no export of one has been seen) is nothing naut
// reads. A project imported from such an export records it (protected:), and
// every way of writing the project says what it would leave out, by name.

// protectedUpload is the split upload with its Calc routine source-protected.
func protectedUpload(t *testing.T) string {
	t.Helper()
	raw := readText(t, splitUpload(t))
	m := regexp.MustCompile(`(?s)<Routine Name="Calc".*?</Routine>`).FindString(raw)
	if m == "" {
		t.Fatal("no routine Calc in the split upload")
	}
	enc := `<EncodedData EncodedType="Routine" Name="Calc" Type="ST" EncryptionConfig="1">QUJDRA==</EncodedData>`
	p := filepath.Join(t.TempDir(), "protected.L5X")
	if err := os.WriteFile(p, []byte(strings.Replace(raw, m, enc, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLogixProtectedRoutineImportsAndEveryWriteSaysSo(t *testing.T) {
	up := protectedUpload(t)
	var out string
	proj := filepath.Join(t.TempDir(), "proj")
	out = captureStdout(t, func() int { return runLogixImport([]string{"--project", proj, up}) })
	if !strings.Contains(out, "1 routine source-protected, not carried") {
		t.Errorf("the import's count does not say 1 protected routine:\n%s", out)
	}
	yml := readText(t, filepath.Join(proj, "nautilus.yaml"))
	if !strings.Contains(yml, "protected: [Calc]") {
		t.Fatalf("the manifest does not record Calc:\n%s", yml)
	}
	if _, err := os.Stat(filepath.Join(proj, "Line_Calc.st")); err == nil {
		t.Errorf("a file was written for the protected routine")
	}

	t.Run("a write with no upload", func(t *testing.T) {
		said, code := captureStderr(t, func() int {
			return runLogixWrite([]string{"--project", proj, "-o", filepath.Join(t.TempDir(), "o.L5X")})
		})
		if code != 2 || !strings.Contains(said, "Line/Calc") || !strings.Contains(said, "only the upload has them") {
			t.Errorf("exit %d, said %q", code, said)
		}
	})
	t.Run("one routine alone", func(t *testing.T) {
		said, code := captureStderr(t, func() int {
			return runLogixWrite([]string{filepath.Join(proj, "Line_Ladder.ld"), "-o", filepath.Join(t.TempDir(), "o.L5X")})
		})
		if code != 2 || !strings.Contains(said, "is not written alone") || !strings.Contains(said, "source-protected routine(s) Calc") {
			t.Errorf("exit %d, said %q", code, said)
		}
	})
	t.Run("a write onto the upload keeps it", func(t *testing.T) {
		o := filepath.Join(t.TempDir(), "o.L5X")
		said, code := captureStderr(t, func() int {
			return runLogixWrite([]string{"--project", proj, "--onto", up, "-o", o})
		})
		if code != 0 {
			t.Fatalf("exit %d: %s", code, said)
		}
		if !strings.Contains(readText(t, o), `<EncodedData EncodedType="Routine" Name="Calc" Type="ST" EncryptionConfig="1">QUJDRA==</EncodedData>`) {
			t.Errorf("the written project lost the protected routine")
		}
		if !strings.Contains(said, "routine Line/Calc") || !strings.Contains(said, "source-protected") {
			t.Errorf("the write does not name it: %s", said)
		}
	})
	t.Run("a download", func(t *testing.T) {
		dl := downloadProject(t, up)
		d := newLineDownloader(t, up)
		editProject(t, dl, "Line_Ladder.ld", "GT(", "GE(")
		name, token, plan := d.plan(dl)
		wantAll(t, plan, "routines to replace:", "  Line/Ladder",
			"source-protected routine(s) Line/Calc: naut cannot read them, so the download does not send them, and they stay as the controller has them")
		if strings.Contains(plan, "  Line/Calc") {
			t.Errorf("the plan sends the protected routine:\n%s", plan)
		}
		if out, stderr, code := d.confirm(dl, name, token); code != 0 {
			t.Fatalf("the download: exit %d:\n%s%s", code, out, stderr)
		}
		for _, p := range d.partials {
			if strings.Contains(string(p), `Name="Calc"`) {
				t.Errorf("an import into the copy carries the protected routine:\n%s", p)
			}
		}
	})
}

// A protected program a task schedules is not the project's: a download
// would take it out of the task, so it is refused, and the text names the
// program and says to leave the task as it is.
func TestLogixDownloadRefusesATaskWithAProtectedProgram(t *testing.T) {
	raw := readText(t, splitUpload(t))
	raw = strings.Replace(raw, "</Programs>", `<EncodedData EncodedType="Program" Name="Hidden" EncryptionConfig="1">QUJDRA==</EncodedData></Programs>`, 1)
	raw = regexp.MustCompile(`(?s)(<ScheduledPrograms>.*?)(</ScheduledPrograms>)`).ReplaceAllString(raw, `$1<ScheduledProgram Name="Hidden"/>$2`)
	up := filepath.Join(t.TempDir(), "hidden.L5X")
	if err := os.WriteFile(up, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	proj := downloadProject(t, up)
	d := newLineDownloader(t, up)
	out, stderr, code := d.deploy(proj, "--download")
	said := out + stderr
	if code == 0 || !strings.Contains(said, "source-protected program Hidden, which naut cannot carry") || !strings.Contains(said, "Leave the task as it is") {
		t.Errorf("exit %d:\n%s", code, said)
	}
	if strings.Contains(said, "make the two the same") {
		t.Errorf("it tells the user to make them the same:\n%s", said)
	}
}
