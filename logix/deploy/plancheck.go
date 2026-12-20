package deploy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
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
	// Stopped says naut had put the controller in Program mode for this
	// download before it was refused. naut does not start it again by itself.
	Stopped bool
	// Controller and Serial are the plan's: the controller that is stopped.
	Controller, Serial string
	// RunCommand is Options.RunCommand.
	RunCommand string
}

func (e *PlanMismatchError) Error() string {
	if !e.Stopped {
		return "download refused, the controller not changed: " + e.Why + ". Plan it again"
	}
	who := e.Controller
	if e.Serial != "" {
		who += " (serial " + e.Serial + ")"
	}
	run := e.RunCommand
	if run == "" {
		run = "naut logix mode --yes run <project directory>"
	}
	return "download refused: " + e.Why + ". Nothing was downloaded, but naut had already put the controller in Program mode for it: " +
		who + " IS STOPPED, with its old program. naut does not start it again by itself. When the process is ready, put it back in Run:\n  " + run +
		"\n(the project needs target.logix.writes: allowed for that; the keyswitch or Studio 5000 does it too)"
}

// mismatch is err as a PlanMismatchError when the agent refused the plan,
// nil for any other error.
func mismatch(err error, p *DownloadPlan, stopped bool, run string) *PlanMismatchError {
	var le *logixd.Error
	if !logixd.IsPlanMismatch(err) || !errors.As(err, &le) {
		return nil
	}
	e := &PlanMismatchError{Why: le.Message, Stopped: stopped, RunCommand: run}
	if p != nil {
		e.Controller, e.Serial = p.Confirmation(), p.Serial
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
func checkedLine(got *logixd.PlanChecked) string {
	if got == nil {
		return "NOT CHECKED by this logixd right before the download: whether the file and the controller were still the plan's"
	}
	line := "logixd checked right before the download: " + strings.Join(got.Checked, ", ")
	if len(got.NotChecked) == 0 {
		return line
	}
	var not []string
	for _, n := range got.NotChecked {
		not = append(not, n.What+" ("+n.Why+")")
	}
	return line + ". NOT CHECKED: " + strings.Join(not, ", ")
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
		if m := mismatch(err, a.DownloadPlan, false, ""); m != nil {
			return "", evs, m
		}
		return "", evs, err
	}
	return checkedLine(got), evs, nil
}
