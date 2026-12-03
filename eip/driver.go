package eip

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/joyautomation/nautilus/eip/logix"
	"github.com/joyautomation/nautilus/internal/fence"
	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/lang/ir"
)

// Driver polls a Logix controller and implements io.Driver. It owns a
// background connection loop: dial → validate manifest against the live
// controller → poll at ScanRate → reconnect with backoff on transport errors.
// ReadInputs never blocks on the network; it returns the latest snapshot.
// WriteOutputs enqueues changed values; a writer goroutine pushes them to the
// controller (latest value wins per tag).
type Driver struct {
	fence.CutLabel
	host     string
	port     int
	slot     int
	scanRate time.Duration
	log      *slog.Logger
	manifest Manifest

	// Scan-class configuration collected from options, resolved in New.
	classRates  map[string]time.Duration
	assignments []classAssignment
	classes     []*scanClass

	defs   map[string]*ir.StructDef // manifest type name -> StructDef
	inputs []TagBinding
	byName map[string]TagBinding // writable bindings by nautilus tag name

	// leafMode marks struct bindings whose root reads the controller refuses
	// (AOI access restrictions); they poll member-by-member instead. Touched
	// only from the run goroutine; Health reads leafModeN (under mu) instead.
	leafMode  map[string]bool
	leafCache map[string][]leafDesc
	// deadLeaves records members the controller permanently refuses to serve
	// (internal words like TIMER.Control, AOI members with External Access
	// None). They read as zero, and Quality reports each one Bad under its
	// own path (unreadable) so nobody takes that zero for a reading (#1629).
	deadLeaves map[string]map[string]bool
	// rechecking holds the bindings whose refusals were forgotten
	// (forgetRefusals) and not yet asked again: their members stay in
	// unreadable, Bad, until a read proves them (run goroutine only).
	rechecking map[string]bool
	// recheck asks the run goroutine to forget its refusals before its
	// next poll (RetryRefused).
	recheck atomic.Bool

	mu       sync.Mutex
	snapshot nio.Values // latest polled values (nautilus tag name -> value)
	// failed holds the tags whose last read failed on a live session: their
	// snapshot value is the last good one, and Quality says Bad until a
	// read succeeds again (publish clears it).
	failed map[string]bool
	// unreadable is deadLeaves as member paths ("TRS.Count", "Arr[2].X"),
	// kept under mu for Quality: deadLeaves belongs to the run goroutine.
	// It outlives a forgotten deadLeaves (forgetRefusals) until a read
	// settles each member: a refused zero never reads Good in between.
	unreadable map[string]bool
	// refusedRev moves whenever unreadable changes (RefusedRevision).
	refusedRev uint64
	connected  bool
	// primed is set once every scan class has completed a poll on the
	// current connection, and cleared when the connection changes. The
	// snapshot fills tag by tag during a poll, so before this a reader can
	// see some of the first poll's tags and not the rest.
	primed bool
	// settled: the first connect attempt is over, whichever way it went
	// (InputsReady). Sticky, never cleared.
	settled atomic.Bool
	// leafModeN is len(leafMode), kept under mu for Health: the map itself
	// belongs to the run goroutine, and Health is called from others (a
	// Sparkplug device's health check, every tick).
	leafModeN int
	lastErr   error
	stats     driverStats

	wmu     sync.Mutex
	pending map[string]any // queued writes (nautilus tag name -> desired value)
	written map[string]any // last value successfully written (for on-change)
	// term counts the write gate's reopens (guarded by wmu). A flush notes
	// it when it takes the queue and records, re-queues or forgets only
	// while it is unchanged: a reopen in between has forgotten the
	// previous term, and what that flush sent belongs to it.
	term  uint64
	wkick chan struct{}

	// baseline (under wmu) is armed by Start unless the driver began as a
	// standby (sawShut): the first push is not a command, it is decided per
	// output against what the controller holds (#1123). holdBaseline makes
	// it record and never send (a held swap, io.BaselineHolder).
	baseline     bool
	holdBaseline bool
	// undecided holds the start-up baseline's outputs that no live read of
	// the controller has settled yet: the program's latest value for each.
	// They are in neither written nor pending until decided, so nothing
	// that walks those (a requeue, a struct's previous value) sees them.
	undecided map[string]any
	// scanRead is what BeginScan froze for the scan in progress: the
	// polled outputs' values as read on this connection, once every class
	// has completed a poll. scanUnread marks the outputs that cannot be
	// read back (not polled, or their read failed). Decided only against
	// these, and only on a push from that scan; nil until a scan is live.
	scanRead   map[string]any
	scanUnread map[string]bool
	scanLive   bool
	// scanAware: BeginScan has been called, so a runtime drives the driver
	// and decides on its pushes; without one the driver decides itself, at
	// the poll.
	scanAware atomic.Bool
	// sawShut: the write gate has been seen closed, so this driver began (or
	// became) a standby, which has no baseline: its takeover commands every
	// output (#606).
	sawShut atomic.Bool

	// gateMu guards writeGate (SetWriteGate). gateShut is true from the
	// first look that finds the gate closed to the first that finds it
	// open again (see gateOpen), and turnMu serializes those transitions.
	// wanted is the request OutputsWanted answers.
	gateMu    sync.Mutex
	writeGate func() bool
	sendGate  nio.SendGate // a pair's gate with its send budget (SetSendGate)
	// leaseTerm is the lease's term the last open look saw (0: none yet,
	// or no pair): a look under another term is a reopen, closed between
	// two looks or not (#1040 review).
	leaseTerm atomic.Uint64
	gateShut  atomic.Bool
	turnMu    sync.Mutex
	wanted    atomic.Bool

	cancel context.CancelFunc
	done   chan struct{}

	// onlineTag is the synthesized "<name>__Online" companion (WithOnlineTag),
	// "" when the driver was built without one. started is set by Start:
	// from then on ReadInputs delivers rather than errors (see ReadInputs).
	onlineTag string
	started   atomic.Bool
}

// Option configures New.
type Option func(*Driver)

// WithSlot sets the processor backplane slot (default 0).
func WithSlot(s int) Option { return func(d *Driver) { d.slot = s } }

// WithPort overrides the EtherNet/IP TCP port (default 44818).
func WithPort(p int) Option { return func(d *Driver) { d.port = p } }

// WithScanRate sets the default scan class's poll interval (default 250ms).
// This is the I/O update rate, independent of the runtime's program scan
// interval — the same split a PLC makes between I/O update and logic scan.
func WithScanRate(r time.Duration) Option { return func(d *Driver) { d.scanRate = r } }

// WithLogger sets the structured logger.
func WithLogger(l *slog.Logger) Option { return func(d *Driver) { d.log = l } }

// WithOnlineTag names the driver's synthesized BOOL connection-status input,
// conventionally "<driver name>__Online" (the manifest loader passes
// exactly that: `eip__Online` for an unnamed driver). It is true while the
// controller is connected and every scan class has completed a poll on this
// connection, false otherwise — before the first connect, while
// reconnecting, and between a reconnect and its first full read. It is the
// tag a program checks before trusting this controller's values, the way
// Logix logic checks a connection's fault bit; modbus's
// "<source>__Online" and the Sparkplug host's "<site>__Online" are the
// same idea. The name must not collide with a binding.
func WithOnlineTag(name string) Option { return func(d *Driver) { d.onlineTag = name } }

// OnlineTags is io.OnlineTagger: the companion WithOnlineTag names, if any.
func (d *Driver) OnlineTags() []string {
	if d.onlineTag == "" {
		return nil
	}
	return []string{d.onlineTag}
}

// DefaultClass is the scan class of every binding that isn't assigned one.
// Its rate is WithScanRate.
const DefaultClass = "default"

// NoPoll is the reserved scan class for tags that stay in the catalog but
// are never polled. They remain valid write targets — a command tag the
// program only ever writes belongs here.
const NoPoll = "none"

