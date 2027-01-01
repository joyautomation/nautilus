package sparkplug

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/sparkplug/spb"
)

// Config is the Sparkplug B edge-node identity and broker connection.
type Config struct {
	BrokerURL string // e.g. "tcp://localhost:1883", "ssl://host:8883"
	GroupID   string // Sparkplug group_id
	EdgeNode  string // Sparkplug edge_node_id
	ClientID  string // MQTT client id (default "<group>-<edge>")
	Username  string
	Password  string
	Keepalive time.Duration // default 30s
	// BdSeqFile persists the birth-death sequence across restarts (TCK wants
	// bdSeq to increment across sessions). Empty = in-memory only (starts 0).
	BdSeqFile string
	// PublishInterval is how often the node samples the tag store for changes
	// (default 100ms). RBE decides what actually publishes.
	PublishInterval time.Duration
	// PrimaryHostID gates birth on a primary host's STATE (see host.go).
	// Empty = publish immediately, no gating.
	PrimaryHostID string
	// PrimaryHostOffline is what the node does when that host's STATE goes
	// offline (see primaryhost.go). The zero value, HostOfflineBuffer, keeps
	// the session; HostOfflineDisconnect ends it, as Sparkplug 3.0 has it.
	// Ignored without a PrimaryHostID.
	PrimaryHostOffline HostOfflineAction
	// DeviceDeathDelay is how long a born device must stay unhealthy
	// before its DDEATH. One that recovers inside it sends no DDEATH and no
	// DBIRTH: one continuous device life. Zero (the default) sends DDEATH on
	// the first unhealthy tick. Nothing is sent for the device while its
	// death is held (no DDATA, no heartbeat), so a host shows its last
	// values with no quality and no updates. Births are not delayed.
	DeviceDeathDelay time.Duration
	Log              *slog.Logger
}

// Device is a Sparkplug device behind this edge node — one io.Driver's worth
// of tags, with a lifecycle (DBIRTH/DDEATH) that tracks its connection health.
// It is born once healthy and its first read has reached the tag store
// (deviceReady), so a DBIRTH never goes out empty ahead of the data.
type Device struct {
	ID     string      // Sparkplug device_id
	Tags   []string    // tag-store names this device contributes
	Health func() bool // current comms health; nil = always healthy
}

