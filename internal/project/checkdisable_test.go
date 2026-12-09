package project

import (
	"fmt"
	"strings"
	"testing"
)

// check: disable: takes a deploy target's rule IDs (logix/, siemens/)
// beside structure rules:
// the structure settings leave them to the target (TargetDisabled), and
// one that is not shaped like a rule ID is refused.
func TestCheckDisableTakesTargetRules(t *testing.T) {
	c := &CheckConfig{Disable: []string{"LD005", "logix/restart", "Logix/Pair-State", "siemens/time-range"}}
	cfg, err := c.Structure()
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Disabled["LD005"] || len(cfg.Disabled) != 1 {
		t.Errorf("structure disabled %v, want LD005 only", cfg.Disabled)
	}
	if got := fmt.Sprint(c.TargetDisabled("logix")); got != "map[logix/pair-state:true logix/restart:true]" {
		t.Errorf("TargetDisabled(logix) = %s", got)
	}
	if got := fmt.Sprint(c.TargetDisabled("siemens")); got != "map[siemens/time-range:true]" {
		t.Errorf("TargetDisabled(siemens) = %s", got)
	}
	if got := (*CheckConfig)(nil).TargetDisabled("logix"); len(got) != 0 {
		t.Errorf("nil config: %v", got)
	}
	for _, bad := range []string{"siemens/", "logix/", "logix/a b", "foo/bar"} {
		if _, err := (&CheckConfig{Disable: []string{bad}}).Structure(); err == nil || !strings.Contains(err.Error(), "is not a rule ID") {
			t.Errorf("%q: err %v, want refused", bad, err)
		}
	}
}
