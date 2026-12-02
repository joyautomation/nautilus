// driver.go is the siemens field driver (#1500): a nautilus program's
// `type: siemens` driver, reading an S7 CPU's variables over its PLC Web
// API, and writing its writable tags through the write gate (write.go).
//
// One Web API session carries every scan class, and its requests go one
// at a time: one goroutine runs every class's rounds, earliest due first.
// A round is one bulk request (more when the class outgrows the body or
// batch limit) carrying the class's reads and the CPU's operating mode.
//
// The rules (lead-approved on #1500, from the bench numbers in
// issuecomment-7319665094, measured on one 1510SP FW 3.1, not a promise
// for every CPU):
//
//   - a round waits at most max(2 × its period, 1 s) for its answer;
//   - a round that fails (no answer in time, or an error) makes its
//     class's values Stale at once, and the next request goes out on a
//     fresh connection;
//   - two failed rounds in a row (any classes) make <name>__Online FALSE
//     and every value Stale; one round at a time then probes the CPU,
//     backing off from 1 s to 30 s;
//   - a class whose own round is overdue (queued behind a stalled one) is
//     Stale too, once its deadline passes;
//   - a scan class faster than twice its measured round, or than 100 ms,
//     is refused at New, and so is a set of classes that would keep the
//     one session busy more than half the time.
//
// <name>__Run is TRUE while the CPU reports RUN. It needs a web user with
// read_diagnostics; without it __Run stays FALSE and Health says why. A
// change from STOP (or anything but RUN) to RUN is recorded as a
// reconnect, and re-sends every output (write.go).
package live

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/siemens/webapi"
)

// The bench's round cost and the limits drawn from it (#1500
// issuecomment-7319665094: measured on one 1510SP FW 3.1, 10 to 200 tags,
// 200 ms to 1 s).
const (
	perTagCost = 310 * time.Microsecond // each data block member in a bulk read
	// perTagTableCost is each PLC tag-table (I, Q, M) variable, or one of
	// unknown area: the #1500 PR4 ramp on the same CPU read 6/24/48
	// tag-table tags in 13.5/49.4/95.6 ms (p50), 1.96 ms each against a
	// data block member's 0.29 ms; mixed rounds added up the same way.
	// Rounded up, as the floor errs slow.
	perTagTableCost = 2 * time.Millisecond
	perBulkCost     = 2500 * time.Microsecond // each bulk request
	minPeriod       = 100 * time.Millisecond  // faster is not measured
	minTimeout      = time.Second             // a round's least wait
	offlineAfter    = 2                       // failed rounds in a row before __Online FALSE
	busyShare       = 0.5                     // the most of the session's time all classes may take
	backoffMin      = time.Second
	backoffMax      = 30 * time.Second
	logoutWait      = time.Second
	// loginAllowance is added to the timeout of a round that must log in
	// first: on the bench the first round (TLS handshake, Api.Login, ping,
	// the reads) took 844 ms, near a 200 ms class's 1 s timeout, and a
	// login that never fits the timeout would retry forever.
	loginAllowance = 5 * time.Second
	// loginRetry is the wait after the CPU refuses the login (wrong or
	// expired password): the password is fixed at start, so retrying
	// sooner only adds failed logins, which can lock a web server.
	loginRetry = 10 * time.Minute

	// DefaultScanRate is the default class's period.
	DefaultScanRate = time.Second
	// DefaultName names an unnamed driver (its companions too).
	DefaultName = "siemens"
	// RunSuffix ends the name of the companion that is TRUE in RUN.
	RunSuffix = "__Run"
)

// Option configures New.
type Option func(*Driver)

// WithName names the driver in logs, status and its companions.
func WithName(name string) Option { return func(d *Driver) { d.name = name } }

// WithOnlineTag names the <name>__Online companion (and, from it, the
// <name>__Run one). Default: OnlineTagFor(name).
func WithOnlineTag(tag string) Option { return func(d *Driver) { d.onlineTag = tag } }

// WithScanRate sets the default class's period (default 1 s).
func WithScanRate(r time.Duration) Option { return func(d *Driver) { d.scanRate = r } }

// WithScanClass defines (or redefines) a scan class and its period.
func WithScanClass(name string, rate time.Duration) Option {
	return func(d *Driver) { d.classRates[name] = rate }
}

// WithTagClass puts the tags whose names match any of the glob patterns
// (path.Match) in class, over the manifest's scanclass. A tag matched by
// two classes' patterns is refused at New: which one wins would depend on
// the order the options came in (a project's tag-classes: is a map).
func WithTagClass(class string, patterns ...string) Option {
	return func(d *Driver) { d.assignments = append(d.assignments, assignment{class, patterns}) }
}

// WithLogger sets the structured logger.
func WithLogger(l *slog.Logger) Option {
	return func(d *Driver) {
		if l != nil {
			d.log = l
		}
	}
}

// WithAuth sets the web user and its password. With no password the
// driver never logs in (an empty password is no password, and repeated
// failed logins can lock a CPU's web server): it reports why instead
// (WithMissingPassword).
func WithAuth(user, password string) Option {
	return func(d *Driver) { d.user, d.password = user, password }
}

