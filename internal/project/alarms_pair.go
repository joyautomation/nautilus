package project

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/joyautomation/nautilus/alarm"
	"github.com/joyautomation/nautilus/alarm/escalate"
)

// PairAlarm is an alarm a pair member raises about the pair itself, when
// the scan's alarm engine can page nobody. It is evaluated apart: on an
// engine holding only it, on a timer of its own, the same on either member
// whatever its role. There are two:
//
//   - The no-leader alarm (#1436): a pair with no leader scans nothing, so
//     the scan's engine evaluates nothing. Its condition comes from the
//     elector (quorum/node LeaderlessAlarm), which decides which member
//     raises it so that it pages once.
//   - The lead-moving alarm (#2103): scans so long that the lead moves on
//     about every one, so the lease is gone when a scan ends and its
//     alarms are evaluated. Each member judges its own scans and lease,
//     and pages for itself.
//
// Neither claims anything about the plant, which is why it may page
// without the lead: it is judged from this process's own record, never
// from field values.
type PairAlarm struct {
	Def alarm.Def
	// Active says whether this member raises it now; Episode names the
	// spell, so a page queued in one never leaves in the
	// next and each spell's escalation starts afresh. Both lock-free:
	// Active is the dispatcher's gate too, asked before every send.
	Active  func() bool
	Episode func() uint64
	// Shown says whether this member lists it (Alarms.Shown); nil: while
	// Active. Wider than Active for an alarm the peer pages. Lock-free.
	Shown func() bool
}

// PairAlarmEvery is how often a pair member evaluates each PairAlarm, to
// page it and to show it.
var PairAlarmEvery = time.Second

// PairAlarms is one PairAlarm's engine, its dispatcher
// (nil without alarms.escalation) and the timer that evaluates them.
type PairAlarms struct {
	Engine     *alarm.Engine
	Escalation *escalate.Dispatcher
	// failed: per channel kind that reaches people (not log), whether
	// the last attempt to send one of its pages failed.
	failed map[string]*atomic.Bool
	stop   chan struct{}
	done   sync.WaitGroup
}

// Failing reports whether its pages are failing: the last attempt on any
// channel kind that reaches people failed. Kept per kind, so a log send
// beside a refused SMS does not hide it. Not the dispatcher's AnyFailing
// alone, which counts failures in a row within one episode and forgets
// them at the next: this alarm pages about once a spell, so a member
// whose every page fails would never read as failing, and its hello would
// keep its peer from paging (#1436). False with no page tried yet, and
// without a dispatcher.
func (a *PairAlarms) Failing() bool {
	if a == nil || a.Escalation == nil {
		return false
	}
	for _, f := range a.failed {
		if f.Load() {
			return true
		}
	}
	return a.Escalation.AnyFailing()
}

// pairChannel is a channel whose every attempt's outcome sets its kind's
// failed flag.
type pairChannel struct {
	ch     escalate.Channel
	failed *atomic.Bool
}

func (c pairChannel) Send(ctx context.Context, m escalate.Message) error {
	err := c.ch.Send(ctx, m)
	c.failed.Store(err != nil)
	return err
}

