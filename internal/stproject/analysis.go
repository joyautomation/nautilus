package stproject

import (
	"github.com/joyautomation/nautilus/internal/walkroot"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/joyautomation/nautilus/lang/ld"
)

// AnalysisOverlay is override (absolute path → text, nil for none) with
// every ladder file of the project under root that keeps a rung as Logix
// text (@logix verbatim) read as its analysis copy (ld.AnalysisSource:
// each kept rung a read and a write of its operands, on its own line):
// the override PreludeParts and project.PeersFor take to compose a Logix
// project around such rungs. It is for analysis only (`naut check` and
// the editor on a Logix target), never a program anything runs, writes or
// deploys; those read the files as written and refuse the rung. A text
// in override wins over the file on disk.
func AnalysisOverlay(root string, override map[string]string) map[string]string {
	out := make(map[string]string, len(override))
	for p, text := range override {
		if strings.EqualFold(filepath.Ext(p), ".ld") {
			text, _ = ld.AnalysisSource(text)
		}
		out[p] = text
	}
	_ = walkroot.Dir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if p != root && (strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if _, held := out[p]; held || !strings.EqualFold(filepath.Ext(p), ".ld") {
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		if a, changed := ld.AnalysisSource(string(raw)); changed {
			out[p] = a
		}
		return nil
	})
	return out
}
