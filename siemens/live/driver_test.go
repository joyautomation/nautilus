package live

import (
	"context"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/siemens/webapi/webapitest"
)

// clock is a settable test clock.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func driverCPU(t *testing.T, perms ...string) (*webapitest.Server, string, string) {
	t.Helper()
	if perms == nil {
		perms = []string{"read_value", "read_diagnostics"}
	}
	s := webapitest.New()
	s.Users["naut"] = webapitest.User{Password: "pw", Permissions: perms}
	s.Put(`"Tags".Level`, &webapitest.Var{Datatype: "real", Value: 1.5})
	s.Put(`"Tags".Pump`, &webapitest.Var{Datatype: "bool", Value: true})
	s.Put(`"Tags".Count`, &webapitest.Var{Datatype: "int", Value: 7})
	url, cert := s.Start(t)
	return s, url, cert
}

var threeTags = Manifest{Tags: []Tag{
	{Name: "Level", Symbol: `"Tags".Level`, Type: "REAL"},
	{Name: "Pump", Symbol: `"Tags".Pump`, Type: "BOOL"},
	{Name: "Count", Symbol: `"Tags".Count`, Type: "INT", ScanClass: "slow"},
}}

func newDriver(t *testing.T, url, cert string, m Manifest, opts ...Option) *Driver {
	t.Helper()
	opts = append([]Option{WithAuth("naut", "pw"), WithCertSHA256(cert), WithName("cpu1"),
		WithScanClass("slow", 2*time.Second)}, opts...)
	d, err := New(url, m, opts...)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func classOf(t *testing.T, d *Driver, name string) *class {
	t.Helper()
	for _, c := range d.classes {
		if c.name == name {
			return c
		}
	}
	t.Fatalf("no class %s", name)
	return nil
}

func values(t *testing.T, d *Driver) nio.Values {
	t.Helper()
	v, err := d.ReadInputs()
	if err != nil {
		t.Fatalf("ReadInputs: %v", err) // never, #1502
	}
	return v
}

func waitUntil(t *testing.T, what string, f func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !f() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestDriverReadsTagsAndCompanions(t *testing.T) {
	s, url, cert := driverCPU(t)
	d := newDriver(t, url, cert, threeTags)
	if got := strings.Join(d.InputNames(), ","); got != "Count,Level,Pump,cpu1__Online,cpu1__Run" {
		t.Fatalf("inputs %s", got)
	}
	if d.InputType("cpu1__Run") != "BOOL" || d.InputType("Count") != "INT" || d.InputType("nope") != "" {
		t.Fatal("input types")
	}
	if got := d.OnlineTags(); len(got) != 1 || got[0] != "cpu1__Online" {
		t.Fatalf("online tags %v: __Run is not an online companion", got)
	}
	d.Start(context.Background())
	t.Cleanup(d.Stop)
	waitUntil(t, "both classes read", func() bool { return values(t, d)["Count"] != nil && values(t, d)["Level"] != nil })
	v := values(t, d)
	if v["Level"] != 1.5 || v["Pump"] != true || v["Count"] != int64(7) || v["cpu1__Online"] != true || v["cpu1__Run"] != true {
		t.Fatalf("values %v", v)
	}
	if q := d.Quality(); len(q) != 0 {
		t.Fatalf("quality %v, want all Good", q)
	}
	if h := d.Health(); h.Overruns != 0 {
		t.Fatalf("overruns %d: the rounds before the session is up (handshake, login) are none", h.Overruns)
	}
	if conns, sessions := s.Conns(), s.Sessions(); conns != 1 || sessions != 1 {
		t.Fatalf("%d connections, %d sessions: every class shares one", conns, sessions)
	}
	d.Stop()
	if n := s.Sessions(); n != 0 {
		t.Fatalf("Stop left %d sessions on the CPU", n)
	}
}

// A CPU that is down at start costs its own tags and nothing else: no
// read error, every tag NotConnected, __Online FALSE, inputs ready after
// the first round (the Fable note on #1608).
func TestDriverCPUDownAtStart(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host := "https://" + l.Addr().String()
	l.Close() // nothing listens: connection refused
	d, err := New(host, threeTags, WithAuth("naut", "pw"), WithCertSHA256(strings.Repeat("ab", 32)),
		WithScanClass("slow", 2*time.Second), WithScanRate(200*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(d.InputNames(), ","), "siemens__Online") {
		t.Fatal("an unnamed driver's companion is siemens__Online")
	}
	d.Start(context.Background())
	t.Cleanup(d.Stop)
	waitUntil(t, "inputs ready", d.InputsReady)
	v := values(t, d)
	if v["siemens__Online"] != false || v["siemens__Run"] != false || len(v) != 2 {
		t.Fatalf("values %v, want the companions alone, FALSE", v)
	}
	q := d.Quality()
	for _, n := range []string{"Level", "Pump", "Count"} {
		if q[n] != nio.NotConnected {
			t.Fatalf("quality %v, want every tag NotConnected", q)
		}
	}
	waitUntil(t, "two failed rounds", func() bool { return d.Health().PollErrors >= 2 })
	if h := d.Health(); h.Online || h.LastError == "" {
		t.Fatalf("health %+v", h)
	}
}

// A round with no answer in time makes its class Stale at once; a second
// makes __Online FALSE and every class Stale.
func TestDriverTimeoutStaleThenOffline(t *testing.T) {
	s, url, cert := driverCPU(t)
	d := newDriver(t, url, cert, threeTags, WithScanRate(100*time.Millisecond))
	fast, slow := classOf(t, d, DefaultClass), classOf(t, d, "slow")
	ctx := context.Background()
	d.round(ctx, fast)
	d.round(ctx, slow)
	if v := values(t, d); v["cpu1__Online"] != true || len(d.Quality()) != 0 {
		t.Fatalf("values %v quality %v", v, d.Quality())
	}
	s.SetDelay(fast.timeout + 300*time.Millisecond) // 1.3 s: past the 1 s floor of a 100 ms class
	d.round(ctx, fast)
	q := d.Quality()
	if q["Level"] != nio.Stale || q["Pump"] != nio.Stale {
		t.Fatalf("after one timeout: quality %v, want the class Stale at once", q)
	}
	if _, ok := q["Count"]; ok {
		t.Fatalf("after one timeout: quality %v, the other class is still current", q)
	}
	if values(t, d)["cpu1__Online"] != true {
		t.Fatal("one timed-out round must not drop __Online")
	}
	d.round(ctx, fast)
	v := values(t, d)
	if v["cpu1__Online"] != false || v["cpu1__Run"] != false {
		t.Fatalf("after two timeouts: %v, want __Online and __Run FALSE", v)
	}
	if q := d.Quality(); q["Count"] != nio.Stale || q["Level"] != nio.Stale {
		t.Fatalf("after two timeouts: quality %v, want every class Stale", q)
	}
	if v["Level"] != 1.5 {
		t.Fatal("the last value is held")
	}
	if h := d.Health(); h.Timeouts != 2 || h.PollErrors != 2 {
		t.Fatalf("health %+v", h)
	}
}

// The CPU's keep-alive close costs one TLS handshake (~160 ms on the
// bench): 200 ms at a 1 s period marks nothing.
func TestDriverSlowAnswerWithinTimeoutMarksNothing(t *testing.T) {
	s, url, cert := driverCPU(t)
	d := newDriver(t, url, cert, threeTags)
	ctx := context.Background()
	c := classOf(t, d, DefaultClass)
	d.round(ctx, c)
	s.SetDelay(200 * time.Millisecond)
	d.round(ctx, c)
	if h := d.Health(); h.Timeouts != 0 || h.PollErrors != 0 || !h.Online {
		t.Fatalf("health %+v", h)
	}
	if q := d.Quality(); q["Level"] != nio.Good {
		t.Fatalf("quality %v", q)
	}
}

// After a failed round the next request goes out on a fresh connection:
// the CPU may have stopped serving the old one.
func TestDriverFailedRoundUsesFreshConnection(t *testing.T) {
	s, url, cert := driverCPU(t)
	d := newDriver(t, url, cert, threeTags)
	ctx := context.Background()
	c := classOf(t, d, DefaultClass)
	d.round(ctx, c)
	d.round(ctx, c)
	if n := s.Conns(); n != 1 {
		t.Fatalf("%d connections for two good rounds, want 1 (keep-alive)", n)
	}
	s.StopAnswering() // 503 from here, on the same connection
	d.round(ctx, c)
	s.Answer()
	d.round(ctx, c)
	if n := s.Conns(); n != 2 {
		t.Fatalf("%d connections, want a fresh one after the failed round", n)
	}
	if h := d.Health(); !h.Online || h.PollErrors != 1 {
		t.Fatalf("health %+v", h)
	}
}

func TestDriverBadSymbolIsBadAlone(t *testing.T) {
	_, url, cert := driverCPU(t)
	m := threeTags
	m.Tags = append(append([]Tag(nil), m.Tags...), Tag{Name: "Gone", Symbol: `"Tags".Gone`, Type: "INT"})
	d := newDriver(t, url, cert, m)
	d.round(context.Background(), classOf(t, d, DefaultClass))
	q := d.Quality()
	if q["Gone"] != nio.Bad || q["Level"] != nio.Good || q["Pump"] != nio.Good {
		t.Fatalf("quality %v, want only Gone Bad", q)
	}
	if h := d.Health(); !h.Online || h.Failing != 1 || !strings.Contains(h.LastError, `"Tags".Gone`) {
		t.Fatalf("health %+v", h)
	}
}

func TestDriverRunFollowsMode(t *testing.T) {
	s, url, cert := driverCPU(t)
	d := newDriver(t, url, cert, threeTags)
	ctx := context.Background()
	c := classOf(t, d, DefaultClass)
	d.round(ctx, c)
	if v := values(t, d); v["cpu1__Run"] != true {
		t.Fatalf("RUN: %v", v)
	}
	s.SetMode("stop")
	d.round(ctx, c)
	if v := values(t, d); v["cpu1__Run"] != false || v["cpu1__Online"] != true {
		t.Fatalf("STOP: %v, want __Run FALSE, __Online TRUE (a stopped CPU answers)", v)
	}
	if h := d.Health(); h.Mode != "stop" || h.Reconnects != 0 {
		t.Fatalf("health %+v", h)
	}
	s.SetMode("run")
	d.round(ctx, c)
	if v := values(t, d); v["cpu1__Run"] != true {
		t.Fatalf("RUN again: %v", v)
	}
	if h := d.Health(); h.Reconnects != 1 {
		t.Fatalf("STOP → RUN is a reconnect: %+v", h)
	}
}

// Without read_diagnostics the mode is unreadable: __Run stays FALSE and
// Health says why, while the reads go on.
func TestDriverRunNeedsReadDiagnostics(t *testing.T) {
	_, url, cert := driverCPU(t, "read_value")
	d := newDriver(t, url, cert, threeTags)
	d.round(context.Background(), classOf(t, d, DefaultClass))
	v := values(t, d)
	if v["cpu1__Run"] != false || v["cpu1__Online"] != true || v["Level"] != 1.5 {
		t.Fatalf("values %v", v)
	}
	if h := d.Health(); !strings.Contains(h.RunError, "read_diagnostics") || h.PollErrors != 0 {
		t.Fatalf("health %+v", h)
	}
}

// With no password nothing is sent: no login (failed ones can lock a CPU's
// web server), inputs ready at once, and the reason in Health and Warnings.
func TestDriverWithoutPasswordSendsNothing(t *testing.T) {
	s, url, cert := driverCPU(t)
	d, err := New(url, threeTags, WithAuth("naut", ""), WithCertSHA256(cert), WithScanClass("slow", 2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	d.Start(context.Background())
	defer d.Stop()
	if !d.InputsReady() {
		t.Fatal("nothing will be read: ready at once")
	}
	time.Sleep(100 * time.Millisecond)
	if n := s.LoginAttempts() + s.Conns(); n != 0 {
		t.Fatalf("%d requests without a password", n)
	}
	h := d.Health()
	for _, want := range []string{"NAUTILUS_SIEMENS_WEB_PASSWORD_NAUT", "_FILE", "password-env:", "password-file:"} {
		if !strings.Contains(h.NoPassword, want) || len(d.Warnings()) != 1 || !strings.Contains(d.Warnings()[0], want) {
			t.Fatalf("no-password reason %q does not name %s", h.NoPassword, want)
		}
	}
	if v := values(t, d); v["siemens__Online"] != false {
		t.Fatalf("values %v", v)
	}
}

// A class queued behind a stalled round goes Stale once its own deadline
// passes, though its own last round answered.
func TestDriverOverdueClassIsStale(t *testing.T) {
	_, url, cert := driverCPU(t)
	clk := &clock{t: time.Unix(1_000_000, 0)}
	d := newDriver(t, url, cert, threeTags, withClock(clk.now), WithScanRate(200*time.Millisecond))
	c := classOf(t, d, DefaultClass)
	d.round(context.Background(), c)
	clk.add(c.period + c.timeout) // the deadline itself: still current
	if q := d.Quality(); q["Level"] != nio.Good {
		t.Fatalf("at the deadline: %v", q)
	}
	clk.add(time.Millisecond)
	if q := d.Quality(); q["Level"] != nio.Stale || q["Pump"] != nio.Stale {
		t.Fatalf("past the deadline: %v, want the class Stale", q)
	}
}

// While the CPU is down one round probes it, backing off from 1 s to 30 s;
// the first answer brings __Online back, counts a reconnect, and the
// other classes are due at once and stay Stale until read.
func TestDriverBacksOffThenRecovers(t *testing.T) {
	s, url, cert := driverCPU(t)
	clk := &clock{t: time.Unix(1_000_000, 0)}
	d := newDriver(t, url, cert, threeTags, withClock(clk.now))
	ctx := context.Background()
	fast, slow := classOf(t, d, DefaultClass), classOf(t, d, "slow")
	fast.next, slow.next = clk.now(), clk.now()
	d.round(ctx, fast)
	d.round(ctx, slow)
	s.StopAnswering()
	want := []time.Duration{0, time.Second, 2 * time.Second, 4 * time.Second}
	probe := func() { // wait for the next round (the clock jumps), run it
		c, at := d.due()
		clk.mu.Lock()
		if at.After(clk.t) {
			clk.t = at
		}
		clk.mu.Unlock()
		d.round(ctx, c)
	}
	for i, w := range want {
		probe()
		_, at := d.due()
		if got := at.Sub(clk.now()); i > 0 && got != w {
			t.Fatalf("failed round %d: next probe in %v, want %v", i+1, got, w)
		}
	}
	for i := 0; i < 10; i++ {
		probe()
	}
	if _, at := d.due(); at.Sub(clk.now()) != 30*time.Second {
		t.Fatalf("backoff past its cap: %v", at.Sub(clk.now()))
	}
	s.Answer()
	clk.add(time.Minute)
	c, _ := d.due()
	d.round(ctx, c)
	h := d.Health()
	if !h.Online || h.Reconnects != 1 || h.Overruns != 0 {
		t.Fatalf("after the outage: %+v, want online, one reconnect, no overruns", h)
	}
	other := slow
	if c == slow {
		other = fast
	}
	if !other.next.Equal(clk.now()) {
		t.Fatalf("the other class is due at %v, want now", other.next)
	}
	if q := d.Quality(); q[other.pts[0].Name] != nio.Stale {
		t.Fatalf("quality %v: the other class is Stale until its own round", q)
	}
}

func TestDriverCountsOverruns(t *testing.T) {
	_, url, cert := driverCPU(t)
	clk := &clock{t: time.Unix(1_000_000, 0)}
	d := newDriver(t, url, cert, threeTags, withClock(clk.now), WithScanRate(100*time.Millisecond))
	c := classOf(t, d, DefaultClass)
	c.next = clk.now()
	d.mu.Lock()
	d.schedule(c, clk.now().Add(350*time.Millisecond), true) // a round that ran 350 ms
	d.mu.Unlock()
	if h := d.Health(); h.Overruns != 3 || !c.next.Equal(clk.now().Add(400*time.Millisecond)) {
		t.Fatalf("overruns %d, next +%v: want 3 skipped ticks, next on the grid", h.Overruns, c.next.Sub(clk.now()))
	}
}

func TestDriverFloor(t *testing.T) {
	cert := strings.Repeat("ab", 32)
	tags := func(n int, class string) []Tag {
		var out []Tag
		for i := 0; i < n; i++ {
			out = append(out, Tag{Name: fmt.Sprintf("%s%d", class, i), Symbol: fmt.Sprintf(`"T".t%s%d`, class, i), Type: "INT", ScanClass: class, Area: "DB"})
		}
		return out
	}
	build := func(m Manifest, opts ...Option) error {
		_, err := New("192.0.2.10", m, append([]Option{WithAuth("u", "p"), WithCertSHA256(cert)}, opts...)...)
		return err
	}
	// 200 tags: two bulk requests (201 calls), 67.3 ms a round, 135 ms floor.
	if err := build(Manifest{Tags: tags(200, "")}, WithScanRate(100*time.Millisecond)); err == nil ||
		!strings.Contains(err.Error(), "needs at least 135ms") || !strings.Contains(err.Error(), "OPC UA") {
		t.Fatalf("200 tags at 100 ms: %v", err)
	}
	if err := build(Manifest{Tags: tags(200, "")}, WithScanRate(140*time.Millisecond)); err != nil {
		t.Fatalf("200 tags at 140 ms: %v", err)
	}
	if err := build(Manifest{Tags: tags(1, "")}, WithScanRate(99*time.Millisecond)); err == nil || !strings.Contains(err.Error(), "not measured") {
		t.Fatalf("99 ms: %v", err)
	}
	if err := build(Manifest{Tags: tags(1, "")}, WithScanRate(100*time.Millisecond)); err != nil {
		t.Fatalf("100 ms: %v", err)
	}
	// Three classes of 120 tags at 200 ms: each fine (40 ms rounds), but
	// together 60% of the session's time.
	three := Manifest{Tags: append(append(tags(120, "a"), tags(120, "b")...), tags(120, "c")...)}
	classes := []Option{WithScanClass("a", 200*time.Millisecond), WithScanClass("b", 200*time.Millisecond)}
	if err := build(three, append(classes, WithScanClass("c", 200*time.Millisecond))...); err == nil || !strings.Contains(err.Error(), "busy 60%") {
		t.Fatalf("three busy classes: %v", err)
	}
	if err := build(three, append(classes, WithScanClass("c", time.Second))...); err != nil {
		t.Fatalf("two busy classes and a slow one: %v", err)
	}
}

func TestDriverNewRefuses(t *testing.T) {
	cert := strings.Repeat("ab", 32)
	for _, tc := range []struct {
		host string
		m    Manifest
		opts []Option
		want string
	}{
		{"", threeTags, nil, "host is required"},
		{"192.0.2.10", threeTags, []Option{WithAuth("", "p")}, "username is required"},
		{"192.0.2.10", threeTags, []Option{WithAuth("u", "p"), WithCertSHA256("")}, "naut siemens cert --host 192.0.2.10"},
		{"192.0.2.10", Manifest{Tags: []Tag{{Name: "X", Symbol: `"T".X`, Type: "TIME", Writable: true}}}, nil, "writable: true on a TIME"},
		{"192.0.2.10", Manifest{Tags: []Tag{{Name: "X", Symbol: `"T".X`, Type: "INT", ScanClass: "fast"}}}, nil, `scan class "fast" is not defined`},
		{"192.0.2.10", threeTags, []Option{WithTagClass("nope", "L*")}, `"nope", which scan-classes does not define`},
	} {
		opts := append([]Option{WithAuth("u", "p"), WithCertSHA256(cert), WithScanClass("slow", time.Second)}, tc.opts...)
		_, err := New(tc.host, tc.m, opts...)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v", tc.want, err)
		}
	}
}

func TestDriverTagClasses(t *testing.T) {
	d, err := New("192.0.2.10", threeTags, WithAuth("u", "p"), WithCertSHA256(strings.Repeat("ab", 32)),
		WithScanClass("slow", time.Second), WithScanClass("fast", 200*time.Millisecond), WithTagClass("fast", "L*", "Count"))
	if err != nil {
		t.Fatal(err)
	}
	got := d.ScanClasses()
	if strings.Join(got["fast"], ",") != "Count,Level" || strings.Join(got[DefaultClass], ",") != "Pump" {
		t.Fatalf("classes %v", got)
	}
}

func TestRunTagFor(t *testing.T) {
	for in, want := range map[string]string{"cpu1__Online": "cpu1__Run", "x__online": "x__Run", "odd": "odd__Run"} {
		if got := RunTagFor(in); got != want {
			t.Errorf("RunTagFor(%s) = %s, want %s", in, got, want)
		}
	}
	if OnlineTagFor("plc-1") != "plc_1__Online" || OnlineTagFor("") != "siemens__Online" {
		t.Error("OnlineTagFor")
	}
}

// A round waits max(2 × its period, 1 s).
func TestDriverRoundTimeout(t *testing.T) {
	d, err := New("192.0.2.10", threeTags, WithAuth("u", "p"), WithCertSHA256(strings.Repeat("ab", 32)),
		WithScanRate(100*time.Millisecond), WithScanClass("slow", 3*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if fast, slow := classOf(t, d, DefaultClass).timeout, classOf(t, d, "slow").timeout; fast != time.Second || slow != 6*time.Second {
		t.Fatalf("timeouts %v and %v, want 1s and 6s", fast, slow)
	}
}

// A class that was not read during an outage is Stale once the CPU
// answers again, until its own round: the CPU may have restarted since,
// though that class's deadline has not passed.
func TestDriverOutageStalesUnreadClasses(t *testing.T) {
	s, url, cert := driverCPU(t)
	clk := &clock{t: time.Unix(1_000_000, 0)}
	d := newDriver(t, url, cert, threeTags, withClock(clk.now))
	ctx := context.Background()
	fast, slow := classOf(t, d, DefaultClass), classOf(t, d, "slow")
	d.round(ctx, fast)
	d.round(ctx, slow)
	s.StopAnswering()
	d.round(ctx, fast)
	d.round(ctx, fast) // offline; slow had no round meanwhile
	s.Answer()
	d.round(ctx, fast)
	q := d.Quality()
	if q["Count"] != nio.Stale || q["Level"] != nio.Good {
		t.Fatalf("after the outage: %v, want the unread class Stale, the read one Good", q)
	}
	d.round(ctx, slow)
	if q := d.Quality(); len(q) != 0 {
		t.Fatalf("after its own round: %v", q)
	}
}

// The first round carries the handshake and the login (on the bench the
// 200 ms class missed four ticks to it): the ticks a round missed before
// the session was up are no overruns.
func TestDriverFirstRoundIsNoOverrun(t *testing.T) {
	s, url, cert := driverCPU(t)
	d := newDriver(t, url, cert, threeTags, WithScanRate(100*time.Millisecond))
	c := classOf(t, d, DefaultClass)
	c.next = time.Now()
	s.SetDelay(150 * time.Millisecond) // login, ping, read: 450 ms
	d.round(context.Background(), c)
	if h := d.Health(); !h.Online || h.Overruns != 0 {
		t.Fatalf("health %+v, want online and no overruns", h)
	}
	s.SetDelay(150 * time.Millisecond)
	d.round(context.Background(), c) // up now: a 150 ms round at 100 ms is one
	if h := d.Health(); h.Overruns == 0 {
		t.Fatalf("health %+v, want the late round counted once up", h)
	}
}

// The round's time includes the new connection the CPU forces every 100
// requests (on the bench ~160 ms, mostly the TLS handshake; Go resumes no
// TLS session, the client keeps no session cache): the dial happens inside
// the timed round, so the floor and the overruns see it. A 160 ms
// handshake in a 200 ms class marks nothing and is no overrun.
func TestDriverRoundTimeIncludesTheNewConnection(t *testing.T) {
	s := webapitest.New()
	s.KeepAliveMax, s.HandshakeDelay = 5, 160*time.Millisecond
	s.Users["naut"] = webapitest.User{Password: "pw", Permissions: []string{"read_value", "read_diagnostics"}}
	s.Put(`"Tags".Level`, &webapitest.Var{Datatype: "real", Value: 1.5})
	s.Put(`"Tags".Pump`, &webapitest.Var{Datatype: "bool", Value: true})
	s.Put(`"Tags".Count`, &webapitest.Var{Datatype: "int", Value: 7})
	url, cert := s.Start(t)
	d := newDriver(t, url, cert, threeTags, WithScanRate(200*time.Millisecond))
	c := classOf(t, d, DefaultClass)
	ctx := context.Background()
	c.next = time.Now() // as the run loop starts it
	d.round(ctx, c)     // connection 1: login, ping, read (requests 1-3)
	d.round(ctx, c)     // 4
	d.round(ctx, c)     // 5: the CPU closes after it
	if h := d.Health(); h.LastRoundMs >= 100 {
		t.Fatalf("a round on the open connection took %.0f ms", h.LastRoundMs)
	}
	time.Sleep(time.Until(c.next)) // on its tick, as the run loop would
	d.round(ctx, c)                // connection 2: the dial is in this round
	h := d.Health()
	if s.Conns() != 2 || h.LastRoundMs < 160 || h.MaxRoundMs < 160 {
		t.Fatalf("%d connections, last round %.0f ms, max %.0f ms: want the new connection's 160 ms inside the round", s.Conns(), h.LastRoundMs, h.MaxRoundMs)
	}
	if q := d.Quality(); h.PollErrors != 0 || h.Timeouts != 0 || h.Overruns != 0 || q["Level"] != nio.Good || q["Pump"] != nio.Good {
		t.Fatalf("health %+v quality %v: a handshake within the period marks nothing", h, d.Quality())
	}
}

// A round that must log in first gets the login allowance on top of its
// timeout (the bench's first round took 844 ms against a 200 ms class's
// 1 s); once the session is up, a round gets its class's timeout alone.
func TestDriverLoginRoundGetsAnAllowance(t *testing.T) {
	s, url, cert := driverCPU(t)
	d := newDriver(t, url, cert, threeTags, WithScanRate(100*time.Millisecond))
	c := classOf(t, d, DefaultClass)
	ctx := context.Background()
	s.SetDelay(400 * time.Millisecond) // login, ping, read: 1.2 s, past the 1 s timeout
	d.round(ctx, c)
	if h := d.Health(); !h.Online || h.Timeouts != 0 {
		t.Fatalf("the login round: %+v, want it answered within timeout + allowance", h)
	}
	if h := d.Health(); h.LastLoginMs < 1200 || h.MaxRoundMs != 0 {
		t.Fatalf("the login round: last login %.0f ms, max round %.0f ms: want the login apart from the rounds", h.LastLoginMs, h.MaxRoundMs)
	}
	s.SetDelay(1100 * time.Millisecond) // one request, past 1 s: the session is up, no allowance
	d.round(ctx, c)
	if h := d.Health(); h.Timeouts != 1 || !strings.Contains(h.LastError, "within 1s") {
		t.Fatalf("a round with a session: %+v, want it timed out at 1 s", h)
	}
}

// After an outage the CPU has restarted: the token the driver kept is
// dead, and the probe that finds the CPU again logs in again inside one
// round (denied read, ping, logout, login, ping, reads). It gets the login
// allowance, and its time is a login, not a round.
func TestDriverReloginAfterRestartGetsTheAllowance(t *testing.T) {
	s, url, cert := driverCPU(t)
	d := newDriver(t, url, cert, threeTags, WithScanRate(100*time.Millisecond))
	c := classOf(t, d, DefaultClass)
	ctx := context.Background()
	d.round(ctx, c)
	s.StopAnswering()
	d.round(ctx, c)
	d.round(ctx, c) // offline; the token is kept
	s.Answer()
	s.Expire() // the CPU restarted: tokens gone, a new ping ID
	s.SetDelay(250 * time.Millisecond)
	d.round(ctx, c) // six requests: 1.5 s, past the class's 1 s
	h := d.Health()
	if !h.Online || h.Timeouts != 0 {
		t.Fatalf("the probe after a restart: %+v, want it answered within the allowance", h)
	}
	if h.LastLoginMs < 1000 || h.MaxRoundMs >= 1000 {
		t.Fatalf("last login %.0f ms, max round %.0f ms: the re-login is a login", h.LastLoginMs, h.MaxRoundMs)
	}
}

// New never dials; Start twice runs one loop; with two classes and a slow
// CPU the requests still go one at a time.
func TestDriverOneRequestAtATime(t *testing.T) {
	s, url, cert := driverCPU(t)
	d := newDriver(t, url, cert, threeTags, WithScanRate(100*time.Millisecond), WithScanClass("slow", 200*time.Millisecond))
	time.Sleep(50 * time.Millisecond)
	if n := s.Conns(); n != 0 {
		t.Fatalf("New opened %d connections: it must never dial", n)
	}
	s.SetDelay(30 * time.Millisecond)
	d.Start(context.Background())
	d.Start(context.Background()) // a second Start is a no-op
	t.Cleanup(d.Stop)
	waitUntil(t, "both classes read a few times", func() bool { return d.Health().Polls >= 8 })
	if n := s.MaxInFlight(); n != 1 {
		t.Fatalf("%d requests in flight at once, want 1", n)
	}
}

// Above the 1 s floor a round waits twice its period: 1.4 s for a 700 ms
// class, so a 1.2 s answer is no timeout.
func TestDriverTimeoutAboveTheFloor(t *testing.T) {
	s, url, cert := driverCPU(t)
	d := newDriver(t, url, cert, threeTags, WithScanRate(700*time.Millisecond))
	c := classOf(t, d, DefaultClass)
	d.round(context.Background(), c) // log in
	s.SetDelay(1200 * time.Millisecond)
	d.round(context.Background(), c)
	if h := d.Health(); h.Timeouts != 0 || h.PollErrors != 0 {
		t.Fatalf("health %+v: a 1.2 s answer is within a 700 ms class's 1.4 s", h)
	}
}

// Inputs are ready once every class has had a round (the first scan sees
// every class's first values), or once the CPU is found not answering.
func TestDriverInputsReadyAfterEveryClass(t *testing.T) {
	s, url, cert := driverCPU(t)
	d := newDriver(t, url, cert, threeTags)
	ctx := context.Background()
	d.round(ctx, classOf(t, d, DefaultClass))
	if d.InputsReady() {
		t.Fatal("ready before the slow class's first round")
	}
	d.round(ctx, classOf(t, d, "slow"))
	if !d.InputsReady() {
		t.Fatal("not ready after every class's round")
	}
	s.StopAnswering()
	d2 := newDriver(t, url, cert, threeTags)
	fast := classOf(t, d2, DefaultClass)
	d2.round(ctx, fast)
	if d2.InputsReady() {
		t.Fatal("ready after one failed round of one class")
	}
	d2.round(ctx, fast)
	if !d2.InputsReady() {
		t.Fatal("not ready once the CPU is found not answering")
	}
}

// A refused login (a wrong password) is not retried every probe: one
// login, then the next try in 10 minutes, with the reason in Health.
func TestDriverRefusedLoginWaits(t *testing.T) {
	s, url, cert := driverCPU(t)
	clk := &clock{t: time.Unix(1_000_000, 0)}
	d, err := New(url, threeTags, WithAuth("naut", "wrong"), WithCertSHA256(cert), WithName("cpu1"),
		WithScanClass("slow", 2*time.Second), withClock(clk.now))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	c, _ := d.due()
	d.round(ctx, c)
	if n := s.LoginAttempts(); n != 1 {
		t.Fatalf("%d logins", n)
	}
	h := d.Health()
	if h.Online || !strings.Contains(h.LoginRefused, "check the password") || !strings.Contains(h.LoginRefused, "10m") || !d.InputsReady() {
		t.Fatalf("health %+v ready %v", h, d.InputsReady())
	}
	if _, at := d.due(); at.Sub(clk.now()) != loginRetry {
		t.Fatalf("next try in %v, want %v", at.Sub(clk.now()), loginRetry)
	}
	if v := values(t, d); v["cpu1__Online"] != false {
		t.Fatalf("values %v", v)
	}
	// The 10-minute try fails on the network instead: the next is still
	// 10 minutes away, not the outage backoff's 1 s.
	clk.add(loginRetry)
	s.StopAnswering()
	c, _ = d.due()
	d.round(ctx, c)
	if _, at := d.due(); at.Sub(clk.now()) != loginRetry {
		t.Fatalf("after a network failure: next try in %v, want %v", at.Sub(clk.now()), loginRetry)
	}
}

// A stopped driver can be started again.
func TestDriverRestartsAfterStop(t *testing.T) {
	_, url, cert := driverCPU(t)
	d := newDriver(t, url, cert, threeTags)
	d.Start(context.Background())
	waitUntil(t, "a round", func() bool { return d.Health().Polls > 0 })
	d.Stop()
	n := d.Health().Polls
	d.Start(context.Background())
	t.Cleanup(d.Stop)
	waitUntil(t, "a round after the restart", func() bool { return d.Health().Polls > n })
}

// A mode read that fails for another reason than a permission (busy, a
// firmware without the method) holds the last mode and does not blame
// read_diagnostics.
func TestDriverModeReadOtherErrorHolds(t *testing.T) {
	s, url, cert := driverCPU(t)
	d := newDriver(t, url, cert, threeTags)
	c := classOf(t, d, DefaultClass)
	d.round(context.Background(), c)
	s.Methods = []string{"Api.Login", "Api.Logout", "Api.Ping", "PlcProgram.Read"} // Plc.ReadOperatingMode: method not found
	d.round(context.Background(), c)
	h := d.Health()
	if !h.Run || strings.Contains(h.RunError, "read_diagnostics") || !strings.Contains(h.RunError, "holds its last value") {
		t.Fatalf("health %+v", h)
	}
}

func TestDriverRefusesAmbiguousClassesAndCompanionNames(t *testing.T) {
	cert := strings.Repeat("ab", 32)
	_, err := New("192.0.2.10", threeTags, WithAuth("u", "p"), WithCertSHA256(cert), WithScanClass("slow", time.Second),
		WithScanClass("a", time.Second), WithScanClass("b", time.Second), WithTagClass("b", "L*"), WithTagClass("a", "Lev*"))
	if err == nil || !strings.Contains(err.Error(), "tag Level matches the tag-classes of both a and b") {
		t.Fatalf("ambiguous: %v", err)
	}
	m := Manifest{Tags: []Tag{{Name: "plc__Run", Symbol: `"T".r`, Type: "BOOL"}}}
	_, err = New("192.0.2.10", m, WithAuth("u", "p"), WithCertSHA256(cert), WithName("plc"))
	if err == nil || !strings.Contains(err.Error(), "name of the driver's own companion") {
		t.Fatalf("companion name: %v", err)
	}
}

// A tag-table read costs several times a data block member's (#1500 PR4
// ramp), and a binding of unknown area is priced as the dearer kind: a
// hand-written manifest without area: still loads, with the conservative
// floor.
func TestDriverFloorPricesByArea(t *testing.T) {
	if got := RoundEstimate(10, 0); got != 2500*time.Microsecond+11*310*time.Microsecond {
		t.Errorf("10 data block members: %v", got)
	}
	if got := RoundEstimate(0, 10); got != 2500*time.Microsecond+310*time.Microsecond+10*2*time.Millisecond {
		t.Errorf("10 tag-table tags: %v", got)
	}
	cert := strings.Repeat("ab", 32)
	tags := func(n int, area string) Manifest {
		var m Manifest
		for i := 0; i < n; i++ {
			m.Tags = append(m.Tags, Tag{Name: fmt.Sprintf("t%d", i), Symbol: fmt.Sprintf(`"t%d"`, i), Type: "INT", Area: area})
		}
		return m
	}
	build := func(m Manifest, rate time.Duration) error {
		_, err := New("192.0.2.10", m, WithAuth("u", "p"), WithCertSHA256(cert), WithScanRate(rate))
		return err
	}
	// 48 tags: a 98.8 ms round priced as tag-table tags, 17.7 ms as data
	// block members.
	for _, area := range []string{"", "I", "M", "PE"} {
		err := build(tags(48, area), 150*time.Millisecond)
		if err == nil || !strings.Contains(err.Error(), "needs at least 198ms") {
			t.Errorf("area %q at 150 ms: %v, want the tag-table floor", area, err)
		} else if strings.Contains(err.Error(), "give each data block member area: DB") != (area == "") {
			t.Errorf("area %q: the area: DB hint is for bindings without area only: %v", area, err)
		}
		if err := build(tags(48, area), 200*time.Millisecond); err != nil {
			t.Errorf("area %q at 200 ms: %v", area, err)
		}
	}
	for _, area := range []string{"DB", "db"} {
		if err := build(tags(48, area), 100*time.Millisecond); err != nil {
			t.Errorf("area %q at 100 ms: %v, want the data block price", area, err)
		}
	}
	// A manifest without area: decodes and validates.
	m, err := ParseManifest([]byte("tags:\n  - {name: A, symbol: '\"Start\"', type: BOOL}\n"))
	if err != nil || m.Validate() != nil || m.Tags[0].Area != "" {
		t.Fatalf("%+v %v", m, err)
	}
}
