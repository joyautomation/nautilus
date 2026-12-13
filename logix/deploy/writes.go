package deploy

import (
	"fmt"

	"github.com/joyautomation/nautilus/logix/logixd"
)

// Writes is Options.Writes: what target.logix.writes says about changing
// the program the controller runs, online.
type Writes int

const (
	// WritesUnset is the zero value: a caller that does not say. An
	// online edit refuses it, nothing sent (WritesUnsetError): the gate
	// fails closed, so a new caller that forgets Writes never edits.
	WritesUnset Writes = iota
	// WritesRefused: target.logix.writes is refused or absent.
	WritesRefused
	// WritesAllowed: target.logix.writes is allowed.
	WritesAllowed
)

// writesGate refuses an online edit Options.Writes does not allow.
func (o Options) writesGate() error {
	switch o.Writes {
	case WritesAllowed:
		return nil
	case WritesUnset:
		return &WritesUnsetError{}
	}
	// WritesRefused, and any value this switch does not know.
	return &WritesRefusedError{Controller: o.Target.Controller, CommPath: o.Target.CommPath}
}

// WritesUnsetError refuses an online edit whose caller did not say what
// target.logix.writes allows (Options.Writes left at its zero value): a
// caller's bug, never a person's. Nothing was sent.
type WritesUnsetError struct{}

func (e *WritesUnsetError) Error() string {
	return "refusing an online edit whose caller does not say whether target.logix.writes allows it (deploy.Options.Writes is unset); nothing sent"
}

// WritesRefusedError refuses a change to the program or the mode of a
// running controller whose target.logix.writes is not allowed: an online
// edit (Editor: from the editor, naut logix serve) or, with Mode, a mode
// change to Mode. Nothing was sent. Agent and WantAgent say the setting
// does allow it but the change would go through another logixd (Agent)
// than the manifest's target.logix.agent (WantAgent); AskedCommPath that
// it would go to another controller (--comm-path) than the manifest's.
// URLs are printed bare (logixd.BareURL).
type WritesRefusedError struct {
	Controller, CommPath string
	Editor               bool
	Mode                 string
	Agent, WantAgent     string
	AskedCommPath        string
}

func (e *WritesRefusedError) Error() string {
	ctl := e.Controller
	if ctl == "" {
		ctl = "the controller"
	}
	what := "an online edit"
	switch {
	case e.Mode != "":
		what = "a mode change to " + e.Mode
	case e.Editor:
		what = "an online edit from the editor"
	}
	switch {
	case e.WantAgent != "":
		return fmt.Sprintf("refusing %s of %s through the logixd at %s: target.logix.agent is %s, and target.logix.writes covers the controller behind that logixd only "+
			"(--agent, naut logix serve's --agent or $NAUTILUS_LOGIXD_URL name another); nothing sent", what, ctl, logixd.BareURL(e.Agent), logixd.BareURL(e.WantAgent))
	case e.AskedCommPath != "":
		return fmt.Sprintf("refusing %s at --comm-path %s: target.logix.comm-path is %q, and target.logix.writes covers that controller only; nothing sent", what, e.AskedCommPath, e.CommPath)
	case e.Mode != "":
		return fmt.Sprintf("refusing to put %s at %s in %s: target.logix.writes is not allowed (the default is refused); nothing sent. "+
			"Set target.logix.writes: allowed in the project's nautilus.yaml", ctl, e.CommPath, e.Mode)
	}
	return fmt.Sprintf("refusing %s of %s at %s: target.logix.writes is not allowed (the default is refused); nothing sent. "+
		"To let nautilus change the program this controller runs, set target.logix.writes: allowed in the project's nautilus.yaml", what, ctl, e.CommPath)
}
