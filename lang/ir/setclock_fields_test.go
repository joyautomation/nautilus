package ir

import (
	"testing"
	"time"
)

// ValidClockFields accepts what Logix's SSV(WallClockTime,,LocalDateTime,…)
// accepts and ignores the rest: the invalid list is what the Echo
// controller ignored (clock unchanged, no fault), field by field (#1844).
func TestValidClockFields(t *testing.T) {
	zone, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Skip("no tz database")
	}
	ok := [7]int64{2027, 3, 4, 5, 6, 7, 8}
	with := func(i int, v int64) [7]int64 { f := ok; f[i] = v; return f }
	date := func(y, mo, d int64) [7]int64 { f := ok; f[0], f[1], f[2] = y, mo, d; return f }
	invalid := map[string][7]int64{
		"month 0": with(1, 0), "month 13": with(1, 13), "Feb 30": date(2027, 2, 30),
		"day 0": with(2, 0), "day 32": with(2, 32), "Apr 31": date(2027, 4, 31),
		"hour 24": with(3, 24), "minute 60": with(4, 60), "second 60": with(5, 60),
		"usec 1000000":   with(6, 1000000),
		"negative month": with(1, -1), "negative day": with(2, -1), "negative hour": with(3, -1),
		"negative minute": with(4, -1), "negative second": with(5, -1), "negative usec": with(6, -1),
		"year 1969": with(0, 1969), "year 1901": with(0, 1901), "year 2200": with(0, 2200),
		"year 2069": with(0, 2069), "2068-12-31": date(2068, 12, 31), "2068-12-24": date(2068, 12, 24),
		"nonexistent local time": {2026, 3, 8, 2, 30, 0, 0},
		"2023 is no leap year":   date(2023, 2, 29), "2100 is no leap year": date(2100, 2, 29),
	}
	for name, f := range invalid {
		if _, valid := ValidClockFields(zone, f); valid {
			t.Errorf("%s: accepted, Logix ignores it", name)
		}
	}
	valid := map[string][7]int64{
		"ordinary": ok, "1970": date(1970, 3, 4), "2068-12-23": date(2068, 12, 23), "2068-12-01": date(2068, 12, 1), "leap day": date(2024, 2, 29), "last month": date(2027, 12, 31),
		"first usec": with(6, 0), "last usec": with(6, 999999), "23:59:59": {2027, 3, 4, 23, 59, 59, 0},
	}
	for name, f := range valid {
		got, v := ValidClockFields(zone, f)
		if !v {
			t.Errorf("%s: refused", name)
			continue
		}
		if int64(got.Year()) != f[0] || int64(got.Month()) != f[1] || int64(got.Day()) != f[2] || got.Nanosecond() != int(f[6])*1000 {
			t.Errorf("%s: built %v", name, got)
		}
	}
}

// An ambiguous local time (the clock repeats the hour) takes the first
// occurrence, the daylight one.
func TestValidClockFieldsAmbiguousTakesFirst(t *testing.T) {
	zone, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Skip("no tz database")
	}
	got, ok := ValidClockFields(zone, [7]int64{2026, 11, 1, 1, 30, 0, 0})
	if !ok {
		t.Fatal("refused")
	}
	if _, off := got.Zone(); off != -7*3600 {
		t.Errorf("took the second occurrence (offset %d)", off)
	}
}
