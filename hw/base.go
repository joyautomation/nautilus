package hw

import (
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

	"github.com/joyautomation/nautilus/internal/fence"
	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/lang/ir"
)

// Defaults per source (docs/design/it-drivers.md §4). Intervals are
// SECONDS: a switch's own counters move every few seconds and a BMC
// rate-limits, so the default is nowhere near a control scan rate.
const (
	DefaultInterval = 10 * time.Second
	DefaultRetryMin = time.Second
	DefaultRetryMax = 60 * time.Second
	// DefaultClass is the scan class a member with no class belongs to;
	// the same name modbus uses, so `scan-classes:` reads the same way.
	DefaultClass = "default"
	// failuresToError is how many CONSECUTIVE failed polls on a source that
	// has answered before move it to the error state and onto the backoff
	// ladder. One lost UDP datagram is not an outage; three intervals of
	// silence are. A source that has NEVER answered errors on the first
	// failure, like a dial that failed.
	failuresToError = 3
)

// Companion suffixes: the per-source tags Base synthesises beside the
// bindings — the same __Online contract modbus and sparkplug-host keep, plus
// the poll clock a program can watch to know a rate member is meaningful.
const (
	suffixOnline   = "__Online"
	suffixLastPoll = "__LastPollMs"
)

// OnlineTagName is the source's "<id>__Online" BOOL companion.
func OnlineTagName(sourceID string) string { return sourceID + suffixOnline }

// LastPollTagName is the source's "<id>__LastPollMs" DINT companion: the
// wall-clock epoch ms of its last complete poll, 0 before the first.
func LastPollTagName(sourceID string) string { return sourceID + suffixLastPoll }

// SourceConfig is one polled device, the protocol-neutral half of a
// manifest sources: entry (the protocol keeps its own transport settings
// beside it).
type SourceConfig struct {
	ID   string
	Addr string // for status rows: "192.0.2.2:161", "https://bmc1"
	// Interval is the default class's poll period for THIS source; 0 takes
	// Config.ScanRate. Named classes come from Config.ClassRates.
	Interval time.Duration
	RetryMin time.Duration // backoff floor (default 1s)
	RetryMax time.Duration // backoff ceiling (default 60s)
	// StaleAfter: a source whose last complete poll is older than this
	// reports Stale even in the connected state (default 3× the interval
	// of the fastest scan class the source polls).
	StaleAfter time.Duration
	// Enable names an optional BOOL tag: false parks the source. It is a
	// synthesized OUTPUT (the runtime hands its value to WriteOutputs).
	Enable string
}

// TagDecl is one struct tag a driver delivers: its contract type, the source
// it polls, and the binding vocabulary per member. Members absent from the
// map are never updated and stay at zero-of-field.
type TagDecl struct {
	Name    string
	Type    string
	Source  string
	Members map[string]Binding
}

// WriteDecl is one opt-in command: a SCALAR output tag (Name) whose value,
// on change, is written to (Tag, Member) on the wire — the sparkplug-host
// rule for writable UDT members, so the struct tag itself stays an input
// and its member reads back what the device holds.
type WriteDecl struct {
	Name   string
	Tag    string
	Member string
	// Kind is the command tag's own IEC kind when it differs from the
	// member it targets: a Server power command is an INT (0 none, 1 on,
	// 2 graceful off, 3 force off, 4 restart) whose read-back is the BOOL
	// PowerOn. TypeVoid (the zero value) means the target member's kind.
	Kind ir.TypeKind
	// Action: the manifest says the write is an action (a reset, a power
	// command), not a setting (kind: action|setting). It changes only a
	// Wired command: a scalar command tag behaves the same either way.
	Action bool
	// Wired: the command is a struct-wiring member (#1458 slice 15b), named
	// by its full path ("NODE1.Cmd.Restart"), a clone of the manifest write
	// Origin. The runtime's push rules own its baseline: it hands a member
	// over only once something wrote it, and an event: member only once it
	// moved off its baseline, so the first value Base sees is a command, not
	// a baseline. What Base keeps is the value it dropped at a closed gate or
	// a parked source: the first value after is compared with it, so a press
	// dropped then never fires on the reopen.
	//
	// A Wired action is an event: BOOL member. Its TRUE edge hands Write
	// Press (or TRUE when Press is nil); its FALSE, the release, sends
	// nothing. Two actions of one Origin that rise in one WriteOutputs send
	// nothing at all (Health.Conflicts).
	Wired  bool
	Origin string
	Press  *ir.Value
}

// Clone is what makes a manifest write a struct-wiring member's (#1458
// slice 15b): the project copies the write a member names, under the
// member's full path, and sets Clone on the copy (WriteDecl.Wired). Never
// in a manifest file.
type Clone struct {
	// Origin is the manifest write's own name ("NODE1_PowerCmd").
	Origin string
	// Press is what an action member's TRUE hands the driver's write: the
	// value the scalar command tag would be set to (a Redfish 4 restarts);
	// nil hands TRUE (an SNMP set: map names its integer).
	Press *ir.Value
}

// Decl fills d's wiring fields from c (nil: a scalar command tag).
func (c *Clone) Decl(d WriteDecl, action bool) WriteDecl {
	d.Action = action
	if c != nil {
		d.Wired, d.Origin, d.Press = true, c.Origin, c.Press
	}
	return d
}

// Update is one member value that came back from a poll.
type Update struct {
	Tag    string
	Member string
	Value  ir.Value
}

// Result is what one (source, class) poll produced: the members it read,
// and the tags whose requests failed while the rest of the poll succeeded
// (a 404 on one Redfish resource, noSuchInstance on one row). A Bad tag
// keeps its last value and reads Quality Bad until a later poll clears it.
type Result struct {
	Updates []Update
	Bad     []string
	// Requests is how many wire requests the poll cost (SNMP PDUs, HTTP
	// GETs, one scrape) — summed per source onto the health row so a poll
	// budget is measured, not guessed.
	Requests int
}

// PollFunc fetches one scan class of one source. A non-nil error is a
// TRANSPORT failure (timeout, refused, auth) that counts toward the
// source's failure ladder; per-tag trouble goes in Result.Bad instead.
type PollFunc func(ctx context.Context, source, class string) (Result, error)

// WriteFunc performs one command on the wire. Returning ErrNoWrite says
// the value called for nothing on the wire (a power command returning to
// 0): not a failure, not counted as a write.
type WriteFunc func(ctx context.Context, source string, w WriteDecl, v ir.Value) error

// ErrNoWrite is a WriteFunc's "nothing to send" — see WriteFunc.
var ErrNoWrite = errors.New("hw: nothing to write")

// ClassAssignment maps glob patterns (over "Tag.Member" paths and bare tag
// names) to a scan class; applied in order, the last match wins — exactly
// modbus' WithTagClass.
type ClassAssignment struct {
	Class    string
	Patterns []string
}

