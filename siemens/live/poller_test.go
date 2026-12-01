package live

import (
	"context"
	"math"
	"testing"
	"time"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/siemens/webapi"
	"github.com/joyautomation/nautilus/siemens/webapi/webapitest"
)

func cpu(t *testing.T) (*webapitest.Server, *webapi.Client) {
	t.Helper()
	s := webapitest.New()
	s.Users["naut"] = webapitest.User{Password: "pw", Permissions: []string{"read_value", "write_value"}}
	s.Vars[`"Tags"`] = &webapitest.Var{Datatype: "struct"}
	s.Vars[`"Tags".Level`] = &webapitest.Var{Datatype: "real", Value: 12.5}
	s.Vars[`"Tags".Speed`] = &webapitest.Var{Datatype: "int", Value: 3}
	url, pin := s.Start(t)
	c, err := webapi.New(url, webapi.Options{User: "naut", Password: "pw", CertSHA256: pin})
	if err != nil {
		t.Fatal(err)
	}
	return s, c
}

// InputsReady (io.InputsReadier, #786): false until the first poll is over,
// merged or failed; sticky.

var readyPoints = []Point{{Name: "Level", Symbol: `"Tags".Level`, Type: "REAL"}}

func TestInputsReadyAfterTheFirstPollThenSticky(t *testing.T) {
	s, c := cpu(t)
	d := NewPoller(c, readyPoints, time.Second)
	if d.InputsReady() {
		t.Fatal("ready before the first poll")
	}
	d.PollOnce(context.Background())
	if !d.InputsReady() {
		t.Fatal("not ready after the first poll")
	}
	if v, err := d.ReadInputs(); err != nil || v["Level"] != 12.5 {
		t.Fatalf("ready before the first poll was delivered: %v %v", v, err)
	}
	s.StopAnswering()
	d.PollOnce(context.Background())
	if d.Health().Connected {
		t.Fatal("the later poll did not fail")
	}
	if !d.InputsReady() {
		t.Fatal("InputsReady went false after a later failed poll")
	}
}

func TestInputsReadyAfterAFailedFirstPoll(t *testing.T) {
	s := webapitest.New()
	s.Users["naut"] = webapitest.User{Password: "pw", Permissions: []string{"read_value"}}
	s.Vars[`"Tags".Level`] = &webapitest.Var{Datatype: "real", Value: 1.0}
	url, pin := s.Start(t)
	c, err := webapi.New(url, webapi.Options{User: "naut", Password: "wrong", CertSHA256: pin})
	if err != nil {
		t.Fatal(err)
	}
	d := NewPoller(c, readyPoints, time.Second)
	if d.InputsReady() {
		t.Fatal("ready before the first poll")
	}
	d.PollOnce(context.Background())
	if d.Health().Connected {
		t.Fatal("the poll should have failed (wrong password)")
	}
	if !d.InputsReady() {
		t.Fatal("a failed first poll must count")
	}
	// #1502: a failed first poll is still not a read error.
	if v, err := d.ReadInputs(); err != nil || len(v) != 0 {
		t.Fatalf("after a failed first poll: %v %v, want nothing and no error", v, err)
	}
	if q := d.Quality(); q["Level"] != nio.NotConnected {
		t.Fatalf("after a failed first poll: quality %v, want NotConnected", q)
	}
}

func TestInputsReadyWithNoPoints(t *testing.T) {
	_, c := cpu(t)
	if !NewPoller(c, nil, time.Second).InputsReady() {
		t.Fatal("a poller with no points must be ready at once")
	}
}