// WithMissingPassword is what the driver says (status, Warnings) when it
// has no password: the caller knows which routes it looked in.
func WithMissingPassword(why string) Option { return func(d *Driver) { d.noPassword = why } }

// WithCertSHA256 pins the CPU's certificate (required: `naut siemens
// cert --host <cpu>` prints it).
func WithCertSHA256(sum string) Option { return func(d *Driver) { d.cert = sum } }

// withClock sets the clock (tests).
func withClock(now func() time.Time) Option { return func(d *Driver) { d.now = now } }

// withMaxBatch sets the client's calls per request (tests: a batch split
// over several requests).
func withMaxBatch(n int) Option { return func(d *Driver) { d.maxBatch = n } }

type assignment struct {
	class    string
	patterns []string
}

// class is one scan class: its points, period and round bookkeeping.
type class struct {
	name    string
	period  time.Duration
	timeout time.Duration
	pts     []Point
	next    time.Time // when its next round is due
	// lastGood is when its last round answered; failed says its last
	// round failed, or the session dropped since (Stale until read again).
	lastGood time.Time
	failed   bool
	rounds   int // rounds run, answered or not (InputsReady)
	// live: answered since the CPU last came online (the baseline waits
	// for every class to be).
	live bool
}

// Driver reads one CPU's variables for a nautilus program. It implements
// io.Driver, io.BatchReader, io.QualityReporter, io.InputsReadier and
// io.OnlineTagger, and for writes io.PlainGated, io.OutputsRequester,
// io.ScanBeginner and the baseline refinements (write.go).
type Driver struct {
	name, host, user, password, cert, noPassword string
	onlineTag, runTag                            string
	scanRate                                     time.Duration
	classRates                                   map[string]time.Duration
	assignments                                  []assignment
	log                                          *slog.Logger
	now                                          func() time.Time

	c        *webapi.Client // nil without a password: nothing is ever sent
	classes  []*class
	byName   map[string]Point
	cls      map[string]*class // each tag's class
	maxBatch int               // the client's calls per request; 0 = its default
	inputs   []string
	outputs  []string        // the writable tags, sorted
	events   map[string]bool // the outputs that are event commands (Tag.Event)
	kick     chan struct{}
	reassert bool // reassert-on-reconnect: __Online coming back re-sends the outputs

	gateMu            sync.Mutex
	writeGate         func() bool
	turnMu            sync.Mutex // a gate transition
	gateShut, sawShut atomic.Bool
	wanted            atomic.Bool // OutputsWanted
	scanAware         atomic.Bool // BeginScan has run: a runtime drives the driver
	reopens           atomic.Uint64

	life    sync.Mutex // Start and Stop
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	started atomic.Bool
	settled atomic.Bool // InputsReady: sticky

	mu        sync.Mutex
	values    nio.Values
	failing   map[string]bool
	online    bool
	everUp    bool
	run       bool
	runErr    string
	mode      string
	lastMode  string // the last mode read, kept across an outage: RUN entry
	fails     int    // failed rounds in a row
	backoff   time.Duration
	probeAt   time.Time
	refused   string // the CPU refused the login: why, and what to do
	freshConn bool   // the last round failed: open a new connection first
	lastErr   string
	since     time.Time
	lastRound time.Duration
	maxRound  time.Duration // longest round since New that did not log in
	lastLogin time.Duration // the last round that logged in first
	h         counters

	// writes (write.go), under mu
	baseline, holdBaseline bool
	written                map[string]any // the last value handed over per output
	pending                map[string]any // queued commands
	undecided              map[string]any // the baseline's, waiting for the CPU's value
	scanLive               map[string]bool
	refusedVal             map[string]string // the value ConvertWrite last refused, said once
	heldWhy                string
	lastWrite, maxWrite    time.Duration
	lastWriteErr           string
	errTag                 string // the tag lastWriteErr names, "" for none or many
	w                      writeCounters
}

type counters struct {
	polls, pollErrors, timeouts, overruns, reconnects uint64
}

// OnlineTagFor is the companion a driver called name delivers:
// "<name>__Online", the name reduced to an ST identifier (anything but a
// letter, digit or underscore becomes "_", as does a leading digit).
func OnlineTagFor(name string) string {
	if name == "" {
		name = DefaultName
	}
	b := []byte(name)
	for i, c := range b {
		if !(c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' && i > 0) {
			b[i] = '_'
		}
	}
	return string(b) + nio.OnlineSuffix
}

// RunTagFor is the <name>__Run companion that goes with an online one.
func RunTagFor(onlineTag string) string {
	if len(onlineTag) >= len(nio.OnlineSuffix) && strings.EqualFold(onlineTag[len(onlineTag)-len(nio.OnlineSuffix):], nio.OnlineSuffix) {
		return onlineTag[:len(onlineTag)-len(nio.OnlineSuffix)] + RunSuffix
	}
	return onlineTag + RunSuffix
}

