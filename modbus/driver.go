// driver.go is the io.Driver surface of the Modbus TCP driver: construction
// (New, Option), the read/write seam the runtime scans against, and the
// Start/Stop lifecycle. One goroutine per source, one TCP connection,
// requests strictly sequential; the wire layer is tcp.go, the value codec
// encode.go, and the block-read schedule plan.go.
//
// New NEVER dials. buildDriver runs inside `naut check` and
// `naut build`, i.e. in CI with no device in sight, so everything that
// can fail on bad configuration fails here, offline, and the connection is
// Start's job — the same split eip and sparkplug/host make.
package modbus

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"path"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/joyautomation/nautilus/internal/fence"
	nio "github.com/joyautomation/nautilus/io"
)

// Defaults per source, from docs/design/modbus.md §1–2.
const (
	defaultScanRate = time.Second
	defaultTimeout  = 3 * time.Second
	defaultRetryMin = time.Second
	defaultRetryMax = 60 * time.Second
)

// exceptionsToPark is how many CONSECUTIVE exception responses on one block
// park that block for one backoff period (brief §2): the first exception
// already marks the block's tags Bad, and parking stops a permanently
// illegal address from burning a request slot every cycle.
const exceptionsToPark = 3

// suffixOnline names the driver-synthesized per-source companion:
// "<source>__Online" is a BOOL input that is true while the device answers:
// the guard a program reads before trusting the source's tags, exactly like
// sparkplug/host's "<site>__Online" (issue #539). It starts false and goes
// true on the first answer on a connection, not on the TCP dial. An answer
// is a reply, or an exception other than the gateway ones: 0x02 (illegal
// data address) is the device talking about one bad span, which per-tag
// quality already reports. Gateway exceptions 0x0A (path unavailable) and
// 0x0B (target failed to respond) mean nobody answered. The source goes
// offline, still connected to the gateway, once every block's latest read
// got one AND the last gatewayMissesToOffline requests in a row did (one
// RS-485 timeout behind a gateway is not an outage).
//
// For a polled source only reads decide: a write's answer may come from the
// gateway itself, or from a keep-alive that answers while the reads do not.
// A source with nothing polled goes by its writes instead: with a rewrite:
// binding it waits for the first re-assert's answer; without one there is
// nothing to ask until the program commands it, so it is online on connect
// (a program that gates its commands on __Online would otherwise never
// send one). A lost connection or a parked source is offline.
const suffixOnline = "__Online"

// suffixOutages names the second per-source companion: "<source>__Outages"
// is a DINT input counting the times __Online has fallen from true to false
// since the driver started. Since __Online goes true only on an answer, the
// first connect is not an outage, and neither is starting offline or a
// connection the device never answered on; Stop is not one either. A
// gateway whose field device stops answering is one. A program compares it
// with last scan's value to latch an outage it might otherwise miss between
// scans (issue #449; optommp and plcnext deliver the same name).
const suffixOutages = "__Outages"

// gatewayMissesToOffline is how many gateway no-answers in a row, with no
// answer between them, a source needs before it goes offline: a single
// RS-485 timeout or CRC error behind a gateway is noise, not an outage.
const gatewayMissesToOffline = 3

// gatewayNoAnswer reports a gateway exception that means the device behind
// the gateway did not answer: 0x0A gateway path unavailable, 0x0B gateway
// target device failed to respond.
func gatewayNoAnswer(err error) bool {
	var exc ExceptionError
	return errors.As(err, &exc) && (exc.Code == 0x0A || exc.Code == 0x0B)
}

// writeNotRun reports an exception to a write that says the write did not
// run, so the value is sent again with the next WriteOutputs (see wroteOK):
// a gateway no-answer (0x0A, 0x0B) or 0x06 server device busy. Not 0x04
// server device failure: the write may have partly run.
func writeNotRun(err error) bool {
	var exc ExceptionError
	return gatewayNoAnswer(err) || (errors.As(err, &exc) && exc.Code == 0x06)
}

// OnlineTagName is the source's synthesized BOOL companion tag name — shared
// with the generator so tags/modbus.yaml declares exactly what the driver
// delivers.
func (s Source) OnlineTagName() string { return s.ID + suffixOnline }

// OutagesTagName is the source's synthesized DINT outage counter tag name.
func (s Source) OutagesTagName() string { return s.ID + suffixOutages }

// Option configures New.
type Option func(*Driver)

// WithScanRate sets the default scan class's poll interval (default 1s).
// This is the I/O update rate, independent of the runtime's program scan
// interval — the same split a PLC makes between I/O update and logic scan.
func WithScanRate(r time.Duration) Option { return func(d *Driver) { d.scanRate = r } }

// WithScanClass defines (or redefines) a scan class and its poll interval.
// The default class exists implicitly; NoPoll cannot be given a rate.
func WithScanClass(name string, rate time.Duration) Option {
	return func(d *Driver) { d.classRates[name] = rate }
}

// WithTagClass assigns tags to a scan class by glob patterns matched against
// the binding's nautilus name (eip's rule; modbus has no device path worth
// globbing). Assignments live in the driver constructor — not the generated
// manifest — so re-running `naut modbus import` never erases polling
// policy. Later assignments override earlier ones.
func WithTagClass(class string, patterns ...string) Option {
	return func(d *Driver) {
		d.assignments = append(d.assignments, classAssignment{class: class, patterns: patterns})
	}
}

// WithBlockGap sets the block-coalescing gap tolerance in registers/coils:
// how many unaddressed addresses one read may span to avoid a second
// round-trip. 0 never bridges a hole — the escape hatch for devices that
// fault a read touching an unimplemented register (brief §9 risk 4).
// Default DefaultBlockGap.
func WithBlockGap(n int) Option { return func(d *Driver) { d.gap = n } }

// WithLogger sets the structured logger.
func WithLogger(l *slog.Logger) Option {
	return func(d *Driver) {
		if l != nil {
			d.log = l
		}
	}
}

// WithDialer substitutes the TCP dial — tests hand the driver an in-process
// slave, or a recording wrapper that asserts what hits the wire.
func WithDialer(dial func(ctx context.Context, addr string) (net.Conn, error)) Option {
	return func(d *Driver) { d.dial = dial }
}

// classAssignment maps glob patterns to a scan class, applied in option
// order (the last matching assignment wins).
type classAssignment struct {
	class    string
	patterns []string
}

// Driver polls a set of Modbus TCP sources and implements io.Driver,
// io.BatchReader and io.QualityReporter. Each source owns a background
// goroutine: dial → prime every block → poll per scan class → reconnect
// with backoff on transport errors. ReadInputs never blocks on the network;
// it merges the latest per-source snapshots. WriteOutputs enqueues changed
// values per source; each source's loop pushes them to its device (latest
// value wins per tag).
type Driver struct {
	fence.CutLabel
	manifest Manifest
	plan     Plan
	scanRate time.Duration
	gap      int
	log      *slog.Logger
	dial     func(ctx context.Context, addr string) (net.Conn, error)
	// openLine, when set, makes every link a Modbus RTU serial line over
	// what it returns (rtu.go). Tests set it; a source's Serial: opens the
	// real port (serial.go).
	openLine func(ctx context.Context, addr string) (serialLine, error)

	classRates  map[string]time.Duration
	assignments []classAssignment

	// srcMu guards the source set against ReplaceSource (#706): sources,
	// bySource, enables, plan and manifest. Readers (the scan's read and
	// write, health, quality, connections) take it shared.
	srcMu    sync.RWMutex
	replMu   sync.Mutex // serializes ReplaceSource, start to finish
	sources  []*source
	bySource map[string]*source
	// byName routes writable bindings; enables routes the Enable command
	// tags (a source's Enable tag is a synthesized OUTPUT name: the runtime
	// hands its value to WriteOutputs, and the driver parks or wakes the
	// source instead of writing a register).
	enables map[string][]*source

	inputs  []string // polled bindings + __Online/__Outages companions, sorted
	outputs []string // writable bindings + enable tags, sorted

	// gateMu guards writeGate; the gate itself is read on every write and
	// every rewrite fire. Nil means always open (standalone, no redundancy).
	gateMu    sync.Mutex
	writeGate func() bool
	// gateShut is true from the first look that finds the gate closed to
	// the first that finds it open again (see gateOpen); sawShut stays true
	// once any look has found it closed: this replica has been a standby,
	// so it has no start-up baseline (#606). wanted is the request
	// OutputsWanted answers: set when a command was forgotten.
	gateShut atomic.Bool
	sawShut  atomic.Bool
	wanted   atomic.Bool
	// turnMu serializes the gate's transitions (see gateOpen): a looker
	// that finds the gate reopened while another is still forgetting waits
	// for the forget instead of reading the previous term's written.
	turnMu sync.Mutex
	// leaseTerm is the lease's term the last open look saw (0: none yet,
	// or no pair). A look that finds the gate open under another term
	// treats it as a reopen, closed between two looks or not: the lease
	// was lost and won again, and nothing queued before may go (#1040).
	leaseTerm atomic.Uint64
	// reopens counts forgetWritten: a flush that took its queue before a
	// reopen sends none of it after (the reopen forgot it as the previous
	// leadership's), as eip's term does (#1040 review).
	reopens atomic.Uint64
	// sendGate is a pair's gate with its send budget (SetSendGate): when
	// installed it is the gate every look reads, and each request gets the
	// budget as its deadline (design §3.4).
	sendGate nio.SendGate

	// baseline is armed by Start: the first WriteOutputs snapshot after it
	// describes the world, it does not command it (sparkplug-host's rule).
	// Bindings with Rewrite > 0 are the exception — their baseline value IS
	// queued, because a keep-alive word must be written on connect. A look
	// that finds the write gate closed disarms it (see SetWriteGate).
	wmu      sync.Mutex
	baseline bool
	// holdBaseline (under wmu): the baseline only records (a held swap,
	// io.BaselineHolder) instead of deciding against the device.
	holdBaseline bool

	// scanAware: BeginScan has been called, so a runtime drives this
	// driver and a push is computed from the inputs its scan read. Without
	// one (a harness or tool writing outputs directly) nothing says which
	// reads a push was computed from, and the baseline decides at the read
	// itself, as before BeginScan (#1123).
	scanAware atomic.Bool

	started atomic.Bool
	// inputsOK is InputsReady's sticky answer: once every source had its
	// first attempt, true for the life of the driver.
	inputsOK atomic.Bool
	reads    atomic.Uint64 // successful block reads
	writes   atomic.Uint64 // successful device writes
	errs     atomic.Uint64 // transport errors + exceptions + refused writes

	cancel context.CancelFunc
	runCtx context.Context // Start's, which every source loop's derives from
	wg     sync.WaitGroup
	// lifeMu orders startSource against Stop: no loop is added to wg once
	// Stop has begun waiting on it.
	lifeMu  sync.Mutex
	stopped bool

	// links is one connection per device address (link.go, #1531), made
	// on first use and kept for the life of the driver.
	linkMu sync.Mutex
	links  map[string]*hostLink
}

// outBinding is one writable binding with its source resolved.
type outBinding struct {
	src *source
	b   TagBinding
	f   Format
	// readable: a poll block reads the binding back, so the start-up
	// baseline can compare with what the device holds (#1123). NoPoll and
	// WriteOnly bindings are not.
	readable bool
}

