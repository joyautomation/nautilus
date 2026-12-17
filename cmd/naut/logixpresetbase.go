package main

import (
	"fmt"
	"path/filepath"

	"github.com/joyautomation/nautilus/logix/deploy"
)

// A one-routine project's base for its presets (ruling-1696).
//
// A project that does not record its Logix programs keeps in
// logix-base.json the value of each timer's and counter's preset that a
// verified download or online edit left on the controller at the
// project's value. An online edit judges a preset the two sides differ on
// by it: tuned on the controller (an HMI), kept; changed in the source, a
// download; both, refused (deploy.Options.PresetBase).

// presetBaseOf reads the base of the one-routine project in dir.
func presetBaseOf(dir string) func() (*deploy.Base, error) {
	return func() (*deploy.Base, error) { return deploy.ReadBase(dir) }
}

// holdPresets makes the presets in the base of the one-routine project in
// dir what a verified transfer says they are (rep.HeldPresets), as a
// whole. Nothing is written unless err is nil and the transfer verified,
// and a base that cannot be read is never written over. It returns the line to
// print, "" for none, and a warning, "" for none: a base it could not
// write does not undo the transfer.
func holdPresets(dir string, rep *deploy.Report, err error) (line, warning string) {
	if err != nil || rep == nil || !rep.Verified || rep.HeldPresets == nil {
		return "", ""
	}
	b, rerr := deploy.ReadBase(dir)
	if rerr != nil {
		return "", fmt.Sprintf("%s is not updated with the presets the controller holds: %v", deploy.BaseName, rerr)
	}
	if b == nil {
		if len(rep.HeldPresets) == 0 {
			return "", ""
		}
		b = deploy.NewBase()
	}
	if !b.HoldPresets(rep.HeldPresets) {
		return "", ""
	}
	if werr := b.Write(dir); werr != nil {
		return "", fmt.Sprintf("%s is not updated with the presets the controller holds: %v", deploy.BaseName, werr)
	}
	return fmt.Sprintf("wrote %s: the presets the controller holds at the project's value; commit it", filepath.Join(dir, deploy.BaseName)), ""
}
