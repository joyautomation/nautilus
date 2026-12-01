package live

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/siemens/webapi"
)

// Point is one nautilus tag bound to a CPU symbol.
type Point struct {
	Name   string // nautilus name: "Level", "Main.count"
	Symbol string // Web API symbol: "\"Tags\".Level"
	Type   string // IEC type: BOOL, INT, REAL, … (IECType)
	Area   string // "DB", or a tag-table area; prices the read (Estimate)
}

// Poller reads the bound symbols into the values the runtime reads. It
// implements io.Driver, io.QualityReporter and io.InputsReadier; it
// writes nothing (WriteOutputs is a no-op), so a caller that writes does
// so through the client, after ConvertWrite.
//
// Values are held: a tag whose read fails keeps its last value, and its
// quality says why it is no longer current. A failed poll (the CPU
// unreachable, the login refused) is retried with an exponential backoff,
// so a CPU that restarted or changed its users is not asked for a login
// on every poll.
//
// ReadInputs never fails (#1502): before the first read it delivers
// nothing, and Quality reports every tag NotConnected, so a CPU that is
// down at start costs its own tags and nothing else.
type Poller struct {
	c    *webapi.Client
	pts  []Point
	poll time.Duration
	// BackoffMin and BackoffMax bound the wait after a failed poll.
	// Defaults: one poll period (at least 1 s), and 30 s.
	BackoffMin, BackoffMax time.Duration
	now                    func() time.Time
	// report, when set, is the points Quality reports (ReportOnly).
	report map[string]bool
	// onGone, when set, is called when a read says a bound symbol no
	// longer exists, or reads a value its bound type cannot hold (OnGone).
	onGone func()

	mu        sync.Mutex
	values    nio.Values      // last good value per tag
	failing   map[string]bool // tags whose last read failed
	connected bool            // the last poll reached the CPU
	lastErr   string
	since     time.Time
	backoff   time.Duration
	nextTry   time.Time

	// settled: the first poll is over, merged or failed (InputsReady).
	// Sticky, never cleared.
	settled atomic.Bool
}

// NewPoller builds a poller over the points; Run starts it.
func NewPoller(c *webapi.Client, pts []Point, poll time.Duration) *Poller {
	min := poll
	if min < time.Second {
		min = time.Second
	}
	return &Poller{c: c, pts: pts, poll: poll, BackoffMin: min, BackoffMax: 30 * time.Second,
		now: time.Now, values: nio.Values{}, failing: map[string]bool{}, since: time.Now()}
}

// ReportOnly limits Quality to the named points (the rest are values the
// caller serves without a quality, such as a frame's program locals).
// Call before Run.
func (p *Poller) ReportOnly(names []string) {
	p.report = make(map[string]bool, len(names))
	for _, n := range names {
		p.report[n] = true
	}
}

// OnGone sets the call made when a read says a bound symbol no longer
// exists, or reads a value its bound type cannot hold (a download changed
// the program). Call before Run.
func (p *Poller) OnGone(f func()) { p.onGone = f }

