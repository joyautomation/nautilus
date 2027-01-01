// mqtt.go is the host application's transport: the connect/reconnect loop,
// the subscription set, the STATE birth/death certificate and its matching
// will, and the outbound NCMD/DCMD writer.
//
// It deliberately DIVERGES from sparkplug/node.go's paho options block in
// three places (docs/design/sparkplug-host.md §2, §8.2):
//
//   - SetCleanSession(true) and SetOrderMatters(true) — seq tracking depends
//     on arrival order, so paho must not fan messages out concurrently.
//   - SetBinaryWill on spBv1.0/STATE/<HostID> at QoS 1 retain TRUE (the edge's
//     NDEATH is retain false; the host's will is not) carrying
//     {"online":false,"timestamp":ts}.
//   - SetAutoReconnect(FALSE) plus our own reconnect loop. Paho bakes the will
//     into CONNECT and reuses it across auto-reconnects, so a long-lived
//     client's will timestamp goes stale and diverges from a fresh birth. We
//     rebuild the client — and the will timestamp — per attempt, and the STATE
//     birth reuses that same ts byte-identically (TCK
//     host-topic-phid-birth-payload-timestamp compares ==). (The edge node
//     now does the same, for its NDEATH will's bdSeq: node.go newSession.)
//
// OWNED BY B3.

package host

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/joyautomation/nautilus/internal/fence"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/sparkplug"
	"github.com/joyautomation/nautilus/sparkplug/spb"
)

const (
	connectTimeout = 30 * time.Second
	tokenTimeout   = 10 * time.Second
	// tokenLeak bounds how long a timed-out publish is still counted as in
	// flight (pahoPub.publishEnded): well past paho's 30 s queue timeout.
	tokenLeak = 2 * time.Minute
	// rebirthStagger spaces the connect-time rebirth requests so 60 sites
	// don't all birth into the broker at once (design §8.6).
	rebirthStagger = 50 * time.Millisecond
	backoffMin     = time.Second
	backoffMax     = 30 * time.Second
	// leaderPoll is how often a live session re-checks Config.Leader. The will
	// is baked into CONNECT, so a leadership change can only be honoured by
	// reconnecting.
	leaderPoll = time.Second
	// stopDeathWait bounds how long Stop waits for the broker to take the
	// STATE death certificate. A broker that has not acknowledged it by then
	// is not answering; Stop disconnects anyway, and the broker fires the
	// will when the session drops. tokenTimeout (10 s) here held a stop past
	// a supervisor's budget (#942).
	stopDeathWait = 2 * time.Second
)

// stateBody is the Sparkplug 3.0 STATE birth/death certificate. Field order
// matters only in that the will and the birth must marshal to identical
// bytes; both go through this struct, so they do.
type stateBody struct {
	Online    bool  `json:"online"`
	Timestamp int64 `json:"timestamp"`
}

// stateTopic is the Sparkplug 3.0 STATE topic — subscribed and published
// LITERALLY, never as a wildcard: the TCK's payloads-state-subscribe and
// message-flow-phid-sparkplug-subscription compare the SUBSCRIBE filter by
// exact string, so spBv1.0/STATE/# fails them.
func stateTopic(hostID string) string { return "spBv1.0/STATE/" + hostID }

// legacyStateTopic is the Sparkplug 2.x form, retained "ONLINE"/"OFFLINE" with
// no spBv1.0 prefix. nautilus's own edge subscribes to both (primaryhost.go).
func legacyStateTopic(hostID string) string { return "STATE/" + hostID }

// ── the publisher seam ───────────────────────────────────────────────────

// pahoPub is the paho-backed publisher. It is the only place in the package
// that touches an MQTT client; everything above it speaks topics and bytes.
type pahoPub struct{ cli mqtt.Client }

func (p *pahoPub) publish(topic string, qos byte, retain bool, payload []byte) error {
	return p.publishEnded(topic, qos, retain, payload, func() {})
}

// publishEnded is publish that calls ended once the message has left or
// failed for good (paho's token completed), which for a publish that timed
// out is later than the return: it may still sit in paho's queue and go
// out then (a drain waits for it, fence.Enter).
//
// paho completes a queued message's token when it is written, fails, or
// waits out paho's own 30 s queue timeout; a QoS 0 publish that raced a
// disconnect is returned neither queued nor completed (paho v1.5.1
// Publish). That one never leaves, so after tokenLeak a token still open is
// taken as ended, or every later drain would wait on it for good.
func (p *pahoPub) publishEnded(topic string, qos byte, retain bool, payload []byte, ended func()) error {
	tok := p.cli.Publish(topic, qos, retain, payload)
	if !tok.WaitTimeout(tokenTimeout) {
		go func() {
			select {
			case <-tok.Done():
			case <-time.After(tokenLeak):
			}
			ended()
		}()
		return fmt.Errorf("host: publish %s timed out", topic)
	}
	ended()
	return tok.Error()
}

// endedPublisher is a publisher that says when a message has really left
// (pahoPub.publishEnded).
type endedPublisher interface {
	publishEnded(topic string, qos byte, retain bool, payload []byte, ended func()) error
}

// publisher returns the live publisher, or nil while disconnected.
func (d *Driver) publisher() publisher {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.pub
}

// noteLinkLoss counts a connection the broker side or the socket ended, and
// logs it with its reason, so a link that keeps going (a stalled write on a
// host with both: commands tears it down on purpose) is visible.
func (d *Driver) noteLinkLoss(err error) {
	if mut("link_loss_uncounted") {
		return
	}
	d.mu.Lock()
	d.stats.LinkLosses++
	d.lastLoss = err.Error()
	n := d.stats.LinkLosses
	d.mu.Unlock()
	d.log.Warn("host: broker link lost", "broker", sparkplug.ShownBrokerURL(d.cfg.BrokerURL), "reason", err, "losses", n)
}

func (d *Driver) setErr(err error) {
	d.mu.Lock()
	d.lastErr = err
	d.mu.Unlock()
}

// isLeader reports whether this replica may publish: Config.Leader AND the
// write gate SetWriteGate installed. Either one nil means "always" — a
// single-instance project (no redundancy:, so no gate) is always its own
// leader.
func (d *Driver) isLeader() bool {
	if d.cfg.Leader != nil && !d.cfg.Leader() {
		return false
	}
	d.gateMu.Lock()
	g, plain := d.writeGate, d.plainGate
	d.gateMu.Unlock()
	return g == nil || plain || g()
}

// commandsAllowed reports whether tag commands (NCMD/DCMD) may leave the
// driver now: mayPublish, and a plain write gate (#943) open.
func (d *Driver) commandsAllowed() bool {
	if !d.mayPublish() {
		return false
	}
	d.gateMu.Lock()
	g, plain := d.writeGate, d.plainGate
	d.gateMu.Unlock()
	return !plain || g == nil || g()
}

