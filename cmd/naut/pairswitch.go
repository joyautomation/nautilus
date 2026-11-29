package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/joyautomation/nautilus/leader"
	"github.com/joyautomation/nautilus/quorum"
	"github.com/joyautomation/nautilus/quorum/node"
)

// A planned switchover (#710 d1c, redundancy design §4.7, `naut redundancy
// switchover`): the leader hands its lead to a current standby, which goes
// on hot from the leader's last scans with no seam, faster than a
// failover. In order:
//
//  1. Refuse, saying why, unless this controller leads, its standby is
//     current (it acknowledged the newest images: the PEER_READY() rule),
//     no force is held, no takeover hold holds, and the standby says it
//     may take over now (judgeSwitch: it may lead, is not in its hand-back
//     guard, has applied this leadership's images, and its I/O is
//     healthy).
//  2. Stop (runtime.BeginSwitch): each task finishes its scan and its
//     output push, then scans no more; writes from outside are refused.
//  3. The final image of those scans goes to the standby, and the leader
//     waits for its acknowledgement of exactly that image, at most a
//     quarter lease.
//  4. Resign (leader.Quorum.Resign): the gate shuts, every output path is
//     drained, and RESIGN goes to the voters; the standby campaigns at once
//     when its own voter takes it.
//
// Until step 4 nothing is lost: a refusal or a timeout ends the switching
// state and this controller leads on in the same leadership. Step 4 is
// the point of no return: Resign shuts the gate before anything else, so
// once it is called this controller has stopped leading, whatever comes
// back. A drain that does not finish sends no RESIGN, and the lease runs
// out as in a failover.

// switchAskPath is the leader's question to its standby, beside the
// stream's path: may it take over now?
func switchAskPath(cluster string) string { return streamPath(cluster) + "/switch-ask" }

// switchAsk is the question's body: the leadership asking.
type switchAsk struct {
	Epoch uint64 `json:"epoch"`
	// By labels the switchover for the standby's operators: "failback"
	// when failback runs it, "operator" otherwise (#798 follow-up). A
	// LABEL ONLY: judgeSwitch never reads it, and nothing it decides
	// (accept or refuse, hold, timing) depends on it. Missing (a leader
	// before this field) or unknown reads as a plain switchover.
	By string `json:"by,omitempty"`
}

// Switch-ask labels (switchAsk.By).
const (
	switchByFailback = "failback"
	switchByOperator = "operator"
)

// switchAnswer is the standby's answer: good, or why not.
type switchAnswer struct {
	Good bool   `json:"good"`
	Why  string `json:"why,omitempty"`
	// Drivers is the standby's field drivers, for the leader's I/O
	// comparison (#710 d2); Prefer its redundancy.failback.prefer ("" for
	// none), which a failback's leader checks against its own.
	Drivers []switchDriver `json:"drivers,omitempty"`
	Prefer  string         `json:"prefer,omitempty"`
}

// switchReport is a switchover's report, the command's answer.
type switchReport struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Epoch    uint64 `json:"epoch,omitempty"`
	FinalSeq uint64 `json:"finalSeq,omitempty"`
	// StopMs is how long the scans under way took to finish (step 2),
	// ImageMs the final image to its acknowledgement (3), ResignMs the
	// gate's close to the last RESIGN's answer (4), TotalMs all of it.
	StopMs   float64 `json:"stopMs,omitempty"`
	ImageMs  float64 `json:"imageMs,omitempty"`
	ResignMs float64 `json:"resignMs,omitempty"`
	TotalMs  float64 `json:"totalMs"`
	// Witness and Peer: which voters took the RESIGN.
	Witness    bool   `json:"witness,omitempty"`
	Peer       bool   `json:"peer,omitempty"`
	WitnessErr string `json:"witnessErr,omitempty"`
	PeerErr    string `json:"peerErr,omitempty"`
}

func msSince(t time.Time) float64 { return float64(time.Since(t).Microseconds()) / 1000 }