// Config builds a Base.
type Config struct {
	Kind        string // "snmp" | "redfish" | "prometheus": logs and status
	Sources     []SourceConfig
	Tags        []TagDecl
	Writes      []WriteDecl
	ScanRate    time.Duration            // the default class's interval (0 = DefaultInterval)
	ClassRates  map[string]time.Duration // named classes
	Assignments []ClassAssignment
	Poll        PollFunc
	Write       WriteFunc // nil when the driver has no writable bindings
	// OnReconnect is called on the source's loop goroutine each time a
	// source starts polling again after the error or parked state: the
	// moment a protocol resets its counters, so no rate is computed across
	// a gap it never observed.
	OnReconnect func(source string)
	Log         *slog.Logger
	Now         func() time.Time // tests; nil = time.Now
}

// Base is the io.Driver machinery shared by the three IT-hardware drivers.
// A protocol package embeds it and forwards the io.Driver methods, or wraps
// it — either way the runtime sees one Driver with the modbus-shaped surface
// (New never dials, Start polls, Stop waits).
type Base struct {
	fence.CutLabel
	kind        string
	log         *slog.Logger
	poll        PollFunc
	write       WriteFunc
	onReconnect func(source string)
	now         func() time.Time
	// afterPoll, when set, is called once per class poll after its result
	// or error has been applied — values merged, counters, Bad marks and
	// the source state all visible to readers. Tests only (nil in
	// production): a test that waits on the wire itself races the apply.
	afterPoll func(source, class string)

	sources  []*Source
	bySource map[string]*Source
	tags     map[string]*tagRun
	writes   map[string]*writeRun
	enables  map[string][]*Source
	inputs   []string
	outputs  []string
	classes  map[string][]string

	polls, errs, writesN atomic.Uint64
	// conflicts counts the scans two Wired actions of one write rose in
	// together, which sent neither (risen).
	conflicts atomic.Uint64
	// inputsOK is InputsReady's sticky answer.
	inputsOK atomic.Bool

	gateMu    sync.Mutex
	writeGate func() bool
	sendGate  nio.SendGate // a pair's gate with its send budget (SetSendGate)

	cancel context.CancelFunc
	wg     sync.WaitGroup
}

type tagRun struct {
	decl    TagDecl
	sd      *ir.StructDef
	src     *Source
	classOf map[string]string // polled member → class
	derived []derivedMember
	initial ir.Value // zero-of-type with const members applied
	// onlineIdx is the slot of an UNBOUND Online member (Server, Switch,
	// PDU, UPS), which Base keeps equal to the source's freshness; -1 when
	// the type has none or the manifest bound it to something on the wire.
	onlineIdx int
}

type derivedMember struct {
	idx   int
	field Field
	expr  *Expr
}

type queuedWrite struct {
	name string
	v    ir.Value
	at   time.Time // when the runtime handed it over: too old, it is dropped
	term uint64    // the lease's term it was computed under (0: no pair)
}

type writeRun struct {
	decl WriteDecl
	src  *Source
	fld  Field
}

type classRun struct {
	name     string
	interval time.Duration
	next     time.Time
	tags     map[string]bool // tags with at least one member in this class
	// failures counts this class's own consecutive failed polls. The
	// source's count resets on ANY class's success, so a class that always
	// fails (a big walk that times out) next to one that answers would
	// otherwise hold its tags' last values at Good forever.
	failures int
}

// Source is one polled device's live state. Health reads it under mu from
// another goroutine, so every field below is guarded.
type Source struct {
	cfg     SourceConfig
	classes []*classRun

	mu        sync.Mutex
	values    map[string]ir.Value // current struct value per tag (initial until delivered)
	delivered map[string]bool
	bad       map[string]map[string]bool // tag → class → its last poll failed for this tag
	state     string                     // parked | connecting | connected | error
	sinceMs   int64
	lastErr   error
	retries   uint64
	rttMs     float64
	lastPoll  time.Time
	answered  bool // some poll succeeded since the last error state
	failures  int  // consecutive failed polls
	enabled   bool
	requests  map[string]int // last poll's request count per class
	lastWrite error          // the last refused command, latched until one succeeds
	// pending is the command queue, in order. Commands are rare and each
	// change matters — a power command of 3 followed by its reset to 0 on
	// the next scan must still send the 3 — so unlike modbus' last-value
	// map every distinct change is delivered, in the order it was made.
	pending []queuedWrite
	written map[string]ir.Value // baseline / last value handed to Write
	// gated is the last value handed over per command tag while the write
	// gate was closed, so a change made then is seen (and warned of) as a
	// dropped command; gateWarnAt is when that warning was last logged.
	gated      map[string]ir.Value
	gateWarnAt time.Time
	// wiredTerm is the lease term the last Wired value was taken under
	// (wiredSeen: one was); a new term clears the Wired commands' memory.
	wiredTerm uint64
	wiredSeen bool
	kick      chan struct{}

	// settled: the source's first poll round is over, answered or failed
	// (InputsReady's per-source fact). Never cleared.
	settled atomic.Bool
}

// gateWarnEvery bounds the dropped-at-a-closed-gate warning to one log
// line per source per interval; the row keeps the latest one.
const gateWarnEvery = time.Minute