// classAssignment maps glob patterns to a scan class, applied in option
// order (the last matching assignment wins).
type classAssignment struct {
	class    string
	patterns []string
}

// scanClass is one resolved poll group: its own interval over the shared
// connection.
type scanClass struct {
	name     string
	rate     time.Duration
	bindings []TagBinding
	next     time.Time
}

// WithScanClass defines (or redefines) a scan class and its poll interval.
// The default class exists implicitly; NoPoll cannot be given a rate.
func WithScanClass(name string, rate time.Duration) Option {
	return func(d *Driver) { d.classRates[name] = rate }
}

// WithTagClass assigns tags to a scan class by glob patterns matched against
// the binding's nautilus name and its device path ("Line1_PIT_*",
// "Program:MainProgram.*"). Assignments live in the driver constructor — not
// the generated manifest — so re-running `naut eip import` never erases
// polling policy. Later assignments override earlier ones.
func WithTagClass(class string, patterns ...string) Option {
	return func(d *Driver) {
		d.assignments = append(d.assignments, classAssignment{class: class, patterns: patterns})
	}
}

// New builds the driver. Call Start to begin polling.
func New(host string, m Manifest, opts ...Option) (*Driver, error) {
	d := &Driver{
		host:       host,
		port:       0,
		slot:       0,
		scanRate:   250 * time.Millisecond,
		log:        slog.Default(),
		manifest:   m,
		snapshot:   nio.Values{},
		pending:    map[string]any{},
		written:    map[string]any{},
		undecided:  map[string]any{},
		wkick:      make(chan struct{}, 1),
		byName:     map[string]TagBinding{},
		classRates: map[string]time.Duration{},
		leafMode:   map[string]bool{},
		leafCache:  map[string][]leafDesc{},
		deadLeaves: map[string]map[string]bool{},
		rechecking: map[string]bool{},
	}
	for _, o := range opts {
		o(d)
	}
	defs, err := m.structDefs()
	if err != nil {
		return nil, err
	}
	d.defs = defs
	seen := map[string]bool{}
	for _, b := range m.Tags {
		if b.Name == "" || b.Device == "" || b.Type == "" {
			return nil, fmt.Errorf("eip: binding %+v missing Name/Device/Type", b)
		}
		if seen[b.Name] {
			return nil, fmt.Errorf("eip: duplicate binding name %q", b.Name)
		}
		seen[b.Name] = true
		if (b.WriteDevice != "" || b.WriteOnly) && !b.Writable {
			return nil, fmt.Errorf("eip: binding %q gives WriteDevice or WriteOnly but is not Writable", b.Name)
		}
		if _, isElem := elementaryCode(b.Type); !isElem && b.Type != "STRING" {
			if _, ok := d.defs[b.Type]; !ok {
				return nil, fmt.Errorf("eip: binding %q references unknown type %q", b.Name, b.Type)
			}
		}
		d.inputs = append(d.inputs, b)
		if b.Writable {
			d.byName[b.Name] = b
		}
	}
	if d.onlineTag != "" && seen[d.onlineTag] {
		return nil, fmt.Errorf("eip: companion tag %q collides with a binding of the same name", d.onlineTag)
	}
	if err := d.resolveClasses(); err != nil {
		return nil, err
	}
	return d, nil
}

// resolveClasses partitions bindings into scan classes: the manifest's
// ScanClass is the base, WithTagClass assignments override in order, and
// everything else lands in the default class.
func (d *Driver) resolveClasses() error {
	if _, ok := d.classRates[DefaultClass]; !ok {
		d.classRates[DefaultClass] = d.scanRate
	}
	if rate, ok := d.classRates[NoPoll]; ok {
		return fmt.Errorf("eip: scan class %q is reserved and cannot have a rate (%v)", NoPoll, rate)
	}
	for _, a := range d.assignments {
		if a.class != NoPoll {
			if _, ok := d.classRates[a.class]; !ok {
				return fmt.Errorf("eip: WithTagClass(%q, ...) references an undefined scan class — add WithScanClass(%q, rate)", a.class, a.class)
			}
		}
	}

	byClass := map[string][]TagBinding{}
	for _, b := range d.inputs {
		class := b.ScanClass
		if class == "" {
			class = DefaultClass
		}
		if b.WriteOnly {
			continue // never polled, whatever a tag class says
		}
		for _, a := range d.assignments {
			for _, p := range a.patterns {
				nameOK, _ := path.Match(p, b.Name)
				devOK, _ := path.Match(p, b.Device)
				if nameOK || devOK {
					class = a.class
					break
				}
			}
		}
		if class == NoPoll {
			continue
		}
		if _, ok := d.classRates[class]; !ok {
			return fmt.Errorf("eip: binding %q names undefined scan class %q — add WithScanClass(%q, rate)", b.Name, class, class)
		}
		byClass[class] = append(byClass[class], b)
	}

	names := make([]string, 0, len(byClass))
	for n := range byClass {
		names = append(names, n)
	}
	sort.Strings(names)
	d.classes = nil
	for _, n := range names {
		rate := d.classRates[n]
		if rate <= 0 {
			return fmt.Errorf("eip: scan class %q has non-positive rate %v", n, rate)
		}
		d.classes = append(d.classes, &scanClass{name: n, rate: rate, bindings: byClass[n]})
	}
	return nil
}

// ScanClasses reports the resolved poll groups — for diagnostics and tests.
func (d *Driver) ScanClasses() map[string][]string {
	out := make(map[string][]string, len(d.classes))
	for _, c := range d.classes {
		names := make([]string, 0, len(c.bindings))
		for _, b := range c.bindings {
			names = append(names, b.Name)
		}
		sort.Strings(names)
		out[c.name] = names
	}
	return out
}

// InputNames returns the nautilus tag names of all polled bindings —
// convenient for runtime.Options.Inputs. NoPoll bindings never produce
// values, so they aren't inputs.
func (d *Driver) InputNames() []string {
	var out []string
	for _, c := range d.classes {
		for _, b := range c.bindings {
			out = append(out, b.Name)
		}
	}
	if d.onlineTag != "" {
		out = append(out, d.onlineTag)
	}
	sort.Strings(out)
	return out
}

// TagTypes reports the structure type of every struct tag the driver
// delivers (and every array of structures), keyed by its nautilus tag
// name, for /api/meta: a server fronting a controller has no program to
// declare them (server.Fronted). A UDT or Add-On Instruction instance is
// named by its controller type, so a client can tell which tags are
// instances of which block. Elementary tags are left out. The types are
// the ones the driver decodes with; reading members is unchanged.
func (d *Driver) TagTypes() map[string]*ir.Type {
	out := map[string]*ir.Type{}
	for _, b := range d.manifest.Tags {
		sd, ok := d.defs[b.Type]
		if !ok {
			continue
		}
		t := &ir.Type{Kind: ir.TypeStruct, Struct: sd}
		if b.ArrayLen > 0 {
			t = &ir.Type{Kind: ir.TypeArray, Elem: t, ArrLen: b.ArrayLen}
		}
		out[b.Name] = t
	}
	return out
}

// InputType names the IEC type an input delivers — for a manifest tag with
// no type: that no program declares, so it can still start at the zero of
// the right type (runtime.TagDef.DriverType). An elementary Logix type is
// its IEC namesake, a UDT is the TYPE `naut eip import` generated for it,
// an array is ARRAY[0..n-1] OF either, and the online companion is BOOL.
// "" for a name the driver does not deliver or a Logix type IEC has no
// spelling for.
func (d *Driver) InputType(name string) string {
	if name != "" && name == d.onlineTag {
		return "BOOL"
	}
	for _, b := range d.manifest.Tags {
		if b.Name != name {
			continue
		}
		elem := b.Type
		switch b.Type {
		case "BOOL", "SINT", "INT", "DINT", "LINT", "USINT", "UINT", "UDINT", "ULINT",
			"REAL", "LREAL", "BYTE", "WORD", "DWORD", "LWORD", "STRING":
		default:
			if _, isElem := elementaryCode(b.Type); isElem {
				return "" // a Logix-only elementary (STIME, DATE, …)
			}
			if _, ok := d.defs[b.Type]; !ok {
				return ""
			}
		}
		if b.ArrayLen > 0 {
			return fmt.Sprintf("ARRAY[0..%d] OF %s", b.ArrayLen-1, elem)
		}
		return elem
	}
	return ""
}

