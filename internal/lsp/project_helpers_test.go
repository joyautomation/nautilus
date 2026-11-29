package lsp

import (
	"os"
	"path/filepath"
	"testing"
)

const logixManifest = `name: tp
tasks:
  - program: Main.ld
    scan: 10ms
tags:
  - { name: Go, role: input, init: false }
  - { name: Out, role: output, init: false }
`

// writeLogixProject lays out a project with the given manifest and files
// and returns its root.
func writeLogixProject(t *testing.T, manifest string, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	files["nautilus.yaml"] = manifest
	for name, src := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}