// Node is a Sparkplug B edge node publishing a runtime's tag store.
type Node struct {
	cfg Config
	rt  *runtime.Runtime
	log *slog.Logger
	cli mqtt.Client

	devices  []Device
	tagOwner map[string]string // ir.NameKey(tag) -> device id; use ownerOf
	// instances: ir.NameKey of every instance tag (runtime.Instances, fixed
	// at load). Each publishes at node level with member Quality
	// (quality.go), never on a device.
	instances map[string]bool
	// instDefs: each instance's definition by stored name, instOfType the
	// instances of each type (ir.NameKey of both), tmeta what the wirings
	// add to a Template (templatemeta.go). Fixed at load.
	instDefs   map[string]runtime.InstanceDef
	instOfType map[string][]string
	tmeta      TemplateMeta
	// tickQ: memberQualities for the tick or birth in progress, asked of
	// the runtime before n.mu is taken. Under n.mu.
	tickQ map[string]map[string]nio.Quality
	// instName: each published instance tag's stored name → its key in
	// instances and tickQ, rebuilt with the shape (refreshShapeLocked) so a
	// tick does not fold names. Under n.mu.
	instName map[string]string
	// qName: each PLAIN tag that carries, or has carried, member qualities
	// (a refused member, #1629) → its key in tickQ: kept, so a change back
	// is published and a replay restates it (quality.go).
	qName map[string]string
	// tickLive: the tick in progress can deliver live (see scanAndPublish).
	// Under n.mu.
	tickLive bool
	writable []string // WithWritable patterns; empty = every write refused
	id       Identity // SetIdentity: the auth: block's policy and the journal (identity.go); under n.mu
	needID   bool     // WithIdentityRequired: no command write without an Identity
	flatten  bool     // WithFlattenUDTs: UDT members as plain metrics, no Templates

	// publish classes
	classRBE    map[string]RBE
	assignments []classAssignment

	// pubMu serialises the node's session messages onto the wire. A birth
	// (NBIRTH, then each DBIRTH) and a publish tick (DATA, device
	// DBIRTH/DDEATH, store-and-forward replay) each hold it from the moment
	// they decide what to send until the last of it is handed to paho, so
	// the two never interleave — and paho writes publishes in the order they
	// are issued, so that is the wire order too. Lock order: pubMu, then mu.
	// The NCMD handler never waits on it (paho with OrderMatters must not
	// block in a callback) — see requestRebirth. The primary-host STATE
	// handler's birth does, as it always waited on its own NBIRTH publish;
	// every wait under pubMu is bounded by tokenTimeout or the lost signal.
	pubMu sync.Mutex

	mu        sync.Mutex
	bdSeq     uint64
	seq       uint64
	born      bool
	bornMs    int64  // epoch ms of the last NBIRTH
	msgs      uint64 // DATA messages published (NDATA + DDATA)
	lastPubMs int64  // epoch ms of the last DATA publish
	rbeState  map[string]*rbeState
	known     map[string]bool // metric names present in the last birth
	devHealth map[string]bool
	// devDownSince: when each born device was first seen unhealthy, while
	// its DDEATH waits out Config.DeviceDeathDelay.
	devDownSince map[string]time.Time
	// devPartialSince: when each healthy device with only some of its tags
	// in the store started waiting for the rest (deviceReadyLocked).
	devPartialSince map[string]time.Time
	birthWait       time.Duration // deviceBirthWait when 0; tests shorten it
	hostOnline      bool
	hostTS          int64 // last STATE timestamp seen (monotonic guard)
	rebirthTimer    *time.Timer
	// cmdWarned dedupes the log-once diagnostics handleCommand emits (a
	// template command for an unknown tag, an unknown member), keyed by an
	// opaque reason string.
	cmdWarned map[string]bool
	// cmdRefused counts command writes the write gate refused (writegate.go).
	cmdRefused uint64
	// unpublishable names the tags a birth found no Sparkplug shape for (an
	// array of structs, a multi-dimensional array — see publishable). They
	// are left out of the birth and its data rather than failing it, so one
	// such tag does not take every other metric down with it; each is
	// logged once, and counted as born so it does not request a rebirth
	// every tick. Kept across births.
	unpublishable map[string]bool
	// rebirthPending is set the moment a rebirth is requested — synchronously
	// in the NCMD handler, before the rebirth itself is scheduled — and
	// cleared by the birth that answers it. While it is set the node is not
	// live (liveLocked): no DATA, DBIRTH or DDEATH is issued.
	rebirthPending bool
	stopping       bool           // set by Stop before it mutates bdSeq/born; birth/Rebirth no-op once true
	inflight       sync.WaitGroup // in-flight birth()/Rebirth() calls; Stop waits for this to drain

	// Publish-tick working set, all under n.mu. The tag STORE decides when
	// these are stale: everything here is derived from the set of tag NAMES,
	// which changes only when a tag is created, so it is rebuilt on a change
	// of runtime.Tags.NameGeneration and never once per tick. Before this,
	// every 100ms tick re-sorted 550 names (once per destination) and
	// re-ran path.Match over every class pattern for every tag.
	shapeGen  uint64                    // Tags.NameGeneration this was built from
	shapeOK   bool                      // false until the first build
	pubNames  []string                  // published tags, sorted
	ownerName map[string][]string       // device id ("" = node) → its sorted tags
	tagRBE    map[string]RBE            // published tag → its resolved class rule
	snapBuf   map[string]runtime.Sample // reused across ticks; see Tags.SnapshotInto
	snapGen   uint64                    // store write generation snapBuf holds

	sf     *storeForward // nil unless WithStoreForward
	sfFile string        // WithStoreForwardFile: journal sf here

	tokenTimeout time.Duration // bound on every MQTT token wait; tests shorten it
	// retryInterval is how long a client made by newSession waits between
	// connect attempts while the broker refuses it (sessionRetryInterval;
	// tests shorten it).
	retryInterval time.Duration
	// ownsClient is set by Start: n.cli is the node's own paho client, and a
	// lost connection starts a new session (newSession). Tests that hand the
	// node a fake client leave it false.
	ownsClient bool
	// lost is closed by connectionLost and replaced for the next connection.
	// A publish captures it before issuing its token and waits on it too, so
	// a token orphaned by a teardown is abandoned the moment paho reports the
	// loss instead of at tokenTimeout.
	lost chan struct{}
	// hold delays the next connect while sessions do not last (holdoff.go).
	hold holdoff
	// births counts birth() completions. A publish that started before a
	// birth and failed after it must not hand its seq back into the new
	// sequence; the count is what tells the two apart.
	births uint64

	// A redundant pair's edge node (redundant.go, #798).
	gate       atomic.Pointer[func() bool] // SetPublishGate; nil = open
	avoidPeer  func() (uint64, bool)       // WithBdSeqAvoid
	deathWatch bool                        // WithDeathWatch
	extra      func() []Metric             // WithNodeMetrics
	extraLast  map[string]any              // under mu: each extra metric's last published value
	extraSet   map[string]bool             // under mu: the extra metrics' names, as of the last birth
	sendCount  func() (done func())        // WithSendCount; nil = not counted
	// started: a Start has run. Without a bdseq-file the next Start goes
	// on from the bdSeq the last Stop moved to, not from 0 again.
	started bool

	cancel context.CancelFunc
	done   chan struct{}

	background     bool          // WithBackgroundConnect
	connectTimeout time.Duration // one connect attempt, handshake included
	saidUp         bool          // under pubMu: "sparkplug up" has been logged
}

const (
	connectTimeout = 30 * time.Second
	// sessionRetryInterval is how long a client made by newSession waits
	// between connect attempts while the broker is unreachable or refuses it.
	// The first attempt is immediate.
	sessionRetryInterval = 5 * time.Second
	// tokenTimeout bounds every MQTT token wait in the edge node (the same
	// bound sparkplug/host uses). A QoS 0 publish completes on the socket
	// write, so a token still pending after this long belongs to a link that
	// is dead, not slow.
	tokenTimeout = 10 * time.Second
	// tokenLeak bounds how long a publish whose wait timed out stays
	// counted for a switchover's drain (WithSendCount): well past paho's
	// 30 s queue timeout, as sparkplug/host's, so a token paho never
	// completes does not hold every later drain.
	tokenLeak = 2 * time.Minute
)

