// driver.go is the io.Driver surface of the OPC UA client driver:
// construction (New, Option), the read/write seam the runtime scans
// against, and the Start/Stop lifecycle. One server per driver, one
// session, requests strictly sequential; the connection is client.go, the
// value codec value.go.
//
// Reads are polled by default: each scan class is one batched Read service
// call on its own timer — the same shape eip and modbus have, and for the
// hundreds of tags a gateway or a skid exposes it is a few kilobytes a
// second. WithReadMode(ReadModeSubscribe) makes each scan class an OPC UA
// subscription instead (subscribe.go), with the same session, priming,
// quality, reconnect and write rules; only how values arrive differs.
//
// New NEVER dials. buildDriver runs inside `naut check` and `naut build`,
// i.e. in CI with no server in sight, so everything that can fail on bad
// configuration fails here, offline, and the connection is Start's job —
// the same split eip, modbus and sparkplug/host make.
package opcua

import (
	"context"
	"fmt"
	"log/slog"
	"path"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gopcua/opcua/ua"
	"github.com/joyautomation/nautilus/internal/fence"
	nio "github.com/joyautomation/nautilus/io"
)

// Defaults.
const (
	defaultScanRate = time.Second
	defaultTimeout  = 5 * time.Second
	defaultRetryMin = time.Second
	defaultRetryMax = 60 * time.Second
	// defaultMaxNodes caps one Read/Write at this many nodes. The server's
	// advertised MaxNodesPerRead (read at connect) lowers it; a
	// Bad_TooManyOperations response halves it.
	defaultMaxNodes = 500
	// defaultName is the driver's identity when the project gives none —
	// the companion tag is "<name>__Online".
	defaultName = "opcua-client"
)

// suffixOnline names the driver-synthesized companion: "<name>__Online" is
// a BOOL input that is true while the session is up — the guard a program
// reads before trusting the server's tags, exactly like modbus's
// "<source>__Online" and sparkplug/host's "<site>__Online".
const suffixOnline = "__Online"

// Option configures New.
type Option func(*Driver)

// WithName sets the driver's identity: the status row, the log fields,
// and — unless WithOnlineTag names it — the companion tag
// "<name>__Online", the name reduced to an identifier ("opcua-client-2" →
// opcua_client_2__Online). Default "opcua-client", the driver type.
func WithName(name string) Option {
	return func(d *Driver) {
		if name != "" {
			d.name = name
		}
	}
}

// WithOnlineTag names the BOOL companion explicitly. The project loader
// passes the same name it gives every single-connection driver's
// companion (project.onlineTagFor), so the import and Load agree.
func WithOnlineTag(name string) Option {
	return func(d *Driver) { d.onlineTag = name }
}

// WithSecurity selects the endpoint policy and mode (see Security).
func WithSecurity(policy, mode string) Option {
	return func(d *Driver) { d.conn.Security = Security{Policy: policy, Mode: mode} }
}

// WithAuth selects the UserName token. The password is never in a
// manifest: the project reads NAUTILUS_OPCUA_PASSWORD.
func WithAuth(user, pass string) Option {
	return func(d *Driver) { d.conn.Username, d.conn.Password = user, pass }
}

// WithPKIDir sets where the client certificate lives (or is generated).
func WithPKIDir(dir string) Option { return func(d *Driver) { d.conn.PKIDir = dir } }

// WithApplicationURI sets the URI announced to the server and put in the
// certificate (default DefaultApplicationURI).
func WithApplicationURI(uri string) Option {
	return func(d *Driver) { d.conn.ApplicationURI = uri }
}

// WithTimeout bounds the dial and every request (default 5s).
func WithTimeout(t time.Duration) Option { return func(d *Driver) { d.conn.Timeout = t } }

// WithRetry bounds the reconnect backoff ladder (defaults 1s/60s).
func WithRetry(minDelay, maxDelay time.Duration) Option {
	return func(d *Driver) { d.retryMin, d.retryMax = minDelay, maxDelay }
}

// WithMaxNodes caps the nodes per Read/Write request (default 500, and
// never more than the server advertises).
func WithMaxNodes(n int) Option {
	return func(d *Driver) {
		if n > 0 {
			d.maxNodes = n
		}
	}
}

// WithScanRate sets the default scan class's poll interval (default 1s).
func WithScanRate(r time.Duration) Option { return func(d *Driver) { d.scanRate = r } }

// WithReassertOnReconnect sets whether a re-established session commands
// every output again, changed or not (default true, #1061). A server that
// restarted with its state reset holds its start-up values, and an
// unchanged commanded value is otherwise never a command, so the program
// and the server would disagree until the value next moved. The re-send
// goes through the write gate like any push, so on a pair only the leader
// sends it.
func WithReassertOnReconnect(on bool) Option {
	return func(d *Driver) { d.reassert = on }
}

// WithScanClass defines (or redefines) a scan class and its poll interval.
// The default class exists implicitly; NoPoll cannot be given a rate.
func WithScanClass(name string, rate time.Duration) Option {
	return func(d *Driver) { d.classRates[name] = rate }
}

// WithTagClass assigns tags to a scan class by glob patterns matched
// against the binding's nautilus name. Assignments live in the driver
// constructor — not the generated manifest — so re-running
// `naut opcua import` never erases polling policy. Later assignments
// override earlier ones.
func WithTagClass(class string, patterns ...string) Option {
	return func(d *Driver) {
		d.assignments = append(d.assignments, classAssignment{class: class, patterns: patterns})
	}
}

// WithLogger sets the structured logger.
func WithLogger(l *slog.Logger) Option {
	return func(d *Driver) {
		if l != nil {
			d.log = l
		}
	}
}

// classAssignment maps glob patterns to a scan class, applied in option
// order (the last matching assignment wins).
type classAssignment struct {
	class    string
	patterns []string
}

