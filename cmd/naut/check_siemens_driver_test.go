package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const siemensDriverSection = `driver:
  type: siemens
  name: cpu1
  host: 192.0.2.10
  username: naut
  cert-sha256: abababababababababababababababababababababababababababababababab
  manifest: siemens_manifest.yaml
`

const siemensDriverManifest = "tags:\n  - { name: Level, symbol: '\"Tags\".Level', type: REAL }\n"

// A type: siemens driver reads a CPU from a program nautilus runs; with
// target: siemens the program runs on the CPU. check refuses the pair,
// naming both ways out (#1500 ruling 5), and the deploy path's shared
// writer input refuses it too, so check and deploy agree. Without the
// target the project checks clean, with a warning naming where the
// password comes from.
func TestCheckRefusesSiemensDriverOnSiemensTarget(t *testing.T) {
	t.Setenv("NAUTILUS_SIEMENS_WEB_PASSWORD_NAUT", "")
	t.Setenv("NAUTILUS_SIEMENS_WEB_PASSWORD_NAUT_FILE", "")
	files := map[string]string{
		"nautilus.yaml":         goodSiemensManifest + siemensDriverSection,
		"main.st":               siemensCheckProgram,
		"siemens_manifest.yaml": siemensDriverManifest,
	}
	out, code := checkIn(t, files)
	want := "driver cpu1 is type: siemens, which reads a CPU from a program nautilus runs"
	if code != 1 || !strings.Contains(out, want) || !strings.Contains(out, "remove target: siemens") {
		t.Fatalf("exit %d, want 1 and %q:\n%s", code, want, out)
	}

	dir := t.TempDir()
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := siemensWriterInput(dir, ""); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("the deploy path's writer input: %v", err)
	}

	plain := strings.SplitN(goodSiemensManifest, "target:", 2)[0]
	files["nautilus.yaml"] = plain + siemensDriverSection
	out, code = checkIn(t, files)
	if code != 0 || !strings.Contains(out, "warning") || !strings.Contains(out, "NAUTILUS_SIEMENS_WEB_PASSWORD_NAUT") {
		t.Fatalf("on nautilus: exit %d, want 0 with the password warning:\n%s", code, out)
	}
}