// replicated reports whether this host is one replica of a redundant set —
// whether anything can ever take leadership away from it. A single host is
// not, and none of the hand-over behaviour (demotion death, re-asserting a
// STATE another replica's late certificate overwrote) applies to it.
func (d *Driver) replicated() bool {
	if d.cfg.Leader != nil {
		return true
	}
	d.gateMu.Lock()
	defer d.gateMu.Unlock()
	return d.writeGate != nil && !d.plainGate
}

// clientID is the MQTT client ID for the next CONNECT: the configured one,
// plus the replica identity when SetWriteGate made this a replica (so two
// replicas of one manifest never take each other's session over).
func (d *Driver) clientID() string {
	d.gateMu.Lock()
	defer d.gateMu.Unlock()
	if d.replicaID == "" {
		return d.cfg.ClientID
	}
	return d.cfg.ClientID + "-" + d.replicaID
}

func (d *Driver) isStopping() bool {
	d.gateMu.Lock()
	defer d.gateMu.Unlock()
	return d.stopping
}

// mayPublish gates the STATE certificate and every outbound write (NCMD/DCMD
// carrying tag values). A passive consumer (Primary false) publishes no STATE
// and writes no tags, and a standby replica under `redundancy:` never
// publishes STATE online — its LWT would otherwise flap store-and-forward
// across every site (design §8.1).
//
// One exception: NCMD Node Control/Rebirth is NOT gated here. Sparkplug 3.0
// lets ANY host application request a rebirth (§5 "Sparkplug Host
// Application Receive Data"; §10 conformance: host applications "may also
// send rebirth requests"), and the spec's only hint otherwise is a
// non-normative note that a non-primary host "may not". So a passive host
// asks for the births it missed (publishRebirth, gated on isLeader alone),
// and rebirth-requests: false (Config.NoRebirthRequests) is the switch the
// spec recommends for turning that off.
func (d *Driver) mayPublish() bool { return d.cfg.Primary && d.isLeader() }

// ── connect / reconnect loop ─────────────────────────────────────────────

// run owns the connection: connect → subscribe → STATE birth → rebirths →
// consume, reconnecting with capped backoff. It also owns the outbound writer
// and the stale sweeper, so a single <-d.done in Stop waits for everything.
func (d *Driver) run(ctx context.Context) {
	defer close(d.done)

	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); d.writeLoop(ctx) }()
	wg.Add(1)
	go func() { defer wg.Done(); d.expireLoop(ctx) }()
	if d.cfg.StaleAfter > 0 {
		wg.Add(1)
		go func() { defer wg.Done(); d.staleLoop(ctx) }()
	}
	defer wg.Wait()

	backoff := backoffMin
	for ctx.Err() == nil {
		cli, lost, err := d.connect(ctx)
		if err != nil {
			d.setErr(err)
			d.firstAttemptFailed() // the broker did not take us: nothing to wait for (InputsReady)
			if ctx.Err() == nil && !d.isStopping() {
				// No session, so the host can reach none of its nodes. This
				// is the one place a host learns it is cut off when it left
				// its last session on purpose (a leadership change on a
				// partitioned link, before paho noticed the dead broker), and
				// it also covers a CONNECT that succeeded but whose
				// SUBSCRIBE or STATE birth failed. brokerLostLocked counts
				// only the nodes still online, so repeated failures, or a
				// host that never connected, count nothing (#540).
				d.mu.Lock()
				d.brokerLostLocked()
				d.mu.Unlock()
				d.flushForgets()
			}
			d.log.Warn("host: connect failed", "broker", sparkplug.ShownBrokerURL(d.cfg.BrokerURL), "error", err, "retryIn", backoff)
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			if backoff < backoffMax {
				backoff *= 2
				if backoff > backoffMax {
					backoff = backoffMax
				}
			}
			continue
		}
		backoff = backoffMin

		dropped := d.serve(ctx, lost) && ctx.Err() == nil && !d.isStopping()
		if hook := afterServe.Load(); hook != nil {
			(*hook)()
		}

		d.mu.Lock()
		d.connected = false
		d.pub = nil
		if dropped {
			// The host can no longer see its nodes: every one goes offline
			// now, as an NDEATH would take it (#540).
			d.brokerLostLocked()
		}
		d.mu.Unlock()
		d.flushForgets()
		// Death-before-DISCONNECT: Stop publishes the certificate and only
		// then cancels, so by the time we get here the wire is already clear.
		cli.Disconnect(250)
	}
}

// afterServe, unset outside tests, runs between a session ending (serve
// returning) and the run loop tearing it down: a test sets it to hold that
// window open (TestDemotionIsDisconnectedBeforeItsDeathIsSeen). Atomic, so
// a driver another test left running can read it while a test sets it.
var afterServe atomic.Pointer[func()]

// serve holds a live session open until the connection drops, the context
// ends, or leadership changes (which needs a new CONNECT to install — or
// remove — the will).
//
// A host that LOSES leadership publishes its STATE death certificate before
// it leaves: it is disconnecting on purpose, and Sparkplug 3.0 requires a
// Host Application to publish {"online":false} before an intentional
// disconnect — a clean DISCONNECT discards the will, so without it the
// retained STATE would keep naming this replica's session online. See
// publishDemotionDeath for why it carries the session timestamp.
//
// It reports true when the broker connection was lost, the one ending the
// host did not choose: Stop and a leadership change reconnect on purpose,
// and their nodes keep their state until the births that follow.
func (d *Driver) serve(ctx context.Context, lost <-chan struct{}) bool {
	// What the session was opened as (will or no will), not a fresh sample:
	// leadership that moved between CONNECT and here is a change too.
	d.mu.Lock()
	wasLeader := d.sessionPrimary
	d.mu.Unlock()
	t := time.NewTicker(leaderPoll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-lost:
			d.log.Warn("host: connection lost", "broker", sparkplug.ShownBrokerURL(d.cfg.BrokerURL))
			return true
		case <-t.C:
			// Commands held by a closed gate go out once it is open again
			// (#943): a plain gate, or a leadership gate closed for less
			// than leaderPoll, which the check below never sees, so no
			// reconnect kicks the writer. Looked at on every tick, not on
			// a change between two ticks, or such a closure would hold its
			// command until the next write, birth or reconnect.
			if d.commandsAllowed() && d.hasPending() {
				d.kickWriter()
			}
			if d.mayPublish() != wasLeader {
				d.log.Info("host: leadership changed; reconnecting to refresh STATE",
					"leader", !wasLeader)
				// The session ends here, on purpose: stop reporting it as
				// connected BEFORE its death certificate goes out, so nothing
				// reads Status as this session still connected (and online,
				// StateOnlineMs) after the broker has heard it go offline. The
				// run loop's own teardown below comes after the publish.
				d.mu.Lock()
				d.connected = false
				d.mu.Unlock()
				if wasLeader {
					d.publishDemotionDeath()
				}
				return false
			}
		}
	}
}