// Driver polls one OPC UA server and implements io.Driver, io.BatchReader
// and io.QualityReporter. A background goroutine owns the session: dial →
// resolve namespaces → prime every class → poll per scan class → reconnect
// with backoff on transport errors. ReadInputs never blocks on the network;
// it returns the latest snapshot. WriteOutputs enqueues changed values; the
// session loop pushes them (latest value wins per tag).
type Driver struct {
	endpoint  string
	name      string
	onlineTag string
	manifest  Manifest
	conn      Connect
	scanRate  time.Duration
	retryMin  time.Duration
	retryMax  time.Duration
	maxNodes  int
	readMode  string
	// reassert: a session after the first re-sends every output (#1061).
	reassert bool
	// droppedEvents counts the event commands dropped at a reconnect
	// (TagBinding.Event). Under mu.
	droppedEvents uint64
	// refreshFloor is refreshEvery's floor (defaultRefreshFloor; tests
	// lower it).
	refreshFloor time.Duration
	log          *slog.Logger

	classRates  map[string]time.Duration
	assignments []classAssignment

	classes  []*scanClass
	bindings []*binding
	byName   map[string]*binding
	inputs   []string
	outputs  []string

	// mu guards everything the session goroutine writes and other
	// goroutines read: snapshot, state, health, pending.
	mu       sync.Mutex
	snapshot nio.Values
	online   bool
	// live is the connected session, for Call; nil between sessions.
	live     *Session
	answered bool // a read succeeded on this session (resets backoff)
	primed   bool // every scan class has been read once on this session
	// settled: the first session attempt is over (InputsReady). Sticky.
	settled atomic.Bool
	state   string
	sinceMs int64
	lastErr error
	retries uint64
	rttMs   float64
	server  serverInfo
	pending map[string]any
	written map[string]any
	// sessions counts the sessions established (Sessions); live the
	// subscription probes that found the session healthy (Reads).
	sessions, liveProbes uint64

	gateMu    sync.Mutex
	writeGate func() bool
	// sendGate is a pair's gate with its send budget and term
	// (SetSendGate); leaseTerm the term the last open look saw (0: none
	// yet); reopens counts forgetWritten, so a flush that took its queue
	// before a reopen sends none of it after (design §3.4).
	sendGate    nio.SendGate
	leaseTerm   atomic.Uint64
	reopens     atomic.Uint64
	aborts      atomic.Uint64 // fenced writes whose socket was reset in place, after the failure
	timerAborts atomic.Uint64 // ... and by the timer at the deadline (ArmAbort)
	// gateShut is true from the first look that finds the gate closed to
	// the first that finds it open again (see gateOpen); sawShut stays true
	// once any look has found it closed: this replica has been a standby,
	// so it has no start-up baseline (#606). wanted is the request
	// OutputsWanted answers.
	gateShut atomic.Bool
	sawShut  atomic.Bool
	wanted   atomic.Bool
	// turnMu serializes the gate's transitions (see gateOpen).
	turnMu sync.Mutex

	wmu      sync.Mutex
	baseline bool
	// holdBaseline (under wmu): the baseline only records (a held swap,
	// io.BaselineHolder) instead of deciding against the server.
	holdBaseline bool
	// undecided holds the start-up baseline's outputs whose node the server
	// has not answered yet: the program's first value, decided against the
	// server's value at the first read of that node (#1121). Guarded by mu.
	undecided map[string]any
	// scanLive is what BeginScan froze for the scan in progress: the
	// outputs whose node (or, for one never read, the whole session) is
	// live, so a push from this scan was computed from what the server
	// answered. The baseline decides only against it (#1123). Under mu.
	scanLive map[string]bool
	// scanAware: BeginScan has been called, so a runtime drives this driver.
	// Without one the baseline decides at the read itself, as before.
	scanAware atomic.Bool

	started atomic.Bool
	// connected counts sessions established (onConnect).
	connected atomic.Uint64
	reads     atomic.Uint64
	writes    atomic.Uint64
	errs      atomic.Uint64
	// notifications counts data change notifications (read-mode: subscribe).
	notifications atomic.Uint64
	// probeByRead: the server refused SetPublishingMode once, so every
	// subscribed session on this driver is probed with a Read (subscribe.go).
	probeByRead atomic.Bool
	// itemCap: the most monitored items per call the server took, once it
	// refused more with Bad_TooManyOperations (0: none learned). Kept
	// across sessions: that refusal is a service fault, which closes
	// gopcua's client, so the session it was learned on is gone.
	itemCap atomic.Int64

	kick   chan struct{}
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// serverInfo is what the driver learned about the server at connect.
type serverInfo struct {
	policy     string
	mode       string
	namespaces []string
	maxNodes   int
	// maxItems caps monitored items per CreateMonitoredItems call
	// (read-mode: subscribe); subscriptions and revised are what the
	// server granted on this session: how many, and each class's revised
	// publishing interval.
	maxItems      int
	subscriptions int
	revised       map[string]time.Duration
	// probe is how the subscribed session is being checked (probeRead or
	// probeSetPublishingMode); empty until the first probe answers.
	probe string
}

// binding is one manifest binding plus its live state. node is the id as
// resolved against the server's namespace table; bad and delivered feed
// Quality. All guarded by Driver.mu once Start has run.
type binding struct {
	TagBinding
	node *ua.NodeID
	bad  bool
	// subst: the last value came with Uncertain_SubstituteValue — the server
	// says it is standing in for the real reading. Kept, reported Substituted.
	subst     bool
	delivered bool
	// reads counts the good values the server answered for this binding
	// (Reads): a reader can tell a fresh answer from the held snapshot.
	reads uint64
	// answered: the server has answered this binding on THIS session. A
	// value carried over from the last session is Stale until it has.
	answered bool
	// missing: the binding's namespace URI is not in the server's live
	// namespace table, so its node id cannot be resolved. It is Bad and is
	// neither read nor written until a connect finds the URI again —
	// reading the stale index could return another namespace's node.
	missing bool
	// notMonitored: the server refused this binding's monitored item on
	// THIS session (read-mode: subscribe). It stays Bad: a refresh read
	// answering Good must not hide that it is no longer followed.
	notMonitored bool
}

// scanClass is one poll group and its schedule, owned by the session loop.
type scanClass struct {
	name     string
	rate     time.Duration
	bindings []*binding
	next     time.Time
}

// New builds the driver: validates the manifest, resolves scan classes,
// parses every node id, and synthesizes the companion. It NEVER dials —
// call Start to begin polling.
func New(endpoint string, m Manifest, opts ...Option) (*Driver, error) {
	if endpoint == "" {
		return nil, fmt.Errorf("opcua-client: endpoint is required (opc.tcp://host:4840)")
	}
	if err := m.Validate(); err != nil {
		return nil, fmt.Errorf("opcua-client: manifest: %w", err)
	}
	d := &Driver{
		endpoint:     endpoint,
		name:         defaultName,
		manifest:     m,
		scanRate:     defaultScanRate,
		retryMin:     defaultRetryMin,
		retryMax:     defaultRetryMax,
		maxNodes:     defaultMaxNodes,
		readMode:     ReadModePoll,
		reassert:     true,
		refreshFloor: defaultRefreshFloor,
		log:          slog.Default(),
		classRates:   map[string]time.Duration{},
		byName:       map[string]*binding{},
		snapshot:     nio.Values{},
		state:        "connecting",
		pending:      map[string]any{},
		written:      map[string]any{},
		undecided:    map[string]any{},
		scanLive:     map[string]bool{},
		baseline:     true,
		kick:         make(chan struct{}, 1),
	}
	for _, o := range opts {
		o(d)
	}
	if d.conn.Timeout <= 0 {
		d.conn.Timeout = defaultTimeout
	}
	if d.retryMin <= 0 {
		d.retryMin = defaultRetryMin
	}
	if d.retryMax < d.retryMin {
		d.retryMax = d.retryMin
	}
	switch d.readMode {
	case "":
		d.readMode = ReadModePoll
	case ReadModePoll, ReadModeSubscribe:
	default:
		return nil, fmt.Errorf("opcua-client: read-mode %q: want %q or %q", d.readMode, ReadModePoll, ReadModeSubscribe)
	}
	policyURI, mode, err := d.conn.Security.parse()
	if err != nil {
		return nil, fmt.Errorf("opcua-client: %w", err)
	}
	if d.conn.Username != "" && (policyURI == ua.SecurityPolicyURINone || mode == ua.MessageSecurityModeNone) {
		return nil, fmt.Errorf("opcua-client: username %q with security None: a password is never sent on an unsecured channel — use Sign or SignAndEncrypt, or drop username", d.conn.Username)
	}
	d.conn.SessionName = "nautilus " + d.name
	if d.onlineTag == "" {
		d.onlineTag = OnlineTagFor(d.name)
	}
	if err := d.resolveClasses(); err != nil {
		return nil, err
	}
	if err := d.buildBindings(); err != nil {
		return nil, err
	}
	return d, nil
}

// resolveClasses checks every class in use has a positive rate.
func (d *Driver) resolveClasses() error {
	if _, ok := d.classRates[DefaultClass]; !ok {
		d.classRates[DefaultClass] = d.scanRate
	}
	if rate, ok := d.classRates[NoPoll]; ok {
		return fmt.Errorf("opcua-client: scan class %q is reserved and cannot have a rate (%v)", NoPoll, rate)
	}
	for _, a := range d.assignments {
		if a.class == NoPoll {
			continue
		}
		if _, ok := d.classRates[a.class]; !ok {
			return fmt.Errorf("opcua-client: WithTagClass(%q, ...) references an undefined scan class — add WithScanClass(%q, rate)", a.class, a.class)
		}
	}
	for name, rate := range d.classRates {
		if rate <= 0 {
			return fmt.Errorf("opcua-client: scan class %q has non-positive rate %v", name, rate)
		}
	}
	return nil
}

// buildBindings parses the node ids, applies tag-class assignments, groups
// the polled bindings per class, and builds the input/output name lists.
func (d *Driver) buildBindings() error {
	online := d.OnlineTagName()
	byClass := map[string]*scanClass{}
	for _, t := range d.manifest.Tags {
		if t.Name == online {
			return fmt.Errorf("opcua-client: companion tag %q collides with a binding of the same name", online)
		}
		nid, err := ua.ParseNodeID(t.NodeID)
		if err != nil {
			return fmt.Errorf("opcua-client: tag %s: nodeid %q: %w", t.Name, t.NodeID, err)
		}
		b := &binding{TagBinding: t, node: nid}
		class := t.ScanClass
		if class == "" {
			class = DefaultClass
		}
		for _, a := range d.assignments {
			for _, p := range a.patterns {
				if ok, _ := path.Match(p, t.Name); ok {
					class = a.class
					break
				}
			}
		}
		b.ScanClass = class
		if class != NoPoll {
			rate, ok := d.classRates[class]
			if !ok {
				return fmt.Errorf("opcua-client: binding %q names undefined scan class %q — add WithScanClass(%q, rate)", t.Name, class, class)
			}
			sc := byClass[class]
			if sc == nil {
				sc = &scanClass{name: class, rate: rate}
				byClass[class] = sc
			}
			sc.bindings = append(sc.bindings, b)
			d.inputs = append(d.inputs, t.Name)
		}
		d.bindings = append(d.bindings, b)
		d.byName[t.Name] = b
		if t.Writable {
			d.outputs = append(d.outputs, t.Name)
		}
	}
	names := make([]string, 0, len(byClass))
	for n := range byClass {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		d.classes = append(d.classes, byClass[n])
	}
	d.inputs = append(d.inputs, online)
	sort.Strings(d.inputs)
	sort.Strings(d.outputs)
	return nil
}

// OnlineTagName is the synthesized BOOL companion's name — shared with the
// generator so tags/opcua.yaml declares exactly what the driver delivers.
func (d *Driver) OnlineTagName() string { return d.onlineTag }

// OnlineTags is io.OnlineTagger: the one companion, however it is named.
func (d *Driver) OnlineTags() []string { return []string{d.onlineTag} }

// OnlineTagFor is the companion a driver called name delivers:
// "<name>__Online" with the name reduced to an ST identifier (anything but
// a letter, digit or underscore becomes "_", as does a leading digit). The
// same reduction project.onlineTagFor applies.
func OnlineTagFor(name string) string {
	if name == "" {
		name = defaultName
	}
	b := []byte(name)
	for i, c := range b {
		if !(c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' && i > 0) {
			b[i] = '_'
		}
	}
	return string(b) + suffixOnline
}

// InputType names the IEC type an input delivers — what a manifest tag
// with no type: that no program declares starts at the zero of until the
// first read (runtime.TagDef.DriverType). The codec delivers bool, int64,
// float64 and string, so: Boolean is BOOL; the integers that fit 32 bits
// signed are DINT; UInt32, Int64, UInt64 and DateTime (unix milliseconds)
// are LINT; Float is REAL, Double LREAL; String is STRING. The __Online
// companion is BOOL. "" for a name the driver does not deliver.
func (d *Driver) InputType(name string) string {
	if name != "" && name == d.onlineTag {
		return "BOOL"
	}
	b, ok := d.byName[name]
	if !ok || b.ScanClass == NoPoll {
		return ""
	}
	return iecType(b.Type)
}

// iecType maps a binding's OPC UA built-in type onto the IEC type the
// codec's delivered value seeds as (see InputType).
func iecType(t string) string {
	switch t {
	case "Boolean":
		return "BOOL"
	case "SByte", "Byte", "Int16", "UInt16", "Int32":
		return "DINT"
	case "UInt32", "Int64", "UInt64", "DateTime":
		return "LINT"
	case "Float":
		return "REAL"
	case "Double":
		return "LREAL"
	case "String":
		return "STRING"
	}
	return ""
}

// Warnings are the configuration's non-fatal findings, for `naut check`:
// a username with no password in the environment, and no pki-dir when the
// configured security can pick an endpoint that needs a certificate.
func (d *Driver) Warnings() []string {
	var out []string
	if d.conn.Username != "" && d.conn.Password == "" {
		out = append(out, fmt.Sprintf("opcua-client driver %q: username %q is set but NAUTILUS_OPCUA_PASSWORD is empty here", d.name, d.conn.Username))
	}
	if m := strings.ToLower(d.conn.Security.Mode); d.conn.Username != "" && m != "sign" && m != "signandencrypt" {
		out = append(out, fmt.Sprintf("opcua-client driver %q: username %q without security-mode: Sign or SignAndEncrypt — the session is refused if the server offers only an unsecured endpoint, rather than send the password in the clear", d.name, d.conn.Username))
	}
	if d.conn.PKIDir == "" && !strings.EqualFold(d.conn.Security.Policy, "None") {
		out = append(out, fmt.Sprintf("opcua-client driver %q: no pki-dir — the session is refused if the endpoint chosen needs a client certificate (any security policy but None)", d.name))
	}
	return out
}

// Online is the <name>__Online verdict: the session is up and every scan
// class has been read once on it. It is also the Sparkplug device's health
// (project.driverHealth), so a DBIRTH never goes out half-filled.
func (d *Driver) Online() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.online && d.primed
}

