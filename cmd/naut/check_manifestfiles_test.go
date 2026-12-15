package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const mfProg = "PROGRAM main\nVAR x : BOOL; END_VAR\nx := TRUE;\nEND_PROGRAM\n"

func mfCheck(t *testing.T, files map[string]string) (checkReport, int) {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var code int
	out := captureStdout(t, func() int { code = runCheck([]string{"--json", "-render=false", dir}); return code })
	var r checkReport
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("stdout is not one JSON object: %v\n%s", err, out)
	}
	return r, code
}

func mfFind(r checkReport, id string) *checkDiag {
	for i := range r.Diagnostics {
		if r.Diagnostics[i].ID == id {
			return &r.Diagnostics[i]
		}
	}
	return nil
}

// A manifest naming a program that is not there is never clean, whether the
// walk found other sources or none at all.
func TestCheckManifestNamedProgramMissing(t *testing.T) {
	manifest := "name: d\ntasks:\n  - program: program.st\n    scan: 100ms\n"
	for name, extra := range map[string]map[string]string{
		"no sources at all":     {},
		"another source exists": {"other.st": mfProg},
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{"nautilus.yaml": manifest}
			for k, v := range extra {
				files[k] = v
			}
			r, code := mfCheck(t, files)
			d := mfFind(r, "manifest/missing-file")
			if code != 1 || r.Errors != 1 || d == nil {
				t.Fatalf("code=%d errors=%d, want exit 1 and manifest/missing-file: %+v", code, r.Errors, r.Diagnostics)
			}
			if d.File != "nautilus.yaml" && !strings.HasSuffix(d.File, "nautilus.yaml") || d.Line != 3 || !strings.Contains(d.Message, `"program.st"`) {
				t.Errorf("want nautilus.yaml line 3 naming program.st, got %+v", d)
			}
		})
	}
}

// A program the manifest names under vendor/ (which the walk skips) is
// compiled: its error is reported, not hidden.
func TestCheckManifestProgramUnderVendorIsCompiled(t *testing.T) {
	manifest := "name: d\ntasks:\n  - program: vendor/p.st\n    scan: 100ms\n"
	r, code := mfCheck(t, map[string]string{
		"nautilus.yaml": manifest,
		"vendor/p.st":   "PROGRAM main\nVAR x : BOOL; END_VAR\nx := nosuch;\nEND_PROGRAM\n",
	})
	if code != 1 || r.Files != 1 {
		t.Fatalf("code=%d files=%d, want 1 and 1 (vendor program compiled): %+v", code, r.Files, r.Diagnostics)
	}
	found := false
	for _, d := range r.Diagnostics {
		if d.Severity == "error" && strings.HasSuffix(d.File, "vendor/p.st") && strings.Contains(d.Message, "nosuch") {
			found = true
		}
	}
	if !found {
		t.Errorf("want the compile error in vendor/p.st: %+v", r.Diagnostics)
	}
	// and the same program, valid, is clean with files: 1
	r, code = mfCheck(t, map[string]string{"nautilus.yaml": manifest, "vendor/p.st": mfProg})
	if code != 0 || r.Files != 1 || r.Errors != 0 {
		t.Errorf("valid vendor program: code=%d files=%d errors=%d %+v", code, r.Files, r.Errors, r.Diagnostics)
	}
}

func TestCheckManifestTagAndAlarmFilesMissingOrOutside(t *testing.T) {
	r, code := mfCheck(t, map[string]string{
		"nautilus.yaml": "name: d\ntasks:\n  - program: main.st\n    scan: 100ms\ntag-files: [tags.yaml]\nalarm-files:\n  - ../alarms.yaml\n",
		"main.st":       mfProg,
	})
	if code != 1 {
		t.Fatalf("code=%d: %+v", code, r.Diagnostics)
	}
	lines := map[int]string{}
	for _, d := range r.Diagnostics {
		if d.ID == "manifest/missing-file" {
			lines[d.Line] = d.Message
		}
	}
	if !strings.Contains(lines[5], `"tags.yaml"`) || !strings.Contains(lines[7], "outside the project") {
		t.Errorf("want tag-files at line 5 and the ../ alarm file at line 7 outside the project: %v", lines)
	}
}

// No manifest, or a single file: nothing here changes.
func TestCheckWithoutManifestStillCleanOnNoSources(t *testing.T) {
	r, code := mfCheck(t, map[string]string{"README.md": "x"})
	if code != 0 || r.Errors != 0 {
		t.Errorf("no manifest, no sources: code=%d %+v", code, r.Diagnostics)
	}
}