// connect builds a fresh client (fresh will, fresh timestamp), connects,
// subscribes, publishes the STATE birth and kicks off the connect-time
// rebirth requests. The order is mandatory: every SUBSCRIBE precedes the first
// PUBLISH.
func (d *Driver) connect(ctx context.Context) (mqtt.Client, <-chan struct{}, error) {
	// One timestamp per session, captured before CONNECT and shared verbatim
	// by the will and the birth.
	ts := time.Now().UnixMilli()
	will, err := json.Marshal(stateBody{Online: false, Timestamp: ts})
	if err != nil {
		return nil, nil, fmt.Errorf("host: encode will: %w", err)
	}

	lost := make(chan struct{})
	var lostOnce sync.Once

	// Until every subscription is in place this is not a session the host
	// can trust: nothing it delivers is applied (see sessionDown).
	d.mu.Lock()
	d.sessionDown = true
	d.mu.Unlock()

	opts := mqtt.NewClientOptions().
		AddBroker(d.cfg.BrokerURL).
		SetClientID(d.clientID()).
		SetKeepAlive(d.cfg.Keepalive).
		SetCleanSession(true).
		SetAutoReconnect(false).
		SetConnectTimeout(connectTimeout).
		SetWriteTimeout(d.writeTimeout()).
		SetOrderMatters(true).
		SetDefaultPublishHandler(func(_ mqtt.Client, m mqtt.Message) {
			if m.Topic() == stateTopic(d.cfg.HostID) && !m.Retained() {
				d.ownStateSeen(m.Payload())
			}
			d.handleMessage(m.Topic(), m.Payload())
		}).
		SetConnectionLostHandler(func(_ mqtt.Client, e error) {
			d.setErr(e)
			d.noteLinkLoss(e)
			lostOnce.Do(func() { close(lost) })
		})
	primary := d.mayPublish()
	if primary {
		opts.SetBinaryWill(stateTopic(d.cfg.HostID), will, 1, true)
	}
	if d.cfg.Username != "" {
		opts.SetUsername(d.cfg.Username).SetPassword(d.cfg.Password)
	}

	cli := mqtt.NewClient(opts)
	tok := cli.Connect()
	if !tok.WaitTimeout(connectTimeout) {
		return nil, nil, fmt.Errorf("host: connect %s timed out", sparkplug.ShownBrokerURL(d.cfg.BrokerURL))
	}
	if err := tok.Error(); err != nil {
		return nil, nil, fmt.Errorf("host: connect %s: %w", sparkplug.ShownBrokerURL(d.cfg.BrokerURL), err)
	}
	p := &pahoPub{cli: cli}
	if err := d.subscribe(cli); err != nil {
		cli.Disconnect(0)
		return nil, nil, err
	}
	// Subscribed: the session's messages are current from here on. Cleared
	// before the STATE birth, so a birth that answers it is never dropped.
	// Should the STATE birth fail, run takes every node offline again.
	d.mu.Lock()
	d.sessionDown = false
	d.mu.Unlock()
	if err := d.publishStateBirth(p, ts); err != nil {
		cli.Disconnect(0)
		return nil, nil, err
	}

	d.mu.Lock()
	d.pub = p
	d.connected = true
	d.lastErr = nil
	d.sessionTS = ts
	d.sessionPrimary = primary
	if d.in.firstConn.IsZero() {
		d.in.firstConn = time.Now()
	}
	d.mu.Unlock()

	d.log.Info("host: connected", "broker", sparkplug.ShownBrokerURL(d.cfg.BrokerURL), "hostID", d.cfg.HostID,
		"groups", d.groups, "nodes", len(d.manifest.Nodes))

	// Retained births are forbidden by spec, so a host starting mid-stream
	// sees nothing until it asks (design §8.6).
	if d.cfg.RebirthOnStart {
		go d.rebirthAll(ctx)
	}
	// A reconnect deliberately does NOT re-arm the baseline. d.lastOut is
	// session-independent — it tracks the runtime's output tags, not the
	// broker — so it is already the baseline the moment we come back and
	// there is nothing to replay. Re-arming here would be strictly worse: it
	// would swallow an operator command that happened to land in the same
	// scan as the reconnect.
	//
	// Anything genuinely asked for while we were down is in d.pending and can
	// go now.
	d.kickWriter()
	return cli, lost, nil
}

// subscribe issues the whole subscription set, literal STATE first. Six
// filters per group, preferred over spBv1.0/<group>/#, which would echo our
// own NCMD/DCMD back and pull in other hosts' retained STATE.
//
// The group filters go in ONE SUBSCRIBE, so they take effect together:
// messages are not applied until the session is subscribed (sessionDown),
// and filter-by-filter subscribing would leave a window in which, say, an
// NDEATH on an already-subscribed filter is delivered and dropped.
func (d *Driver) subscribe(cli mqtt.Client) error {
	state := stateTopic(d.cfg.HostID)
	if err := waitSubscribe(cli.Subscribe(state, 1, nil), state); err != nil {
		return err
	}
	filters := map[string]byte{}
	for _, g := range d.groups {
		for _, f := range []string{
			"spBv1.0/" + g + "/NBIRTH/+",
			"spBv1.0/" + g + "/NDEATH/+",
			"spBv1.0/" + g + "/NDATA/+",
			"spBv1.0/" + g + "/DBIRTH/+/+",
			"spBv1.0/" + g + "/DDEATH/+/+",
			"spBv1.0/" + g + "/DDATA/+/+",
		} {
			filters[f] = 1
		}
	}
	if len(filters) == 0 {
		return nil
	}
	return waitSubscribe(cli.SubscribeMultiple(filters, nil), "the group filters")
}

// waitSubscribe waits for one SUBSCRIBE's SUBACK.
func waitSubscribe(tok mqtt.Token, what string) error {
	if !tok.WaitTimeout(tokenTimeout) {
		return fmt.Errorf("host: subscribe %s timed out", what)
	}
	if err := tok.Error(); err != nil {
		return fmt.Errorf("host: subscribe %s: %w", what, err)
	}
	return nil
}

// ── STATE certificate ────────────────────────────────────────────────────

// publishStateBirth publishes {"online":true,"timestamp":ts} retained at
// QoS 1. It must be the first PUBLISH after CONNECT, and ts must be the
// byte-identical value the will carries.
func (d *Driver) publishStateBirth(p publisher, ts int64) error {
	if !d.mayPublish() {
		return nil
	}
	body, err := json.Marshal(stateBody{Online: true, Timestamp: ts})
	if err != nil {
		return fmt.Errorf("host: encode STATE birth: %w", err)
	}
	if err := p.publish(stateTopic(d.cfg.HostID), 1, true, body); err != nil {
		return fmt.Errorf("host: publish STATE birth: %w", err)
	}
	if d.cfg.StateForm == StateForm2x || d.cfg.StateForm == StateFormBoth {
		if err := p.publish(legacyStateTopic(d.cfg.HostID), 1, true, []byte("ONLINE")); err != nil {
			return fmt.Errorf("host: publish legacy STATE birth: %w", err)
		}
	}
	return nil
}

// publishStateDeath publishes the death certificate and waits for the token.
// Stop calls it *before* tearing the connection down: the TCK requires the
// host's own death publish ahead of both clean and unclean teardown, and the
// broker firing the LWT is explicitly not a substitute.
func (d *Driver) publishStateDeath() {
	p := d.publisher()
	if p == nil || !d.mayPublish() {
		return
	}
	d.publishStateOffline(p, time.Now().UnixMilli())
}

