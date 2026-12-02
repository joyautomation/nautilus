package main

import (
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/runtime"
)

// A standby whose carried tags differ from the leader's (another manifest,
// or a block a global instance holds laid out differently, #1661) says so
// in pair status and in the cluster's warnings, in words an operator can
// act on, not as a list of no tasks (naut-lead's (3)).
func TestPairStatusSaysTheCarriedTagsDiffer(t *testing.T) {
	r := newStreamRig(t, func(n string, p *project.Project) {
		if n == "b" {
			p.Runtime.Tags = append(p.Runtime.Tags, runtime.State("Zzz", int64(0)))
		}
	})
	lead := r.leader()
	stand := other(lead)
	pairWait(t, "the standby to see the leader's other tags", 10*time.Second, func() bool {
		s := r.streamStatus(stand)
		return s != nil && s.State == "layout-differs"
	})
	st := r.streamStatus(stand)
	if !strings.Contains(st.Detail, "the leader carries another set of tags") || !strings.Contains(st.Detail, "a takeover would be cold") {
		t.Errorf("pair status detail %q", st.Detail)
	}
	if len(st.LayoutDiffers) != 0 {
		t.Errorf("tasks %v named: only the tags differ", st.LayoutDiffers)
	}
	c := r.nodes[stand].m.stream.condition()
	if !strings.Contains(c, "the leader carries another set of tags") || strings.Contains(c, "tasks []") {
		t.Errorf("the cluster warning reads %q", c)
	}
}
