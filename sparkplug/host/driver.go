// driver.go is the io.Driver surface of the Sparkplug host application:
// construction (New, Option), the read/write seam the runtime scans against,
// and the Start/Stop lifecycle. The transport itself lives in mqtt.go.
//
// New NEVER dials. buildDriver runs inside `naut check` and
// `naut build`, i.e. in CI with no broker, so everything that can fail on
// bad configuration fails here, offline, and the connection is Start's job —
// the same split eip makes.
//
// OWNED BY B3. Shared types live in types.go.

package host

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"os"
	"strings"
	"time"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/sparkplug"
)

// Configuration defaults, from docs/design/sparkplug-host.md §1.
const (
	defaultKeepalive       = 30 * time.Second
	defaultReorderTimeout  = 5 * time.Second
	defaultCommandInterval = 100 * time.Millisecond
	defaultStateForm       = "3.0"
	clientIDPrefix         = "nautilus-host-"
)

// AcceptWithin is how long the runtime holds a struct wiring both: command
// to a Sparkplug edge in flight (runtime.MemberDef.AcceptWithin, #1458 slice
// 14c): three coalesce windows, and never under three seconds, so the edge
// has its round trip. commandInterval is Config.CommandInterval (zero is the
// default). The project sets the hold from here, the host its give-up
// (CommandGiveUp), so the two cannot drift apart.
func AcceptWithin(commandInterval time.Duration) time.Duration {
	if commandInterval <= 0 {
		commandInterval = defaultCommandInterval
	}
	return max(3*time.Second, 3*commandInterval)
}

// CommandGiveUp is how long after it was handed a both: command the host
// may still publish it; past it the command is dropped, never sent. It is
// at most AcceptWithin less one coalesce window, so the runtime's hold,
// which runs from the start of the scan that handed the command (a moment
// before the host is handed it), outlasts the host's last chance to send it
// by at least a coalesce window: the hold never ends while the command may
// still go out.
func CommandGiveUp(commandInterval time.Duration) time.Duration {
	if commandInterval <= 0 {
		commandInterval = defaultCommandInterval
	}
	return max(time.Second, 2*commandInterval)
}

// commandWriteTimeout bounds each publish of a host that carries struct
// wiring both: commands (paho's write timeout: the hand-off to its writer
// and the socket write each): a command whose publish starts by
// CommandGiveUp is on the wire, or failed with its session, two of these
// later, inside the runtime's hold. A stalled connection is torn down
// rather than delivering the command after the runtime refused it. Bytes
// the kernel has already taken are beyond it.
func commandWriteTimeout(commandInterval time.Duration) time.Duration {
	return (AcceptWithin(commandInterval) - CommandGiveUp(commandInterval)) / 4
}

// writeTimeout is the session's publish bound: commandWriteTimeout for a
// host with a Command binding, none (paho's own) for any other, whose
// behaviour is as before.
func (d *Driver) writeTimeout() time.Duration {
	for _, b := range d.byName {
		if b.Command && !mut("command_write_unbounded") {
			return commandWriteTimeout(d.cfg.CommandInterval)
		}
	}
	return 0
}

// Recognised StateForm values: the Sparkplug 3.0 retained JSON certificate,
// the legacy 2.x retained "ONLINE"/"OFFLINE" text, or both (nautilus's own
// edge subscribes to both — primaryhost.go).
const (
	StateForm30   = "3.0"
	StateForm2x   = "2.x"
	StateFormBoth = "both"
)

// Option configures New.
type Option func(*Driver)

// WithLogger sets the structured logger, overriding Config.Log.
func WithLogger(l *slog.Logger) Option {
	return func(d *Driver) {
		if l != nil {
			d.log = l
		}
	}
}

// WithDiscovery sets the policy for metrics seen on the wire but absent from
// the manifest: DiscoveryLog (default), DiscoveryIgnore or DiscoveryStrict.
// An unrecognised mode is rejected by New.
func WithDiscovery(mode string) Option {
	return func(d *Driver) { d.discovery = mode }
}