// source is one Modbus TCP endpoint's runtime state. Its loop goroutine is
// the only writer of conn state; mu guards what other goroutines read
// (snapshot, health) and write (pending, enabled).
type source struct {
	cfg Source
	// explicitTimeout: the manifest set cfg.Timeout (WriteTimeouts).
	explicitTimeout bool
	blocks          []*blockRun

	mu       sync.Mutex
	snapshot nio.Values // decoded values, held across disconnects
	online   bool       // the device answers (see suffixOnline)
	outages  int64      // online → offline transitions since New
	answered bool       // the device answered on the current connection (resets backoff)
	gwFailed int        // blocks whose latest read got a gateway no-answer (0x0A/0x0B)
	gwMisses int        // gateway no-answers in a row since the last answer
	state    string     // parked | connecting | connected | error
	sinceMs  int64
	lastErr  error
	retries  uint64
	excs     uint64
	// dropped counts the event commands dropped at a reconnect (Event).
	dropped uint64
	rttMs   float64 // EWMA of request round-trip
	enabled bool
	held    bool // ReplaceOptions.Held: never started, its tags Bad

	// pending is the last-value write queue (tag name → desired value),
	// held across disconnects and flushed on reconnect. written is the last
	// value handed over per output tag — the on-change reference and what
	// the rewrite loop re-asserts.
	pending map[string]any
	written map[string]any
	// undecided holds the start-up baseline's outputs whose coil or register
	// the device has not answered yet: the program's first value, decided
	// against what the device holds at the first live read (#1123).
	undecided map[string]any
	// devRead is what the device last answered for each readable output on
	// the current connection (cleared when it drops): a value is only ever
	// decided against a live read.
	devRead map[string]devValue
	// scanRead is what BeginScan froze for the scan in progress: the
	// outputs whose live read (or, for one that cannot be read, a live
	// source) reached this scan's input read. The baseline decides only
	// against it, and only on a push from that scan (#1123).
	scanRead map[string]devValue
	// recording: devRead is being filled (until the start-up baseline has
	// nothing left to decide). Under mu.
	recording bool
	rewrites  []*rewriteRun
	// stuck is, per tag, a command whose write did not run (0x0A, 0x0B,
	// 0x06) and has not landed since: its retry backoff and how many
	// times it was tried (see wroteOK). Touched only by the source loop,
	// under mu.
	stuck map[string]*stuckWrite
	// safe is the takeover hold's safe values (WriteSafe, hold.go) this
	// source's device has not yet confirmed, under mu.
	safe map[string]any

	// outputs are this source's writable binding names, so WriteOutputs
	// can queue a source's share of a snapshot under one hold of mu.
	outputs []string
	// byName is this source's writable bindings, by tag: the loop encodes
	// its writes with its own, so a source replaced while its loop winds
	// down still writes only what it was built with (#706).
	byName map[string]outBinding

	// cancel stops this source's loop alone; done closes when it has
	// returned (ReplaceSource). Both are set under the driver's lifeMu,
	// and stay nil for a source whose loop never started.
	cancel context.CancelFunc
	done   chan struct{}

	// baseline (under mu): the source's next share of an output snapshot
	// is recorded, not sent, like the driver's start-up baseline. Set by
	// ReplaceSource with ReplaceOptions.HoldOutputs; the next WriteOutputs
	// clears it, gate open or not (a takeover's push is a command).
	baseline bool
	// observe, when set, is told what the next share of an output snapshot
	// queued (ReplaceOptions.Observe), then cleared. Under mu.
	observe func(FirstShare)

	// kick wakes the loop: a queued write, an enable flip, a stop.
	kick chan struct{}

	// settled: the source's first attempt is over, whichever way it went
	// (a dial that failed, or the first round of reads on a connection,
	// answered or not). InputsReady's per-source fact; never cleared.
	settled atomic.Bool

	// link is the connection the source shares with the others at its
	// address (linkOf); dialSeen is how many of its failed dials the
	// source has been told of (under the link's mu).
	link     atomic.Pointer[hostLink]
	dialSeen uint64
	// probeAt/probeBack pace a source that is offline by no-answer on a
	// shared link: only its first due block is polled, once per backoff
	// (RetryMin doubling to RetryMax, reset on an answer). probeAt is the
	// loop's; probeBack is under mu.
	probeAt   time.Time
	probeBack time.Duration
	// suspect: on a shared link, the source's last connection ended with
	// it not answering (offline by no-answer, or its fenced write reset
	// the link). On the next it reads before it writes, and its writes
	// wait until it answers (holding), so a silent unit's keep-alive does
	// not reset everyone's connection again at every reconnect.
	suspect atomic.Bool
}

// stuckWrite is one tag's command that did not run. Until retryAt the
// value stays in written, so an unchanged push does not send it again;
// at retryAt the source loop forgets it and asks for the outputs (see
// releaseStuck). retryAt is zero once released, and always for a rewrite:
// binding, whose own re-assert is its retry.
type stuckWrite struct {
	value    any       // the value the write that did not run carried
	attempts int       // writes of this tag that did not run, in a row
	retryAt  time.Time // when the unchanged command may be asked for again
}

// blockRun is one plan block plus its schedule and exception state. Owned by
// the source loop except bad, which Quality reads under mu.
type blockRun struct {
	Block
	rate time.Duration
	next time.Time

	excCount    int       // consecutive exceptions
	parkedUntil time.Time // exception parking (excCount ≥ exceptionsToPark)
	bad         bool      // tags Bad while true (guarded by source.mu)
	gwFail      bool      // latest read got a gateway no-answer (guarded by source.mu)
	live        bool      // the device answered a read of it on this connection (guarded by source.mu)
	landed      time.Time // when a read of it last landed (guarded by source.mu)
	// clean: its last read timed out Blind on a shared link, so the next is
	// resent only when nothing is outstanding (turnClean). The loop's.
	clean bool
}

// rewriteRun schedules one Rewrite binding's re-assert (brief §4.1).
type rewriteRun struct {
	name   string
	period time.Duration
	next   time.Time
}

// New builds the driver: validates the manifest, computes the block-read
// plan, resolves scan classes, and synthesizes the per-source companions.
// It NEVER dials — call Start to begin polling.
func New(m Manifest, opts ...Option) (*Driver, error) {
	d := &Driver{
		manifest:   m,
		scanRate:   defaultScanRate,
		gap:        -1, // BuildPlan maps negative to DefaultBlockGap
		log:        slog.Default(),
		classRates: map[string]time.Duration{},
		bySource:   map[string]*source{},
		enables:    map[string][]*source{},
		baseline:   true,
	}
	for _, o := range opts {
		o(d)
	}
	if d.dial == nil {
		d.dial = func(ctx context.Context, addr string) (net.Conn, error) {
			var nd net.Dialer
			return nd.DialContext(ctx, "tcp", addr)
		}
	}

	// Tag-class assignments rewrite the effective scan class BEFORE the
	// plan is built, so the plan's (source, table, class) grouping is the
	// one that will actually poll.
	eff := m
	eff.Tags = append([]TagBinding(nil), m.Tags...)
	for i := range eff.Tags {
		for _, a := range d.assignments {
			for _, p := range a.patterns {
				if ok, _ := path.Match(p, eff.Tags[i].Name); ok {
					eff.Tags[i].ScanClass = a.class
					break
				}
			}
		}
	}
	d.manifest = eff

	plan, err := BuildPlan(eff, d.gap)
	if err != nil {
		return nil, err
	}
	d.plan = plan

	if err := d.resolveClasses(); err != nil {
		return nil, err
	}
	if err := d.buildSources(); err != nil {
		return nil, err
	}
	return d, nil
}

// resolveClasses checks every class the plan uses has a positive rate. The
// default class's rate is WithScanRate; NoPoll is reserved.
func (d *Driver) resolveClasses() error {
	if _, ok := d.classRates[DefaultClass]; !ok {
		d.classRates[DefaultClass] = d.scanRate
	}
	if rate, ok := d.classRates[NoPoll]; ok {
		return fmt.Errorf("modbus: scan class %q is reserved and cannot have a rate (%v)", NoPoll, rate)
	}
	for _, a := range d.assignments {
		if a.class == NoPoll {
			continue
		}
		if _, ok := d.classRates[a.class]; !ok {
			return fmt.Errorf("modbus: WithTagClass(%q, ...) references an undefined scan class — add WithScanClass(%q, rate)", a.class, a.class)
		}
	}
	for _, b := range d.plan.Blocks {
		rate, ok := d.classRates[b.Class]
		if !ok {
			return fmt.Errorf("modbus: binding %q names undefined scan class %q — add WithScanClass(%q, rate)", b.Bindings[0].Name, b.Class, b.Class)
		}
		if rate <= 0 {
			return fmt.Errorf("modbus: scan class %q has non-positive rate %v", b.Class, rate)
		}
	}
	return nil
}

// buildSources assembles the per-source runtime state, the write routing,
// the synthesized companion/enable names, and the input/output name lists.
func (d *Driver) buildSources() error {
	bound := make(map[string]bool, len(d.manifest.Tags))
	for _, t := range d.manifest.Tags {
		bound[t.Name] = true
	}

	for _, sc := range d.manifest.Sources {
		s := newSource(sc)
		cfg := s.cfg
		d.sources = append(d.sources, s)
		d.bySource[cfg.ID] = s

		// The companions are names the driver owns; a binding that claims
		// one would collide with the delivery (sparkplug/host's
		// claimCompanion).
		for _, name := range [...]string{cfg.OnlineTagName(), cfg.OutagesTagName()} {
			if bound[name] {
				return fmt.Errorf("modbus: source %s: companion tag %q collides with a binding of the same name", cfg.ID, name)
			}
			d.inputs = append(d.inputs, name)
		}

		if cfg.Enable != "" {
			if bound[cfg.Enable] {
				return fmt.Errorf("modbus: source %s: enable tag %q collides with a binding of the same name", cfg.ID, cfg.Enable)
			}
			d.enables[cfg.Enable] = append(d.enables[cfg.Enable], s)
		}
	}

	for _, blk := range d.plan.Blocks {
		d.bySource[blk.Source].addBlock(blk, d.classRates[blk.Class])
		for _, t := range blk.Bindings {
			d.inputs = append(d.inputs, t.Name)
		}
	}

	for _, t := range d.manifest.Tags {
		if !t.Writable {
			continue
		}
		d.bySource[t.Source].addOutput(t)
		d.outputs = append(d.outputs, t.Name)
	}
	for name := range d.enables {
		d.outputs = append(d.outputs, name)
	}
	sort.Strings(d.inputs)
	sort.Strings(d.outputs)
	return nil
}

// newSource is one source's runtime state before its blocks and outputs.
func newSource(cfg Source) *source {
	explicit := cfg.Timeout > 0
	if cfg.Timeout <= 0 {
		cfg.Timeout = defaultTimeout
	}
	if cfg.RetryMin <= 0 {
		cfg.RetryMin = defaultRetryMin
	}
	if cfg.RetryMax <= 0 {
		cfg.RetryMax = defaultRetryMax
	}
	return &source{
		cfg:             cfg,
		explicitTimeout: explicit,
		snapshot:        nio.Values{},
		state:           "connecting",
		enabled:         true,
		pending:         map[string]any{},
		written:         map[string]any{},
		undecided:       map[string]any{},
		devRead:         map[string]devValue{},
		scanRead:        map[string]devValue{},
		recording:       true,
		stuck:           map[string]*stuckWrite{},
		byName:          map[string]outBinding{},
		kick:            make(chan struct{}, 1),
	}
}

// polls reports whether one of the source's blocks reads the tag. Blocks are
// added before outputs.
func (s *source) polls(name string) bool {
	for _, br := range s.blocks {
		for _, t := range br.Bindings {
			if t.Name == name {
				return true
			}
		}
	}
	return false
}

func (s *source) addBlock(blk Block, rate time.Duration) {
	s.blocks = append(s.blocks, &blockRun{Block: blk, rate: rate})
}

// addOutput adds a writable binding (Validate has vetted its format).
func (s *source) addOutput(t TagBinding) {
	f, _ := t.format()
	s.byName[t.Name] = outBinding{src: s, b: t, f: f, readable: s.polls(t.Name)}
	s.outputs = append(s.outputs, t.Name)
	if t.Rewrite > 0 {
		s.rewrites = append(s.rewrites, &rewriteRun{name: t.Name, period: t.Rewrite})
	}
}

// SetWriteGate installs the write gate WriteOutputs, the rewrite loop and
// the flush consult: commands leave the driver only while gate() is true.
// A command queued while the gate was open, during an outage or put back
// by a broken flush, is dropped if the gate has closed by the time it
// would go out, and so is the rest of a flush the gate closes partway
// through.
//
// WHILE THE GATE IS CLOSED, NOTHING THIS DRIVER SENT IS TRUSTED TO STILL
// BE THERE (#600): another replica may lead and write the same registers.
// So when the gate reopens, every output goes out once more with the
// program's value, changed or not, and a rewrite: binding re-asserts
// nothing until it has: the first look that finds the gate open again
// forgets every written value and asks the runtime for the outputs
// (OutputsWanted), and the push that answers is what fills written again.
// Every reader of written looks first, so none can see the previous
// term's values once the gate is back. A command the gate dropped is
// forgotten and asked for the same way. The runtime pushes on a
// redundancy takeover anyway; the request is what makes a gate that
// reopens without one (logic healthy again) push too.
//
// A REPLICA THAT HAS BEEN A STANDBY HAS NO BASELINE (#606): the first
// look that finds the gate closed disarms the start-up baseline, so the
// first push once the gate opens commands every output, as a hot-standby
// PLC's new primary drives its outputs at once. A plain start that never
// saw the gate closed keeps the baseline.
//
// A func cannot say it changed, so the driver sees the gate close and
// reopen by looking at it (gateOpen): on every WriteOutputs, flush and
// rewrite fire, on every wake of a connected source's loop (at least once
// a second), on every connect attempt and before the on-connect
// re-assert. A gate that closes and reopens between two looks is not
// seen: one shorter than about a second while a source is connected, up
// to RetryMax (60 s by default) while every source is down, and without
// bound while every source is parked. The project wires the gate to
// redundancy leadership (leader.Elector.IsLeader), and a "logic healthy"
// signal can be composed into the same func.
//
// A FALSE GATE STOPS RE-ASSERTS BY DESIGN: a device whose keep-alive word
// (Banner SC10, i550 control word, an IO-Link master's Modbus watchdog)
// goes quiet trips its own fail-safe — which is exactly what must happen
// when this replica is not the leader or its logic is faulted, instead of a
// hung controller masking the fault by refreshing a stale command
// (brief §9 risks 1 and 3). Reads are unaffected: quality and __Online keep
// reporting.
func (d *Driver) SetWriteGate(gate func() bool) {
	d.gateMu.Lock()
	d.writeGate = gate
	d.gateMu.Unlock()
}