var (
	// errPublishTimeout: the token neither completed nor failed within
	// tokenTimeout.
	errPublishTimeout = errors.New("sparkplug: publish timed out")
	// errConnectionLost: paho reported the connection the token was issued on
	// lost before the token completed.
	errConnectionLost = errors.New("sparkplug: publish abandoned, connection lost")
	// errFenced: the publish gate is closed (redundant.go).
	errFenced = errors.New("sparkplug: not published, this controller does not lead its redundant pair")
)

// Option configures a Node.
type Option func(*Node)

// WithDevice registers a Sparkplug device — typically an io.Driver's tags,
// with Health wired to the driver so the device births/dies with its link.
func WithDevice(d Device) Option {
	return func(n *Node) { n.devices = append(n.devices, d) }
}

// WithBackgroundConnect makes Start begin the first connect and return
// without waiting for the broker. A broker that is away, or that answers
// nothing, is retried as after a lost connection, and the node births once
// it is reached. Start then fails only for what is wrong on this box (the
// store-and-forward file), so a nil return does not mean connected: see
// Status.
func WithBackgroundConnect() Option {
	return func(n *Node) { n.background = true }
}

// New builds an edge node over a runtime. Publish policy (classes, devices)
// is supplied via options.
func New(rt *runtime.Runtime, cfg Config, opts ...Option) (*Node, error) {
	if cfg.GroupID == "" || cfg.EdgeNode == "" {
		return nil, fmt.Errorf("sparkplug: GroupID and EdgeNode are required")
	}
	if cfg.BrokerURL == "" {
		cfg.BrokerURL = "tcp://localhost:1883"
	}
	if cfg.ClientID == "" {
		cfg.ClientID = cfg.GroupID + "-" + cfg.EdgeNode
	}
	if cfg.Keepalive == 0 {
		cfg.Keepalive = 30 * time.Second
	}
	if cfg.PublishInterval == 0 {
		cfg.PublishInterval = 100 * time.Millisecond
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	n := &Node{
		cfg:             cfg,
		rt:              rt,
		log:             cfg.Log,
		classRBE:        map[string]RBE{DefaultClass: {}},
		rbeState:        map[string]*rbeState{},
		known:           map[string]bool{},
		devHealth:       map[string]bool{},
		devDownSince:    map[string]time.Time{},
		devPartialSince: map[string]time.Time{},
		tagOwner:        map[string]string{},

		connectTimeout: connectTimeout,
		tokenTimeout:   tokenTimeout,
		retryInterval:  sessionRetryInterval,
		hold:           holdoff{base: holdBase, max: holdMax, stable: stableAfter},
		lost:           make(chan struct{}),
	}
	for _, o := range opts {
		o(n)
	}
	// Validate metric-class assignments name a defined class.
	for _, a := range n.assignments {
		if a.class == NoPublish {
			continue
		}
		if _, ok := n.classRBE[a.class]; !ok {
			return nil, fmt.Errorf("sparkplug: WithMetricClass(%q, ...) names an undefined class — add WithPublishClass(%q, ...)", a.class, a.class)
		}
	}
	if err := validateWritable(n.writable); err != nil {
		return nil, err
	}
	if n.sfFile != "" {
		if n.sf == nil {
			return nil, fmt.Errorf("sparkplug: WithStoreForwardFile needs WithStoreForward — the file journals that buffer")
		}
		n.sf.path, n.sf.log = n.sfFile, n.log
	}
	// Devices: each id births on its own topic, so it must be a legal topic
	// level and unique; each tag rides exactly one device, or a command
	// addressed to one could write a tag the other publishes.
	for name, def := range rt.Instances() {
		if n.instances == nil {
			n.instances = map[string]bool{}
			n.instDefs = map[string]runtime.InstanceDef{}
			n.instOfType = map[string][]string{}
		}
		n.instances[ir.NameKey(name)] = true
		n.instDefs[name] = def
		if t := rt.Tags().TypeOf(name); t != nil && t.Kind == ir.TypeStruct && t.Struct != nil {
			tk := ir.NameKey(t.Struct.Name)
			n.instOfType[tk] = append(n.instOfType[tk], ir.NameKey(name))
		}
	}
	// An instance tag publishes at node level whatever connection delivers
	// it (design §3): its memory and command members stay alive across a
	// DDEATH, and a staleness reaches the host as member Quality instead.
	// So it is no device's tag, even where a driver lists it as an input
	// (an EtherNet/IP fill delivers under the instance's own name).
	for i, d := range n.devices {
		if len(n.instances) == 0 {
			break
		}
		kept := make([]string, 0, len(d.Tags))
		for _, t := range d.Tags {
			if !n.instances[ir.NameKey(t)] {
				kept = append(kept, t)
			}
		}
		n.devices[i].Tags = kept
	}
	seen := map[string]bool{}
	for _, d := range n.devices {
		if err := validDeviceID(d.ID); err != nil {
			return nil, err
		}
		if seen[d.ID] {
			return nil, fmt.Errorf("sparkplug: device %q is registered twice", d.ID)
		}
		seen[d.ID] = true
		for _, t := range d.Tags {
			if other, dup := n.ownerOf(t); dup {
				return nil, fmt.Errorf("sparkplug: tag %q is on both device %q and device %q — a tag publishes on exactly one", t, other, d.ID)
			}
			n.tagOwner[ir.NameKey(t)] = d.ID
		}
	}
	return n, nil
}

// validDeviceID refuses a device id that cannot be one MQTT topic level:
// empty, or carrying a level separator or wildcard (Sparkplug B §4.1.1.4).
func validDeviceID(id string) error {
	if id == "" {
		return fmt.Errorf("sparkplug: a device needs an id")
	}
	if strings.ContainsAny(id, "/+#") {
		return fmt.Errorf("sparkplug: device id %q may not contain '/', '+' or '#'", id)
	}
	return nil
}

// ── topics ────────────────────────────────────────────────────────────────

func (n *Node) topic(msgType string) string {
	return fmt.Sprintf("spBv1.0/%s/%s/%s", n.cfg.GroupID, msgType, n.cfg.EdgeNode)
}

func (n *Node) deviceTopic(msgType, device string) string {
	return fmt.Sprintf("spBv1.0/%s/%s/%s/%s", n.cfg.GroupID, msgType, n.cfg.EdgeNode, device)
}

// ── lifecycle ─────────────────────────────────────────────────────────────

// Start connects to the broker (in the background with
// WithBackgroundConnect) and runs the node until ctx is cancelled or Stop
// is called. A lost connection is a new session: a new client whose
// will carries the next bdSeq (newSession), not paho's auto-reconnect.
func (n *Node) Start(ctx context.Context) error {
	ctx, n.cancel = context.WithCancel(ctx)
	n.done = make(chan struct{})
	n.pubMu.Lock()
	n.saidUp = false
	n.pubMu.Unlock()

	// bdSeq for this session: (persisted+1)%256. The will and the NBIRTH
	// must carry the same value, so load it before building the will.
	n.mu.Lock()
	if n.cfg.BdSeqFile != "" || !n.started {
		n.bdSeq = n.loadBdSeq()
	}
	n.bdSeq = n.avoidBdSeq(n.bdSeq)
	n.started = true
	n.stopping = false // clear any stop from a previous session (Node is reused across Start/Stop)
	n.ownsClient = true
	n.hold.up, n.hold.short = time.Time{}, 0
	n.mu.Unlock()

	// The store-and-forward file: a backlog a previous process left there
	// is loaded now and replays, as historical, after the first birth.
	if n.sf != nil {
		if err := n.sf.open(); err != nil {
			return err
		}
	}

	opts, err := n.clientOptions()
	if err != nil {
		return n.failStart(err)
	}
	if n.background {
		// paho drops a broker URL it cannot parse, and then fails at once
		// without retrying: nobody is waiting to hear that.
		if len(opts.Servers) == 0 {
			return n.failStart(fmt.Errorf("sparkplug: connect %s: not a broker URL", ShownBrokerURL(n.cfg.BrokerURL)))
		}
		n.retryConnect(opts)
		opts.SetConnectionNotificationHandler(n.firstConnect())
		n.log.Info("sparkplug: connecting to " + ShownBrokerURL(n.cfg.BrokerURL))
	}
	cli := mqtt.NewClient(opts)
	n.mu.Lock()
	n.cli = cli
	n.mu.Unlock()
	tok := cli.Connect()
	if n.background {
		go n.run(ctx) // onConnect births, whenever the broker answers
		return nil
	}
	if !tok.WaitTimeout(n.connectTimeout) {
		return n.failStart(fmt.Errorf("sparkplug: connect %s: timed out", ShownBrokerURL(n.cfg.BrokerURL)))
	}
	if tok.Error() != nil {
		return n.failStart(fmt.Errorf("sparkplug: connect %s: %w", ShownBrokerURL(n.cfg.BrokerURL), tok.Error()))
	}

	go n.run(ctx)
	return nil
}

// retryConnect makes a client try until the broker accepts, the first
// attempt at once.
func (n *Node) retryConnect(opts *mqtt.ClientOptions) {
	n.mu.Lock()
	retry := n.retryInterval
	n.mu.Unlock()
	opts.SetConnectRetry(true).SetConnectRetryInterval(retry)
}

// firstConnect logs what the first, unwaited connect meets: paho retries
// silently. Each different reason is logged once, so a broker that stays
// away is one line, and one that comes up refusing the login says so.
func (n *Node) firstConnect() mqtt.ConnectionNotificationHandler {
	said := map[string]bool{} // paho calls the handler from its one connect goroutine
	broker := ShownBrokerURL(n.cfg.BrokerURL)
	return func(_ mqtt.Client, note mqtt.ConnectionNotification) {
		x, ok := note.(mqtt.ConnectionNotificationFailed)
		if !ok {
			return
		}
		// Without digits: a read error names the port this attempt used.
		if why := digits.ReplaceAllString(x.Reason.Error(), ""); !said[why] {
			said[why] = true
			n.log.Warn("sparkplug: cannot connect to the broker; still trying", "broker", broker, "error", x.Reason)
		}
	}
}

var digits = regexp.MustCompile(`[0-9]+`)

// failStart undoes a Start that did not connect, so the node can be
// started again and a Stop is a no-op (it would otherwise wait for a tick
// loop that never ran): the context is cancelled, the client (one that
// connects late would subscribe and birth) disconnected, and the
// store-and-forward file closed.
func (n *Node) failStart(err error) error {
	n.mu.Lock()
	n.stopping = true // a late connect's birth is a no-op (beginInflight)
	cli := n.cli
	n.mu.Unlock()
	n.cancel()
	n.cancel = nil
	if cli != nil {
		cli.Disconnect(0)
	}
	n.closeStoreForward()
	return err
}

// clientOptions builds the MQTT options for one session: its will is the
// NDEATH for the current bdSeq, which it persists (the will and the NBIRTH
// must carry the same value). A new session — Start, a lost connection, or
// the node ending its session for an offline primary host — needs a new
// client, as paho fixes the will when the client is made.
//
// paho's auto-reconnect is off for exactly that reason: it would CONNECT
// again with this client's will, so bdSeq would not move on across the
// reconnect (tck-id-topics-nbirth-bdseq-increment), and a will from the
// dead connection, fired late by the broker, could not be told from the
// death of the new one. connectionLost starts the next session instead.
func (n *Node) clientOptions() (*mqtt.ClientOptions, error) {
	n.mu.Lock()
	bd := n.bdSeq
	n.mu.Unlock()
	willTopic := n.topic("NDEATH")
	willPayload, err := deathPayloadFor(bd)
	if err != nil {
		return nil, err
	}
	n.saveBdSeq(bd)

	opts := mqtt.NewClientOptions().
		AddBroker(n.cfg.BrokerURL).
		SetClientID(n.cfg.ClientID).
		SetKeepAlive(n.cfg.Keepalive).
		SetCleanSession(true).
		SetAutoReconnect(false).
		SetConnectTimeout(n.connectTimeout).
		SetOrderMatters(true).
		SetBinaryWill(willTopic, willPayload, 1, false).
		SetOnConnectHandler(n.onConnect).
		SetConnectionLostHandler(n.connectionLost)
	if n.cfg.Username != "" {
		opts.SetUsername(n.cfg.Username).SetPassword(n.cfg.Password)
	}
	return opts, nil
}

// Stop publishes NDEATH, disconnects cleanly, and waits for the loop to exit.
func (n *Node) Stop() {
	if n.cancel == nil {
		return
	}
	// Block any birth()/Rebirth() that hasn't started yet (a connect- or
	// command-triggered one can fire concurrently with Stop, from paho's own
	// goroutines) and wait for whichever is already running to finish before
	// we touch bdSeq/born below. mu is not held across Wait — birth/Rebirth
	// take mu themselves to do their own bookkeeping.
	n.mu.Lock()
	n.stopping = true
	n.mu.Unlock()
	n.inflight.Wait()
	// After the wait: a newSession that was in flight may just have set it.
	n.mu.Lock()
	if n.hold.timer != nil {
		n.hold.timer.Stop()
	}
	n.mu.Unlock()

	n.cancel()
	<-n.done
	// Graceful death: NDEATH before DISCONNECT (a clean disconnect does not
	// fire the will), then advance bdSeq for the next session.
	n.mu.Lock()
	born := n.born
	n.mu.Unlock()
	if born && n.cli.IsConnectionOpen() {
		if p, err := n.deathPayload(); err == nil {
			if err := n.publish(n.topic("NDEATH"), 1, false, p); err != nil {
				n.log.Warn("sparkplug: NDEATH not confirmed", "error", err)
			}
		}
	}
	if n.cli != nil {
		n.cli.Disconnect(250)
	}
	n.mu.Lock()
	n.bdSeq = (n.bdSeq + 1) % 256
	n.born = false
	n.mu.Unlock()
	// The tick loop has exited, so nothing buffers past here: sync and
	// close the store-and-forward file. What it holds is the backlog the
	// next process (or the next Start) replays.
	n.closeStoreForward()
}

func (n *Node) closeStoreForward() {
	if n.sf != nil {
		n.sf.close()
	}
}

// onConnect subscribes to the command topics (and the primary host's STATE)
// and births. It fires once per client, from paho's own connection goroutine
// — asynchronously with respect to Start() returning, and for a client made
// by newSession possibly after Stop() has begun. beginInflight/n.inflight is
// what lets Stop() wait for the birth before it mutates bdSeq/born.
//
// It subscribes on the client paho hands it, not n.cli: newSession replaces
// n.cli, and reading the field here would race that. Every client is a
// clean session, so this is where NCMD, DCMD and STATE are re-established
// after a reconnect.
func (n *Node) onConnect(c mqtt.Client) {
	n.mu.Lock()
	if c == n.cli {
		n.hold.up = time.Now()
	}
	n.mu.Unlock()
	c.Subscribe(n.topic("NCMD"), 1, n.handleCommand)
	c.Subscribe(n.deviceTopic("DCMD", "+"), 1, n.handleCommand)
	n.subscribeHost(c)   // no-op when no primary host configured
	n.subscribeDeaths(c) // no-op without WithDeathWatch
	if n.cfg.PrimaryHostID != "" && !n.primaryOnline() {
		n.log.Info("sparkplug: waiting for primary host before birth", "host", n.cfg.PrimaryHostID)
		return // birth deferred until STATE=ONLINE (see host.go)
	}
	if err := n.birth(); err != nil {
		n.log.Error("sparkplug: birth failed", "error", err)
	}
}

// connectionLost is paho's connection-lost handler, run from a paho goroutine
// once paho has noticed the loss — which can be long after the link actually
// died. Besides clearing born it retires n.lost, which abandons any wait on a
// token issued on the connection that just died. Then, for the node's own
// client, it starts the next session (newSession): bdSeq+1 in a new will,
// and the birth that follows carries the same bdSeq. While sessions do not
// last, that client's connect is held off (holdoff.go).
//
// A loss reported by a client that is no longer n.cli belongs to a session
// already ended; born, lost and bdSeq are the current session's, so it is
// ignored.
func (n *Node) connectionLost(c mqtt.Client, e error) {
	n.mu.Lock()
	if c != n.cli {
		n.mu.Unlock()
		n.log.Debug("sparkplug: connection lost on an ended session's client", "error", e)
		return
	}
	n.born = false
	// The primary host's STATE is per connection: what the dead one heard
	// says nothing about the broker the next one reaches (a broker
	// restarted without persistence holds no retained STATE, and the host
	// reconnects on its own schedule). Forget it, so onConnect waits for a
	// STATE on the new connection before it births and drains the
	// store-and-forward backlog (tck-id-message-flow-edge-node-birth-
	// publish-phid-wait); a retained ONLINE still arrives on subscribe and
	// births at once. hostTS stays: the timestamp guard spans connections.
	n.hostOnline = false
	close(n.lost)
	n.lost = make(chan struct{})
	owns := n.ownsClient
	var wait time.Duration
	var short int
	if owns {
		wait, short = n.hold.lost()
	}
	n.mu.Unlock()
	// Said once: while sessions stay short, the losses that follow are
	// only debug lines.
	switch {
	case short < sharedIDAfter:
		n.log.Warn("sparkplug: connection lost", "error", e)
	case short == sharedIDAfter:
		n.log.Warn("sparkplug: the connection keeps dropping soon after it is made; another client is probably using this MQTT client id (a copy of this project running elsewhere?). Reconnecting less often until a connection lasts",
			"clientID", n.cfg.ClientID, "error", e)
	default:
		n.log.Debug("sparkplug: connection lost", "error", e, "retryIn", wait)
	}
	if owns {
		n.newSession(c, false, wait)
	}
}

// newSession ends the session on client old and starts the next one on a
// new client. It is the one place bdSeq moves on while the node runs: on a
// lost connection (connectionLost), and when the node ends its session for
// an offline primary host (endSession, which asks for the explicit NDEATH
// first — sayDeath).
//
// bdSeq increments on every new MQTT CONNECT
// (tck-id-topics-nbirth-bdseq-increment), and paho fixes the will when a
// client is made, so the next session is a new client whose will carries
// bdSeq+1 — persisted to bdseq-file by clientOptions. It connects after wait
// (holdoff.go; 0 at once), with retry, and is not waited on: its onConnect subscribes and births. The birth reads
// the same n.bdSeq the will was built from, because bdSeq and the client
// change together here, under pubMu, which every birth holds from the moment
// it reads bdSeq until its NBIRTH is handed to the client. So the will the
// broker holds and the NBIRTH a host sees always carry the same bdSeq, and a
// will left over from the old connection — the broker may fire it late, on
// takeover — carries the old one, which a host discards as stale.
//
// Meanwhile the node is unborn: with store-and-forward it keeps sampling
// into the buffer (bufferingLocked), and the first tick after the new birth
// replays it as historical.
//
// It registers as in-flight so Stop waits for it rather than racing the
// client swap, and is a no-op once old is no longer n.cli (that session has
// already been ended).
func (n *Node) newSession(old mqtt.Client, sayDeath bool, wait time.Duration) {
	if !n.beginInflight() {
		return // Stop is in progress; it ends the session itself
	}
	defer n.inflight.Done()

	n.pubMu.Lock()
	n.mu.Lock()
	if n.cli != old {
		n.mu.Unlock()
		n.pubMu.Unlock()
		return
	}
	born := n.born
	n.born = false
	if n.rebirthTimer != nil {
		n.rebirthTimer.Stop()
		n.rebirthTimer = nil
	}
	n.mu.Unlock()

	if sayDeath {
		// A clean DISCONNECT makes the broker discard the will, so the
		// NDEATH is published, before the DISCONNECT (see endSession).
		if born && old.IsConnectionOpen() {
			if p, err := n.deathPayload(); err == nil {
				if err := n.publish(n.topic("NDEATH"), 1, false, p); err != nil {
					n.log.Warn("sparkplug: NDEATH not confirmed", "error", err)
				}
			}
		}
		old.Disconnect(250)
	}
	// On a lost connection there is nothing to send and nothing to
	// disconnect: the broker publishes the old will itself, with the old
	// bdSeq, once it notices.

	n.mu.Lock()
	n.bdSeq = n.avoidBdSeq((n.bdSeq + 1) % 256)
	n.mu.Unlock()
	opts, err := n.clientOptions()
	if err != nil {
		n.pubMu.Unlock()
		n.log.Error("sparkplug: new session", "error", err)
		return
	}
	// Retry until the broker accepts: after a lost connection it is likely
	// still down. The first attempt is immediate.
	n.retryConnect(opts)
	cli := mqtt.NewClient(opts)
	n.mu.Lock()
	n.cli = cli
	n.hold.ended()
	bd, level := n.bdSeq, slog.LevelInfo
	if wait > 0 && n.hold.short >= sharedIDAfter {
		level = slog.LevelDebug
	}
	n.mu.Unlock()
	n.pubMu.Unlock()
	n.log.Log(context.Background(), level, "sparkplug: new session", "bdSeq", bd)
	n.connectAfter(cli, wait)
}

// beginInflight registers an in-flight birth/rebirth attempt and reports
// whether it may proceed. It reports false — no registration — once Stop has
// begun (n.stopping), so a rebirth triggered concurrently with Stop (by
// paho's connection or subscription goroutines: onConnect, handleCommand's
// `go n.Rebirth()`, the primary-host STATE handler, or the rebirth-debounce
// timer) no-ops instead of racing Stop's bdSeq/born mutation. A caller that
// gets true owns a matching n.inflight.Done(), typically via defer.
func (n *Node) beginInflight() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.stopping {
		return false
	}
	n.inflight.Add(1)
	return true
}

