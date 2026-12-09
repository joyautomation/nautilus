package st

import (
	"fmt"
	"strings"
)

// The system tags the nautilus runtime declares for a program to read when
// the manifest has substitutable inputs (runtime/substitute_expiry.go keeps
// the spellings; TestSubstituteSystemTagsMatchRuntime pins them equal). A
// controller has no such state, so a target writer refuses a program that
// reads one, by name, instead of the generic "undeclared identifier"
// (#1808, until the real mapping lands).
const (
	sysSubstitutesUnacked = "__SubstitutesUnacked"
	sysSubstituteExpired  = "__Substitute_Expired"
	sysSubstituteFault    = "__Substitute_Fault"
	sysSubstitutedSuffix  = "__Substituted"
)

// RuntimeSystemTag reports whether name is a tag only the nautilus runtime
// declares, and what it is there.
func RuntimeSystemTag(name string) (what string, ok bool) {
	switch strings.ToLower(name) {
	case strings.ToLower(sysSubstitutesUnacked):
		return "true while an ack-on-start substitute awaits acknowledgement", true
	case strings.ToLower(sysSubstituteExpired):
		return "pulses when a substitute expires", true
	case strings.ToLower(sysSubstituteFault):
		return "true while a substitute needs a person", true
	}
	if len(name) > len(sysSubstitutedSuffix) && strings.HasSuffix(strings.ToLower(name), strings.ToLower(sysSubstitutedSuffix)) {
		return "true while that input, or a member of it, is substituted", true
	}
	return "", false
}

// RuntimeSystemTagRefusal is the message a target writer gives a program
// that reads such a tag. target is the target's name ("Siemens", "Logix").
func RuntimeSystemTagRefusal(name, target string) (string, bool) {
	what, ok := RuntimeSystemTag(name)
	if !ok {
		return "", false
	}
	return fmt.Sprintf("%s is a nautilus runtime system tag (%s); the %s target does not provide it yet (#1808)", name, what, target), true
}