// A manifest that does not read is an error diagnostic, not a bare exit 1
// with errors: 0.
func TestCheckUnreadableManifestWithNoSourcesIsADiagnostic(t *testing.T) {
	r, code := mfCheck(t, map[string]string{"nautilus.yaml": "name: d\nnonsense_key: 1\n"})
	if code != 1 || r.Errors < 1 || mfFind(r, "manifest/load") == nil {
		t.Errorf("code=%d errors=%d %+v", code, r.Errors, r.Diagnostics)
	}
}

// The rule runs for every manifest in scope, not only the first path's.
func TestCheckManifestFilesNestedAndSecondArgument(t *testing.T) {
	bad := "name: d\ntasks:\n  - program: gone.st\n    scan: 100ms\n"
	good := "name: d\ntasks:\n  - program: main.st\n    scan: 100ms\n"
	t.Run("nested manifest", func(t *testing.T) {
		r, code := mfCheck(t, map[string]string{"sub/nautilus.yaml": bad, "top.st": mfProg})
		if d := mfFind(r, "manifest/missing-file"); code != 1 || d == nil || !strings.HasSuffix(d.File, "sub/nautilus.yaml") {
			t.Fatalf("code=%d %+v", code, r.Diagnostics)
		}
	})
	t.Run("nested vendored program is compiled", func(t *testing.T) {
		r, code := mfCheck(t, map[string]string{
			"sub/nautilus.yaml": "name: d\ntasks:\n  - program: vendor/p.st\n    scan: 100ms\n",
			"sub/vendor/p.st":   "PROGRAM main\nVAR x : BOOL; END_VAR\nx := nosuch;\nEND_PROGRAM\n"})
		if code != 1 || r.Files != 1 {
			t.Fatalf("code=%d files=%d %+v", code, r.Files, r.Diagnostics)
		}
	})
	t.Run("two projects, only the second broken", func(t *testing.T) {
		r, code := mfCheck(t, map[string]string{
			"a/nautilus.yaml": good, "a/main.st": mfProg, "b/nautilus.yaml": bad})
		if d := mfFind(r, "manifest/missing-file"); code != 1 || d == nil || !strings.Contains(d.File, "b/") {
			t.Fatalf("code=%d %+v", code, r.Diagnostics)
		}
	})
	t.Run("nested manifest that does not read", func(t *testing.T) {
		r, code := mfCheck(t, map[string]string{"sub/nautilus.yaml": "name: d\nnonsense_key: 1\n", "top.st": mfProg})
		if code != 1 || mfFind(r, "manifest/load") == nil {
			t.Fatalf("code=%d %+v", code, r.Diagnostics)
		}
	})
}

// A missing file does not end the check: every error is in one run.
func TestCheckManifestMissingFileDoesNotStopTheRest(t *testing.T) {
	r, code := mfCheck(t, map[string]string{
		"nautilus.yaml": "name: d\ntasks:\n  - program: gone.st\n    scan: 100ms\n",
		"other.st":      "PROGRAM o\nVAR x : BOOL; END_VAR\nx := nosuch;\nEND_PROGRAM\n",
	})
	if code != 1 || r.Errors != 2 || mfFind(r, "manifest/missing-file") == nil {
		t.Fatalf("code=%d errors=%d, want the missing file and the compile error: %+v", code, r.Errors, r.Diagnostics)
	}
}

// A named program that is a dangling symlink or a symlink to a directory is
// one missing-file error, not a crash of the compile pass; the rest is still
// checked.
func TestCheckManifestSymlinkProgramRefused(t *testing.T) {
	for name, target := range map[string]string{"dangling": "nowhere.st", "to a directory": "."} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			w := func(n, b string) {
				if err := os.WriteFile(filepath.Join(dir, n), []byte(b), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			w("nautilus.yaml", "name: d\ntasks:\n  - program: link.st\n    scan: 100ms\n")
			w("other.st", "PROGRAM o\nVAR x : BOOL; END_VAR\nx := nosuch;\nEND_PROGRAM\n")
			if err := os.Symlink(target, filepath.Join(dir, "link.st")); err != nil {
				t.Skip(err)
			}
			var code int
			out := captureStdout(t, func() int { code = runCheck([]string{"--json", "-render=false", dir}); return code })
			var r checkReport
			if err := json.Unmarshal([]byte(out), &r); err != nil {
				t.Fatalf("stdout is not JSON (exit %d): %v\n%s", code, err, out)
			}
			missing := 0
			for _, d := range r.Diagnostics {
				if d.ID == "manifest/missing-file" {
					missing++
				}
			}
			if code != 1 || missing != 1 || r.Errors != 2 {
				t.Errorf("code=%d missing=%d errors=%d, want 1, 1, 2: %+v", code, missing, r.Errors, r.Diagnostics)
			}
		})
	}
}