// NewBase validates the whole configuration offline and builds the driver
// state; nothing is polled until Start.
func NewBase(c Config) (*Base, error) {
	if c.Poll == nil {
		return nil, errors.New("hw: Config.Poll is required")
	}
	b := &Base{
		kind:        c.Kind,
		log:         c.Log,
		poll:        c.Poll,
		write:       c.Write,
		onReconnect: c.OnReconnect,
		now:         c.Now,
		bySource:    map[string]*Source{},
		tags:        map[string]*tagRun{},
		writes:      map[string]*writeRun{},
		enables:     map[string][]*Source{},
		classes:     map[string][]string{},
	}
	if b.log == nil {
		b.log = slog.Default()
	}
	if b.now == nil {
		b.now = time.Now
	}
	if b.kind == "" {
		b.kind = "hw"
	}
	scanRate := c.ScanRate
	if scanRate <= 0 {
		scanRate = DefaultInterval
	}
	rates := map[string]time.Duration{}
	for k, v := range c.ClassRates {
		if v <= 0 {
			return nil, fmt.Errorf("%s: scan class %q has non-positive interval %v", b.kind, k, v)
		}
		rates[k] = v
	}
	if _, ok := rates[DefaultClass]; !ok {
		rates[DefaultClass] = scanRate
	}
	for _, a := range c.Assignments {
		if _, ok := rates[a.Class]; !ok {
			return nil, fmt.Errorf("%s: tag-classes names undefined scan class %q — add it to scan-classes", b.kind, a.Class)
		}
	}

	// Sources.
	if len(c.Sources) == 0 {
		return nil, fmt.Errorf("%s: at least one source is required", b.kind)
	}
	for _, sc := range c.Sources {
		if sc.ID == "" {
			return nil, fmt.Errorf("%s: a source has no id", b.kind)
		}
		if _, dup := b.bySource[sc.ID]; dup {
			return nil, fmt.Errorf("%s: two sources are both named %q", b.kind, sc.ID)
		}
		if sc.RetryMin <= 0 {
			sc.RetryMin = DefaultRetryMin
		}
		if sc.RetryMax <= 0 {
			sc.RetryMax = DefaultRetryMax
		}
		if sc.RetryMax < sc.RetryMin {
			sc.RetryMax = sc.RetryMin
		}
		if sc.Interval <= 0 {
			sc.Interval = rates[DefaultClass]
		}
		s := &Source{
			cfg:       sc,
			values:    map[string]ir.Value{},
			delivered: map[string]bool{},
			bad:       map[string]map[string]bool{},
			state:     "connecting",
			enabled:   sc.Enable == "",
			written:   map[string]ir.Value{},
			requests:  map[string]int{},
			kick:      make(chan struct{}, 1),
		}
		b.sources = append(b.sources, s)
		b.bySource[sc.ID] = s
		if sc.Enable != "" {
			b.enables[sc.Enable] = append(b.enables[sc.Enable], s)
		}
	}

	// Tags.
	for _, td := range c.Tags {
		if td.Name == "" {
			return nil, fmt.Errorf("%s: a tag has no name", b.kind)
		}
		if _, dup := b.tags[td.Name]; dup {
			return nil, fmt.Errorf("%s: tag %q is declared twice", b.kind, td.Name)
		}
		if strings.Contains(td.Name, ".") {
			return nil, fmt.Errorf("%s: tag %q: a tag name cannot contain '.'", b.kind, td.Name)
		}
		if _, ok := TypeByName(td.Type); !ok {
			return nil, fmt.Errorf("%s: tag %q: unknown type %q (the IT-hardware set is %s)", b.kind, td.Name, td.Type, TypeNames())
		}
		src, ok := b.bySource[td.Source]
		if !ok {
			return nil, fmt.Errorf("%s: tag %q: unknown source %q", b.kind, td.Name, td.Source)
		}
		initial, _ := Zero(td.Type)
		initial.Fld = append([]ir.Value(nil), initial.Fld...)
		t := &tagRun{decl: td, sd: StructDef(td.Type), src: src, classOf: map[string]string{}, initial: initial, onlineIdx: -1}
		if idx, _, ok := FieldOf(td.Type, "Online"); ok {
			if _, bound := td.Members["Online"]; !bound {
				t.onlineIdx = idx
			}
		}
		members := make([]string, 0, len(td.Members))
		for m := range td.Members {
			members = append(members, m)
		}
		sort.Strings(members)
		for _, m := range members {
			bd := td.Members[m]
			idx, f, ok := FieldOf(td.Type, m)
			if !ok {
				return nil, fmt.Errorf("%s: tag %q: type %s has no member %q", b.kind, td.Name, td.Type, m)
			}
			if err := bd.Validate(f); err != nil {
				return nil, fmt.Errorf("%s: tag %q: %w", b.kind, td.Name, err)
			}
			switch {
			case bd.Derived != "":
				e, _ := ParseExpr(bd.Derived)
				for _, v := range e.Vars() {
					if _, _, ok := FieldOf(td.Type, v); !ok {
						return nil, fmt.Errorf("%s: tag %q: member %s: derived: names %q, which is not a member of %s", b.kind, td.Name, m, v, td.Type)
					}
				}
				t.derived = append(t.derived, derivedMember{idx: idx, field: f, expr: e})
			case bd.Const != nil:
				v, err := coerce(bd.Const, f)
				if err != nil {
					return nil, fmt.Errorf("%s: tag %q: member %s: const: %w", b.kind, td.Name, m, err)
				}
				t.initial.Fld[idx] = v
			default:
				class := bd.ScanClass
				if class == "" {
					class = DefaultClass
				}
				p := td.Name + "." + m
				for _, a := range c.Assignments {
					for _, pat := range a.Patterns {
						if globMatch(pat, p) || globMatch(pat, td.Name) {
							class = a.Class
						}
					}
				}
				if _, ok := rates[class]; !ok {
					return nil, fmt.Errorf("%s: tag %q: member %s names undefined scan class %q — add it to scan-classes", b.kind, td.Name, m, class)
				}
				t.classOf[m] = class
				b.classes[class] = append(b.classes[class], p)
				src.class(class, classInterval(src.cfg, class, rates)).tags[td.Name] = true
			}
		}
		// Derived members evaluate in declaration order of the table, so a
		// derived member may read another derived one declared before it.
		sort.Slice(t.derived, func(i, j int) bool { return t.derived[i].idx < t.derived[j].idx })
		b.tags[td.Name] = t
		src.values[td.Name] = t.initial
	}
	for _, s := range b.sources {
		sort.Slice(s.classes, func(i, j int) bool { return s.classes[i].name < s.classes[j].name })
		// Default StaleAfter: three periods of the fastest class this source
		// actually polls — any class's good poll refreshes lastPoll, so that
		// is the cadence __Online sees. The default class's interval would
		// flap a source whose members all sit in a slower class.
		if s.cfg.StaleAfter <= 0 {
			cadence := s.cfg.Interval
			for i, c := range s.classes {
				if i == 0 || c.interval < cadence {
					cadence = c.interval
				}
			}
			s.cfg.StaleAfter = 3 * cadence
		}
	}

	// Writes.
	for _, w := range c.Writes {
		if w.Name == "" {
			return nil, fmt.Errorf("%s: a write binding has no name", b.kind)
		}
		if _, dup := b.writes[w.Name]; dup {
			return nil, fmt.Errorf("%s: write %q is declared twice", b.kind, w.Name)
		}
		if _, clash := b.tags[w.Name]; clash {
			return nil, fmt.Errorf("%s: write %q has the same name as a struct tag — a command is its own scalar output tag", b.kind, w.Name)
		}
		t, ok := b.tags[w.Tag]
		if !ok {
			return nil, fmt.Errorf("%s: write %q targets unknown tag %q", b.kind, w.Name, w.Tag)
		}
		_, f, ok := FieldOf(t.decl.Type, w.Member)
		if !ok {
			return nil, fmt.Errorf("%s: write %q: type %s has no member %q", b.kind, w.Name, t.decl.Type, w.Member)
		}
		if w.Wired && w.Action {
			// An action member is an event: BOOL; what it sends is Press.
			f = Field{Name: w.Member, Kind: ir.TypeBool}
		} else if w.Kind != ir.TypeVoid {
			switch w.Kind {
			case ir.TypeBool, ir.TypeInt, ir.TypeReal, ir.TypeString:
				f = Field{Name: w.Member, Kind: w.Kind}
			default:
				return nil, fmt.Errorf("%s: write %q: kind %s is not a scalar", b.kind, w.Name, w.Kind)
			}
		}
		if b.write == nil {
			return nil, fmt.Errorf("%s: write %q declared but the driver has no write path", b.kind, w.Name)
		}
		b.writes[w.Name] = &writeRun{decl: w, src: t.src, fld: f}
	}

	for name := range b.tags {
		b.inputs = append(b.inputs, name)
	}
	for _, s := range b.sources {
		b.inputs = append(b.inputs, OnlineTagName(s.cfg.ID), LastPollTagName(s.cfg.ID))
	}
	sort.Strings(b.inputs)
	for name := range b.writes {
		b.outputs = append(b.outputs, name)
	}
	for name := range b.enables {
		b.outputs = append(b.outputs, name)
	}
	sort.Strings(b.outputs)
	for _, paths := range b.classes {
		sort.Strings(paths)
	}
	return b, nil
}