func (n *Node) run(ctx context.Context) {
	defer close(n.done)
	tick := time.NewTicker(n.cfg.PublishInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			n.scanAndPublish()
		}
	}
}

// publish issues one MQTT publish and waits for it, bounded. It returns nil
// once the flow completed cleanly, the token's error if it completed with
// one, errConnectionLost once paho reports the connection it was issued on
// gone, and errPublishTimeout after tokenTimeout. Every publish in this
// package comes through here.
//
// The connection-lost exit matters more than the bound. paho (1.5.1)
// completes a QoS 0 publish token only when the packet is written to the
// socket; a token handed to a connection that is then torn down is never
// completed at all. A tick that waited on it with Wait() parked the publish
// goroutine for good — the node reconnected, rebirthed from paho's own
// goroutine, and never sent data again. And a plain WaitTimeout is not
// enough either: paho can lose and re-establish the connection well inside
// the bound (the repro script sees it within a second), after which the
// connection is open and healthy while the orphaned token is still pending.
// So the wait also watches the lost signal captured before the token was
// issued.
func (n *Node) publish(topic string, qos byte, retained bool, payload []byte) error {
	// Every session message but an NDEATH is fenced (redundant.go): counted
	// for a switchover's drain from before the gate is read until it has
	// left, and not sent at all once the gate is closed.
	done := func() {}
	if topic != n.topic("NDEATH") {
		done = n.countSend()
		if !n.gateOpen() {
			done()
			return errFenced
		}
	}
	n.mu.Lock()
	lost := n.lost
	n.mu.Unlock()
	tok := n.cli.Publish(topic, qos, retained, payload)
	timer := time.NewTimer(n.tokenTimeout)
	defer timer.Stop()
	select {
	case <-tok.Done():
		done()
		return tok.Error()
	case <-lost:
		// The connection it was handed to is gone, and its client with it
		// (a new session is a new client): it cannot leave later.
		done()
		// The connection went between the capture above and the publish,
		// and the token may have completed on its successor: a completed
		// token is the truth, and a message that did go out must not hand
		// its seq back.
		select {
		case <-tok.Done():
			return tok.Error()
		default:
			return errConnectionLost
		}
	case <-timer.C:
		// It may still leave from paho's queue: counted until its token
		// completes, at most tokenLeak more (as the host's commands are,
		// sparkplug/host).
		go func() {
			select {
			case <-tok.Done():
			case <-lost: // its client is gone: it cannot leave now
			case <-time.After(tokenLeak):
			}
			done()
		}()
		return errPublishTimeout
	}
}

