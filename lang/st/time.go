package st

import (
	"fmt"
	"strings"

	"github.com/joyautomation/nautilus/lang/ir"
)

// ParseTime reads a time literal's payload (what follows T#, TIME#, LT#
// or LTIME#: "5s", "1h30m", "1.5s", "1_000ms", "2000us") into
// milliseconds, exactly, with the reader the manifest uses
// (ir.ParseDurationWhole, #1807). A literal finer than the millisecond a
// TIME holds (1500us, 1.5ms) is refused, not rounded: nautilus would run a
// different value from the one written. So is one that is not a duration
// (5sec, or a bare 500, which needs its unit: T#500ms) or is past a
// TIME's range.
func ParseTime(raw string) (int64, error) {
	if n := strings.ReplaceAll(raw, "_", ""); n != "" && strings.Trim(n, "0123456789") == "" {
		// A bare number: the old reader ran it as milliseconds.
		return 0, fmt.Errorf("the time literal %s: a duration needs a unit; write T#%sms", raw, raw)
	}
	ms, err := ir.ParseDurationWhole(raw)
	if err != nil {
		return 0, fmt.Errorf("the time literal %s: %w", raw, err)
	}
	return ms, nil
}

// ParseTimeMs is ParseTime for a reader with no way to report an error
// (an SFC's PT cap): a literal ParseTime refuses reads as 0, and the ST
// lowering refuses it where the program uses it. It is an int64 on every
// platform: an int is 32 bits on the 32-bit ARM build, where T#25d would
// wrap negative.
func ParseTimeMs(raw string) int64 {
	ms, err := ParseTime(raw)
	if err != nil {
		return 0
	}
	return ms
}