// switchover runs the planned switchover for by; see the top of this file.
// It returns the report, the outcome (leader.Switch*) and, when not done,
// why.
func (s *pairStream) switchover(ctx context.Context, by string) (switchReport, string, string) {
	start := time.Now()
	rep := switchReport{From: string(s.m.o.Self), To: string(s.m.o.Peer)}
	// handedOver: the lead goes to the standby (done, or past the resign).
	handedOver := false
	done := func(outcome, why string) (switchReport, string, string) {
		handedOver = outcome == leader.SwitchDone || outcome == leader.SwitchFailover
		rep.TotalMs = msSince(start)
		lvl := slog.LevelInfo
		if outcome != leader.SwitchDone {
			lvl = slog.LevelWarn
		}
		slog.Log(context.Background(), lvl, "redundancy: switchover "+outcome, "by", by, "epoch", rep.Epoch, "why", why, "totalMs", rep.TotalMs)
		return rep, outcome, why
	}
	refuse := func(why string) (switchReport, string, string) { return done(leader.SwitchRefused, why) }

	if !s.switchMu.TryLock() {
		return refuse("a switchover is already under way")
	}
	defer s.switchMu.Unlock()
	term, lead := s.rt.LeadingTerm()
	if !lead || !s.leads(term) {
		return refuse("this controller does not lead: run the switchover on the leader (a standby forwards it there)")
	}
	rep.Epoch = term
	lease := s.m.o.Lease
	if why := s.switchRefusalBy(term, "", by == failbackBy); why != "" {
		return refuse(why)
	}
	if f := s.m.failback; f != nil && by == failbackBy && f.suspended() && !mutNaut("failback_ignores_suspend") {
		// An operator's suspend that landed after the failback's look.
		return refuse("failback was suspended")
	}

	// 2. Stop the scans.
	t := time.Now()
	bctx, cancel := context.WithTimeout(ctx, lease/4)
	err := s.rt.BeginSwitch(bctx, term)
	cancel()
	if err != nil {
		return refuse(err.Error())
	}
	rep.StopMs = msSince(t)
	// Until the resign, every way out ends the switching state: the scans
	// go on in this leadership (a panic too).
	resigning := false
	defer func() {
		if resigning {
			return
		}
		if !mutNaut("abort_keeps_final") {
			s.final.Store(nil) // before the scans go on: the stream sends their images again
		}
		s.rt.EndSwitch()
	}()
	abort := func(why string) (switchReport, string, string) {
		if _, lead := s.rt.LeadingTerm(); s.rt.Switching() != term || !lead || !s.leads(term) {
			return done(leader.SwitchAborted, why+": the switchover is off; this controller's gate closed meanwhile, so whether it still leads is the election's")
		}
		return done(leader.SwitchAborted, why+": the switchover is off, and this controller leads on in the same leadership, nothing lost")
	}

	// A manual switchover away from the preferred controller suspends
	// failback (#710 d2), set before the final image so the image carries
	// it to the controller that takes over.
	if f := s.m.failback; f != nil {
		undo := f.switchingAway(by)
		go f.flush() // never a journal write while the scans are stopped
		defer func() {
			if !handedOver && !mutNaut("failback_abort_keeps_suspend") {
				undo() // refused or aborted: it still leads, nothing moved away
			}
		}()
	}

	// 3. The final image, and its acknowledgement.
	t = time.Now()
	img, err := s.rt.FinalImage(term)
	if err != nil {
		return abort("the final image could not be made: " + err.Error())
	}
	img.Build = s.build
	img.EdgeSession = s.edgeSession()
	rep.FinalSeq = img.Seq
	s.final.Store(&finalImage{term: term, seq: img.Seq, img: img})
	s.wakeAll()
	actx, cancel := context.WithTimeout(ctx, lease/4)
	err = s.waitAck(actx, term, img.Seq)
	cancel()
	if err != nil {
		return abort(fmt.Sprintf("the standby did not acknowledge the final image within a quarter lease (%s)", lease/4))
	}
	rep.ImageMs = msSince(t)

	// 4. Resign: the point of no return. Not on the request's context: a
	// client that goes away must not cut the drain short. Only while the
	// scans are still stopped in this leadership: the final image is then
	// still the whole state (Fable M1).
	if f := s.beforeResign.Load(); f != nil {
		(*f)()
	}
	if (s.rt.Switching() != term || !s.leads(term)) && !mutNaut("resign_unchecked") {
		return abort("the switching state or the leadership ended before the resign")
	}
	// The edge node's session ends first (#798): its NDEATH, and its
	// DISCONNECT, go out before the standby can take over and birth its
	// own. Bounded, as the drain is: one that does not finish in time is
	// fenced all the same (the gate shuts below), and the broker's will
	// or the late NDEATH is the death a host sees.
	if f := s.stepDown.Load(); f != nil && !mutNaut("spark_no_death_on_stepdown") {
		(*f)(term, lease/4)
	}
	resigning = true
	t = time.Now()
	rr, err := s.m.q.Resign(context.WithoutCancel(ctx), img.Seq, true)
	rep.ResignMs = msSince(t)
	rep.Witness, rep.Peer, rep.WitnessErr, rep.PeerErr = rr.Witness, rr.Peer, rr.WitnessErr, rr.PeerErr
	s.final.Store(nil)
	// The gate is shut for this leadership for good: nothing scans or
	// writes here until a new one, so the switching state may end now
	// (a standby's API then answers "standby", not "switching"; the next
	// leadership's takeover clears it too).
	s.rt.EndSwitch()
	switch {
	case !rr.Resigned:
		return done(leader.SwitchFailover, "this controller stopped leading during the switchover (its lease ran out): the standby takes over as after a failover")
	case errors.Is(err, node.ErrDrainUnproven):
		return done(leader.SwitchFailover, err.Error())
	case err != nil:
		return done(leader.SwitchFailover, err.Error())
	case !rr.Witness && !rr.Peer:
		return done(leader.SwitchFailover, "no voter took the RESIGN: the standby takes over once the lease runs out, as after a failover")
	}
	return done(leader.SwitchDone, "")
}