// New builds the host driver from a manifest and a connection config. It
// validates both and builds every index the scan path needs, but does not
// touch the network — call Start for that.
func New(m Manifest, cfg Config, opts ...Option) (*Driver, error) {
	if cfg.BrokerURL == "" {
		return nil, fmt.Errorf("host: BrokerURL is required (tcp://host:1883)")
	}
	if cfg.HostID == "" {
		return nil, fmt.Errorf("host: HostID is required (the STATE topic spBv1.0/STATE/<host-id>)")
	}
	if cfg.Keepalive <= 0 {
		cfg.Keepalive = defaultKeepalive
	}
	if cfg.ReorderTimeout <= 0 {
		cfg.ReorderTimeout = defaultReorderTimeout
	}
	if cfg.CommandInterval <= 0 {
		cfg.CommandInterval = defaultCommandInterval
	}
	if cfg.CommandMaxAge <= 0 {
		cfg.CommandMaxAge = defaultCommandMaxAge
	}
	if cfg.StateForm == "" {
		cfg.StateForm = defaultStateForm
	}
	switch cfg.StateForm {
	case StateForm30, StateForm2x, StateFormBoth:
	default:
		return nil, fmt.Errorf("host: unknown state-form %q (want %q, %q or %q)",
			cfg.StateForm, StateForm30, StateForm2x, StateFormBoth)
	}
	if cfg.ClientID == "" {
		cfg.ClientID = clientIDPrefix + cfg.HostID
	}
	// RebirthOnStart defaults to true; NoRebirthOnStart is the opt-out (a
	// Config literal cannot distinguish "unset" from "off").
	cfg.RebirthOnStart = cfg.RebirthOnStart || !cfg.NoRebirthOnStart
	if cfg.NoRebirthRequests {
		cfg.RebirthOnStart = false // no request of any kind, start included
	}

	log := cfg.Log
	if log == nil {
		log = slog.Default()
	}

	d := &Driver{
		cfg:         cfg,
		manifest:    m,
		log:         log,
		discovery:   DiscoveryLog,
		defs:        map[string]*ir.StructDef{},
		byName:      map[string]Binding{},
		byMetric:    map[metricKey]Binding{},
		members:     map[string]memberOut{},
		memberOf:    map[metricKey][]string{},
		nodeCfg:     map[string]Node{},
		rebirthTags: map[string]string{},
		nodes:       map[nodeKey]*nodeState{},
		values:      nio.Values{},
		unknown:     map[metricKey]*discovery{},
		pending:     map[string]any{},
		lastOut:     map[string]any{},
		remote:      map[string]any{},
		queued:      map[string]map[string]any{},
		// A driver is born un-baselined: the first output snapshot it is
		// handed describes the world, it does not command it.
		baseline: true,
		wkick:    make(chan struct{}, 1),
		rebirths: make(chan nodeKey, 256),
	}
	for _, o := range opts {
		o(d)
	}
	switch d.discovery {
	case DiscoveryLog, DiscoveryIgnore, DiscoveryStrict:
	default:
		return nil, fmt.Errorf("host: unknown discovery mode %q (want %q, %q or %q)",
			d.discovery, DiscoveryLog, DiscoveryIgnore, DiscoveryStrict)
	}

	// buildIndexes runs Manifest.Validate itself — which is also where the
	// reserved "Node Control/Rebirth" binding is rejected — and then fills
	// defs/inputs/byName/byMetric/nodeCfg and the synthesized companion tag
	// sets, rebirthTags among them.
	if err := d.buildIndexes(); err != nil {
		return nil, err
	}
	d.groups = resolveGroups(cfg, m)
	d.buildInputSources()
	d.initValues()
	// The state machine asks for rebirths from inside paho's ordered message
	// goroutine, under d.mu — hand it a non-blocking enqueue, never the wire.
	d.onRebirthNeeded = d.enqueueRebirth

	return d, nil
}

// resolveGroups picks the groups to subscribe: the explicit list, else the
// manifest's own group, else the "+" wildcard (consume everything).
func resolveGroups(cfg Config, m Manifest) []string {
	if len(cfg.GroupIDs) > 0 {
		return append([]string(nil), cfg.GroupIDs...)
	}
	if m.Group != "" {
		return []string{m.Group}
	}
	return []string{"+"}
}

