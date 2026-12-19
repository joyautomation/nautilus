package facade

import (
	"strings"
	"testing"
	"time"
)

// The live view's tags are what the controller answers a browse with, never
// the source's declarations: the instance of a one-shot of a whole condition
// (R_TRIG, its storage bit in the rung's header) has no tag there, and
// naut logix serve neither lists it nor reports it as a tag it cannot read.
func TestLiveViewHasNoOneShotInstance(t *testing.T) {
	src := "PROGRAM P\nVAR_EXTERNAL\n  A : BOOL; B : BOOL; N : DINT; Os1 : BOOL;\nEND_VAR\nVAR\n  Os1_trig : R_TRIG;\nEND_VAR\nLD\n  RUNG r (* @logix ONS Os1_trig=Os1 *)\n    A B Os1_trig:R_TRIG() { N := 1 }\nEND_LD\nEND_PROGRAM\n"
	url, _, _ := startPlaneOver(t, &ProgramPlane{Source: src})
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		tags, quality := frame(t, url)
		if trsCount(tags) != "3" {
			if time.Now().After(deadline) {
				t.Fatalf("the controller's own tags never came: %v", tags)
			}
			continue
		}
		for name := range tags {
			if strings.Contains(strings.ToLower(name), "trig") {
				t.Errorf("the live view lists %s", name)
			}
		}
		for name := range quality {
			if strings.Contains(strings.ToLower(name), "trig") {
				t.Errorf("the live view gives %s a quality", name)
			}
		}
		return
	}
}