// OutputNames returns the nautilus tag names of writable bindings — for
// runtime.Options.Outputs.
func (d *Driver) OutputNames() []string {
	out := make([]string, 0, len(d.byName))
	for n := range d.byName {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Start launches the connection/poll loop. It returns immediately; use
// Health to observe connection state.
func (d *Driver) Start(ctx context.Context) {
	ctx, d.cancel = context.WithCancel(ctx)
	d.done = make(chan struct{})
	d.wmu.Lock()
	d.baseline = !d.sawShut.Load() // a standby has none (#606)
	d.holdBaseline = false
	d.wmu.Unlock()
	d.started.Store(true)
	go d.run(ctx)
}

// RetryRefused asks the driver to read again, from its next poll, what
// the controller refused: struct roots it reads member by member and the
// members it took as never readable. Call it when the controller's
// program may have changed (a download, an online edit): a refusal is
// remembered as for good, and a controller in the middle of a download
// refuses what it will serve again once it is done (#1629). Members stay
// Bad until a read settles them. Safe from any goroutine; a new session
// forgets the refusals too.
func (d *Driver) RetryRefused() { d.recheck.Store(true) }

// forgetRefusals drops the refusal memo, keeping unreadable: each binding
// that had refused members is rechecking until a poll settles it. Run
// goroutine only.
func (d *Driver) forgetRefusals() {
	for b, dead := range d.deadLeaves {
		if len(dead) > 0 {
			d.rechecking[b] = true
		}
	}
	d.deadLeaves = map[string]map[string]bool{}
	d.leafMode = map[string]bool{}
	d.mu.Lock()
	d.leafModeN = 0
	d.mu.Unlock()
}

// settleRefused clears the refused marks a read has disproved: the one
// member of binding (its path by nautilus names), or (member "") every
// member under it. Run goroutine only, for a binding that is rechecking.
func (d *Driver) settleRefused(binding, member string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if member != "" {
		p := memberPath(binding, member)
		if d.unreadable[p] {
			delete(d.unreadable, p)
			d.refusedRev++
		}
		return
	}
	for p := range d.unreadable {
		if strings.HasPrefix(p, binding+".") || strings.HasPrefix(p, binding+"[") {
			delete(d.unreadable, p)
			d.refusedRev++
		}
	}
}

// Stop tears the driver down.
func (d *Driver) Stop() {
	if d.cancel != nil {
		d.cancel()
		<-d.done
	}
}

// driverStats accumulates the poll-loop counters Health reports. Guarded by
// d.mu (poll counters are bumped under the lock alongside the snapshot).
type driverStats struct {
	polls      uint64
	pollErrors uint64
	reconnects uint64
	sinceMs    int64 // ms epoch of the last connect/disconnect transition
	lastPollMs int64 // ms epoch of the last successful poll
	lastPollUs int64 // how long the last successful poll's reads took (µs)
}

// Health reports connection state and poll-loop counters for diagnostics and
// HMI driver-status cards. The first two fields are the original contract;
// the rest are additive.
type Health struct {
	Connected bool   `json:"connected"`
	LastError string `json:"lastError,omitempty"`

	Host string `json:"host"`
	Slot int    `json:"slot"`

	Tags       int    `json:"tags"`       // input bindings polled
	LeafMode   int    `json:"leafMode"`   // struct bindings read member-wise
	Polls      uint64 `json:"polls"`      // successful poll cycles
	PollErrors uint64 `json:"pollErrors"` // failed poll cycles
	Reconnects uint64 `json:"reconnects"` // transport reconnects
	SinceMs    int64  `json:"sinceMs"`    // last connect/disconnect (epoch ms)
	LastPollMs int64  `json:"lastPollMs"` // last successful poll (epoch ms)
	// LastPollUs is how long the last successful poll cycle's reads took,
	// request to answer: the controller's EtherNet/IP read latency as this
	// driver sees it, not anything about the controller's own scan.
	LastPollUs int64 `json:"lastPollUs"`
	// Primed: every scan class has completed a poll since this connection
	// came up — the snapshot holds a whole read, not the first part of one.
	// A tag that failed its read does not hold this back.
	Primed bool `json:"primed"`
}

// Health returns the current connection health and poll counters.
func (d *Driver) Health() Health {
	d.mu.Lock()
	defer d.mu.Unlock()
	h := Health{
		Connected:  d.connected,
		Primed:     d.primed,
		Host:       d.host,
		Slot:       d.slot,
		Tags:       len(d.inputs),
		LeafMode:   d.leafModeN,
		Polls:      d.stats.polls,
		PollErrors: d.stats.pollErrors,
		Reconnects: d.stats.reconnects,
		SinceMs:    d.stats.sinceMs,
		LastPollMs: d.stats.lastPollMs,
		LastPollUs: d.stats.lastPollUs,
	}
	if d.lastErr != nil {
		h.LastError = d.lastErr.Error()
	}
	return h
}

// ── io.Driver ────────────────────────────────────────────────────────────

// ReadInputs returns the latest polled snapshot, plus the online companion
// when the driver has one (WithOnlineTag).
//
// Before Start it errors ("not connected yet"), so a driver that was wired
// up and never started fails loudly instead of scanning on nothing — the
// Sparkplug host's and modbus's rule. Once started it never errors: a
// controller that is down delivers what it last delivered (nothing, before
// the first connect) with the companion false, and the runtime's per-tag
// quality comes from Quality below. It used to error until the first
// connect, which in a drivers: set failed the WHOLE merged read (io.Multi)
// and so starved every other driver's inputs — the local I/O of a project
// whose Logix partner happened to be down at boot stopped with it.
func (d *Driver) ReadInputs() (nio.Values, error) {
	if !d.started.Load() {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.lastErr != nil {
			return nil, d.lastErr
		}
		return nil, fmt.Errorf("eip: %s not connected yet", d.host)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make(nio.Values, len(d.snapshot)+1)
	for k, v := range d.snapshot {
		out[k] = v
	}
	if d.onlineTag != "" {
		out[d.onlineTag] = d.connected && d.primed
	}
	return out, nil
}

// Quality reports, per tag, the non-Good verdicts (io.QualityReporter): a
// binding never delivered is NotConnected, and one delivered while the
// controller is not connected now is Stale — its last value, held. A tag
// whose last read failed while the session stayed up is Bad, its last good
// value held, until a read succeeds (modbus's rule for a failed block on a
// live connection). The companion is the driver's own truth and always
// Good. Before this the runtime could only infer staleness from a failed
// read, which this driver stopped reporting once it had delivered
// anything: a controller that had dropped read Good on every tag it had
// ever polled, and a tag that failed to read on a live session (#862)
// kept its old value as Good.
func (d *Driver) Quality() map[string]nio.Quality {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out map[string]nio.Quality
	for _, c := range d.classes {
		for _, b := range c.bindings {
			_, delivered := d.snapshot[b.Name]
			var q nio.Quality
			switch {
			case !delivered:
				q = nio.NotConnected
			case !d.connected:
				q = nio.Stale
			case d.failed[b.Name]:
				q = nio.Bad
			default:
				continue
			}
			if out == nil {
				out = map[string]nio.Quality{}
			}
			out[b.Name] = q
		}
	}
	// A member the controller refuses is no reading at all: the zero the
	// struct carries in its place is Bad, member by member, while the rest
	// of the struct stays as good as its delivery.
	for path := range d.unreadable {
		if out == nil {
			out = map[string]nio.Quality{}
		}
		out[path] = nio.Bad
	}
	return out
}

var _ nio.QualityReporter = (*Driver)(nil)

// RefusedRevision moves whenever a member is newly found refused
// (io.RefusalReporter): before the poll that found it publishes its zero.
func (d *Driver) RefusedRevision() uint64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.refusedRev
}

// RefusedMembers lists the members the controller refuses to serve, as
// member paths under their tag's name, sorted (io.RefusalReporter).
func (d *Driver) RefusedMembers() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.unreadable) == 0 {
		return nil
	}
	out := make([]string, 0, len(d.unreadable))
	for p := range d.unreadable {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

var _ nio.RefusalReporter = (*Driver)(nil)

// WriteOutputs queues changed values for the writer goroutine. Unknown or
// non-writable names are ignored (the runtime hands us exactly the Outputs
// list it was configured with). While the write gate is closed nothing is
// queued (see SetWriteGate).
func (d *Driver) WriteOutputs(vals nio.Values) error {
	if !d.gateOpen() {
		return nil
	}
	d.wmu.Lock()
	changed := false
	baseline := d.baseline
	recordOnly := baseline && d.holdBaseline
	d.baseline = false
	aware := d.scanAware.Load()
	for name, v := range vals {
		if _, ok := d.byName[name]; !ok {
			continue
		}
		if _, waiting := d.undecided[name]; waiting {
			// still waiting for a push computed from its live read: the
			// latest value is the one to decide with, baseline push or not
			d.undecided[name] = v
			if d.decideLocked(name, aware) {
				changed = true
			}
			continue
		}
		if recordOnly {
			// Record, never send. A command already queued keeps it.
			if _, queued := d.pending[name]; !queued {
				d.written[name] = v
			}
			continue
		}
		if baseline {
			if _, queued := d.pending[name]; queued {
				continue
			}
			d.undecided[name] = v
			if d.decideLocked(name, aware) {
				changed = true
			}
			continue
		}
		if prev, ok := d.written[name]; ok && equalValue(prev, v) {
			continue
		}
		if prev, ok := d.pending[name]; ok && equalValue(prev, v) {
			continue
		}
		d.pending[name] = v
		changed = true
	}
	d.wmu.Unlock()
	if changed {
		d.kickWriter()
	}
	return nil
}

// decideAtPoll settles the waiting outputs of a driver no runtime drives
// (no BeginScan): the connection is primed, so what the poll read is live.
// With a runtime, the decision is made on a push from a scan instead.
func (d *Driver) decideAtPoll() {
	if d.scanAware.Load() {
		return
	}
	d.wmu.Lock()
	queued := false
	for name := range d.undecided {
		if d.decideLocked(name, false) {
			queued = true
		}
	}
	d.wmu.Unlock()
	if queued {
		d.kickWriter()
	}
}

func (d *Driver) kickWriter() {
	select {
	case d.wkick <- struct{}{}:
	default:
	}
}

// decideLocked settles one undecided output against what the controller
// holds, when a live read of it is at hand: recorded when it holds the
// program's value, queued as one command when it does not (a struct: the
// members that differ, against what the controller was read to hold), and
// queued whole when the output cannot be read back. Reports whether it
// queued. aware: a runtime drives the driver, so only what BeginScan froze
// counts; otherwise the latest live poll does. Caller holds wmu.
func (d *Driver) decideLocked(name string, aware bool) bool {
	v, ok := d.undecided[name]
	if !ok {
		return false
	}
	var dev any
	var unread bool
	if aware {
		if !d.scanLive {
			return false
		}
		dev, unread = d.scanRead[name], d.scanUnread[name]
	} else {
		var live bool
		dev, unread, live = d.liveNow(name)
		if !live {
			return false
		}
	}
	delete(d.undecided, name)
	if unread {
		d.pending[name] = v // cannot be read back: written once, as before
		return true
	}
	if !d.differs(d.byName[name], v, dev) {
		d.written[name] = v
		return false
	}
	if _, isStruct := dev.(ir.Value); isStruct && dev.(ir.Value).Kind == ir.TypeStruct {
		d.written[name] = dev // what the controller holds: only the members that differ go out
	}
	d.pending[name] = v
	return true
}

// liveNow is the latest read of an output on a primed connection, for a
// driver with no runtime driving it. live is false until every class has
// polled on this connection.
func (d *Driver) liveNow(name string) (dev any, unread, live bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.connected || !d.primed {
		return nil, false, false
	}
	dev, unread = d.readOf(name)
	return dev, unread, true
}

// readOf is the snapshot's value for an output, or unread when it has none
// to trust (not polled, or its last read failed). Caller holds mu.
func (d *Driver) readOf(name string) (any, bool) {
	v, ok := d.snapshot[name]
	if !ok || d.failed[name] {
		return nil, true
	}
	return v, false
}

// BeginScan is the driver's io.ScanBeginner: the runtime calls it before it
// reads this scan's inputs, so the push that scan makes was computed from
// what the controller has answered by now. It freezes that for the start-up
// baseline, which decides only on such a push, never on one computed from
// init values before the first read (#1123), and asks the runtime for the
// whole output set when an output is waiting and decidable.
func (d *Driver) BeginScan() {
	d.scanAware.Store(true)
	d.wmu.Lock()
	armed := d.baseline
	waiting := len(d.undecided) > 0
	d.wmu.Unlock()
	if !armed && !waiting {
		d.wmu.Lock()
		d.scanLive, d.scanRead, d.scanUnread = false, nil, nil
		d.wmu.Unlock()
		return
	}
	read := map[string]any{}
	unread := map[string]bool{}
	d.mu.Lock()
	live := d.connected && d.primed
	if live {
		for name := range d.byName {
			if v, u := d.readOf(name); u {
				unread[name] = true
			} else {
				read[name] = v
			}
		}
	}
	d.mu.Unlock()
	d.wmu.Lock()
	d.scanLive, d.scanRead, d.scanUnread = live, read, unread
	if live && len(d.undecided) > 0 {
		d.wanted.Store(true) // a waiting output is decidable: push it
	}
	d.wmu.Unlock()
}

// DisarmBaseline makes the next WriteOutputs a command rather than the
// start-up baseline (io.BaselineDisarmer): a driver swapped into a running
// set starts from the current commands. Call it after Start.
func (d *Driver) DisarmBaseline() {
	d.wmu.Lock()
	d.baseline = false
	d.wmu.Unlock()
}

// HoldBaseline makes the start-up baseline record and never send, whatever
// the controller holds (io.BaselineHolder): a driver swapped in under
// HoldOutputsOnSwap. Call it after Start.
func (d *Driver) HoldBaseline() {
	d.wmu.Lock()
	d.holdBaseline = true
	d.wmu.Unlock()
}

// Started reports whether Start has run (io.StartReporter).
func (d *Driver) Started() bool { return d.started.Load() }

// differs reports whether the controller's read dev is not the program's
// value v for binding b. A scalar is compared as the bytes it would be
// written as, so a REAL that rounds the same is equal. A struct is compared
// over the members the driver writes (elementary, not strings or arrays),
// the way writeStructLeaves walks them.
func (d *Driver) differs(b TagBinding, v, dev any) bool {
	if code, isElem := elementaryCode(b.Type); isElem && b.ArrayLen == 0 {
		return !scalarBytesEqual(code, scalarOf(v), scalarOf(dev))
	}
	iv, ok1 := v.(ir.Value)
	dv, ok2 := dev.(ir.Value)
	td, ok3 := d.typeDef(b.Type)
	if !ok1 || !ok2 || !ok3 {
		return true
	}
	return d.leavesDiffer(td, iv, dv)
}

func (d *Driver) leavesDiffer(td TypeDef, v, dev ir.Value) bool {
	if v.Kind != ir.TypeStruct || dev.Kind != ir.TypeStruct {
		return true
	}
	for i, f := range td.Fields {
		if i >= len(v.Fld) || i >= len(dev.Fld) {
			break
		}
		if code, isElem := elementaryCode(f.Type); isElem && f.ArrayLen == 0 {
			if !scalarBytesEqual(code, plainScalar(v.Fld[i]), plainScalar(dev.Fld[i])) {
				return true
			}
			continue
		}
		if sub, ok := d.typeDef(f.Type); ok && f.ArrayLen == 0 {
			if d.leavesDiffer(sub, v.Fld[i], dev.Fld[i]) {
				return true
			}
		}
	}
	return false
}

// scalarBytesEqual compares two scalars as the bytes written for code.
func scalarBytesEqual(code uint16, a, b any) bool {
	ab, err1 := logix.EncodeScalar(code, a)
	bb, err2 := logix.EncodeScalar(code, b)
	return err1 == nil && err2 == nil && bytes.Equal(ab, bb)
}

// ── write gate ───────────────────────────────────────────────────────

// SetWriteGate installs the write gate: commands leave the driver only
// while gate() is true. `naut run` wires it to redundancy leadership
// (leader.Elector.IsLeader); io.Multi fans it out. Reads are unaffected.
//
// The gate is checked when a command is handed over (WriteOutputs) and
// again when the queue is flushed, before every tag and every member
// write of a struct: a replica that queued commands as leader while the
// controller was down, or that a broken flush re-queued, must not send
// them once the controller is back if it has lost leadership meanwhile
// (#607, the Modbus driver's #595). A closed gate drops the queue, and the
// rest of a flush it closes partway through; a dropped command is
// forgotten and asked for again (OutputsWanted).
//
// While the gate is closed another replica may lead and write the same
// tags, so nothing this driver wrote is trusted to still be there: the
// first look that finds the gate open again forgets every written value
// (and anything still queued from the previous term) and asks the runtime
// for the outputs, so the next push sends every output with the
// program's value, changed or not (#605, the Modbus driver's #600). A
// struct then goes out member by member in full. The driver has no
// start-up baseline, so a replica that started as a standby commands
// every output on its first takeover too (#606).
//
// A func cannot say it changed, so the driver sees the gate close and
// reopen by looking at it (gateOpen): on every WriteOutputs and flush, on
// every connect attempt, and at least once a second otherwise, while
// connected and while waiting out the reconnect backoff. A gate that
// closes and reopens between two looks is not seen: one shorter than
// about a second, or than one connect attempt while the controller is
// down (the dial gives up after 10 s; the browse and validation that
// follow it on a controller that answers are not timed).
func (d *Driver) SetWriteGate(gate func() bool) {
	d.gateMu.Lock()
	d.writeGate = gate
	d.gateMu.Unlock()
}

// SetSendGate installs a pair's gate with its send budget (io.SendGated,
// design §3.4): read immediately before every write request (each scalar,
// each struct member), which gets the budget as its deadline; a request
// still unanswered at its deadline resets the session's socket
// (SO_LINGER 0), and the session is dialed again.
func (d *Driver) SetSendGate(g nio.SendGate) {
	d.gateMu.Lock()
	d.sendGate = g
	d.gateMu.Unlock()
}

// PlainWriteGate marks this driver's write gate as only a gate
// (io.PlainGated): open, it acts as with none. naut run gives it one in a
// project without redundancy too, open while the scans are live (#625).
func (d *Driver) PlainWriteGate() {}

var _ nio.PlainGated = (*Driver)(nil)

// gateOpen reports whether commands may leave the driver right now. Every
// call is also a look at the gate (see SetWriteGate): the first look that
// finds it open again after one found it closed forgets every written and
// queued value and asks for the outputs. Callers do not hold wmu.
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
	// and so cannot queue against the previous term's written.
	if open && term != 0 && d.leaseTerm.Load() == 0 {
		d.leaseTerm.CompareAndSwap(0, term) // the first term seen: nothing to forget
	}
	moved := open && term != 0 && d.leaseTerm.Load() != term
	if shut := d.gateShut.Load(); shut == open || moved {
		d.turnMu.Lock()
		switch {
		case !open && !d.gateShut.Load():
			d.gateShut.Store(true)
			d.sawShut.Store(true)
			d.wmu.Lock()
			d.baseline = false // a standby has no baseline (#606)
			d.wmu.Unlock()
		case open && (d.gateShut.Load() || term != 0 && d.leaseTerm.Load() != term):
			d.forgetWritten()
			if term != 0 {
				d.leaseTerm.Store(term)
			}
			d.gateShut.Store(false)
			d.wanted.Store(true)
			d.log.Info("eip: write gate open again; every output goes out with the next push", "host", d.host)
		}
		d.turnMu.Unlock()
	}
	return open, budget, term
}

// forgetWritten empties written and pending and starts a new term: no
// value is the on-change reference any more, and no command from the
// previous term is sent in this one.
func (d *Driver) forgetWritten() {
	d.wmu.Lock()
	clear(d.written)
	clear(d.pending)
	clear(d.undecided)
	d.term++
	d.wmu.Unlock()
}

// OutputsWanted is the driver's io.OutputsRequester: true once after it
// forgot commands (the write gate dropped them, or reopened), so the
// runtime hands it every output on the next scan.
func (d *Driver) OutputsWanted() bool {
	return d.wanted.Load() && d.wanted.Swap(false)
}

// InputsReady is the driver's io.InputsReadier. Its one source is the
// controller connection: ready once the first connection's priming poll of
// every scan class is over, or the first connect attempt failed, or the
// first connection broke before it primed. A driver with no inputs is ready
// at once. Sticky: a later disconnect does not take it back. An atomic load.
func (d *Driver) InputsReady() bool {
	return d.settled.Load() || len(d.inputs) == 0
}

var (
	_ nio.InputsReadier                      = (*Driver)(nil)
	_ nio.OutputsRequester                   = (*Driver)(nil)
	_ interface{ SetWriteGate(func() bool) } = (*Driver)(nil)
	_ nio.SendGated                          = (*Driver)(nil)
)

// ── connection / poll loop ──────────────────────────────────────────────

type session struct {
	ctrl     *logix.Controller
	registry *logix.Registry
	browse   *logix.BrowseResult
	// liveType maps manifest type name -> live template (validated).
	liveType map[string]*logix.Template
}

func (d *Driver) run(ctx context.Context) {
	defer close(d.done)
	backoff := time.Second
	everConnected := false
	for ctx.Err() == nil {
		d.gateOpen() // a look (see SetWriteGate), on every connect attempt
		sess, err := d.connect(ctx)
		if err != nil {
			d.setErr(err)
			d.settled.Store(true) // a failed first attempt counts (InputsReady)
			d.log.Warn("eip: connect failed", "host", d.host, "error", err, "retryIn", backoff)
			if !d.backoffWait(ctx, backoff) {
				return
			}
			if backoff < 30*time.Second {
				backoff *= 2
			}
			continue
		}
		backoff = time.Second
		d.mu.Lock()
		d.connected, d.lastErr = true, nil
		d.primed = false
		d.stats.sinceMs = time.Now().UnixMilli()
		if everConnected {
			d.stats.reconnects++
		}
		everConnected = true
		d.mu.Unlock()
		d.log.Info("eip: connected", "host", d.host, "slot", d.slot, "tags", len(d.inputs))
		// A new session may be a new program (the connection dropped for a
		// download): what the last one refused is asked again.
		d.recheck.Store(false)
		d.forgetRefusals()

		d.serve(ctx, sess)
		d.settled.Store(true) // a connection that broke before it primed counts too (InputsReady)

		_ = sess.ctrl.Close()
		d.mu.Lock()
		d.connected = false
		d.primed = false
		d.stats.sinceMs = time.Now().UnixMilli()
		d.mu.Unlock()
	}
}

// gateLookEvery bounds the time between two looks at the write gate while
// nothing else looks sooner: the serve loop's idle wake and the reconnect
// backoff (see SetWriteGate).
const gateLookEvery = time.Second

// backoffWait waits wait between connect attempts, looking at the write
// gate at least every gateLookEvery meanwhile, so a loss and regain of
// leadership during a long backoff is seen. False when ctx ended.
func (d *Driver) backoffWait(ctx context.Context, wait time.Duration) bool {
	t := time.NewTimer(wait)
	defer t.Stop()
	look := time.NewTicker(gateLookEvery)
	defer look.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-t.C:
			return true
		case <-look.C:
			d.gateOpen() // see SetWriteGate
		}
	}
}