func classInterval(sc SourceConfig, class string, rates map[string]time.Duration) time.Duration {
	if class == DefaultClass {
		return sc.Interval
	}
	return rates[class]
}

func globMatch(pattern, name string) bool {
	ok, err := path.Match(pattern, name)
	return err == nil && ok
}

func (s *Source) class(name string, interval time.Duration) *classRun {
	for _, c := range s.classes {
		if c.name == name {
			return c
		}
	}
	c := &classRun{name: name, interval: interval, tags: map[string]bool{}}
	s.classes = append(s.classes, c)
	return c
}

// ── io.Driver surface ──────────────────────────────────────────────────

// InputNames lists every tag the driver delivers: struct tags plus the
// __Online / __LastPollMs companions, sorted (io.Multi routing).
func (b *Base) InputNames() []string { return append([]string(nil), b.inputs...) }

// InputType names the IEC type an input delivers — for a manifest tag with
// no type: that no program declares, so it can still start at the zero of
// the right type before its source first answers (runtime.TagDef
// DriverType): a struct tag's contract type (hw_types.st declares it),
// BOOL for <id>__Online, LINT for <id>__LastPollMs (epoch milliseconds).
// "" for a name the driver does not deliver.
func (b *Base) InputType(name string) string {
	if t, ok := b.tags[name]; ok {
		return t.decl.Type
	}
	for _, s := range b.sources {
		switch name {
		case OnlineTagName(s.cfg.ID):
			return "BOOL"
		case LastPollTagName(s.cfg.ID):
			return "LINT"
		}
	}
	return ""
}

// OutputNames lists the command tags plus the sources' Enable tags.
func (b *Base) OutputNames() []string { return append([]string(nil), b.outputs...) }

// ScanClasses maps each class to the "Tag.Member" paths it polls.
func (b *Base) ScanClasses() map[string][]string {
	out := make(map[string][]string, len(b.classes))
	for k, v := range b.classes {
		out[k] = append([]string(nil), v...)
	}
	return out
}

// StructDefs is the contract set, for a project that checks program TYPEs
// against what the driver delivers.
func (b *Base) StructDefs() map[string]*ir.StructDef { return StructDefs() }

// SetWriteGate installs the leadership / logic-healthy gate: while it
// returns false, queued commands stay queued. Nil means always open.
func (b *Base) SetWriteGate(gate func() bool) {
	b.gateMu.Lock()
	b.writeGate = gate
	b.gateMu.Unlock()
}

// PlainWriteGate makes Base io.PlainGated (#938): `naut run` gives it the
// liveness gate in a project without `redundancy:` (#625), closed while
// the scans hang. Its gate rules already fit a plain gate: closed, nothing
// is queued or sent (a command queued before it closed waits, and goes out
// on reopen only while younger than StaleAfter); a value handed over while
// it is closed is dropped, and the next one after it reopens is a baseline
// (WriteOutputs rule 2), so nothing goes out twice. Base treats every gate
// alike, so this is only the marker.
func (b *Base) PlainWriteGate() {}

var _ nio.PlainGated = (*Base)(nil)

