package modbus

import (
	"strings"
	"testing"
	"time"
)

func twoOnOne(a, b Source, tags ...TagBinding) *Driver {
	d, err := New(Manifest{Sources: []Source{a, b}, Tags: append([]TagBinding{polled(a.ID), polled(b.ID)}, tags...)})
	if err != nil {
		panic(err)
	}
	return d
}

// Sources on one host:port that set different retry bounds are named, with
// both values: the link retries on the smaller.
func TestWarningsRetryBoundsDifferAcrossALink(t *testing.T) {
	a := unitSource("A", "plc.example:502", 1, time.Second)
	b := unitSource("B", "PLC.example:502", 2, time.Second) // host is not case-sensitive
	a.RetryMin, a.RetryMax = 500*time.Millisecond, 10*time.Second
	b.RetryMin, b.RetryMax = 2*time.Second, 10*time.Second
	got := strings.Join(twoOnOne(a, b).Warnings(), "\n")
	for _, want := range []string{"A (retrymin 500ms)", "B (retrymin 2s)"} {
		if !strings.Contains(got, want) {
			t.Errorf("warnings lack %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "retrymax") {
		t.Errorf("equal retrymax warned:\n%s", got)
	}
	b.RetryMin = a.RetryMin
	if w := twoOnOne(a, b).Warnings(); len(w) != 0 {
		t.Errorf("agreeing sources warned: %v", w)
	}
	c := unitSource("B", "other.example:502", 2, time.Second) // another host: its own link
	c.RetryMin, c.RetryMax = 2*time.Second, 10*time.Second
	if w := twoOnOne(a, c).Warnings(); len(w) != 0 {
		t.Errorf("sources on different hosts warned: %v", w)
	}
}

// A rewrite that comes round faster than a neighbour's timeout can wait
// that long behind its unanswered request.
func TestWarningsRewriteFasterThanANeighboursTimeout(t *testing.T) {
	a := unitSource("A", "plc.example:502", 1, time.Second)
	b := unitSource("B", "plc.example:502", 2, 5*time.Second)
	rw := TagBinding{Name: "KA", Source: "A", Table: TableHolding, Address: 9, Format: "uint16", Writable: true, WriteOnly: true, Rewrite: 2 * time.Second}
	got := strings.Join(twoOnOne(a, b, rw).Warnings(), "\n")
	if !strings.Contains(got, "tag KA rewrites every 2s") || !strings.Contains(got, "source B's request timeout of 5s") {
		t.Errorf("no rewrite warning:\n%s", got)
	}
	rw.Rewrite = 10 * time.Second
	if w := twoOnOne(a, b, rw).Warnings(); len(w) != 0 {
		t.Errorf("a slow rewrite warned: %v", w)
	}
}

// NeighbourTimeouts is the largest timeout among the other sources of a
// link, and nothing for a source alone on its host.
func TestNeighbourTimeouts(t *testing.T) {
	a := unitSource("A", "plc.example:502", 1, time.Second)
	b := unitSource("B", "plc.example:502", 2, 5*time.Second)
	n := twoOnOne(a, b).NeighbourTimeouts()
	if n["A"] != 5*time.Second || n["B"] != time.Second {
		t.Errorf("neighbour timeouts %v", n)
	}
	c := unitSource("B", "elsewhere:502", 2, 5*time.Second)
	if n := twoOnOne(a, c).NeighbourTimeouts(); len(n) != 0 {
		t.Errorf("sources on two hosts have neighbours: %v", n)
	}
}
