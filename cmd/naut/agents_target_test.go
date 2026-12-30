package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const logixManifest = "name: t\ntarget:\n  logix:\n    processor: 1756-L85E\n    revision: \"38.11\"\n"

// #1711: a project whose manifest names the Logix target gets a section
// that says what Logix accepts, above the language table; a project with no
// target gets neither the section nor a change to the table.
func TestAgentsTextIsTargetAware(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "main.st"), []byte("PROGRAM main\nEND_PROGRAM\n"), 0o644)
	if got := agentsFeaturesFor(dir); got.Target != "" {
		t.Fatalf("no target in the manifest, Target = %q", got.Target)
	}
	plain := agentsText(agentsFeaturesFor(dir))
	if strings.Contains(plain, "This project targets Allen-Bradley Logix") {
		t.Errorf("a project with no target must not carry the Logix section")
	}

	os.WriteFile(filepath.Join(dir, "nautilus.yaml"), []byte(logixManifest), 0o644)
	f := agentsFeaturesFor(dir)
	if f.Target != "logix" {
		t.Fatalf("Target = %q, want logix", f.Target)
	}
	text := agentsText(f)
	sec, table := strings.Index(text, "## This project targets Allen-Bradley Logix"), strings.Index(text, agentsLanguageHeading)
	if sec < 0 || table < 0 || sec > table {
		t.Fatalf("the Logix section (at %d) must come before the language table (at %d)", sec, table)
	}
	for _, want := range []string{"no SFC", "PID in an ST program only", "overrides the language table"} {
		if !strings.Contains(text, want) {
			t.Errorf("the Logix guidance does not say %q", want)
		}
	}
	// Nothing else moved: the target text is the plain text with one section in.
	if strings.Replace(text, text[sec:table], "", 1) != plain {
		t.Errorf("the target section is not the only difference from the plain text")
	}
}

// The section says Logix refuses SFC and a PID outside ST; the writer says the
// same,
// so a change to the writer cannot leave the guidance stale unseen.
func TestAgentsLogixSectionMatchesTheWriter(t *testing.T) {
	out, code := checkIn(t, map[string]string{
		"nautilus.yaml": logixManifest + "tasks:\n  - { program: loop.st, scan: 100ms }\n",
		"loop.st":       "PROGRAM Loop\nVAR\n  tic : PID;\nEND_VAR\ntic(AUTO := TRUE, PV := 1.0, SP := 2.0, KP := 1.0, KI := 0.1, CV_MIN := 0.0, CV_MAX := 100.0, DIRECT := FALSE);\nEND_PROGRAM\n",
	})
	if code != 0 {
		t.Errorf("Logix no longer takes a PID in ST, as the guidance says it does (exit %d):\n%s", code, out)
	}
	if out, _ := checkIn(t, map[string]string{
		"nautilus.yaml": logixManifest,
		"loop.fbd":      "PROGRAM Loop\nVAR tic : PID; a : REAL; END_VAR\nFBD\n  tic : PID(AUTO := TRUE, PV := 1.0, SP := 2.0)\n  a := tic.CV\nEND_FBD\nEND_PROGRAM\n",
	}); !strings.Contains(out, "does not write a PID in an FBD program") {
		t.Errorf("Logix no longer refuses PID in FBD the way the guidance says:\n%s", out)
	}
	if out, _ := checkIn(t, map[string]string{
		"nautilus.yaml": logixManifest,
		"seq.sfc":       "PROGRAM Seq\nSFC\n  INITIAL_STEP Idle:\n  END_STEP\nEND_SFC\nEND_PROGRAM\n",
	}); !strings.Contains(out, "SFC comes later") {
		t.Errorf("Logix no longer refuses SFC the way the guidance says:\n%s", out)
	}
}