// Name is the driver's identity (WithName).
func (d *Driver) Name() string { return d.name }

// Endpoint is the URL the driver dials.
func (d *Driver) Endpoint() string { return d.endpoint }

// SetWriteGate installs the write gate WriteOutputs consults: commands
// leave the driver only while gate() is true. The project wires it to
// redundancy leadership (leader.Elector.IsLeader). Reads are unaffected.
//
// While the gate is closed another replica may lead and write the same
// nodes, so nothing this driver wrote is trusted to still be there: once
// the gate reopens every output goes out again with the program's value,
// changed or not (#600). A driver that has seen the gate closed (a
// standby) has no start-up baseline either, so its first push once the
// gate opens commands every output (#606); a plain start that never saw
// it closed keeps the baseline. The driver sees the gate close and reopen
// by looking at it (gateOpen): on every WriteOutputs and flush, at least
// once a second while connected, and on every connect attempt. A gate
// that closes and reopens between two looks is not seen: one shorter than
// about a second while connected, or up to the retry backoff (60 s by
// default) while the session is down.
func (d *Driver) SetWriteGate(gate func() bool) {
	d.gateMu.Lock()
	d.writeGate = gate
	d.gateMu.Unlock()
}

// PlainWriteGate marks this driver's write gate as only a gate
// (io.PlainGated): open, it acts as with none. naut run gives it one in a
// project without redundancy too, open while the scans are live (#625).
func (d *Driver) PlainWriteGate() {}

