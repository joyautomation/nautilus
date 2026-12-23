//go:build js && wasm

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The journal's file is the controller's (#2115): a project that asks for
// one runs here on the in-memory ring, and is told.
func TestThePlaygroundKeepsAFileJournalInMemory(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{
		"nautilus.yaml": `name: w
tasks:
  - program: main.st
    scan: 50ms
alarms:
  journal: { sink: file, path: alarms.jsonl }
  defs:
    - { id: high, tag: High, name: Level high, priority: high }
`,
		"main.st": "PROGRAM Main\nVAR_GLOBAL High : BOOL; END_VAR\nHigh := TRUE;\nEND_PROGRAM\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	notices, err := load(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if all := strings.Join(notices, "\n"); !strings.Contains(all, "journal is kept in memory only") {
		t.Errorf("notices %q do not say the journal's file is not written", all)
	}
}
