package ir

import (
	"fmt"
	"math"
	"math/big"
	"sort"
	"strings"
)

// SeedFromInit builds a tag's seed value from a manifest `init:` value,
// honoring t's shape.
//
//   - init == nil returns Zero(t) — the existing zero-of-type seed.
//   - For a struct type, init must be a map[string]any (as the YAML
//     decoder hands back a mapping node): named members are set, in the
//     member's own type recursively for a nested struct; every member the
//     map omits keeps its type's initial value — the member's declared
//     initial (`Temp : REAL := 72.5;`), else Zero of its field type — so
//     init: overrides the TYPE's initial values member by member. A struct type given anything
//     else (a scalar) is an error — struct tags need a mapping, not a
//     bare value.
//   - For a scalar type, init is the scalar itself (bool/int/int64/float64/
//     string), converted to t's kind the way a plain (untyped) tag's init
//     always has been.
//
// Errors name the member path so a load failure points at what to fix:
// SeedFromInit itself is called with path "init", and a nested member
// extends it dotted ("init.LVL"), matching how the manifest addresses a
// field elsewhere (`given:`/`expect:` dotted paths, tag-meta: keys).
func SeedFromInit(t *Type, init any) (Value, error) {
	return seedFromInit(t, init, "init")
}

func seedFromInit(t *Type, init any, path string) (Value, error) {
	if init == nil {
		return Zero(t), nil
	}
	if t == nil {
		return Value{}, fmt.Errorf("%s: no type to seed against", path)
	}
	if t.Kind == TypeArray {
		return arrayFromInit(t, init, path)
	}
	if t.Kind == TypeFB {
		return instanceFromInit(t, init, path)
	}
	if t.Kind != TypeStruct {
		return scalarFromInit(t, init, path)
	}
	m, ok := asStringMap(init)
	if !ok {
		return Value{}, fmt.Errorf(
			"%s: %s is a struct — init must be a mapping of member: value, not %s",
			path, t.String(), describeKind(init))
	}
	v := Zero(t)
	// Sorted so a manifest with several bad keys reports them in the same
	// order every run, instead of map-iteration order.
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		idx, ok := t.Struct.FieldOf(k)
		if !ok {
			return Value{}, fmt.Errorf("%s: unknown member %s%s", path, k, didYouMean(k, t.Struct))
		}
		fv, err := seedFromInit(t.Struct.Fields[idx].Type, m[k], path+"."+k)
		if err != nil {
			return Value{}, err
		}
		v.Fld[idx] = fv
	}
	return v, nil
}

// ScalarFromLiteral converts a manifest-style scalar — what YAML hands back
// for `T#30s`, `Pump1`, `65` or `TRUE` — to the scalar type t, by the very
// rule an `init:` seeds with. A test's `given:` and `force:` use it so that
// a value the manifest accepts for a tag is accepted the same way in a
// test, and a value that is not of the tag's type is an error naming path,
// never a tag silently retyped to whatever the YAML decoder produced.
// t must be a scalar (an elementary type or an enumeration); a struct,
// array or FB is an error.
func ScalarFromLiteral(t *Type, v any, path string) (Value, error) {
	if t == nil {
		return Value{}, fmt.Errorf("%s: no type to convert to", path)
	}
	if t.Kind == TypeStruct || t.Kind == TypeArray || t.Kind == TypeFB {
		return Value{}, fmt.Errorf("%s: %s is not a scalar type", path, t.String())
	}
	return scalarFromInit(t, v, path)
}