// switchRefusal is why a switchover in term may not start now, "" when it
// may: the d1 step-1 checks, which a failback reads as its "ready" too
// (#710 d2). The standby is asked (switch-ask), and its field I/O compared
// with this leader's. prefer, for a failback, is this controller's
// redundancy.failback.prefer, which the standby's must match: one
// manifest rolled out to one controller only would otherwise fail back
// on every after (Fable on d2). A manual switchover passes "".
func (s *pairStream) switchRefusal(term uint64, prefer string) string {
	return s.switchRefusalBy(term, prefer, prefer != "")
}

// switchRefusalBy is switchRefusal with the switch-ask's label given:
// failback when failback runs it (switchAsk.By). The label decides
// nothing here or at the standby.
func (s *pairStream) switchRefusalBy(term uint64, prefer string, failback bool) string {
	if s.hotMaxAge == 0 {
		return "redundancy.hot-max-age is 0, so every takeover is cold: a switchover could not hand over without a seam"
	}
	if n := s.rt.Tags().ForceCount(); n > 0 {
		return fmt.Sprintf("%d force(s) held: a takeover drops forces, so remove them first", n)
	}
	if s.rt.HoldStatus().Holding {
		return "a takeover hold holds the outputs: release it first (the program's release tag, or naut redundancy release-hold)"
	}
	if _, current := s.syncMark(term); !current && !mutNaut("switch_unready_target") {
		return "the standby is not current: it has not acknowledged the newest state images (see the state-stream condition in naut redundancy status)"
	}
	ans, err := s.askSwitch(term, failback)
	switch {
	case err != nil:
		return "the standby did not answer whether it may take over: " + err.Error()
	case !ans.Good && !mutNaut("switch_unready_target"):
		return "the standby may not take over: " + ans.Why
	}
	if prefer != "" && ans.Prefer != prefer && !mutNaut("failback_ignores_prefer_mismatch") {
		return fmt.Sprintf("the standby's redundancy.failback.prefer is %q, this leader's %q: deploy the same manifest to both", ans.Prefer, prefer)
	}
	if bad := ioNotReached(s.m.ioRows(), ans.Drivers); len(bad) > 0 && !mutNaut("switch_ignores_io_reach") {
		if ans.Drivers == nil {
			return "the standby sent no field-driver status (an older build, or its drivers have not started), so it cannot be shown to reach " + strings.Join(bad, ", ")
		}
		return "the standby does not reach " + strings.Join(bad, ", ") + ", which this leader reaches"
	}
	return ""
}

// switchDriver is one field driver's state in a switch-ask answer: what
// GET /api/drivers shows.
type switchDriver struct {
	Kind  string `json:"kind"`
	Name  string `json:"name"`
	State string `json:"state"`
}

// ioNotReached is the field drivers this leader has connected that the
// standby does not (design §3.2's comparison, #710 d2): only connections
// the standby polls are compared, so a standby row "waiting" (a
// no-session driver: EtherNet/IP, IO-Link, OptoMMP with a unit watchdog
// can't be seen from the standby) is skipped.
func ioNotReached(lead, standby []switchDriver) []string {
	st := make(map[string]string, len(standby))
	for _, d := range standby {
		st[d.Kind+"\x00"+d.Name] = d.State
	}
	var bad []string
	for _, d := range lead {
		if d.State != "connected" {
			continue
		}
		switch st[d.Kind+"\x00"+d.Name] {
		case "connected", "waiting":
		default:
			bad = append(bad, d.Kind+" "+d.Name)
		}
	}
	return bad
}

// ioRows is this controller's field drivers as switch-ask rows.
func (m *pairMember) ioRows() []switchDriver {
	f := m.ioStatus.Load()
	if f == nil {
		return nil
	}
	var out []switchDriver
	for _, d := range (*f)() {
		out = append(out, switchDriver{Kind: d.Kind, Name: d.Name, State: d.State})
	}
	return out
}