// nextSeq advances and returns the Sparkplug sequence number (0-255).
// Caller holds n.mu.
func (n *Node) nextSeq() uint64 {
	n.seq = (n.seq + 1) % 256
	return n.seq
}

// unsentSeq hands back the sequence number of a message that did not go out,
// so the next message reuses it and the host sees no gap. It is a no-op if a
// birth has restarted the sequence since the number was taken. Caller holds
// n.mu.
func (n *Node) unsentSeq(seq, births uint64) {
	if n.births != births || n.seq != seq {
		return
	}
	n.seq = (seq + 255) % 256
}

// ── bdSeq persistence ─────────────────────────────────────────────────────

// loadBdSeq reads the persisted bdSeq and returns the value to use for this
// session: (saved+1)%256, since the saved value was the previous session's.
func (n *Node) loadBdSeq() uint64 {
	if n.cfg.BdSeqFile == "" {
		return 0
	}
	b, err := os.ReadFile(n.cfg.BdSeqFile)
	if err != nil {
		return 0
	}
	v, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return 0
	}
	return (v + 1) % 256
}

func (n *Node) saveBdSeq(v uint64) {
	if n.cfg.BdSeqFile == "" {
		return
	}
	// Synced before the rename and the directory after (#842): a power
	// cut must leave the old bdSeq or the new one, never an empty file,
	// which would restart the sequence and confuse a host's death matching.
	tmp := n.cfg.BdSeqFile + ".tmp"
	if err := writeSynced(tmp, []byte(strconv.FormatUint(v, 10))); err != nil {
		n.log.Warn("sparkplug: bdSeq save", "error", err)
		return
	}
	if err := os.Rename(tmp, n.cfg.BdSeqFile); err != nil {
		n.log.Warn("sparkplug: bdSeq save", "error", err)
		return
	}
	syncDir(filepath.Dir(n.cfg.BdSeqFile))
}

