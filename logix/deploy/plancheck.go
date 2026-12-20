package deploy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/joyautomation/nautilus/logix/logixd"
)

// A download's plan, held against what is there right before the controller
// is changed. naut compares the project's file when the agent opens it, and
// the agent compares the rest (tools/logixd/PlanCheck.cs): the open project,
// its comm path, who answers there, the project it holds and whether it runs.
//
// A deploy changes the controller twice, the switch to Program mode and the
// download, so it sends what it expects with both. At the second the
// controller is stopped because naut stopped it, and that is what it expects.

// PlanMismatchError refuses a download because the project's file, the
// controller or its state is not what the plan was made on. Nothing was
// downloaded.
type PlanMismatchError struct {
	Why string
	// Differs names what differs, as the agent does: none when it did not say.
	Differs []string
	// Stopped says naut had put the controller in Program mode for this
	// download before it was refused. naut does not start it again by itself.
	Stopped bool
	// Controller, Serial and CommPath are the plan's, Mode what naut read
	// back after its stop.
	Controller, Serial, CommPath, Mode string
	// RunCommand and ModeCommand are Options'.
	RunCommand, ModeCommand string
}

// StillStopped is whether the controller is known to be as naut's stop left
// it: the agent found another file or a changed project, and no difference
// in the controller.
func (e *PlanMismatchError) StillStopped() bool { return e.Stopped && e.about() == logixd.FactFile }

// about is what a refusal after the stop is worded by: FactFile,
// FactRunState, or "" for another controller, the least said of it. A fact
// naut does not know, or none named, counts as that.
func (e *PlanMismatchError) about() string {
	about := ""
	for _, d := range e.Differs {
		switch {
		case d == logixd.FactRunState:
			about = d
		case d != logixd.FactFile && d != logixd.FactChanges:
			return ""
		case about == "":
			about = logixd.FactFile
		}
	}
	return about
}

func (e *PlanMismatchError) Error() string {
	if !e.Stopped {
		return "download refused, the controller not changed: " + e.Why + ". Plan it again"
	}
	who := e.Controller
	if e.Serial != "" {
		who += " (serial " + e.Serial + ")"
	}
	cmd := func(c, args string) string {
		if c == "" {
			c = "naut logix mode " + args + "<project directory>"
		}
		return "\n  " + c
	}
	said := "download refused: " + e.Why + ". Nothing was downloaded, but naut had already put "
	switch e.about() {
	case "":
		return said + "the controller that answered at " + e.CommPath + " then in Program mode for it, and what answers there now may be another one than the plan's, " +
			who + ". Look at both before you run anything: the one naut stopped may still be stopped, and naut does not start it again by itself"
	case logixd.FactRunState:
		return said + "the controller in Program mode for it (it read back " + e.Mode + "), and after that " + who +
			" answered that it runs. Read its mode before anything else:" + cmd(e.ModeCommand, "")
	}
	return said + "the controller in Program mode for it: " +
		who + " IS STOPPED, with its old program. naut does not start it again by itself. When the process is ready, put it back in Run:" + cmd(e.RunCommand, "--yes run ") +
		"\n(the project needs target.logix.writes: allowed for that; the keyswitch or Studio 5000 does it too)"
}

// mismatch is err as a PlanMismatchError when the agent refused the plan,
// nil for any other error.
func mismatch(err error, p *DownloadPlan) *PlanMismatchError {
	var le *logixd.Error
	if !logixd.IsPlanMismatch(err) || !errors.As(err, &le) {
		return nil
	}
	e := &PlanMismatchError{Why: le.Message, Differs: le.Differs}
	if p != nil {
		e.Controller, e.Serial, e.CommPath = p.Confirmation(), p.Serial, p.CommPath
	}
	return e
}

// openWritten opens the project at rel and refuses it unless its file is the
// one last written there: sha, "" when that is not known.
func openWritten(ctx context.Context, c *logixd.Client, rel, sha string) (*logixd.Session, error) {
	s, err := c.Open(ctx, rel)
	if err != nil {
		return nil, err
	}
	if sha != "" && s.SHA256 != "" && !strings.EqualFold(sha, s.SHA256) {
		_ = s.Close(context.Background())
		return nil, &PlanMismatchError{Why: fmt.Sprintf("the file %s in the agent's work directory is not the one written there for this download", rel)}
	}
	return s, nil
}

func hashOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// expect is the controller the plan was made on, in mode now ("" when it
// could not be read). The agent names what is missing as not checked.
func (p *DownloadPlan) expect(mode string) *logixd.Expect {
	e := &logixd.Expect{CommPath: p.CommPath}
	if !p.Empty {
		e.Controller = p.Controller
		if st := runState(mode); st != "unread" {
			e.State = st
		}
	}
	if p.who != nil {
		e.Serial, e.Vendor = &p.who.Serial, &p.who.Vendor
		// The agent and JSON read other bytes their own way: left out, it is
		// named as not checked, where a false difference would refuse.
		if !strings.ContainsFunc(p.who.ProductName, func(r rune) bool { return r > '~' }) {
			e.Product = p.who.ProductName
		}
	}
	return e
}

// sending is expect for the download itself: the project whose file has the
// hash sha, unchanged since it was opened.
func (p *DownloadPlan) sending(mode, sha string) *logixd.Expect {
	e, none := p.expect(mode), 0
	e.SHA256, e.Changes = sha, &none
	return e
}

// checksPlan is "" when the agent compares what it is sent, else why not.
func checksPlan(ctx context.Context, c *logixd.Client) string {
	h, err := c.Health(ctx)
	switch {
	case err != nil:
		return "its health could not be read: " + err.Error()
	case !h.ChecksPlan:
		return "it is older than this check; update it"
	}
	return ""
}

// checkedLine says what the agent compared right before the download. The
// answer decides it, never what was sent: an older agent reads past that.
// atStop is notChecked of the switch to Program mode before it.
func checkedLine(got *logixd.PlanChecked, atStop string) string {
	if got == nil {
		return "NOT CHECKED by this logixd right before the download: whether the file and the controller were still the plan's"
	}
	line := "logixd checked right before the download: " + strings.Join(got.Checked, ", ")
	if not := notChecked(got); not != "" {
		line += ". NOT CHECKED: " + not
	}
	if atStop != "" {
		line += ". NOT CHECKED before the controller was stopped: " + atStop
	}
	return line
}

// notChecked lists what the agent did not compare but for skip, and why: ""
// for nothing, and from an agent that does not say (the plan's line says
// that one checks nothing).
func notChecked(got *logixd.PlanChecked, skip ...string) string {
	var not []string
	if got != nil {
		for _, n := range got.NotChecked {
			if !slices.Contains(skip, n.What) {
				not = append(not, n.What+" ("+n.Why+")")
			}
		}
	}
	return strings.Join(not, ", ")
}

// Open opens the staged file for the download.
func (a *ACDPlan) Open(ctx context.Context) (*logixd.Session, error) {
	return openWritten(ctx, a.o.Client, a.Staged, a.SHA256)
}

// Send downloads the file open in s, the controller in mode now. checked says
// what the agent compared first. A PlanMismatchError changed nothing: the
// switch to Program mode is part of the same call.
func (a *ACDPlan) Send(ctx context.Context, s *logixd.Session, mode string) (checked string, evs []logixd.Event, err error) {
	got, evs, err := s.Download(ctx, a.o.ProgramMode, a.sending(mode, a.SHA256))
	if err != nil {
		if m := mismatch(err, a.DownloadPlan); m != nil {
			return "", evs, m
		}
		return "", evs, err
	}
	return checkedLine(got, ""), evs, nil
}