func TestReadInputsBeforeTheFirstPollNeverFails(t *testing.T) {
	_, c := cpu(t)
	d := NewPoller(c, []Point{{Name: "Level", Symbol: `"Tags".Level`, Type: "REAL"}, {Name: "Speed", Symbol: `"Tags".Speed`, Type: "INT"}}, time.Second)
	// #1502: before the first read nothing is delivered and nothing
	// fails; every tag is NotConnected. An error here froze every other
	// driver's inputs in a drivers: set until the CPU answered once.
	if v, err := d.ReadInputs(); err != nil || len(v) != 0 {
		t.Fatalf("before the first poll: %v %v, want nothing and no error", v, err)
	}
	if q := d.Quality(); q["Level"] != nio.NotConnected || q["Speed"] != nio.NotConnected {
		t.Fatalf("before the first poll: quality %v, want NotConnected", q)
	}
	d.PollOnce(context.Background())
	v, err := d.ReadInputs()
	if err != nil || v["Level"] != 12.5 {
		t.Fatalf("%v %v", v, err)
	}
	// An integer tag holds an int64 in the store, as the runtime's own
	// INT tags do, not a float64 that happens to be whole.
	if n, ok := v["Speed"].(int64); !ok || n != 3 {
		t.Fatalf("Speed = %#v, want int64(3)", v["Speed"])
	}
}

func TestConvertWrite(t *testing.T) {
	for _, c := range []struct {
		typ  string
		in   any
		want any
		bad  bool
	}{
		{"BOOL", true, true, false}, {"BOOL", 1.0, nil, true},
		{"REAL", 2.0, 2.0, false}, {"REAL", "2", nil, true},
		{"INT", 32767.0, int64(32767), false}, {"INT", 32768.0, nil, true}, {"INT", -32769.0, nil, true},
		{"USINT", -1.0, nil, true}, {"UDINT", 4294967295.0, int64(4294967295), false},
		{"LINT", 1e15, int64(1e15), false}, {"LINT", 1e17, nil, true}, {"ULINT", -1.0, nil, true},
		{"DINT", 1.5, nil, true},
		{"REAL", math.NaN(), nil, true}, {"LREAL", math.Inf(1), nil, true},
		{"REAL", 1e39, nil, true}, {"REAL", -1e39, nil, true}, {"LREAL", 1e39, 1e39, false},
	} {
		got, err := ConvertWrite(c.typ, c.in)
		if c.bad != (err != nil) || (!c.bad && got != c.want) {
			t.Errorf("ConvertWrite(%s, %v) = %v %v", c.typ, c.in, got, err)
		}
	}
}

func TestNeverReadIsNotConnected(t *testing.T) {
	_, c := cpu(t)
	d := NewPoller(c, []Point{
		{Name: "Level", Symbol: `"Tags".Level`, Type: "REAL"},
		{Name: "Gone", Symbol: `"Tags".Gone`, Type: "INT"},
	}, time.Second)
	if q := d.Quality(); q["Level"] != nio.NotConnected || q["Gone"] != nio.NotConnected {
		t.Fatalf("before any read: %v", q)
	}
	d.PollOnce(context.Background())
	if q := d.Quality(); q["Gone"] != nio.NotConnected || q["Level"] != nio.Good && len(q) != 1 {
		t.Fatalf("after a read: %v", q)
	}
	if _, said := d.Quality()["Level"]; said {
		t.Fatal("a good tag is not reported")
	}
}

// TestFailedPollsBackOff: a CPU that refuses the login (it restarted with
// other users, say) is not asked again on every poll.
func TestFailedPollsBackOff(t *testing.T) {
	s := webapitest.New()
	s.Users["naut"] = webapitest.User{Password: "pw", Permissions: []string{"read_value"}}
	s.Vars[`"Tags"`] = &webapitest.Var{Datatype: "struct"}
	s.Vars[`"Tags".Level`] = &webapitest.Var{Datatype: "real", Value: 1.0}
	url, pin := s.Start(t)
	c, err := webapi.New(url, webapi.Options{User: "naut", Password: "wrong", CertSHA256: pin})
	if err != nil {
		t.Fatal(err)
	}
	d := NewPoller(c, []Point{{Name: "Level", Symbol: `"Tags".Level`, Type: "REAL"}}, 2*time.Millisecond)
	d.BackoffMin, d.BackoffMax = 20*time.Millisecond, 80*time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	d.Run(ctx)
	// Without backoff: ~250 polls, each a login. With it: 20, 40, 80, 80, …
	if n := s.LoginAttempts(); n < 3 || n > 12 {
		t.Fatalf("login attempts in 500 ms = %d, want a handful (backed off)", n)
	}
	// And the backoff resets once the CPU answers again.
	s.SetUser("naut", webapitest.User{Password: "wrong", Permissions: []string{"read_value"}})
	ctx2, cancel2 := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel2()
	d.Run(ctx2)
	if v, err := d.ReadInputs(); err != nil || v["Level"] != 1.0 {
		t.Fatalf("after the CPU accepts the login: %v %v", v, err)
	}
}