// New builds the driver over host ("192.0.2.10", or a URL in tests). It
// validates the manifest and the scan classes offline and NEVER dials:
// Start does.
func New(host string, m Manifest, opts ...Option) (*Driver, error) {
	d := &Driver{host: host, scanRate: DefaultScanRate, classRates: map[string]time.Duration{},
		log: slog.Default(), now: time.Now, values: nio.Values{}, failing: map[string]bool{},
		reassert: true, kick: make(chan struct{}, 1), written: map[string]any{}, pending: map[string]any{},
		undecided: map[string]any{}, scanLive: map[string]bool{}, refusedVal: map[string]string{}}
	for _, o := range opts {
		o(d)
	}
	if d.name == "" {
		d.name = DefaultName
	}
	if d.onlineTag == "" {
		d.onlineTag = OnlineTagFor(d.name)
	}
	d.runTag = RunTagFor(d.onlineTag)
	d.since = d.now()
	if host == "" {
		return nil, fmt.Errorf("siemens driver %s: host is required (the CPU's address)", d.name)
	}
	if d.user == "" {
		return nil, fmt.Errorf("siemens driver %s: username is required (a web server user with read_value, and read_diagnostics for %s)", d.name, d.runTag)
	}
	if d.cert == "" {
		return nil, fmt.Errorf("siemens driver %s: cert-sha256 is required to trust the CPU's self-signed certificate: run naut siemens cert --host %s and compare it with the CPU's", d.name, host)
	}
	if err := m.Validate(); err != nil {
		return nil, fmt.Errorf("siemens driver %s: %w", d.name, err)
	}
	if err := d.buildClasses(m); err != nil {
		return nil, fmt.Errorf("siemens driver %s: %w", d.name, err)
	}
	var longest time.Duration
	for _, c := range d.classes {
		longest = max(longest, c.timeout)
	}
	// The client's own per-request bound is past every round's, so a
	// round's context is what ends a wait.
	c, err := webapi.New(host, webapi.Options{User: d.user, Password: d.password, CertSHA256: d.cert, Timeout: longest + time.Second, MaxBatch: d.maxBatch})
	if err != nil {
		return nil, fmt.Errorf("siemens driver %s: %w", d.name, err)
	}
	if d.password != "" {
		d.c = c
	} else if d.noPassword == "" {
		d.noPassword = fmt.Sprintf("siemens driver %s: no password for web user %q: set %s (or %s_FILE), or name a variable with password-env: or a file with password-file:",
			d.name, d.user, webapi.PasswordEnv(d.user), webapi.PasswordEnv(d.user))
	}
	return d, nil
}

// buildClasses groups the tags into scan classes and checks each class
// against the measured floor.
func (d *Driver) buildClasses(m Manifest) error {
	if _, ok := d.classRates[DefaultClass]; !ok {
		d.classRates[DefaultClass] = d.scanRate
	}
	for _, a := range d.assignments {
		if _, ok := d.classRates[a.class]; !ok {
			return fmt.Errorf("tag-classes names scan class %q, which scan-classes does not define", a.class)
		}
	}
	byClass := map[string]*class{}
	d.byName = map[string]Point{}
	d.events = map[string]bool{}
	d.cls = map[string]*class{}
	for _, t := range m.Tags {
		cl := t.ScanClass
		if cl == "" {
			cl = DefaultClass
		}
		matched := ""
		for _, a := range d.assignments {
			for _, p := range a.patterns {
				if ok, _ := path.Match(p, t.Name); !ok {
					continue
				}
				if matched != "" && matched != a.class {
					first, second := min(matched, a.class), max(matched, a.class)
					return fmt.Errorf("tag %s matches the tag-classes of both %s and %s: make the patterns exclusive", t.Name, first, second)
				}
				matched = a.class
			}
		}
		if matched != "" {
			cl = matched
		}
		if strings.EqualFold(t.Name, d.onlineTag) || strings.EqualFold(t.Name, d.runTag) {
			return fmt.Errorf("tag %s has the name of the driver's own companion (%s, %s): rename the tag", t.Name, d.onlineTag, d.runTag)
		}
		rate, ok := d.classRates[cl]
		if !ok {
			return fmt.Errorf("tag %s: scan class %q is not defined (add it to scan-classes)", t.Name, cl)
		}
		c := byClass[cl]
		if c == nil {
			c = &class{name: cl, period: rate, timeout: max(2*rate, minTimeout)}
			byClass[cl] = c
		}
		pt := Point{Name: t.Name, Symbol: t.Symbol, Type: t.Type, Area: t.Area}
		c.pts = append(c.pts, pt)
		d.byName[t.Name] = pt
		d.cls[t.Name] = c
		d.inputs = append(d.inputs, t.Name)
		if t.Writable {
			d.outputs = append(d.outputs, t.Name)
		}
		if t.Event {
			d.events[t.Name] = true
		}
	}
	sort.Strings(d.outputs)
	for _, c := range byClass {
		d.classes = append(d.classes, c)
	}
	sort.Slice(d.classes, func(i, j int) bool {
		if d.classes[i].period != d.classes[j].period {
			return d.classes[i].period < d.classes[j].period
		}
		return d.classes[i].name < d.classes[j].name
	})
	d.inputs = append(d.inputs, d.onlineTag, d.runTag)
	sort.Strings(d.inputs)
	return d.checkFloor()
}