// connect dials, browses, and validates the manifest against the live
// controller.
func (d *Driver) connect(ctx context.Context) (*session, error) {
	opts := []logix.Option{logix.WithSlot(d.slot), logix.WithLogger(d.log)}
	if d.port != 0 {
		opts = append(opts, logix.WithPort(d.port))
	}
	dialCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ctrl, err := logix.Dial(dialCtx, d.host, opts...)
	if err != nil {
		return nil, err
	}
	browse, err := ctrl.Browse(ctx)
	if err != nil {
		_ = ctrl.Close()
		return nil, fmt.Errorf("eip: browse %s: %w", d.host, err)
	}
	sess := &session{
		ctrl:     ctrl,
		registry: logix.NewRegistry(browse.Templates),
		browse:   browse,
		liveType: map[string]*logix.Template{},
	}
	if err := d.validate(sess); err != nil {
		_ = ctrl.Close()
		return nil, err
	}
	return sess, nil
}

// validate checks every binding against the live tag list and every manifest
// type against the live template. Drift fails the connection with a message
// pointing at re-import.
func (d *Driver) validate(sess *session) error {
	symbols := map[string]logix.Symbol{}
	for _, s := range sess.browse.Symbols {
		symbols[strings.ToUpper(s.Name)] = s
	}
	var problems []string
	for _, b := range d.inputs {
		if b.WriteDevice != "" && !rootKnown(symbols, b.WriteDevice) {
			problems = append(problems, fmt.Sprintf("tag %q (where %s is written) not found on controller", b.WriteDevice, b.Name))
		}
		sym, ok := symbols[strings.ToUpper(b.Device)]
		if !ok {
			if !rootKnown(symbols, b.Device) {
				problems = append(problems, fmt.Sprintf("tag %q not found on controller", b.Device))
			}
			continue
		}
		if _, isElem := elementaryCode(b.Type); isElem || b.Type == "STRING" {
			continue
		}
		tmpl, ok := sess.browse.Templates[sym.TemplateID()]
		if !ok {
			problems = append(problems, fmt.Sprintf("tag %q: template 0x%x not uploaded", b.Device, sym.TemplateID()))
			continue
		}
		if tmpl.Name != b.Type {
			problems = append(problems, fmt.Sprintf("tag %q is %s on the controller, manifest says %s", b.Device, tmpl.Name, b.Type))
		}
	}
	for _, td := range d.manifest.Types {
		tmpl, ok := sess.browse.TemplateByName(td.Name)
		if !ok {
			problems = append(problems, fmt.Sprintf("type %q not found on controller", td.Name))
			continue
		}
		live := map[string]logix.Member{}
		for _, m := range tmpl.VisibleMembers() {
			live[m.Name] = m
		}
		for _, f := range td.Fields {
			if _, ok := live[f.deviceName()]; !ok {
				problems = append(problems, fmt.Sprintf("type %q lost member %q on the controller", td.Name, f.deviceName()))
			}
		}
		sess.liveType[td.Name] = tmpl
	}
	if len(problems) > 0 {
		return fmt.Errorf("eip: manifest does not match controller (re-run `naut eip import`):\n  %s",
			strings.Join(problems, "\n  "))
	}
	return nil
}