// SetSendGate installs a pair's gate with its send budget (io.SendGated,
// design §3.4): read immediately before every write request, which gets
// the budget as its deadline; a request still unanswered at its deadline
// resets the socket (SO_LINGER 0) so nothing queued leaves late.
func (d *Driver) SetSendGate(g nio.SendGate) {
	d.gateMu.Lock()
	d.sendGate = g
	d.gateMu.Unlock()
}

var _ nio.SendGated = (*Driver)(nil)

// RequestTimeout is source id's request timeout as the driver runs it (the
// manifest's, or the default); 0 for an unknown source.
func (d *Driver) RequestTimeout(id string) time.Duration {
	if s, ok := d.bySource[id]; ok {
		return s.cfg.Timeout
	}
	return 0
}

// WriteTimeouts is each source with a writable binding whose manifest sets
// a request timeout, with that timeout: naut check compares it with a
// redundant pair's send budget (design §3.4). A write on a pair is cut at
// its send deadline whatever the timeout; only one the manifest sets is
// reported, since a default is nothing the operator chose.
func (d *Driver) WriteTimeouts() map[string]time.Duration {
	out := map[string]time.Duration{}
	for _, s := range d.sources {
		if len(s.byName) > 0 && s.explicitTimeout {
			out[s.cfg.ID] = s.cfg.Timeout
		}
	}
	return out
}

// PlainWriteGate marks this driver's write gate as only a gate
// (io.PlainGated): open, it acts as with none. naut run gives it one in a
// project without redundancy too, open while the scans are live (#625).
func (d *Driver) PlainWriteGate() {}

var _ nio.PlainGated = (*Driver)(nil)

// gateOpen reports whether commands may leave the driver right now. Every
// call is also a look at the gate (see SetWriteGate): a look that finds it
// closed disarms the start-up baseline, and the first look that finds it
// open again forgets every written value and asks for the outputs.
// Forgetting at the reopen, not at the close, also covers a push that
// raced the close and recorded a value after it. Callers do not hold any
// source's mu or wmu.
func (d *Driver) gateOpen() bool {
	open, _, _ := d.look()
	return open
}

// look is gateOpen with the send budget (negative: no deadline) and the
// lease's term the same read of the gate gave (io.SendGate), for a look
// made right before a request.
func (d *Driver) look() (bool, time.Duration, uint64) {
	d.gateMu.Lock()
	gate, send := d.writeGate, d.sendGate
	d.gateMu.Unlock()
	if gate == nil && send == nil {
		return true, -1, 0
	}
	open, budget, term := false, time.Duration(-1), uint64(0)
	if send != nil {
		open, budget, term = send()
	} else {
		open = gate()
	}
	// Steady state is one atomic load. A transition is made under turnMu,
	// and gateShut is cleared only AFTER the forget: a second looker that
	// finds the gate open meanwhile still sees gateShut, waits on turnMu,
	// and so cannot re-assert the previous term's written (#600).
	if open && term != 0 && d.leaseTerm.Load() == 0 {
		d.leaseTerm.CompareAndSwap(0, term) // the first term seen: nothing to forget
	}
	moved := open && term != 0 && d.leaseTerm.Load() != term && !mut("old_term_kept")
	if shut := d.gateShut.Load(); shut == open || moved {
		d.turnMu.Lock()
		switch {
		case !open && !d.gateShut.Load():
			d.gateShut.Store(true)
			d.sawShut.Store(true)
			d.wmu.Lock()
			d.baseline = false // a standby has no baseline (#606)
			d.wmu.Unlock()
		case open && (d.gateShut.Load() || term != 0 && d.leaseTerm.Load() != term && !mut("old_term_kept")):
			d.forgetWritten()
			if term != 0 {
				d.leaseTerm.Store(term)
			}
			d.gateShut.Store(false)
			d.wanted.Store(true)
			d.log.Info("modbus: write gate open again; every output goes out with the next push")
		}
		d.turnMu.Unlock()
	}
	return open, budget, term
}

// flushGenHook, when a test sets it, runs in flushWrites right after the
// reopen generation is read, before the queue is taken.
var flushGenHook func()

// reopenHook, when a test sets it, runs at the start of forgetWritten: the
// window another looker must not slip through, which must still see
// gateShut set while it lasts.
var reopenHook func()

// forgetWritten empties every source's written and pending: no value is
// the on-change reference any more, so the next push sends them all, no
// rewrite: binding has anything to re-assert until it does, and no write
// queued or requeued before the reopen goes out after it (#1040 review).
func (d *Driver) forgetWritten() {
	if reopenHook != nil {
		reopenHook()
	}
	d.reopens.Add(1)
	d.srcMu.RLock()
	defer d.srcMu.RUnlock()
	for _, s := range d.sources {
		s.mu.Lock()
		clear(s.written)
		clear(s.pending) // a requeued write is the previous leadership's too (#1040)
		clear(s.undecided)
		s.mu.Unlock()
	}
}

// OutputsWanted is the driver's io.OutputsRequester: true once after it
// forgot a command (a write that did not run, once its retry backoff is
// over; a command the write gate dropped; the gate reopening), so the
// runtime hands it every output on the next scan.
func (d *Driver) OutputsWanted() bool {
	return d.wanted.Load() && d.wanted.Swap(false)
}

// ── names / classes ──────────────────────────────────────────────────────

// InputNames returns every tag the driver delivers values for: the polled
// bindings plus the synthesized "<source>__Online" and "<source>__Outages"
// companions — for runtime.Options.Inputs. The companions are present from Start even though
// a data tag stays absent until first read, so logic can interlock on
// __Online before the first poll (the sparkplug-host contract).
func (d *Driver) InputNames() []string {
	return append([]string(nil), d.inputs...)
}

// InputType names the IEC type an input delivers, from its binding's
// format — what a manifest tag with no type: that no program declares
// starts at the zero of until the first poll (runtime.TagDef.DriverType):
// BOOL for coils, discretes, bool and bit:N; DINT for an unscaled integer
// format, which is what the driver delivers (int64); REAL for a float
// format or anything scaled. A source's __Online companion is BOOL and its
// __Outages companion DINT. "" for a name the driver does not deliver.
func (d *Driver) InputType(name string) string {
	d.srcMu.RLock()
	defer d.srcMu.RUnlock()
	for _, s := range d.sources {
		switch name {
		case s.cfg.OnlineTagName():
			return "BOOL"
		case s.cfg.OutagesTagName():
			return "DINT"
		}
	}
	for _, t := range d.manifest.Tags {
		if t.Name == name {
			return bindingType(t)
		}
	}
	return ""
}

// bindingType is the IEC type a binding delivers and accepts (see
// InputType); "" for a format that does not parse.
func bindingType(t TagBinding) string {
	f, err := t.format()
	if err != nil {
		return ""
	}
	switch {
	case f.Kind == "bool" || f.Kind == "bit":
		return "BOOL"
	case f.integer() && (t.Scale == 0 || t.Scale == 1) && t.Offset == 0:
		return "DINT"
	default:
		return "REAL"
	}
}

// OutputNames returns the tags the driver accepts writes for: the writable
// bindings plus each source's Enable tag — for runtime.Options.Outputs. An
// Enable tag is a command to the DRIVER (park or wake the source), not a
// register write.
func (d *Driver) OutputNames() []string {
	return append([]string(nil), d.outputs...)
}

// ScanClasses reports the resolved poll groups — for diagnostics and tests.
func (d *Driver) ScanClasses() map[string][]string {
	d.srcMu.RLock()
	defer d.srcMu.RUnlock()
	out := map[string][]string{}
	for _, blk := range d.plan.Blocks {
		for _, t := range blk.Bindings {
			out[blk.Class] = append(out[blk.Class], t.Name)
		}
	}
	for _, names := range out {
		sort.Strings(names)
	}
	return out
}

// Plan returns the computed block-read plan (for `import --plan` and tests).
func (d *Driver) Plan() Plan {
	d.srcMu.RLock()
	defer d.srcMu.RUnlock()
	return d.plan
}

// ── lifecycle ────────────────────────────────────────────────────────────

// Start launches one polling loop per source. It returns immediately; use
// Health to observe connection state.
func (d *Driver) Start(ctx context.Context) {
	d.lifeMu.Lock()
	d.stopped = false // a driver may be started again after Stop
	d.lifeMu.Unlock()
	d.srcMu.Lock()
	defer d.srcMu.Unlock()
	d.runCtx, d.cancel = context.WithCancel(ctx)
	d.wmu.Lock()
	d.baseline = !d.sawShut.Load() // a standby has none (#606)
	d.holdBaseline = false
	for _, s := range d.sources {
		s.mu.Lock()
		s.recording = true // the baseline is armed again: reads count
		s.mu.Unlock()
	}
	d.wmu.Unlock()
	d.started.Store(true)
	for _, s := range d.sources {
		d.startSource(s)
	}
}

// DisarmBaseline makes the next WriteOutputs a command rather than the
// start-up baseline (io.BaselineDisarmer): a driver swapped into a running
// set (#706) starts from the current commands. Call it after Start, which
// arms the baseline.
func (d *Driver) DisarmBaseline() {
	d.wmu.Lock()
	d.baseline = false
	d.wmu.Unlock()
}

// HoldBaseline makes the start-up baseline record and never send, whatever
// the device holds (io.BaselineHolder): a driver swapped in under
// HoldOutputsOnSwap. Call it after Start.
func (d *Driver) HoldBaseline() {
	d.wmu.Lock()
	d.holdBaseline = true
	d.wmu.Unlock()
}

// Started reports whether Start has run (io.StartReporter).
func (d *Driver) Started() bool { return d.started.Load() }

// startSource launches one source's loop under its own cancel, derived
// from Start's context so Stop still ends it. After Stop it does nothing,
// and reports false.
func (d *Driver) startSource(s *source) bool {
	d.lifeMu.Lock()
	defer d.lifeMu.Unlock()
	if d.stopped || s.held {
		return false
	}
	var ctx context.Context
	ctx, s.cancel = context.WithCancel(d.runCtx)
	s.done = make(chan struct{})
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		defer close(s.done)
		d.run(ctx, s)
	}()
	return true
}

// Stop tears every source loop down and waits.
func (d *Driver) Stop() {
	d.lifeMu.Lock()
	d.stopped = true
	d.lifeMu.Unlock()
	if d.cancel != nil {
		d.cancel()
		d.wg.Wait()
	}
}

// ── io.Driver ────────────────────────────────────────────────────────────

// ReadInputs merges the latest per-source snapshots, __Online and
// __Outages companions included. Once Start has been called it never
// errors: a dead source holds its last values (the tag store must never see
// a zero because a cable was pulled) and quality rides on Quality() and the
// companions. A data tag
// never delivered stays absent from the delivery: the runtime holds it at
// its init: or zero (a protocol input, runtime.TagDef.Comms) and Quality
// says NotConnected — __Online is the guard.
//
// Before Start it errors, so a project wired up but never started fails
// loudly rather than scanning zeros.
func (d *Driver) ReadInputs() (nio.Values, error) {
	if !d.started.Load() {
		return nil, fmt.Errorf("modbus: not started yet")
	}
	out := make(nio.Values, len(d.inputs))
	d.snapshotInto(out)
	return out, nil
}