// RoundEstimate is the measured cost of one round reading db data block
// members and other variables (tag-table tags, or of unknown area), and
// the mode: 2.5 ms per bulk request, 0.31 ms per data block member and
// the mode read, 2 ms per other variable.
func RoundEstimate(db, other int) time.Duration {
	calls := db + other + 1
	bulks := (calls + webapi.DefaultMaxBatch - 1) / webapi.DefaultMaxBatch
	return time.Duration(bulks)*perBulkCost + time.Duration(db+1)*perTagCost + time.Duration(other)*perTagTableCost
}

// IsDataBlockArea reports a binding priced as a data block member: area
// "DB". Anything else, an empty area included, is priced as a tag-table
// tag.
func IsDataBlockArea(area string) bool { return strings.EqualFold(area, "DB") }

// Estimate is RoundEstimate for these points.
func Estimate(pts []Point) time.Duration {
	db := 0
	for _, p := range pts {
		if IsDataBlockArea(p.Area) {
			db++
		}
	}
	return RoundEstimate(db, len(pts)-db)
}

// checkFloor refuses a class faster than twice its measured round or than
// 100 ms, and classes that together would keep the session busy more than
// half the time (they share it, one request at a time).
func (d *Driver) checkFloor() error {
	const fix = "raise scan-rate, move tags to a slower scan class, or read them over OPC UA (the CPU's server) instead"
	const basis = "measured on one 1510SP FW 3.1, #1500"
	var share float64
	for _, c := range d.classes {
		round := Estimate(c.pts)
		if c.period < minPeriod {
			return fmt.Errorf("scan class %s every %v is faster than %v, which is not measured on a CPU (%s): %s", c.name, c.period, minPeriod, basis, fix)
		}
		if c.period < 2*round {
			note := ""
			for _, p := range c.pts {
				if p.Area == "" {
					note = "; a binding without area: is priced as a PLC tag-table tag, so give each data block member area: DB"
					break
				}
			}
			return fmt.Errorf("scan class %s: %d tags every %v needs at least %v (twice a %d-tag round of %v, %s): %s%s",
				c.name, len(c.pts), c.period, (2 * round).Round(time.Millisecond), len(c.pts), round.Round(100*time.Microsecond), basis, fix, note)
		}
		share += float64(round) / float64(c.period)
	}
	if share > busyShare {
		return fmt.Errorf("the scan classes together would keep the CPU's one Web API session busy %.0f%% of the time, over %.0f%% (rounds %s): %s",
			share*100, busyShare*100, basis, fix)
	}
	return nil
}

// ── names ────────────────────────────────────────────────────────────────

// Name is the driver's name (WithName).
func (d *Driver) Name() string { return d.name }

// OnlineTagName is the <name>__Online companion.
func (d *Driver) OnlineTagName() string { return d.onlineTag }

// RunTagName is the <name>__Run companion.
func (d *Driver) RunTagName() string { return d.runTag }

// Online is what <name>__Online delivers: the CPU answers the driver's
// reads.
func (d *Driver) Online() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.online
}

// OnlineTags is io.OnlineTagger: __Online only. __Run is not an online
// companion: a CPU in STOP answers.
func (d *Driver) OnlineTags() []string { return []string{d.onlineTag} }

// InputNames is every input the driver delivers: the bound tags and both
// companions, which are delivered from Start.
func (d *Driver) InputNames() []string { return append([]string(nil), d.inputs...) }

// OutputNames is the writable tags (write.go). They are inputs too: read
// for the start-up baseline and the read-back.
func (d *Driver) OutputNames() []string { return append([]string(nil), d.outputs...) }

// InputType is the IEC type an input delivers: the manifest's type, BOOL
// for the companions, "" for a name the driver does not deliver.
func (d *Driver) InputType(name string) string {
	if name == d.onlineTag || name == d.runTag {
		return "BOOL"
	}
	return d.byName[name].Type
}

// ScanClasses is each class's tags, for diagnostics and tests.
func (d *Driver) ScanClasses() map[string][]string {
	out := map[string][]string{}
	for _, c := range d.classes {
		for _, p := range c.pts {
			out[c.name] = append(out[c.name], p.Name)
		}
		sort.Strings(out[c.name])
	}
	return out
}

// Warnings are the configuration's non-fatal findings, for naut check:
// no password where this machine looks for one.
func (d *Driver) Warnings() []string {
	if d.c == nil && d.noPassword != "" {
		return []string{d.noPassword}
	}
	return nil
}

// ── lifecycle ────────────────────────────────────────────────────────────