// WriteSources lists the sources that take commands (sorted), for a
// driver's WriteTimeouts.
func (b *Base) WriteSources() []string {
	seen := map[string]bool{}
	var out []string
	for _, w := range b.writes {
		if id := w.src.cfg.ID; !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

// SetSendGate installs a pair's gate with its send budget (design §3.4):
// read immediately before each command, it is the gate this driver obeys,
// and each command gets the budget as its deadline.
func (b *Base) SetSendGate(g nio.SendGate) {
	b.gateMu.Lock()
	b.sendGate = g
	b.gateMu.Unlock()
}

// gate is the gate a command checks: the send gate when installed, else
// the plain gate with no deadline; nil means always open.
func (b *Base) gate() nio.SendGate {
	b.gateMu.Lock()
	defer b.gateMu.Unlock()
	if b.sendGate != nil {
		return b.sendGate
	}
	if g := b.writeGate; g != nil {
		return func() (bool, time.Duration, uint64) { return g(), -1, 0 }
	}
	return nil
}

func (b *Base) gateOpen() bool {
	ok, _ := b.look()
	return ok
}

// lookPair is look with three results, for a lazily filled triple.
func (b *Base) lookPair() (bool, uint64, bool) {
	ok, term := b.look()
	return ok, term, true
}

// look reads the gate once: open, and the lease's term (0 without a pair).
func (b *Base) look() (bool, uint64) {
	g := b.gate()
	if g == nil {
		return true, 0
	}
	ok, _, term := g()
	return ok, term
}

// Start launches one poll loop per source. Idempotent: a second Start is a
// no-op until Stop.
func (b *Base) Start(ctx context.Context) {
	if b.cancel != nil {
		return
	}
	ctx, b.cancel = context.WithCancel(ctx)
	for _, s := range b.sources {
		b.wg.Add(1)
		go func(s *Source) {
			defer b.wg.Done()
			b.run(ctx, s)
		}(s)
	}
}

// InputsReady is the io.InputsReadier of every driver built on Base. A
// source is one polled device (a Redfish BMC, an SNMP agent, a Prometheus
// endpoint): it has settled once its first round of polls, every scan
// class once, is over and merged, or the device failed that round (a
// source that has never answered goes to the error state on the first
// failure). True when every enabled source has settled (a source parked by
// its enable tag is not waited for), or there are none; sticky, so a later
// outage does not take it back. A driver wrapping Base forwards it.
func (b *Base) InputsReady() bool {
	if b.inputsOK.Load() {
		return true
	}
	for _, s := range b.sources {
		if s.settled.Load() || !s.isEnabled() {
			continue
		}
		return false
	}
	b.inputsOK.Store(true)
	return true
}

var _ nio.InputsReadier = (*Base)(nil)

// Stop ends every loop and waits for them.
func (b *Base) Stop() {
	if b.cancel == nil {
		return
	}
	b.cancel()
	b.wg.Wait()
	b.cancel = nil
}

// ReadInputs is the allocating form of ReadInputsInto.
func (b *Base) ReadInputs() (nio.Values, error) {
	out := make(nio.Values, len(b.inputs))
	return out, b.ReadInputsInto(out)
}

// ReadInputsInto refills dst with the latest snapshot: every delivered
// struct tag, and the two companions per source. A tag never delivered is
// absent from the delivery — the runtime holds it at the zero of its type
// (a protocol input, runtime.TagDef.Comms) and Quality says NotConnected —
// and the __Online companion is the guard (the sparkplug-host contract).
func (b *Base) ReadInputsInto(dst nio.Values) error {
	for k := range dst {
		delete(dst, k)
	}
	now := b.now()
	for _, s := range b.sources {
		s.mu.Lock()
		dst[OnlineTagName(s.cfg.ID)] = s.freshLocked(now)
		var lp int64
		if !s.lastPoll.IsZero() {
			lp = s.lastPoll.UnixMilli()
		}
		dst[LastPollTagName(s.cfg.ID)] = lp
		fresh := dst[OnlineTagName(s.cfg.ID)].(bool)
		for name, v := range s.values {
			if !s.delivered[name] {
				continue
			}
			// An unbound Online member mirrors the source's freshness. It
			// is reconciled here, lazily, and copy-on-write only when it
			// flips — so the value handed to the store is unchanged (no
			// generation bump) for as long as nothing changed.
			if t := b.tags[name]; t.onlineIdx >= 0 && v.Fld[t.onlineIdx].B != fresh {
				v.Fld = append([]ir.Value(nil), v.Fld...)
				v.Fld[t.onlineIdx] = ir.BoolVal(fresh)
				s.values[name] = v
			}
			dst[name] = v
		}
		s.mu.Unlock()
	}
	return nil
}

// badLocked: a tag is Bad while ANY scan class's last poll failed for it —
// a port whose counters came back but whose status row 404'd is not to be
// trusted as a whole. Caller holds s.mu.
func (s *Source) badLocked(name string) bool {
	for _, b := range s.bad[name] {
		if b {
			return true
		}
	}
	return false
}

// freshLocked is the __Online verdict: connected AND heard from within
// StaleAfter — a hung agent that takes the socket and never answers is
// not online. Caller holds s.mu.
func (s *Source) freshLocked(now time.Time) bool {
	return s.state == "connected" && !s.lastPoll.IsZero() && now.Sub(s.lastPoll) <= s.cfg.StaleAfter
}

// Quality reports, per tag, the non-Good verdicts (io.QualityReporter):
// NotConnected before the first delivery, Stale when the source is not
// fresh, Bad when the tag's own requests failed on a fresh source.
// Companions and command tags are the driver's own truth: always Good.
func (b *Base) Quality() map[string]nio.Quality {
	var out map[string]nio.Quality
	mark := func(name string, q nio.Quality) {
		if out == nil {
			out = map[string]nio.Quality{}
		}
		out[name] = q
	}
	now := b.now()
	for _, s := range b.sources {
		s.mu.Lock()
		fresh := s.freshLocked(now)
		for name := range s.values {
			switch {
			case !s.delivered[name]:
				// Never delivered — but a fresh source that is actively
				// refusing this tag's requests (a noSuchInstance row, a
				// 404 resource, a metric the exporter never carried) is
				// Bad, not "not started": the connection is fine, this
				// binding is not.
				if fresh && s.badLocked(name) {
					mark(name, nio.Bad)
				} else {
					mark(name, nio.NotConnected)
				}
			case !fresh:
				mark(name, nio.Stale)
			case s.badLocked(name):
				mark(name, nio.Bad)
			}
		}
		s.mu.Unlock()
	}
	return out
}

// WriteOutputs takes the runtime's changed outputs: Enable tags park or
// wake their sources; command tags are queued per source and flushed by
// its loop. The rules are modbus's (modbus/driver.go WriteOutputs):
//
//  1. Enable tags act at once, gate or no gate.
//  2. GATE. While the write gate is closed (a standby, logic faulted) no
//     command is queued or recorded. A standby that becomes leader must
//     not replay what the old leader already sent (a ForceOff sent twice
//     is a server powered off twice): the first value it sees after the
//     gate opens is a baseline, like the first after Start.
//  3. BASELINE. The FIRST value seen per command tag is never written —
//     `init: false` on an outlet command must not switch it off at boot.
//  4. CHANGE. Only a change from the last handed-over value goes out,
//     queued per source in order (a command is often a pulse — ForceOff,
//     then back to idle — so every value counts, unlike a modbus level)
//     and flushed by the source's loop after a good poll.
//  5. EXPIRY. A command is an instruction for now, not for whenever the
//     device comes back: one still unsent after the source's StaleAfter (a
//     down or slow device) is dropped at flush, with a warning and the
//     reason on the device row. A parked source (Enable false) queues and
//     records nothing, like a closed gate.
//
// A Wired command (a struct-wiring member, WriteDecl.Wired) has no rule 3:
// the runtime's push rules are its baseline. Rules 2 and 5 hold, keeping
// the value dropped as the one the next is compared with. Its actions rise
// here and are queued after every value of the call is seen, so two of
// one write rising together are seen together (risen).
func (b *Base) WriteOutputs(vals nio.Values) error {
	var errs []error
	var rises []rise
	defer func() { b.risen(rises) }()
	var wOpen, looked bool
	var wTerm uint64
	for name, raw := range vals {
		if srcs, ok := b.enables[name]; ok {
			on, isBool := raw.(bool)
			if !isBool {
				if iv, isIR := raw.(ir.Value); isIR && iv.Kind == ir.TypeBool {
					on, isBool = iv.B, true
				}
			}
			if !isBool {
				errs = append(errs, fmt.Errorf("%s: enable tag %s: want BOOL, got %T", b.kind, name, raw))
				continue
			}
			for _, s := range srcs {
				s.mu.Lock()
				changed := s.enabled != on
				s.enabled = on
				s.mu.Unlock()
				if changed {
					s.wake()
				}
			}
			continue
		}
		w, ok := b.writes[name]
		if !ok {
			continue // not ours (a Multi sibling's, or a tag we deliver)
		}
		v, err := coerce(raw, w.fld)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: write %s: %w", b.kind, name, err))
			continue
		}
		s := w.src
		var open bool
		var term uint64
		if w.decl.Wired && !mut("wired_gate_per_key") {
			// One look per call for Wired commands, so two actions of one
			// write rising together meet one gate: both go to risen, or
			// both are dropped.
			if !looked {
				wOpen, wTerm, looked = b.lookPair()
			}
			open, term = wOpen, wTerm
		} else {
			open, term = b.look()
		}
		enabled := s.isEnabled()
		if !open || !enabled {
			// Rules 2 and 5: neither queued nor recorded; forget the last
			// value too, so the first one after is a baseline.
			s.mu.Lock()
			last, known := s.written[name]
			if g, ok := s.gated[name]; ok {
				last, known = g, true
			}
			delete(s.written, name)
			warn := false
			if !open && enabled || w.decl.Wired {
				// A change the program made while the gate was closed is a
				// command dropped: say so, on the row and in the log (#938).
				// A Wired command's dropped value, parked source too, is what
				// the next one is compared with (wired).
				if s.gated == nil {
					s.gated = map[string]ir.Value{}
				}
				s.gated[name] = v
				if !open && enabled && known && !sameScalar(last, v) {
					s.lastWrite = fmt.Errorf("write %s: dropped: the write gate was closed (scans were hung, or this controller does not lead); the next change after it reopens is sent", name)
					if now := b.now(); s.gateWarnAt.IsZero() || now.Sub(s.gateWarnAt) >= gateWarnEvery {
						s.gateWarnAt, warn = now, true
					}
				}
			}
			s.mu.Unlock()
			if warn {
				b.log.Warn(b.kind+": command dropped: the write gate was closed (scans were hung, or this controller does not lead); the next change after it reopens is sent",
					"source", s.cfg.ID, "tag", name, "value", v)
			}
			continue
		}
		if w.decl.Wired {
			if r, ok := b.wired(s, name, w, v, term); ok {
				rises = append(rises, r)
			}
			continue
		}
		s.mu.Lock()
		delete(s.gated, name)
		prev, seen := s.written[name]
		if !seen {
			s.written[name] = v // baseline
			s.mu.Unlock()
			continue
		}
		if sameScalar(prev, v) {
			s.mu.Unlock()
			continue
		}
		s.written[name] = v
		s.pending = append(s.pending, queuedWrite{name, v, b.now(), term})
		s.mu.Unlock()
		s.wake()
	}
	return errors.Join(errs...)
}

// rise is a Wired action's TRUE edge, queued by risen.
type rise struct {
	s    *Source
	name string
	w    *writeRun
	term uint64
}

// wired takes one value of a Wired command at an open gate: compared with
// the last value handed over, or with the one dropped at a closed gate or a
// parked source; never a baseline of its own. A setting's change is queued;
// an action's TRUE edge is returned for risen, its FALSE sends nothing.
func (b *Base) wired(s *Source, name string, w *writeRun, v ir.Value, term uint64) (rise, bool) {
	s.mu.Lock()
	if s.wiredSeen && term != s.wiredTerm && !mut("wired_term_kept") {
		// A new lease term: this replica leads again, and the runtime has
		// taken new baselines for its members (a new leadership). What Base
		// remembers from the old term (a press it sent, released while
		// standing by) would swallow the first press of the new one.
		for n, wr := range b.writes {
			if wr.src == s && wr.decl.Wired {
				delete(s.written, n)
				delete(s.gated, n)
			}
		}
	}
	s.wiredTerm, s.wiredSeen = term, true
	prev, seen := s.written[name]
	if g, ok := s.gated[name]; ok && !seen && !mut("wired_gate_forgotten") {
		prev, seen = g, true
	}
	delete(s.gated, name)
	if seen && sameScalar(prev, v) {
		if !mut("wired_gate_unrecorded") {
			// Handed over now: the runtime re-hands the whole push, this
			// value in it, whenever any output moves.
			s.written[name] = v
		}
		s.mu.Unlock()
		return rise{}, false
	}
	s.written[name] = v
	if w.decl.Action {
		s.mu.Unlock()
		if !v.B && !mut("action_release_sent") {
			return rise{}, false // the release: nothing on the wire
		}
		return rise{s, name, w, term}, true
	}
	s.pending = append(s.pending, queuedWrite{name, v, b.now(), term})
	s.mu.Unlock()
	s.wake()
	return rise{}, false
}

// risen queues the actions that rose in one WriteOutputs, unless two or
// more of one manifest write (Origin) rose together: then none is sent,
// whatever the order the call's map gave them, the conflict is counted, and
// one log line and the row name them all.
func (b *Base) risen(rises []rise) {
	groups := map[string][]rise{}
	var order []string
	for _, r := range rises {
		k := r.s.cfg.ID + "\x00" + r.w.decl.Origin
		if _, ok := groups[k]; !ok {
			order = append(order, k)
		}
		groups[k] = append(groups[k], r)
	}
	for _, k := range order {
		g := groups[k]
		s := g[0].s
		if len(g) > 1 && !mut("conflict_sent") {
			names := make([]string, len(g))
			for i, r := range g {
				names[i] = r.name
			}
			sort.Strings(names)
			b.conflicts.Add(1)
			err := fmt.Errorf("write %s: %s rose in the same scan: nothing sent (one write takes one action at a time; press one, then the other)", g[0].w.decl.Origin, strings.Join(names, " and "))
			s.mu.Lock()
			s.lastWrite = err
			s.mu.Unlock()
			b.log.Warn(b.kind+": conflicting actions in one scan, none sent", "source", s.cfg.ID, "write", g[0].w.decl.Origin, "members", names)
			continue
		}
		now := b.now()
		s.mu.Lock()
		for _, r := range g {
			v := ir.Value{Kind: ir.TypeBool, B: true}
			if r.w.decl.Press != nil {
				v = *r.w.decl.Press
			}
			s.pending = append(s.pending, queuedWrite{r.name, v, now, r.term})
		}
		s.mu.Unlock()
		s.wake()
	}
}

func sameScalar(a, b ir.Value) bool {
	if a.Kind != b.Kind {
		return false
	}
	switch a.Kind {
	case ir.TypeBool:
		return a.B == b.B
	case ir.TypeReal:
		return a.F == b.F
	case ir.TypeInt:
		return a.I == b.I
	case ir.TypeString:
		return a.S == b.S
	}
	return false
}

// applied reports a class poll whose effect is now visible (afterPoll).
func (b *Base) applied(source, class string) {
	if b.afterPoll != nil {
		b.afterPoll(source, class)
	}
}

func (s *Source) wake() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

// ── the loop ───────────────────────────────────────────────────────────

func (b *Base) run(ctx context.Context, s *Source) {
	backoff := s.cfg.RetryMin
	prime := true
	broke := false // the next prime follows an error or a park
	for ctx.Err() == nil {
		if !s.isEnabled() {
			s.setState("parked", nil, b.now())
			prime, broke = true, true
			select {
			case <-ctx.Done():
				return
			case <-s.kick:
			}
			continue
		}
		now := b.now()
		if prime {
			for _, c := range s.classes {
				c.next = now
			}
			prime = false
			if broke && b.onReconnect != nil {
				b.onReconnect(s.cfg.ID)
			}
			broke = false
		}
		failed := ""
		for _, c := range s.classes {
			if c.next.After(now) {
				continue
			}
			t0 := time.Now()
			res, err := b.poll(ctx, s.cfg.ID, c.name)
			rtt := time.Since(t0)
			if ctx.Err() != nil {
				return
			}
			b.polls.Add(1)
			if err != nil {
				b.errs.Add(1)
				c.failures++
				s.mu.Lock()
				s.retries++
				s.failures++
				s.lastErr = err
				answered := s.answered
				failures := s.failures
				if c.failures >= failuresToError {
					// The device answers other classes, never this one: its
					// tags are Bad, not their last values at Good — those with
					// no member in a class that still answers (a port whose
					// Name is in a slow class keeps its live OperUp Good).
					// The next good poll of the class clears it (mergeLocked).
					for name := range c.tags {
						live := false
						for _, o := range s.classes {
							if o != c && o.tags[name] && o.failures < failuresToError {
								live = true
							}
						}
						if live {
							continue
						}
						if s.bad[name] == nil {
							s.bad[name] = map[string]bool{}
						}
						s.bad[name][c.name] = true
					}
				}
				s.mu.Unlock()
				c.next = b.now().Add(c.interval)
				if !answered || failures >= failuresToError {
					failed = c.name // applied once the source state is "error", below
					break
				}
				b.log.Warn(b.kind+": poll failed", "source", s.cfg.ID, "class", c.name, "error", err, "failures", c.failures)
				b.applied(s.cfg.ID, c.name)
				continue
			}
			done := b.now()
			c.failures = 0
			s.mu.Lock()
			s.failures = 0
			s.answered = true
			s.lastPoll = done
			s.lastErr = nil
			s.requests[c.name] = res.Requests
			if s.rttMs == 0 {
				s.rttMs = float64(rtt.Milliseconds())
			} else {
				s.rttMs = 0.8*s.rttMs + 0.2*float64(rtt.Milliseconds())
			}
			b.mergeLocked(s, c, res)
			s.mu.Unlock()
			if s.setState("connected", nil, done) {
				b.log.Info(b.kind+": connected", "source", s.cfg.ID, "addr", s.cfg.Addr)
			}
			backoff = s.cfg.RetryMin
			c.next = done.Add(c.interval)
			b.applied(s.cfg.ID, c.name)
		}
		if failed != "" {
			s.mu.Lock()
			err := s.lastErr
			s.answered = false
			s.mu.Unlock()
			s.setState("error", err, b.now())
			s.settled.Store(true) // down at its first round counts (InputsReady)
			b.log.Warn(b.kind+": source down", "source", s.cfg.ID, "addr", s.cfg.Addr, "error", err, "retryIn", backoff)
			b.applied(s.cfg.ID, failed)
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			case <-s.kick:
			}
			if backoff *= 2; backoff > s.cfg.RetryMax {
				backoff = s.cfg.RetryMax
			}
			prime, broke = true, true
			continue
		}
		s.settled.Store(true) // every class has had its first poll, merged (InputsReady)
		b.flushWrites(ctx, s)

		wake := time.Hour
		now = b.now()
		for _, c := range s.classes {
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
		case <-s.kick:
			timer.Stop()
		case <-timer.C:
		}
	}
}