var _ nio.PlainGated = (*Driver)(nil)

// SetSendGate installs a pair's gate with its send budget and term
// (io.SendGated, design §3.4): read immediately before every write
// request (each chunk), which runs to the budget as its deadline; one
// unanswered then has its socket reset in place (Connect.Fence), and the
// session is dialled again. With it installed, the session's socket is
// dialled with SO_LINGER 0, so every close of it is a reset.
func (d *Driver) SetSendGate(g nio.SendGate) {
	d.gateMu.Lock()
	d.sendGate = g
	d.gateMu.Unlock()
}

var _ nio.SendGated = (*Driver)(nil)

// paired reports whether a pair's send gate is installed.
func (d *Driver) paired() bool {
	d.gateMu.Lock()
	defer d.gateMu.Unlock()
	return d.sendGate != nil
}

// gateOpen reports whether commands may leave the driver right now. Every
// call is also a look at the gate: a look that finds it closed disarms the
// start-up baseline, and the first that finds it open again forgets every
// written value and asks the runtime for the outputs (OutputsWanted), so
// the push that answers sends them all. WriteOutputs, the only reader of
// written, looks first. Callers do not hold d.mu or d.wmu.
func (d *Driver) gateOpen() bool {
	open, _, _ := d.look()
	return open
}

// look is gateOpen with the send budget and the lease's term the same
// read gave (io.SendGate). A look that finds the gate open under another
// term than the last is a reopen too, closed between two looks or not: the
// lease was lost and won again (#1040).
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
	if open && term != 0 && d.leaseTerm.Load() == 0 {
		d.leaseTerm.CompareAndSwap(0, term) // the first term seen: nothing to forget
	}
	moved := open && term != 0 && d.leaseTerm.Load() != term && !mut("old_term_kept")
	// Steady state is one atomic load. A transition is made under turnMu,
	// and gateShut is cleared only after the forget, so a second looker
	// that finds the gate open meanwhile waits for the forget. (Here the
	// only reader of written is WriteOutputs, which looks first; one that
	// slipped through would at worst skip an unchanged value that the
	// push answering wanted then sends, so this mirrors modbus rather than
	// guarding a hazard of its own.)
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
			d.log.Info("opcua-client: write gate open again; every output goes out with the next push", "driver", d.name)
		}
		d.turnMu.Unlock()
	}
	return open, budget, term
}

// forgetWritten empties written and pending: no value is the on-change
// reference any more, so the next push sends them all, and no write queued
// or requeued before the reopen goes out after it (#1040).
func (d *Driver) forgetWritten() {
	d.mu.Lock() // the bump and the clear together: flushWrites takes its queue and gen under mu (#1568)
	d.reopens.Add(1)
	clear(d.written)
	clear(d.pending)
	clear(d.undecided)
	d.mu.Unlock()
}

// OutputsWanted is the driver's io.OutputsRequester: true once after it
// forgot commands (the write gate dropped them, or reopened), so the
// runtime hands it every output on the next scan.
func (d *Driver) OutputsWanted() bool {
	return d.wanted.Load() && d.wanted.Swap(false)
}

// ── names / classes ──────────────────────────────────────────────────────

// InputNames returns every tag the driver delivers values for: the polled
// bindings plus the "<name>__Online" companion — for
// runtime.Options.Inputs. The companion is present from Start even though a
// data tag stays absent until first read, so logic can interlock on
// __Online before the first poll.
func (d *Driver) InputNames() []string { return append([]string(nil), d.inputs...) }

// OutputNames returns the writable bindings — for runtime.Options.Outputs.
func (d *Driver) OutputNames() []string { return append([]string(nil), d.outputs...) }

// ScanClasses reports the resolved poll groups — for diagnostics and tests.
func (d *Driver) ScanClasses() map[string][]string {
	out := map[string][]string{}
	for _, c := range d.classes {
		for _, b := range c.bindings {
			out[c.name] = append(out[c.name], b.Name)
		}
		sort.Strings(out[c.name])
	}
	return out
}

// ── lifecycle ────────────────────────────────────────────────────────────

// Start launches the session loop. It returns immediately; use Health to
// observe connection state.
func (d *Driver) Start(ctx context.Context) {
	ctx, d.cancel = context.WithCancel(ctx)
	d.wmu.Lock()
	d.baseline = !d.sawShut.Load() // a standby has none (#606)
	d.holdBaseline = false
	d.wmu.Unlock()
	d.started.Store(true)
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		d.run(ctx)
	}()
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
// the server holds (io.BaselineHolder): a driver swapped in under
// HoldOutputsOnSwap commands nothing until an output changes. Call it after
// Start.
func (d *Driver) HoldBaseline() {
	d.wmu.Lock()
	d.holdBaseline = true
	d.wmu.Unlock()
}

// Started reports whether Start has run (io.StartReporter).
func (d *Driver) Started() bool { return d.started.Load() }

// Stop tears the session loop down and waits.
func (d *Driver) Stop() {
	if d.cancel != nil {
		d.cancel()
		d.wg.Wait()
	}
}

// ── io.Driver ────────────────────────────────────────────────────────────

// ReadInputs returns the latest snapshot, companion included. Once Start
// has been called it never errors: a dead session holds its last values
// (the tag store must never see a zero because a link dropped) and quality
// rides on Quality() and the companion. A data tag never delivered stays
// absent. Before Start it errors, so a project wired up but never started
// fails loudly rather than scanning zeros.
func (d *Driver) ReadInputs() (nio.Values, error) {
	if !d.started.Load() {
		return nil, fmt.Errorf("opcua-client: not started yet")
	}
	out := make(nio.Values, len(d.inputs))
	d.snapshotInto(out)
	return out, nil
}

// ReadInputsInto is ReadInputs without the per-scan allocation
// (io.BatchReader).
func (d *Driver) ReadInputsInto(dst nio.Values) error {
	if !d.started.Load() {
		return fmt.Errorf("opcua-client: not started yet")
	}
	if dst == nil {
		return fmt.Errorf("opcua-client: ReadInputsInto needs a non-nil map to fill")
	}
	n := d.snapshotInto(dst)
	if len(dst) != n {
		d.mu.Lock()
		for k := range dst {
			if _, ok := d.snapshot[k]; !ok && k != d.OnlineTagName() {
				delete(dst, k)
			}
		}
		d.mu.Unlock()
	}
	return nil
}

func (d *Driver) snapshotInto(dst nio.Values) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	for k, v := range d.snapshot {
		dst[k] = v
	}
	dst[d.OnlineTagName()] = d.online && d.primed
	return len(d.snapshot) + 1
}