// pairAlarms builds pa's engine over the same durable journal
// sink (nil: the ring alone), the manifest's notifiers and, with esc, the
// same channels, and starts its timer. Its pages carry no ack link or
// reply code: the acknowledgements belong to the leader's engine, and the
// alarm ends itself with its condition.
func (p *Project) pairAlarms(pa *PairAlarm, sink alarm.Journal, notify []alarm.Notifier, esc *escalate.Config, chans map[string]escalate.Channel, log *slog.Logger) (*PairAlarms, error) {
	if pa.Active == nil || pa.Episode == nil {
		return nil, fmt.Errorf("alarms: the pair's own alarm %s needs its condition and its episode", pa.Def.ID)
	}
	def := pa.Def
	def.AckRequired = false
	journal := alarm.Journal(alarm.NewRing(p.Alarms.Journal.Keep))
	if sink != nil {
		journal = alarm.NewMulti(journal, sink)
	}
	active := pa.Active
	eng, err := alarm.New(alarm.Options{
		Defs: []alarm.Def{def},
		Read: func(path string) (any, bool) {
			if path == def.Tag {
				return active(), true
			}
			return nil, false
		},
		// The wall clock: the runtime's does not move on a standby.
		Now:     time.Now,
		Journal: journal,
		Keep:    p.Alarms.Journal.Keep,
		Notify:  notify,
		Log:     log,
	})
	if err != nil {
		return nil, err
	}
	out := &PairAlarms{Engine: eng, stop: make(chan struct{}), failed: map[string]*atomic.Bool{}}
	if esc != nil {
		wrapped := make(map[string]escalate.Channel, len(chans))
		for k, ch := range chans {
			if k == "log" {
				wrapped[k] = ch // reaches nobody: its success proves nothing
				continue
			}
			out.failed[k] = &atomic.Bool{}
			wrapped[k] = pairChannel{ch: ch, failed: out.failed[k]}
		}
		o := escalate.Options{Config: esc, Engine: eng, Log: log, Channels: wrapped, Gate: pa.Active, Term: pa.Episode}
		d, err := escalate.New(o)
		if err != nil {
			eng.Close()
			return nil, err
		}
		out.Escalation = d
	}
	out.done.Add(1)
	go out.run()
	return out, nil
}

func (a *PairAlarms) run() {
	defer a.done.Done()
	t := time.NewTicker(PairAlarmEvery)
	defer t.Stop()
	for {
		a.Engine.Evaluate()
		if a.Escalation != nil {
			a.Escalation.Tick(time.Now())
		}
		select {
		case <-a.stop:
			return
		case <-t.C:
		}
	}
}

func (a *PairAlarms) close() error {
	close(a.stop)
	a.done.Wait()
	if a.Escalation != nil {
		a.Escalation.Close()
	}
	return a.Engine.Close()
}

// pairShown is the engine a pair member's alarm list shows its own alarms
// from: every PairAlarm, evaluated on a timer as their paging engines are.
// It only shows: no notifier, no escalation, and no journal sink (the
// paging engines write the rows), so it can change neither who is paged
// nor how often. Nothing on it can be acknowledged or shelved.
type pairShown struct {
	engine *alarm.Engine
	stop   chan struct{}
	done   sync.WaitGroup
}

func newPairShown(log *slog.Logger, pas ...*PairAlarm) (*pairShown, error) {
	var defs []alarm.Def
	shown := map[string]func() bool{}
	for _, pa := range pas {
		if pa == nil {
			continue
		}
		def := pa.Def
		def.AckRequired, def.Shelvable = false, false
		defs = append(defs, def)
		if shown[def.Tag] = pa.Shown; pa.Shown == nil {
			shown[def.Tag] = pa.Active
		}
	}
	if len(defs) == 0 {
		return nil, nil
	}
	eng, err := alarm.New(alarm.Options{
		Defs: defs,
		Read: func(path string) (any, bool) {
			if f, ok := shown[path]; ok {
				return f(), true
			}
			return nil, false
		},
		Now:  time.Now, // as the paging engines'
		Keep: 64,       // a ring nobody reads
		Log:  log,
	})
	if err != nil {
		return nil, err
	}
	s := &pairShown{engine: eng, stop: make(chan struct{})}
	s.done.Add(1)
	go s.run()
	return s, nil
}

func (s *pairShown) run() {
	defer s.done.Done()
	t := time.NewTicker(PairAlarmEvery)
	defer t.Stop()
	for {
		s.engine.Evaluate()
		select {
		case <-s.stop:
			return
		case <-t.C:
		}
	}
}

func (s *pairShown) close() error {
	close(s.stop)
	s.done.Wait()
	return s.engine.Close()
}
