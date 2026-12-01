// Command siemens-rate measures how fast a Siemens S7 CPU's PLC Web API
// answers bulk reads (#1500), so the siemens driver can refuse a scan
// period the Web API cannot meet. It only reads: PlcProgram.Browse (to
// find the symbols) and PlcProgram.Read in bulk, the operating mode, the
// diagnostic buffer, the quantity structures, and the session calls
// (Api.Login, Api.Ping, Api.Logout). It never writes a value, changes the
// mode or downloads anything.
//
// It ramps: for each tag count (ascending) it polls at each period
// (descending) for -dwell, and reports round times. A period the reads
// cannot keep up with (overruns) ends that tag count's ramp; a sign of
// stress on the CPU ends the whole run at once (see judge.go):
//
//   - any Web API error, on the bulk read or on one of its reads;
//   - the CPU leaves RUN;
//   - the diagnostic buffer changes (a time error, a cycle overrun, or
//     anything else the CPU logs);
//   - one round slower than 1 s, or round times that keep growing within
//     a step instead of settling.
//
// The CPU is watched during the gap between steps too (every 10 s, which
// also keeps the session's token alive). A run that stopped exits 2.
//
// Between steps it waits -gap. Before every step it waits until a mode read answers within
// -ready (the CPU's normal answer is a few milliseconds), so a step never
// starts on a Web API that is still recovering.
//
// With -log, every call (bulk read, mode read, diagnostic status) is a CSV
// row: when, step, kind, how long, how many calls were in flight, the
// session token's age and the logins so far. A stall can then be pinned
// to the token's lifetime or to overlapping requests.
//
// Usage:
//
//	NAUTILUS_SIEMENS_PASSWORD_FILE=… siemens-rate -host 192.0.2.10 \
//	  -user web -cert <sha256> -browse naut_Tags \
//	  -tags 10,100,200 -periods 1s,500ms,200ms,100ms,50ms,20ms -dwell 60s
//
// The password is never a flag: NAUTILUS_SIEMENS_PASSWORD or
// NAUTILUS_SIEMENS_PASSWORD_FILE. The user needs the web rights to read
// values and read diagnostics.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/joyautomation/nautilus/siemens/webapi"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "siemens-rate:", err)
		if errors.Is(err, errStopped) {
			os.Exit(2)
		}
		os.Exit(1)
	}
}

