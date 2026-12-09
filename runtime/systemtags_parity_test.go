package runtime

import (
	"testing"

	"github.com/joyautomation/nautilus/lang/st"
)

// The target writers refuse a read of the runtime's system tags by name
// (lang/st/systemtags.go keeps its own copy of the spellings, as lang/st
// cannot import the runtime): the two lists must agree (#1808).
func TestSubstituteSystemTagsMatchWriters(t *testing.T) {
	for _, n := range []string{SubstitutesUnackedTag, SubstituteExpiredTag, SubstituteFaultTag, "LS_1" + SubstitutedSuffix} {
		if _, ok := st.RuntimeSystemTag(n); !ok {
			t.Errorf("%s is a runtime system tag the writers do not refuse by name", n)
		}
	}
	if _, ok := st.RuntimeSystemTag("Level"); ok {
		t.Error("an ordinary tag is no system tag")
	}
}