// ReadInputsInto is ReadInputs without the per-scan allocation
// (io.BatchReader): same delivery, same semantics, into the runtime's map.
func (d *Driver) ReadInputsInto(dst nio.Values) error {
	if !d.started.Load() {
		return fmt.Errorf("modbus: not started yet")
	}
	if dst == nil {
		return fmt.Errorf("modbus: ReadInputsInto needs a non-nil map to fill")
	}
	n := d.snapshotInto(dst)
	// dst must describe THIS delivery: drop keys the driver no longer
	// holds. Our key set only grows (values hold across disconnects), so
	// equal sizes prove the sets match — the io.Memory trick.
	if len(dst) != n {
		d.srcMu.RLock()
		defer d.srcMu.RUnlock()
		delivered := make(map[string]bool, n)
		for _, s := range d.sources {
			delivered[s.cfg.OnlineTagName()] = true
			delivered[s.cfg.OutagesTagName()] = true
			s.mu.Lock()
			for k := range s.snapshot {
				delivered[k] = true
			}
			s.mu.Unlock()
		}
		for k := range dst {
			if !delivered[k] {
				delete(dst, k)
			}
		}
	}
	return nil
}

// snapshotInto fills dst with every delivered value plus the companions and
// returns how many keys the driver delivered.
func (d *Driver) snapshotInto(dst nio.Values) int {
	d.srcMu.RLock()
	defer d.srcMu.RUnlock()
	n := 0
	for _, s := range d.sources {
		s.mu.Lock()
		for k, v := range s.snapshot {
			dst[k] = v
			n++
		}
		dst[s.cfg.OnlineTagName()] = s.online
		dst[s.cfg.OutagesTagName()] = s.outages
		n += 2
		s.mu.Unlock()
	}
	return n
}

// WriteOutputs queues changed values for the source loops.
//
// OUTPUTS ARE COMMANDS; AN UNCHANGED OUTPUT SINCE START IS NOT A COMMAND.
// The rules, in order (sparkplug-host's, adapted for keep-alive bindings):
//
//  1. ENABLE tags act immediately, gate or no gate, baseline or no
//     baseline: they command the DRIVER (park/wake a source), not a device.
//  2. GATE. While the write gate is closed (not leader, logic faulted) no
//     device command is queued or recorded — see SetWriteGate: the silence
//     is what trips a device-side watchdog, by design.
//  3. BASELINE. The first snapshot after Start is not a set of commands for
//     an output the device already holds: each output is decided at the
//     first live read of its coil/register (#1123). Equal to the program's
//     value: recorded, nothing sent. Different: one command, so a controller
//     that computes true while the coil holds false drives it. Not read yet:
//     it waits for its first read (never taken as sent). Unreadable (the
//     device refuses the read, NoPoll, WriteOnly): commanded once. EXCEPT
//     bindings with Rewrite > 0: a keep-alive word must be asserted on
//     connect (an SC10 drops its enable otherwise), so their baseline value
//     is queued. A driver that has seen the write gate closed (a standby)
//     has no baseline: its first push commands everything (#606). Under
//     HoldBaseline (a driver swapped in with HoldOutputsOnSwap) the
//     baseline only records.
//  4. CHANGE. Thereafter a value equal to the last handed-over value is not
//     a command. A changed value is queued per source, last value per tag,
//     and held across a disconnect — flushed when the source reconnects,
//     reported as queued writes on the device row.
//
// A source's share of one snapshot is queued under one hold of its lock,
// so the source loop's flush sees all of it or none of it: contiguous
// registers changed in one snapshot go out as one FC16, never split
// across two flushes by a poll that ran mid-snapshot (#592).
func (d *Driver) WriteOutputs(vals nio.Values) error {
	// The gate first, outside srcMu: a look that finds it reopened forgets
	// every source's written (forgetWritten), which takes srcMu itself, and
	// a reader must never re-enter srcMu while ReplaceSource waits for it
	// (#880 review: a takeover during a replace hung the scan).
	open := d.gateOpen()
	d.srcMu.RLock()
	defer d.srcMu.RUnlock()
	kicked := map[*source]bool{}
	for name, v := range vals {
		if srcs, ok := d.enables[name]; ok {
			on, err := toBool(v)
			if err != nil {
				d.log.Warn("modbus: enable tag with non-bool value", "tag", name, "value", v)
				continue
			}
			for _, s := range srcs {
				s.mu.Lock()
				changed := s.enabled != on
				s.enabled = on
				s.mu.Unlock()
				if changed {
					kicked[s] = true
				}
			}
		}
	}

	d.wmu.Lock()
	baseline := d.baseline
	recordOnly := baseline && d.holdBaseline
	d.baseline = false
	d.wmu.Unlock()

	aware := d.scanAware.Load()
	var told []func()
	for _, s := range d.sources {
		s.mu.Lock()
		held := s.baseline
		s.baseline = false
		var share *FirstShare
		if obs := s.observe; obs != nil {
			s.observe = nil
			share = &FirstShare{Queued: map[string]any{}, GateClosed: !open, Parked: !s.enabled}
			told = append(told, func() { obs(*share) })
		}
		if !open {
			s.mu.Unlock()
			continue
		}
		for _, name := range s.outputs {
			v, ok := vals[name]
			if !ok {
				continue
			}
			if _, waiting := s.undecided[name]; waiting {
				// still waiting for a push computed from its live read: the
				// latest value is the one to decide with, baseline push or not
				s.undecided[name] = v
				if dv, live := s.liveReadLocked(name, aware); live && s.decideLocked(name, dv) {
					kicked[s] = true
					if share != nil {
						share.Queued[name] = v
					}
				}
			} else if (held || recordOnly) && HeldAtBaseline(s.byName[name].b) {
				// Record, never send. A tag with a command already
				// queued keeps it: that one WAS asked for.
				if _, queued := s.pending[name]; !queued {
					s.written[name] = v
				}
			} else if baseline && HeldAtBaseline(s.byName[name].b) {
				// Decided against what the device holds, on a push computed
				// from its live read (#1123).
				if _, queued := s.pending[name]; queued {
					continue
				}
				s.undecided[name] = v
				if dv, live := s.liveReadLocked(name, aware); live && s.decideLocked(name, dv) {
					kicked[s] = true
					if share != nil {
						share.Queued[name] = v
					}
				}
			} else if prev, ok := s.written[name]; ok && sameScalar(prev, v) {
				// unchanged since the last value we accounted for
			} else {
				s.written[name] = v
				s.pending[name] = v
				kicked[s] = true
				if share != nil {
					share.Queued[name] = v
				}
			}
		}
		if share != nil {
			for name := range s.undecided {
				share.Undecided = append(share.Undecided, name)
			}
			sort.Strings(share.Undecided)
		}
		s.mu.Unlock()
	}
	for s := range kicked {
		nudge(s.kick)
	}
	for _, f := range told {
		f()
	}
	return nil
}

// devValue is what a poll read of one output's coil or register(s): the raw
// words (or the bit) and the decoded value.
type devValue struct {
	words   []uint16
	decoded any
	// unreadable: the device answered the read without a usable value (a
	// refused span, a value that does not decode): the output is commanded
	// once, as one that cannot be read back.
	unreadable bool
}

// decideLocked settles one undecided output against what the device holds:
// recorded when equal, queued as one command when not (or when the device's
// answer is unusable). Reports whether it queued. Caller holds s.mu.
func (s *source) decideLocked(name string, dv devValue) bool {
	v, ok := s.undecided[name]
	if !ok {
		return false
	}
	delete(s.undecided, name)
	s.written[name] = v
	if !dv.unreadable && s.holds(name, v, dv) {
		return false
	}
	s.pending[name] = v
	return true
}

// holds reports whether the device's read of name is the program's value v.
// Registers are compared as the words the program's value would be written
// as, so scale and rounding cannot make an equal value look different.
func (s *source) holds(name string, v any, dv devValue) bool {
	ob := s.byName[name]
	if ob.b.Table == TableCoil || ob.f.Kind == "bit" {
		on, err := toBool(v)
		got, ok := dv.decoded.(bool)
		return err == nil && ok && on == got
	}
	words, err := encodeRegisters(ob.f, v, s.cfg.WordOrder, s.cfg.ByteOrder, ob.b.Scale, ob.b.Offset)
	if err != nil || len(words) != len(dv.words) {
		return false
	}
	for i := range words {
		if words[i] != dv.words[i] {
			return false
		}
	}
	return true
}

func (s *source) isOutput(name string) bool {
	_, ok := s.byName[name]
	return ok
}

// recordOutputLocked records what a poll read for one output, while the
// start-up baseline still needs it. It decides nothing: the decision is made
// on a push computed from the read (BeginScan). Only with no runtime driving
// the driver (decide) is it decided here, as before BeginScan existed.
func (s *source) recordOutputLocked(name string, dv devValue, decide bool) bool {
	if !s.recording {
		return false
	}
	if _, out := s.byName[name]; !out {
		return false
	}
	s.devRead[name] = dv
	return decide && s.decideLocked(name, dv)
}

// BeginScan is the driver's io.ScanBeginner: the runtime calls it before it
// reads this scan's inputs. What the device has answered by now is delivered
// to that read, so the start-up baseline's outputs are decided only on the
// push that scan makes, never on one computed from init values before the
// first read (#1123). It freezes, per source whose reads are all live, the
// outputs with a read (and those that cannot be read, which are commanded
// once), and asks the runtime for the whole output set when one is waiting.
func (d *Driver) BeginScan() {
	d.scanAware.Store(true)
	d.wmu.Lock()
	armed := d.baseline
	d.wmu.Unlock()
	d.srcMu.RLock()
	defer d.srcMu.RUnlock()
	for _, s := range d.sources {
		s.mu.Lock()
		if !armed && len(s.undecided) == 0 {
			s.recording = false // nothing left to decide: stop recording reads
			clear(s.devRead)
			clear(s.scanRead)
			s.mu.Unlock()
			continue
		}
		clear(s.scanRead)
		if s.liveLocked() {
			for name, dv := range s.devRead {
				s.scanRead[name] = dv
			}
			for name, ob := range s.byName {
				if !ob.readable {
					s.scanRead[name] = devValue{unreadable: true}
				}
			}
			for name := range s.undecided {
				if _, live := s.scanRead[name]; live {
					d.wanted.Store(true) // a waiting output is decidable: push it
					break
				}
			}
		}
		s.mu.Unlock()
	}
}

