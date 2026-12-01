package main

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/siemens/webapi"
	"github.com/joyautomation/nautilus/siemens/webapi/webapitest"
)

func TestJudgeCPU(t *testing.T) {
	if s := judgeCPU("run", "a", "a"); s != "" {
		t.Fatalf("RUN, buffer unchanged: %q", s)
	}
	if s := judgeCPU("RUN", "a", "a"); s != "" {
		t.Fatalf("the mode's case does not matter: %q", s)
	}
	if s := judgeCPU("stop", "a", "a"); !strings.Contains(s, "left RUN") {
		t.Fatalf("STOP: %q", s)
	}
	if s := judgeCPU("run", "a", "b"); !strings.Contains(s, "diagnostic buffer changed") {
		t.Fatalf("buffer changed: %q", s)
	}
}

func ms(n ...int) []time.Duration {
	out := make([]time.Duration, len(n))
	for i, v := range n {
		out[i] = time.Duration(v) * time.Millisecond
	}
	return out
}

func flat(v, n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = v
	}
	return out
}

func TestGrowing(t *testing.T) {
	period := 10 * time.Millisecond
	steady := ms(flat(5, 40)...)
	if s := growing(steady, period); s != "" {
		t.Fatalf("steady: %q", s)
	}
	// Tripled and past the period: growing.
	up := ms(append(flat(5, 20), flat(15, 20)...)...)
	if s := growing(up, period); s == "" {
		t.Fatal("rounds tripled past the period: not caught")
	}
	// Tripled but still inside the period: not a concern.
	inside := ms(append(flat(2, 20), flat(6, 20)...)...)
	if s := growing(inside, period); s != "" {
		t.Fatalf("still inside the period: %q", s)
	}
	// Past the period but not doubled: an overrun, which summarize reports, not stress.
	slow := ms(append(flat(9, 20), flat(12, 20)...)...)
	if s := growing(slow, period); s != "" {
		t.Fatalf("not doubled: %q", s)
	}
	// Too few rounds to judge.
	if s := growing(up[:39], period); s != "" {
		t.Fatalf("39 rounds: %q", s)
	}
}

func TestSummarizeOverrun(t *testing.T) {
	period := 10 * time.Millisecond
	ok := summarize(ms(append(flat(5, 96), flat(20, 4)...)...), period)
	if ok.verdict != verdictOK || ok.max != 20*time.Millisecond {
		t.Fatalf("4%% over: %+v", ok)
	}
	over := summarize(ms(append(flat(5, 90), flat(20, 10)...)...), period)
	if over.verdict != verdictOverrun {
		t.Fatalf("10%% over: %+v", over)
	}
}

func fakeCPU(t *testing.T) (*webapitest.Server, *webapi.Client) {
	t.Helper()
	s := webapitest.New()
	s.Users["web"] = webapitest.User{Password: "pw", Permissions: []string{"read_value", "read_diagnostics"}}
	s.Vars[`"Tags"`] = &webapitest.Var{Datatype: "struct"}
	s.Vars[`"Tags".Level`] = &webapitest.Var{Datatype: "real", Value: 1.5}
	s.Vars[`"Tags".Run`] = &webapitest.Var{Datatype: "bool", Value: true}
	s.Vars[`"Tags".Name`] = &webapitest.Var{Datatype: "string", Value: "x"}
	s.SetMode("run")
	url, pin := s.Start(t)
	c, err := webapi.New(url, webapi.Options{User: "web", Password: "pw", CertSHA256: pin})
	if err != nil {
		t.Fatal(err)
	}
	return s, c
}