// Start runs the rounds until Stop. It returns at once. Without a
// password nothing is sent: every tag stays NotConnected, __Online FALSE.
func (d *Driver) Start(ctx context.Context) {
	d.life.Lock()
	defer d.life.Unlock()
	if !d.started.CompareAndSwap(false, true) {
		return // one run loop only: requests go one at a time
	}
	d.mu.Lock()
	// A restart knows nothing of the CPU until its first round: not
	// online, mode unknown, no class read, and nothing left to send of
	// what the last run queued or wrote.
	d.online, d.everUp, d.run, d.mode, d.lastMode, d.fails = false, false, false, "", "", 0
	for _, k := range d.classes {
		k.live = false
	}
	clear(d.written)
	clear(d.pending)
	clear(d.undecided)
	d.baseline = !d.sawShut.Load() // a replica that saw the gate shut has none (#606)
	d.holdBaseline = false
	d.heldWhy = d.holdWhyLocked()
	d.mu.Unlock()
	if d.c == nil || len(d.classes) == 0 {
		d.settled.Store(true)
		return
	}
	ctx, d.cancel = context.WithCancel(ctx)
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		d.loop(ctx)
	}()
}

// Stop ends the rounds, waits for the one in flight, and logs the session
// out (best effort, bounded) so a restart does not hold one of the CPU's
// few session slots until it times out.
func (d *Driver) Stop() {
	d.life.Lock()
	defer d.life.Unlock()
	if d.cancel == nil {
		return
	}
	d.cancel()
	d.cancel = nil
	d.wg.Wait()
	d.started.Store(false) // a stopped driver may be started again
	ctx, cancel := context.WithTimeout(context.Background(), logoutWait)
	defer cancel()
	_ = d.c.Logout(ctx)
}

// loop runs every class's rounds and the queued writes, one request at a
// time: the writes first (a command does not wait behind a round), then
// the earliest due class. It looks at the write gate at least once a
// second.
func (d *Driver) loop(ctx context.Context) {
	start := d.now()
	for _, c := range d.classes {
		c.next = start
	}
	timer := time.NewTimer(0)
	defer timer.Stop()
	wrote := false // the last request was a write
	for {
		if ctx.Err() != nil {
			return
		}
		d.gateOpen() // a look, even with nothing queued
		c, at := d.due()
		wait := at.Sub(d.now())
		// A write request, unless the last request was one and a round is
		// due: an output that changes as fast as a write takes must not
		// starve the reads.
		if d.flushDue() && (!wrote || wait > 0) {
			d.flush(ctx)
			wrote = true
			continue
		}
		wrote = false
		if wait > 0 {
			timer.Reset(min(wait, gateLook))
			select {
			case <-ctx.Done():
				return
			case <-d.kick:
			case <-timer.C:
			}
			continue
		}
		d.round(ctx, c)
	}
}

// due is the class whose round comes next, and when: the earliest due
// class, no earlier than the next probe while the session is down.
func (d *Driver) due() (*class, time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	c := d.classes[0]
	for _, k := range d.classes[1:] {
		if k.next.Before(c.next) {
			c = k
		}
	}
	at := c.next
	if (d.fails >= offlineAfter || d.refused != "") && d.probeAt.After(at) {
		at = d.probeAt
	}
	return c, at
}

// round runs one round of class c: its reads and the mode, in as few bulk
// requests as the limits allow, within the class's timeout.
func (d *Driver) round(ctx context.Context, c *class) {
	calls := make([]webapi.Call, 0, len(c.pts)+1)
	calls = append(calls, webapi.Call{Method: "Plc.ReadOperatingMode"})
	for _, p := range c.pts {
		calls = append(calls, webapi.Call{Method: "PlcProgram.Read", Params: map[string]string{"var": p.Symbol}})
	}
	d.mu.Lock()
	// Offline (at start, or probing after an outage) the round may log in
	// again first: the CPU restarted, so the token it holds is dead. A
	// round on a live session keeps its class's timeout: two of those
	// timing out is what takes __Online down.
	settling := !d.online
	fresh := d.freshConn
	d.freshConn = false
	d.mu.Unlock()
	if fresh {
		// Again here, not only when the round failed: the transport may
		// have put the failed round's connection back in its pool after
		// that call.
		d.c.CloseIdleConnections()
	}
	timeout := c.timeout
	issued, loginsBefore := d.c.Session()
	if issued.IsZero() || settling {
		timeout += loginAllowance // this round may log in first
	}
	start := d.now()
	rctx, cancel := context.WithTimeout(ctx, timeout)
	replies, err := d.c.Bulk(rctx, calls)
	timedOut := rctx.Err() == context.DeadlineExceeded
	cancel()
	if ctx.Err() != nil {
		return // stopping: the round says nothing about the CPU
	}
	end := d.now()
	_, loginsAfter := d.c.Session()
	login := loginsAfter > loginsBefore // this round logged in

	d.mu.Lock()
	defer d.mu.Unlock()
	d.h.polls++
	// The round's time includes any dial and TLS handshake: a new
	// connection is opened inside Bulk (the CPU closes keep-alive after 100
	// requests), so this is the cost the floor and the overruns are about.
	d.lastRound = end.Sub(start)
	if login {
		// Kept apart: a login round (~840 ms on the bench) would hide the
		// steady-state cost MaxRoundMs is there to show.
		d.lastLogin = d.lastRound
	} else {
		d.maxRound = max(d.maxRound, d.lastRound)
	}
	// A round late because the session was down, or not up yet (the first
	// rounds carry the TLS handshake and the login), is no overrun.
	up := d.online && d.fails == 0
	c.rounds++
	switch code := webapi.Code(err); {
	case code == webapi.CodeLoginFailed || code == webapi.CodePasswordExpired:
		d.loginRefused(c, err, end)
	case err != nil || timedOut:
		d.failed(c, err, timedOut, timeout, end)
	default:
		d.answered(c, replies, end)
	}
	d.schedule(c, end, up)
	// InputsReady, after the merge (which ReadInputs waits for): every
	// class has had a round, or the CPU is not answering (or refuses the
	// login), so waiting longer only holds the first scan.
	ready := d.fails >= offlineAfter || d.refused != ""
	if !ready {
		ready = true
		for _, k := range d.classes {
			ready = ready && k.rounds > 0
		}
	}
	if ready {
		d.settled.Store(true)
	}
}