// publishDemotionDeath is the death certificate of a leader that has just
// lost leadership (serve, before it drops the session to reconnect as a
// standby). It is not gated on mayPublish — that is already false, which is
// the point.
//
// It carries the SESSION timestamp, byte-identical to this session's will:
// it says exactly what the broker would have said had this replica died,
// and nothing newer. The successor shares our host-id and may already have
// published its STATE birth; its timestamp is later than ours, so an edge
// node's monotonic STATE guard (Sparkplug 3.0; sparkplug/primaryhost.go)
// ignores this certificate rather than dropping the new leader into
// store-and-forward. The retained copy it may overwrite on the broker is
// put right by the new leader (ownStateSeen).
func (d *Driver) publishDemotionDeath() {
	p := d.publisher()
	if p == nil {
		return
	}
	d.mu.Lock()
	ts := d.sessionTS
	d.mu.Unlock()
	d.publishStateOffline(p, ts)
}

// ownStateSeen watches the live (non-retained) traffic on our own STATE
// topic. In a redundant pair both replicas share it, so the outgoing
// leader's demotion death — or its will, fired late by a broker that took a
// keepalive to notice a hard-killed pod — can land AFTER the new leader's
// birth and leave the retained STATE saying offline. Edge nodes already
// connected ignore it (older timestamp), but an edge that connects later
// reads the retained copy and would wait for a primary host forever. The
// leader therefore re-asserts its birth when it sees an offline certificate
// it did not publish.
//
// Only a replica does this: a single host's behaviour is unchanged. Retained
// deliveries (the copy handed over on SUBSCRIBE) are skipped; the birth that
// follows the subscription already supersedes them.
func (d *Driver) ownStateSeen(payload []byte) {
	var s stateBody
	if err := json.Unmarshal(payload, &s); err != nil || s.Online {
		return
	}
	if !d.replicated() || !d.mayPublish() || d.isStopping() {
		return
	}
	// paho's ordered handler must not block on a publish token.
	go d.reassertState()
}

// reassertState republishes this session's STATE birth (same bytes, same
// session timestamp) so the retained certificate names the live leader.
func (d *Driver) reassertState() {
	p := d.publisher()
	if p == nil || !d.mayPublish() || d.isStopping() {
		return
	}
	d.mu.Lock()
	ts, primary := d.sessionTS, d.sessionPrimary
	d.mu.Unlock()
	if !primary {
		return // promoted mid-session: the reconnect publishes our birth
	}
	d.log.Warn("host: another replica's STATE death overwrote ours; re-asserting STATE online",
		"hostID", d.cfg.HostID)
	if err := d.publishStateBirth(p, ts); err != nil {
		d.log.Error("host: re-assert STATE", "error", err)
	}
}

// publishStateOffline publishes {"online":false,"timestamp":ts} (and the
// legacy OFFLINE when asked for), retained at QoS 1.
func (d *Driver) publishStateOffline(p publisher, ts int64) {
	body, err := json.Marshal(stateBody{Online: false, Timestamp: ts})
	if err != nil {
		d.log.Error("host: encode STATE death", "error", err)
		return
	}
	if err := p.publish(stateTopic(d.cfg.HostID), 1, true, body); err != nil {
		if d.deathAbandoned.Load() {
			// Stop already gave up on it (#942); the will stands in.
			d.log.Warn("host: publish STATE death after Stop stopped waiting", "error", err)
		} else {
			d.log.Error("host: publish STATE death", "error", err)
		}
	}
	if d.cfg.StateForm == StateForm2x || d.cfg.StateForm == StateFormBoth {
		if err := p.publish(legacyStateTopic(d.cfg.HostID), 1, true, []byte("OFFLINE")); err != nil {
			d.log.Error("host: publish legacy STATE death", "error", err)
		}
	}
}

// ── outbound commands ────────────────────────────────────────────────────

// cmdTopic is the destination for one binding: node-level metrics go out as
// NCMD, device metrics as DCMD.
func cmdTopic(group, edge, device string) string {
	if device == "" {
		return "spBv1.0/" + group + "/NCMD/" + edge
	}
	return "spBv1.0/" + group + "/DCMD/" + edge + "/" + device
}

// publishCommand encodes and sends one coalesced command payload. QoS 0,
// retain false, OmitSeq — a command carries no sequence number.
func (d *Driver) publishCommand(topic string, metrics []sparkplug.Metric) error {
	if hook := testHookPublish.Load(); hook != nil {
		if err := (*hook)(); err != nil {
			return err
		}
	}
	p := d.publisher()
	if p == nil {
		return fmt.Errorf("host: not connected")
	}
	// Counted for a planned switchover's drain from before the gate is
	// read until the command has left (fence.Enter, #710 d1b).
	var done func()
	early := !mut("host_enter_after_gate")
	if early {
		done = fence.Enter()
	}
	allowed := d.commandsAllowed()
	if !early {
		done = fence.Enter()
	}
	if !allowed {
		done()
		return fmt.Errorf("host: commands not allowed now (primary=%v, leader=%v, or the write gate is closed)",
			d.cfg.Primary, d.isLeader())
	}
	body, err := sparkplug.Payload{
		Timestamp: uint64(time.Now().UnixMilli()),
		OmitSeq:   true,
		Metrics:   metrics,
	}.Encode()
	if err != nil {
		done()
		return fmt.Errorf("host: encode command for %s: %w", topic, err)
	}
	if ep, ok := p.(endedPublisher); ok {
		return ep.publishEnded(topic, 0, false, body, done)
	}
	defer done()
	return p.publish(topic, 0, false, body)
}