// TestBackoffRestartsAfterARecovery: the wait after a failed poll doubles,
// and a successful poll resets it, so the next failure waits the minimum
// again rather than the last (long) backoff.
func TestBackoffRestartsAfterARecovery(t *testing.T) {
	s, c := cpu(t)
	d := NewPoller(c, []Point{{Name: "Level", Symbol: `"Tags".Level`, Type: "REAL"}}, time.Second)
	d.BackoffMin, d.BackoffMax = time.Second, 8*time.Second
	now := time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)
	d.now = func() time.Time { return now }
	refuse := func() {
		s.SetUser("naut", webapitest.User{Password: "changed", Permissions: []string{"read_value"}})
		s.Expire() // the CPU restarted: the client must log in again, and cannot
	}
	refuse()
	d.PollOnce(context.Background())
	d.PollOnce(context.Background())
	if d.backoff != 2*time.Second {
		t.Fatalf("after two failures backoff = %s, want 2s", d.backoff)
	}
	s.SetUser("naut", webapitest.User{Password: "pw", Permissions: []string{"read_value"}})
	d.PollOnce(context.Background())
	if !d.due() {
		t.Fatal("a successful poll must clear the wait")
	}
	refuse()
	d.PollOnce(context.Background())
	if d.backoff != time.Second || d.nextTry != now.Add(time.Second) {
		t.Fatalf("the first failure after a recovery waits %s (until %s), want the 1s minimum", d.backoff, d.nextTry)
	}
}

// TestBackoffIsCapped: repeated failures double the wait up to BackoffMax
// and no further.
func TestBackoffIsCapped(t *testing.T) {
	s, c := cpu(t)
	d := NewPoller(c, []Point{{Name: "Level", Symbol: `"Tags".Level`, Type: "REAL"}}, time.Second)
	// 3 s doubles past the 8 s cap (3, 6, 12): the cap must clamp it.
	d.BackoffMin, d.BackoffMax = 3*time.Second, 8*time.Second
	now := time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)
	d.now = func() time.Time { return now }
	s.StopAnswering()
	want := []time.Duration{3, 6, 8, 8, 8}
	for i, w := range want {
		d.PollOnce(context.Background())
		if d.backoff != w*time.Second {
			t.Fatalf("failure %d: backoff %s, want %s", i+1, d.backoff, w*time.Second)
		}
	}
}

// TestTimeLiterals: a TIME the CPU sends as an IEC literal reads as
// milliseconds, as naut run shows a TIME.
func TestTimeLiterals(t *testing.T) {
	for in, want := range map[string]int64{"T#2s": 2000, "t#1m_30s_5ms": 90005, "TIME#-1h": -3600000, "T#1d2h": 93600000, "T#250MS": 250} {
		if got, ok := timeLiteralMs(in); !ok || got != want {
			t.Errorf("timeLiteralMs(%q) = %d %v, want %d", in, got, ok, want)
		}
	}
	for _, in := range []string{"2s", "T#", "T#5x", "T#s"} {
		if _, ok := timeLiteralMs(in); ok {
			t.Errorf("timeLiteralMs(%q) accepted", in)
		}
	}
	if v, err := decodeTime([]byte(`"T#2s"`)); err != nil || v != int64(2000) {
		t.Errorf("decodeTime string: %v %v", v, err)
	}
}