// TestStepStopsOnStress: each sign of stress ends a step against the fake
// CPU, and a quiet CPU does not.
func TestStepStopsOnStress(t *testing.T) {
	ctx := context.Background()
	quiet := func(t *testing.T) (*webapitest.Server, *meter, *watcher) {
		s, c := fakeCPU(t)
		m := &meter{c: c}
		w := &watcher{m: m}
		if err := w.baseline(ctx); err != nil {
			t.Fatal(err)
		}
		return s, m, w
	}
	t.Run("quiet", func(t *testing.T) {
		_, c, w := quiet(t)
		syms, err := scalars(ctx, c.c, "Tags")
		if err != nil || len(syms) != 2 { // the STRING is not a bound type
			t.Fatalf("scalars: %v %v", syms, err)
		}
		st, stress := step(ctx, c, w, repeat(syms, 10), 5*time.Millisecond, 150*time.Millisecond, 20*time.Millisecond)
		if stress != "" || st.rounds == 0 {
			t.Fatalf("quiet CPU: %+v %q", st, stress)
		}
	})
	t.Run("diagnostic entry", func(t *testing.T) {
		s, c, w := quiet(t)
		go func() {
			time.Sleep(40 * time.Millisecond)
			s.AddDiag(webapitest.DiagEntry{Time: time.Now().UTC(), Incoming: true, TextList: 2, Text: 1, Short: "time error"})
		}()
		t0 := time.Now()
		_, stress := step(ctx, c, w, []string{`"Tags".Level`}, 5*time.Millisecond, 2*time.Second, 10*time.Millisecond)
		if !strings.Contains(stress, "diagnostic buffer changed") || !strings.Contains(stress, "time error") {
			t.Fatalf("stress = %q", stress)
		}
		if el := time.Since(t0); el > time.Second {
			t.Fatalf("stopped after %s: the watch must stop a step at once, not at its end", el)
		}
	})
	t.Run("left RUN", func(t *testing.T) {
		s, c, w := quiet(t)
		go func() {
			time.Sleep(40 * time.Millisecond)
			s.SetMode("stop")
		}()
		t0 := time.Now()
		_, stress := step(ctx, c, w, []string{`"Tags".Level`}, 5*time.Millisecond, 2*time.Second, 10*time.Millisecond)
		if !strings.Contains(stress, "left RUN") {
			t.Fatalf("stress = %q", stress)
		}
		if el := time.Since(t0); el > time.Second {
			t.Fatalf("stopped after %s: the watch must stop a step at once, not at its end", el)
		}
	})
	t.Run("read error", func(t *testing.T) {
		_, c, w := quiet(t)
		_, stress := step(ctx, c, w, []string{`"Tags".Level`, `"Tags".Gone`}, 5*time.Millisecond, 2*time.Second, 10*time.Millisecond)
		if !strings.Contains(stress, `"Tags".Gone`) {
			t.Fatalf("stress = %q", stress)
		}
	})
	t.Run("unreachable", func(t *testing.T) {
		s, c, w := quiet(t)
		s.StopAnswering()
		_, stress := step(ctx, c, w, []string{`"Tags".Level`}, 5*time.Millisecond, 2*time.Second, 10*time.Millisecond)
		if !strings.Contains(stress, "bulk read") {
			t.Fatalf("stress = %q", stress)
		}
	})
	t.Run("not in RUN at the start", func(t *testing.T) {
		s, c := fakeCPU(t)
		s.SetMode("stop")
		if err := (&watcher{m: &meter{c: c}}).baseline(ctx); err == nil || !strings.Contains(err.Error(), "not RUN") {
			t.Fatalf("baseline in STOP: %v", err)
		}
	})
}

// TestMeterLogsEveryCall: each call is a CSV row with its kind, the calls
// in flight (one: the tool never overlaps requests) and the token's age.
func TestMeterLogsEveryCall(t *testing.T) {
	ctx := context.Background()
	_, c := fakeCPU(t)
	var buf bytes.Buffer
	m := &meter{c: c, log: &buf, step: "10@100ms"}
	w := &watcher{m: m}
	if err := w.baseline(ctx); err != nil {
		t.Fatal(err)
	}
	if _, stress := step(ctx, m, w, []string{`"Tags".Level`}, 5*time.Millisecond, 60*time.Millisecond, 20*time.Millisecond); stress != "" {
		t.Fatal(stress)
	}
	rows := strings.Split(strings.TrimSpace(buf.String()), "\n")
	kinds := map[string]int{}
	for _, r := range rows {
		f := strings.Split(r, ",")
		if len(f) != 8 {
			t.Fatalf("row %q: %d fields", r, len(f))
		}
		kinds[f[2]]++
		if f[4] != "1" {
			t.Fatalf("row %q: in flight %s, want 1", r, f[4])
		}
		if f[2] == "read" && (f[1] != "10@100ms" || f[5] == "-1.0" || f[6] != "1") {
			t.Fatalf("read row %q: want the step, a token age and one login", r)
		}
	}
	if kinds["read"] == 0 || kinds["mode"] == 0 || kinds["diag"] == 0 {
		t.Fatalf("kinds logged: %v", kinds)
	}
}