// loginRefused records a round whose login the CPU refused: nothing can be
// read, and logging in again with the same password only adds failed
// logins, so the next try waits loginRetry.
func (d *Driver) loginRefused(c *class, err error, now time.Time) {
	d.h.pollErrors++
	d.refused = fmt.Sprintf("the CPU refused web user %q's login (%v): check the password the driver was given; it tries again every %v, since repeated failed logins can lock the CPU's web server",
		d.user, err, loginRetry)
	d.lastErr = d.refused
	if d.online {
		d.log.Warn("siemens: login refused", "driver", d.name, "err", err)
		d.since = now
	}
	d.online, d.run, d.mode = false, false, ""
	for _, k := range d.classes {
		k.failed, k.live = true, false
	}
	d.fails = max(d.fails+1, offlineAfter)
	d.probeAt = now.Add(loginRetry)
	d.noteHoldLocked()
}

// failed records a round with no answer, or an error for an answer: a
// class's (c), or a write request's (c nil).
func (d *Driver) failed(c *class, err error, timedOut bool, timeout time.Duration, now time.Time) {
	// Writes are held from the first failed round (writableLocked), so
	// the hold is noted, and logged, from it too: a press raised in it is
	// dropped when the hold ends (write.go, rule 8).
	defer d.noteHoldLocked()
	d.h.pollErrors++
	what := "writes"
	if c != nil {
		what = "scan class " + c.name
		c.failed = true
	}
	if timedOut {
		d.h.timeouts++
		d.lastErr = fmt.Sprintf("%s: no answer within %v", what, timeout)
	} else {
		d.lastErr = fmt.Sprintf("%s: %v", what, err)
	}
	d.fails++
	// The next request goes out on a fresh connection: the CPU may have
	// stopped serving this one (it closes keep-alive after 100 requests).
	d.c.CloseIdleConnections()
	d.freshConn = true
	if d.fails < offlineAfter {
		return
	}
	if d.online {
		d.log.Warn("siemens: CPU not answering", "driver", d.name, "err", d.lastErr)
		d.online, d.since = false, now
	}
	d.run, d.mode = false, ""
	for _, k := range d.classes {
		k.failed, k.live = true, false
	}
	if d.backoff == 0 {
		d.backoff = backoffMin
	} else {
		d.backoff = min(2*d.backoff, backoffMax)
	}
	d.probeAt = now.Add(d.backoff)
	if d.refused != "" {
		// The login was refused last time it got that far: a network
		// failure since does not earn the same password an earlier try.
		d.probeAt = now.Add(loginRetry)
	}
}

// answered merges a round's replies: the mode first, then each read.
func (d *Driver) answered(c *class, replies []webapi.Reply, now time.Time) {
	cameBack := !d.online && d.everUp
	if !d.online {
		if d.everUp {
			d.h.reconnects++
			d.log.Info("siemens: CPU answering again", "driver", d.name)
			if d.reassert {
				d.reassertLocked("the CPU answers again after an outage, and may have restarted")
			}
		}
		d.online, d.everUp, d.since = true, true, now
		// The other classes waited out the outage: they are due now, and
		// their wait is no overrun.
		for _, k := range d.classes {
			if k != c && k.next.Before(now) {
				k.next = now
			}
		}
	}
	d.fails, d.backoff, d.probeAt, d.refused = 0, 0, time.Time{}, ""
	c.failed, c.lastGood = false, now
	d.lastErr = ""

	d.noteModeLocked(replies[0], cameBack)
	// After the mode: a mode change makes every class unread, and this
	// round's reads came after its mode read, in the same bulk.
	c.live = true
	for i, p := range c.pts {
		r := webapi.Result{Var: p.Symbol, Value: replies[i+1].Result, Err: replies[i+1].Err}
		v, _, err := readResult(p, r)
		if err != nil {
			d.failing[p.Name] = true // the last value is held; Quality says Bad
			d.lastErr = err.Error()
			continue
		}
		delete(d.failing, p.Name)
		d.values[p.Name] = v
	}
	d.decideReadLocked()
	d.noteHoldLocked()
}