// ── lifecycle ────────────────────────────────────────────────────────────

// Start launches the connection loop and the outbound command writer. It
// returns immediately; Status reports what happened.
func (d *Driver) Start(ctx context.Context) {
	ctx, d.cancel = context.WithCancel(ctx)
	d.done = make(chan struct{})
	d.mu.Lock()
	d.started = true
	d.mu.Unlock()
	d.armBaseline()
	go d.run(ctx)
}

// Stop publishes the STATE death certificate and only then tears the
// connection down: the TCK requires the host's own death publish before
// both clean and unclean teardown (design §2). The DISCONNECT happens in
// run's session cleanup, after the context is cancelled, so the death
// PUBLISH is on the stream before the DISCONNECT either way.
//
// Stop waits for the broker to acknowledge the death for at most
// stopDeathWait (#942). A broker that has not by then is hung; Stop
// disconnects anyway, so a stop fits a supervisor's budget, and the broker
// fires the will (the same offline certificate) once it notices the
// session gone, within its keepalive. On a broker that answers, nothing
// changes: the death is acknowledged within milliseconds.
func (d *Driver) Stop() {
	if d.cancel == nil {
		return
	}
	d.gateMu.Lock()
	d.stopping = true
	d.gateMu.Unlock()
	died := make(chan struct{})
	go func() {
		defer close(died)
		d.publishStateDeath()
	}()
	select {
	case <-died:
	case <-time.After(stopDeathWait):
		d.deathAbandoned.Store(true)
		d.log.Warn("host: the broker did not take the STATE death certificate; disconnecting anyway (it fires the will)",
			"broker", sparkplug.ShownBrokerURL(d.cfg.BrokerURL), "waited", stopDeathWait)
	}
	d.cancel()
	<-d.done
}

// SetWriteGate installs the redundancy leadership gate (#325). `naut run`
// calls it with the elector's IsLeader when — and only when — the manifest
// has a `redundancy:` section, directly or through io.Multi. A single host
// never gets one and stays its own leader, exactly as before.
//
// The gate means what it means for every other driver (modbus, the hw
// command queues): while it is false no command leaves the driver, and
// queued commands stay queued. For a Sparkplug host it also decides who is
// the Primary Host Application, because that is what STATE declares:
//
//   - a standby connects WITHOUT a STATE will and never publishes STATE, so
//     it consumes the group without claiming to be its primary host;
//   - on promotion the session is rebuilt with the will and the new leader
//     publishes STATE online (serve notices within leaderPoll);
//   - on demotion the outgoing leader stops commanding at once (every
//     NCMD/DCMD is gated live), publishes its STATE death certificate as
//     Sparkplug requires of a host that disconnects on purpose, and
//     reconnects as a standby.
//
// The replicas share a host-id (one manifest) but must not share an MQTT
// client ID, so a gated driver suffixes its client ID with the replica's
// identity: POD_NAME, the identity the elector writes into the lease, or
// the hostname outside a cluster.
func (d *Driver) SetWriteGate(gate func() bool) {
	d.gateMu.Lock()
	defer d.gateMu.Unlock()
	d.writeGate = gate
	if gate != nil && d.replicaID == "" {
		d.replicaID = replicaIdentity()
	}
}

// SetSendGate installs a pair's gate with its term (io.SendGated, design
// §3.4): commands held across a closed gate (#943), or parked for a dark
// site, are dropped when this replica finds itself leading under another
// term than the one they were computed in (it lost the lease and won it
// again), never published then (termMoved).
func (d *Driver) SetSendGate(g nio.SendGate) {
	d.gateMu.Lock()
	d.sendGate = g
	d.gateMu.Unlock()
}

var _ nio.SendGated = (*Driver)(nil)

// termMoved looks at the pair's gate: true when it is open under another
// term of the lease than the last look saw (the first term seen is only
// recorded). Without a send gate it is always false.
func (d *Driver) termMoved() bool {
	d.gateMu.Lock()
	g := d.sendGate
	d.gateMu.Unlock()
	if g == nil {
		return false
	}
	open, _, term := g()
	if !open || term == 0 {
		return false
	}
	prev := d.leaseTerm.Load()
	if prev == 0 {
		d.leaseTerm.CompareAndSwap(0, term)
		return false
	}
	if prev == term || mut("old_term_kept") {
		return false
	}
	d.leaseTerm.Store(term)
	return true
}