// WriteOutputs queues changed values for the session loop.
//
// OUTPUTS ARE COMMANDS; AN UNCHANGED OUTPUT SINCE START IS NOT A COMMAND.
// The rules (modbus's, minus its keep-alive special case):
//
//  1. GATE. While the write gate is closed (not leader, logic faulted) no
//     command is queued or recorded.
//  2. BASELINE. The first snapshot after Start is not a set of commands
//     for an output the server already holds: each output is decided at
//     the first read of its node (#1121). Equal to the program's value:
//     recorded, nothing sent. Different: one command, so a controller that
//     computes true while the server holds false drives it. A node not read
//     yet waits for its first read (never taken as sent); one the server
//     answers without a good value (no read access) or that is never
//     polled is commanded once. A driver that has seen the write gate
//     closed (a standby) has no baseline: its first push commands
//     everything (#606). Under HoldBaseline (a driver swapped in with
//     HoldOutputsOnSwap) the baseline only records, whatever the server holds.
//  3. CHANGE. Thereafter a value equal to the last handed-over value is not
//     a command. A changed value is queued, last value per tag, and held
//     across a disconnect — flushed when the session reconnects.
func (d *Driver) WriteOutputs(vals nio.Values) error {
	d.wmu.Lock()
	baseline := d.baseline
	recordOnly := baseline && d.holdBaseline
	d.baseline = false
	d.wmu.Unlock()
	aware := d.scanAware.Load()
	if !d.gateOpen() {
		return nil
	}
	// The driver has asked for every output (the gate reopened, a session
	// was re-established, a write was lost) and the runtime has not taken
	// the ask yet: this push was built before it, so its event leaves are
	// not rebased. An event command asserting in it (TRUE) is recorded,
	// never sent: the first value after a reopen or a reconnect is a
	// baseline (design §2.3), and the runtime's rebase on the ask agrees
	// with it. A release (FALSE) goes out as any command: dropping it would
	// leave the node asserted.
	asked := d.wanted.Load()
	kicked := false
	d.mu.Lock()
	for name, v := range vals {
		b, ok := d.byName[name]
		if !ok || !b.Writable {
			continue
		}
		if asked && b.Event && !atRest(v) {
			d.written[name] = v
			delete(d.undecided, name)
			continue
		}
		if _, waiting := d.undecided[name]; waiting {
			// still waiting for a push computed from its live read: the
			// latest value is the one to decide with, baseline push or not
			d.undecided[name] = v
			kicked = d.decidableLocked(b, aware) && d.decideLocked(b) || kicked
			continue
		}
		if recordOnly {
			// Record, never send. A tag with a command already queued
			// keeps it: that one WAS asked for.
			if _, queued := d.pending[name]; !queued {
				d.written[name] = v
			}
		} else if baseline {
			if _, queued := d.pending[name]; queued {
				continue
			}
			d.undecided[name] = v
			kicked = d.decidableLocked(b, aware) && d.decideLocked(b) || kicked
		} else if prev, ok := d.written[name]; ok && sameScalar(prev, v) {
			// unchanged since the last value we accounted for
		} else {
			d.written[name] = v
			d.pending[name] = v
			kicked = true
		}
	}
	d.mu.Unlock()
	if kicked {
		nudge(d.kick)
	}
	return nil
}

// decidableLocked: b's undecided output may be decided now. With a runtime
// driving the driver, only when BeginScan froze it live for this scan;
// without one, at once for a node that was never read and otherwise once the
// live session has read it.
func (d *Driver) decidableLocked(b *binding, aware bool) bool {
	if aware {
		return d.scanLive[b.Name]
	}
	return b.ScanClass == NoPoll || (d.online && b.answered)
}

// BeginScan is the driver's io.ScanBeginner: the runtime calls it before it
// reads this scan's inputs. What the server has answered by now is delivered
// to that read, so the start-up baseline's outputs are decided only on the
// push that scan makes, never on one computed from init values before the
// first read (#1123). While the session is live and every polled node has
// been answered, it freezes the outputs as decidable, and asks the runtime
// for the whole output set when one is waiting.
func (d *Driver) BeginScan() {
	d.scanAware.Store(true)
	d.wmu.Lock()
	armed := d.baseline
	d.wmu.Unlock()
	d.mu.Lock()
	defer d.mu.Unlock()
	clear(d.scanLive)
	if !armed && len(d.undecided) == 0 {
		return
	}
	if !d.online {
		return
	}
	for _, b := range d.bindings {
		if b.ScanClass != NoPoll && !b.missing && !b.answered {
			return // part of the session is still unread: not live yet
		}
	}
	for _, b := range d.bindings {
		if b.Writable {
			d.scanLive[b.Name] = true
		}
	}
	for name := range d.undecided {
		if d.scanLive[name] {
			d.wanted.Store(true)
			break
		}
	}
}

// decideLocked settles one undecided output against what the server
// holds: recorded when equal, queued as one command when not (or when the
// server's value is unusable). Reports whether it queued. Caller holds
// d.mu.
func (d *Driver) decideLocked(b *binding) bool {
	v, ok := d.undecided[b.Name]
	if !ok {
		return false
	}
	delete(d.undecided, b.Name)
	d.written[b.Name] = v
	if sv, have := d.snapshot[b.Name]; have && !b.bad && sameServerValue(sv, v) {
		return false
	}
	d.pending[b.Name] = v
	return true
}

// sameServerValue compares the value read from the server with the
// program's: like sameScalar, but a program INT and a server Double that
// hold the same number are equal.
func sameServerValue(server, program any) bool {
	if sameScalar(server, program) {
		return true
	}
	a, aok := asFloat(server)
	b, bok := asFloat(program)
	return aok && bok && a == b
}

func asFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case int:
		return float64(x), true
	case int8:
		return float64(x), true
	case int16:
		return float64(x), true
	case int32:
		return float64(x), true
	case int64:
		return float64(x), true
	case uint8:
		return float64(x), true
	case uint16:
		return float64(x), true
	case uint32:
		return float64(x), true
	case uint64:
		return float64(x), true
	}
	return 0, false
}