// askSwitch asks the standby whether it may take over now.
//
// failback labels the ask (switchAsk.By): a failback's ask, its readiness
// looks included, says so. A switchover's own ask is the last before its
// RESIGN, so the label the standby keeps is that switchover's.
func (s *pairStream) askSwitch(term uint64, failback bool) (switchAnswer, error) {
	ctx, cancel := context.WithTimeout(s.ctx, s.handBackDeadline())
	defer cancel()
	label := switchByOperator
	if failback {
		label = switchByFailback
	}
	b, _ := json.Marshal(switchAsk{Epoch: term, By: label})
	url := strings.TrimSuffix(s.url, streamPath(s.m.o.Cluster)) + switchAskPath(s.m.o.Cluster)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		return switchAnswer{}, err
	}
	req.Header.Set(node.TokenHeader, s.m.o.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return switchAnswer{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return switchAnswer{}, fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(msg)))
	}
	var ans switchAnswer
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&ans); err != nil {
		return switchAnswer{}, err
	}
	return ans, nil
}

// serveSwitchAsk is the standby's side of the question.
func (s *pairStream) serveSwitchAsk(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var ask switchAsk
	if err := json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&ask); err != nil {
		http.Error(w, "bad question", http.StatusBadRequest)
		return
	}
	ans := s.judgeSwitch(switchAsk{Epoch: ask.Epoch}) // the label never decides
	if !ans.Good {
		slog.Info("redundancy: refused the leader's switchover", "epoch", ask.Epoch, "why", ans.Why)
	} else if !mutNaut("switch_by_dropped") {
		// Kept for the takeover that follows this leadership's RESIGN:
		// its cause (takeoverCause). Before the answer: the leader resigns
		// only on it, so the label is here before the takeover's report is
		// out, and the first reader of that report settles its cause for
		// good (settleCauseLocked, #1120).
		keep := func() {
			s.mu.Lock()
			s.askedBy, s.askedEpoch = ask.By, ask.Epoch
			s.mu.Unlock()
		}
		if mutNaut("switch_ask_kept_late") {
			// The label reaches this stream only once a reader has settled
			// the next takeover's cause.
			s.mu.Lock()
			settled := s.causeAt
			s.mu.Unlock()
			go func() {
				for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
					s.mu.Lock()
					moved := s.causeAt != settled
					s.mu.Unlock()
					if moved {
						break
					}
				}
				keep()
			}()
		} else {
			keep()
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(ans)
}

// judgeSwitch answers whether this standby may take over now. It checks
// that its I/O is healthy (its drivers' inputs are live), not yet that it
// reaches every device the leader reaches (#710: the I/O-health
// comparison, before experimental).
func (s *pairStream) judgeSwitch(ask switchAsk) switchAnswer {
	if _, lead := s.rt.LeadingTerm(); lead || s.m.q.IsLeader() {
		return switchAnswer{Why: "it leads itself"}
	}
	e := s.m.q.Node()
	if why := e.MayLead(); why != "" {
		return switchAnswer{Why: why}
	}
	if held, _ := e.HandBackHeld(); held {
		return switchAnswer{Why: "it handed the lead back itself, within the last " + quorum.HandBackEvery(s.m.o.Lease).String()}
	}
	s.mu.Lock()
	applied := s.term
	s.mu.Unlock()
	if applied != ask.Epoch {
		return switchAnswer{Why: fmt.Sprintf("it has applied no image of the leader's term %d (its newest is of term %d)", ask.Epoch, applied)}
	}
	if why := s.ioUnhealthy(); why != "" && !mutNaut("switch_ignores_standby_io") {
		return switchAnswer{Why: "its I/O is not healthy: " + why}
	}
	ans := switchAnswer{Good: true, Drivers: s.m.ioRows()}
	if f := s.m.failback; f != nil {
		ans.Prefer = f.prefer
	}
	return ans
}

// ioUnhealthy says why this controller's field I/O is not healthy, "" when
// it is: a field driver in error, offline, connecting or degraded (a
// no-session standby's "waiting" is healthy), or drivers that say their
// inputs are not live.
func (s *pairStream) ioUnhealthy() string {
	var bad []string
	if f := s.m.ioStatus.Load(); f != nil {
		for _, d := range (*f)() {
			switch d.State {
			case "error", "offline", "connecting", "degraded":
				bad = append(bad, fmt.Sprintf("%s %s is %s", d.Kind, d.Name, d.State))
			}
		}
	}
	if len(bad) > 0 {
		return strings.Join(bad, "; ")
	}
	if !s.rt.InputsLive() {
		return "its drivers' inputs are not live"
	}
	return ""
}