// dropEarlierTerm forgets every command held or parked under the earlier
// term, and what the program last handed over as a command, so the push
// answering the takeover (the runtime hands every output over) is judged
// afresh against what the edge reports. What was never sent keeps its age
// (commandage.go): handed over again, it is the old command. A value never
// commanded at all (the baseline, or a both: leaf's) stays as it was, so
// handing it over again is no change: a Run TRUE a start rightly did not
// send is not sent after a lease blip either. A __Rebirth still unsent (no
// session, not the leader) is forgotten too: it has no age, and handed over
// again it would otherwise be no change, so it would never be requested.
// Logged once. Takes wmu.
func (d *Driver) dropEarlierTerm() {
	d.wmu.Lock()
	d.termGen.Add(1)
	n := len(d.pending)
	for _, q := range d.queued {
		n += len(q)
	}
	for name := range d.pending {
		if _, rebirth := d.rebirthTags[name]; rebirth && !mut("term_loses_rebirth") {
			delete(d.lastOut, name)
		}
	}
	clear(d.pending)
	clear(d.cmdAt)
	clear(d.queued)
	for name := range d.lastOut {
		if _, asked := d.ages.asked[name]; asked || mut("term_forgets_baseline") {
			delete(d.lastOut, name)
		}
	}
	d.wmu.Unlock()
	if n > 0 {
		d.log.Warn("host: commands from an earlier leadership dropped: this host lost the lease and won it again, and nothing computed under the earlier one is published", "count", n)
	}
}

// PlainWriteGate marks the write gate as naut run's liveness gate
// (io.PlainGated), closed while the scans are hung, in a project without
// redundancy:. It stops commands (NCMD/DCMD) and nothing else: this host
// stays the primary host, STATE stays as it is, and the client ID stays
// the configured one (maintainer's decision, #943). Commands written while
// it is closed are held as under a leadership gate and the latest goes out
// when it reopens.
func (d *Driver) PlainWriteGate() {
	d.gateMu.Lock()
	defer d.gateMu.Unlock()
	d.plainGate = true
	d.replicaID = "" // not a replica: SetWriteGate set it for a leadership gate
}

var _ nio.PlainGated = (*Driver)(nil)

// replicaIdentity is this replica's name among its peers: POD_NAME (what
// `naut run` hands the elector), else the hostname.
func replicaIdentity() string {
	if id := os.Getenv("POD_NAME"); id != "" {
		return id
	}
	h, _ := os.Hostname()
	return h
}

var _ interface{ SetWriteGate(func() bool) } = (*Driver)(nil)

// ── io.Driver ────────────────────────────────────────────────────────────

// ReadInputs returns the whole snapshot — offline nodes included, with
// __Online=false. Once Start has been called it never errors: Sparkplug's
// last value *is* the value, so a death holds values rather than clearing
// them, and quality rides on the synthesized companion tags. Data metrics
// stay absent from the delivery until first seen; the runtime holds them at
// their init: or zero meanwhile (a protocol input, runtime.TagDef.Comms) and
// Quality says NotConnected.
//
// Before Start it errors like eip, so a project wired up but never started
// fails loudly rather than scanning zeros.
func (d *Driver) ReadInputs() (nio.Values, error) {
	d.mu.Lock()
	started := d.started
	d.mu.Unlock()
	if !started {
		return nil, fmt.Errorf("host: not connected yet")
	}
	return d.snapshot(), nil
}