// nudge wakes a source loop without blocking.
func nudge(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// sameScalar compares two handed-over output values for on-change
// suppression, only ever with ==-safe kinds: modbus tags are scalars, and a
// compound value someone hands anyway must not panic an `any ==` — it just
// always reads as changed and lets the encoder report it.
func sameScalar(a, b any) bool {
	switch x := a.(type) {
	case bool:
		y, ok := b.(bool)
		return ok && x == y
	case float64:
		y, ok := b.(float64)
		return ok && x == y
	case int64:
		y, ok := b.(int64)
		return ok && x == y
	case int:
		y, ok := b.(int)
		return ok && x == y
	case string:
		y, ok := b.(string)
		return ok && x == y
	}
	return false
}

// ── connection / poll loop ───────────────────────────────────────────────

// run is one source's life: parked ⇄ connecting ⇄ connected with 1s→60s
// backoff on dial/IO errors (brief §2). The backoff ladder resets only once
// the device has answered on a connection, not on a successful dial, and
// __Online goes true on that answer too (heardLocked), never on the dial.
func (d *Driver) run(ctx context.Context, s *source) {
	l := d.linkOf(s)
	defer l.detach(s)
	for ctx.Err() == nil {
		d.gateOpen() // a look (see SetWriteGate), on every connect attempt
		if !s.isEnabled() {
			l.detach(s) // a parked source holds no connection open
			s.setState("parked", nil)
			select {
			case <-ctx.Done():
				return
			case <-s.kick:
			}
			continue
		}

		// The link dials once for all its sources, after its backoff, and
		// reports a failed dial to each (link.connect).
		c, err := l.connect(ctx, s)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if errors.Is(err, errKicked) {
				continue // an enable flip should park promptly
			}
			d.errs.Add(1)
			s.mu.Lock()
			s.retries++
			s.mu.Unlock()
			s.setState("error", err)
			s.settled.Store(true) // a failed first attempt counts (InputsReady)
			d.log.Warn("modbus: connect failed", "source", s.cfg.ID, "addr", s.cfg.Addr(), "error", err, "retryIn", l.retryIn())
			continue
		}
		if d.probing(s) {
			s.suspect.Store(true) // it left the last connection not answering
		}
		s.mu.Lock()
		s.answered = false
		s.resetLiveLocked()
		s.gwFailed, s.gwMisses = 0, 0
		for _, br := range s.blocks {
			br.gwFail = false
			br.clean = false
		}
		s.probeAt, s.probeBack = time.Time{}, 0
		if len(s.blocks) == 0 && len(s.rewrites) == 0 {
			// Write-only, nothing re-asserted: nothing to ask the device
			// until the program commands it (see suffixOnline).
			s.online = true
		}
		// The drop is decided here, as the dial has succeeded, not later in
		// prime: a press written after this point is raised while the device
		// is reachable and must go out, even before the state below flips
		// (#1521). "Offline" means before the dial succeeded.
		dropped := dropOfflineEventsLocked(s)
		s.mu.Unlock()
		for _, name := range dropped {
			d.log.Warn("modbus: event command dropped at the reconnect: it was raised while the device could not be reached, and a trigger is never sent late",
				"source", s.cfg.ID, "tag", name)
		}
		s.setState("connected", nil)
		if testHookAfterConnected != nil {
			testHookAfterConnected(s.cfg.ID)
		}
		d.log.Info("modbus: connected", "source", s.cfg.ID, "addr", s.cfg.Addr(), "blocks", len(s.blocks), "linkSources", l.sources.Load())

		// A device that closes a connection it has been idle on (a
		// server-side idle timeout) is not an outage: the link redials on
		// the spot and the source carries on, online and uncounted
		// (linkConn.checkIdle). Only a redial that fails makes it one.
		d.serve(ctx, s, c)
		// serve ends with the link already failed by whatever broke it,
		// or for this source alone (an enable flipped off and on again
		// meanwhile): then the link is the others' still, and stays up.
		alone := l.alive(c.epoch)

		s.mu.Lock()
		// An outage is __Online falling: a connection the device never
		// answered on (a gateway that accepts TCP and stays silent) never
		// went online, so losing it is not one, and neither is the driver
		// stopping.
		s.goOfflineLocked(ctx.Err() == nil)
		s.mu.Unlock()
		if ctx.Err() != nil || !s.isEnabled() {
			continue // shutting down, or parking: no wait, no escalation
		}
		s.setState("error", nil) // lastErr already set by whatever broke it
		// The link waits its backoff before it dials again: a link that
		// broke is a failure like a dial that failed, so a device that
		// accepts TCP and never answers is not re-dialed every Timeout. A
		// link a device answered on starts the ladder over.
		if alone {
			// The link is up: rejoin it after RetryMin, never in a loop.
			d.log.Warn("modbus: source restarting on its connection", "source", s.cfg.ID, "addr", s.cfg.Addr(), "retryIn", s.cfg.RetryMin)
			select {
			case <-ctx.Done():
				return
			case <-time.After(s.cfg.RetryMin):
			case <-s.kick:
			}
			continue
		}
		d.log.Warn("modbus: connection lost", "source", s.cfg.ID, "addr", s.cfg.Addr(), "retryIn", l.retryIn())
	}
}

// idleChecker is the part of a connection that can tell, between
// requests and without sending one, whether the link is still up.
// tcpConn implements it; scripted test conns do not.
type idleChecker interface {
	checkIdle() error
	quietFor() time.Duration
	heldFor() time.Duration
	age() time.Duration
}

// idleCheckEvery is how often serve asks an idle connection whether it is
// still up: the longest a source waits with nothing due before it looks.
// It matters for a source with nothing to poll (write-only bindings, no
// rewrite:), whose loop would otherwise sleep until the next command, and
// for slow scan classes. The check sends nothing to the device (issue #552).
const idleCheckEvery = time.Second

// checkBeforeSendAfter: a request about to go out on a link that has been
// quiet this long is preceded by the idle check, so a connection the
// device closed on its idle timeout since the last check is reconnected
// quietly instead of failing the request (an outage). It costs one
// idlePeek on a healthy link, and only after a quiet spell; a device
// whose idle timeout is at least this long never sees a request on a
// connection it has closed, short of a close inside the peek itself.
const checkBeforeSendAfter = 100 * time.Millisecond

// quietCloseAfter is how long the device must be known to have kept a
// connection (a response, or an idle check that found it up, at least this
// long after the dial) for its clean close to be a quiet reconnect rather
// than an outage. Real idle timeouts are seconds to minutes; a device that
// accepts and hangs up at once (a crash-looping server, a gateway out of
// connection slots) must still go offline and back off. serve checks every
// connection once it is this old, so a close before then is seen promptly.
const quietCloseAfter = 100 * time.Millisecond

// linkKeepAlive is the TCP keepalive on every source connection. A link
// that is cut silently (a pulled cable, a dead switch) sends no FIN, so an
// idle socket would never learn it is gone; keepalive probes are TCP
// segments, not Modbus requests, and after Count unanswered ones the
// kernel fails the socket, which the next idle check reads. A link idle
// for Idle is declared dead Interval×Count later: 5 + 3×3 = 14 s, and the
// source is offline within idleCheckEvery after that (15 s in all).
// Keepalive only runs on a quiet link; a request sent into a dead one
// fails on its Timeout, as before.
var linkKeepAlive = net.KeepAliveConfig{
	Enable:   true,
	Idle:     5 * time.Second,
	Interval: 3 * time.Second,
	Count:    3,
}

// serve polls one connected source until the connection breaks, the source
// is disabled, or ctx ends. On connect: flush the queued writes first (a
// command must not wait behind a full poll cycle), re-assert every Rewrite
// binding that has a value, then prime every block so the snapshot fills
// without waiting a slow class's interval.
func (d *Driver) serve(ctx context.Context, s *source, c conn) {
	if !d.prime(ctx, s, c) {
		return
	}
	d.loop(ctx, s, c)
}

// testHookAfterConnected, when set, runs once the source reports connected
// and before serve primes it: the window in which a press is raised while
// the device is reachable (#1521). Tests only.
var testHookAfterConnected func(sourceID string)

// dropOfflineEventsLocked deletes every event command still queued at a
// connect and returns their names, counted in s.dropped. Such a command was
// raised while the device could not be reached (or its write did not
// complete before the link broke): it is a trigger, and one sent now would
// fire late. Its written value stays, so a re-push of the same value is no
// change and only the binding's next change goes out. A queued FALSE is the
// trigger's release and still goes out: dropping it would leave the device
// asserted. Caller holds s.mu, and calls it at the connect only, before
// anything can queue a command for this connection.
func dropOfflineEventsLocked(s *source) []string {
	var dropped []string
	for _, name := range sortedPending(s) {
		if bs, ok := s.byName[name]; ok && bs.b.Event && !atRest(s.pending[name]) {
			delete(s.pending, name)
			s.dropped++
			dropped = append(dropped, name)
		}
	}
	return dropped
}

// prime is serve's on-connect step: re-assert, flush, read every block.
// False when the connection broke.
func (d *Driver) prime(ctx context.Context, s *source, c conn) bool {
	defer s.settled.Store(true) // the first round is over, read or broken (InputsReady)
	// A source joining a link the others hold looks at it first, as
	// before any request after a quiet spell: the device may have closed
	// it idle, and a request into that would be an outage for every
	// source on it. On a fresh dial it costs nothing.
	if !d.linkUp(ctx, s, c, checkBeforeSendAfter) {
		return false
	}
	// A look at the gate first (see SetWriteGate): one that reopened since
	// the last look forgets written before it is re-asserted, and a closed
	// gate re-asserts nothing (a standby's reconnect queues nothing to drop).
	open := d.gateOpen()
	now := time.Now()
	s.mu.Lock()
	for _, rw := range s.rewrites {
		if v, ok := s.written[rw.name]; ok && open {
			s.pending[rw.name] = v // re-assert after an outage, on the spot
		}
		rw.next = now.Add(rw.period)
	}
	s.mu.Unlock()
	// A suspect source reads first: its writes go only once it answers.
	held := d.holding(s)
	if !held && !d.flushWrites(ctx, s, c) {
		return false
	}
	for _, br := range s.blocks {
		if !d.pollBlock(ctx, s, c, br) {
			return false
		}
		br.next = time.Now().Add(br.rate)
	}
	if held && !d.holding(s) {
		return d.flushWrites(ctx, s, c) // it answered: its writes go
	}
	return true
}

// holding: the source's writes wait, because on a shared link its unit is
// not answering: offline by no-answer (probing), or suspect from its last
// connection and not heard from on this one.
func (d *Driver) holding(s *source) bool {
	if mut("suspect_ignored") {
		return d.probing(s)
	}
	if l := s.link.Load(); l != nil && l.shared() && len(s.blocks) > 0 && s.suspect.Load() {
		return true
	}
	return d.probing(s)
}

// loop is serve's steady state: wait for the next due block, rewrite or
// command, and check the link while nothing is due. It returns when the
// connection is gone (this source saw it break, or the link says another
// did), the source is disabled, or ctx ends.
func (d *Driver) loop(ctx context.Context, s *source, c conn) {
	var lost <-chan struct{}
	if lc, ok := c.(*linkConn); ok {
		lost = lc.lost
	}
	wasHeld := d.holding(s)
	for {
		if ctx.Err() != nil || !s.isEnabled() {
			return
		}
		if held := d.holding(s); wasHeld && !held {
			// Its unit answers again: its writes go, but a press raised
			// while it did not is dropped, as at a reconnect.
			s.mu.Lock()
			dropped := dropOfflineEventsLocked(s)
			s.mu.Unlock()
			for _, name := range dropped {
				d.log.Warn("modbus: event command dropped: it was raised while the device did not answer, and a trigger is never sent late",
					"source", s.cfg.ID, "tag", name)
			}
			wasHeld = false
		} else {
			wasHeld = held
		}
		d.gateOpen() // a look (see SetWriteGate), at least once a second
		wake := time.Hour
		now := time.Now()
		probing := d.probing(s)
		if probing {
			wake = s.probeAt.Sub(now)
		} else {
			for _, br := range s.blocks {
				if until := br.due().Sub(now); until < wake {
					wake = until
				}
			}
		}
		for _, rw := range s.rewrites {
			if until := rw.next.Sub(now); until < wake {
				wake = until
			}
		}
		s.mu.Lock()
		for _, st := range s.stuck {
			if !st.retryAt.IsZero() {
				if until := st.retryAt.Sub(now); until < wake {
					wake = until
				}
			}
		}
		s.mu.Unlock()
		if wake < 0 {
			wake = 0
		}
		idle := wake > idleCheckEvery
		if idle {
			wake = idleCheckEvery // nothing due soon: look at the link meanwhile
		}
		if ic, ok := c.(idleChecker); ok && ic.heldFor() < quietCloseAfter {
			// Not yet known to have been held quietCloseAfter: look as
			// soon as it is that old, so a device that hangs up at once is
			// told apart from one with an idle timeout (see linkUp).
			if until := quietCloseAfter - ic.age(); until < wake {
				wake, idle = max(until, 0), true
			}
		}
		timer := time.NewTimer(wake)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-lost:
			timer.Stop()
			d.linkLost(s, c)
			return
		case <-s.kick:
			timer.Stop()
			if !s.isEnabled() {
				return
			}
			if !d.linkUp(ctx, s, c, checkBeforeSendAfter) {
				return
			}
			if !d.holding(s) && !d.flushWrites(ctx, s, c) {
				return
			}
		case <-timer.C:
			quiet := checkBeforeSendAfter
			if idle {
				quiet = 0 // woke only to look
			}
			if !d.linkUp(ctx, s, c, quiet) {
				return
			}
			now := time.Now()
			d.releaseStuck(s, now)
			for _, rw := range s.rewrites {
				if rw.next.After(now) {
					continue
				}
				rw.next = now.Add(rw.period)
				if !d.gateOpen() {
					continue // a closed gate stops re-asserts, by design
				}
				s.mu.Lock()
				if v, ok := s.written[rw.name]; ok {
					s.pending[rw.name] = v
				}
				s.mu.Unlock()
			}
			// A probing source's writes wait for its probe to be answered:
			// each would spend a Timeout of the others' line, and a fenced
			// one would reset it for everyone.
			if !d.holding(s) && !d.flushWrites(ctx, s, c) {
				return
			}
			if probing {
				if !d.probe(ctx, s, c, now) {
					return
				}
				continue
			}
			for _, br := range s.blocks {
				if br.next.After(now) || br.parkedUntil.After(now) {
					continue
				}
				if !d.pollBlock(ctx, s, c, br) {
					return
				}
				br.next = time.Now().Add(br.rate)
			}
		}
	}
}