// publishRebirth sends NCMD Node Control/Rebirth to one edge node.
//
// Unlike publishCommand (gated on mayPublish — Primary && isLeader), a
// Rebirth request bypasses the Primary check: it does not contend for the
// STATE certificate and it commands no field device, and Sparkplug 3.0 §5
// lets any host application send one (see mayPublish). It is gated on
// isLeader, so a standby replica under redundancy: still doesn't duplicate
// the request, and on Config.NoRebirthRequests, which refuses every one.
//
// This matters for host-as-edge (docs/design/sparkplug-host.md §8.8): a
// project consuming a group with primary: false is a passive consumer with
// no STATE and no outbound writes — but NBIRTH is never retained (spec), so
// without SOME way to ask, a passive consumer that starts (or reconnects)
// after the edge node's last birth sees nothing, ever, unless another host
// happens to trigger a fresh birth on that group. rebirth-on-start: true
// (the default) is documented as "the fix" for exactly this — silently
// failing it whenever primary: false breaks that promise. Confirmed by a
// host-as-edge bench (twin/ + site/ + host/, sparkplug-host branch): a
// site's `driver: {type: sparkplug-host, primary: false, ...}` consuming
// the twin's group never saw TWIN__Online go true until this fix.
//
// It does NOT bump Status.Rebirths: the state machine counts its own
// requests when it raises them (askRebirthLocked), so only the paths that
// originate here — RequestRebirth, the connect-time sweep, a __Rebirth
// rising edge — call countRebirth.
func (d *Driver) publishRebirth(group, edge string) error {
	if d.cfg.NoRebirthRequests {
		err := fmt.Errorf("host: rebirth requests are off (rebirth-requests: false)")
		d.log.Warn("host: rebirth request refused", "group", group, "node", edge, "error", err)
		return err
	}
	p := d.publisher()
	if p == nil {
		err := fmt.Errorf("host: not connected")
		d.log.Warn("host: rebirth request failed", "group", group, "node", edge, "error", err)
		return err
	}
	if !d.isLeader() {
		err := fmt.Errorf("host: not the leader")
		d.log.Warn("host: rebirth request failed", "group", group, "node", edge, "error", err)
		return err
	}
	body, err := sparkplug.Payload{
		Timestamp: uint64(time.Now().UnixMilli()),
		OmitSeq:   true,
		Metrics: []sparkplug.Metric{{
			Name:      RebirthMetric,
			Datatype:  spb.DataType_Boolean,
			Timestamp: uint64(time.Now().UnixMilli()),
			Value:     true,
		}},
	}.Encode()
	if err != nil {
		err = fmt.Errorf("host: encode rebirth for %s: %w", cmdTopic(group, edge, ""), err)
		d.log.Warn("host: rebirth request failed", "group", group, "node", edge, "error", err)
		return err
	}
	if err := p.publish(cmdTopic(group, edge, ""), 0, false, body); err != nil {
		d.log.Warn("host: rebirth request failed", "group", group, "node", edge, "error", err)
		return err
	}
	d.noteAsked(edge)
	d.log.Info("host: requested rebirth", "group", group, "node", edge)
	return nil
}

func (d *Driver) countRebirth() {
	d.mu.Lock()
	d.stats.Rebirths++
	d.mu.Unlock()
}

// rebirthAll asks every manifest node to rebirth, staggered so 60 sites don't
// birth simultaneously.
func (d *Driver) rebirthAll(ctx context.Context) {
	for _, n := range d.manifest.Nodes {
		group, ok := d.groupFor(n.EdgeNode)
		if !ok {
			continue
		}
		if err := d.publishRebirth(group, n.EdgeNode); err != nil {
			return // connection is gone; the next connect will retry
		}
		d.countRebirth()
		select {
		case <-ctx.Done():
			return
		case <-time.After(rebirthStagger):
		}
	}
}

// writeLoop drains the rebirth queue immediately and flushes queued writes one
// CommandInterval after the first change — the coalesce window, so a burst of
// operator writes to one site becomes one payload.
func (d *Driver) writeLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case k := <-d.rebirths:
			_ = d.publishRebirth(k.Group, k.EdgeNode)
		case <-d.wkick:
			select {
			case <-ctx.Done():
				return
			case <-time.After(d.cfg.CommandInterval):
			}
			select { // collapse any kicks that arrived inside the window
			case <-d.wkick:
			default:
			}
			d.flushWrites()
		}
	}
}

// staleLoop marks nodes silent for longer than StaleAfter.
func (d *Driver) staleLoop(ctx context.Context) {
	every := d.cfg.StaleAfter / 4
	if every < time.Second {
		every = time.Second
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			d.sweepStale(now)
		}
	}
}

// flushWrites turns the queued tag values into NCMD/DCMD payloads, one per
// destination.
//
// A command to a DARK SITE IS DELIVERED WHEN IT COMES BACK, ONCE, unless the
// site already reports that value: the write is parked in d.queued (latest
// value per tag, at most maxQueuedPerNode per node) and released by
// releaseQueued on the node's next birth, after adoption has settled what the
// site actually holds. Only a command nothing can ever address — a node with
// no group, or a node whose queue is full — is dropped and counted.
//
// A command past Config.CommandMaxAge is not sent, wherever it was held: it
// is checked here when the flush takes it and again just before its publish.
//
// A struct wiring both: command (Binding.Command) has this one flush: it
// goes out now, within CommandGiveUp of being handed, or is dropped. A dark
// node, no session, a closed gate or a failed publish drop it; the runtime's
// in-flight hold refuses it, or re-arms it when the node comes back.
func (d *Driver) flushWrites() {
	if d.publisher() == nil {
		d.wmu.Lock()
		d.dropCommandsLocked("no broker session")
		d.wmu.Unlock()
		return // stay queued; connect() kicks us again
	}
	if !d.cfg.Primary {
		// A passive host writes no tags, but the operator's __Rebirth is a
		// rebirth request, which any host application may send (Sparkplug
		// 3.0 §5; see mayPublish). Only those leave the queue (#576).
		if d.isLeader() {
			d.flushRebirthTags()
		}
		return
	}
	if !d.commandsAllowed() {
		// A standby, or a closed plain gate: stay queued (#943). A plain
		// gate holds tag commands only: a __Rebirth is a rebirth request,
		// which the leader may still send. A both: command is not held.
		d.wmu.Lock()
		d.dropCommandsLocked("commands are not allowed now (a standby, or a closed write gate)")
		d.wmu.Unlock()
		if d.isLeader() {
			d.flushRebirthTags()
		}
		return
	}
	if d.termMoved() {
		d.dropEarlierTerm() // nothing held from an earlier leadership goes out
		return
	}
	d.wmu.Lock()
	if len(d.pending) == 0 {
		d.wmu.Unlock()
		return
	}
	gone := map[string][]expiredCommand{}
	defer func() { d.logExpired(gone) }()
	work := d.pending
	d.pending = map[string]any{}
	handed := map[string]time.Time{}
	for name := range work {
		if at, ok := d.cmdAt[name]; ok {
			handed[name] = at
			delete(d.cmdAt, name)
		}
	}
	now := d.commandNow()
	d.expireFromLocked(work, now, gone)
	// since is when each command was handed over, as the flush took it: the
	// program may move the tag, and its age with it, while this one is sent.
	since := map[string]time.Time{}
	for name, v := range work {
		if at, ok := d.askedAtLocked(name, v); ok {
			since[name] = at
		}
	}
	gen := d.termGen.Load() // the term generation this work is from
	d.wmu.Unlock()
	if hook := testHookAfterSwap.Load(); hook != nil {
		(*hook)()
	}
	giveUp := CommandGiveUp(d.cfg.CommandInterval)
	// late says a both: command is past its give-up, which is checked
	// again just before its payload is published (an earlier publish may
	// have blocked).
	late := func(name string) bool {
		at, ok := handed[name]
		return ok && time.Since(at) > giveUp && !mut("command_late_sent")
	}
	// dropCmd drops a command this flush took (counted and logged); a
	// newer command for the leaf, pending again by now, is left alone.
	dropCmd := func(name, why string) {
		d.wmu.Lock()
		if mut("command_drop_clears_newer") {
			d.dropCommandLocked(name, why)
		} else {
			d.noteCommandDropLocked(name, why)
		}
		d.wmu.Unlock()
	}

	var topics []string
	names := map[string][]string{}
	drops := uint64(0)
	// hold gathers the writes whose destination node is dark, per node, so
	// the whole batch parks under one wmu acquisition below.
	hold := map[string]map[string]any{}

	for name, v := range work {
		// Synthesized <site>__Rebirth: see writeRebirthTag.
		if _, ok := d.rebirthTags[name]; ok {
			d.writeRebirthTag(name, v)
			continue
		}
		b, ok := d.byName[name]
		if !ok {
			continue
		}
		group, ok := d.groupFor(b.Node)
		if !ok {
			// No group resolves for this node, so no topic addresses it —
			// a manifest problem, not a dark site. Nothing to wait for.
			drops++
			d.log.Warn("host: dropping write to an unaddressable node",
				"tag", name, "node", b.Node)
			continue
		}
		if !d.reachable(b.Node, b.Device) {
			if b.Command && !mut("command_parked") {
				dropCmd(name, "the node or device is offline")
				continue
			}
			// A dark node, or a dark device on a live node (DDEATH, or a
			// rebirth before its DBIRTH): park it until the birth.
			if hold[b.Node] == nil {
				hold[b.Node] = map[string]any{}
			}
			hold[b.Node][name] = v
			continue
		}
		topic := cmdTopic(group, b.Node, b.Device)
		if names[topic] == nil {
			topics = append(topics, topic)
		}
		names[topic] = append(names[topic], name)
	}

	if len(hold) > 0 {
		drops += d.queueOffline(hold, gen)
		// A node that birthed while this flush was in flight found nothing
		// to release — it parked here, after the birth had passed. Close
		// that race rather than making the operator wait for the next
		// message from the site.
		for node := range hold {
			d.releaseQueued(node)
		}
	}

	if drops > 0 {
		d.mu.Lock()
		d.stats.WriteDrops += drops
		d.mu.Unlock()
	}

	for _, topic := range topics {
		if d.termMoved() {
			d.dropEarlierTerm()
		}
		if d.termGen.Load() != gen && !mut("old_term_kept") {
			// The lease was lost and won again while this flush ran (seen
			// here or by another caller, a scan's WriteOutputs): the rest
			// is the earlier leadership's.
			return
		}
		var keep []string
		for _, n := range names[topic] {
			if late(n) {
				dropCmd(n, "not sent within its give-up of being handed")
				continue
			}
			if at, ok := since[n]; ok && d.tooOld(at, d.commandNow()) {
				d.wmu.Lock()
				d.expireLocked(n, at, d.commandNow(), gone)
				d.wmu.Unlock()
				continue
			}
			keep = append(keep, n)
		}
		metrics, sent := d.encodeCommands(keep, work)
		if len(sent) < len(keep) {
			took := map[string]bool{}
			for _, n := range sent {
				took[n] = true
			}
			for _, n := range keep {
				if !took[n] && d.byName[n].Command {
					dropCmd(n, "its value cannot be sent as the member's datatype")
				}
			}
		}
		if len(metrics) == 0 {
			continue
		}
		if err := d.publishCommand(topic, metrics); err != nil {
			d.setErr(err)
			d.log.Warn("host: command publish failed", "topic", topic, "error", err)
			// Requeue so the values go out after the next connect (a both:
			// command is not: requeueLocked leaves it to the runtime).
			d.wmu.Lock()
			d.requeueLocked(sent, work, gen)
			d.wmu.Unlock()
			continue
		}
		for _, n := range sent {
			d.markWritten(n, work[n])
		}
		d.log.Debug("host: command published", "topic", topic, "metrics", len(metrics))
	}
}