// ReadInputsInto is ReadInputs without the per-scan allocation: the runtime
// hands back the same map every scan and the driver refills it in place
// (io.BatchReader). A fleet host serves hundreds of UDT-shaped inputs, and
// re-allocating that map ten times a second is garbage for a key set that
// never changes.
//
// SAME DELIVERY, SAME SEMANTICS as ReadInputs — before Start it errors with
// the identical "host: not connected yet", offline nodes are still in the
// snapshot with __Online=false, and a data metric not yet seen is still
// absent (the tag store holds its seed). dst is left holding exactly what
// the driver holds, never a stale leftover.
//
// It deliberately carries no `var _ nio.BatchReader = (*Driver)(nil)`
// assertion: the interface lives on the runtime branch, and the runtime picks
// the method up by type assertion at scan time whether or not this package
// names it.
func (d *Driver) ReadInputsInto(dst nio.Values) error {
	d.mu.Lock()
	started := d.started
	d.mu.Unlock()
	if !started {
		return fmt.Errorf("host: not connected yet")
	}
	if dst == nil {
		return fmt.Errorf("host: ReadInputsInto needs a non-nil map to fill")
	}
	d.snapshotInto(dst)
	return nil
}

// WriteOutputs queues changed values for the command writer.
//
// OUTPUTS ARE COMMANDS; AN UNCHANGED OUTPUT SINCE START IS NOT A COMMAND.
// The runtime rebuilds and hands us *ALL* outputs on every call it makes, and
// an output tag's value before anyone writes it is its init: — the zero of
// its type by default. So "the driver was handed a value" is emphatically not
// "the operator asked for it", and change detection is ours.
//
// How OFTEN the runtime calls is not our business and must not be: the older
// contract called every scan, the current one calls on the first scan, when
// an output tag CHANGED, after a failed write and after a leadership takeover
// (runtime.Options.AlwaysWriteOutputs restores per-scan calls). Both are
// correct here, because the rules below are stated over the values we are
// handed rather than over the cadence we are handed them at — the one place
// that ever assumed "every scan" was the offline-write re-raise, which is now
// a per-node queue instead (see flushWrites).
//
// The rules:
//
//  1. BASELINE. The first snapshot after Start is recorded into lastOut and
//     published to NOBODY: it is the state of the world at t=0, not a set of
//     commands. A reconnect does not re-arm it (see connect) — lastOut tracks
//     the runtime's tags, not the session, so it survives one intact and
//     there is nothing to replay. Without the baseline the host's first
//     scan writes every writable output's init back to every site that is
//     already online: for a member binding that is a partial template full of
//     zeros, and the edge merges it member by member, wiping RAWMIN, HHSP,
//     MTN.OILSP and every other commissioned setpoint in the writable globs.
//  2. CHANGE. Thereafter a value that equals lastOut is not a command and
//     produces nothing. Only a value an operator or a program actually moved
//     goes further, or one an operator wrote again at the value it holds,
//     which the runtime names through ForgetOutput: that one is a new
//     command, whatever lastOut and the node hold.
//  3. REDUNDANCY. A changed value the node is already known to hold — we
//     published it, or its birth/data reported it (adoptMembersLocked) — is
//     accounted for but not sent.
//  4. DARKNESS IS NOT REFUSAL. A change bound for a node that is offline is
//     accounted for here like any other and parked by the writer until the
//     node births (flushWrites → queueOffline → releaseQueued). It is
//     delivered once, when the site comes back, unless the site's own birth
//     already reports that value.
//  5. NOW OR NEVER. A command not sent within Config.CommandMaxAge of being
//     handed over, whatever held it, expires (commandage.go). Its value
//     stays in lastOut, so only a change commands again.
//
// Two kinds of name land here: writable manifest bindings (→ NCMD/DCMD) and
// the synthesized <site>__Rebirth outputs (rising edge → NCMD Rebirth).
// Anything else is ignored — the runtime hands us exactly the Outputs list it
// was configured with, but a hand-wired driver may not.
//
// __Rebirth follows the baseline rule like any output: only a rising edge
// (false → true) is a command, and a value already TRUE on the first scan
// is baseline, not an edge, so a __Rebirth held TRUE (or retained) across a
// restart does not rebirth every site each time the controller starts.
func (d *Driver) WriteOutputs(vals nio.Values) error {
	if d.termMoved() {
		d.dropEarlierTerm()
	}
	gone := map[string][]expiredCommand{}
	d.wmu.Lock()
	now := d.commandNow()
	d.initWriteMapsLocked()
	baseline := d.baseline
	d.baseline = false
	changed := false
	for name, v := range vals {
		_, writable := d.byName[name]
		_, isRebirth := d.rebirthTags[name]
		if !writable && !isRebirth {
			continue
		}
		cv := d.canonWrite(name, v)
		if b := d.byName[name]; b.Command {
			// A both: leaf: a value is a command only when the runtime
			// named it one (ForgetOutput), first snapshot or not, whatever
			// lastOut and remote say. The push keeps the leaf in every
			// later snapshot, so anything else would send it again.
			d.lastOut[name] = cv
			if d.fresh[name] {
				delete(d.fresh, name)
				d.pending[name] = cv
				d.cmdAt[name] = time.Now()
				changed = true
			}
			continue
		}
		if d.fresh[name] && isRebirth && !mut("rebirth_rearmed") {
			// A __Rebirth keeps its rule: only a rising edge requests one,
			// so a client that writes TRUE over and over asks once.
			delete(d.fresh, name)
		}
		if d.fresh[name] {
			// Asked for again (ForgetOutput): a new command, with a new
			// age. Forgotten here and not in ForgetOutput, so what is held
			// for the tag keeps its age record until this hand-over
			// withdraws it, and nothing held in between looks like an
			// orphan.
			delete(d.fresh, name)
			delete(d.lastOut, name)
			delete(d.remote, name)
			if !mut("forget_keeps_age") {
				delete(d.ages.asked, name)
			}
		}
		if baseline {
			// Record, never publish. A tag with a command already queued
			// keeps it: that one WAS asked for.
			if _, queued := d.pending[name]; !queued {
				d.lastOut[name] = cv
			}
			continue
		}
		prev, had := d.lastOut[name]
		if had && sameValue(prev, cv) {
			continue // unchanged since the last scan we accounted for
		}
		// The tag moved. Account for it whatever we do next, so the change is
		// detected once rather than every scan from here on.
		d.lastOut[name] = cv
		at := now
		if writable {
			at = d.askLocked(name, cv, had, now)
			if !mut("superseded_kept") {
				// Whatever is still held for the tag, pending or parked for
				// a dark site, is an older value the program has replaced:
				// it must not go out, whatever becomes of this one.
				d.withdrawLocked(name)
			}
		}
		if prev, ok := d.remote[name]; ok && sameValue(prev, cv) {
			// The node already holds it, so nothing is owed: a command
			// still queued for this tag (held by a closed gate or a lost
			// session, or parked for a dark site) is superseded and must
			// not go out later (#940).
			d.withdrawLocked(name)
			d.settleLocked(name, cv)
			continue
		}
		if d.tooOld(at, now) {
			d.expireLocked(name, at, now, gone) // asked for in an earlier leadership
			continue
		}
		if prev, ok := d.pending[name]; ok && sameValue(prev, cv) {
			continue
		}
		d.pending[name] = cv
		changed = true
	}
	d.wmu.Unlock()
	d.logExpired(gone)
	if changed {
		d.kickWriter()
	}
	return nil
}