// mergeLocked folds one poll's updates into the source's snapshot. Struct
// values are copy-on-write: the store holds the value we delivered last
// time, so mutating its Fld in place would change the store under it with
// no generation bump. A tag that was polled and is not in Bad is delivered;
// then its derived members are recomputed. Caller holds s.mu.
func (b *Base) mergeLocked(s *Source, c *classRun, res Result) {
	fresh := map[string]bool{}
	cow := func(name string) (ir.Value, bool) {
		v, ok := s.values[name]
		if !ok {
			return v, false
		}
		if !fresh[name] {
			v.Fld = append([]ir.Value(nil), v.Fld...)
			fresh[name] = true
			s.values[name] = v
		}
		return v, true
	}
	for _, u := range res.Updates {
		t, ok := b.tags[u.Tag]
		if !ok || t.src != s {
			b.log.Warn(b.kind+": poll delivered an unknown tag", "source", s.cfg.ID, "tag", u.Tag)
			continue
		}
		idx, ok := t.sd.FieldIndex[u.Member]
		if !ok {
			b.log.Warn(b.kind+": poll delivered an unknown member", "source", s.cfg.ID, "tag", u.Tag, "member", u.Member)
			continue
		}
		v, _ := cow(u.Tag)
		v.Fld[idx] = u.Value
		s.values[u.Tag] = v
	}
	bad := map[string]bool{}
	for _, name := range res.Bad {
		bad[name] = true
	}
	for name := range c.tags {
		if s.bad[name] == nil {
			s.bad[name] = map[string]bool{}
		}
		if bad[name] {
			s.bad[name][c.name] = true
			continue
		}
		s.bad[name][c.name] = false
		s.delivered[name] = true
	}
	for name := range fresh {
		t := b.tags[name]
		if len(t.derived) == 0 {
			continue
		}
		v := s.values[name]
		lookup := func(m string) (ir.Value, bool) {
			i, ok := t.sd.FieldIndex[m]
			if !ok {
				return ir.Value{}, false
			}
			return v.Fld[i], true
		}
		for _, d := range t.derived {
			r, err := d.expr.Eval(lookup)
			if err != nil {
				b.log.Warn(b.kind+": derived member", "tag", name, "member", d.field.Name, "error", err)
				continue
			}
			cv, err := coerce(r, d.field)
			if err != nil {
				b.log.Warn(b.kind+": derived member", "tag", name, "member", d.field.Name, "error", err)
				continue
			}
			v.Fld[d.idx] = cv
		}
		s.values[name] = v
	}
}