// encodeCommands builds one destination's payload metrics from the named
// pending values, and says which names it carries (a value it cannot
// encode is logged and left out).
func (d *Driver) encodeCommands(names []string, work map[string]any) ([]sparkplug.Metric, []string) {
	var metrics []sparkplug.Metric
	var sent []string
	// at indexes the metrics already accumulated by metric name, so two
	// member writes to the same UDT in one coalesce window merge into ONE
	// partial template rather than two metrics sharing a name.
	at := map[string]int{}
	sort.Strings(names)
	for _, name := range names {
		b := d.byName[name]
		iv, ok := irValueOf(work[name])
		if !ok {
			d.log.Warn("host: unwritable value type", "tag", name, "value", fmt.Sprintf("%T", work[name]))
			continue
		}

		// A member binding goes out as a PARTIAL template: the parent
		// metric's name, carrying only the leaf this tag addresses. The edge
		// merges it member by member, so the site's other members — the ones
		// its own logic is driving — are untouched.
		if mo, isMember := d.members[name]; isMember {
			cv := mo.coerce(iv)
			if mo.enum != nil && cv.Kind == ir.TypeString {
				d.log.Warn("host: member write is no member of its enumeration",
					"tag", name, "metric", b.Metric, "member", b.Member, "value", cv.S)
				continue
			}
			leaf, err := sparkplug.MetricFromValue(mo.path[len(mo.path)-1], cv, "")
			if err != nil {
				d.log.Warn("host: encode member write failed",
					"tag", name, "metric", b.Metric, "member", b.Member, "error", err)
				continue
			}
			// At the edge's own datatype (Int32, Float, ...), not the
			// IR's widest: the member's birth says what it is. A value
			// that datatype cannot hold is refused, never wrapped.
			if dt, ok := datatypeOf(mo.datatype); ok && !sparkplug.IsArrayDatatype(dt) && !mut("member_widest_datatype") {
				if !fitsDatatype(dt, cv) && !mut("member_wraps") {
					d.mu.Lock()
					d.stats.WritesRefused++
					d.mu.Unlock()
					d.log.Warn("host: member write is out of its datatype's range, not sent",
						"tag", name, "metric", b.Metric, "member", b.Member, "datatype", mo.datatype, "value", plainOf(cv))
					continue
				}
				leaf.Datatype = dt
			}
			if i, merged := at[b.Metric]; merged {
				if t, ok := metrics[i].Value.(*sparkplug.Template); ok && t != nil {
					setTemplateMember(t, mo, leaf)
					sent = append(sent, name)
					continue
				}
			}
			root := &sparkplug.Template{TemplateRef: mo.refs[0]}
			setTemplateMember(root, mo, leaf)
			at[b.Metric] = len(metrics)
			metrics = append(metrics, sparkplug.Metric{
				Name:      b.Metric,
				Datatype:  spb.DataType_Template,
				Timestamp: uint64(time.Now().UnixMilli()),
				Value:     root,
			})
			sent = append(sent, name)
			continue
		}

		ref := ""
		if _, isType := d.defs[b.Type]; isType {
			ref = b.Type
		}
		m, err := sparkplug.MetricFromValue(b.Metric, iv, ref)
		if err != nil {
			d.log.Warn("host: encode write failed", "tag", name, "metric", b.Metric, "error", err)
			continue
		}
		// A struct output whose type has array members goes out WITHOUT
		// them: array writes are not supported, and a partial template is
		// legal — the edge keeps the arrays it has. Each stripped member is
		// counted and logged once, never sent mangled or dropped unsaid.
		if pruned, arrays := sparkplug.WithoutArrays(b.Metric, m); len(arrays) > 0 {
			m = pruned
			d.mu.Lock()
			d.stats.WritesRefused += uint64(len(arrays))
			d.warnOnceLocked("arraywrite:"+name,
				"host: struct write sent without its array members — array writes are not supported",
				"tag", name, "metric", b.Metric, "members", strings.Join(arrays, ", "))
			d.mu.Unlock()
		}
		m.Timestamp = uint64(time.Now().UnixMilli())
		at[b.Metric] = len(metrics)
		metrics = append(metrics, m)
		sent = append(sent, name)
	}
	return metrics, sent
}