func run() error {
	host := flag.String("host", "", "the CPU's address (https only)")
	user := flag.String("user", "", "the Web API user")
	cert := flag.String("cert", "", "the CPU certificate's SHA-256 (hex), pinned")
	browse := flag.String("browse", "", "a data block to browse for scalar members to read")
	symbols := flag.String("symbols", "", "a file of symbols to read, one per line (instead of -browse)")
	tagsF := flag.String("tags", "10,100,200", "tag counts, ascending")
	periodsF := flag.String("periods", "1s,500ms,200ms,100ms,50ms,20ms", "poll periods, descending")
	floor := flag.Duration("cap", 20*time.Millisecond, "the shortest period ever polled")
	dwell := flag.Duration("dwell", 60*time.Second, "how long each step polls")
	watch := flag.Duration("watch", time.Second, "how often the mode and the diagnostic buffer are read")
	gap := flag.Duration("gap", 2*time.Minute, "idle time between steps")
	ready := flag.Duration("ready", 100*time.Millisecond, "a mode read must answer within this before a step starts")
	timeout := flag.Duration("timeout", 10*time.Second, "the client's timeout for one request")
	logPath := flag.String("log", "", "a CSV file every call is logged to")
	flag.Parse()
	if *host == "" || *user == "" || *cert == "" || (*browse == "") == (*symbols == "") {
		return errors.New("-host, -user, -cert and one of -browse or -symbols are required")
	}
	counts, err := ints(*tagsF)
	if err != nil {
		return fmt.Errorf("-tags: %w", err)
	}
	periods, err := durations(*periodsF)
	if err != nil {
		return fmt.Errorf("-periods: %w", err)
	}
	pw, err := secret("NAUTILUS_SIEMENS_PASSWORD")
	if err != nil {
		return err
	}
	if pw == "" {
		return errors.New("set NAUTILUS_SIEMENS_PASSWORD or NAUTILUS_SIEMENS_PASSWORD_FILE (the password is never a flag)")
	}
	c, err := webapi.New(*host, webapi.Options{User: *user, Password: pw, CertSHA256: *cert, Timeout: *timeout})
	if err != nil {
		return err
	}
	m := &meter{c: c}
	if *logPath != "" {
		f, err := os.Create(*logPath)
		if err != nil {
			return err
		}
		defer f.Close()
		m.log = f
		fmt.Fprintln(f, "time,step,kind,ms,in_flight,token_age_s,logins,err")
	}
	// SIGTERM and SIGHUP too (timeout(1), a closed terminal): every way the
	// run ends goes through the deferred Logout, freeing the CPU's session.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	defer func() {
		lctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = c.Logout(lctx) // one session for the whole run; give it back
	}()

	var syms []string
	if *browse != "" {
		syms, err = scalars(ctx, c, *browse)
	} else {
		syms, err = lines(*symbols)
	}
	if err != nil {
		return err
	}
	if len(syms) == 0 {
		return errors.New("no scalar symbols to read")
	}
	fmt.Printf("symbols: %d distinct (a larger tag count repeats them)\n", len(syms))
	switch r, err := c.Do(ctx, webapi.Call{Method: "Api.GetQuantityStructures"}); {
	case err != nil:
		fmt.Printf("quantity structures: %v\n", err)
	case r[0].Err != nil:
		fmt.Printf("quantity structures: %v\n", r[0].Err)
	default:
		fmt.Printf("quantity structures: %s\n", r[0].Result)
	}

	w := &watcher{m: m}
	if err := w.baseline(ctx); err != nil {
		return fmt.Errorf("before the ramp: %w", err)
	}
	fmt.Printf("start: mode %s, diagnostic buffer last modified %s\n\n", w.mode, w.diagMark)
	cfg := rampConfig{floor: *floor, gap: *gap, ready: *ready, dwell: *dwell, watch: *watch,
		readyEvery: 10 * time.Second, readyMax: 5 * time.Minute, gapWatch: 10 * time.Second}
	stopped, err := ramp(ctx, m, w, syms, counts, periods, cfg, os.Stdout)
	if err != nil {
		return err
	}
	if stopped != "" {
		fmt.Printf("\nSTOPPED: %s\n", stopped)
		return errStopped
	}
	fmt.Println("\ndone: no sign of stress")
	return nil
}

// errStopped is a run that stopped at a sign of stress (exit 2).
var errStopped = errors.New("stopped at a sign of stress")

type rampConfig struct {
	floor, gap, ready, dwell, watch time.Duration
	// readyEvery and readyMax pace the wait for a normal mode read before
	// a step; gapWatch is how often the CPU is watched during a gap.
	readyEvery, readyMax, gapWatch time.Duration
}

// ramp runs the steps: tag counts ascending, periods descending. Before
// each step it waits for a normal mode read (and the CPU unchanged);
// between steps it idles cfg.gap, watching the CPU. It returns the sign of
// stress that stopped it, or "".
func ramp(ctx context.Context, m *meter, w *watcher, syms []string, counts []int, periods []time.Duration, cfg rampConfig, out io.Writer) (string, error) {
	fmt.Fprintln(out, "tags  period   rounds  p50      p95      max      overrun  verdict")
	first := true
	for _, n := range counts {
		set := repeat(syms, n)
		for _, p := range periods {
			if p < cfg.floor {
				fmt.Fprintf(out, "%-5d %-8s (below the %s cap, not polled)\n", n, p, cfg.floor)
				continue
			}
			if !first {
				if s := w.idle(ctx, cfg.gap, cfg.gapWatch); s != "" {
					return "between steps: " + s, nil
				}
			}
			first = false
			if err := w.ready(ctx, cfg.ready, cfg.readyEvery, cfg.readyMax); err != nil {
				return err.Error(), nil
			}
			if s := w.check(ctx); s != "" {
				return "before the step: " + s, nil
			}
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			m.step = fmt.Sprintf("%d@%s", n, p)
			st, stress := step(ctx, m, w, set, p, cfg.dwell, cfg.watch)
			fmt.Fprintln(out, st.line(n, p))
			if stress != "" {
				return stress, nil
			}
			if st.verdict == verdictOverrun {
				break // this tag count cannot go faster; the next count starts slow again
			}
		}
	}
	return "", nil
}