// flushWrites sends every queued command for a connected source, while
// the write gate is open. A refused command is dropped with its error on
// the row: retrying a Set the device rejected would only repeat the
// refusal, and a transport failure shows up on the next poll anyway.
//
// The gate is read again immediately before EACH command, which runs with
// the gate's send budget as its deadline (design §3.4): a batch never goes
// out on one look. When the gate closes partway through, the command it
// stopped and every one after it are dropped, logged once: never put
// back. A flush that finds the gate closed at its start leaves the queue
// for the reopen, and then a command is sent only under the lease's term
// it was computed in: one queued before this replica lost the lease and
// won it again is dropped (logged once), whatever StaleAfter says (#1040
// review); a same-term reopen (scans stalled and resumed) keeps it. A
// command unanswered at its deadline is "outcome unknown", never sent
// again.
func (b *Base) flushWrites(ctx context.Context, s *Source) {
	open, batchTerm := b.look()
	if b.write == nil || !open {
		return
	}
	s.mu.Lock()
	if len(s.pending) == 0 {
		s.mu.Unlock()
		return
	}
	batch := s.pending
	s.pending = nil
	s.mu.Unlock()
	now := b.now()
	var oldTerm []string
	defer func() { b.dropOldTerm(s, oldTerm) }()
	for i, q := range batch {
		name := q.name
		if age := now.Sub(q.at); age > s.cfg.StaleAfter {
			// Rule 5: too old to be what anyone means now.
			b.errs.Add(1)
			s.mu.Lock()
			s.lastErr = fmt.Errorf("write %s: dropped, %s old (the source was down or slow; a command is not held past %s)", name, age.Round(time.Second), s.cfg.StaleAfter)
			s.lastWrite = s.lastErr
			s.mu.Unlock()
			b.log.Warn(b.kind+": stale command dropped", "source", s.cfg.ID, "tag", name, "age", age)
			continue
		}
		w := b.writes[name]
		deadline, term, ok, done := time.Time{}, batchTerm, true, func() {}
		if !mut("gate_per_batch") {
			deadline, term, ok, done = fence.Begin(b.gate(), time.Now())
		}
		if !ok || !fence.Started(deadline, time.Now()) {
			done()
			b.dropRest(s, batch[i:])
			return
		}
		if q.term != term && !mut("old_term_sent") {
			done()
			oldTerm = append(oldTerm, name)
			continue
		}
		wctx, cancel := fence.Context(ctx, deadline)
		fence.BeforeSend()
		err := b.write(wctx, s.cfg.ID, w.decl, q.v)
		cancel()
		done() // answered, failed, or reset: ended for a drain
		if errors.Is(err, ErrNoWrite) {
			continue
		}
		if err != nil && !deadline.IsZero() && !time.Now().Before(deadline) {
			// Unanswered at its send deadline (design §3.4): the device may
			// have run it (a slow BMC's reset), so it is neither failed nor
			// sent again; the row says the outcome is unknown.
			s.mu.Lock()
			s.lastWrite = fmt.Errorf("write %s: outcome unknown: no answer by its send deadline, so the connection was reset; the device may have carried it out, and it is not sent again (%w)", name, err)
			s.mu.Unlock()
			fence.Cut(b.CutName(s.cfg.ID))
			b.log.Warn(b.kind+": command outcome unknown (no answer by its send deadline; not sent again)", "source", s.cfg.ID, "tag", name, "error", err)
			continue
		}
		if err != nil {
			b.errs.Add(1)
			s.mu.Lock()
			s.lastErr = fmt.Errorf("write %s: %w", name, err)
			s.lastWrite = s.lastErr
			s.mu.Unlock()
			b.log.Warn(b.kind+": write failed", "source", s.cfg.ID, "tag", name, "error", err)
			continue
		}
		s.mu.Lock()
		s.lastWrite = nil
		s.mu.Unlock()
		b.writesN.Add(1)
	}
}