func nudge(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// sameScalar compares two handed-over output values for on-change
// suppression, only ever with ==-safe kinds.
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

// ── session loop ─────────────────────────────────────────────────────────

// run is the session's life: connecting ⇄ connected with 1s→60s backoff on
// dial/IO errors. The ladder resets only once the server has answered a
// read on a session, not on a successful dial.
func (d *Driver) run(ctx context.Context) {
	backoff := d.retryMin
	for ctx.Err() == nil {
		d.gateOpen() // a look (see SetWriteGate), on every connect attempt
		conn := d.conn
		if d.paired() {
			conn.Fence = new(fence.Socket) // this session's socket (design §3.4)
		}
		sess, err := Dial(ctx, d.endpoint, conn)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			d.errs.Add(1)
			d.mu.Lock()
			d.retries++
			d.mu.Unlock()
			d.setState("error", err)
			d.settled.Store(true) // a failed first attempt counts (InputsReady)
			d.log.Warn("opcua-client: connect failed", "driver", d.name, "endpoint", d.endpoint, "error", err, "retryIn", backoff)
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			if backoff *= 2; backoff > d.retryMax {
				backoff = d.retryMax
			}
			continue
		}

		d.setLive(sess)
		d.onConnect(ctx, sess)
		if d.readMode == ReadModeSubscribe {
			d.serveSubscribed(ctx, sess)
		} else {
			d.serve(ctx, sess)
		}
		d.settled.Store(true) // a session that broke before it primed counts too (InputsReady)

		// Offline first: Close can take its timeout, and the values must
		// not read Good meanwhile.
		// The state row goes down with __Online, not after Close.
		d.mu.Lock()
		// The ladder resets once the session was of use: a read answered
		// (poll), or the subscriptions made (subscribe; a server that
		// answers the priming read but refuses to subscribe climbs it).
		answered := d.answered && (d.readMode != ReadModeSubscribe || d.primed)
		d.online, d.primed = false, false
		d.live = nil // no call may start on a session that is going away
		d.mu.Unlock()
		if ctx.Err() == nil {
			d.setState("error", nil)
		}
		sess.Close()
		if ctx.Err() != nil {
			return
		}
		if answered {
			backoff = d.retryMin
		}
		d.log.Warn("opcua-client: session lost", "driver", d.name, "endpoint", d.endpoint, "retryIn", backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff *= 2; backoff > d.retryMax {
			backoff = d.retryMax
		}
	}
}

// onConnect records what the server is, resolves every binding's namespace
// against the live table, and learns the server's read limit.
func (d *Driver) onConnect(ctx context.Context, sess *Session) {
	nss := sess.Client.Namespaces()
	info := serverInfo{
		policy:     policyName(sess.Endpoint.SecurityPolicyURI),
		mode:       modeName(sess.Endpoint.SecurityMode),
		namespaces: nss,
		maxNodes:   d.maxNodes,
		maxItems:   d.maxNodes,
	}
	index := make(map[string]uint16, len(nss))
	for i, uri := range nss {
		index[uri] = uint16(i)
	}
	// MaxNodesPerRead and MaxMonitoredItemsPerCall are Server/
	// ServerCapabilities/OperationLimits; a server that does not publish
	// one (or answers 0) keeps our default.
	rctx, cancel := context.WithTimeout(ctx, d.conn.Timeout)
	resp, err := sess.Client.Read(rctx, &ua.ReadRequest{NodesToRead: []*ua.ReadValueID{
		{NodeID: ua.NewNumericNodeID(0, maxNodesPerReadNode), AttributeID: ua.AttributeIDValue},
		{NodeID: ua.NewNumericNodeID(0, maxMonitoredItemsPerCallNode), AttributeID: ua.AttributeIDValue},
	}})
	cancel()
	limit := func(i int, into *int) {
		if err != nil || len(resp.Results) != 2 || !good(resp.Results[i].Status) || resp.Results[i].Value == nil {
			return
		}
		if n, ok := toValue(resp.Results[i].Value); ok {
			if lim, _ := toInt(n); lim > 0 && int(lim) < *into {
				*into = int(lim)
			}
		}
	}
	limit(0, &info.maxNodes)
	limit(1, &info.maxItems)
	if c := int(d.itemCap.Load()); c > 0 && c < info.maxItems {
		info.maxItems = c
	}

	d.mu.Lock()
	remapped := 0
	missing := 0
	for _, b := range d.bindings {
		b.bad, b.subst, b.answered, b.missing, b.notMonitored = false, false, false, false, false
		if b.Namespace == "" {
			continue
		}
		idx, ok := index[b.Namespace]
		if !ok {
			// Not on this server. The index the node id carries may now
			// belong to another namespace with a node of the same id, so
			// it is not read at all: Bad until the URI comes back.
			b.bad, b.missing = true, true
			missing++
			d.log.Warn("opcua-client: namespace not on server; tag reads Bad", "driver", d.name, "tag", b.Name, "namespace", b.Namespace)
			continue
		}
		if b.node.Namespace() != idx {
			b.node = withNamespace(b.node, idx)
			remapped++
		}
	}
	// An event command still queued (or waiting to be decided) here was
	// raised before this session existed (while there was none, or its
	// write did not complete before the last one broke): it is a trigger,
	// and one sent now would fire late, so it is dropped, said and counted,
	// before the session can flush it. A queued FALSE is the
	// trigger's release and stays queued: dropping it would leave the
	// server's node asserted. A level command stays queued.
	var dropped []string
	for _, queue := range []map[string]any{d.pending, d.undecided} {
		for name, v := range queue {
			if b := d.byName[name]; b != nil && b.Event && !atRest(v) {
				delete(queue, name)
				d.droppedEvents++
				dropped = append(dropped, name)
			}
		}
	}
	d.server = info
	d.online, d.answered, d.primed = true, false, false
	d.sessions++
	d.mu.Unlock()
	sort.Strings(dropped)
	for _, name := range dropped {
		d.log.Warn("opcua-client: event command dropped as the session was established: it was raised before the session (while the server could not be reached, or its write did not complete), and a trigger is never sent late",
			"driver", d.name, "tag", name)
	}
	d.setState("connected", nil)
	if d.connected.Add(1) > 1 && d.reassert {
		// The server may have restarted with its state reset: forget what
		// was written so the next push commands every output (#1061). A
		// gate that is closed drops that push (WriteOutputs), as ever.
		// Commands queued during the outage stay queued: they flush now,
		// and the push replaces them with the program's current value.
		// An event command's written value stays: a trigger is never
		// re-commanded, and a push that hands the held value again (one
		// built before the runtime takes the ask below, or one the runtime
		// re-hands because a sibling driver's error kept it from counting
		// the last push as handed) must find it no change. Its next change
		// still differs and goes out.
		d.mu.Lock()
		for name := range d.written {
			if b := d.byName[name]; b == nil || !b.Event {
				delete(d.written, name)
			}
		}
		d.mu.Unlock()
		d.wanted.Store(true)
		d.log.Info("opcua-client: session re-established; every output goes out with the next push", "driver", d.name)
	}
	d.log.Info("opcua-client: connected", "driver", d.name, "endpoint", d.endpoint,
		"policy", info.policy, "mode", info.mode, "readMode", d.readMode, "tags", len(d.bindings), "remapped", remapped, "missing", missing, "maxNodes", info.maxNodes)
}

// serverStateNode is Server_ServerStatus_State (ns=0;i=2259), the liveness
// read for a class none of whose bindings can be resolved.
const serverStateNode = 2259

// maxNodesPerReadNode is Server_ServerCapabilities_OperationLimits_
// MaxNodesPerRead (Part 5 §6.3.11), ns=0;i=11705.
const maxNodesPerReadNode = 11705

// withNamespace re-targets a node id at another namespace index. Numeric
// ids are rebuilt (a two-/four-byte encoding cannot carry a wide index);
// the rest are copied and re-stamped.
func withNamespace(n *ua.NodeID, ns uint16) *ua.NodeID {
	switch n.Type() {
	case ua.NodeIDTypeTwoByte, ua.NodeIDTypeFourByte, ua.NodeIDTypeNumeric:
		return ua.NewNumericNodeID(ns, n.IntID())
	}
	c := *n
	if err := c.SetNamespace(ns); err != nil {
		return n
	}
	return &c
}

// serve polls one connected session until it breaks or ctx ends. On
// connect: flush the queued writes first (a command must not wait behind
// a full poll cycle), then prime every class so the snapshot fills without
// waiting a slow class's interval.
func (d *Driver) serve(ctx context.Context, sess *Session) {
	if !d.flushWrites(ctx, sess) {
		return
	}
	for _, c := range d.classes {
		if !d.pollClass(ctx, sess, c) {
			return
		}
		c.next = time.Now().Add(c.rate)
	}
	d.mu.Lock()
	d.primed = true
	d.mu.Unlock()
	d.settled.Store(true)
	for {
		if ctx.Err() != nil {
			return
		}
		// At least once a second, so the write gate is looked at (see
		// SetWriteGate) when no class is due for longer than that.
		wake := time.Second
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
		case <-d.kick:
			timer.Stop()
			if !d.flushWrites(ctx, sess) {
				return
			}
		case <-timer.C:
			d.gateOpen() // a look, even with nothing queued
			if !d.flushWrites(ctx, sess) {
				return
			}
			now := time.Now()
			for _, c := range d.classes {
				if c.next.After(now) {
					continue
				}
				if !d.pollClass(ctx, sess, c) {
					return
				}
				c.next = time.Now().Add(c.rate)
			}
		}
	}
}