// scalarFromInit converts a leaf init value to t's kind. Accepted Go shapes
// mirror what a YAML decoder ever hands back for a scalar node.
func scalarFromInit(t *Type, v any, path string) (Value, error) {
	if t.Enum != nil {
		// An enumeration seeds from a member name (`Run`, `Mode#Run`) or a
		// member's integer, and carries the member's name like any value
		// of the type does.
		if s, ok := v.(string); ok {
			member := s
			if _, after, qualified := strings.Cut(s, "#"); qualified {
				member = after
			}
			m, ok := t.Enum.Member(member)
			if !ok {
				return Value{}, fmt.Errorf("%s: %q is not a member of %s (%s)", path, s, t.Enum.Name, enumNames(t.Enum))
			}
			return t.Enum.Val(m.Value), nil
		}
		i, ok := toInt(v)
		if !ok {
			return Value{}, fmt.Errorf("%s: want a member of %s (%s), got %s", path, t.Enum.Name, enumNames(t.Enum), describeKind(v))
		}
		if t.Enum.NameOf(i) == "" {
			return Value{}, fmt.Errorf("%s: %d is no member of %s (%s)", path, i, t.Enum.Name, enumNames(t.Enum))
		}
		return t.Enum.Val(i), nil
	}
	switch t.Kind {
	case TypeBool:
		b, ok := v.(bool)
		if !ok {
			return Value{}, fmt.Errorf("%s: want BOOL, got %s", path, describeKind(v))
		}
		return BoolVal(b), nil
	case TypeReal:
		f, ok := toFloat(v)
		if !ok {
			return Value{}, fmt.Errorf("%s: want REAL, got %s", path, describeKind(v))
		}
		return RealVal(f), nil
	case TypeInt:
		i, ok := toInt(v)
		if !ok {
			return Value{}, fmt.Errorf("%s: want %s, got %s", path, t.String(), describeKind(v))
		}
		return IntVal(i), nil
	case TypeString:
		s, ok := v.(string)
		if !ok {
			return Value{}, fmt.Errorf("%s: want STRING, got %s", path, describeKind(v))
		}
		return StringVal(s), nil
	case TypeTime:
		// A TIME seeds from the ST literal (`T#3s`, `TIME#1m30s`), the
		// same duration without its prefix (`3s`, `500ms`), or a whole
		// number of milliseconds — a recipe's step times (#201).
		switch x := v.(type) {
		case string:
			// Whole, like ST since #1809: init: T#1500us is refused, not
			// rounded to a different value than the one written.
			ms, err := ParseDurationWhole(x)
			if err != nil {
				return Value{}, fmt.Errorf("%s: want TIME, got %q: %v", path, x, err)
			}
			return TimeVal(ms), nil
		default:
			if i, ok := toInt(v); ok {
				return TimeVal(i), nil
			}
		}
		return Value{}, fmt.Errorf("%s: want TIME (T#3s, 3s, or milliseconds), got %s", path, describeKind(v))
	default:
		// FB — an instance is program state, never a tag's member.
		//lint:ignore ST1005 the message ends with the manifest key it points at (init:)
		return Value{}, fmt.Errorf("%s: %s members cannot be seeded by init:", path, t.String())
	}
}

// arrayFromInit seeds an ARRAY from a list, element by element from the
// array's lower bound: `[1.0, 2.5]` sets the first two and leaves the
// rest at zero. A longer list than the array is an error.
func arrayFromInit(t *Type, init any, path string) (Value, error) {
	list, ok := init.([]any)
	if !ok {
		return Value{}, fmt.Errorf("%s: %s is an array — init must be a list of values, not %s",
			path, t.String(), describeKind(init))
	}
	if len(list) > t.ArrLen {
		return Value{}, fmt.Errorf("%s: %d values for %s, which holds %d", path, len(list), t.String(), t.ArrLen)
	}
	v := Zero(t)
	for i, e := range list {
		ev, err := seedFromInit(t.Elem, e, fmt.Sprintf("%s[%d]", path, t.ArrLoBound+i))
		if err != nil {
			return Value{}, err
		}
		v.Arr[i] = ev
	}
	return v, nil
}

// ParseDuration reads an IEC duration — `T#1h2m3s4ms`, `TIME#500ms`,
// `LTIME#2s`, or the same without the prefix, case-insensitive, with `_`
// separators and a leading `-` allowed, and a fraction on the last unit
// (`1.5s`) — into milliseconds, rounding a fraction of a millisecond to
// the nearest. Unlike the ST lexer's reader it refuses what it cannot
// read: a manifest value is not checked by a parser first. A duration
// past what a TIME holds (int64 milliseconds) is refused with
// ErrOutOfRange.
func ParseDuration(s string) (int64, error) {
	ms, _, err := parseDurationExact(s)
	return ms, err
}

// ParseDurationWhole is ParseDuration for a write from outside a program:
// a literal finer than a millisecond (`T#1.5ms`, `T#1us`) is refused with
// ErrOutOfRange rather than rounded, the way the number 1.5 is.
func ParseDurationWhole(s string) (int64, error) {
	ms, whole, err := parseDurationExact(s)
	if err == nil && !whole {
		return 0, rangef("finer than the millisecond a TIME holds")
	}
	return ms, err
}

// msPerUnit is each duration unit in milliseconds, exactly.
var msPerUnit = map[string]*big.Rat{
	"d": big.NewRat(86400000, 1), "h": big.NewRat(3600000, 1), "m": big.NewRat(60000, 1),
	"s": big.NewRat(1000, 1), "ms": big.NewRat(1, 1), "us": big.NewRat(1, 1000), "ns": big.NewRat(1, 1000000),
}

// durationUnits is the units a duration is written in, largest first.
var durationUnits = []string{"d", "h", "m", "s", "ms", "us", "ns"}