// setTemplateMember inserts a leaf metric at mo's member path inside a
// template tree, creating the intermediate partial templates the path needs
// and reusing any that are already there. Each level carries its own
// TemplateRef, which is what makes the result a well-formed Sparkplug
// template instance rather than an anonymous bag of metrics.
func setTemplateMember(root *sparkplug.Template, mo memberOut, leaf sparkplug.Metric) {
	cur := root
	for i := 0; i < len(mo.path)-1; i++ {
		seg := mo.path[i]
		var next *sparkplug.Template
		for j := range cur.Metrics {
			if cur.Metrics[j].Name != seg {
				continue
			}
			if t, ok := cur.Metrics[j].Value.(*sparkplug.Template); ok && t != nil {
				next = t
			}
			break
		}
		if next == nil {
			next = &sparkplug.Template{TemplateRef: mo.refs[i+1]}
			cur.Metrics = append(cur.Metrics, sparkplug.Metric{
				Name:     seg,
				Datatype: spb.DataType_Template,
				Value:    next,
			})
		}
		cur = next
	}
	for j := range cur.Metrics {
		if cur.Metrics[j].Name == leaf.Name {
			cur.Metrics[j] = leaf
			return
		}
	}
	cur.Metrics = append(cur.Metrics, leaf)
}

// markWritten records that a value reached the node: it is both the last
// thing the runtime handed us for this tag and what we now believe the site
// holds, so neither a re-scan nor a re-write of the same value commands
// again.
func (d *Driver) markWritten(name string, v any) {
	d.wmu.Lock()
	d.initWriteMapsLocked()
	d.remote[name] = v
	d.settleLocked(name, v)
	kick := false
	if d.byName[name].Command && !mut("command_owed") {
		// A both: command went out, once. A newer one the runtime handed
		// meanwhile is in pending already; the value alone owes nothing.
		d.wmu.Unlock()
		return
	}
	if lo, ok := d.lastOut[name]; ok && !sameValue(lo, v) {
		// The program moved the tag while this command was in flight
		// (#940): v reached the site, but the program wants lo. Keep lo
		// as the program's value and owe it, unless a newer one is
		// pending already.
		if _, newer := d.pending[name]; !newer {
			d.pending[name] = lo
			kick = true
		}
	} else {
		d.lastOut[name] = v
	}
	defer func() {
		if kick {
			d.kickWriter()
		}
	}()
	// A command that went out supersedes one parked for the same tag. A
	// newer write to a dark device is parked in its place instead, so this
	// is a safety net for a write that raced the device's birth.
	if b, ok := d.byName[name]; ok {
		delete(d.queued[b.Node], name)
	}
	d.wmu.Unlock()
}

// flushRebirthTags sends the queued <site>__Rebirth writes and leaves every
// other write queued: the whole of flushWrites for a passive host.
func (d *Driver) flushRebirthTags() {
	d.wmu.Lock()
	work := map[string]any{}
	for name, v := range d.pending {
		if _, ok := d.rebirthTags[name]; ok {
			work[name] = v
			delete(d.pending, name)
		}
	}
	d.wmu.Unlock()
	for name, v := range work {
		d.writeRebirthTag(name, v)
	}
}

// writeRebirthTag handles one <site>__Rebirth write: a rising edge is an
// operator-forced rebirth. Change suppression upstream (WriteOutputs) means
// only transitions get here, so "value is true" *is* the rising edge.
func (d *Driver) writeRebirthTag(name string, v any) {
	if truthy(v) {
		if group, ok := d.groupFor(d.rebirthTags[name]); ok {
			if err := d.publishRebirth(group, d.rebirthTags[name]); err == nil {
				d.countRebirth()
			}
		}
	}
	d.markWritten(name, v)
}

// maxQueuedPerNode bounds the dark-site queue. It is one value per TAG — a
// second write to the same setpoint replaces the first — so 256 is "every
// writable output a site plausibly has", not a burst budget. Past it the
// write is dropped and counted: a node with more than 256 distinct commands
// outstanding is a runaway program, not an operator.
const maxQueuedPerNode = 256

// queueOffline parks the writes whose destination node is dark, one wmu
// acquisition for the whole batch, and reports how many had to be dropped
// because the node's queue is full. Only the LATEST value per tag survives:
// an operator who moves a setpoint twice while the site is down commanded it
// once, to the second value.
func (d *Driver) queueOffline(hold map[string]map[string]any, gen uint64) uint64 {
	var dropped uint64
	var full []string
	var parked uint64
	requeued := false
	defer func() {
		if requeued {
			d.kickWriter()
		}
	}()

	d.wmu.Lock()
	if d.termGen.Load() != gen && !mut("old_term_kept") {
		// A term move since the flush took this work: none of it parks
		// (a later birth would publish an earlier leadership's command).
		d.wmu.Unlock()
		return 0
	}
	if d.queued == nil {
		d.queued = map[string]map[string]any{}
	}
	for node, tags := range hold {
		q := d.queued[node]
		if q == nil {
			q = map[string]any{}
			d.queued[node] = q
		}
		for name, v := range tags {
			if lo, ok := d.lastOut[name]; ok && !sameValue(lo, v) {
				// Superseded while this flush was in flight (#940): park
				// nothing for it. The program's value is owed instead,
				// unless it is pending already or the site holds it.
				_, newer := d.pending[name]
				held, known := d.remote[name]
				if !newer && !(known && sameValue(held, lo)) {
					d.pending[name] = lo
					requeued = true
				}
				continue
			}
			if _, replacing := q[name]; !replacing && len(q) >= maxQueuedPerNode {
				dropped++
				full = append(full, name)
				continue
			}
			if mut("clock_from_park") {
				d.restampLocked(name)
			}
			q[name] = v
			parked++
		}
	}
	d.wmu.Unlock()

	if parked > 0 {
		d.mu.Lock()
		d.stats.WriteQueued += parked
		d.mu.Unlock()
		d.log.Debug("host: queued writes for a dark node", "writes", parked, "nodes", len(hold))
	}
	for _, name := range full {
		d.log.Warn("host: dropping write; the node's queue is full",
			"tag", name, "limit", maxQueuedPerNode)
	}
	return dropped
}

