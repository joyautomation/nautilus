package runtime

import (
	"testing"
	"time"
)

type frozenClock struct{ t time.Time }

func (c frozenClock) Now() time.Time { return c.t }

// SET_CLOCK moves the calendar LOCAL_TIME reads, not the millisecond base
// the timers count from; an invalid date leaves it alone and raises ERR (#1844).
func TestSetClockMovesTheCalendarOnly(t *testing.T) {
	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	r, err := New(Options{
		Program: `PROGRAM Main
VAR_EXTERNAL Go : BOOL; Mo : DINT; Year : DINT; Mon : DINT; Bad : BOOL; Ms : LINT; END_VAR
VAR sc : SET_CLOCK; wall : LOCAL_TIME; END_VAR
sc(LEVEL := Go, YEAR := 2027, MONTH := Mo, DAY := 4, HOUR := 5, MINUTE := 6, SECOND := 7, MICROSECOND := 8);
wall();
Year := wall.YEAR; Mon := wall.MONTH; Bad := sc.ERR;
END_PROGRAM`,
		Seed:  map[string]any{"Go": false, "Mo": int64(3), "Year": int64(0), "Mon": int64(0), "Bad": false, "Ms": int64(0)},
		Clock: frozenClock{base},
	})
	if err != nil {
		t.Fatal(err)
	}
	r.Scan()
	if got := r.Tags().Snapshot()["Year"].I; got != 2026 {
		t.Fatalf("level low: year %d, want 2026", got)
	}
	ms := r.Tags().NowMs()
	r.Tags().Set("Go", true)
	r.Scan()
	r.Scan()
	s := r.Tags().Snapshot()
	if s["Year"].I != 2027 || s["Mon"].I != 3 || s["Bad"].B {
		t.Fatalf("after SET_CLOCK: year %d month %d err %v", s["Year"].I, s["Mon"].I, s["Bad"].B)
	}
	if r.Tags().NowMs() != ms {
		t.Errorf("the timers' millisecond base moved")
	}
	r.Tags().Set("Mo", int64(13))
	r.Scan()
	s = r.Tags().Snapshot()
	if !s["Bad"].B || s["Mon"].I != 3 {
		t.Errorf("month 13: err %v month %d, want err and the clock unchanged", s["Bad"].B, s["Mon"].I)
	}
}
