package ir

import (
	"fmt"
	"time"
)

// WallClock is an optional Host extension: the runtime's clock as a
// calendar instant, in the zone it should be read in. The production
// runtime answers the machine's local time; a runtime on a virtual clock
// (naut test) answers that clock, in UTC, so a test that reads the
// calendar is the same on every machine. A host without it is read from
// NowMs in the process's local zone.
type WallClock interface {
	Now() time.Time
}

// WallClockSetter is the optional Host extension SET_CLOCK needs: set the
// calendar LOCAL_TIME reads. It moves the wall clock the programs see, not
// the monotonic one the timers count from, and it does not outlive the
// process. A host without it cannot set the clock, and SET_CLOCK says so.
type WallClockSetter interface {
	SetWallClock(t time.Time) error
}

func init() { registerLocalTime(); registerSetClock() }

// ─── LOCAL_TIME: the calendar, now ─────────────────────────────────
//
// Outputs: YEAR, MONTH (1–12), DAY (1–31), HOUR (0–23), MINUTE, SECOND,
// MILLISECOND — the names of IEC 61131-3's SPLIT_DT outputs. Each call
// reads the clock once, so the seven are one instant.

var localTimeOutputs = []string{"YEAR", "MONTH", "DAY", "HOUR", "MINUTE", "SECOND", "MILLISECOND"}

func registerLocalTime() {
	outs := make([]FBSlot, len(localTimeOutputs))
	for i, n := range localTimeOutputs {
		outs[i] = FBSlot{Name: n, Type: IntT}
	}
	RegisterFB(&FBDef{
		Name:    "LOCAL_TIME",
		Outputs: outs,
		Step: func(inst *FBInstance, ctx FBStepCtx) error {
			var now time.Time
			if wc, ok := ctx.Host.(WallClock); ok {
				now = wc.Now()
			} else {
				now = time.UnixMilli(ctx.NowMs)
			}
			inst.Slots[0] = IntVal(int64(now.Year()))
			inst.Slots[1] = IntVal(int64(now.Month()))
			inst.Slots[2] = IntVal(int64(now.Day()))
			inst.Slots[3] = IntVal(int64(now.Hour()))
			inst.Slots[4] = IntVal(int64(now.Minute()))
			inst.Slots[5] = IntVal(int64(now.Second()))
			inst.Slots[6] = IntVal(int64(now.Nanosecond() / int(time.Millisecond)))
			return nil
		},
	})
}

// ─── SET_CLOCK: set the calendar ───────────────────────────────────
//
// While LEVEL is true, each scan sets the wall clock to the local calendar
// time named by the seven inputs, as Logix SSV(WallClockTime,,
// LocalDateTime,…) does every scan its rung is true. ERR is true while the
// inputs are not a date (the clock is then left alone).

var setClockInputs = []string{"YEAR", "MONTH", "DAY", "HOUR", "MINUTE", "SECOND", "MICROSECOND"}

// ValidClockFields builds the instant seven calendar fields name, in loc,
// or reports that they are not a date. Measured on the Echo Logix
// controller (SSV, 2026-12, one SSV per scan, 40 s apart, bracketed by
// controls that landed): month 0 or 13, day 0 or 32, Feb 30, Apr 31, hour
// 24, minute or second 60, microsecond 1e6, a negative value in any field,
// and the years 1969, 1901 and 1900 are all ignored (clock unchanged, the
// controller stays in Run). 1970-03-04 through 2068-12-23 land; 2068-12-24
// to 2068-12-30 were not tried, 2068-12-31 and later are ignored. This
// runtime stops at the last day measured to land (2068-12-23) and starts at
// 1970-01-01 (1970-01-01 itself unmeasured).
//
// Echo applies no DST shift (a local time that does not exist in the zone
// reads back as set). A nautilus host does have a zone, so a local time
// that does not exist there is ignored, not shifted, and an ambiguous one
// (the clock repeats an hour) takes its first occurrence.
func ValidClockFields(loc *time.Location, f [7]int64) (time.Time, bool) {
	y, mo, d, h, mi, s, us := f[0], f[1], f[2], f[3], f[4], f[5], f[6]
	if y < 1970 || y > 2068 || mo < 1 || mo > 12 || d < 1 || d > 31 || h < 0 || h > 23 || mi < 0 || mi > 59 || s < 0 || s > 59 || us < 0 || us > 999999 {
		return time.Time{}, false
	}
	t := time.Date(int(y), time.Month(mo), int(d), int(h), int(mi), int(s), int(us)*1000, loc)
	same := func(t time.Time) bool {
		return int64(t.Year()) == y && int64(t.Month()) == mo && int64(t.Day()) == d && int64(t.Hour()) == h && int64(t.Minute()) == mi && int64(t.Second()) == s
	}
	if !same(t) {
		return time.Time{}, false // Feb 30, or a local time the zone skips
	}
	if e := t.Add(-time.Hour); same(e) {
		t = e // the clock repeats this time: the first occurrence
	}
	if t.After(time.Date(2068, 12, 23, 23, 59, 59, 999999000, loc)) {
		return time.Time{}, false
	}
	return t, true
}

func registerSetClock() {
	ins := []FBSlot{{Name: "LEVEL", Type: BoolT}}
	for _, n := range setClockInputs {
		ins = append(ins, FBSlot{Name: n, Type: IntT})
	}
	RegisterFB(&FBDef{
		Name:    "SET_CLOCK",
		Inputs:  ins,
		Outputs: []FBSlot{{Name: "ERR", Type: BoolT}},
		Step: func(inst *FBInstance, ctx FBStepCtx) error {
			if !inst.Slots[0].B {
				inst.Slots[8] = BoolVal(false)
				return nil
			}
			ws, ok := ctx.Host.(WallClockSetter)
			if !ok {
				return fmt.Errorf("SET_CLOCK: this runtime cannot set the clock")
			}
			loc := time.Local
			if wc, ok := ctx.Host.(WallClock); ok {
				loc = wc.Now().Location()
			}
			var f [7]int64
			for i := range f {
				f[i] = inst.Slots[1+i].I
			}
			t, valid := ValidClockFields(loc, f)
			inst.Slots[8] = BoolVal(!valid)
			if !valid {
				return nil
			}
			return ws.SetWallClock(t)
		},
	})
}