// releaseQueued delivers the commands parked for one edge node, now that it
// has birthed. A dark device's command waits for that device's DBIRTH as
// well (see reachable): the NBIRTH comes first and darks every device until
// its own birth, and only the DBIRTH says what the device holds. It is called from the inbound
// path with NEITHER lock held —
// the same discipline flushAdopts documents, and for the same reason: wmu and
// d.mu are never nested in this package.
//
// It must run AFTER adoption (flushAdopts), because adoption is what settles
// the question the queue cannot answer for itself: the operator asked for a
// value while the site was dark, and the site has now told us what it holds.
// If they agree the command has already happened — drop it silently. If they
// differ it goes out, once. A queued write whose tag has been moved again
// since is superseded by the newer value already in pending.
func (d *Driver) releaseQueued(edge string) {
	d.wmu.Lock()
	waiting := len(d.queued[edge])
	d.wmu.Unlock()
	if waiting == 0 {
		return
	}
	devices, online := d.onlineDevices(edge)
	if !online {
		return
	}

	d.wmu.Lock()
	d.initWriteMapsLocked()
	q := d.queued[edge]
	sent, settled := 0, 0
	for name, v := range q {
		if deviceDark(devices, d.byName[name].Device) {
			continue // stays parked until this device's DBIRTH
		}
		delete(q, name)
		if _, newer := d.pending[name]; newer {
			continue // a later scan already queued this tag; that value wins
		}
		if prev, ok := d.remote[name]; ok && sameValue(prev, v) {
			settled++ // the site came back already holding it
			d.settleLocked(name, v)
			continue
		}
		d.pending[name] = v
		sent++
	}
	if len(q) == 0 {
		delete(d.queued, edge)
	}
	d.wmu.Unlock()

	if sent > 0 {
		d.log.Info("host: delivering commands queued while the node was dark",
			"node", edge, "commands", sent, "alreadyHeld", settled)
		d.kickWriter()
	}
}

// queuedDepths is how many commands are parked per edge node, for Status. It
// takes wmu alone — Status gathers it before touching d.mu, so the two locks
// stay unnested.
func (d *Driver) queuedDepths() map[string]int {
	d.wmu.Lock()
	defer d.wmu.Unlock()
	if len(d.queued) == 0 {
		return nil
	}
	out := make(map[string]int, len(d.queued))
	for node, q := range d.queued {
		if len(q) > 0 {
			out[node] = len(q)
		}
	}
	return out
}

// hasPending reports whether any command is queued.
func (d *Driver) hasPending() bool {
	d.wmu.Lock()
	defer d.wmu.Unlock()
	return len(d.pending) > 0
}

// flushForgets drains forgetQ: the host can no longer vouch for what the
// sites it names hold, so their outputs' remote values go. A command the
// program then writes is owed again, even one equal to what the host last
// sent: a site that died or reborn may hold anything (#940). It runs with
// neither lock held, like flushAdopts.
func (d *Driver) flushForgets() {
	d.mu.Lock()
	q := d.forgetQ
	d.forgetQ = nil
	d.mu.Unlock()
	if len(q) == 0 {
		return
	}
	d.wmu.Lock()
	for _, f := range q {
		for name, b := range d.byName {
			if b.Node == f.node && (f.all || b.Device == f.device) {
				delete(d.remote, name)
			}
		}
	}
	d.wmu.Unlock()
}

// testHookAfterSwap, when set (by tests), runs in flushWrites right after
// it takes the pending commands, before they are parked or published.
var testHookAfterSwap atomic.Pointer[func()]

// testHookPublish, when set (by tests), runs as publishCommand begins: a
// non-nil error fails the publish, as a lost broker would.
var testHookPublish atomic.Pointer[func() error]

// flushAdopts applies the member-output baselines the state machine queued
// while it held d.mu: the live value of a member IS what the site holds, so a
// later operator write of that same value is a no-op and a write of anything
// else goes out once. It must be called with NEITHER lock held: wmu and d.mu
// are never nested anywhere in this package, and this is the one path that
// crosses from the state machine's lock into the writer's, so it drains under
// d.mu, releases, and only then takes wmu.
//
// A tag with a command already queued is skipped: the operator's intent is
// newer than the birth that raced it.
func (d *Driver) flushAdopts() {
	d.mu.Lock()
	q := d.adoptQ
	d.adoptQ = nil
	d.mu.Unlock()
	if len(q) == 0 {
		return
	}
	d.wmu.Lock()
	d.initWriteMapsLocked()
	for _, a := range q {
		if _, queued := d.pending[a.name]; queued {
			continue
		}
		d.remote[a.name] = a.value
	}
	d.wmu.Unlock()
}

// reachable reports whether a command for this node (device "") or device
// can be delivered now: the node is online and the device is not dark. A
// device is dark once the host has seen it and it is not online: a DDEATH,
// its node's death, or a node rebirth before its DBIRTH. A device the host
// has never seen is not dark (the host cannot tell it apart from one that
// is not there), so its command goes out with the node's. releaseQueued
// applies the same rule. Takes d.mu alone.
func (d *Driver) reachable(edge, device string) bool {
	devices, online := d.onlineDevices(edge)
	return online && !deviceDark(devices, device)
}

// deviceDark is reachable's device half, over onlineDevices' map.
func deviceDark(devices map[string]bool, device string) bool {
	on, seen := devices[device]
	return device != "" && seen && !on
}

// onlineDevices reports whether an edge node is online and, if it is, which
// of its devices are. Takes d.mu alone.
func (d *Driver) onlineDevices(edge string) (map[string]bool, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for k, ns := range d.nodes {
		if k.EdgeNode != edge {
			continue
		}
		if ns == nil || !ns.online {
			return nil, false
		}
		devs := make(map[string]bool, len(ns.devices))
		for id, dev := range ns.devices {
			devs[id] = dev.online
		}
		return devs, true
	}
	return nil, false
}

// fitsDatatype says whether v survives being sent as dt: an integer within
// the datatype's width (signed or not), a REAL within a Float's range (an
// infinity or a NaN is itself). Other datatypes take any value of their
// kind.
func fitsDatatype(dt spb.DataType, v ir.Value) bool {
	switch v.Kind {
	case ir.TypeInt, ir.TypeTime:
		n := v.I
		switch dt {
		case spb.DataType_Int8:
			return n >= math.MinInt8 && n <= math.MaxInt8
		case spb.DataType_Int16:
			return n >= math.MinInt16 && n <= math.MaxInt16
		case spb.DataType_Int32:
			return n >= math.MinInt32 && n <= math.MaxInt32
		case spb.DataType_UInt8:
			return n >= 0 && n <= math.MaxUint8
		case spb.DataType_UInt16:
			return n >= 0 && n <= math.MaxUint16
		case spb.DataType_UInt32:
			return n >= 0 && n <= math.MaxUint32
		case spb.DataType_UInt64:
			return n >= 0
		}
	case ir.TypeReal:
		if dt == spb.DataType_Float {
			return math.IsInf(v.F, 0) || math.IsNaN(v.F) || math.Abs(v.F) <= math.MaxFloat32
		}
	}
	return true
}

// plainOf is v for a log line.
func plainOf(v ir.Value) any {
	switch v.Kind {
	case ir.TypeInt, ir.TypeTime:
		return v.I
	case ir.TypeReal:
		return v.F
	case ir.TypeBool:
		return v.B
	}
	return v.S
}