// withdrawLocked drops every command still queued for name: pending, and
// parked for its node. Caller holds wmu.
func (d *Driver) withdrawLocked(name string) {
	delete(d.pending, name)
	if b, ok := d.byName[name]; ok {
		delete(d.queued[b.Node], name)
	}
}

// requeueLocked puts back the commands a failed publish took out of
// pending, so they go out after the next connect: each one unless a newer
// value is pending, or the program has moved the tag since (lastOut no
// longer holds it), which supersedes it (#940). Caller holds wmu.
//
// gen is the term generation the flush took work under: after a term move
// since, nothing is put back (it is the earlier leadership's).
func (d *Driver) requeueLocked(names []string, work map[string]any, gen uint64) {
	if d.termGen.Load() != gen && !mut("old_term_kept") {
		return
	}
	for _, n := range names {
		if _, exists := d.pending[n]; exists {
			continue
		}
		if d.byName[n].Command && !mut("command_requeued") {
			d.noteCommandDropLocked(n, "its publish failed")
			continue // its one chance was this publish: the runtime retries
		}
		if lo, ok := d.lastOut[n]; ok && !sameValue(lo, work[n]) {
			continue
		}
		if mut("requeue_restamps") {
			d.restampLocked(n)
		}
		d.pending[n] = work[n]
	}
}