// rootKnown says whether the controller has the symbol a device path binds
// below: member paths ("Motor.Cfg") and array elements bind below a symbol,
// so their root is what must exist.
func rootKnown(symbols map[string]logix.Symbol, device string) bool {
	if _, ok := symbols[strings.ToUpper(device)]; ok {
		return true
	}
	root := device
	if i := strings.IndexAny(root, ".["); i > 0 && !strings.HasPrefix(root, "Program:") {
		root = root[:i]
	} else if strings.HasPrefix(root, "Program:") {
		if j := strings.IndexAny(root[strings.Index(root, ".")+1:], ".["); j >= 0 {
			root = root[:strings.Index(root, ".")+1+j]
		}
	}
	_, ok := symbols[strings.ToUpper(root)]
	return ok
}

// serve polls until the connection breaks or ctx ends: each scan class runs
// at its own interval over the shared connection, and queued writes flush
// between polls (Controller serializes requests internally).
func (d *Driver) serve(ctx context.Context, sess *session) {
	// Prime every class immediately so the snapshot fills without waiting a
	// full slow-class interval.
	for _, c := range d.classes {
		if !d.pollClass(ctx, sess, c.bindings) {
			return
		}
		c.next = time.Now().Add(c.rate)
	}
	d.mu.Lock()
	d.primed = true
	d.mu.Unlock()
	d.settled.Store(true)
	d.decideAtPoll()
	for {
		// At least once a second, so the write gate is looked at (see
		// SetWriteGate) when no class is due for longer than that.
		wake := gateLookEvery
		now := time.Now()
		for _, c := range d.classes {
			if until := c.next.Sub(now); until < wake {
				wake = until
			}
		}
		if wake < 0 {
			wake = 0
		}
		timer := time.NewTimer(wake)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-d.wkick:
			timer.Stop()
			if !d.flushWrites(ctx, sess) {
				return
			}
		case <-timer.C:
			d.gateOpen() // a look, even with nothing queued
			if !d.flushWrites(ctx, sess) {
				return
			}
			if d.recheck.Swap(false) {
				d.forgetRefusals()
			}
			now := time.Now()
			for _, c := range d.classes {
				if c.next.After(now) {
					continue
				}
				if !d.pollClass(ctx, sess, c.bindings) {
					return
				}
				c.next = time.Now().Add(c.rate)
			}
		}
	}
}