// Run polls until ctx ends.
func (p *Poller) Run(ctx context.Context) {
	t := time.NewTicker(p.poll)
	defer t.Stop()
	for {
		if p.due() {
			p.PollOnce(ctx)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// due reports whether the backoff after a failed poll has run out.
func (p *Poller) due() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return !p.now().Before(p.nextTry)
}

// PollOnce reads every bound symbol once.
func (p *Poller) PollOnce(ctx context.Context) {
	syms := make([]string, len(p.pts))
	for i, b := range p.pts {
		syms[i] = b.Symbol
	}
	rs, err := p.c.ReadMany(ctx, syms)
	defer p.settled.Store(true) // after the merge below, once the lock is released (InputsReady)
	p.mu.Lock()
	defer p.mu.Unlock()
	if err != nil {
		if p.connected || p.lastErr == "" {
			p.since = p.now()
		}
		p.connected = false
		p.lastErr = err.Error()
		if p.backoff == 0 {
			p.backoff = p.BackoffMin
		} else {
			p.backoff *= 2
		}
		if p.backoff > p.BackoffMax {
			p.backoff = p.BackoffMax
		}
		p.nextTry = p.now().Add(p.backoff)
		return
	}
	if !p.connected {
		p.since = p.now()
	}
	p.connected, p.lastErr = true, ""
	p.backoff, p.nextTry = 0, time.Time{}
	for i, r := range rs {
		name := p.pts[i].Name
		v, gone, err := readResult(p.pts[i], r)
		if err != nil {
			p.failing[name] = true // the last value is held; Quality says it is Bad
			p.lastErr = err.Error()
			if gone && p.onGone != nil {
				p.onGone()
			}
			continue
		}
		delete(p.failing, name)
		p.values[name] = v
	}
}

// readResult is one read's value for pt, decoded, or why there is none.
// gone says the symbol no longer exists or reads a value its bound type
// cannot hold (a download changed the program, most likely). The poller
// and the field driver both merge a read through it.
func readResult(pt Point, r webapi.Result) (v any, gone bool, err error) {
	if r.Err != nil {
		return nil, webapi.Code(r.Err) == webapi.CodeAddressDoesNotExist, fmt.Errorf("read %s: %v", pt.Symbol, r.Err)
	}
	v, err = Decode(pt.Type, r.Value)
	if err != nil {
		return nil, true, fmt.Errorf("read %s: %v", pt.Symbol, err) // retyped under us, most likely
	}
	return v, false, nil
}

// ReadInputs returns the held values. It never fails: before the first
// read it returns none, and Quality says which values are not current,
// and why (#1502).
func (p *Poller) ReadInputs() (nio.Values, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make(nio.Values, len(p.values))
	for k, v := range p.values {
		out[k] = v
	}
	return out, nil
}

// Current is the values that are current (Good): read, and neither failing
// nor held from before the CPU dropped off.
func (p *Poller) Current() nio.Values {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := nio.Values{}
	if !p.connected {
		return out
	}
	for k, v := range p.values {
		if !p.failing[k] {
			out[k] = v
		}
	}
	return out
}

// WriteOutputs has nothing to write: the poller only reads.
func (p *Poller) WriteOutputs(nio.Values) error { return nil }

// Quality reports the non-Good tags (io.QualityReporter): NotConnected for
// a tag never read, Bad for one whose last read failed, Stale for every
// held value while the CPU cannot be reached.
func (p *Poller) Quality() map[string]nio.Quality {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out map[string]nio.Quality
	for _, b := range p.pts {
		if p.report != nil && !p.report[b.Name] {
			continue
		}
		_, held := p.values[b.Name]
		var q nio.Quality
		switch {
		case !held:
			q = nio.NotConnected
		case !p.connected:
			q = nio.Stale
		case p.failing[b.Name]:
			q = nio.Bad
		default:
			continue
		}
		if out == nil {
			out = map[string]nio.Quality{}
		}
		out[b.Name] = q
	}
	return out
}

// InputsReady is the poller's io.InputsReadier. Its one source is the
// CPU's Web API: ready once the first poll of the bound symbols is over,
// merged or failed (the CPU unreachable, the login refused). A poller with
// no points is ready at once. Sticky: a later failed poll does not take
// it back. An atomic load.
func (p *Poller) InputsReady() bool { return p.settled.Load() || len(p.pts) == 0 }

var (
	_ nio.QualityReporter = (*Poller)(nil)
	_ nio.InputsReadier   = (*Poller)(nil)
)

// Health is the poll state for a status panel.
type Health struct {
	Connected bool
	Tags      int
	Failing   int
	LastError string
	SinceMs   int64
}

// Health reports the poll state.
func (p *Poller) Health() Health {
	p.mu.Lock()
	defer p.mu.Unlock()
	return Health{Connected: p.connected, Tags: len(p.pts), Failing: len(p.failing), LastError: p.lastErr,
		SinceMs: p.since.UnixMilli()}
}