// due is when the block is next polled: its schedule, or its parking.
func (br *blockRun) due() time.Time {
	if br.parkedUntil.After(br.next) {
		return br.parkedUntil
	}
	return br.next
}

// probing: the source is offline because nothing answers it, on a link
// shared with other units, so it polls only its first due block once per
// backoff instead of spending every block's Timeout of the others' line.
func (d *Driver) probing(s *source) bool {
	l := s.link.Load()
	if l == nil || !l.shared() || mut("probe_off") {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.online && len(s.blocks) > 0 && s.gwFailed == len(s.blocks)
}

// probe polls a probing source's first due block, when its backoff is up.
func (d *Driver) probe(ctx context.Context, s *source, c conn, now time.Time) bool {
	if now.Before(s.probeAt) {
		return true
	}
	var first *blockRun
	for _, br := range s.blocks {
		if first == nil || br.due().Before(first.due()) {
			first = br
		}
	}
	if !d.pollBlock(ctx, s, c, first) {
		return false
	}
	first.next = time.Now().Add(first.rate)
	s.mu.Lock()
	answered := s.online
	var dropped []string
	if answered {
		// Answered: its writes go again, from the next pass. A press
		// raised while it was offline is dropped, as at a reconnect.
		dropped = dropOfflineEventsLocked(s)
	}
	s.mu.Unlock()
	for _, name := range dropped {
		d.log.Warn("modbus: event command dropped: it was raised while the device did not answer, and a trigger is never sent late",
			"source", s.cfg.ID, "tag", name)
	}
	if answered {
		nudge(s.kick)
		return true
	}
	if first.clean {
		// Blind: blame unknown, so this probe counts for nothing; it is
		// resent alone at once, the backoff where it was.
		return true
	}
	s.mu.Lock()
	if s.probeBack == 0 {
		s.probeBack = s.cfg.RetryMin
	} else {
		s.probeBack = min(2*s.probeBack, s.cfg.RetryMax)
	}
	back := s.probeBack
	s.mu.Unlock()
	s.probeAt = time.Now().Add(back)
	return true
}

// linkLost records, for a source whose link another source saw break, why
// it goes offline: "connection to host:port lost: <cause> (seen by S)".
func (d *Driver) linkLost(s *source, c conn) {
	lc, ok := c.(*linkConn)
	if !ok {
		return
	}
	lc.l.mu.Lock()
	why := lc.l.causeFor(lc)
	lc.l.mu.Unlock()
	s.mu.Lock()
	s.lastErr = why
	s.retries++
	s.mu.Unlock()
}

// linkUp runs the idle check on c, if it has one and nothing has been sent
// on it for at least quiet. False means the link is gone and serve
// returns: the device reset it, a keepalive went unanswered, unsolicited
// bytes came, or it closed the connection before keeping it
// quietCloseAfter. That is recorded as the error, and run takes the
// source offline (an outage if it was online) and reconnects with
// backoff, as for a failed read. A clean close after the device kept the
// connection that long is its idle timeout: the link redials quietly
// (linkConn.checkIdle) and the check reports the link up.
func (d *Driver) linkUp(ctx context.Context, s *source, c conn, quiet time.Duration) bool {
	ic, ok := c.(idleChecker)
	if !ok || ic.quietFor() < quiet {
		return true
	}
	err := ic.checkIdle()
	if err == nil {
		return true
	}
	if ctx.Err() != nil {
		return false
	}
	var le *lostError
	if errors.As(err, &le) {
		d.linkLost(s, c)
		return false
	}
	d.errs.Add(1)
	s.mu.Lock()
	s.lastErr = err
	s.retries++
	s.mu.Unlock()
	d.log.Warn("modbus: link lost while idle", "source", s.cfg.ID, "addr", s.cfg.Addr(), "error", err)
	return false
}

// pollBlock executes one block read and decodes it into the snapshot.
// Returns false when the connection can no longer be trusted (transport
// error → reconnect with backoff). An exception response is a per-block
// failure: the block's tags go Bad, the rest of the source keeps polling,
// and three consecutive exceptions park the block for one backoff period.
func (d *Driver) pollBlock(ctx context.Context, s *source, c conn, br *blockRun) bool {
	t0 := time.Now()
	var regs []uint16
	var bits []bool
	var err error
	rctx := ctx
	if br.clean && !mut("clean_resend_off") {
		rctx = withClean(ctx) // its last timeout was blind: resend it alone
	}
	if registerTable(br.Table) {
		regs, err = readRegisters(rctx, c, s.cfg.UnitID, br.FC(), br.Start, br.Count)
	} else {
		bits, err = readBits(rctx, c, s.cfg.UnitID, br.FC(), br.Start, br.Count)
	}
	var lt *linkTimeout
	br.clean = errors.As(err, &lt) && lt.blind
	if err != nil {
		d.errs.Add(1)
		where := fmt.Sprintf("%s %d..%d", br.Table, br.Start, int(br.Start)+int(br.Count)-1)
		if lt != nil {
			// No reply on a link other units answer on: this unit's
			// no-answer, like a gateway's 0x0B. A blind one counts for
			// nothing; the read is resent alone next time.
			s.mu.Lock()
			s.lastErr = fmt.Errorf("%s: %w", where, err)
			if !lt.blind {
				br.bad = true
				s.blockNoAnswerLocked(br, ctx.Err() == nil)
			}
			s.mu.Unlock()
			return true
		}
		var exc ExceptionError
		if errors.As(err, &exc) {
			br.excCount++
			s.mu.Lock()
			s.excs++
			s.lastErr = fmt.Errorf("%s %d..%d: %w", br.Table, br.Start, int(br.Start)+int(br.Count)-1, err)
			br.bad = true
			queued, aware := false, d.scanAware.Load()
			if gatewayNoAnswer(err) {
				s.blockNoAnswerLocked(br, ctx.Err() == nil)
			} else {
				s.blockAnsweredLocked(br) // the device is there; this span is refused
				br.live = true
				for _, t := range br.Bindings { // unreadable: commanded once, not compared (#1123)
					queued = s.recordOutputLocked(t.Name, devValue{unreadable: true}, !aware) || queued
				}
			}
			s.mu.Unlock()
			if queued {
				nudge(s.kick)
			}
			if br.excCount == exceptionsToPark {
				br.parkedUntil = time.Now().Add(s.cfg.RetryMin)
				d.log.Warn("modbus: block parked after consecutive exceptions",
					"source", s.cfg.ID, "table", br.Table, "start", br.Start,
					"count", br.Count, "exception", err, "for", s.cfg.RetryMin)
			} else if br.excCount > exceptionsToPark {
				br.excCount = exceptionsToPark // re-park each backoff, don't overflow
				br.parkedUntil = time.Now().Add(s.cfg.RetryMin)
			}
			return true
		}
		if ctx.Err() != nil {
			return false
		}
		s.mu.Lock()
		s.lastErr = err
		s.retries++
		s.mu.Unlock()
		d.log.Warn("modbus: read failed", "source", s.cfg.ID, "table", br.Table,
			"start", br.Start, "error", err)
		return false
	}
	rtt := time.Since(t0)
	d.reads.Add(1)

	s.mu.Lock()
	if s.rttMs == 0 {
		s.rttMs = float64(rtt.Microseconds()) / 1000
	} else {
		s.rttMs = 0.8*s.rttMs + 0.2*float64(rtt.Microseconds())/1000
	}
	br.excCount = 0
	br.bad = false
	s.blockAnsweredLocked(br)
	br.live = true
	br.landed = time.Now()
	queued, aware := false, d.scanAware.Load()
	for _, t := range br.Bindings {
		off := int(t.Address) - int(br.Start)
		if regs != nil {
			f, _ := t.format()
			words := regs[off : off+f.Words()]
			v, derr := decodeRegisters(f, words, s.cfg.WordOrder, s.cfg.ByteOrder, t.Scale, t.Offset)
			if derr != nil {
				s.lastErr = fmt.Errorf("tag %s: %w", t.Name, derr)
				queued = s.recordOutputLocked(t.Name, devValue{unreadable: true}, !aware) || queued
				continue
			}
			s.snapshot[t.Name] = v
			if s.recording && s.isOutput(t.Name) {
				queued = s.recordOutputLocked(t.Name, devValue{words: append([]uint16(nil), words...), decoded: v}, !aware) || queued
			}
		} else {
			s.snapshot[t.Name] = bits[off]
			if s.recording && s.isOutput(t.Name) { // as the word branch: no work for inputs
				queued = s.recordOutputLocked(t.Name, devValue{decoded: bits[off]}, !aware) || queued
			}
		}
	}
	s.mu.Unlock()
	if queued {
		nudge(s.kick)
	}
	return true
}

// flushWrites pushes this source's pending writes to the device, coalescing
// contiguous holding registers into FC16 (one register FC6), contiguous
// coils into FC15 (one coil FC5). Returns false when the connection broke;
// the write that broke and the ones not yet attempted stay queued for the
// reconnect. Writes answered in this flush, confirmed or with an
// exception, are not re-queued: a re-send would put back a value someone
// else may have written since. One a gateway answered 0x0A/0x0B for (or
// the device 0x06) is forgotten and asked for once its retry backoff is
// over, so the scan after that sends it (see wroteOK). With
// the write gate closed the queue is dropped instead, and if the gate
// closes partway through, the rest of the flush is (see SetWriteGate).
func (d *Driver) flushWrites(ctx context.Context, s *source, c conn) bool {
	gen := d.reopens.Load() // before the queue is taken: see send
	if flushGenHook != nil {
		flushGenHook()
	}
	s.mu.Lock()
	if len(s.pending) == 0 {
		s.mu.Unlock()
		return true
	}
	work := s.pending
	s.pending = map[string]any{}
	s.mu.Unlock()
	// One retry deadline for every write in this flush that does not run,
	// so they are released, and asked for, together (see wroteOK).
	retryAt := time.Now().Add(s.cfg.RetryMin)

	// The gate is checked again here, not only when the command was
	// queued: a replica that lost leadership during an outage must not
	// send what it queued while it led, nor what a broken flush put back,
	// nor a re-assert queued just before the gate closed. It is checked
	// again before every bit RMW, register run and coil run, so a long
	// flush stops once the gate closes. Dropped commands are forgotten
	// (not recorded as written), so the next WriteOutputs push after the
	// gate reopens commands the same value again. A drop is not a failure:
	// no error is counted and __Online is left to the reads.
	drop := func(names []string, why string) {
		s.mu.Lock()
		for _, n := range names {
			// Forget only what this flush dropped: a tag WriteOutputs has
			// queued again since keeps the written value that command
			// recorded.
			if _, again := s.pending[n]; !again && sameScalar(s.written[n], work[n]) {
				delete(s.written, n)
			}
		}
		s.mu.Unlock()
		d.wanted.Store(true) // the commands it dropped: ask for them (#601)
		d.log.Warn("modbus: queued writes dropped", "why", why, "source", s.cfg.ID, "count", len(names))
	}
	if !d.gateOpen() {
		names := make([]string, 0, len(work))
		for n := range work {
			names = append(names, n)
		}
		drop(names, "the write gate is closed")
		return true
	}

	regWrites, coilWrites, bitWrites := d.stageWrites(s, work)
	regRuns, coilRuns := coalesceRegs(regWrites), coalesceCoils(coilWrites)

	// rest names the write at bi/ri/ci and every one after it, in send
	// order: bit RMWs from bi, register runs from ri, coil runs from ci.
	rest := func(bi, ri, ci int) []string {
		var names []string
		for _, bw := range bitWrites[bi:] {
			names = append(names, bw.names...)
		}
		for _, run := range regRuns[ri:] {
			names = append(names, run.names...)
		}
		for _, run := range coilRuns[ci:] {
			names = append(names, run.names...)
		}
		return names
	}

	// requeue puts back the write that broke and every one after it. A tag
	// queued again while this flush was in flight keeps that newer value
	// (last value wins).
	requeue := func(bi, ri, ci int) {
		s.mu.Lock()
		for _, n := range rest(bi, ri, ci) {
			if _, exists := s.pending[n]; !exists {
				s.pending[n] = work[n]
			}
		}
		s.mu.Unlock()
	}

	// send looks at the gate immediately before the request at bi/ri/ci
	// (design §3.4): open, it returns the request's context, bounded by
	// the gate's send budget; closed, or with the budget used up, it drops
	// that write and every one after it, and the flush returns, so a drop
	// is logged at most once per flush.
	send := func(bi, ri, ci int) (context.Context, context.CancelFunc, bool) {
		deadline, _, ok, done := fence.Begin(d.look, time.Now()) // the budget counts from before the read
		if !ok || !fence.Started(deadline, time.Now()) {
			done()
			drop(rest(bi, ri, ci), "the write gate closed, or the send's budget ran out")
			return nil, nil, false
		}
		if d.reopens.Load() != gen && !mut("old_term_kept") {
			done()
			// A reopen since this flush read its generation (a lease lost
			// and won again, seen now or by another look): none of the
			// rest is sent. It is dropped, not just left: the queue may
			// hold a write the push answering the reopen already queued
			// and recorded as written, and a write kept as written would
			// never go out until it changed (#1040 re-review). drop
			// forgets it and asks for the outputs again.
			drop(rest(bi, ri, ci), "the gate reopened since this flush began (the lease was lost and won again); the outputs are asked for again")
			return nil, nil, false
		}
		wctx, cancel := fence.Context(ctx, deadline)
		wctx = fence.WithDevice(wctx, d.CutName(s.cfg.ID))
		// A write that waits for the link's turn looks again when it gets
		// it: the gate may have closed, or reopened under another term,
		// while it waited (link.request).
		wctx = withSendCheck(wctx, func() bool { return d.gateOpen() && d.reopens.Load() == gen })
		// The caller's cancel, after the request has returned (answered,
		// failed, or its socket reset), ends the send for a drain.
		return wctx, func() { cancel(); done() }, true
	}

	// notSent: the write waited for the link (its turn, or a timed-out
	// request to be accounted for) and its send budget ran out, or the
	// gate closed meanwhile. Nothing went on the wire: it and the rest are
	// dropped and asked for again, as when send finds the budget spent; the
	// link is fine and the device did not fail to answer.
	// A press among them (an event command not at rest) is not asked for
	// again: it is dropped and counted, as at a reconnect, since one sent
	// later would fire late.
	notSent := func(err error, cur []string, bi, ri, ci int) bool {
		if !errors.Is(err, errNotSent) || ctx.Err() != nil {
			return false
		}
		var pressed []string
		s.mu.Lock()
		for _, n := range cur {
			if s.pressLocked(n, work[n]) {
				s.dropped++ // DroppedEvents: the device card and status page show the count
				pressed = append(pressed, n)
			}
		}
		s.mu.Unlock()
		// One line per press, each naming its source and tag: an operator
		// whose button did nothing finds out why, and which button.
		for _, n := range pressed {
			d.log.Warn("modbus: press dropped, line busy: the command waited for the shared connection past its timeout, and a trigger is never sent late",
				"source", s.cfg.ID, "tag", n)
		}
		names := slices.DeleteFunc(rest(bi, ri, ci), func(n string) bool { return slices.Contains(pressed, n) })
		drop(names, "the write waited for the connection and its time ran out, or the write gate closed meanwhile")
		return true
	}

	// pressing bounds a press's wait for the line to one Timeout (link.turn).
	pressing := func(wctx context.Context, names []string) context.Context {
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, n := range names {
			if s.pressLocked(n, work[n]) {
				return withQueueBy(wctx, time.Now().Add(s.cfg.Timeout))
			}
		}
		return wctx
	}

	// bit:N writables read-modify-write their register one at a time — the
	// other 15 bits belong to the device (or to sibling bindings). On a
	// link the read and the write run in one write turn (link.exclusive):
	// the read comes after any hold on the line, so it is never a Timeout
	// old, and no other source's write lands between the two.
	for i, bw := range bitWrites {
		rctx, cancel, ok := send(i, 0, 0)
		if !ok {
			return true
		}
		var gone bool // the second gate look dropped the rest
		rmw := func(c conn) error {
			cur, err := readRegisters(rctx, c, s.cfg.UnitID, FCReadHoldingRegisters, bw.addr, 1)
			if err != nil {
				return &rmwReadError{err}
			}
			// Merge in normalized (big-endian) space, then restore the
			// source's wire order — wireOrder is its own inverse.
			w := wireOrder(cur, s.cfg.WordOrder, s.cfg.ByteOrder)[0]
			w = setBit(w, bw.bit, bw.on)
			out := wireOrder([]uint16{w}, s.cfg.WordOrder, s.cfg.ByteOrder)[0]
			// The write is its own send: the gate is looked at again.
			wctx, cancel, ok := send(i, 0, 0)
			if !ok {
				gone = true
				return nil
			}
			defer cancel()
			return writeSingleRegister(wctx, c, s.cfg.UnitID, bw.addr, out)
		}
		var err error
		if lc, isLink := c.(*linkConn); isLink && !mut("rmw_read_before_hold") {
			err = lc.l.exclusive(pressing(rctx, bw.names), lc, rmw)
		} else {
			err = rmw(c)
		}
		cancel()
		if gone {
			return true
		}
		if notSent(err, bw.names, i, 0, 0) {
			return true
		}
		if !d.wroteOK(ctx, s, work, bw.names, retryAt, err) {
			requeue(i, 0, 0)
			return false
		}
	}

	for i, run := range regRuns {
		wctx, cancel, ok := send(len(bitWrites), i, 0)
		if !ok {
			return true
		}
		var err error
		wctx = pressing(wctx, run.names)
		if len(run.values) == 1 {
			err = writeSingleRegister(wctx, c, s.cfg.UnitID, run.addr, run.values[0])
		} else {
			err = writeMultipleRegisters(wctx, c, s.cfg.UnitID, run.addr, run.values)
		}
		cancel()
		if notSent(err, run.names, len(bitWrites), i, 0) {
			return true
		}
		if !d.wroteOK(ctx, s, work, run.names, retryAt, err) {
			requeue(len(bitWrites), i, 0)
			return false
		}
	}
	for i, run := range coilRuns {
		wctx, cancel, ok := send(len(bitWrites), len(regRuns), i)
		if !ok {
			return true
		}
		var err error
		wctx = pressing(wctx, run.names)
		if len(run.values) == 1 {
			err = writeSingleCoil(wctx, c, s.cfg.UnitID, run.addr, run.values[0])
		} else {
			err = writeMultipleCoils(wctx, c, s.cfg.UnitID, run.addr, run.values)
		}
		cancel()
		if notSent(err, run.names, len(bitWrites), len(regRuns), i) {
			return true
		}
		if !d.wroteOK(ctx, s, work, run.names, retryAt, err) {
			requeue(len(bitWrites), len(regRuns), i)
			return false
		}
	}
	return true
}

// wroteOK accounts one device write. An exception is an answer on a
// healthy connection, so the write is never re-queued (that would loop),
// and what follows depends on who answered:
//
//   - 0x0A/0x0B (gatewayNoAnswer) and 0x06 (busy): the write did not run.
//     The gateway answered for a device that never got the command (#596),
//     or the device was busy and did not carry it out (#602). The write is
//     dropped from the queue and its tags become stuck (s.stuck): for
//     RetryMin from the start of the flush (retryAt, one deadline for the
//     whole flush, so its stuck writes are asked for in one push) the
//     value stays in written, so an unchanged push does not
//     send it again (the same pace a dead block's polls are parked at),
//     while a changed value is a new command and goes out at once. When
//     the backoff is over the source loop forgets it and asks the runtime
//     for the outputs (releaseStuck), so the next scan sends the program's
//     value then, changed or not: never a replay of the value sent here.
//     A rewrite: binding is stuck but never forgotten: its re-assert sends
//     written again on its own period, and forgetting it would stop the
//     keep-alive until the program changed it. The first write of a tag
//     that does not run logs a warning; the attempts after it do not, and
//     the one that lands logs at Info with the number of attempts. Every
//     attempt counts in exceptions.
//     For a write-only source a gateway no-answer counts toward going
//     offline, once per write (#550); 0x06 is the device answering.
//   - Any other exception: the device refused THIS write, or (0x04) failed
//     partway and a re-send could fire a write-to-trigger register twice.
//     It is dropped and stays in written, so the same value is not sent
//     again.
//
// A transport error means reconnect: false, and the caller re-queues this
// write and everything not yet attempted.
func (d *Driver) wroteOK(ctx context.Context, s *source, work map[string]any, names []string, retryAt time.Time, err error) bool {
	if err == nil {
		d.writes.Add(1)
		// A confirmed write is the device answering, as a read is: a
		// write-only source (a command or keep-alive word) goes online and
		// counts its outages too, and its backoff ladder resets.
		s.mu.Lock()
		s.writeAnsweredLocked()
		tries := s.landedLocked(names)
		s.safeLandedLocked(names, work)
		s.mu.Unlock()
		if tries > 0 {
			d.log.Info("modbus: write delivered after it did not run", "source", s.cfg.ID, "tags", names, "attempts", tries)
		}
		return true
	}
	d.errs.Add(1)
	var lt *linkTimeout
	if errors.As(err, &lt) {
		var rp *rmwReadError
		d.writeNoReply(ctx, s, work, names, retryAt, err, !errors.As(err, &rp))
		return true
	}
	var exc ExceptionError
	if errors.As(err, &exc) {
		s.mu.Lock()
		s.lastErr = fmt.Errorf("write %v: %w", names, err)
		s.excs++
		notRun := writeNotRun(err)
		if gatewayNoAnswer(err) {
			s.writeNoAnswerLocked(ctx.Err() == nil)
		} else {
			s.writeAnsweredLocked() // the device answered (busy, or refused)
		}
		first := false
		if notRun {
			for _, n := range names {
				st := s.stuck[n]
				if st == nil {
					st = &stuckWrite{}
					s.stuck[n] = st
					first = true
				}
				st.attempts++
				if s.byName[n].b.Rewrite > 0 {
					continue // its own re-assert is its retry
				}
				st.value, st.retryAt = work[n], retryAt
			}
		} else {
			for _, n := range names {
				delete(s.stuck, n) // refused: it will not land; nothing to retry
			}
		}
		s.mu.Unlock()
		switch {
		case first:
			d.log.Warn("modbus: write not delivered; will resend", "source", s.cfg.ID, "tags", names, "error", err, "retryIn", s.cfg.RetryMin)
		case !notRun:
			d.log.Warn("modbus: write refused", "source", s.cfg.ID, "tags", names, "error", err)
		}
		return true
	}
	if ctx.Err() == nil {
		s.mu.Lock()
		s.lastErr = fmt.Errorf("write %v: %w", names, err)
		s.retries++
		s.mu.Unlock()
		d.log.Warn("modbus: write failed", "source", s.cfg.ID, "tags", names, "error", err)
	}
	return false
}

// writeNoReply accounts a write that got no reply by its timeout on a
// link other units still answer on: it may or may not have run. A press
// (an event command not at rest) is dropped and counted (DroppedEvents),
// as at a reconnect: a trigger is never re-sent, since it may have fired.
// Anything else takes the not-run path (stuck, resent after its backoff;
// a rewrite: keep-alive by its own re-assert), and counts toward a
// write-only source's no-answer streak like a gateway's 0x0B.
//
// sent false: the timeout was the read of a bit's read-modify-write, so
// nothing was written; a press is still dropped (sent after a retry
// backoff it would fire late), and logged as not sent.
func (d *Driver) writeNoReply(ctx context.Context, s *source, work map[string]any, names []string, retryAt time.Time, err error, sent bool) {
	s.mu.Lock()
	s.lastErr = fmt.Errorf("write %v: %w", names, err)
	s.writeNoAnswerLocked(ctx.Err() == nil)
	var pressed, stuck []string
	for _, n := range names {
		if s.pressLocked(n, work[n]) {
			s.dropped++
			pressed = append(pressed, n)
			continue
		}
		stuck = append(stuck, n)
		st := s.stuck[n]
		if st == nil {
			st = &stuckWrite{}
			s.stuck[n] = st
		}
		st.attempts++
		if s.byName[n].b.Rewrite > 0 {
			continue // its own re-assert is its retry
		}
		st.value, st.retryAt = work[n], retryAt
	}
	s.mu.Unlock()
	switch {
	case len(pressed) > 0 && sent:
		d.log.Warn("modbus: event command dropped: its write got no reply, so it may have fired, and a trigger is never sent twice",
			"source", s.cfg.ID, "tags", pressed, "error", err)
	case len(pressed) > 0:
		d.log.Warn("modbus: event command dropped: the read before its bit write got no reply, so it was not sent, and a trigger is never sent late",
			"source", s.cfg.ID, "tags", pressed, "error", err)
	}
	if len(stuck) > 0 {
		d.log.Warn("modbus: write got no reply; will resend", "source", s.cfg.ID, "tags", stuck, "error", err, "retryIn", s.cfg.RetryMin)
	}
}

// pressLocked: name's value v is a press, an event command not at rest.
// Caller holds s.mu.
func (s *source) pressLocked(name string, v any) bool {
	return s.byName[name].b.Event && !atRest(v)
}

// rmwReadError is a failure of the read in a bit's read-modify-write:
// nothing was written.
type rmwReadError struct{ err error }

func (e *rmwReadError) Error() string { return e.err.Error() }
func (e *rmwReadError) Unwrap() error { return e.err }

// landedLocked ends the stuck state of names, whose write just landed,
// and returns the most attempts any of them took (0 when none was stuck).
// Caller holds s.mu.
func (s *source) landedLocked(names []string) int {
	tries := 0
	for _, n := range names {
		if st := s.stuck[n]; st != nil {
			tries = max(tries, st.attempts+1)
			delete(s.stuck, n)
		}
	}
	return tries
}

// releaseStuck ends the backoff of each command that did not run and is
// due: it is forgotten from written and the driver asks for the outputs,
// so the next push sends the program's value again. The gate drop's rule
// applies: only while written still holds the value that did not run and
// the tag is not queued again; a newer command already went out on its
// own. Called by the source loop.
func (d *Driver) releaseStuck(s *source, now time.Time) {
	asked := false
	s.mu.Lock()
	for n, st := range s.stuck {
		if st.retryAt.IsZero() || st.retryAt.After(now) {
			continue
		}
		st.retryAt = time.Time{}
		if _, again := s.pending[n]; !again && sameScalar(s.written[n], st.value) {
			delete(s.written, n)
			asked = true
		}
	}
	s.mu.Unlock()
	if asked {
		d.wanted.Store(true) // ask for them with the next scan (#601)
	}
}

// regWrite / coilWrite / bitWrite are staged single-address writes, ready
// to coalesce.
type regWrite struct {
	addr  uint16
	words []uint16
	name  string
}
type coilWrite struct {
	addr uint16
	on   bool
	name string
}
type bitWrite struct {
	addr  uint16
	bit   int
	on    bool
	names []string
}

// stageWrites encodes one batch of pending values into wire shapes. Encode
// failures (a value out of the format's range) are dropped with an error —
// a clamped setpoint silently commanding something else is worse.
func (d *Driver) stageWrites(s *source, work map[string]any) ([]regWrite, []coilWrite, []bitWrite) {
	var regs []regWrite
	var coils []coilWrite
	var bits []bitWrite
	for name, v := range work {
		ob := s.byName[name]
		t := ob.b
		if t.Table == TableCoil {
			on, err := toBool(v)
			if err != nil {
				d.dropWrite(s, name, err)
				continue
			}
			coils = append(coils, coilWrite{addr: t.Address, on: on, name: name})
			continue
		}
		if ob.f.Kind == "bit" {
			on, err := toBool(v)
			if err != nil {
				d.dropWrite(s, name, err)
				continue
			}
			bits = append(bits, bitWrite{addr: t.Address, bit: ob.f.Bit, on: on, names: []string{name}})
			continue
		}
		words, err := encodeRegisters(ob.f, v, s.cfg.WordOrder, s.cfg.ByteOrder, t.Scale, t.Offset)
		if err != nil {
			d.dropWrite(s, name, err)
			continue
		}
		regs = append(regs, regWrite{addr: t.Address, words: words, name: name})
	}
	// Merge bit writes to the same register into one read-modify-write.
	sort.Slice(bits, func(i, j int) bool {
		if bits[i].addr != bits[j].addr {
			return bits[i].addr < bits[j].addr
		}
		return bits[i].bit < bits[j].bit
	})
	var merged []bitWrite
	for _, bw := range bits {
		if n := len(merged); n > 0 && merged[n-1].addr == bw.addr {
			// Can't merge two different bits into one register value here
			// without the device's other bits; keep them as separate RMWs
			// unless it is literally the same bit.
			if merged[n-1].bit == bw.bit {
				merged[n-1].on = bw.on
				merged[n-1].names = append(merged[n-1].names, bw.names...)
				continue
			}
		}
		merged = append(merged, bw)
	}
	return regs, coils, merged
}

func (d *Driver) dropWrite(s *source, name string, err error) {
	d.errs.Add(1)
	s.mu.Lock()
	s.lastErr = fmt.Errorf("write %s: %w", name, err)
	s.mu.Unlock()
	d.log.Warn("modbus: write dropped", "source", s.cfg.ID, "tag", name, "error", err)
}

// regRun / coilRun are coalesced contiguous writes.
type regRun struct {
	addr   uint16
	values []uint16
	names  []string
}
type coilRun struct {
	addr   uint16
	values []bool
	names  []string
}

// coalesceRegs merges EXACTLY adjacent register writes into FC16 runs. No
// gap tolerance on the write side: a write must never touch a register
// nobody commanded. A later write to the same address wins (last value per
// tag already guarantees one value per binding; two bindings sharing an
// address overwrite in address order, which validation already constrains
// to single-word aliases).
func coalesceRegs(ws []regWrite) []regRun {
	sort.Slice(ws, func(i, j int) bool { return ws[i].addr < ws[j].addr })
	var runs []regRun
	end := -1
	for _, w := range ws {
		if n := len(runs); n > 0 && int(w.addr) == end && len(runs[n-1].values)+len(w.words) <= maxWriteRegisters {
			runs[n-1].values = append(runs[n-1].values, w.words...)
			runs[n-1].names = append(runs[n-1].names, w.name)
			end += len(w.words)
			continue
		}
		runs = append(runs, regRun{addr: w.addr, values: append([]uint16(nil), w.words...), names: []string{w.name}})
		end = int(w.addr) + len(w.words)
	}
	return runs
}

// coalesceCoils merges exactly adjacent coil writes into FC15 runs.
func coalesceCoils(ws []coilWrite) []coilRun {
	sort.Slice(ws, func(i, j int) bool { return ws[i].addr < ws[j].addr })
	var runs []coilRun
	end := -1
	for _, w := range ws {
		if n := len(runs); n > 0 && int(w.addr) == end && len(runs[n-1].values) < maxWriteBits {
			runs[n-1].values = append(runs[n-1].values, w.on)
			runs[n-1].names = append(runs[n-1].names, w.name)
			end++
			continue
		}
		runs = append(runs, coilRun{addr: w.addr, values: []bool{w.on}, names: []string{w.name}})
		end = int(w.addr) + 1
	}
	return runs
}

// ── source state helpers ─────────────────────────────────────────────────

func (s *source) isEnabled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.enabled
}

