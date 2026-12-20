package main

import (
	"errors"
	"fmt"
	"maps"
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
	// The record is the controller's own fact: stamped with the upload's, so
	// that another controller does not believe it (deploy.Report.PresetController).
	// A record that names no controller keeps its name off while an entry in
	// it is believed (a kept tune): that entry was never read from this
	// controller, and the name would vouch for it.
	stamped := rep.PresetController != "" && (b.Controller != rep.PresetController || b.Processor != rep.PresetProcessor) &&
		!(b.Controller == "" && len(rep.KeptPresets) > 0)
	if stamped {
		b.Controller, b.Processor = rep.PresetController, rep.PresetProcessor
	}
	if !b.HoldPresets(rep.HeldPresets) && !stamped {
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
	return clearedLine(dir, inDoubt), ""
}

// clearedLine is the one line said when the preset record stays cleared:
// why, and what the next online edit will do.
func clearedLine(dir, why string) string {
	return fmt.Sprintf("the preset record in %s was cleared: %s, so an online edit refuses any preset the controller and the project differ on until a verified download or online edit records them again; commit it", filepath.Join(dir, deploy.BaseName), why)
}

const inDoubt = "the transfer is in doubt"

// presetGuard keeps a transfer's crash window shut: the record of the
// presets is cleared on disk right before anything is sent, and written
// again only after the verify (holdPresets). Every way of dying between
// leaves no record, which refuses any preset the two sides differ on. What
// judges by the record (the plan, the token, the edit's own preset check)
// has read it before the hook runs.
type presetGuard struct {
	dir     string
	cleared bool
	was     map[string]string
}

// before wraps a BeforeDownload or BeforeEdit hook (nil: none). The
// inner hook runs first, so one that refuses leaves the record alone; then
// the record is cleared, and one that cannot be cleared refuses the
// transfer, nothing sent (RecordError).
func (g *presetGuard) before(inner func(*deploy.Report) (string, error)) func(*deploy.Report) (string, error) {
	return func(rep *deploy.Report) (string, error) {
		note := ""
		if inner != nil {
			n, err := inner(rep)
			if err != nil {
				return "", err
			}
			note = n
		}
		if err := g.clear(); err != nil {
			return "", err
		}
		return note, nil
	}
}

// clear takes the presets out of the base on disk, once, keeping what they
// were. A base that cannot be read is no record already.
func (g *presetGuard) clear() error {
	if g.cleared {
		return nil
	}
	b, err := deploy.ReadBase(g.dir)
	if err != nil || b == nil || len(b.Settings) == 0 {
		return nil
	}
	was := maps.Clone(b.Settings)
	b.HoldPresets(map[string]string{})
	if err := b.Write(g.dir); err != nil {
		return &deploy.PresetRecordError{Err: fmt.Errorf("%s could not be cleared of the presets it records before the transfer (%v)", deploy.BaseName, err)}
	}
	g.cleared, g.was = true, was
	return nil
}

// settle is holdPresets for the transfer's end, except for a record the
// guard cleared. That goes back as it was ONLY when it is certain the
// controller still holds what it held: the start state refused it, a
// keyswitch kept it in Run (its message says nothing was downloaded), or
// the controller was read back unchanged (UnchangedError). Every other
// ending leaves it cleared and says so in one line.
func (g *presetGuard) settle(rep *deploy.Report, err error) (line, warning string) {
	if !g.cleared {
		return holdPresets(g.dir, rep, err)
	}
	if err == nil {
		line, warning = holdPresets(g.dir, rep, err)
		if line == "" && warning == "" && (rep == nil || !rep.Verified || rep.HeldPresets == nil) {
			return clearedLine(g.dir, "the transfer did not end verified"), ""
		}
		return line, warning
	}
	// In doubt first: an error that is also certain stays cleared.
	if errors.As(err, new(*deploy.OutcomeUnknownError)) {
		return clearedLine(g.dir, inDoubt), ""
	}
	if errors.As(err, new(*deploy.StartStateError)) || errors.As(err, new(*deploy.KeyswitchError)) || errors.As(err, new(*deploy.PlanMismatchError)) || errors.As(err, new(*deploy.UnchangedError)) {
		b, rerr := deploy.ReadBase(g.dir)
		if rerr == nil && b != nil && b.HoldPresets(g.was) {
			if werr := b.Write(g.dir); werr != nil {
				return "", fmt.Sprintf("%s could not be given back the presets it recorded (nothing was sent): %v. An online edit refuses any preset the controller and the project differ on until a verified download or online edit records them again", deploy.BaseName, werr)
			}
		}
		return "", ""
	}
	return clearedLine(g.dir, "the transfer ended in an error that does not say the controller is unchanged"), ""
}