// initWriteMapsLocked allocates the three write maps on first use. New fills
// them, but a Driver assembled field by field (state_test.go's newTestDriver)
// does not, and the write path must not care. Caller holds wmu.
func (d *Driver) initWriteMapsLocked() {
	if d.pending == nil {
		d.pending = map[string]any{}
	}
	if d.lastOut == nil {
		d.lastOut = map[string]any{}
	}
	if d.remote == nil {
		d.remote = map[string]any{}
	}
	if d.fresh == nil {
		d.fresh = map[string]bool{}
	}
	if d.cmdAt == nil {
		d.cmdAt = map[string]time.Time{}
	}
}

// ForgetOutput is the driver's io.OutputForgetter: the runtime saying the
// value it hands next for name is a new command. For a Command binding (a
// struct wiring both: leaf) it goes out once. For any other output it is an
// operator's write of the value the tag holds (runtime/rearm.go): the next
// hand-over forgets what the host last sent, what it believes the node
// holds and the old command's age, so the value goes out again with an age
// of its own (WriteOutputs).
func (d *Driver) ForgetOutput(name string) {
	d.wmu.Lock()
	defer d.wmu.Unlock()
	d.initWriteMapsLocked()
	d.fresh[name] = true
	if mut("forget_at_once") && !d.byName[name].Command {
		delete(d.lastOut, name)
		delete(d.remote, name)
		delete(d.ages.asked, name)
	}
}

var _ nio.OutputForgetter = (*Driver)(nil)

// dropCommandsLocked takes every Command binding out of pending: commands
// the host could not send at their one chance (no session, a closed gate,
// a term move), which it never holds for a later one. Caller holds wmu.
func (d *Driver) dropCommandsLocked(why string) {
	for name := range d.pending {
		if d.byName[name].Command && !mut("command_held") {
			d.dropCommandLocked(name, why)
		}
	}
}

// dropCommandLocked drops one both: command, counted and logged: the
// runtime's hold refuses it in its time, or re-arms it when the node comes
// back. Caller holds wmu.
func (d *Driver) dropCommandLocked(name, why string) {
	delete(d.pending, name)
	delete(d.cmdAt, name)
	d.noteCommandDropLocked(name, why)
}

// noteCommandDropLocked counts and logs a both: command that will not be
// sent. It touches nothing pending: a flush drops a command it has taken,
// and a newer one for the same leaf may be pending by then. Caller holds
// wmu.
func (d *Driver) noteCommandDropLocked(name, why string) {
	d.cmdDrops.Add(1)
	d.log.Warn("host: a both: command was not sent; the runtime's in-flight hold decides what happens to it", "tag", name, "reason", why)
}

// armBaseline makes the NEXT WriteOutputs snapshot a baseline rather than a
// set of commands. Start arms it, and nothing else does: lastOut tracks the
// runtime's output tags rather than the broker session, so it survives a
// reconnect intact and a reconnect has nothing to replay (see connect).
func (d *Driver) armBaseline() {
	d.wmu.Lock()
	d.baseline = true
	d.wmu.Unlock()
}

// canonWrite normalizes an output value into the shape it would take on the
// wire, so lastOut/remote/pending always compare like with like: a member
// output is coerced to its template leaf's declared type (the same coercion
// flushWrites applies), everything else becomes a plain ir.Value.
func (d *Driver) canonWrite(name string, v any) any {
	iv, ok := irValueOf(v)
	if !ok {
		return v // unwritable type; flushWrites logs it
	}
	if mo, isMember := d.members[name]; isMember {
		return mo.coerce(iv)
	}
	return iv
}

// coerce is a member write at its leaf's type: an enumerated value the
// runtime hands by name becomes the member's number (a name the
// enumeration lacks stays a string, which the encoder refuses).
func (mo memberOut) coerce(iv ir.Value) ir.Value {
	if mo.enum != nil && iv.Kind == ir.TypeString {
		n, ok := mo.enum[strings.ToUpper(iv.S)]
		if !ok || mut("enum_by_name_lost") {
			return iv
		}
		iv = ir.IntVal(n)
	}
	return ir.CoerceValue(iv, mo.leaf)
}

