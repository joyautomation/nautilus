package main

import (
	"bytes"
	"io"
	"io/fs"
	"path"
	"strings"

	"github.com/joyautomation/nautilus/internal/stproject"
	"github.com/joyautomation/nautilus/lang/ld"
)

// A rung kept as Logix text (@logix verbatim) is never run by nautilus: a
// runtime refuses a program or a library that holds one. `naut check` on
// a Logix project still analyses the project around it (its tags, the
// blocks a program composes, the runtime the manifest builds), so check,
// and only check, reads each ladder file as its analysis copy
// (ld.AnalysisSource: each kept rung a read and a write of its operands).
// Nothing here is ever written, run or deployed; `naut run`, `naut sim`,
// `naut deploy` and `naut test` read the files as written and refuse the
// rung (TestVerbatimRungRefusedOutsideCheck).

// verbatimOverlay is the analysis copy of every ladder file under root
// that keeps a rung as Logix text, by absolute path (the override
// stproject.PreludeParts and project.PeersFor take).
func verbatimOverlay(root string) map[string]string { return stproject.AnalysisOverlay(root, nil) }

// analysisFS is a project directory with each ladder file read as its
// analysis copy: the project `naut check` loads on a Logix target.
type analysisFS struct{ fs.FS }

func (a analysisFS) Open(name string) (fs.File, error) {
	f, err := a.FS.Open(name)
	if err != nil || !strings.EqualFold(path.Ext(name), ".ld") {
		return f, err
	}
	fi, err := f.Stat()
	if err != nil || fi.IsDir() {
		return f, nil
	}
	raw, err := io.ReadAll(f)
	f.Close()
	if err != nil {
		return nil, err
	}
	out, _ := ld.AnalysisSource(string(raw))
	return &memFile{Reader: bytes.NewReader([]byte(out)), name: path.Base(name), size: int64(len(out))}, nil
}
