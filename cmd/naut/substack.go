package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/joyautomation/nautilus/internal/project"
)

// substituteAckRule is the ID of the warning that an ack-on-start rule has
// no program to wait on it (#1693). It is silenced by an `(* @allow
// substitutes/ack-unread: reason *)` pragma in any program of the project.
const substituteAckRule = "substitutes/ack-unread"

// substituteAckAllowRe is an @allow that names the rule and gives a reason
// (text after the colon): a pragma without one does not silence it.
var substituteAckAllowRe = regexp.MustCompile(`(?i)\(\*\s*@allow\b[^:*]*\bsubstitutes/ack-unread\b[^:*]*:\s*[^\s*]`)

// substituteAckWarnings: `ack-on-start: true` only holds a start when a
// program gates it on __SubstitutesUnacked. When any rule resolves to it
// (through defaults: too) and no program of the project reads that tag, the
// rule looks like an interlock and is not one. The read is a substring
// match, so a mention of the tag in a comment counts as one.
func substituteAckWarnings(dir string, specs []project.SubstituteSpec) []string {
	var addrs []string
	for _, s := range specs {
		if s.AckOnStart {
			addrs = append(addrs, s.Addr)
		}
	}
	if len(addrs) == 0 {
		return nil
	}
	files, _, err := migratable(dir, nil, nil)
	if err != nil {
		return nil
	}
	for _, f := range files {
		switch strings.ToLower(filepath.Ext(f.path)) {
		case ".st", ".ld", ".fbd", ".sfc":
		default:
			continue
		}
		raw, err := os.ReadFile(f.path)
		if err != nil {
			continue
		}
		src := string(raw)
		if strings.Contains(strings.ToLower(src), "__substitutesunacked") {
			return nil
		}
		if substituteAckAllowRe.MatchString(src) {
			return nil
		}
	}
	return []string{fmt.Sprintf("%s: ack-on-start is set for %s, but no program reads __SubstitutesUnacked, so nothing waits for the acknowledgement; gate the start on it (Permit := NOT __SubstitutesUnacked;), or silence this with (* @allow %s: reason *) in a program (an @allow with no reason does not count)",
		substituteAckRule, strings.Join(addrs, ", "), substituteAckRule)}
}
