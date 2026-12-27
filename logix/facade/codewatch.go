package facade

import (
	"context"
	"errors"
	"time"

	"github.com/joyautomation/nautilus/eip/cip"
	"github.com/joyautomation/nautilus/eip/logix"
	"github.com/joyautomation/nautilus/logix/deploy"
)

// The watch of the controller's code: serve reads the controller's change
// counters (eip/logix ChangeSignature) every few seconds, on a connection
// of its own. When they move for something this project did not deploy (an
// edit or a download from Studio 5000), the tags are read again
// (rebrowse.go) and the driver's status carries a CodeChange, which the
// editor turns into the offer to pull. Nothing is pulled here, and nothing
// is written: it only reads.
//
// The counters do not move for a tag value (a timer's preset is one) or a
// change of mode. An online edit made step by step in Studio moves them at
// Accept, at Test and at Assemble.

// CodeWatch is Options.CodeWatch.
type CodeWatch struct {
	// Sent, when set, lists the deploys of this project made by other
	// processes (naut logix deploy in a terminal).
	Sent func() []SentDeploy
	// Presets, when set, are the presets the project's source states,
	// compared with the controller's (presetwatch.go). An error leaves the
	// last comparison standing.
	Presets func() ([]Preset, error)
}

// SentDeploy is a deploy of this project by another process, noted right
// before it was sent.
type SentDeploy struct {
	ID       string
	Download bool // or an online edit
	At       time.Time
	Ended    time.Time // zero while it runs
	Verified bool      // it ended well
}

// CodeChange says the controller's code was changed by something else than
// a deploy of this project.
type CodeChange struct {
	// ID is the change counters' new value: the same change has the same
	// ID however often it is told. A serve that starts takes what the
	// controller holds then for known, so it tells of no change before it.
	ID   string `json:"id"`
	AtMs int64  `json:"atMs"`
	// Controller is the project's name for the controller, "" without one.
	Controller string `json:"controller,omitempty"`
}

type codeState struct {
	Watch  string // watching, why not, or "" when serve was not asked to
	Change *CodeChange
}

const (
	// codeEvery is how often the counters are read; a move counts once two
	// reads in a row agree. A controller that ends a download shows a
	// value of its own for up to a second.
	codeEvery = 5 * time.Second
	watching  = "watching"
)

func (f *Facade) codeState() codeState {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.code
}

// setWatch notes how the watch is doing.
func (f *Facade) setWatch(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.code.Watch = s
}

func (f *Facade) setCodeChange(c *CodeChange) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.code.Change = c
}

// ownSteps are the plane's verified deploys whose move of the counters the
// watch has not seen yet: a download, and the online edits after it.
type ownSteps struct {
	download bool
	edits    int
}

func (o *ownSteps) add(m deploy.Mode) {
	switch m {
	case deploy.Download:
		*o = ownSteps{download: true}
	case deploy.Online:
		o.edits++
	}
}

// takeOwn is the deploys to account for a change, which it then forgets. ok
// is false when one began since there were deploys of them: what was read of
// the controller is then older than it.
func (p *programPlane) takeOwn(deploys int) (o ownSteps, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.changes != deploys {
		return ownSteps{}, false
	}
	o, p.own = p.own, ownSteps{}
	return o, true
}

// unsettled reports the value a controller shows for a moment as a download
// ends: an edit counter of all ones.
func unsettled(sig string) bool { return len(sig) >= 16 && sig[12:16] == "ffff" }

// watchCode reads the change counters until ctx ends.
func (f *Facade) watchCode(ctx context.Context) {
	w := &codeWatcher{f: f, began: time.Now(), used: map[string]bool{}, doubt: map[string]bool{}}
	var c *logix.Controller
	hangUp := func() {
		if c != nil {
			_ = c.Close()
			c = nil
		}
	}
	defer hangUp()
	wait, told := f.codeEvery, false
	var asked time.Time
	for {
		deploys, ok := f.noDeploy(ctx)
		if !ok {
			return
		}
		// A deploy that took a while: the controller has closed a
		// connection left idle so long.
		if time.Since(asked) > 3*f.codeEvery {
			hangUp()
		}
		sig, err := func() (string, error) {
			if c == nil {
				var err error
				if c, err = dial(ctx, f.opts); err != nil {
					c = nil
					return "", err
				}
			}
			asked = time.Now()
			return c.ChangeSignature(ctx)
		}()
		var refused *logix.CIPError
		switch {
		case ctx.Err() != nil:
			return
		case f.deployBegan(deploys):
			w.moved = "" // what was read may be half of it
			wait = f.codeEvery
		case err == nil:
			f.setWatch(watching)
			told = false
			if unsettled(sig) {
				w.moved = ""
			} else {
				w.read(sig, deploys)
			}
			wait = f.codeEvery
		case errors.As(err, &refused) && refused.Status == cip.StatusDeviceStateConflict:
			w.moved = "" // a download is under way
			wait = f.codeEvery
		case refused != nil, errors.Is(err, logix.ErrNoCounters):
			hangUp()
			f.setWatch("not watching for code changes: " + err.Error())
			if !told {
				f.log.Info("logix serve: not watching for code changes made elsewhere", "error", err)
				told = true
			}
			wait = f.slow
		default:
			// The link: the last value stands, and is compared with once
			// the controller answers again.
			hangUp()
			f.setWatch("not watching for code changes now: " + err.Error())
			w.moved = ""
			wait = min(max(2*wait, f.codeEvery), 6*f.codeEvery)
		}
		if !sleep(ctx, wait) {
			return
		}
	}
}

