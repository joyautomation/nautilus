package main

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// The rules that stop the ramp, apart from Web API errors (step stops on
// the first one). Kept pure so they are tested without a CPU.

// judgeCPU is the CPU's own signs of stress: it left RUN, or its
// diagnostic buffer changed since the ramp began (a cycle-time overrun or
// time error is logged there; so is anything else, and anything new
// during a ramp is reason enough to stop and look).
func judgeCPU(mode, diagAtStart, diagNow string) string {
	if !strings.EqualFold(mode, "run") {
		return fmt.Sprintf("the CPU left RUN (mode %s)", mode)
	}
	if diagNow != diagAtStart {
		return fmt.Sprintf("the diagnostic buffer changed (last modified %s, was %s)", diagNow, diagAtStart)
	}
	return ""
}

// growWindow is the rounds each half of the growth test compares.
const growWindow = 20

// growing says the round times keep rising instead of settling: the median
// of the last growWindow rounds is more than twice the median of the
// step's first growWindow rounds, and above the period (a round that still
// fits its period is not a concern, however it moves).
func growing(rounds []time.Duration, period time.Duration) string {
	if len(rounds) < 2*growWindow {
		return ""
	}
	first := median(rounds[:growWindow])
	last := median(rounds[len(rounds)-growWindow:])
	if last > 2*first && last > period {
		return fmt.Sprintf("round times keep growing: median %s over the last %d rounds, %s over the first %d", last, growWindow, first, growWindow)
	}
	return ""
}

// maxRound is the slowest single round that is not a sign of stress. On a
// 1510SP (FW 3.1) a bulk read of 10 symbols took about 5.5 ms, with
// outliers near 190 ms.
const maxRound = time.Second

// tooSlow says one round took longer than maxRound.
func tooSlow(d time.Duration) string {
	if d > maxRound {
		return fmt.Sprintf("one round took %s (more than %s)", d.Round(time.Millisecond), maxRound)
	}
	return ""
}

// hopeless says a step cannot keep up with its period: after growWindow
// rounds, more than half were longer than the period. The step ends
// early, as an overrun, instead of polling back to back for its dwell.
func hopeless(rounds []time.Duration, period time.Duration) bool {
	if len(rounds) < growWindow {
		return false
	}
	over := 0
	for _, r := range rounds {
		if r > period {
			over++
		}
	}
	return over*2 > len(rounds)
}

const (
	verdictOK      = "ok"
	verdictOverrun = "overrun"
)

// overrunShare is the share of rounds longer than their period at which a
// step cannot meet its period.
const overrunShare = 0.05

type stats struct {
	rounds        int
	p50, p95, max time.Duration
	overrun       float64
	verdict       string
}

func summarize(rounds []time.Duration, period time.Duration) stats {
	s := stats{rounds: len(rounds), verdict: verdictOK}
	if len(rounds) == 0 {
		return s
	}
	sorted := append([]time.Duration(nil), rounds...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	s.p50 = sorted[len(sorted)/2]
	s.p95 = sorted[(len(sorted)*95)/100]
	s.max = sorted[len(sorted)-1]
	over := 0
	for _, r := range rounds {
		if r > period {
			over++
		}
	}
	s.overrun = float64(over) / float64(len(rounds))
	if s.overrun > overrunShare {
		s.verdict = verdictOverrun
	}
	return s
}

func (s stats) line(n int, period time.Duration) string {
	r := func(d time.Duration) string { return d.Round(100 * time.Microsecond).String() }
	return fmt.Sprintf("%-5d %-8s %-7d %-8s %-8s %-8s %5.1f%%   %s", n, period, s.rounds, r(s.p50), r(s.p95), r(s.max), 100*s.overrun, s.verdict)
}

func median(ds []time.Duration) time.Duration {
	s := append([]time.Duration(nil), ds...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	return s[len(s)/2]
}