func (s *source) setState(state string, err error) {
	s.mu.Lock()
	if s.state != state {
		s.state = state
		s.sinceMs = time.Now().UnixMilli()
	}
	if err != nil {
		s.lastErr = err
	}
	if state == "connected" {
		s.lastErr = nil
	}
	s.mu.Unlock()
}

// heardLocked records an answer from the device: the source is online
// and the backoff ladder resets. Caller holds s.mu.
func (s *source) heardLocked() {
	s.suspect.Store(false)
	s.online = true
	s.answered = true
	s.gwMisses = 0
	s.probeBack = 0
}

// blockAnsweredLocked records an answer to br's read (data, or an
// exception other than a gateway no-answer). Caller holds s.mu.
func (s *source) blockAnsweredLocked(br *blockRun) {
	if br.gwFail {
		br.gwFail = false
		s.gwFailed--
	}
	s.heardLocked()
}

// blockNoAnswerLocked records a gateway no-answer (0x0A/0x0B) to br's
// read. Once every block's latest read got one, nothing behind the gateway
// answers: the source goes offline, an outage when outage is true and it
// was online. Caller holds s.mu.
func (s *source) blockNoAnswerLocked(br *blockRun, outage bool) {
	if !br.gwFail {
		br.gwFail = true
		s.gwFailed++
	}
	s.gwMisses++
	if s.gwFailed == len(s.blocks) && s.gwMisses >= gatewayMissesToOffline {
		s.goOfflineLocked(outage)
	}
}

