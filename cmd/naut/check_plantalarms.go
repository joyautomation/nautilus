package main

import (
	"io/fs"
	"path"
	"path/filepath"
	"strings"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/lang/lint"
)

// noAlarmsRule is the warning for asset-type alarms nothing raises.
const noAlarmsRule = "plant/no-alarms"

// assetTypeAlarmAllow is the file of asset type typ, whether a pragma in one
// of its comments switches plant/no-alarms off, and what is wrong with the
// pragmas there (as in a program: no reason still takes effect).
func assetTypeAlarmAllow(dir, manifestName, typ string) (file string, allowed bool, notes []lint.Finding) {
	fsys := project.DirFS(dir)
	m, err := project.ReadManifest(fsys, manifestName)
	if err != nil {
		return filepath.Join(dir, manifestName), false, nil
	}
	rel := path.Join(path.Dir(path.Clean(m.PlantFile)), "asset-types", typ+".asset.yaml")
	raw, err := fs.ReadFile(fsys, rel)
	file = filepath.Join(dir, filepath.FromSlash(rel))
	if err != nil || !strings.Contains(string(raw), "@allow") {
		return file, false, nil
	}
	for _, a := range lint.TargetAllows(string(raw)) {
		for _, t := range a.IDs {
			if t.ID == noAlarmsRule {
				allowed = true
			}
		}
	}
	return file, allowed, lint.ReasonFindings(string(raw))
}
