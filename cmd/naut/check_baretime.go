package main

import (
	"fmt"
	"math"
	"strings"

	"github.com/joyautomation/nautilus/lang/ir"
)

// tags/time-bare-number: a manifest init: that gives a TIME a bare number.
// The runtime reads it as milliseconds (lang/ir/seed.go), which is meant for
// a long recipe step (90000) and is a mistake for `TravelTime: 10`, ten
// milliseconds where ten seconds were meant. So only a number under a second
// is warned of; ST declarations are warned of by the compiler.
const bareTimeRule = "tags/time-bare-number"

// bareTimes lists what to say for each TIME in init (the value of the tag or
// member at path, of type t) that is a bare number under 1000 ms.
func bareTimes(path string, t *ir.Type, init any) []string {
	if t == nil || init == nil {
		return nil
	}
	var out []string
	switch t.Kind {
	case ir.TypeTime:
		var ms float64
		switch n := init.(type) {
		case int:
			ms = float64(n)
		case int64:
			ms = float64(n)
		case uint64:
			ms = float64(n)
		case float64:
			ms = n
		default:
			return nil
		}
		if a := math.Abs(ms); a > 0 && a < 1000 {
			out = append(out, fmt.Sprintf("init: %s is %v, which is %v ms; write %vs or T#%vs for seconds, or %vms if milliseconds are meant",
				path, init, init, init, init, init))
		}
	case ir.TypeStruct:
		m, ok := init.(map[string]any)
		if !ok || t.Struct == nil {
			return nil
		}
		for _, f := range t.Struct.Fields {
			for k, v := range m {
				if strings.EqualFold(k, f.Name) {
					out = append(out, bareTimes(path+"."+f.Name, f.Type, v)...)
				}
			}
		}
	case ir.TypeArray:
		list, _ := init.([]any)
		for i, v := range list {
			out = append(out, bareTimes(fmt.Sprintf("%s[%d]", path, t.ArrLoBound+i), t.Elem, v)...)
		}
	}
	return out
}
