package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/deploy"
	"github.com/joyautomation/nautilus/logix/facade"
)

// The presets serve compares with the controller's (logix/facade
// presetwatch.go): each timer's and counter's literal preset the project's
// source states, as `naut logix diff` and a deploy's plan read them
// (logixSettingsOf), with what logix-base.json says the controller held of
// it. Left out: an ST block's preset and one a MOVE writes (logic, not a
// setting), an Add-On Instruction's own and the timers inside a structure or
// an Add-On Instruction's instance (definition data), an FBD block's stored
// setting, and a preset no file states. A pull takes none of them.

// servePresets is facade.CodeWatch.Presets for the project in dir. The
// sources are read again only when a file of the project changed (an edit,
// a deploy that wrote logix-base.json, a pull).
func servePresets(dir string) func() ([]facade.Preset, error) {
	var sig string
	var last []facade.Preset
	read := false
	return func() ([]facade.Preset, error) {
		s, err := projectSignature(dir)
		if err != nil {
			return nil, err
		}
		if read && s == sig {
			return last, nil
		}
		ps, err := statedPresets(dir)
		if err != nil {
			return nil, err
		}
		sig, last, read = s, ps, true
		return ps, nil
	}
}

// statedPresets are the presets the sources of the project in dir state.
func statedPresets(dir string) ([]facade.Preset, error) {
	// No upload: what an upload adds to a render (the controller's Add-On
	// Instructions) changes no preset the source states.
	settings, unread := logixSettingsOf(dir, &l5x.File{})
	if len(unread) > 0 {
		return nil, errors.New(strings.Join(unread, "; "))
	}
	b, err := deploy.ReadBase(dir)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", deploy.BaseName, err)
	}
	var out []facade.Preset
	seen := map[string]bool{}
	for _, s := range settings {
		v := s.CodeValue
		if !deploy.Stated(v) || v.Member != "PRE" || v.Kind != "TIMER" && v.Kind != "COUNTER" {
			continue
		}
		name := deploy.SettingName(v)
		if seen[strings.ToLower(name)] {
			continue // two routines state it: the plan refuses that
		}
		seen[strings.ToLower(name)] = true
		out = append(out, facade.Preset{Name: name, Scope: v.Scope, Tag: v.Tag, Element: v.Element, Project: v.Value, Held: b.SettingHeld(name)})
	}
	return out, nil
}

// projectSignature is of the size and time of every file of the project in
// dir, but for hidden directories and node_modules.
func projectSignature(dir string) (string, error) {
	h := sha256.New()
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, os.ErrNotExist) && path != dir {
				return nil // gone meanwhile
			}
			return err
		}
		if d.IsDir() {
			if path != dir && (strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil // gone meanwhile
		}
		fmt.Fprintf(h, "%s\x00%d\x00%d\n", path, info.Size(), info.ModTime().UnixNano())
		return nil
	})
	return hex.EncodeToString(h.Sum(nil)), err
}
