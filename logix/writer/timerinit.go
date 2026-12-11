package writer

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// A global timer's starting state (#1844). A tag holding a TON (a state
// tag, #1661) takes an init: of the block's own pins, and the timer goes
// to the controller as the TIMER it is:
//
//	PT -> PRE   ET -> ACC   IN -> EN   Q -> DN   TT = IN and not Q
//
// the identities of a Logix TON (TT is "timing": enabled and not done), so
// the bits written are the bits a TON in that state shows. PT and ET are a
// TIME literal or whole milliseconds, 0 up to a DINT. The data is the
// timer's value at download; an online edit never writes it (the preset
// rule of #1696).

// timerState is a timer's ACC and status bits.
type timerState struct {
	Acc        int64
	EN, TT, DN bool
	// PT is the init's preset, when it gave one.
	PT    int64
	HasPT bool
}

// word is the TIMER's first L5K word: EN is bit 31, TT bit 30, DN bit 29,
// as the signed DINT the controller reports.
func (s *timerState) word() int32 {
	var u uint32
	if s.EN {
		u |= 1 << 31
	}
	if s.TT {
		u |= 1 << 30
	}
	if s.DN {
		u |= 1 << 29
	}
	return int32(u)
}

// timerFromInit reads a timer's init: map into its state and preset.
func timerFromInit(iv any) (*timerState, int64, error) {
	m, ok := iv.(map[string]any)
	if !ok {
		return nil, 0, fmt.Errorf("a TON instance's init: is a map of PT, ET, IN and Q, not %v", iv)
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	st := &timerState{}
	var pre int64
	// A pin the init leaves out starts at nautilus's TON default, which is
	// zero for every pin (PT T#0s, ET 0, IN and Q FALSE); PRE, ACC and the
	// bits are written as zero then.
	for _, k := range keys {
		v := m[k]
		switch strings.ToUpper(k) {
		case "PT", "ET":
			ms, err := timerMs(v)
			if err != nil {
				return nil, 0, fmt.Errorf("init: %s %v", k, err)
			}
			if strings.EqualFold(k, "PT") {
				pre, st.PT, st.HasPT = ms, ms, true
			} else {
				st.Acc = ms
			}
		case "IN", "Q":
			b, ok := v.(bool)
			if !ok {
				return nil, 0, fmt.Errorf("init: %s is %v, not TRUE or FALSE", k, v)
			}
			if strings.EqualFold(k, "IN") {
				st.EN = b
			} else {
				st.DN = b
			}
		default:
			return nil, 0, fmt.Errorf("a TON instance's init: sets PT, ET, IN and Q; %s is not one of them", k)
		}
	}
	st.TT = st.EN && !st.DN
	return st, pre, nil
}

// timerMs is a PT or ET as whole milliseconds a Logix DINT holds.
func timerMs(v any) (int64, error) {
	var ms int64
	switch x := v.(type) {
	case int:
		ms = int64(x)
	case int64:
		ms = x
	case float64:
		if x != math.Trunc(x) {
			return 0, fmt.Errorf("is %v: a whole number of milliseconds", v)
		}
		ms = int64(x)
	case string:
		var ok bool
		if ms, ok = parseTime(x); !ok {
			if why := timeWhy(x); why != "" {
				return 0, fmt.Errorf("%s", why)
			}
			return 0, fmt.Errorf("is %q, not a TIME literal (T#10S) or milliseconds", x)
		}
	default:
		return 0, fmt.Errorf("is %v, not a TIME literal (T#10S) or milliseconds", v)
	}
	if ms < 0 || ms > math.MaxInt32 {
		return 0, fmt.Errorf("is %d ms; a Logix timer holds 0 to %d ms", ms, int64(math.MaxInt32))
	}
	return ms, nil
}

// timerMembers writes a TIMER's Decorated members after its PRE.
func timerMembers(t tagDef, w func(string, ...any)) {
	s := t.Timer
	if s == nil {
		s = &timerState{}
	}
	w(`<DataValueMember Name="ACC" DataType="DINT" Radix="Decimal" Value="%d"/>`, s.Acc)
	for _, m := range []struct {
		name string
		on   bool
	}{{"EN", s.EN}, {"TT", s.TT}, {"DN", s.DN}} {
		v := 0
		if m.on {
			v = 1
		}
		w(`<DataValueMember Name="%s" DataType="BOOL" Value="%d"/>`, m.name, v)
	}
}