// pollClass reads one scan class's bindings and refreshes the snapshot.
// Returns false when the connection is broken.
func (d *Driver) pollClass(ctx context.Context, sess *session, bindings []TagBinding) (ok bool) {
	started := time.Now()
	defer func() {
		d.mu.Lock()
		if ok {
			d.stats.polls++
			d.stats.lastPollMs = time.Now().UnixMilli()
			d.stats.lastPollUs = time.Since(started).Microseconds()
		} else {
			d.stats.pollErrors++
		}
		d.mu.Unlock()
	}()
	// Batch elementary scalars through Multiple Service Packets.
	var batchTags []string
	batchBind := map[string]TagBinding{}
	sizes := map[string]int{}
	for _, b := range bindings {
		code, isElem := elementaryCode(b.Type)
		if !isElem || b.ArrayLen > 0 {
			continue
		}
		if t, ok := logix.TypeByCode(code); ok {
			batchTags = append(batchTags, b.Device)
			batchBind[b.Device] = b
			sizes[b.Device] = t.Size
		}
	}
	if len(batchTags) > 0 {
		for _, r := range sess.ctrl.ReadTags(ctx, batchTags, func(tag string) int { return sizes[tag] }) {
			b := batchBind[r.Tag]
			if r.Err != nil {
				d.tagError(b, r.Err)
				if sess.ctrl.Broken() {
					return false
				}
				continue
			}
			d.storeRaw(sess, b, r.RawTag)
		}
	}

	// Structs, strings, and arrays read individually (fragmented as needed).
	// Struct roots the controller refuses (AOI access restrictions) drop to
	// leaf mode permanently for this session.
	var leafBindings []TagBinding
	var refusedRoots []string
	for _, b := range bindings {
		_, isElem := elementaryCode(b.Type)
		if isElem && b.ArrayLen == 0 {
			continue
		}
		if d.leafMode[b.Name] {
			leafBindings = append(leafBindings, b)
			continue
		}
		count := uint16(1)
		if b.ArrayLen > 0 {
			count = uint16(b.ArrayLen)
		}
		raw, err := sess.ctrl.ReadTag(ctx, b.Device, count)
		if err != nil {
			if sess.ctrl.Broken() {
				d.tagError(b, err)
				return false
			}
			if !isElem && b.Type != "STRING" && b.ArrayLen == 0 {
				d.leafMode[b.Name] = true
				d.mu.Lock()
				d.leafModeN = len(d.leafMode)
				d.mu.Unlock()
				leafBindings = append(leafBindings, b)
				refusedRoots = append(refusedRoots, b.Name)
				d.log.Debug("eip: struct root read refused; switching to member reads",
					"tag", b.Name, "device", b.Device, "error", err)
				continue
			}
			d.tagError(b, err)
			continue
		}
		d.storeRaw(sess, b, raw)
		if d.rechecking[b.Name] {
			// The whole struct read: none of its members is refused now.
			delete(d.rechecking, b.Name)
			d.settleRefused(b.Name, "")
		}
	}
	// One line for the lot, not one per tag: a controller full of AOI
	// instances refuses dozens of these at once, and it is routine (#1629).
	if len(refusedRoots) > 0 {
		d.log.Info("eip: whole-struct reads refused by the controller (AOI or UDT access); reading these member by member",
			"count", len(refusedRoots), "tags", sample(refusedRoots))
	}
	return d.pollLeaves(ctx, sess, leafBindings)
}