// TestReadyWaitsForTheWebAPI: a step starts only once a mode read answers
// in RUN, and the wait has an end.
func TestReadyWaitsForTheWebAPI(t *testing.T) {
	ctx := context.Background()
	s, c := fakeCPU(t)
	w := &watcher{m: &meter{c: c}}
	s.SetMode("stop")
	go func() {
		time.Sleep(60 * time.Millisecond)
		s.SetMode("run")
	}()
	t0 := time.Now()
	if err := w.ready(ctx, time.Second, 10*time.Millisecond, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	if el := time.Since(t0); el < 50*time.Millisecond {
		t.Fatalf("ready after %s: it did not wait for RUN", el)
	}
	s.SetMode("stop")
	if err := w.ready(ctx, time.Second, 10*time.Millisecond, 100*time.Millisecond); err == nil || !strings.Contains(err.Error(), "not back to normal") {
		t.Fatalf("ready in STOP: %v", err)
	}
	s.SetMode("run")
	if err := w.ready(ctx, 0, 10*time.Millisecond, 50*time.Millisecond); err == nil {
		t.Fatal("a mode read slower than the limit must not count as ready")
	}
}

func rampFixture(t *testing.T) (*webapitest.Server, *meter, *watcher, *bytes.Buffer) {
	t.Helper()
	s, c := fakeCPU(t)
	var log bytes.Buffer
	m := &meter{c: c, log: &log}
	w := &watcher{m: m}
	if err := w.baseline(context.Background()); err != nil {
		t.Fatal(err)
	}
	return s, m, w, &log
}

// readSteps lists the steps that sent a bulk read, from the call log.
func readSteps(log string) map[string]bool {
	out := map[string]bool{}
	for _, r := range strings.Split(strings.TrimSpace(log), "\n") {
		if f := strings.Split(r, ","); len(f) == 8 && f[2] == "read" {
			out[f[1]] = true
		}
	}
	return out
}

var fastRamp = rampConfig{dwell: 60 * time.Millisecond, watch: 20 * time.Millisecond, ready: time.Second,
	readyEvery: 10 * time.Millisecond, readyMax: 100 * time.Millisecond, gapWatch: 20 * time.Millisecond}

// TestRampWaitsForANormalModeReadBeforeAStep: a CPU not in RUN at a step's
// start stops the run before the step sends a single read.
func TestRampWaitsForANormalModeReadBeforeAStep(t *testing.T) {
	s, m, w, log := rampFixture(t)
	s.SetMode("stop")
	stopped, err := ramp(context.Background(), m, w, []string{`"Tags".Level`}, []int{1}, []time.Duration{20 * time.Millisecond}, fastRamp, io.Discard)
	if err != nil || !strings.Contains(stopped, "not back to normal") {
		t.Fatalf("stopped %q, err %v", stopped, err)
	}
	if steps := readSteps(log.String()); len(steps) != 0 {
		t.Fatalf("reads sent with the CPU in STOP: %v", steps)
	}
}

// TestRampWatchesTheGap: the CPU leaving RUN between steps stops the run
// in the gap, and the next step never starts.
func TestRampWatchesTheGap(t *testing.T) {
	s, m, w, log := rampFixture(t)
	cfg := fastRamp
	cfg.gap = 400 * time.Millisecond
	go func() {
		time.Sleep(200 * time.Millisecond) // the first step (60 ms) is over; the gap runs
		s.SetMode("stop")
	}()
	stopped, err := ramp(context.Background(), m, w, []string{`"Tags".Level`}, []int{1}, []time.Duration{20 * time.Millisecond, 10 * time.Millisecond}, cfg, io.Discard)
	if err != nil || !strings.HasPrefix(stopped, "between steps:") || !strings.Contains(stopped, "left RUN") {
		t.Fatalf("stopped %q, err %v", stopped, err)
	}
	if steps := readSteps(log.String()); !steps["1@20ms"] || steps["1@10ms"] {
		t.Fatalf("steps that read: %v, want only the first", steps)
	}
}

// TestRampOverrunEndsTheTagCount: a period the reads cannot keep up with
// ends that tag count's ramp (no faster period is tried); the next count
// starts again at the slowest period.
func TestRampOverrunEndsTheTagCount(t *testing.T) {
	s, m, w, log := rampFixture(t)
	s.SetDelay(3 * time.Millisecond)
	cfg := fastRamp
	cfg.dwell = 2 * time.Second // hopeless() ends each step early
	t0 := time.Now()
	stopped, err := ramp(context.Background(), m, w, []string{`"Tags".Level`}, []int{1, 2}, []time.Duration{2 * time.Millisecond, time.Millisecond}, cfg, io.Discard)
	if err != nil || stopped != "" {
		t.Fatalf("stopped %q, err %v", stopped, err)
	}
	if el := time.Since(t0); el > 2*time.Second {
		t.Fatalf("the ramp took %s: a step that cannot keep up must end early, not poll back to back for its 2 s dwell", el)
	}
	steps := readSteps(log.String())
	if !steps["1@2ms"] || !steps["2@2ms"] || steps["1@1ms"] || steps["2@1ms"] {
		t.Fatalf("steps that read: %v, want 1@2ms and 2@2ms only", steps)
	}
}

// TestStepChecksTheCPUAtItsEnd: a change inside the last watch interval is
// still caught, by the check at the step's end.
func TestStepChecksTheCPUAtItsEnd(t *testing.T) {
	s, m, w, _ := rampFixture(t)
	go func() {
		time.Sleep(30 * time.Millisecond)
		s.AddDiag(webapitest.DiagEntry{Time: time.Now().UTC(), Incoming: true, TextList: 2, Text: 1, Short: "time error"})
	}()
	_, stress := step(context.Background(), m, w, []string{`"Tags".Level`}, 5*time.Millisecond, 100*time.Millisecond, 10*time.Second)
	if !strings.Contains(stress, "diagnostic buffer changed") {
		t.Fatalf("stress = %q", stress)
	}
}

// TestStepStopsOnOneSlowRound: one round over maxRound is stress.
func TestStepStopsOnOneSlowRound(t *testing.T) {
	s, m, w, _ := rampFixture(t)
	s.SetDelay(maxRound + 100*time.Millisecond)
	_, stress := step(context.Background(), m, w, []string{`"Tags".Level`}, 5*time.Millisecond, 3*time.Second, 10*time.Second)
	if !strings.Contains(stress, "one round took") {
		t.Fatalf("stress = %q", stress)
	}
}

// TestStepStopsOnGrowingRounds: rounds that settle at several times their
// start, past the period, stop the step.
func TestStepStopsOnGrowingRounds(t *testing.T) {
	s, m, w, _ := rampFixture(t)
	go func() {
		time.Sleep(150 * time.Millisecond)
		s.SetDelay(15 * time.Millisecond)
	}()
	_, stress := step(context.Background(), m, w, []string{`"Tags".Level`}, 5*time.Millisecond, 5*time.Second, 10*time.Second)
	if !strings.Contains(stress, "keep growing") {
		t.Fatalf("stress = %q", stress)
	}
}

func TestTooSlowAndHopeless(t *testing.T) {
	if tooSlow(maxRound) != "" || tooSlow(maxRound+time.Millisecond) == "" {
		t.Fatal("tooSlow's bound")
	}
	p := 10 * time.Millisecond
	if hopeless(ms(flat(20, 19)...), p) {
		t.Fatal("judged before growWindow rounds")
	}
	if hopeless(ms(append(flat(5, 10), flat(20, 10)...)...), p) {
		t.Fatal("half over is not more than half")
	}
	if !hopeless(ms(append(flat(5, 9), flat(20, 11)...)...), p) {
		t.Fatal("11 of 20 over")
	}
}

// TestRampStopsAtTheFirstStress: a sign of stress in a step ends the run;
// no later step sends a read (a failed read does not persist, so the next
// step's pre-check would not catch it).
func TestRampStopsAtTheFirstStress(t *testing.T) {
	_, m, w, log := rampFixture(t)
	stopped, err := ramp(context.Background(), m, w, []string{`"Tags".Level`, `"Tags".Gone`}, []int{2}, []time.Duration{20 * time.Millisecond, 10 * time.Millisecond}, fastRamp, io.Discard)
	if err != nil || !strings.Contains(stopped, `"Tags".Gone`) {
		t.Fatalf("stopped %q, err %v", stopped, err)
	}
	if steps := readSteps(log.String()); !steps["2@20ms"] || steps["2@10ms"] {
		t.Fatalf("steps that read: %v, want only the first", steps)
	}
}
