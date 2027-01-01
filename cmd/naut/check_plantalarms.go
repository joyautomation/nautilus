package main

import (
	"io/fs"
	"path"
	"path/filepath"
	"strings"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/lang/lint"
)

// assetTypeAllow is the file of asset type typ, whether a pragma in one
// of its comments switches rule off, and what is wrong with the
// pragmas there (as in a program: no reason still takes effect).
func assetTypeAllow(dir, manifestName, typ, rule string) (file, why string, allowed bool, notes []lint.Finding) {
	fsys := project.DirFS(dir)
	m, err := project.ReadManifest(fsys, manifestName)
	if err != nil {
		return filepath.Join(dir, manifestName), "", false, nil
	}
	rel := path.Join(path.Dir(path.Clean(m.PlantFile)), "asset-types", typ+".asset.yaml")
	raw, err := fs.ReadFile(fsys, rel)
	file = filepath.Join(dir, filepath.FromSlash(rel))
	if err != nil || !strings.Contains(string(raw), "@allow") {
		return file, "", false, nil
	}
	for _, a := range lint.TargetAllows(string(raw)) {
		for _, t := range a.IDs {
			if t.ID == rule {
				allowed = true
				if why == "" {
					why = a.Why
				}
			}
		}
	}
	return file, why, allowed, lint.ReasonFindings(string(raw))
}