func unitRank(u string) int {
	for i, n := range durationUnits {
		if n == u {
			return i
		}
	}
	return -1
}

// parseDurationExact sums the duration in exact decimal arithmetic, so a
// sum near the int64 limit neither loses digits nor wraps, and reports
// whether it was a whole number of milliseconds before rounding. A
// malformed literal is ErrTypeMismatch; one past int64 is ErrOutOfRange.
func parseDurationExact(s string) (ms int64, whole bool, err error) {
	raw := strings.TrimSpace(s)
	low := strings.ToLower(raw)
	for _, p := range []string{"ltime#", "time#", "lt#", "t#"} {
		if strings.HasPrefix(low, p) {
			low = low[len(p):]
			break
		}
	}
	neg := strings.HasPrefix(low, "-")
	low = strings.TrimPrefix(low, "-")
	if low == "" {
		return 0, false, mismatchf("not a duration")
	}
	total := new(big.Rat)
	rank := -1 // index in durationUnits of the last unit read
	isDigit := func(i int) bool { return i >= 0 && i < len(low) && low[i] >= '0' && low[i] <= '9' }
	for i := 0; i < len(low); {
		// number: digits, a `_` only between two digits, then at most
		// one `.` with digits after it.
		j := i
		fracAt := -1
		for j < len(low) {
			switch {
			case isDigit(j):
				j++
				continue
			case low[j] == '_' && isDigit(j-1) && isDigit(j+1):
				j++
				continue
			case low[j] == '.' && fracAt < 0 && isDigit(j-1) && isDigit(j+1):
				fracAt = j
				j++
				continue
			}
			break
		}
		if j == i {
			return 0, false, mismatchf("not a duration (a number then d, h, m, s, ms, us or ns; `_` only between two digits or between a unit and the next number, and no bare `.`)")
		}
		if j < len(low) && (low[j] == '_' || low[j] == '.') {
			return 0, false, mismatchf("not a duration (misplaced %q after %q; `_` goes only between two digits or between a unit and the next number, and `.` needs digits on both sides)", low[j], low[i:j])
		}
		num, ok := new(big.Rat).SetString(strings.ReplaceAll(low[i:j], "_", ""))
		if !ok {
			return 0, false, mismatchf("not a duration")
		}
		k := j
		for k < len(low) && low[k] >= 'a' && low[k] <= 'z' {
			k++
		}
		unit := low[j:k]
		scale, ok := msPerUnit[unit]
		if !ok {
			return 0, false, mismatchf("not a duration (unit %q; use d, h, m, s, ms, us or ns)", unit)
		}
		r := unitRank(unit)
		if r <= rank {
			return 0, false, mismatchf("not a duration (%q after %q: each unit appears once, largest first: d h m s ms us ns)", unit, durationUnits[rank])
		}
		rank = r
		if i2 := k; fracAt >= 0 && i2 < len(low) {
			return 0, false, mismatchf("not a duration (a fraction, %q, goes only on the last unit)", low[i:j])
		}
		total.Add(total, num.Mul(num, scale))
		i = k
		// One `_` may join a unit to the next number, never end the literal.
		if i < len(low) && low[i] == '_' {
			if i+1 >= len(low) || !isDigit(i+1) {
				return 0, false, mismatchf("not a duration (a trailing or doubled `_` after %q)", unit)
			}
			i++
		}
	}
	if neg {
		total.Neg(total)
	}
	whole = total.IsInt()
	// Round half away from zero, as math.Round does.
	q, r := new(big.Int).QuoRem(total.Num(), total.Denom(), new(big.Int))
	if twice := new(big.Int).Abs(r); twice.Lsh(twice, 1).Cmp(total.Denom()) >= 0 {
		if total.Sign() < 0 {
			q.Sub(q, big.NewInt(1))
		} else {
			q.Add(q, big.NewInt(1))
		}
	}
	if !q.IsInt64() {
		return 0, false, rangef("longer than a TIME holds (%s to %s)", FormatDuration(math.MinInt64), FormatDuration(math.MaxInt64))
	}
	return q.Int64(), whole, nil
}

// FormatDuration writes ms as the IEC duration literal a person would,
// ParseDuration's inverse: 30000 → T#30s, 90000 → T#1m30s, 250 → T#250ms,
// 0 → T#0s. Every int64 round-trips, the extremes included.
func FormatDuration(ms int64) string {
	var b strings.Builder
	b.WriteString("T#")
	// The magnitude as a uint64: -MinInt64 does not fit an int64.
	u := uint64(ms)
	if ms < 0 {
		b.WriteByte('-')
		u = -u
	}
	if u == 0 {
		b.WriteString("0s")
		return b.String()
	}
	for _, unit := range []struct {
		name string
		ms   uint64
	}{{"d", 86400000}, {"h", 3600000}, {"m", 60000}, {"s", 1000}, {"ms", 1}} {
		if u >= unit.ms {
			fmt.Fprintf(&b, "%d%s", u/unit.ms, unit.name)
			u %= unit.ms
		}
	}
	return b.String()
}