// sample names at most five of names, sorted, and how many more there
// are: enough to recognise in a log line, never a wall of text.
func sample(names []string) string {
	s := append([]string(nil), names...)
	sort.Strings(s)
	if len(s) <= 5 {
		return strings.Join(s, ", ")
	}
	return strings.Join(s[:5], ", ") + fmt.Sprintf(", … (+%d)", len(s)-5)
}

// storeRaw decodes one read and publishes it into the snapshot.
func (d *Driver) storeRaw(sess *session, b TagBinding, raw logix.RawTag) {
	lv, err := sess.registry.Decode(raw)
	if err != nil {
		d.tagError(b, err)
		return
	}
	v, err := d.toIR(b.Type, b.ArrayLen, lv)
	if err != nil {
		d.tagError(b, err)
		return
	}
	d.publish(b.Name, v)
}

// publish stores a good read and clears the tag's failed mark.
func (d *Driver) publish(name string, v any) {
	d.mu.Lock()
	d.snapshot[name] = v
	delete(d.failed, name)
	d.mu.Unlock()
}

// tagError records a failed read: the tag keeps its last good value and
// reads Bad until the next good read (see Quality).
func (d *Driver) tagError(b TagBinding, err error) {
	d.mu.Lock()
	if d.failed == nil {
		d.failed = map[string]bool{}
	}
	d.failed[b.Name] = true
	d.mu.Unlock()
	d.setErr(fmt.Errorf("%s (%s): %w", b.Name, b.Device, err))
	d.log.Warn("eip: tag read failed", "tag", b.Name, "device", b.Device, "error", err)
}

func (d *Driver) setErr(err error) {
	d.mu.Lock()
	d.lastErr = err
	d.mu.Unlock()
}

// errGateClosed stops a flush, or a struct write partway, when the write
// gate has closed; errNewTerm when it has reopened since the flush took
// its queue, whose commands that reopen forgot (they belong to the
// previous term; the push that answers the reopen sends this term's).
var (
	errGateClosed = errors.New("eip: write gate closed")
	errNewTerm    = errors.New("eip: write gate reopened")
)

// goOn looks at the gate before a write of the flush that took its queue
// in term: nil to send it, errGateClosed or errNewTerm to stop.
func (d *Driver) goOn(term uint64) error {
	_, cancel, err := d.send(context.Background(), term)
	if err == nil {
		cancel()
	}
	return err
}

// send is goOn immediately before one request (design §3.4): it reads the
// gate once and returns the request's context, bounded by the gate's send
// budget and marked fenced, so the transport resets its socket if the
// request is still unanswered at that deadline.
func (d *Driver) send(ctx context.Context, term uint64) (context.Context, context.CancelFunc, error) {
	deadline, _, ok, done := fence.Begin(d.look, time.Now()) // the budget counts from before the read
	if !ok || !fence.Started(deadline, time.Now()) {
		done()
		return nil, nil, errGateClosed
	}
	d.wmu.Lock()
	newTerm := d.term != term
	d.wmu.Unlock()
	if newTerm {
		done()
		return nil, nil, errNewTerm
	}
	sctx, cancel := fence.Context(ctx, deadline)
	sctx = fence.WithDevice(sctx, d.CutDriver("ethernet-ip"))
	// The caller's cancel, after the request has returned (answered,
	// failed, or its socket reset), ends the send for a drain.
	return sctx, func() { cancel(); done() }, nil
}

// flushWrites pushes pending writes to the controller, in tag-name order.
// Returns false when the connection broke.
//
// The gate is checked again here, not only when the command was queued: a
// replica that lost leadership during an outage must not send what it
// queued while it led, nor what a broken flush re-queued (#607). It is
// checked before every tag and every member write of a struct, so a long
// flush stops once the gate closes. Dropped commands are forgotten (not
// kept as written) and asked for (OutputsWanted), so the push after the
// gate reopens commands them again. A drop is not a failure: no error is
// recorded. A flush that finds the gate reopened since it took its queue
// sends none of the rest either: the reopen forgot them as the previous
// term's, and the push that answers it sends this term's values.
func (d *Driver) flushWrites(ctx context.Context, sess *session) bool {
	d.wmu.Lock()
	if len(d.pending) == 0 {
		d.wmu.Unlock()
		return true
	}
	work := d.pending
	d.pending = map[string]any{}
	term := d.term
	d.wmu.Unlock()
	names := make([]string, 0, len(work))
	for name := range work {
		names = append(names, name)
	}
	sort.Strings(names)

	// drop forgets what this flush dropped. A tag WriteOutputs has queued
	// again since is left to that command, and after a reopen (a new term)
	// nothing of this flush's is left to forget.
	drop := func(dropped []string) {
		d.wmu.Lock()
		if d.term == term {
			for _, n := range dropped {
				if _, again := d.pending[n]; !again {
					delete(d.written, n)
				}
			}
		}
		d.wmu.Unlock()
		d.wanted.Store(true) // the commands it dropped: ask for them
		d.log.Warn("eip: write gate closed; queued writes dropped", "host", d.host, "count", len(dropped))
	}

	ok := true
	for i, name := range names {
		v := work[name]
		if err := d.goOn(term); err != nil {
			if errors.Is(err, errGateClosed) {
				drop(names[i:])
			}
			return true
		}
		b := d.byName[name]
		if held, err := d.writeOne(ctx, sess, b, v, term); err != nil {
			if errors.Is(err, errGateClosed) {
				// Some of the struct's members may have gone out: forgetting
				// it makes the next write send every member.
				drop(names[i:])
				return true
			}
			if errors.Is(err, errNewTerm) {
				return true // the reopen forgot it, and the rest
			}
			d.setErr(fmt.Errorf("write %s: %w", name, err))
			d.log.Warn("eip: write failed", "tag", name, "device", b.Device, "error", err)
			if sess.ctrl.Broken() {
				// Requeue the write that broke and every one after it, in
				// send order, and retry after reconnect (#608). The writes
				// before it were answered, confirmed or refused: a re-send
				// would put back a value another client may have written
				// since. A struct the break cut partway keeps the members
				// the controller confirmed as written, so only the rest go
				// again. A tag queued again during the flight keeps its
				// newer value (last value wins). Not after a reopen: those
				// were the previous term's.
				d.wmu.Lock()
				if d.term == term {
					if held != nil {
						d.written[name] = held
					}
					for _, n := range names[i:] {
						if _, exists := d.pending[n]; !exists {
							d.pending[n] = work[n]
						}
					}
				}
				d.wmu.Unlock()
				ok = false
				break
			}
			continue
		}
		d.wmu.Lock()
		if d.term == term {
			d.written[name] = v
		}
		d.wmu.Unlock()
	}
	return ok
}