// deathPayload builds the NDEATH payload for the current bdSeq.
func (n *Node) deathPayload() ([]byte, error) {
	n.mu.Lock()
	bd := n.bdSeq
	n.mu.Unlock()
	return deathPayloadFor(bd)
}

// deathPayloadFor builds an NDEATH / will payload: only bdSeq, no seq.
func deathPayloadFor(bd uint64) ([]byte, error) {
	return Payload{OmitSeq: true, Metrics: []Metric{
		{Name: "bdSeq", Datatype: spb.DataType_Int64, Value: int64(bd)},
	}}.Encode()
}

// nowMs returns the current time in Sparkplug milliseconds.
func nowMs() uint64 { return uint64(time.Now().UnixMilli()) }

// sortedNames returns the metric names of a snapshot in a stable order so
// births are deterministic.
func sortedNames(snap map[string]ir.Value) []string {
	names := make([]string, 0, len(snap))
	for k := range snap {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

// ── status (diagnostics / HMI) ──────────────────────────────────────────────

// Status is a snapshot of the edge node's health for a driver-status card.
type Status struct {
	Group    string `json:"group"`
	EdgeNode string `json:"edgeNode"`
	Broker   string `json:"broker"`

	Connected bool `json:"connected"` // MQTT transport up
	Born      bool `json:"born"`      // NBIRTH published (node online in Sparkplug terms)

	// Primary-host gating (zero values when no PrimaryHostID is configured).
	PrimaryHost     string `json:"primaryHost,omitempty"`
	PrimaryHostSeen bool   `json:"primaryHostSeen"`
	HostOnline      bool   `json:"hostOnline"`

	// Standby: the publish gate is closed (a redundant pair's controller
	// that does not lead): no session, by design.
	Standby   bool   `json:"standby,omitempty"`
	BdSeq     uint64 `json:"bdSeq"`
	Seq       uint64 `json:"seq"`
	Msgs      uint64 `json:"msgs"`      // DATA messages published this session
	BornMs    int64  `json:"bornMs"`    // epoch ms of the last NBIRTH
	LastPubMs int64  `json:"lastPubMs"` // epoch ms of the last DATA publish

	// CommandsRefused counts NCMD/DCMD writes the write gate refused this
	// run: not writable, or addressed to a device the tag is not on.
	CommandsRefused uint64 `json:"commandsRefused"`

	// DeviceDeathDelayMs is Config.DeviceDeathDelay: how long a device's
	// DDEATH is held (0 = at once).
	DeviceDeathDelayMs int64 `json:"deviceDeathDelayMs,omitempty"`

	StoreForward *StoreForwardStatus `json:"storeForward,omitempty"`
	Devices      []DeviceStatus      `json:"devices,omitempty"`
}

// StoreForwardStatus reports the buffer when store-and-forward is enabled.
type StoreForwardStatus struct {
	Buffered int `json:"buffered"`
	Max      int `json:"max"`
}

// DeviceStatus is one Sparkplug device's birth/health state.
type DeviceStatus struct {
	ID     string `json:"id"`
	Online bool   `json:"online"` // DBIRTH published, not yet DDEATH
	// DeathHeld: online, but its connection is unhealthy and its DDEATH is
	// held (Config.DeviceDeathDelay); nothing is sent for it meanwhile.
	DeathHeld bool `json:"deathHeld,omitempty"`
	Tags      int  `json:"tags"`
}

// Status returns the node's current health snapshot.
func (n *Node) Status() Status {
	n.mu.Lock()
	defer n.mu.Unlock()
	// IsConnectionOpen, not IsConnected: a client retrying its connect
	// (newSession) reports IsConnected true.
	connected := n.cli != nil && n.cli.IsConnectionOpen()
	s := Status{
		Group:           n.cfg.GroupID,
		EdgeNode:        n.cfg.EdgeNode,
		Broker:          ShownBrokerURL(n.cfg.BrokerURL),
		Connected:       connected,
		Born:            n.born,
		PrimaryHost:     n.cfg.PrimaryHostID,
		PrimaryHostSeen: n.hostTS > 0,
		HostOnline:      n.cfg.PrimaryHostID == "" || n.hostOnline,
		BdSeq:           n.bdSeq,
		Seq:             n.seq,
		Msgs:            n.msgs,
		BornMs:          n.bornMs,
		LastPubMs:       n.lastPubMs,
		CommandsRefused: n.cmdRefused,
		Standby:         n.gate.Load() != nil && !n.gateOpen(),
	}
	s.DeviceDeathDelayMs = n.cfg.DeviceDeathDelay.Milliseconds()
	if n.sf != nil {
		s.StoreForward = &StoreForwardStatus{Buffered: n.sf.len(), Max: n.sf.max}
	}
	for _, d := range n.devices {
		s.Devices = append(s.Devices, DeviceStatus{
			ID:     d.ID,
			Online: n.devHealth[d.ID],
			Tags:   len(d.Tags),
		})
		if _, held := n.devDownSince[d.ID]; held {
			s.Devices[len(s.Devices)-1].DeathHeld = true
		}
	}
	return s
}

// ownerOf is the device a tag publishes on ("" at node level) and whether
// the tag is on a device at all. Tag names are case-insensitive, as the
// store's are: keying the table by the configured spelling let a command
// for "speedsp" miss plc1's SpeedSP and write it from an NCMD (#506
// review).
func (n *Node) ownerOf(tag string) (string, bool) {
	dev, ok := n.tagOwner[ir.NameKey(tag)]
	return dev, ok
}