// asStringMap normalizes what a YAML decoder hands back for a mapping node
// targeting `any`: gopkg.in/yaml.v3 always produces map[string]any for a
// mapping with string (or stringable) keys.
func asStringMap(v any) (map[string]any, bool) {
	m, ok := v.(map[string]any)
	return m, ok
}

// toFloat accepts every numeric shape a YAML decoder produces.
func toFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case uint64:
		return float64(x), true
	}
	return 0, false
}

// toInt accepts an integer, or a float that carries no fraction (so
// `init: 5.0` on an INT member still works — YAML makes ".0" the natural
// way to keep a REAL sibling from decoding as an int, and a member typed
// INT should not have to be spelled without one).
func toInt(v any) (int64, bool) {
	switch x := v.(type) {
	case int:
		return int64(x), true
	case int64:
		return x, true
	case uint64:
		if x <= math.MaxInt64 {
			return int64(x), true
		}
	case float64:
		// The range test first: converting a float outside int64 is
		// implementation-defined in Go (amd64 gives MinInt64, arm64
		// saturates), so 2^63 must not get as far as the round trip.
		if x >= -(1<<63) && x < 1<<63 && x == float64(int64(x)) {
			return int64(x), true
		}
	}
	return 0, false
}

// describeKind names v's shape for an error message, in the vocabulary of
// what a manifest author actually typed, not a Go type name.
func describeKind(v any) string {
	switch v.(type) {
	case nil:
		return "nothing"
	case bool:
		return "a boolean"
	case string:
		return "a string"
	case int, int64, uint64, float64:
		return "a number"
	case map[string]any:
		return "a mapping"
	case []any:
		return "a list"
	default:
		return fmt.Sprintf("a %T", v)
	}
}

// didYouMean suggests the nearest struct member within a two-edit
// distance, formatted for a direct append onto an "unknown member NAME"
// message — "" when nothing is close enough to be worth guessing.
func didYouMean(name string, sd *StructDef) string {
	best, bestDist := "", 3
	for _, f := range sd.Fields {
		if d := editDistance(name, f.Name); d < bestDist {
			best, bestDist = f.Name, d
		}
	}
	if best == "" {
		return ""
	}
	return " (did you mean " + best + "?)"
}

// editDistance is Levenshtein over two short identifiers, one row at a
// time — the same shape as internal/lsp's tag-name suggester, kept as a
// separate small copy rather than an import so lang/ir stays free of a
// dependency on tooling that itself depends on this package's callers.
func editDistance(a, b string) int {
	prev := make([]int, len(b)+1)
	curr := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		curr[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			curr[j] = min(prev[j]+1, min(curr[j-1]+1, prev[j-1]+cost))
		}
		prev, curr = curr, prev
	}
	return prev[len(b)]
}

func enumNames(d *EnumDef) string {
	out := ""
	for i, m := range d.Members {
		if i > 0 {
			out += ", "
		}
		out += m.Name
	}
	return out
}

// instanceFromInit seeds a block instance (a global instance's tag) from a
// mapping of its inputs and outputs, as an IEC structured initializer
// does: the rest start at their declared initial values, and an internal
// is not the init's to set.
func instanceFromInit(t *Type, init any, path string) (Value, error) {
	if t.FB == nil {
		return Value{}, fmt.Errorf("%s: block %s is not compiled yet", path, t.Name)
	}
	m, ok := asStringMap(init)
	if !ok {
		return Value{}, fmt.Errorf("%s: %s is a function block — init must be a mapping of input or output: value, not %s",
			path, t.FB.Name, describeKind(init))
	}
	v := Zero(t)
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		idx, ok := t.FB.SlotOf(k)
		if !ok {
			return Value{}, fmt.Errorf("%s: %s has no input or output %s", path, t.FB.Name, k)
		}
		if !t.FB.IsInput(idx) && !t.FB.IsOutput(idx) {
			return Value{}, fmt.Errorf("%s: %s is internal to %s; an init: sets its inputs and outputs", path, k, t.FB.Name)
		}
		fv, err := seedFromInit(t.FB.Slot(idx).Type, m[k], path+"."+k)
		if err != nil {
			return Value{}, err
		}
		v.FB.Slots[idx] = fv
	}
	return v, nil
}