// dropRest drops the commands a closed gate stopped, the first of rest and
// every one after it, with one log line and the reason on the row.
func (b *Base) dropRest(s *Source, rest []queuedWrite) {
	names := make([]string, len(rest))
	for i, q := range rest {
		names[i] = q.name
	}
	s.mu.Lock()
	s.lastWrite = fmt.Errorf("write gate closed: %d queued command(s) dropped (%s); not sent: this controller no longer leads, or its scans are not live", len(names), strings.Join(names, ", "))
	s.mu.Unlock()
	b.log.Warn(b.kind+": write gate closed; queued commands dropped", "source", s.cfg.ID, "count", len(names), "tags", names)
}

// dropOldTerm drops the commands a flush found computed under an earlier
// term of the lease, with one log line and the reason on the row.
func (b *Base) dropOldTerm(s *Source, names []string) {
	if len(names) == 0 {
		return
	}
	s.mu.Lock()
	s.lastWrite = fmt.Errorf("%d queued command(s) dropped (%s): computed under an earlier leadership of this controller, which lost the lease and won it again since", len(names), strings.Join(names, ", "))
	s.mu.Unlock()
	b.log.Warn(b.kind+": commands from an earlier leadership dropped", "source", s.cfg.ID, "count", len(names), "tags", names)
}

func (s *Source) isEnabled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.enabled
}

// setState records a transition; returns true when the state changed.
func (s *Source) setState(state string, err error, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		s.lastErr = err
	}
	if s.state == state {
		return false
	}
	s.state = state
	s.sinceMs = now.UnixMilli()
	return true
}

// ── health ─────────────────────────────────────────────────────────────

// Health reports one row per source plus driver-wide free-running totals,
// for internal/project/drivers.go's /api/drivers adapter.
type Health struct {
	Kind    string         `json:"kind"`
	Sources []SourceHealth `json:"sources"`
	Polls   uint64         `json:"polls"`
	Writes  uint64         `json:"writes"`
	Errors  uint64         `json:"errors"`
	// Conflicts counts the scans in which two wired action members of one
	// manifest write rose together: neither was sent.
	Conflicts uint64 `json:"conflicts,omitempty"`
}

// SourceHealth is one source's row.
type SourceHealth struct {
	ID    string `json:"id"`
	Addr  string `json:"addr"`
	State string `json:"state"` // connected | connecting | error | parked
	// Fresh is the __Online verdict: connected and heard from within
	// StaleAfter. A connected-but-silent source is the case it separates.
	Fresh      bool    `json:"fresh"`
	SinceMs    int64   `json:"sinceMs"`
	LastError  string  `json:"lastError,omitempty"`
	Retries    uint64  `json:"retries"`
	RTTMs      float64 `json:"rttMs"`
	LastPollMs int64   `json:"lastPollMs"`
	Requests   int     `json:"requests"` // wire requests in the last poll, all classes
	// LastWriteError is the last refused command, latched until a later
	// command succeeds — LastError is cleared by the next good poll, which
	// on a 10 s interval would make a refusal vanish before anyone read it.
	LastWriteError string `json:"lastWriteError,omitempty"`
	Tags           int    `json:"tags"`
	BadTags        int    `json:"badTags"`
	QueuedWrites   int    `json:"queuedWrites"`
}

// Connections lists each source and the tags it delivers — its bound tags
// and its __Online and __LastPollMs companions (io.ConnectionReporter).
func (b *Base) Connections() []nio.Connection {
	bySrc := map[*Source][]string{}
	for name, t := range b.tags {
		bySrc[t.src] = append(bySrc[t.src], name)
	}
	out := make([]nio.Connection, 0, len(b.sources))
	for _, s := range b.sources {
		inputs := append(bySrc[s], OnlineTagName(s.cfg.ID), LastPollTagName(s.cfg.ID))
		sort.Strings(inputs)
		out = append(out, nio.Connection{ID: s.cfg.ID, Inputs: inputs})
	}
	return out
}

// ConnectionUp is the source's __Online verdict: connected and heard from
// within StaleAfter.
func (b *Base) ConnectionUp(id string) bool {
	s, ok := b.bySource[id]
	if !ok {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.freshLocked(b.now())
}

// Health returns the current per-source states and counters.
func (b *Base) Health() Health {
	h := Health{Kind: b.kind, Polls: b.polls.Load(), Writes: b.writesN.Load(), Errors: b.errs.Load(), Conflicts: b.conflicts.Load()}
	now := b.now()
	for _, s := range b.sources {
		s.mu.Lock()
		row := SourceHealth{
			ID:           s.cfg.ID,
			Addr:         s.cfg.Addr,
			State:        s.state,
			Fresh:        s.freshLocked(now),
			SinceMs:      s.sinceMs,
			Retries:      s.retries,
			RTTMs:        s.rttMs,
			Tags:         len(s.values),
			QueuedWrites: len(s.pending),
		}
		if !s.lastPoll.IsZero() {
			row.LastPollMs = s.lastPoll.UnixMilli()
		}
		if s.lastErr != nil {
			row.LastError = s.lastErr.Error()
		}
		if s.lastWrite != nil {
			row.LastWriteError = s.lastWrite.Error()
		}
		for _, n := range s.requests {
			row.Requests += n
		}
		for name := range s.bad {
			if s.badLocked(name) {
				row.BadTags++
			}
		}
		s.mu.Unlock()
		h.Sources = append(h.Sources, row)
	}
	return h
}
