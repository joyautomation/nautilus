package main

import (
	"errors"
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
// dir what a transfer's end says they are. A verified transfer records
// rep.HeldPresets, as a whole. A transfer in doubt (OutcomeUnknownError)
// clears them: the controller may now run logic, a MOVE, that set a
// preset, and an entry left from before would later keep that value as
// "tuned on the controller"; no entry refuses any difference, as before.
// Nothing else is written, and a base that cannot be read is never written
// over. It returns the line to print, "" for none, and a warning, "" for
// none: a base it could not write does not undo the transfer.
func holdPresets(dir string, rep *deploy.Report, err error) (line, warning string) {
	if ou := (*deploy.OutcomeUnknownError)(nil); errors.As(err, &ou) {
		return dropPresets(dir)
	}
	// Defence: HeldPresets is set only at a verify, which ends without an
	// error.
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

// dropPresets clears the presets the base of the one-routine project in
// dir records, after a transfer in doubt.
func dropPresets(dir string) (line, warning string) {
	b, rerr := deploy.ReadBase(dir)
	if rerr != nil {
		// Unreadable is no base: any difference is refused already.
		return "", ""
	}
	if b == nil || !b.HoldPresets(map[string]string{}) {
		return "", ""
	}
	if werr := b.Write(dir); werr != nil {
		return "", fmt.Sprintf("%s still records presets the controller may no longer hold (the transfer is in doubt): %v. Until a verified download or online edit, an online edit may keep one of them as tuned on the controller", deploy.BaseName, werr)
	}
	return fmt.Sprintf("cleared the presets in %s: the transfer is in doubt, so an online edit refuses any preset the controller and the project differ on until a verified download or online edit records them again; commit it", filepath.Join(dir, deploy.BaseName)), ""
}
