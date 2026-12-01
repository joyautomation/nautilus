// Package live is the Siemens S7 PLC Web API's runtime data path: the
// values codec (the Web API's JSON to and from the tag store's types) and
// the poller that reads bound symbols in bulk into held values with
// per-tag quality. naut siemens serve (siemens/facade) mirrors a CPU's
// tags through it, and the siemens field driver (#1500) reads and writes
// a CPU's tags for a nautilus program through it.
//
// Field drivers context (docs/design/context-map.md): it imports only io
// and siemens/webapi, and the Siemens spellings (symbols, datatype names)
// stop here.
package live

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// iecTypes maps the Web API's datatype names to the IEC types bound, and
// how their JSON values decode.
var iecTypes = map[string]string{
	"bool": "BOOL",
	"sint": "SINT", "int": "INT", "dint": "DINT", "lint": "LINT",
	"usint": "USINT", "uint": "UINT", "udint": "UDINT", "ulint": "ULINT",
	"byte": "BYTE", "word": "WORD", "dword": "DWORD", "lword": "LWORD",
	"real": "REAL", "lreal": "LREAL",
	"time": "TIME",
}

// IECType is the IEC type a Web API datatype name ("Real", "dint") binds
// as, and whether it is one the poller binds.
func IECType(webapiDatatype string) (string, bool) {
	t, ok := iecTypes[strings.ToLower(webapiDatatype)]
	return t, ok
}

// ── values ──────────────────────────────────────────────────────────────

// Decode turns a read's JSON into the Go value the tag store holds for
// the type: bool, int64, float64.
func Decode(t string, raw json.RawMessage) (any, error) {
	switch {
	case t == "BOOL":
		var b bool
		err := json.Unmarshal(raw, &b)
		return b, err
	case t == "REAL" || t == "LREAL":
		var f float64
		err := json.Unmarshal(raw, &f)
		return f, err
	case t == "TIME":
		return decodeTime(raw)
	default: // integers and bit strings
		var n json.Number
		if err := json.Unmarshal(raw, &n); err != nil {
			return nil, err
		}
		i, err := n.Int64()
		if err != nil {
			return nil, fmt.Errorf("%s value %s is not a whole number", t, raw)
		}
		return i, nil
	}
}

// decodeTime reads a TIME as the milliseconds naut run shows it as (a
// TON's PT of T#2s is 2000). The Web API's JSON for TIME is not measured
// on a CPU yet: a number is taken as milliseconds, and an IEC literal
// (T#2s, T#1m_30s_5ms) is read as one.
func decodeTime(raw json.RawMessage) (any, error) {
	var n json.Number
	if err := json.Unmarshal(raw, &n); err == nil {
		if i, err := n.Int64(); err == nil {
			return i, nil
		}
		if f, err := n.Float64(); err == nil && f == math.Trunc(f) {
			return int64(f), nil
		}
		return nil, fmt.Errorf("TIME value %s is not a whole number of milliseconds", raw)
	}
	var str string
	if err := json.Unmarshal(raw, &str); err != nil {
		return nil, fmt.Errorf("TIME value %s is neither milliseconds nor a TIME literal", raw)
	}
	ms, ok := timeLiteralMs(str)
	if !ok {
		return nil, fmt.Errorf("TIME value %q is neither milliseconds nor a TIME literal", str)
	}
	return ms, nil
}

// timeLiteralMs reads T#[-]1d2h3m4s5ms (any case, "_" ignored, TIME# too)
// as milliseconds.
func timeLiteralMs(s string) (int64, bool) {
	u := strings.ToLower(strings.ReplaceAll(s, "_", ""))
	switch {
	case strings.HasPrefix(u, "time#"):
		u = u[5:]
	case strings.HasPrefix(u, "t#"):
		u = u[2:]
	default:
		return 0, false
	}
	neg := strings.HasPrefix(u, "-")
	u = strings.TrimPrefix(u, "-")
	if u == "" {
		return 0, false
	}
	unit := map[string]int64{"d": 86400000, "h": 3600000, "m": 60000, "s": 1000, "ms": 1}
	var total int64
	for u != "" {
		i := 0
		for i < len(u) && u[i] >= '0' && u[i] <= '9' {
			i++
		}
		if i == 0 {
			return 0, false
		}
		n, err := strconv.ParseInt(u[:i], 10, 64)
		if err != nil {
			return 0, false
		}
		u = u[i:]
		name := ""
		switch {
		case strings.HasPrefix(u, "ms"):
			name = "ms"
		case u != "" && strings.ContainsRune("dhms", rune(u[0])):
			name = u[:1]
		default:
			return 0, false
		}
		u = u[len(name):]
		total += n * unit[name]
	}
	if neg {
		total = -total
	}
	return total, true
}

var intRange = map[string][2]float64{
	"SINT": {-128, 127}, "INT": {-32768, 32767}, "DINT": {-2147483648, 2147483647},
	"USINT": {0, 255}, "UINT": {0, 65535}, "UDINT": {0, 4294967295},
	"BYTE": {0, 255}, "WORD": {0, 65535}, "DWORD": {0, 4294967295},
}

// ConvertWrite checks a written value against the tag's type and returns
// what the Web API is sent. A value outside the type's range is refused:
// the CPU's own answer to one is not pinned down, and nautilus's would be
// a wrap the caller did not ask for.
func ConvertWrite(t string, v any) (any, error) {
	switch t {
	case "BOOL":
		if b, ok := v.(bool); ok {
			return b, nil
		}
		return nil, errors.New("BOOL takes true or false")
	case "TIME":
		// The Web API's JSON for TIME is not pinned down on a CPU yet
		// (#789): a write could land as a different duration.
		return nil, errors.New("TIME is not written over the Web API yet: the encoding the CPU takes is not measured (#789)")
	case "REAL", "LREAL":
		f, ok := number(v)
		if !ok {
			return nil, fmt.Errorf("%s takes a number", t)
		}
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, fmt.Errorf("%s cannot be sent NaN or infinity over the Web API", t)
		}
		if t == "REAL" && math.Abs(f) > math.MaxFloat32 {
			return nil, fmt.Errorf("%v is outside REAL (a 32-bit float, at most %g)", v, math.MaxFloat32)
		}
		return f, nil
	}
	f, ok := number(v)
	if !ok || f != math.Trunc(f) {
		return nil, fmt.Errorf("%s takes a whole number", t)
	}
	if r, bounded := intRange[t]; bounded && (f < r[0] || f > r[1]) {
		return nil, fmt.Errorf("%v is outside %s (%.0f to %.0f)", v, t, r[0], r[1])
	}
	if (t == "ULINT" || t == "LWORD") && f < 0 {
		return nil, fmt.Errorf("%v is outside %s", v, t)
	}
	if math.Abs(f) > 1<<53 {
		return nil, fmt.Errorf("%v is too large to send exactly", v)
	}
	return int64(f), nil
}

func number(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	}
	return 0, false
}