// kickWriter opens the coalesce window without blocking.
func (d *Driver) kickWriter() {
	select {
	case d.wkick <- struct{}{}:
	default:
	}
}

// RequestRebirth publishes NCMD Node Control/Rebirth to one manifest edge
// node, synchronously. It is the operator/API path; the state machine's own
// gap recovery goes through onRebirthNeeded instead.
func (d *Driver) RequestRebirth(edge string) error {
	group, ok := d.groupFor(edge)
	if !ok {
		return fmt.Errorf("host: unknown edge node %q (not in the manifest)", edge)
	}
	if err := d.publishRebirth(group, edge); err != nil {
		return err
	}
	d.countRebirth()
	return nil
}

// enqueueRebirth is the non-blocking half: safe to call under d.mu and from
// paho's message goroutine.
func (d *Driver) enqueueRebirth(group, edge string) {
	select {
	case d.rebirths <- nodeKey{Group: group, EdgeNode: edge}:
	default:
		d.log.Warn("host: rebirth queue full; dropping request", "group", group, "node", edge)
	}
}

// groupFor resolves an edge node's group. Manifest nodes all live under the
// manifest's group; the resolved subscription list is the fallback for a
// driver built from a group-less manifest.
func (d *Driver) groupFor(edge string) (string, bool) {
	if _, ok := d.nodeCfg[edge]; !ok {
		return "", false
	}
	if d.manifest.Group != "" {
		return d.manifest.Group, true
	}
	if len(d.groups) > 0 && d.groups[0] != "+" {
		return d.groups[0], true
	}
	return "", false
}

// ── value helpers ────────────────────────────────────────────────────────

// sameValue compares two queued write values for on-change suppression. It is
// the host's copy of eip's equalValue: the runtime hands compound tags across
// as ir.Value and scalars as plain Go values, so both shapes must compare.
func sameValue(a, b any) bool {
	av, aok := a.(ir.Value)
	bv, bok := b.(ir.Value)
	if aok != bok {
		return false
	}
	if !aok {
		return a == b
	}
	return irEqual(av, bv)
}

func irEqual(a, b ir.Value) bool {
	if a.Kind != b.Kind {
		return false
	}
	switch a.Kind {
	case ir.TypeStruct:
		if len(a.Fld) != len(b.Fld) {
			return false
		}
		for i := range a.Fld {
			if !irEqual(a.Fld[i], b.Fld[i]) {
				return false
			}
		}
		return true
	case ir.TypeArray:
		if len(a.Arr) != len(b.Arr) {
			return false
		}
		for i := range a.Arr {
			if !irEqual(a.Arr[i], b.Arr[i]) {
				return false
			}
		}
		return true
	case ir.TypeBool:
		return a.B == b.B
	case ir.TypeReal:
		// NaN is the same value as NaN here: a command is "the same" when
		// sending it again would change nothing. Without this a NaN marked
		// written was owed again, and re-sent every CommandInterval
		// forever (#940).
		return a.F == b.F || (math.IsNaN(a.F) && math.IsNaN(b.F))
	case ir.TypeInt, ir.TypeTime:
		return a.I == b.I
	case ir.TypeString:
		return a.S == b.S
	}
	return false
}

// irValueOf normalizes whatever the runtime handed us into an ir.Value, which
// is what sparkplug.MetricFromValue speaks.
func irValueOf(v any) (ir.Value, bool) {
	switch x := v.(type) {
	case ir.Value:
		return x, true
	case bool:
		return ir.BoolVal(x), true
	case int64:
		return ir.IntVal(x), true
	case int:
		return ir.IntVal(int64(x)), true
	case int32:
		return ir.IntVal(int64(x)), true
	case float64:
		return ir.RealVal(x), true
	case float32:
		return ir.RealVal(float64(x)), true
	case string:
		return ir.StringVal(x), true
	}
	return ir.Value{}, false
}

// truthy reads a rebirth output tag's value as a bool.
func truthy(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case ir.Value:
		return x.Kind == ir.TypeBool && x.B
	}
	return false
}