// pollClass reads one class's bindings in chunks of at most maxNodes.
// Returns false when the session can no longer be trusted (transport
// error → reconnect with backoff). A per-node bad status marks just that
// binding Bad; the rest of the class keeps delivering.
func (d *Driver) pollClass(ctx context.Context, sess *Session, c *scanClass) bool {
	d.mu.Lock()
	limit := d.server.maxNodes
	// A binding whose namespace is missing is not read (see onConnect).
	live := make([]*binding, 0, len(c.bindings))
	for _, b := range c.bindings {
		if !b.missing {
			live = append(live, b)
		}
	}
	d.mu.Unlock()
	if limit <= 0 {
		limit = 1
	}
	if len(live) == 0 && len(c.bindings) > 0 {
		// Every binding in the class is unresolvable. Still ask the server
		// something on the class's schedule, so a dead session is noticed
		// and __Online falls.
		rctx, cancel := context.WithTimeout(ctx, d.conn.Timeout)
		_, err := sess.Client.Read(rctx, &ua.ReadRequest{NodesToRead: []*ua.ReadValueID{{
			NodeID: ua.NewNumericNodeID(0, serverStateNode), AttributeID: ua.AttributeIDValue}}})
		cancel()
		if err != nil {
			d.errs.Add(1)
			d.mu.Lock()
			d.lastErr = err
			d.retries++
			d.mu.Unlock()
			return false
		}
		d.mu.Lock()
		d.answered = true
		d.mu.Unlock()
		return true
	}
	for start := 0; start < len(live); {
		end := min(start+limit, len(live))
		chunk := live[start:end]
		ids := make([]*ua.ReadValueID, len(chunk))
		d.mu.Lock()
		for i, b := range chunk {
			ids[i] = &ua.ReadValueID{NodeID: b.node, AttributeID: ua.AttributeIDValue}
		}
		d.mu.Unlock()

		t0 := time.Now()
		rctx, cancel := context.WithTimeout(ctx, d.conn.Timeout)
		resp, err := sess.Client.Read(rctx, &ua.ReadRequest{NodesToRead: ids, TimestampsToReturn: ua.TimestampsToReturnSource})
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return false
			}
			if sc, ok := err.(ua.StatusCode); ok && sc == ua.StatusBadTooManyOperations && limit > 1 {
				// The server's limit is lower than it said (or than our
				// default): halve and retry this chunk.
				limit = max(limit/2, 1)
				d.mu.Lock()
				d.server.maxNodes = limit
				d.mu.Unlock()
				d.log.Warn("opcua-client: read too large, halving", "driver", d.name, "maxNodes", limit)
				continue
			}
			d.errs.Add(1)
			d.mu.Lock()
			d.lastErr = err
			d.retries++
			d.mu.Unlock()
			d.log.Warn("opcua-client: read failed", "driver", d.name, "class", c.name, "error", err)
			return false
		}
		if len(resp.Results) != len(chunk) {
			d.errs.Add(1)
			d.mu.Lock()
			d.lastErr = fmt.Errorf("read: %d results for %d nodes", len(resp.Results), len(chunk))
			d.mu.Unlock()
			return false
		}
		rtt := time.Since(t0)
		d.reads.Add(1)

		d.mu.Lock()
		if d.rttMs == 0 {
			d.rttMs = float64(rtt.Microseconds()) / 1000
		} else {
			d.rttMs = 0.8*d.rttMs + 0.2*float64(rtt.Microseconds())/1000
		}
		d.answered = true
		for i, b := range chunk {
			d.apply(b, resp.Results[i])
		}
		d.mu.Unlock()
		start = end
	}
	return true
}

// apply takes one node's value as the server reported it — a Read result
// or a data change notification, the same rules for both — into the
// binding's state and the snapshot. A non-good status or a value that is
// not a scalar built-in makes the binding Bad, keeping its last value.
// Caller holds d.mu.
func (d *Driver) apply(b *binding, dv *ua.DataValue) {
	b.answered = true
	// The server has answered this node: a start-up baseline output waiting
	// on it is decided now, with the value just taken or, when none came
	// (no read access), commanded once (#1121).
	defer func() {
		if d.scanAware.Load() {
			return // decided on a push computed from this read (BeginScan)
		}
		if _, waiting := d.undecided[b.Name]; waiting && d.decideLocked(b) {
			nudge(d.kick)
		}
	}()
	if b.notMonitored {
		b.bad = true
		return
	}
	if dv != nil && substituted(dv.Status) {
		// Not Bad: the server stands behind the number as a deliberate
		// stand-in. Keep it and say so (#707); a non-scalar is still Bad.
		if v, ok, _ := d.valueOf(b, dv.Value); ok {
			b.bad, b.subst, b.delivered = false, true, true
			b.reads++
			d.snapshot[b.Name] = v
			return
		}
	}
	b.subst = false
	if dv == nil || !good(dv.Status) {
		if !b.bad && dv != nil {
			d.lastErr = fmt.Errorf("tag %s: %v", b.Name, dv.Status)
		}
		b.bad = true
		return
	}
	v, ok, why := d.valueOf(b, dv.Value)
	if !ok {
		if !b.bad {
			d.lastErr = fmt.Errorf("tag %s: %w", b.Name, why)
		}
		b.bad = true
		return
	}
	b.bad = false
	b.delivered = true
	b.reads++
	d.snapshot[b.Name] = v
}

// Reads counts the answers that make the binding name's value current: each
// good value the server answered for it, and, in read-mode subscribe, each
// probe that found the subscription healthy (a value that does not change
// is never notified again, and a live subscription keeps the held one
// current). 0 for none or no such binding. ReadInputs hands the last value
// every scan; a change of this count says it is current as of later. Used by
// the IO-Link port gate to confirm an image from a read after it was handed.
func (d *Driver) Reads(name string) uint64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	if b, ok := d.byName[name]; ok {
		if d.readMode == ReadModeSubscribe {
			return b.reads + d.liveProbes
		}
		return b.reads
	}
	return 0
}

// Sessions counts the sessions established since Start: a change says the
// session was lost and made again, however short the outage.
func (d *Driver) Sessions() uint64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.sessions
}

// Reopens counts the write gate opening again (a takeover after a spell as
// standby, a new lease term, a hold released): every output was forgotten
// and goes out again, and what the server holds may be another writer's.
func (d *Driver) Reopens() uint64 { return d.reopens.Load() }

// ForgetWritten drops name's last handed-over value, so the next push that
// carries it is sent even if unchanged (the IO-Link port gate re-sending an
// image the server never showed, #1545). It is not io.OutputForgetter: the
// runtime's own forgets are left as they are.
func (d *Driver) ForgetWritten(name string) {
	d.mu.Lock()
	delete(d.written, name)
	d.mu.Unlock()
}