// noteModeLocked takes the operating mode a request read: a round's, or
// a write request's. A change into RUN from another mode read before (an
// outage between them included) is a reconnect: the program restarted
// from its start values, so every output is sent again (write.go).
// cameBack: this reply ends an outage, already counted as a reconnect.
func (d *Driver) noteModeLocked(r webapi.Reply, cameBack bool) {
	var mode string
	if err := decodeMode(r, &mode); webapi.Code(err) == webapi.CodePermissionDenied {
		d.run, d.mode = false, ""
		d.runErr = fmt.Sprintf("the operating mode is unreadable (%v); %s stays FALSE: the web user needs read_diagnostics", err, d.runTag)
	} else if err != nil {
		// Busy, or no reply this round: the mode last read holds (FALSE
		// if none was read yet), and writes wait until it is read again.
		d.runErr = fmt.Sprintf("the operating mode was unreadable in the last round (%v); %s holds its last value", err, d.runTag)
	} else {
		entry := mode == webapi.ModeRun && d.lastMode != "" && d.lastMode != webapi.ModeRun
		if mode != d.lastMode {
			// Values read in another mode say nothing of this one (a
			// restart puts the start values back): the baseline waits for
			// every class to be read again.
			for _, k := range d.classes {
				k.live = false
			}
		}
		d.mode, d.runErr, d.lastMode = mode, "", mode
		d.run = mode == webapi.ModeRun
		if entry {
			if !cameBack {
				d.h.reconnects++
			}
			d.log.Info("siemens: CPU entered RUN", "driver", d.name)
			if !cameBack || !d.reassert { // coming back already re-sent them
				d.reassertLocked("the CPU entered RUN: its program restarted from its start values")
			}
		}
	}
}

func decodeMode(r webapi.Reply, out *string) error {
	if r.Err != nil {
		return r.Err
	}
	var m string
	if err := json.Unmarshal(r.Result, &m); err != nil {
		return err
	}
	*out = strings.ToLower(m)
	return nil
}

// schedule sets c's next round on its period's grid, counting the ticks a
// late round skipped as overruns while the session is up (a probe's
// waits are backoff, not overruns).
func (d *Driver) schedule(c *class, now time.Time, up bool) {
	c.next = c.next.Add(c.period)
	if !c.next.After(now) {
		missed := int64(now.Sub(c.next)/c.period) + 1
		c.next = c.next.Add(time.Duration(missed) * c.period)
		if up && d.fails == 0 {
			d.h.overruns += uint64(missed)
		}
	}
}

// ── io.Driver ────────────────────────────────────────────────────────────

// ReadInputs returns the held values and both companions. It never fails
// (#1502): before the first answer it holds the companions alone (FALSE),
// and Quality says which values are not current, and why.
func (d *Driver) ReadInputs() (nio.Values, error) {
	out := make(nio.Values, len(d.inputs))
	d.fill(out)
	return out, nil
}

// ReadInputsInto is ReadInputs into the runtime's map (io.BatchReader).
func (d *Driver) ReadInputsInto(dst nio.Values) error {
	if dst == nil {
		return errors.New("siemens: ReadInputsInto needs a non-nil map to fill")
	}
	for k := range dst {
		if _, ok := d.byName[k]; !ok && k != d.onlineTag && k != d.runTag {
			delete(dst, k)
		}
	}
	d.fill(dst)
	return nil
}

func (d *Driver) fill(out nio.Values) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for k, v := range d.values {
		out[k] = v
	}
	out[d.onlineTag] = d.online
	out[d.runTag] = d.online && d.run
}

// Quality reports the non-Good tags (io.QualityReporter):
//
//   - Stale: the session is down, or the tag's class's last round failed,
//     or its round is overdue past its deadline (queued behind a stalled
//     round): the value holds, greyed, with its age (NotConnected if
//     there is none);
//   - Bad: the class's last round answered, but this one read with an
//     error (an unknown symbol) or a value its type cannot hold. Only that
//     tag; a value read before is held;
//   - NotConnected: never read.
//
// The companions are the driver's own truth and always Good.
func (d *Driver) Quality() map[string]nio.Quality {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	var out map[string]nio.Quality
	for _, c := range d.classes {
		stale := !d.online || c.failed || now.Sub(c.lastGood) > c.period+c.timeout
		for _, p := range c.pts {
			_, held := d.values[p.Name]
			var q nio.Quality
			switch {
			case stale && held:
				q = nio.Stale
			case stale:
				q = nio.NotConnected
			case d.failing[p.Name]:
				q = nio.Bad
			case !held:
				q = nio.NotConnected
			default:
				continue
			}
			if out == nil {
				out = map[string]nio.Quality{}
			}
			out[p.Name] = q
		}
	}
	return out
}