// step polls set every period for dwell, watching the CPU, and returns the
// step's stats and, if one was seen, the sign of stress.
func step(ctx context.Context, m *meter, w *watcher, set []string, period, dwell, watchEvery time.Duration) (stats, string) {
	var rounds []time.Duration
	end := time.Now().Add(dwell)
	nextWatch := time.Now().Add(watchEvery)
	t := time.NewTicker(period) // drops ticks: an overrun round is followed at once, never by a burst
	defer t.Stop()
	for time.Now().Before(end) {
		var rs []webapi.Result
		d, err := m.call("read", func() (err error) { rs, err = m.c.ReadMany(ctx, set); return err })
		if err != nil {
			return summarize(rounds, period), "Web API error on a bulk read: " + err.Error()
		}
		for _, r := range rs {
			if r.Err != nil {
				return summarize(rounds, period), fmt.Sprintf("Web API error reading %s: %v", r.Var, r.Err)
			}
		}
		rounds = append(rounds, d)
		if s := tooSlow(d); s != "" {
			return summarize(rounds, period), s
		}
		if s := growing(rounds, period); s != "" {
			return summarize(rounds, period), s
		}
		if hopeless(rounds, period) {
			break // cannot keep up: no point polling back to back for the rest of the dwell
		}
		if time.Now().After(nextWatch) {
			if s := w.check(ctx); s != "" {
				return summarize(rounds, period), s
			}
			nextWatch = time.Now().Add(watchEvery)
		}
		select {
		case <-ctx.Done():
			return summarize(rounds, period), "interrupted"
		case <-t.C:
		}
	}
	if s := w.check(ctx); s != "" {
		return summarize(rounds, period), s
	}
	return summarize(rounds, period), ""
}

// watcher reads the CPU's mode and diagnostic buffer status.
type watcher struct {
	m        *meter
	mode     string
	diagMark string
}

func (w *watcher) readMode(ctx context.Context) (string, time.Duration, error) {
	var mode string
	d, err := w.m.call("mode", func() (err error) { mode, err = w.m.c.OperatingMode(ctx); return err })
	return mode, d, err
}

func (w *watcher) diagStatus(ctx context.Context) (webapi.DiagBuffer, error) {
	var b webapi.DiagBuffer
	_, err := w.m.call("diag", func() (err error) { b, err = w.m.c.DiagnosticBufferStatus(ctx); return err })
	return b, err
}

// ready waits until a mode read answers in RUN within limit, trying every
// interval, for at most max: a step never starts on a Web API that is
// still recovering from a stall.
func (w *watcher) ready(ctx context.Context, limit, interval, max time.Duration) error {
	deadline := time.Now().Add(max)
	for {
		mode, d, err := w.readMode(ctx)
		if err == nil && d <= limit && strings.EqualFold(mode, "run") {
			return nil
		}
		if time.Now().Add(interval).After(deadline) {
			return fmt.Errorf("the Web API is not back to normal after %s (last mode read: %q in %s, %v)", max, mode, d, err)
		}
		if err := pause(ctx, interval); err != nil {
			return err
		}
	}
}

// idle waits d, checking the CPU every `every` (which also keeps the
// session's token from expiring), and returns a sign of stress, or "".
func (w *watcher) idle(ctx context.Context, d, every time.Duration) string {
	end := time.Now().Add(d)
	for {
		left := time.Until(end)
		if left <= 0 {
			return ""
		}
		if err := pause(ctx, min(left, every)); err != nil {
			return "interrupted"
		}
		if s := w.check(ctx); s != "" {
			return s
		}
	}
}