// flushWrites pushes the pending writes with the Write service. Returns
// false when the session broke; unattempted writes stay queued for the
// reconnect. A per-node bad status means the server refused THIS write on
// a healthy session: it is dropped (re-queueing would loop forever) and
// reported.
func (d *Driver) flushWrites(ctx context.Context, sess *Session) bool {
	d.mu.Lock()
	gen := d.reopens.Load() // with the queue, under mu: a reopen clears both at once (see the chunk loop)
	if len(d.pending) == 0 {
		d.mu.Unlock()
		return true
	}
	work := d.pending
	d.pending = map[string]any{}
	limit := d.server.maxNodes
	d.mu.Unlock()
	if testHookAfterSwap != nil {
		testHookAfterSwap()
	}
	if limit <= 0 {
		limit = 1
	}

	// The gate is checked again here, not only when the command was
	// queued: a replica that lost leadership during an outage must not
	// send what it queued while it led. Dropped commands are forgotten
	// (not recorded as written), so the same value is a command again
	// once the gate reopens.
	forget := func(names []string) {
		d.mu.Lock()
		for _, name := range names {
			delete(d.written, name)
		}
		d.mu.Unlock()
		d.wanted.Store(true) // the commands it dropped: ask for them (#601)
	}
	if !d.gateOpen() {
		all := make([]string, 0, len(work))
		for name := range work {
			all = append(all, name)
		}
		forget(all)
		d.log.Warn("opcua-client: write gate closed; queued writes dropped", "driver", d.name, "count", len(all))
		return true
	}

	var items []*ua.WriteValue
	var names []string
	for name, v := range work {
		b := d.byName[name]
		d.mu.Lock()
		missing := b.missing
		if missing {
			delete(d.written, name)
		}
		d.mu.Unlock()
		if missing {
			d.errs.Add(1)
			d.log.Warn("opcua-client: write dropped: namespace not on server", "driver", d.name, "tag", name, "namespace", b.Namespace)
			continue
		}
		variant, err := toVariant(b.Type, v)
		if err != nil {
			d.errs.Add(1)
			d.mu.Lock()
			d.lastErr = fmt.Errorf("write %s: %w", name, err)
			d.mu.Unlock()
			d.log.Warn("opcua-client: write dropped", "driver", d.name, "tag", name, "error", err)
			continue
		}
		d.mu.Lock()
		node := b.node
		d.mu.Unlock()
		items = append(items, &ua.WriteValue{
			NodeID:      node,
			AttributeID: ua.AttributeIDValue,
			Value:       &ua.DataValue{EncodingMask: ua.DataValueValue, Value: variant},
		})
		names = append(names, name)
	}

	requeue := func(from int) {
		if testHookBeforeRequeue != nil {
			testHookBeforeRequeue()
		}
		d.mu.Lock()
		if d.reopens.Load() != gen && !mut("old_term_kept") {
			// A reopen since this flush took its queue (a lease lost and
			// won again): the rest is the previous leadership's (#1047
			// review), never put back.
			d.mu.Unlock()
			return
		}
		for _, n := range names[from:] {
			if _, exists := d.pending[n]; !exists {
				d.pending[n] = work[n]
			}
		}
		d.mu.Unlock()
	}

	for start := 0; start < len(items); {
		// The gate is read immediately before every chunk, the first too
		// (design §3.4): a demotion while a batch is on the wire stops the
		// rest of it (G1c, #861), and each chunk runs to the gate's send
		// budget as its deadline.
		deadline, _, ok, done := fence.Begin(d.look, time.Now()) // the budget counts from before the read
		if !ok || !fence.Started(deadline, time.Now()) {
			done()
			// Part of the batch may already have reached the server: say
			// how much, and name what did not, so an operator can tell
			// what the PLC got.
			rest := names[start:]
			forget(rest)
			d.log.Warn("opcua-client: write gate closed mid-batch; the rest dropped",
				"driver", d.name, "sent", start, "dropped", len(rest), "tags", rest)
			return true
		}
		if d.reopens.Load() != gen && !mut("old_term_kept") {
			done()
			// A reopen since this flush took its queue (the lease lost and
			// won again): the rest is the previous leadership's. Forgotten
			// as written, and the outputs asked for again (#1040).
			forget(names[start:])
			d.log.Warn("opcua-client: the gate reopened since this flush began; the rest dropped and the outputs asked for again",
				"driver", d.name, "dropped", len(names)-start)
			return true
		}
		end := min(start+limit, len(items))
		wctx, cancel := context.WithTimeout(ctx, d.conn.Timeout)
		wctx, fcancel := fence.Context(wctx, deadline)
		stop := fence.ArmAbort(sess.Fence, deadline)
		fence.BeforeSend()
		resp, err := sess.Client.Write(wctx, &ua.WriteRequest{NodesToWrite: items[start:end]})
		fired := stop()
		if fired {
			d.timerAborts.Add(1)
		}
		if !deadline.IsZero() && (fired || (err != nil && !time.Now().Before(deadline))) {
			fence.Cut(d.name) // began, and its deadline passed: one write cut
		}
		fcancel()
		cancel()
		if err != nil && !deadline.IsZero() && sess.Fence != nil {
			// A fenced write that failed (its deadline passed with it, or
			// its answer, still out): reset the socket in place so nothing
			// the kernel holds of it leaves after the lease; the session is
			// dialled again.
			if sess.Fence.Abort() {
				d.aborts.Add(1)
			}
		}
		done() // answered, or failed and reset: ended for a drain
		if err != nil {
			d.errs.Add(1)
			if ctx.Err() == nil {
				d.mu.Lock()
				d.lastErr = fmt.Errorf("write %v: %w", names[start:end], err)
				d.retries++
				d.mu.Unlock()
				d.log.Warn("opcua-client: write failed", "driver", d.name, "tags", names[start:end], "error", err)
			}
			requeue(start)
			return false
		}
		for i, sc := range resp.Results {
			if good(sc) {
				d.writes.Add(1)
				continue
			}
			d.errs.Add(1)
			d.mu.Lock()
			d.lastErr = fmt.Errorf("write %s: %v", names[start+i], sc)
			d.mu.Unlock()
			d.log.Warn("opcua-client: write refused", "driver", d.name, "tag", names[start+i], "status", sc)
		}
		start = end
	}
	return true
}

// testHookAfterSwap and testHookBeforeRequeue, when set (by tests), run in
// flushWrites right after it takes its queue, and right before it puts a
// failed chunk back.
var testHookAfterSwap, testHookBeforeRequeue func()

// setState records a state transition with its start time; lastErr is
// kept when err is nil so the reason survives into the backoff wait.
func (d *Driver) setState(state string, err error) {
	d.mu.Lock()
	if d.state != state {
		d.state = state
		d.sinceMs = time.Now().UnixMilli()
	}
	if err != nil {
		d.lastErr = err
	}
	d.mu.Unlock()
}

// InputsReady is the driver's io.InputsReadier. Its one source is the
// server session: ready once the first session's priming read of every scan
// class has delivered (poll mode and subscribe mode alike: subscribe primes
// with the same batched read before it subscribes), or the first connect
// attempt failed, or the first session broke before it primed. A driver with
// no bindings is ready at once. Sticky: a later session loss does not take
// it back. An atomic load.
func (d *Driver) InputsReady() bool {
	return d.settled.Load() || len(d.bindings) == 0
}

// Interface conformance.
var (
	_ nio.InputsReadier    = (*Driver)(nil)
	_ nio.Driver           = (*Driver)(nil)
	_ nio.BatchReader      = (*Driver)(nil)
	_ nio.QualityReporter  = (*Driver)(nil)
	_ nio.OutputsRequester = (*Driver)(nil)
)

// atRest says whether an event command's value is its rest, FALSE (as the
// value would be written: toBool): its release, which is safe to send late.
// An event command is a Boolean (Validate), so nothing else is at rest.
func atRest(v any) bool {
	b, err := toBool(v)
	return err == nil && !b
}