// codeWatcher judges the counters as they are read.
type codeWatcher struct {
	f     *Facade
	began time.Time
	known string // the last value accounted for, or reported
	moved string // another value, seen once
	since time.Time
	// used are the terminal's deploys that have accounted for a change;
	// doubt are those of them whose end is not known yet.
	used  map[string]bool
	doubt map[string]bool
}

// read takes one value. No deploy ran through serve while it was read, and
// deploys had by then.
func (w *codeWatcher) read(sig string, deploys int) {
	w.resolve()
	if sig == w.known {
		w.moved = ""
		w.own(deploys) // a deploy that moved nothing accounts for nothing later
		return
	}
	if sig != w.moved {
		if w.moved == "" {
			w.since = time.Now()
		}
		w.moved = sig
		return
	}
	own, ok := w.own(deploys)
	if !ok {
		w.moved = ""
		return
	}
	before := w.known
	w.known, w.moved = sig, ""
	if before == "" {
		return // the first value: what serve started on
	}
	if deploy.OwnStep(before, sig, own.download, own.edits) {
		if own.download {
			w.f.setCodeChange(nil) // it replaced what was changed
		}
		return // the deploy has asked for the tags itself
	}
	// What the controller refused while it was being changed (a download
	// refuses every tag until it is done) is asked for again, as after a
	// deploy through serve (#1629): else a member written off then reads
	// Bad zero until serve restarts.
	w.f.current().drv.RetryRefused()
	w.f.Refresh()
	if d := w.sent(before, sig); d != nil {
		w.used[d.ID], w.doubt[d.ID] = true, true
		if d.Download {
			w.f.setCodeChange(nil)
		}
		w.resolve()
		return
	}
	w.report()
}

func (w *codeWatcher) own(deploys int) (ownSteps, bool) {
	if w.f.prog == nil {
		return ownSteps{}, true
	}
	return w.f.prog.takeOwn(deploys)
}

func (w *codeWatcher) report() {
	w.f.log.Info("logix serve: the controller's logic was changed outside this project; naut logix pull brings it in")
	c := &CodeChange{ID: w.known, AtMs: time.Now().UnixMilli()}
	if p := w.f.opts.Program; p != nil {
		c.Controller = p.Controller
	}
	w.f.setCodeChange(c)
}

func (w *codeWatcher) list() []SentDeploy {
	if s := w.f.opts.CodeWatch.Sent; s != nil {
		return s()
	}
	return nil
}

// sent is the terminal's deploy that moved the counters from before to sig,
// nil for none. Each accounts for one change.
func (w *codeWatcher) sent(before, sig string) *SentDeploy {
	for _, d := range w.list() {
		edits := 1
		if d.Download {
			edits = 0
		}
		late := d.Ended.IsZero() && time.Since(d.At) > w.f.sentLimit ||
			!d.Ended.IsZero() && (!d.Verified || w.since.After(d.Ended.Add(3*w.f.codeEvery)))
		if !w.used[d.ID] && !d.At.Before(w.began) && !late && deploy.OwnStep(before, sig, d.Download, edits) {
			return &d
		}
	}
	return nil
}

// resolve reports the changes that terminal's deploys accounted for when such
// a deploy then ended without having verified it, or never said it ended.
func (w *codeWatcher) resolve() {
	if len(w.doubt) == 0 {
		return
	}
	marks := map[string]SentDeploy{}
	for _, d := range w.list() {
		marks[d.ID] = d
	}
	report := false
	for id := range w.doubt {
		d, ok := marks[id]
		if ok && d.Ended.IsZero() && time.Since(d.At) <= w.f.sentLimit {
			continue // it may still run
		}
		delete(w.doubt, id)
		if !ok || !d.Verified { // no mark: it is gone
			report = true
		}
	}
	if report {
		w.report()
	}
}
