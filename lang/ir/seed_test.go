package ir

import (
	"errors"
	"math"
	"strings"
	"testing"
)

// levelT/motorT mirror the shape a real UDT tag test wants: a struct nested
// two levels deep, exactly what Riverbend WTP's Motor1Speed/LevelControl pair
// looks like — a member seeded per-tag, the rest zero.
func levelStructDef() *StructDef {
	sd := &StructDef{
		Name: "Level",
		Fields: []StructField{
			{Name: "HSP", Type: RealT},
			{Name: "LSP", Type: RealT},
		},
		FieldIndex: map[string]int{"HSP": 0, "LSP": 1},
	}
	return sd
}

func motorStructDef() *StructDef {
	lvl := levelStructDef()
	sd := &StructDef{
		Name: "Motor",
		Fields: []StructField{
			{Name: "STRTTMRSP", Type: IntT},
			{Name: "REMOTE", Type: BoolT},
			{Name: "LVL", Type: &Type{Kind: TypeStruct, Struct: lvl}},
		},
		FieldIndex: map[string]int{"STRTTMRSP": 0, "REMOTE": 1, "LVL": 2},
	}
	return sd
}

func motorType() *Type {
	return &Type{Kind: TypeStruct, Struct: motorStructDef()}
}

func TestSeedFromInitNilIsZero(t *testing.T) {
	mt := motorType()
	v, err := SeedFromInit(mt, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := Zero(mt)
	if v.Fld[0].I != want.Fld[0].I || v.Fld[1].B != want.Fld[1].B {
		t.Errorf("nil init did not produce zero-of-type: %+v", v)
	}
}

// A member the map omits stays at zero of its own field type; a member it
// names, at any depth, takes the given value.
func TestSeedFromInitSetsGivenMembersOnly(t *testing.T) {
	mt := motorType()
	init := map[string]any{
		"STRTTMRSP": 30,
		"LVL": map[string]any{
			"HSP": 60.0,
			"LSP": 40.0,
		},
	}
	v, err := SeedFromInit(mt, init)
	if err != nil {
		t.Fatal(err)
	}
	if v.Kind != TypeStruct || v.Struct != mt.Struct {
		t.Fatalf("seeded value lost its StructDef: %+v", v)
	}
	if got := v.Fld[0].I; got != 30 {
		t.Errorf("STRTTMRSP = %d, want 30", got)
	}
	if got := v.Fld[1].B; got != false {
		t.Errorf("REMOTE = %v, want zero (false) — it was not in the map", got)
	}
	lvl := v.Fld[2]
	if lvl.Kind != TypeStruct {
		t.Fatalf("LVL did not seed as a struct: %+v", lvl)
	}
	if got := lvl.Fld[0].F; got != 60.0 {
		t.Errorf("LVL.HSP = %v, want 60", got)
	}
	if got := lvl.Fld[1].F; got != 40.0 {
		t.Errorf("LVL.LSP = %v, want 40", got)
	}
}

// A wholly nil/omitted nested struct still comes back correctly shaped —
// zero-of-type for LVL — when the map never mentions it at all.
func TestSeedFromInitLeavesUnmentionedNestedStructZero(t *testing.T) {
	mt := motorType()
	v, err := SeedFromInit(mt, map[string]any{"STRTTMRSP": 5})
	if err != nil {
		t.Fatal(err)
	}
	lvl := v.Fld[2]
	if lvl.Kind != TypeStruct || lvl.Struct == nil {
		t.Fatalf("LVL lost its shape when omitted from init: %+v", lvl)
	}
	if lvl.Fld[0].F != 0 || lvl.Fld[1].F != 0 {
		t.Errorf("LVL fields should be zero, got %+v", lvl.Fld)
	}
}

func TestSeedFromInitUnknownMemberIsAnError(t *testing.T) {
	mt := motorType()
	_, err := SeedFromInit(mt, map[string]any{"STRTTMRS": 30})
	if err == nil {
		t.Fatal("an unknown member was accepted")
	}
	const want = "init: unknown member STRTTMRS (did you mean STRTTMRSP?)"
	if err.Error() != want {
		t.Errorf("error = %q, want %q", err.Error(), want)
	}
}

func TestSeedFromInitUnknownNestedMemberNamesThePath(t *testing.T) {
	mt := motorType()
	_, err := SeedFromInit(mt, map[string]any{"LVL": map[string]any{"HP": 1.0}})
	if err == nil {
		t.Fatal("an unknown nested member was accepted")
	}
	const want = "init.LVL: unknown member HP (did you mean HSP?)"
	if err.Error() != want {
		t.Errorf("error = %q, want %q", err.Error(), want)
	}
}

// A struct-typed tag given a bare scalar init is an error, not a silently
// ignored value — before SeedFromInit existed, this shape hit no error path
// at all (Tags.Set's switch has no struct-map case), which is the bug this
// closes.
func TestSeedFromInitScalarOnStructIsAnError(t *testing.T) {
	mt := motorType()
	_, err := SeedFromInit(mt, 42.0)
	if err == nil {
		t.Fatal("a scalar init against a struct type was accepted")
	}
	if got := err.Error(); got == "" {
		t.Fatal("expected a message naming the mismatch")
	}
}

func TestSeedFromInitTypeMismatchOnALeaf(t *testing.T) {
	mt := motorType()
	_, err := SeedFromInit(mt, map[string]any{"STRTTMRSP": "thirty"})
	if err == nil {
		t.Fatal("a string against an INT member was accepted")
	}
	const want = "init.STRTTMRSP: want INT, got a string"
	if err.Error() != want {
		t.Errorf("error = %q, want %q", err.Error(), want)
	}
}

// A YAML integer literal (65) and a float with no fraction (65.0) must both
// seed a REAL member the same way the top-level (untyped) init: already
// treats them — only genuinely fractional values are REAL-only.
func TestSeedFromInitAcceptsIntForReal(t *testing.T) {
	sd := &StructDef{
		Name:       "AI",
		Fields:     []StructField{{Name: "HHSP", Type: RealT}},
		FieldIndex: map[string]int{"HHSP": 0},
	}
	at := &Type{Kind: TypeStruct, Struct: sd}
	v, err := SeedFromInit(at, map[string]any{"HHSP": 2800})
	if err != nil {
		t.Fatal(err)
	}
	if v.Fld[0].F != 2800.0 {
		t.Errorf("HHSP = %v, want 2800", v.Fld[0].F)
	}
}

func TestSeedFromInitScalarType(t *testing.T) {
	v, err := SeedFromInit(RealT, 5)
	if err != nil {
		t.Fatal(err)
	}
	if v.Kind != TypeReal || v.F != 5.0 {
		t.Errorf("scalar init on a scalar type = %+v, want REAL 5.0", v)
	}
}

func TestParseDuration(t *testing.T) {
	ok := map[string]int64{
		"T#3s": 3000, "t#3S": 3000, "TIME#1m30s": 90000, "LTIME#2s": 2000, "3s": 3000,
		"500ms": 500, "1h2m3s4ms": 3723004, "T#1.5s": 1500, "T#1_000ms": 1000, "T#-2s": -2000, "2d": 172800000,
	}
	for in, want := range ok {
		got, err := ParseDuration(in)
		if err != nil || got != want {
			t.Errorf("ParseDuration(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "T#", "soon", "3", "3 parsecs", "T#3x"} {
		if _, err := ParseDuration(bad); err == nil {
			t.Errorf("ParseDuration(%q) accepted", bad)
		}
	}
}

func TestSeedTimeAndArray(t *testing.T) {
	v, err := SeedFromInit(TimeT, "T#2s")
	if err != nil || v.Kind != TypeTime || v.I != 2000 {
		t.Errorf("TIME from T#2s = %+v, %v", v, err)
	}
	v, err = SeedFromInit(TimeT, 750)
	if err != nil || v.I != 750 {
		t.Errorf("TIME from 750 = %+v, %v", v, err)
	}
	if _, err := SeedFromInit(TimeT, true); err == nil || !strings.Contains(err.Error(), "want TIME") {
		t.Errorf("TIME from true: %v", err)
	}
	arr := &Type{Kind: TypeArray, Elem: IntT, ArrLen: 3, ArrLoBound: 1}
	v, err = SeedFromInit(arr, []any{1, 2})
	if err != nil || v.Arr[0].I != 1 || v.Arr[1].I != 2 || v.Arr[2].I != 0 {
		t.Errorf("ARRAY = %+v, %v", v, err)
	}
	if _, err := SeedFromInit(arr, []any{1, 2, 3, 4}); err == nil {
		t.Error("an over-long list was accepted")
	}
	if _, err := SeedFromInit(arr, []any{1, "x"}); err == nil || !strings.Contains(err.Error(), "init[2]") {
		t.Errorf("bad element: %v, want the path init[2]", err)
	}
}

// FormatDuration writes the literal a person would, and ParseDuration
// reads it back to the same milliseconds.
func TestFormatDurationRoundTrips(t *testing.T) {
	for ms, want := range map[int64]string{
		0: "T#0s", 250: "T#250ms", 30000: "T#30s", 90000: "T#1m30s", 120000: "T#2m",
		3600000: "T#1h", 90061001: "T#1d1h1m1s1ms", -1500: "T#-1s500ms",
		math.MaxInt64: "T#106751991167d7h12m55s807ms", math.MinInt64: "T#-106751991167d7h12m55s808ms",
	} {
		got := FormatDuration(ms)
		if got != want {
			t.Errorf("FormatDuration(%d) = %q, want %q", ms, got, want)
		}
		if back, err := ParseDuration(got); err != nil || back != ms {
			t.Errorf("ParseDuration(%q) = %d, %v, want %d", got, back, err, ms)
		}
	}
}

// A duration past int64 milliseconds is refused as out of range wherever it
// is read (init:, given:, a write), never wrapped; init: still rounds a
// fraction of a millisecond to the nearest, and a write (ParseDurationWhole)
// refuses it.
func TestParseDurationRangeAndRounding(t *testing.T) {
	for _, s := range []string{"T#106751991168d", "T#9223372036854775808ms", "T#-9223372036854775809ms"} {
		if ms, err := ParseDuration(s); !errors.Is(err, ErrOutOfRange) {
			t.Errorf("ParseDuration(%q) = %d, %v; want ErrOutOfRange", s, ms, err)
		}
	}
	for s, want := range map[string]int64{"T#1.5ms": 2, "T#0.4ms": 0, "T#-1.5ms": -2, "T#1us": 0, "T#1.0005s": 1001} {
		if ms, err := ParseDuration(s); err != nil || ms != want {
			t.Errorf("ParseDuration(%q) = %d, %v; want %d (rounded, as init: always did)", s, ms, err, want)
		}
		if _, err := ParseDurationWhole(s); !errors.Is(err, ErrOutOfRange) {
			t.Errorf("ParseDurationWhole(%q): %v, want ErrOutOfRange", s, err)
		}
	}
	for s, want := range map[string]int64{"T#1.5s": 1500, "T#2000us": 2, "T#3000000ns": 3, "T#0.001s": 1} {
		if ms, err := ParseDurationWhole(s); err != nil || ms != want {
			t.Errorf("ParseDurationWhole(%q) = %d, %v; want %d", s, ms, err, want)
		}
	}
	if _, err := ParseDuration("T#1x"); !errors.Is(err, ErrTypeMismatch) {
		t.Errorf("ParseDuration(T#1x): %v, want ErrTypeMismatch", err)
	}
	// init: no longer rounds: finer than a millisecond is refused (#1810).
	for _, s := range []string{"T#1.5ms", "T#1500us", "LTIME#1500us", "T#3ns"} {
		if v, err := SeedFromInit(TimeT, s); err == nil {
			t.Errorf("init: %s = %v; want it refused", s, v.I)
		} else if !strings.Contains(err.Error(), "finer than the millisecond") {
			t.Errorf("init: %s: %v; want the finer-than-a-millisecond message", s, err)
		}
	}
	if v, err := SeedFromInit(TimeT, "T#1500ms"); err != nil || v.I != 1500 {
		t.Errorf("init: T#1500ms = %v, %v", v.I, err)
	}
}

// TestDurationGrammar (#1810): one scanner for every duration literal.
func TestDurationGrammar(t *testing.T) {
	good := map[string]int64{
		"T#1h_30m": 5400000, "T#1_000ms": 1000, "T#1.5s": 1500, "T#1_0.5_0s": 10500,
		"T#1d_2h_3m_4s_5ms": 93784005, "t#-1m_30s": -90000, "TIME#2s": 2000, "T#1.5ms_": 0,
	}
	delete(good, "T#1.5ms_")
	for in, want := range good {
		if got, err := ParseDuration(in); err != nil || got != want {
			t.Errorf("ParseDuration(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	if got, err := ParseDuration("LTIME#1500us"); err != nil || got != 2 {
		t.Errorf("ParseDuration(LTIME#1500us) = %d, %v", got, err)
	}
	for _, bad := range []string{
		"T#_5s", "T#5s_", "T#1__0s", "T#1_", "T#5m_s", "T#5_m", "T#.5s", "T#1.s", "T#1..5s", "T#1.5.5s",
		"T#1s_h", "T#1s1s", "T#30s1m", "T#1ms1s", "T#1.5m30s", "T#1.5s_2ms", "T#1_.5s", "T#1._5s", "T#--5s", "T#-_5s",
	} {
		if v, err := ParseDuration(bad); err == nil {
			t.Errorf("ParseDuration(%q) = %d; want it refused", bad, v)
		} else if !errors.Is(err, ErrTypeMismatch) {
			t.Errorf("ParseDuration(%q): %v; want ErrTypeMismatch", bad, err)
		}
	}
}