// writeOne writes a single nautilus value to the device: elementary scalars
// directly, struct values as per-leaf symbolic writes of the members that
// changed since the last write (all members on the first write), each
// after a look at the gate (goOn) for the flush that took it in term.
//
// When a struct write fails partway, held is what the controller is known
// to hold now: the members confirmed in this write at their new values,
// the rest as last written (unknown, and so sent again, where nothing was
// written before). It is nil for a scalar.
func (d *Driver) writeOne(ctx context.Context, sess *session, b TagBinding, v any, term uint64) (held any, err error) {
	dev := b.Device
	if b.WriteDevice != "" {
		dev = b.WriteDevice
	}
	if code, isElem := elementaryCode(b.Type); isElem && b.ArrayLen == 0 {
		data, err := logix.EncodeScalar(code, scalarOf(v))
		if err != nil {
			return nil, err
		}
		sctx, cancel, err := d.send(ctx, term)
		if err != nil {
			return nil, err
		}
		defer cancel()
		return nil, sess.ctrl.WriteTag(sctx, dev, code, 1, data)
	}
	iv, ok := v.(ir.Value)
	if !ok {
		return nil, fmt.Errorf("eip: compound tag needs ir.Value, got %T", v)
	}
	var prev *ir.Value
	d.wmu.Lock()
	if p, ok := d.written[b.Name].(ir.Value); ok {
		prev = &p
	}
	d.wmu.Unlock()
	td, ok := d.typeDef(b.Type)
	if !ok {
		return nil, fmt.Errorf("eip: cannot write type %q", b.Type)
	}
	h := heldFrom(iv, prev)
	if err := d.writeStructLeaves(ctx, sess, dev, td, iv, &h, term); err != nil {
		return h, err
	}
	return nil, nil
}

// heldFrom is a copy of v's shape holding, per elementary leaf, the value
// last written (prev) or, where there is none, the zero ir.Value, which
// equals nothing: what the controller is known to hold before a write of
// v. writeStructLeaves updates it as each member is confirmed.
func heldFrom(v ir.Value, prev *ir.Value) ir.Value {
	if v.Kind != ir.TypeStruct {
		if prev != nil {
			return *prev
		}
		return ir.Value{}
	}
	out := v
	out.Fld = make([]ir.Value, len(v.Fld))
	for i := range v.Fld {
		var p *ir.Value
		if prev != nil && prev.Kind == ir.TypeStruct && i < len(prev.Fld) {
			p = &prev.Fld[i]
		}
		out.Fld[i] = heldFrom(v.Fld[i], p)
	}
	return out
}

func (d *Driver) typeDef(name string) (TypeDef, bool) {
	for _, t := range d.manifest.Types {
		if t.Name == name {
			return t, true
		}
	}
	return TypeDef{}, false
}

// writeStructLeaves walks manifest fields, writing the elementary leaves
// that differ from held symbolically ("Device.Field.Sub"), and records each
// one the controller confirmed in held. Nested structs recurse; strings and
// arrays inside structs are read-only for now.
func (d *Driver) writeStructLeaves(ctx context.Context, sess *session, devPath string, td TypeDef, v ir.Value, held *ir.Value, term uint64) error {
	for i, f := range td.Fields {
		if i >= len(v.Fld) || i >= len(held.Fld) {
			break
		}
		fv := v.Fld[i]
		leaf := devPath + "." + f.deviceName()
		if code, isElem := elementaryCode(f.Type); isElem && f.ArrayLen == 0 {
			if scalarEqual(fv, held.Fld[i]) || scalarBytesEqual(code, plainScalar(fv), plainScalar(held.Fld[i])) {
				continue // held as the same bytes: a REAL that rounds the same
			}
			data, err := logix.EncodeScalar(code, plainScalar(fv))
			if err != nil {
				return fmt.Errorf("%s: %w", leaf, err)
			}
			sctx, cancel, err := d.send(ctx, term)
			if err != nil {
				return err
			}
			err = sess.ctrl.WriteTag(sctx, leaf, code, 1, data)
			cancel()
			if err != nil {
				return err
			}
			held.Fld[i] = fv
			continue
		}
		if sub, ok := d.typeDef(f.Type); ok && f.ArrayLen == 0 {
			if err := d.writeStructLeaves(ctx, sess, leaf, sub, fv, &held.Fld[i], term); err != nil {
				return err
			}
		}
		// Strings and array members: not written in v1.
	}
	return nil
}

// ── value conversion ─────────────────────────────────────────────────────

// toIR converts a decoded logix.Value into the runtime's ir.Value, shaped by
// the manifest type (field order follows the manifest/generated ST, values
// are matched by member name).
func (d *Driver) toIR(typeName string, arrayLen int, lv logix.Value) (any, error) {
	if arrayLen > 0 {
		if len(lv.Elems) == 0 {
			return nil, fmt.Errorf("expected array value for %s[%d]", typeName, arrayLen)
		}
		n := arrayLen
		if n > len(lv.Elems) {
			n = len(lv.Elems)
		}
		arr := make([]ir.Value, n)
		for i := 0; i < n; i++ {
			e, err := d.toIR(typeName, 0, lv.Elems[i])
			if err != nil {
				return nil, err
			}
			arr[i] = toValue(e)
		}
		return ir.Value{Kind: ir.TypeArray, Arr: arr}, nil
	}

	if _, isElem := elementaryCode(typeName); isElem || typeName == "STRING" {
		if lv.Scalar == nil {
			return nil, fmt.Errorf("expected scalar for %s, got %s", typeName, lv.Type)
		}
		return lv.Scalar, nil
	}

	// Struct: order fields per manifest, match by name.
	td, ok := d.typeDef(typeName)
	if !ok {
		return nil, fmt.Errorf("unknown manifest type %q", typeName)
	}
	sd := d.defs[typeName]
	byName := map[string]logix.Value{}
	for _, f := range lv.Fields {
		byName[f.Name] = f.Value
	}
	out := ir.Value{Kind: ir.TypeStruct, Struct: sd, Fld: make([]ir.Value, len(td.Fields))}
	for i, f := range td.Fields {
		fv, ok := byName[f.deviceName()]
		if !ok {
			return nil, fmt.Errorf("device value for %s missing member %s", typeName, f.deviceName())
		}
		conv, err := d.toIR(f.Type, f.ArrayLen, fv)
		if err != nil {
			return nil, err
		}
		out.Fld[i] = toValue(conv)
	}
	return out, nil
}

// toValue normalizes a conversion result (plain scalar or ir.Value) into an
// ir.Value.
func toValue(v any) ir.Value {
	switch x := v.(type) {
	case ir.Value:
		return x
	case bool:
		return ir.BoolVal(x)
	case int64:
		return ir.IntVal(x)
	case float64:
		return ir.RealVal(x)
	case string:
		return ir.StringVal(x)
	}
	return ir.Value{}
}

// scalarOf extracts a plain scalar from whatever the runtime handed us.
func scalarOf(v any) any {
	if iv, ok := v.(ir.Value); ok {
		return plainScalar(iv)
	}
	return v
}

func plainScalar(v ir.Value) any {
	switch v.Kind {
	case ir.TypeBool:
		return v.B
	case ir.TypeReal:
		return v.F
	case ir.TypeInt, ir.TypeTime:
		return v.I
	case ir.TypeString:
		return v.S
	}
	return nil
}

func scalarEqual(a, b ir.Value) bool {
	if a.Kind != b.Kind {
		return false
	}
	switch a.Kind {
	case ir.TypeBool:
		return a.B == b.B
	case ir.TypeReal:
		return a.F == b.F
	case ir.TypeInt, ir.TypeTime:
		return a.I == b.I
	case ir.TypeString:
		return a.S == b.S
	}
	return false
}

// equalValue compares two queued write values for on-change suppression.
func equalValue(a, b any) bool {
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
	default:
		return scalarEqual(a, b)
	}
}