// InputsReady is io.InputsReadier: ready once a first round is over,
// answered or failed (a CPU that does not answer is not waited for), or at
// Start when nothing will be read (no password, no tags). Sticky.
func (d *Driver) InputsReady() bool { return d.settled.Load() }

var (
	_ nio.Driver          = (*Driver)(nil)
	_ nio.BatchReader     = (*Driver)(nil)
	_ nio.QualityReporter = (*Driver)(nil)
	_ nio.InputsReadier   = (*Driver)(nil)
	_ nio.OnlineTagger    = (*Driver)(nil)
)

// ── health ───────────────────────────────────────────────────────────────

// DriverHealth is the driver's state for the status panel.
type DriverHealth struct {
	Name string `json:"name"`
	Host string `json:"host"`
	// Online is __Online: the CPU answers this driver's reads.
	Online bool `json:"online"`
	// Run is __Run; Mode the mode the CPU last reported; RunError why the
	// mode cannot be read.
	Run      bool   `json:"run"`
	Mode     string `json:"mode,omitempty"`
	RunError string `json:"runError,omitempty"`
	// NoPassword, when set, is why nothing is sent: it names the routes
	// to a password.
	NoPassword string `json:"noPassword,omitempty"`
	// LoginRefused, when set, is why the CPU refused the login and when
	// the driver tries again.
	LoginRefused string  `json:"loginRefused,omitempty"`
	Tags         int     `json:"tags"`
	Failing      int     `json:"failing"`
	Classes      int     `json:"classes"`
	Polls        uint64  `json:"polls"`
	PollErrors   uint64  `json:"pollErrors"`
	Timeouts     uint64  `json:"timeouts"`
	Overruns     uint64  `json:"overruns"`
	Reconnects   uint64  `json:"reconnects"`
	LastRoundMs  float64 `json:"lastRoundMs"`
	// MaxRoundMs is the longest round since start that did not log in, a
	// new connection's handshake included (the CPU closes keep-alive every
	// 100 requests). LastLoginMs is the last round that logged in first
	// (handshake, login, ping and the reads).
	MaxRoundMs  float64 `json:"maxRoundMs"`
	LastLoginMs float64 `json:"lastLoginMs"`
	LastError   string  `json:"lastError,omitempty"`
	SinceMs     int64   `json:"sinceMs"`

	// Writes (write.go). Outputs is the writable tags; WritesHeld, when
	// set, is why nothing is sent now (the CPU not in RUN, its mode
	// unknown, not answering), and Queued how many commands wait (the
	// start-up baseline's included). Reasserts counts the times every
	// output was sent again on RUN entry or the CPU answering again.
	// LastWriteError names the tag. DroppedEvents counts the event
	// commands dropped rather than sent late or twice (write.go, rule 8).
	Outputs        int     `json:"outputs,omitempty"`
	WritesHeld     string  `json:"writesHeld,omitempty"`
	Queued         int     `json:"queued,omitempty"`
	Writes         uint64  `json:"writes,omitempty"`
	WriteErrors    uint64  `json:"writeErrors,omitempty"`
	Reasserts      uint64  `json:"reasserts,omitempty"`
	LastWriteMs    float64 `json:"lastWriteMs,omitempty"`
	MaxWriteMs     float64 `json:"maxWriteMs,omitempty"`
	LastWriteError string  `json:"lastWriteError,omitempty"`
	DroppedEvents  uint64  `json:"droppedEvents,omitempty"`
}

// Health reports the driver's state and counters.
func (d *Driver) Health() DriverHealth {
	d.mu.Lock()
	defer d.mu.Unlock()
	h := DriverHealth{Name: d.name, Host: d.host, Online: d.online, Run: d.online && d.run, Mode: d.mode,
		RunError: d.runErr, Tags: len(d.byName), Failing: len(d.failing), Classes: len(d.classes),
		Polls: d.h.polls, PollErrors: d.h.pollErrors, Timeouts: d.h.timeouts, Overruns: d.h.overruns,
		Reconnects: d.h.reconnects, LastRoundMs: float64(d.lastRound) / float64(time.Millisecond), MaxRoundMs: float64(d.maxRound) / float64(time.Millisecond),
		LastLoginMs: float64(d.lastLogin) / float64(time.Millisecond),
		LastError:   d.lastErr, SinceMs: d.since.UnixMilli(), LoginRefused: d.refused}
	if d.c == nil {
		h.NoPassword = d.noPassword
	}
	if len(d.outputs) > 0 {
		h.Outputs, h.WritesHeld, h.Queued = len(d.outputs), d.holdWhyLocked(), len(d.pending)+len(d.undecided)
		h.Writes, h.WriteErrors, h.Reasserts, h.LastWriteError = d.w.writes, d.w.errors, d.w.reasserts, d.lastWriteErr
		h.DroppedEvents = d.w.droppedEvents
		h.LastWriteMs, h.MaxWriteMs = float64(d.lastWrite)/float64(time.Millisecond), float64(d.maxWrite)/float64(time.Millisecond)
	}
	return h
}