func pause(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// meter runs each call, counting the calls in flight, and logs it.
type meter struct {
	c        *webapi.Client
	log      io.Writer
	step     string
	mu       sync.Mutex
	inFlight int
}

func (m *meter) call(kind string, f func() error) (time.Duration, error) {
	m.mu.Lock()
	m.inFlight++
	n := m.inFlight
	m.mu.Unlock()
	issued, logins := m.c.Session() // before the call: the token it was sent on
	t0 := time.Now()
	err := f()
	d := time.Since(t0)
	m.mu.Lock()
	m.inFlight--
	m.mu.Unlock()
	if m.log != nil {
		age := -1.0
		if !issued.IsZero() {
			age = t0.Sub(issued).Seconds()
		}
		msg := ""
		if err != nil {
			msg = strings.NewReplacer(",", ";", "\n", " ", "\r", " ").Replace(err.Error())
		}
		fmt.Fprintf(m.log, "%s,%s,%s,%.2f,%d,%.1f,%d,%s\n", t0.UTC().Format(time.RFC3339Nano), m.step, kind,
			float64(d.Microseconds())/1000, n, age, logins, msg)
	}
	return d, err
}

func (w *watcher) baseline(ctx context.Context) error {
	m, _, err := w.readMode(ctx)
	if err != nil {
		return err
	}
	if !strings.EqualFold(m, "run") {
		return fmt.Errorf("the CPU is in %s, not RUN: nothing to measure", m)
	}
	b, err := w.diagStatus(ctx)
	if err != nil {
		return fmt.Errorf("diagnostic buffer (the user needs the diagnostics right): %w", err)
	}
	w.mode, w.diagMark = m, b.LastModified
	return nil
}

// check returns a sign of stress, or "".
func (w *watcher) check(ctx context.Context) string {
	m, _, err := w.readMode(ctx)
	if err != nil {
		return "Web API error reading the operating mode: " + err.Error()
	}
	b, err := w.diagStatus(ctx)
	if err != nil {
		return "Web API error reading the diagnostic buffer: " + err.Error()
	}
	if s := judgeCPU(m, w.diagMark, b.LastModified); s != "" {
		if b.LastModified != w.diagMark {
			if e, err := w.m.c.DiagnosticBuffer(ctx, "", 3); err == nil {
				for _, x := range e.Entries {
					s += fmt.Sprintf("\n  %s %s %d/%d %s", x.Timestamp, x.Status, x.Event.TextList, x.Event.Text, x.ShortText)
				}
			}
		}
		return s
	}
	return ""
}

// scalarTypes are the Web API datatypes the siemens driver binds as one
// value each (siemens/live's IECType).
var scalarTypes = map[string]bool{
	"bool": true, "sint": true, "int": true, "dint": true, "lint": true,
	"usint": true, "uint": true, "udint": true, "ulint": true,
	"byte": true, "word": true, "dword": true, "lword": true,
	"real": true, "lreal": true, "time": true,
}

// scalars browses db for members of the types the driver binds, depth
// first, at most four levels down.
func scalars(ctx context.Context, c *webapi.Client, db string) ([]string, error) {
	root, err := webapi.Symbol(db)
	if err != nil {
		return nil, err
	}
	var out []string
	var walk func(sym string, depth int) error
	walk = func(sym string, depth int) error {
		vs, err := c.Browse(ctx, sym, false)
		if err != nil {
			return fmt.Errorf("browse %s: %w", sym, err)
		}
		for _, v := range vs {
			child, err := webapi.Symbol("x", v.Name)
			if err != nil {
				continue
			}
			child = sym + strings.TrimPrefix(child, `"x"`)
			switch {
			case v.HasChildren || strings.EqualFold(v.Datatype, "struct"):
				if depth < 3 {
					if err := walk(child, depth+1); err != nil {
						return err
					}
				}
			case len(v.ArrayDimensions) > 0:
			default:
				if scalarTypes[strings.ToLower(v.Datatype)] {
					out = append(out, child)
				}
			}
		}
		return nil
	}
	return out, walk(root, 0)
}

func repeat(syms []string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = syms[i%len(syms)]
	}
	return out
}

func secret(name string) (string, error) {
	if v := os.Getenv(name); v != "" {
		return v, nil
	}
	f := os.Getenv(name + "_FILE")
	if f == "" {
		return "", nil
	}
	b, err := os.ReadFile(f)
	if err != nil {
		return "", fmt.Errorf("%s_FILE: %w", name, err)
	}
	return strings.TrimRight(string(b), "\r\n"), nil
}

func lines(path string) ([]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			out = append(out, l)
		}
	}
	return out, nil
}

func ints(s string) ([]int, error) {
	var out []int
	for _, f := range strings.Split(s, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(f))
		if err != nil || n < 1 {
			return nil, fmt.Errorf("%q is not a positive count", f)
		}
		out = append(out, n)
	}
	sort.Ints(out)
	return out, nil
}

func durations(s string) ([]time.Duration, error) {
	var out []time.Duration
	for _, f := range strings.Split(s, ",") {
		d, err := time.ParseDuration(strings.TrimSpace(f))
		if err != nil || d <= 0 {
			return nil, fmt.Errorf("%q is not a positive duration", f)
		}
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] > out[j] })
	return out, nil
}