// writeAnsweredLocked records an answer to a write. Only a source with
// nothing polled goes by it; for a polled source it resets the backoff
// ladder and nothing else, since reads decide __Online. Caller holds s.mu.
func (s *source) writeAnsweredLocked() {
	if len(s.blocks) > 0 {
		s.answered = true
		return
	}
	s.heardLocked()
}

// writeNoAnswerLocked records a gateway no-answer to a write: for a source
// with nothing polled, gatewayMissesToOffline in a row take it offline.
// Caller holds s.mu.
func (s *source) writeNoAnswerLocked(outage bool) {
	if len(s.blocks) > 0 {
		return
	}
	s.gwMisses++
	if s.gwMisses >= gatewayMissesToOffline {
		s.goOfflineLocked(outage)
	}
}

// goOfflineLocked takes the source offline, counting an outage
// (__Outages) when outage is true and the source was online. Caller holds
// s.mu.
func (s *source) goOfflineLocked(outage bool) {
	if s.online && outage {
		s.outages++
	}
	s.online = false
	s.resetLiveLocked() // no read of the device is live any more (#1123)
}

// liveReadLocked is what the baseline may decide name against: with a
// runtime driving the driver, what BeginScan froze for this scan; without
// one, the latest read, and an output that cannot be read at once.
func (s *source) liveReadLocked(name string, aware bool) (devValue, bool) {
	if aware {
		dv, ok := s.scanRead[name]
		return dv, ok
	}
	if !s.byName[name].readable {
		return devValue{unreadable: true}, true
	}
	dv, ok := s.devRead[name]
	return dv, ok
}

// resetLiveLocked forgets every read of the device: a new connection starts
// with none, and a dropped one has none that is live.
func (s *source) resetLiveLocked() {
	clear(s.devRead)
	clear(s.scanRead)
	for _, br := range s.blocks {
		br.live = false
	}
}

// liveLocked: the source is online and every block has been answered (or
// reports no gateway answer) on this connection, so a scan reading it now reads all of it live. Caller holds mu.
func (s *source) liveLocked() bool {
	if !s.online {
		return false
	}
	for _, br := range s.blocks {
		// A block the gateway keeps answering 0x0A/0x0B for (a dead device
		// behind it) is settled for the others: waiting on it would hold
		// every output of a source that is otherwise reading.
		if !br.live && !br.gwFail {
			return false
		}
	}
	return true
}

// InputsReady is the driver's io.InputsReadier. A source is one configured
// device endpoint (host, port and unit, one __Online companion): it has
// settled once its first connect attempt failed, or its first round of
// reads on a connection is over (answered, an exception, or a broken link;
// a write-only source settles at connect). True when every source that
// connects (not parked by its enable tag, not held) has settled, or there
// are none; sticky for the life of the driver, so a later outage, or a
// source swapped in by ReplaceSource, does not take it back. A cheap
// atomic load once true, a short read-lock walk before.
func (d *Driver) InputsReady() bool {
	if d.inputsOK.Load() {
		return true
	}
	d.srcMu.RLock()
	defer d.srcMu.RUnlock()
	for _, s := range d.sources {
		if s.held || s.settled.Load() || !s.isEnabled() {
			continue
		}
		return false
	}
	d.inputsOK.Store(true)
	return true
}

// Interface conformance: the optional io refinements the driver implements.
var (
	_ nio.InputsReadier    = (*Driver)(nil)
	_ nio.BatchReader      = (*Driver)(nil)
	_ nio.QualityReporter  = (*Driver)(nil)
	_ nio.OutputsRequester = (*Driver)(nil)
)

// Manifest is the manifest the driver was built from: its sources and
// bindings, for a caller that serves the same register map in process
// (virtdev's in-process face reads through the driver's own Plan).
func (d *Driver) Manifest() Manifest {
	d.srcMu.RLock()
	defer d.srcMu.RUnlock()
	return d.manifest
}

// sortedPending is a source's queued command names in order, so what a
// reconnect drops is logged in a stable order. Caller holds s.mu.
func sortedPending(s *source) []string {
	out := make([]string, 0, len(s.pending))
	for n := range s.pending {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// atRest says whether an event command's value is its rest, FALSE: its
// release, which is safe to send late. An event command is a BOOL
// (Validate), so nothing else is at rest.
func atRest(v any) bool {
	b, ok := v.(bool)
	return ok && !b
}
